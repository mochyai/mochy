package app_test

import (
	"context"

	"errors"
	convdomain "github.com/mochyai/mochy/internal/conversation/domain"
	execapp "github.com/mochyai/mochy/internal/execution/app"
	execdomain "github.com/mochyai/mochy/internal/execution/domain"
	inboxdomain "github.com/mochyai/mochy/internal/inbox/domain"
	"github.com/mochyai/mochy/internal/kernel"
	modelsql "github.com/mochyai/mochy/internal/model/data/sql"
	modeldomain "github.com/mochyai/mochy/internal/model/domain"
	"github.com/mochyai/mochy/internal/msg"
	"github.com/mochyai/mochy/internal/msg/wire"
	runapp "github.com/mochyai/mochy/internal/run/app"
	rundomain "github.com/mochyai/mochy/internal/run/domain"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/query"
	"github.com/mochyai/mochy/internal/testkit/logicalclock"
	workapp "github.com/mochyai/mochy/internal/work/app"
	workdomain "github.com/mochyai/mochy/internal/work/domain"
	"slices"
	"testing"
	"time"
)

// TestExecutionDeleteBranchCancelsItsExecutions, TestInboxDeleteSessionDropsPending:
// deleting the branch of a parent parked on a delegated child cancels, in
// its Tx, the parent's run and the queued child, tombstones the child's
// delegate branch with it and withdraws the branch's queued turn. A
// sibling branch's run and turn go on; the tree stays.
func TestDeleteBranchCancelsItsExecutions(t *testing.T) {
	t.Parallel()
	one(t, func(t *testing.T, d fx) {
		w, _, child := delegated(t, d)
		kept := sibling(t, d, w, "k")
		before, keptBefore := attemptItem(t, d, w.Ref.Run), attemptItem(t, d, kept.Ref.Run)
		turn := queueTurn(t, d, w.Branch, "later")
		keptTurn := queueTurn(t, d, kept.Branch, "kept-later")
		del, err := deleteBranch(d).Do(ctx, owner, w.Branch)
		if err != nil {
			t.Fatal(err)
		}
		if want := []kernel.BranchID{w.Branch, child.Branch}; del.TreeDeleted || !slices.Equal(del.Branches, want) {
			t.Fatalf("deletion %+v, want %v", del.Deletion, want)
		}
		parent := rootExec(t, d, w)
		wantCancelled(t, d, parent, child.Exec())
		slices.Sort(del.Cancelled)
		if want := []kernel.ExecID{child.Exec(), parent}; !slices.Equal(del.Cancelled, want) {
			t.Errorf("cancelled %v, want %v", del.Cancelled, want)
		}
		// Work keeps no cancel: the parent's started item is woken, so its
		// holder reads the stopping root.
		if after := attemptItem(t, d, w.Ref.Run); after.WaitGen <= before.WaitGen || after.State.Terminal() {
			t.Errorf("the parent's attempt item %v gen %d, want woken past %d", after.State, after.WaitGen, before.WaitGen)
		}
		wantLive(t, d, rootExec(t, d, kept))
		if after := attemptItem(t, d, kept.Ref.Run); after.WaitGen != keptBefore.WaitGen || after.State != keptBefore.State {
			t.Errorf("the sibling's attempt item moved: %v gen %d", after.State, after.WaitGen)
		}
		if st := itemState(t, d, turn.ID()); st != inboxdomain.StateWithdrawn {
			t.Errorf("deleted branch's turn %s, want withdrawn", st)
		}
		if st := itemState(t, d, keptTurn.ID()); st != inboxdomain.StatePending {
			t.Errorf("sibling's turn %s, want pending", st)
		}
		for _, b := range []kernel.BranchID{w.Branch, child.Branch} {
			if st, err := d.Stores.Conversation.Status(ctx, b); err != nil || !st.Deleted {
				t.Errorf("%s: deleted %v, %v; want its row kept, marked", b, st.Deleted, err)
			}
		}
	})
}

// TestConcurrentBranchesRunIndependently: two runs of
// one tree; deleting doomed stops its next commit, while kept commits and
// goes on running.
func TestDeleteOneOfConcurrentBranches(t *testing.T) {
	t.Parallel()
	one(t, func(t *testing.T, d fx) {
		doomed, _ := claimed(t, d, "1", time.Minute)
		kept := sibling(t, d, doomed, "k")
		open(t, d, doomed)
		open(t, d, kept)
		if _, err := deleteBranch(d).Do(ctx, owner, doomed.Branch); err != nil {
			t.Fatal(err)
		}
		_, err := writes(d).CommitRound(ctx, doomed, assistant(doomed, "late"))
		if !errors.Is(err, execdomain.ErrStopped) && !errors.Is(err, wire.ErrBranchDeleted) {
			t.Fatalf("doomed commit = %v, want a stop", err)
		}
		if _, err := writes(d).CommitRound(ctx, kept, assistant(kept, "on")); err != nil {
			t.Fatalf("kept commit: %v", err)
		}
		wantCancelled(t, d, rootExec(t, d, doomed))
		wantLive(t, d, rootExec(t, d, kept))
	})
}

// TestExecutionDeleteTreeCancelsEverything: the last branch takes the
// tree. The run and its backgrounded call are cancelled; the call's later
// end is delivered with no notice on the deleted branch.
func TestDeleteLastBranchCancelsTheTree(t *testing.T) {
	t.Parallel()
	one(t, func(t *testing.T, d fx) {
		w, exec, in := awaiting(t, d)
		del, err := deleteBranch(d).Do(ctx, owner, w.Branch)
		if err != nil {
			t.Fatal(err)
		}
		if !del.TreeDeleted {
			t.Fatalf("deletion %+v, want the tree", del.Deletion)
		}
		var rows int64
		err = d.DB.Read(ctx, func(_ context.Context, rh store.Snapshot) error {
			q := query.Of(rh)

			return q.QueryRow(`SELECT count(*) FROM inbox_items WHERE branch = ?`, string(w.Branch)).Scan(&rows)
		})
		if err != nil || rows != 0 {
			t.Fatalf("inbox rows of the deleted tree = %d, %v; want them gone with it", rows, err)
		}
		wantCancelled(t, d, rootExec(t, d, w), exec)
		if err := complete(d, w, exec, in, "late", false); err != nil {
			t.Fatal(err)
		}
		if ns := notices(t, d, w.Branch); len(ns) != 0 {
			t.Fatalf("notices %+v on a deleted branch", ns)
		}
		e := execution(t, d, exec)
		if e.State() != execdomain.StateDelivered || e.Outcome().Status != execdomain.Cancelled {
			t.Fatalf("call %s %+v, want delivered cancelled", e.State(), e.Outcome())
		}
	})
}

// A background call outlives its run: deleting the branch after the run
// ended still cancels it.
func TestDeleteCancelsEndedRunsBackgroundCall(t *testing.T) {
	t.Parallel()
	one(t, func(t *testing.T, d fx) {
		w, exec, _ := awaiting(t, d)
		if err := d.Stores.EndRun(ctx, endPlan(t, d, w.Ref.Run, w.Ref.Lease, rundomain.Completed())); err != nil {
			t.Fatal(err)
		}
		wantLive(t, d, exec)
		if _, err := deleteBranch(d).Do(ctx, owner, w.Branch); err != nil {
			t.Fatal(err)
		}
		wantCancelled(t, d, exec)
	})
}

// Conversation rows 24 and 44, old errors: only a successful delete
// cancels. Another owner is ErrForbidden, a failed Tx and an unknown or
// deleted branch cancel nothing; another tree's run goes on.
func TestDeleteCancelsOnlyOnSuccess(t *testing.T) {
	t.Parallel()
	one(t, func(t *testing.T, d fx) {
		w, _ := claimed(t, d, "1", time.Minute)
		other, _ := claimed(t, d, "2", time.Minute)
		if _, err := deleteBranch(d).Do(ctx, "intruder", w.Branch); !errors.Is(err, convdomain.ErrForbidden) {
			t.Fatalf("intruder: %v, want ErrForbidden", err)
		}
		failing := d
		failing.Tx = rollbackDB{d.DB}
		if _, err := deleteBranch(failing).Do(ctx, owner, w.Branch); !errors.Is(err, errInjected) {
			t.Fatalf("failed Tx: %v", err)
		}
		if _, err := deleteBranch(d).Do(ctx, owner, "nope"); !errors.Is(err, convdomain.ErrBranchNotFound) {
			t.Fatalf("unknown: %v, want ErrBranchNotFound", err)
		}
		wantLive(t, d, rootExec(t, d, w))
		if st, err := d.Stores.Conversation.Status(ctx, w.Branch); err != nil || st.Deleted {
			t.Fatalf("after failures: deleted %v, %v", st.Deleted, err)
		}
		if _, err := deleteBranch(d).Do(ctx, owner, w.Branch); err != nil {
			t.Fatal(err)
		}
		wantCancelled(t, d, rootExec(t, d, w))
		wantLive(t, d, rootExec(t, d, other))
		if _, err := deleteBranch(d).Do(ctx, owner, w.Branch); !errors.Is(err, convdomain.ErrBranchNotFound) {
			t.Fatalf("again: %v, want ErrBranchNotFound", err)
		}
	})
}

// A delete is recoverable for convdomain.Retention: until then every row
// of the deleted branch and its delegate stays. Past it the purge cuts
// them back to what the sibling's path reads (the sibling forks the
// deleted root and hangs on its delegate, which forks the root's third
// entry), and their executions stay with the rows, as the old delete cut a branch back. Once the
// sibling goes too, its delete's retention drops every branch of the
// tree with its inbox items, executions and channel chains in one Tx, as
// the old delete did at once; another branch's chain stays.
func TestPurgeDeletedDropsWhatTheDeleteKept(t *testing.T) {
	t.Parallel()
	one(t, func(t *testing.T, d fx) {
		w, _, child := delegated(t, d)
		kept := sibling(t, d, w, "k")
		turn := queueTurn(t, d, w.Branch, "later")
		keptTurn := queueTurn(t, d, kept.Branch, "kept-later")
		routes := modelsql.NewRoutes(d.DB)
		const unrelated = kernel.BranchID("unrelated-branch")
		for _, b := range []kernel.BranchID{w.Branch, child.Branch, kept.Branch, unrelated} {
			if err := routes.SaveRoute(ctx, owner, b, modeldomain.RouteState{Model: "m", Run: "r"}, nil); err != nil {
				t.Fatal(err)
			}
		}
		chains := func(bs ...kernel.BranchID) int {
			t.Helper()
			n := 0
			for _, b := range bs {
				n += countRows(t, d, "SELECT COUNT(*) FROM model_routes WHERE branch_id = ?", string(b))
			}
			return n
		}
		if _, err := deleteBranch(d).Do(ctx, owner, w.Branch); err != nil {
			t.Fatal(err)
		}
		purgeAt := func(at time.Time) {
			t.Helper()
			deps := d.DeleteDeps()
			deps.Clock = logicalclock.New(at)
			if err := runapp.NewPurgeDeleted(deps).Pass(ctx); err != nil {
				t.Fatal(err)
			}
		}
		branches, execs := []kernel.BranchID{w.Branch, child.Branch}, []kernel.ExecID{rootExec(t, d, w), child.Exec()}
		before := countRows(t, d, "SELECT COUNT(*) FROM conv_log WHERE key IN (?, ?)", string(w.Branch), string(child.Branch))
		purgeAt(time.Now().Add(convdomain.Retention - time.Hour))
		if n := countRows(t, d, "SELECT COUNT(*) FROM conv_log WHERE key IN (?, ?)", string(w.Branch), string(child.Branch)); n != before {
			t.Fatalf("log within the retention: %d entries, want %d", n, before)
		}
		purgeAt(time.Now().Add(convdomain.Retention + time.Hour))
		if n := countRows(t, d, "SELECT COUNT(*) FROM conv_log WHERE key = ?", string(w.Branch)); n != 3 || n >= before {
			t.Errorf("the deleted root keeps %d of %d entries, want the 3 its kept delegate forks at", n, before)
		}
		if n := countRows(t, d, "SELECT COUNT(*) FROM conv_log WHERE key = ?", string(child.Branch)); n != 0 {
			t.Errorf("the deleted delegate keeps %d entries, want none: the sibling reads none of it", n)
		}
		for _, x := range execs {
			if execution(t, d, x) == nil {
				t.Errorf("execution %s of a branch still kept went", x)
			}
		}
		if n := chains(w.Branch, child.Branch, kept.Branch, unrelated); n != 4 {
			t.Errorf("chains of branches still kept: %d of 4", n)
		}
		if _, err := deleteBranch(d).Do(ctx, owner, kept.Branch); err != nil {
			t.Fatal(err)
		}
		purgeAt(time.Now().Add(convdomain.Retention + time.Hour))
		for _, b := range append(branches, kept.Branch) {
			if _, err := d.Stores.Conversation.Status(ctx, b); !errors.Is(err, convdomain.ErrBranchDeleted) {
				t.Errorf("%s past its retention: %v, want its rows gone", b, err)
			}
		}
		for _, x := range append(execs, rootExec(t, d, kept)) {
			if e := execution(t, d, x); e != nil {
				t.Errorf("execution %s stayed: %s", x, e.State())
			}
		}
		if n := chains(w.Branch, child.Branch, kept.Branch); n != 0 {
			t.Errorf("chains of dropped branches: %d stayed", n)
		}
		if n := chains(unrelated); n != 1 {
			t.Errorf("another branch's chain went")
		}
		for _, q := range []struct{ s, arg string }{
			{"SELECT COUNT(*) FROM execution_runs WHERE tree = ?", string(w.Tree)},
			{"SELECT COUNT(*) FROM inbox_items WHERE id IN (?, '" + string(keptTurn.ID()) + "')", string(turn.ID())},
			{"SELECT COUNT(*) FROM conv_trees WHERE id = ?", string(w.Tree)},
		} {
			if n := countRows(t, d, q.s, q.arg); n != 0 {
				t.Errorf("%s: %d rows stayed", q.s, n)
			}
		}
	})
}

func countRows(t *testing.T, d fx, s string, args ...any) int {
	t.Helper()
	var n int
	if err := d.DB.Read(ctx, func(_ context.Context, h store.Snapshot) error {
		return query.Of(h).QueryRow(s, args...).Scan(&n)
	}); err != nil {
		t.Fatal(err)
	}
	return n
}

// Deleting a branch cancels a background command left behind by an earlier
// ended run even after a later run was admitted on the branch, as well as a
// background sub-agent running in its own tree (and its background command).
func TestDeleteCancelsOlderRunBackgroundWorkAndDetachedSubagent(t *testing.T) {
	t.Parallel()
	one(t, func(t *testing.T, d fx) {
		w, bgCall, _ := awaiting(t, d)
		parent, err := d.Runs.Get(ctx, w.Ref.Run)
		if err != nil {
			t.Fatal(err)
		}
		// Admit a background sub-agent in its own independent tree under the
		// first run, plus a background tool under that sub-agent.
		subAt := rundomain.Placement{Exec: "r-sub", Tree: "t-sub", Branch: "b-sub"}
		subReq := rundomain.AdmitRequest{
			Owner: owner, Target: rundomain.NewTree(), AdmitKey: "k-sub", Kind: rundomain.KindDelegated,
			Config:  chatConfig(t),
			Lineage: rundomain.ChildLineage(parent),
		}
		subRun, err := rundomain.Admit(subReq, subAt, nil, convdomain.BranchStatus{Tree: subAt.Tree}, time.Now())
		if err != nil {
			t.Fatal(err)
		}
		_, err = d.Stores.Admit(ctx, runapp.AdmissionPlan{
			Owner: owner, Run: &subRun, Branch: subAt.Branch, Tree: subAt.Tree,
			RootBranch: subRun.Lineage.RootBranch, Key: subReq.AdmitKey, Target: rundomain.NewTree(),
			Message: &msg.Message{Role: "user", Content: "sub task"}, ToolCall: "call-sub",
			Delegate: &runapp.SubagentPlan{Title: "Sub", Context: true, ParentTree: w.Tree, ParentBranch: w.Branch, Background: true},
		})
		if err != nil {
			t.Fatal(err)
		}
		var wSubTool workdomain.ItemID
		if err := d.DB.InTx(ctx, func(ctx context.Context, tx store.Tx) error {
			var err error
			wSubTool, _, err = d.Stores.Work.EnqueueTx(ctx, tx, workapp.EnqueueReq{
				Kind: "test.bg", Key: "bg-sub-tool", Payload: []byte("bg"),
			})
			return err
		}); err != nil {
			t.Fatal(err)
		}
		if _, _, err := d.Exec.Start(ctx, execapp.StartCmd{
			ID: "bg-sub-tool", Kind: execdomain.KindTool, Parent: subRun.Exec(), Delivery: execdomain.Background,
			Work: wSubTool, Owner: owner, Branch: subAt.Branch, RootRun: subRun.Lineage.Root,
		}); err != nil {
			t.Fatal(err)
		}

		// End the first run and start a second run on the branch so LastRun
		// points to the second run, not the first.
		if err := d.Stores.EndRun(ctx, endPlan(t, d, w.Ref.Run, w.Ref.Lease, rundomain.Completed())); err != nil {
			t.Fatal(err)
		}
		r := newRig(t, d)
		next, err := r.admission().Send(ctx, p1, runapp.SendInput{Branch: w.Branch, Key: "second", Message: text("next")})
		if err != nil {
			t.Fatal(err)
		}
		if next.Queued {
			t.Fatal("second run queued")
		}
		wantLive(t, d, bgCall, subRun.Exec(), "bg-sub-tool", next.Exec)

		if _, err := deleteBranch(d).Do(ctx, owner, w.Branch); err != nil {
			t.Fatal(err)
		}
		wantCancelled(t, d, bgCall, subRun.Exec(), "bg-sub-tool", next.Exec)
	})
}
