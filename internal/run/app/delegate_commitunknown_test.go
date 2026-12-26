package app_test

import (
	"context"
	"encoding/json"
	"fmt"
	"sync/atomic"
	"testing"
	"time"

	execdomain "github.com/mochyai/mochy/internal/execution/domain"
	"github.com/mochyai/mochy/internal/kernel"
	runapp "github.com/mochyai/mochy/internal/run/app"
	loop "github.com/mochyai/mochy/internal/run/app/loop"
	ldomain "github.com/mochyai/mochy/internal/run/domain/loop"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/storetest"
	"github.com/mochyai/mochy/internal/store/storetest/matrix"
	"github.com/mochyai/mochy/internal/testkit/logicalclock"
	"github.com/mochyai/mochy/internal/tool"
)

// countingTx wraps a Transactor and counts every execution of an InTx closure
// (including retries/redos after ErrCommitUnknown).
type countingTx struct {
	inner store.Transactor
	runs  atomic.Int32
}

func (c *countingTx) InTx(ctx context.Context, fn func(context.Context, store.Tx) error, opts ...store.TxOption) error {
	return c.inner.InTx(ctx, func(ctx context.Context, tx store.Tx) error {
		c.runs.Add(1)
		return fn(ctx, tx)
	}, opts...)
}

// TestAdmitChildrenCommitUnknownIdempotent verifies that when admitChildrenOnce
// commits and its COMMIT acknowledgement is lost (ErrCommitUnknown), the fenced
// redo succeeds idempotently across both SQLite and PostgreSQL without:
//  1. shifting or dropping the foreground window deadline (StartedAt + FgWindow),
//  2. duplicating turns or failing StartIn on a QueueIfBusy session follow-up,
//  3. failing StartIn on a refused child (rejectChildIn) or SendMessage (queueReceiptIn).
func TestAdmitChildrenCommitUnknownIdempotent(t *testing.T) {
	t.Parallel()
	unknownErr := fmt.Errorf("%w: connection lost at COMMIT", store.ErrCommitUnknown)

	t.Run("foreground child preserves persisted StartedAt plus FgWindow", func(t *testing.T) {
		t.Parallel()
		f := &storetest.CommitFault{}
		matrix.Run(t, migrations, func(t *testing.T, db store.DB) {
			r := newRig(t, newDepsAs(t, db, nil))
			w := answered(t, r.fx, "parent-fg")
			parent, lease := w.Ref.Run, w.Ref.Lease
			park := delegationPark(t, parent, "c1")
			childExec := park.Outcome.Delegations[0].Exec
			r.drive = func(loop.DriveInput) (loop.DriveResult, error) { return park, nil }

			clk := logicalclock.New(time.Now())
			deps := withClock(r.attemptDeps(), clk)
			ctxCounter := &countingTx{inner: deps.Stores.Tx}
			deps.Stores.Tx = ctxCounter
			a := runapp.NewAttempts(deps)

			beforeFaults := f.Failed()
			var faulted atomic.Int32
			// Advance the process clock by 30s between committed Attempt 1 and
			// the ErrCommitUnknown redo so any clock-based fallback would drift.
			fctx := f.Once(t.Context(), unknownErr, true, func() {
				faulted.Add(1)
				if execution(t, r.fx, childExec) == nil {
					t.Errorf("CommitFault fired before admitChildrenOnce committed %s", childExec)
				}
				clk.AdvanceTo(clk.Now().Add(30 * time.Second))
			})
			res, err := a.RunAttempt(fctx, runapp.Attempt{Run: parent, Lease: lease})
			if err != nil || res.Kind != runapp.ResultWait {
				t.Fatalf("RunAttempt under ErrCommitUnknown = %+v, %v; want ResultWait", res, err)
			}
			if faulted.Load() != 1 || f.Failed() != beforeFaults+1 {
				t.Fatalf("faulted=%d failed=%d (before %d), want exactly 1 fault on admitChildrenOnce", faulted.Load(), f.Failed(), beforeFaults)
			}
			if got := ctxCounter.runs.Load(); got != 2 {
				t.Fatalf("admitChildrenOnce InTx closure runs = %d, want 2 (initial commit + ErrCommitUnknown redo)", got)
			}
			if r.runCount(t) != 2 {
				t.Fatalf("run count = %d, want 2 (no duplicate child run)", r.runCount(t))
			}
			child := execution(t, r.fx, childExec)
			wantNext := child.StartedAt().Add(r.run(t, parent).Config.FgWindow)
			if !res.Next.Equal(wantNext) {
				t.Fatalf("park Next = %v, want original persisted deadline %v", res.Next, wantNext)
			}

			// Re-parking when childPlans finds the child already exists (len(steps)==0)
			// must also preserve the persisted foreground deadline scoped to calls.
			res2, err := a.RunAttempt(t.Context(), runapp.Attempt{Run: parent, Lease: lease})
			if err != nil || res2.Kind != runapp.ResultWait {
				t.Fatalf("second park = %+v, %v; want ResultWait", res2, err)
			}
			if !res2.Next.Equal(wantNext) {
				t.Fatalf("second park Next = %v, want persisted deadline %v", res2.Next, wantNext)
			}
		}, matrix.Fault(f))
	})

	t.Run("QueueIfBusy follow-up does not queue duplicate turn or fail StartIn", func(t *testing.T) {
		t.Parallel()
		f := &storetest.CommitFault{}
		matrix.Run(t, migrations, func(t *testing.T, db store.DB) {
			r := newRig(t, newDepsAs(t, db, nil))
			parent := answered(t, r.fx, "parent-follow")
			child := spawn(t, r, parent, runapp.DelegationIntent{Task: "first task", Title: "Child"})
			finishSubagentRun(t, r, child, "first answer")

			p := followPark(t, r, parent, child, false)
			followID := p.Outcome.Delegations[0].Exec
			beforeRuns := r.runCount(t)
			deps := r.attemptDeps()
			ctxCounter := &countingTx{inner: deps.Stores.Tx}
			deps.Stores.Tx = ctxCounter
			a := runapp.NewAttempts(deps)

			beforeFaults := f.Failed()
			var faulted atomic.Int32
			fctx := f.Once(t.Context(), unknownErr, true, func() {
				faulted.Add(1)
				if execution(t, r.fx, followID) == nil {
					t.Errorf("CommitFault fired before admitChildrenOnce committed %s", followID)
				}
			})
			res, err := a.RunAttempt(fctx, runapp.Attempt{Run: parent.Ref.Run, Lease: parent.Ref.Lease})
			if err != nil || res.Kind != runapp.ResultWait {
				t.Fatalf("follow-up under ErrCommitUnknown = %+v, %v; want ResultWait", res, err)
			}
			if faulted.Load() != 1 || f.Failed() != beforeFaults+1 {
				t.Fatalf("faulted=%d failed=%d (before %d), want exactly 1 fault", faulted.Load(), f.Failed(), beforeFaults)
			}
			if got := ctxCounter.runs.Load(); got != 2 {
				t.Fatalf("admitChildrenOnce InTx closure runs = %d, want 2", got)
			}
			if r.runCount(t) != beforeRuns+1 {
				t.Fatalf("run count = %d, want %d", r.runCount(t), beforeRuns+1)
			}
			if pending := r.pendingTurns(t, child.Branch); pending != 0 {
				t.Fatalf("pending turns on child branch = %d, want 0 (must not enqueue duplicate turn)", pending)
			}
			followExec := execution(t, r.fx, followID)
			if followExec == nil || followExec.Kind() != execdomain.KindRun {
				t.Fatalf("follow-up exec = %+v, want KindRun", followExec)
			}
			wantNext := followExec.StartedAt().Add(r.run(t, parent.Ref.Run).Config.FgWindow)
			if !res.Next.Equal(wantNext) {
				t.Fatalf("follow-up Next = %v, want %v", res.Next, wantNext)
			}
		}, matrix.Fault(f))
	})

	t.Run("refused child rejectChildIn idempotent on ErrCommitUnknown", func(t *testing.T) {
		t.Parallel()
		f := &storetest.CommitFault{}
		matrix.Run(t, migrations, func(t *testing.T, db store.DB) {
			r := newRig(t, newDepsAs(t, db, nil))
			parent := answered(t, r.fx, "parent-refuse")
			p := parkOn(t, parent.Ref.Run, "bad-follow", runapp.DelegationIntent{
				Task:    "missing session",
				Session: kernel.BranchID("b-does-not-exist"),
			})
			refusedID := p.Outcome.Delegations[0].Exec
			r.drive = func(loop.DriveInput) (loop.DriveResult, error) { return p, nil }
			deps := r.attemptDeps()
			ctxCounter := &countingTx{inner: deps.Stores.Tx}
			deps.Stores.Tx = ctxCounter
			a := runapp.NewAttempts(deps)

			beforeFaults := f.Failed()
			var faulted atomic.Int32
			fctx := f.Once(t.Context(), unknownErr, true, func() {
				faulted.Add(1)
				if execution(t, r.fx, refusedID) == nil {
					t.Errorf("CommitFault fired before rejectChildIn committed %s", refusedID)
				}
			})
			res, err := a.RunAttempt(fctx, runapp.Attempt{Run: parent.Ref.Run, Lease: parent.Ref.Lease})
			if err != nil || res.Kind != runapp.ResultWait {
				t.Fatalf("refused child under ErrCommitUnknown = %+v, %v; want ResultWait", res, err)
			}
			if faulted.Load() != 1 || f.Failed() != beforeFaults+1 {
				t.Fatalf("faulted=%d failed=%d (before %d), want exactly 1 fault", faulted.Load(), f.Failed(), beforeFaults)
			}
			if got := ctxCounter.runs.Load(); got != 2 {
				t.Fatalf("admitChildrenOnce InTx closure runs = %d, want 2", got)
			}
			e := execution(t, r.fx, refusedID)
			if e == nil || e.Kind() != execdomain.KindTool || !e.IsEnded() || e.Outcome().Status != execdomain.Failed {
				t.Fatalf("refusal exec = %+v, want failed KindTool", e)
			}
		}, matrix.Fault(f))
	})

	t.Run("SendMessage queueReceiptIn idempotent on ErrCommitUnknown", func(t *testing.T) {
		t.Parallel()
		f := &storetest.CommitFault{}
		matrix.Run(t, migrations, func(t *testing.T, db store.DB) {
			r := newRig(t, newDepsAs(t, db, nil))
			parent := answered(t, r.fx, "parent-msg")
			peer := answered(t, r.fx, "peer-msg")
			intent, err := json.Marshal(runapp.MessageIntent{To: peer.Branch, Message: "hello peer", Call: "call-msg"})
			if err != nil {
				t.Fatal(err)
			}
			execID := kernel.DeriveExecID(string(parent.Ref.Run), kernel.Pos{Round: 1})
			p := loop.DriveResult{
				Kind: loop.Parked,
				Outcome: ldomain.AttemptOutcome{
					Delegations: []tool.Deferred{{
						Kind:   tool.DeferSessionMessage,
						Pos:    tool.Pos{Path: "msg-1", Index: 0},
						Exec:   execID,
						Intent: intent,
					}},
				},
			}
			r.drive = func(loop.DriveInput) (loop.DriveResult, error) { return p, nil }
			deps := r.attemptDeps()
			ctxCounter := &countingTx{inner: deps.Stores.Tx}
			deps.Stores.Tx = ctxCounter
			a := runapp.NewAttempts(deps)

			beforeFaults := f.Failed()
			var faulted atomic.Int32
			fctx := f.Once(t.Context(), unknownErr, true, func() {
				faulted.Add(1)
				if execution(t, r.fx, execID) == nil {
					t.Errorf("CommitFault fired before queueReceiptIn committed %s", execID)
				}
			})
			res, err := a.RunAttempt(fctx, runapp.Attempt{Run: parent.Ref.Run, Lease: parent.Ref.Lease})
			if err != nil || res.Kind != runapp.ResultWait {
				t.Fatalf("SendMessage under ErrCommitUnknown = %+v, %v; want ResultWait", res, err)
			}
			if faulted.Load() != 1 || f.Failed() != beforeFaults+1 {
				t.Fatalf("faulted=%d failed=%d (before %d), want exactly 1 fault", faulted.Load(), f.Failed(), beforeFaults)
			}
			if got := ctxCounter.runs.Load(); got != 2 {
				t.Fatalf("admitChildrenOnce InTx closure runs = %d, want 2", got)
			}
			e := execution(t, r.fx, execID)
			if e == nil || e.Kind() != execdomain.KindTool || !e.IsEnded() || e.Outcome().Status != execdomain.Completed {
				t.Fatalf("SendMessage receipt exec = %+v, want completed KindTool", e)
			}
			if pending := r.pendingTurns(t, peer.Branch); pending != 1 {
				t.Fatalf("peer pending turns = %d, want 1", pending)
			}
		}, matrix.Fault(f))
	})
}
