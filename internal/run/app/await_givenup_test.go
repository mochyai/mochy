package app_test

import (
	"context"
	"errors"
	"testing"

	activitydata "github.com/mochyai/mochy/internal/activity/data"
	envapp "github.com/mochyai/mochy/internal/environment/app"
	execapp "github.com/mochyai/mochy/internal/execution/app"
	execdomain "github.com/mochyai/mochy/internal/execution/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/run/worker"
	"github.com/mochyai/mochy/internal/store"
	workapp "github.com/mochyai/mochy/internal/work/app"
	workdomain "github.com/mochyai/mochy/internal/work/domain"
)

// giveUp runs, in one Tx, what work's give-up of in's item after a lost
// holder runs: execution's attempt-end hook, then the tools.await terminal
// hook.
func giveUp(t *testing.T, d fx, in workapp.AttemptInput) {
	t.Helper()
	hook := worker.AwaitGivenUpTerminal(awaitJob(d.Stores, execapp.NewToolExecs(d.Exec), nil, d.Exec), nil)
	it, _, err := d.Work.Get(ctx, workapp.RefID(in.ItemID))
	if err != nil {
		t.Fatal(err)
	}
	err = d.DB.InTx(ctx, func(ctx context.Context, tx store.Tx) error {
		item := workdomain.ItemID(in.ItemID)
		if err := d.Exec.Abandon(ctx, d.Exec.Unit(tx), execapp.AttemptEnd{Item: item, Lease: in.Lease, Final: true, Lost: true}); err != nil {
			return err
		}
		return hook(ctx, tx, it, workdomain.ItemTerminated{}, in.Lease)
	})
	if err != nil {
		t.Fatal(err)
	}
}

// A background call whose tools.await item work gave up after losing its
// holder ends interrupted, and its notice reads the same text as its end,
// in the Tx that ends it; a pending stop does not change the words, and a
// second give-up writes nothing (old TestExecutionEndReadsTheSameInNoticeAndEnd,
// TestBackgroundRecoveryOnlyExpiresAbandonedOwner).
func TestGivenUpNoticeReadsAsTheEnd(t *testing.T) {
	t.Parallel()
	for _, stopped := range []bool{false, true} {
		one(t, func(t *testing.T, d fx) {
			w, exec, in := awaiting(t, d)
			// The holder opened its gen before it stopped responding, as
			// the tools.await job does first.
			if _, err := d.Exec.OpenToolStream(ctx, exec, in.Lease); err != nil {
				t.Fatal(err)
			}
			if stopped {
				if _, err := d.Exec.Cancel(ctx, execapp.CancelCmd{Owner: owner, ID: exec, Reason: execdomain.UserStop}); err != nil {
					t.Fatal(err)
				}
			}
			clearWake(t, d, branchWake(w))
			for range 2 {
				giveUp(t, d, in)
			}
			lost := execdomain.LostOutcome(exec, "shell").Reason
			e := execution(t, d, exec)
			if e.Outcome().Status != execdomain.Interrupted || e.Outcome().Reason != lost {
				t.Fatalf("end %+v; want interrupted with the notice text", e.Outcome())
			}
			if e.State() != execdomain.StateDelivered || e.Route() != execdomain.ToInbox {
				t.Fatalf("exec %s via %s; want delivered to the inbox", e.State(), e.Route())
			}
			ns := notices(t, d, w.Branch)
			if len(ns) != 1 || ns[0].Content().Text != lost || ns[0].Content().Notice.Status != "interrupted" ||
				ns[0].Content().Notice.Source != "background_task:"+string(exec) {
				t.Fatalf("notices %+v; want one with the end's text", ns)
			}
			if !wakeQueued(t, d, branchWake(w)) {
				t.Fatal("the notice woke no run.wake")
			}
		})
	}
}

// A call its own completion delivered gets no second notice from a later
// give-up.
func TestGivenUpAfterCompletionWritesNothing(t *testing.T) {
	t.Parallel()
	one(t, func(t *testing.T, d fx) {
		w, exec, in := awaiting(t, d)
		if err := complete(d, w, exec, in, "done", false); err != nil {
			t.Fatal(err)
		}
		giveUp(t, d, in)
		if ns := notices(t, d, w.Branch); len(ns) != 1 || ns[0].Content().Text != "done" {
			t.Fatalf("notices %+v", ns)
		}
	})
}

// A background task's end moves its tree's version, so the client rereads
// the task list; a repeated end moves nothing (old
// TestOnlyListedEndsInvalidateTheConversation, TestBackgroundTaskChangesPublishOnCommit).
func TestAwaitCompleteMovesTheTreeVersion(t *testing.T) {
	t.Parallel()
	one(t, func(t *testing.T, d fx) {
		w, exec, in := awaiting(t, d)
		before := treeVersion(t, d, w.Tree)
		for range 2 {
			if err := complete(d, w, exec, in, "done", false); err != nil {
				t.Fatal(err)
			}
		}
		if got := treeVersion(t, d, w.Tree); got != before+1 {
			t.Fatalf("version %d after two ends from %d; want one move", got, before)
		}
	})
}

// treeVersion is tree's activity version.
func treeVersion(t *testing.T, d fx, tree kernel.TreeID) kernel.Seq {
	t.Helper()
	ss, err := activitydata.New(d.DB).Stamps(ctx, owner)
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range ss {
		if s.Tree == tree {
			return s.Version
		}
	}
	t.Fatalf("no stamp for %s in %+v", tree, ss)
	return 0
}

type failingSettlementUnit struct {
	execapp.Unit
	err error
}

func (u failingSettlementUnit) Executions() execapp.ExecutionRepo {
	return failingSettlementExecs{ExecutionRepo: u.Unit.Executions(), err: u.err}
}

type failingSettlementExecs struct {
	execapp.ExecutionRepo
	err error
}

func (r failingSettlementExecs) Settlement(context.Context, kernel.ExecID) (execapp.Settlement, error) {
	return execapp.Settlement{}, r.err
}

// TestGivenUpPropagatesSettlementError verifies that GivenUpIn propagates
// non-ErrNotFound errors from Settlement instead of skipping hold release and
// committing terminal delivery with a leaked sandbox hold.
func TestGivenUpPropagatesSettlementError(t *testing.T) {
	t.Parallel()
	one(t, func(t *testing.T, d fx) {
		_, _, in := awaiting(t, d)
		settleErr := errors.New("settlement read failed")
		execSvc, err := execapp.New(execapp.Deps{
			Tx:      d.DB,
			Bind:    func(tx store.Tx) execapp.Unit { return failingSettlementUnit{Unit: d.Exec.Unit(tx), err: settleErr} },
			Leases:  d.DB.Leases(),
			Holds:   d.DB.Process(),
			Batcher: d.ExecStore.Batcher(),
			Tail:    d.ExecStore,
			Hints:   d.DB.Hints(),
			Work:    d.Stores.Work,
			Clock:   d.Clock,
			Runs:    d.ExecStore.Runs(),
		})
		if err != nil {
			t.Fatal(err)
		}
		stores := d.Stores
		stores.Exec = execSvc
		stores.WorldHolds = func(store.Tx) envapp.TxHolds { return envapp.TxHolds{} }
		aw := awaitJob(stores, execapp.NewToolExecs(execSvc), nil, execSvc)
		err = d.DB.InTx(ctx, func(ctx context.Context, tx store.Tx) error {
			return aw.GivenUpIn(ctx, tx, in.ItemID)
		})
		if !errors.Is(err, settleErr) {
			t.Fatalf("GivenUpIn err = %v, want %v", err, settleErr)
		}
	})
}
