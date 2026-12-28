package app_test

import (
	"context"
	"errors"
	"testing"
	"time"

	convdomain "github.com/mochyai/mochy/internal/conversation/domain"
	envdomain "github.com/mochyai/mochy/internal/environment/domain"
	execapp "github.com/mochyai/mochy/internal/execution/app"
	execdomain "github.com/mochyai/mochy/internal/execution/domain"
	inboxdomain "github.com/mochyai/mochy/internal/inbox/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/msg"
	runapp "github.com/mochyai/mochy/internal/run/app"
	loopapp "github.com/mochyai/mochy/internal/run/app/loop"
	rundomain "github.com/mochyai/mochy/internal/run/domain"
	"github.com/mochyai/mochy/internal/store"
	workapp "github.com/mochyai/mochy/internal/work/app"
)

// delegated claims parent run "p", commits its closed node a1 and admits
// a delegated child forked there, as run's Delegate does. It returns the
// parent's write and claim and the child run.
func delegated(t *testing.T, d fx) (loopapp.Write, workapp.AttemptInput, rundomain.Record) {
	t.Helper()
	w, in := claimed(t, d, "p", time.Minute)
	open(t, d, w)
	res, err := writes(d).CommitRound(ctx, w, assistant(w, "a1"))
	if err != nil {
		t.Fatal(err)
	}
	w.Expected = res.Head
	parent, err := d.Runs.Get(ctx, w.Ref.Run)
	if err != nil {
		t.Fatal(err)
	}
	target := rundomain.Fork(w.Tree, "a1")
	at := rundomain.Placement{Exec: "r-c", Tree: w.Tree, Branch: "b-c"}
	req := rundomain.AdmitRequest{Owner: owner, Target: target, AdmitKey: "k-c", Kind: rundomain.KindDelegated,
		Config: chatConfig(t), Lineage: rundomain.ChildLineage(parent)}
	child, err := rundomain.Admit(req, at, nil, convdomain.BranchStatus{Tree: w.Tree}, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	_, err = d.Stores.Admit(ctx, runapp.AdmissionPlan{Owner: child.Owner, Run: &child, Branch: at.Branch, Tree: at.Tree,
		RootBranch: child.Lineage.RootBranch, Key: req.AdmitKey, Target: target,
		Message: &msg.Message{Role: "user", Content: "task"}, ToolCall: "call-1"})
	if err != nil {
		t.Fatal(err)
	}
	return w, in, child
}

// endChild claims the child's item, commits its answer node c1 and then
// its completed end.
func endChild(t *testing.T, d fx, child rundomain.Record) runapp.RunEndPlan {
	t.Helper()
	in := claim(t, d, child.ID, time.Minute)
	w := runWrite(t, d, child.ID, in.Lease)
	open(t, d, w)
	if _, err := writes(d).CommitRound(ctx, w, assistant(w, "c1")); err != nil {
		t.Fatal(err)
	}
	p := endPlan(t, d, child.ID, in.Lease, rundomain.Completed())
	if err := d.Stores.EndRun(ctx, p); err != nil {
		t.Fatal(err)
	}
	return p
}

func notices(t *testing.T, d fx, b kernel.BranchID) []inboxdomain.Item {
	t.Helper()
	items, err := d.Inbox.Queue(ctx, owner, b)
	if err != nil {
		t.Fatal(err)
	}
	var out []inboxdomain.Item
	for _, it := range items {
		if it.Kind() == inboxdomain.TaskNotice {
			out = append(out, it)
		}
	}
	return out
}

func TestRunEndBackgroundChildNotifiesParent(t *testing.T) {
	t.Parallel()
	one(t, func(t *testing.T, d fx) {
		w, _, child := delegated(t, d)
		err := d.Exec.SetDelivery(ctx, execapp.SetDeliveryCmd{ID: child.Exec(), D: execdomain.Background})
		if err != nil {
			t.Fatal(err)
		}
		p := endChild(t, d, child)
		ns := notices(t, d, w.Branch)
		if len(ns) != 1 || ns[0].Key() != inboxdomain.IdempotencyKey(child.Exec()) {
			t.Fatalf("parent notices %+v, want one keyed %s", ns, child.Exec())
		}
		e := execution(t, d, child.Exec())
		if e.State() != execdomain.StateDelivered || e.Route() != execdomain.ToInbox {
			t.Fatalf("child exec %s via %s, want delivered to inbox", e.State(), e.Route())
		}
		if e.Result().Ref != "c1" {
			t.Fatalf("child result %+v, want the child leaf c1", e.Result())
		}
		if err := d.Stores.EndRun(ctx, p); err != nil {
			t.Fatalf("second Commit = %v", err)
		}
		if ns := notices(t, d, w.Branch); len(ns) != 1 {
			t.Fatalf("second commit left %d notices", len(ns))
		}
	})
}

func TestRunEndForegroundChildWakesParent(t *testing.T) {
	t.Parallel()
	one(t, func(t *testing.T, d fx) {
		w, in, child := delegated(t, d)
		before := itemOf(t, d, in).WaitGen
		endChild(t, d, child)
		if after := itemOf(t, d, in).WaitGen; after != before+1 {
			t.Fatalf("parent WaitGen %d -> %d, want one wake", before, after)
		}
		if ns := notices(t, d, w.Branch); len(ns) != 0 {
			t.Fatalf("foreground child wrote notices %+v", ns)
		}
		if e := execution(t, d, child.Exec()); e.State() != execdomain.StateEnded {
			t.Fatalf("child exec %s, want ended for the parent to deliver", e.State())
		}
	})
}

// When subagentReport fails permanently (e.g. ErrIsolatedBoundaryRefused across
// mismatched parent/child isolation boundaries), EndRun must still commit
// Exec.EndTree and claim background delivery rather than rolling back and
// wedging the child's branch writer slot.
func TestRunEndDegradesPermanentSubagentReportFailure(t *testing.T) {
	t.Parallel()
	one(t, func(t *testing.T, d fx) {
		w, _, child := delegated(t, d)
		if err := d.Exec.SetDelivery(ctx, execapp.SetDeliveryCmd{ID: child.Exec(), D: execdomain.Background}); err != nil {
			t.Fatal(err)
		}
		// Give child a distinct isolated boundary from parent so subagentReport
		// fails permanently with envdomain.ErrIsolatedBoundaryRefused.
		if err := d.DB.InTx(ctx, func(ctx context.Context, tx store.Tx) error {
			branches := d.Stores.Env(tx).Branches
			_, ver, err := branches.Get(ctx, child.Branch)
			if errors.Is(err, store.ErrNotFound) {
				ver = 0
			} else if err != nil {
				return err
			}
			bEnv, err := envdomain.NewBranchEnvWithBoundary(child.Branch, child.Owner, child.Tree, envdomain.IsolatedBoundary(string(child.Branch)))
			if err != nil {
				return err
			}
			_, err = branches.Save(ctx, bEnv, ver)
			return err
		}); err != nil {
			t.Fatalf("save child isolated boundary: %v", err)
		}

		endChild(t, d, child)

		e := execution(t, d, child.Exec())
		if e.State() != execdomain.StateDelivered || e.Route() != execdomain.ToInbox {
			t.Fatalf("child exec = %s via %s, want delivered to inbox", e.State(), e.Route())
		}
		if ns := notices(t, d, w.Branch); len(ns) != 0 {
			t.Fatalf("cross-boundary notice leaked to parent branch: %+v", ns)
		}
	})
}
