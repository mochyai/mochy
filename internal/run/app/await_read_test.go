package app_test

import (
	"context"
	"strings"
	"testing"
	"time"

	execapp "github.com/mochyai/mochy/internal/execution/app"
	execdomain "github.com/mochyai/mochy/internal/execution/domain"
	inboxapp "github.com/mochyai/mochy/internal/inbox/app"
	inboxdomain "github.com/mochyai/mochy/internal/inbox/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/msg/wire"
	runapp "github.com/mochyai/mochy/internal/run/app"
	loopapp "github.com/mochyai/mochy/internal/run/app/loop"
	loopdomain "github.com/mochyai/mochy/internal/run/domain/loop"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/tool"
	"github.com/mochyai/mochy/internal/toolrt"
	toolsapp "github.com/mochyai/mochy/internal/tools/app"
	workapp "github.com/mochyai/mochy/internal/work/app"
	workdomain "github.com/mochyai/mochy/internal/work/domain"
)

// Ports of 910e189 TestProcessReadSettlesAfterMessageCommit and data
// TestAppendRunMessageCommitsProcessRead: how far a call read a command
// commits with the call's result, in its Tx; a result that does not
// commit leaves it as it was.
func TestReadCommitsWithItsResult(t *testing.T) {
	t.Parallel()
	both(t, func(t *testing.T, d fx) {
		w, _ := claimed(t, d, "1", 0)
		rs := adopted(t, d, &w, 2)
		bg, rd := &rs[0], &rs[1]
		bg.Effect, bg.Node = loopapp.EffectBackground, result(w, *bg, "running", false)
		bg.Deferred = &tool.Deferred{Kind: tool.DeferBackground, Exec: bg.Exec, Pos: bg.Key.Pos(), Handle: []byte("h")}
		bg.Read = &tool.ProcessRead{Session: bg.Exec, Offset: 9}
		rd.Effect, rd.Node = loopapp.EffectEnd, result(w, *rd, "read", false)
		rd.Read = &tool.ProcessRead{Session: bg.Exec, Offset: 20, Exit: true}
		stale := w
		head, err := writes(d).RecordResults(ctx, w, rs[:1])
		if err != nil {
			t.Fatal(err)
		}
		if r := execution(t, d, bg.Exec).Read(); r.Offset != 9 || r.Exit {
			t.Fatalf("after the receipt: %+v, want offset 9", r)
		}
		// A replay at the old head commits nothing: the read stays.
		if _, err := writes(d).RecordResults(ctx, stale, rs[1:]); err == nil {
			t.Fatal("a result at a stale head committed")
		}
		if r := execution(t, d, bg.Exec).Read(); r.Offset != 9 || r.Exit {
			t.Fatalf("after a failed commit: %+v", r)
		}
		w.Expected = head.Head
		if _, err := writes(d).RecordResults(ctx, w, rs[1:]); err != nil {
			t.Fatal(err)
		}
		if r := execution(t, d, bg.Exec).Read(); r.Offset != 20 || !r.Exit {
			t.Fatalf("after the read: %+v, want offset 20 with the exit", r)
		}
	})
}

// Port of 910e189 TestExecExitSeenByWriteStdinIsNotNotified, against
// TestCompletionNotifiesWhenExitWasNotObserved: a command whose exit a
// read returned ends without a notice; one whose exit no read saw ends
// with one.
func TestExitReadIsNotNotified(t *testing.T) {
	t.Parallel()
	for _, seen := range []bool{true, false} {
		both(t, func(t *testing.T, d fx) {
			w, exec, in := awaiting(t, d)
			if seen {
				err := d.DB.InTx(ctx, func(ctx context.Context, tx store.Tx) error {
					return d.Exec.RecordReadIn(ctx, d.Exec.Unit(tx), exec, "reader", 5, true)
				})
				if err != nil {
					t.Fatal(err)
				}
			}
			job := awaitJob(d.Stores, execapp.NewToolExecs(d.Exec), returns("Process exited with code 0\nOutput:\n", false), d.Exec)
			if err := job.Run(ctx, awaitPayloadOf(w, exec), in.Lease, nil); err != nil {
				t.Fatal(err)
			}
			e := execution(t, d, exec)
			if e.State() != execdomain.StateDelivered || e.Outcome().Status != execdomain.Completed {
				t.Fatalf("exec %s %+v", e.State(), e.Outcome())
			}
			want := 1
			if seen {
				want = 0
			}
			if ns := notices(t, d, w.Branch); len(ns) != want {
				t.Fatalf("seen=%v: notices %d, want %d", seen, len(ns), want)
			}
		})
	}
}

// Ports of 910e189 TestBackgroundHintsWakeConversationOncePerHint and
// data TestBackgroundNotifyRunningIsIdempotentAndStopsAfterCompletion: each
// hint of a running command queues one running notice saying it may wait
// for input; a hint repeated by the same attempt adds nothing; once the
// command ended, a hint writes nothing; a hint whose lease is lost writes
// nothing and leaves the command running.
func TestAwaitingInputNotices(t *testing.T) {
	t.Parallel()
	both(t, func(t *testing.T, d fx) {
		w, exec, in := awaiting(t, d)
		hinted := func(ctx context.Context, sc toolrt.AwaitScope, dd tool.Deferred, em toolrt.Emitter) (toolrt.Outcome, error) {
			sc.Hint("Continue? [y/N] ")
			sc.Hint("Again? ")
			return returns("Process exited with code 0\nOutput:\n", false)(ctx, sc, dd, em)
		}
		if err := runapp.AwaitingInput(d.Stores, ctx, kernel.LeaseRef{Key: in.Lease.Key, Gen: in.Lease.Gen + 1}, exec, 1, "x"); err == nil {
			t.Fatal("a hint under a lease that is not held wrote")
		}
		if e := execution(t, d, exec); e.IsEnded() {
			t.Fatal("a lost hint ended the command")
		}
		if err := runapp.AwaitingInput(d.Stores, ctx, in.Lease, exec, 1, "Continue? [y/N] "); err != nil {
			t.Fatal(err)
		}
		job := awaitJob(d.Stores, execapp.NewToolExecs(d.Exec), hinted, d.Exec)
		if err := job.Run(ctx, awaitPayloadOf(w, exec), in.Lease, nil); err != nil {
			t.Fatal(err)
		}
		ns := notices(t, d, w.Branch)
		var running, done int
		for _, n := range ns {
			switch n.Content().Notice.Status {
			case "running":
				running++
				if !strings.Contains(n.Content().Text, "may be waiting for input") ||
					!strings.Contains(n.ModelText(), `status="running"`) {
					t.Errorf("hint notice %q", n.ModelText())
				}
			case "completed":
				done++
			}
		}
		if running != 2 || done != 1 {
			t.Fatalf("notices: %d running, %d completed; want 2 and 1", running, done)
		}
		if err := runapp.AwaitingInput(d.Stores, ctx, in.Lease, exec, 3, "late"); err != nil {
			t.Fatal(err)
		}
		if got := len(notices(t, d, w.Branch)); got != len(ns) {
			t.Fatalf("a hint after the end added a notice: %d, was %d", got, len(ns))
		}
	})
}

// End-to-end integration with real Stores (SQLite + PG): a background
// exec_command finishes and enqueues its completion TaskNotice via
// deliverBackground; an empty write_stdin poll on the same branch returns the
// completion notice and withdraws it atomically in RecordResults; once the run
// ends, waking the branch triggers no duplicate follow-up run.
func TestWriteStdinEndedSessionWithdrawsCompletionNoticeAndPreventsDuplicateWake(t *testing.T) {
	t.Parallel()
	oneRig(t, func(t *testing.T, r *rig) {
		b := r.idle(t, "1").Branch
		admitted := r.send(t, b, "run-1")
		lease := steal(t, r.fx, kernel.WriterKey(b), "")
		w := runWrite(t, r.fx, admitted.Run, lease)
		open(t, r.fx, w)

		// Commit a round with two calls: exec_command (call 0) and write_stdin (call 1).
		nodeID := roundNode(w)
		k0 := loopdomain.CallKey{Node: nodeID, Ordinal: 0}
		k1 := loopdomain.CallKey{Node: nodeID, Ordinal: 1}
		rw := assistant(w, string(nodeID))
		rw.Node.Parts = append(rw.Node.Parts,
			wire.ToolCall{CallID: loopdomain.CallID(k0), Name: toolsapp.ToolExecCommand, Args: `{"cmd":"echo done"}`},
			wire.ToolCall{CallID: loopdomain.CallID(k1), Name: toolsapp.ToolWriteStdin, Args: `{}`},
		)
		cr, err := writes(r.fx).CommitRound(ctx, w, rw)
		if err != nil {
			t.Fatal(err)
		}
		w.Expected = cr.Head

		starts := []loopapp.ExecStart{
			{Key: k0, Exec: loopdomain.ExecOf(w.Ref.Run, k0), Name: toolsapp.ToolExecCommand, Call: loopdomain.CallID(k0)},
			{Key: k1, Exec: loopdomain.ExecOf(w.Ref.Run, k1), Name: toolsapp.ToolWriteStdin, Call: loopdomain.CallID(k1)},
		}
		leases, err := writes(r.fx).AdoptExecs(ctx, w, starts)
		if err != nil {
			t.Fatal(err)
		}

		// Call 0 moves to background; acquire its tools.await item.
		bg := loopapp.ResultWrite{
			Key: k0, Exec: starts[0].Exec, ExecLease: leases[starts[0].Exec],
			Effect: loopapp.EffectBackground,
			Node:   result(w, loopapp.ResultWrite{Key: k0}, "Process running with session ID "+string(starts[0].Exec), false),
			Deferred: &tool.Deferred{
				Kind: tool.DeferBackground, Exec: starts[0].Exec, Pos: k0.Pos(), Handle: []byte("{}"),
			},
		}
		rec, err := writes(r.fx).RecordResults(ctx, w, []loopapp.ResultWrite{bg})
		if err != nil {
			t.Fatal(err)
		}
		w.Expected = rec.Head

		awaitItem, _, err := r.Work.Get(ctx, workapp.RefKey(toolsapp.KindAwait, workdomain.DedupeKey(bg.Exec)))
		if err != nil {
			t.Fatal(err)
		}
		spec, _ := kinds(toolsapp.KindAwait)
		awaitIn, err := acquireItem(t, r.DB, r.Work, awaitItem, time.Now(), spec)
		if err != nil {
			t.Fatal(err)
		}

		// Background exec_command finishes via real Awaits.Run -> deliverBackground.
		const noticeText = "Wall time: 0.4200 seconds\nProcess exited with code 0\nOutput:\nbackground done\n"
		if err := complete(r.fx, w, bg.Exec, awaitIn, noticeText, false); err != nil {
			t.Fatalf("complete background exec_command: %v", err)
		}
		pendingBefore := notices(t, r.fx, b)
		if len(pendingBefore) != 1 || pendingBefore[0].Key() != toolsapp.CompletionNoticeKey(bg.Exec) {
			t.Fatalf("notices after completion = %+v, want 1 keyed %s", pendingBefore, bg.Exec)
		}

		// Execute real write_stdin tool wired to real ToolExecs and real inbox PendingNotice.
		toolExecs := execapp.NewToolExecs(r.Exec)
		cat, err := toolsapp.RegisterTools(ctx, toolsapp.Deps{Clock: r.Clock},
			toolsapp.GeneralTools(toolsapp.GeneralDeps{
				Sessions: toolExecs,
				Reads:    toolExecs,
				Notices:  inboxapp.NewPendingNotice(r.Inbox),
				Clock:    r.Clock,
			}))
		if err != nil {
			t.Fatal(err)
		}
		out, err := cat.Execute(ctx, toolrt.Invocation{
			Scope: toolrt.Scope{
				Owner:   w.Owner,
				Run:     w.Ref.Run,
				RunExec: w.Exec,
				Branch:  w.Branch,
				Tree:    w.Tree,
				Exec:    starts[1].Exec,
			},
			Name: toolsapp.ToolWriteStdin,
			Args: `{"session_id":"` + string(bg.Exec) + `"}`,
		})
		if err != nil {
			t.Fatalf("write_stdin Execute: %v", err)
		}
		if out.IsError || out.Read != nil || out.WithdrawNotice == nil || out.WithdrawNotice.Item != string(pendingBefore[0].ID()) {
			t.Fatalf("write_stdin outcome = %+v, want completion notice with WithdrawNotice %q", out, pendingBefore[0].ID())
		}
		if got := out.Result.Parts[0].Text; got != noticeText {
			t.Fatalf("write_stdin text = %q, want %q", got, noticeText)
		}

		// Commit write_stdin's result via real RecordResults; verify notice is withdrawn.
		poll := loopapp.ResultWrite{
			Key: k1, Exec: starts[1].Exec, ExecLease: leases[starts[1].Exec],
			Effect: loopapp.EffectEnd,
			Node:   result(w, loopapp.ResultWrite{Key: k1}, out.Result.Parts[0].Text, false),
			WithdrawNotice: &loopapp.NoticeWithdraw{
				Item:     out.WithdrawNotice.Item,
				Fallback: result(w, loopapp.ResultWrite{Key: k1}, out.WithdrawNotice.Fallback, true),
			},
		}
		if _, err := writes(r.fx).RecordResults(ctx, w, []loopapp.ResultWrite{poll}); err != nil {
			t.Fatalf("RecordResults(write_stdin): %v", err)
		}

		var stored inboxdomain.Item
		if err := r.DB.InTx(ctx, func(ctx context.Context, tx store.Tx) error {
			var err error
			stored, _, err = r.Inbox.Bind(tx, nil).Items.Get(ctx, pendingBefore[0].ID())
			return err
		}); err != nil {
			t.Fatal(err)
		}
		if stored.State() != inboxdomain.StateWithdrawn {
			t.Fatalf("notice state after write_stdin commit = %s, want withdrawn", stored.State())
		}
		if left := notices(t, r.fx, b); len(left) != 0 {
			t.Fatalf("pending notices left on branch = %+v, want empty", left)
		}

		// End the run and fire the branch wake job: no duplicate follow-up wake run is admitted.
		r.drive = func(loopapp.DriveInput) (loopapp.DriveResult, error) {
			return ended(loopdomain.OutcomeDone), nil
		}
		r.attempt(t, runapp.Attempt{Run: admitted.Run, Lease: lease})
		release(t, r.fx, lease)

		runsBefore := r.runCount(t)
		if err := r.wakes().WakeOnFacts(ctx, branchWake(w), "wake-after-withdraw"); err != nil {
			t.Fatalf("WakeOnFacts: %v", err)
		}
		if got := r.runCount(t) - runsBefore; got != 0 {
			t.Fatalf("WakeOnFacts admitted %d follow-up runs after notice withdrawal, want 0", got)
		}
	})
}
