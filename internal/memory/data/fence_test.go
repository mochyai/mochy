package data_test

import (
	"context"
	"errors"
	"testing"
	"time"

	agentdomain "github.com/mochyai/mochy/internal/agent/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/memory/app"
	"github.com/mochyai/mochy/internal/memory/domain"
	rundomain "github.com/mochyai/mochy/internal/run/domain"
	"github.com/mochyai/mochy/internal/store"
	workapp "github.com/mochyai/mochy/internal/work/app"
	workdomain "github.com/mochyai/mochy/internal/work/domain"
)

const fenceScope = domain.DefaultScopeID

func fenceFx(t *testing.T, db store.DB) *fx {
	f := newFx(t, db)
	f.enable(true)
	return f
}

func fenceBranch(name string) kernel.BranchID { return kernel.BranchID("b-" + name + "-" + uniq()) }
func fenceRun(name string) kernel.RunID       { return kernel.RunID("r-" + name + "-" + uniq()) }

// fenceEnd delivers e to memory inside one RunEnded Tx.
func fenceEnd(f *fx, e rundomain.RunEnded) error {
	return f.db.InTx(f.ctx(), func(ctx context.Context, tx store.Tx) error {
		return f.svc.OnRunEnded(ctx, tx, e)
	})
}

// fenceForeground ends a successful foreground run on b: b gets a due cursor
// and the owner a scheduled maintain item.
func fenceForeground(f *fx, b kernel.BranchID) {
	f.t.Helper()
	must(f.t, "foreground end", fenceEnd(f, rundomain.RunEnded{
		Run: fenceRun("fg"), Owner: f.owner, Branch: b, Kind: rundomain.KindUser, Succeeded: true,
	}))
}

func maintEnded(owner kernel.OwnerID, b kernel.BranchID, run kernel.RunID, _ string, ok bool) rundomain.RunEnded {
	return rundomain.RunEnded{
		Run: run, Owner: owner, Branch: b,
		Kind: rundomain.KindMemoryMaintenance, Succeeded: ok,
		Hidden: true,
		Source: agentdomain.PresetRef{Kind: agentdomain.RefBuiltin, ID: rundomain.MaintenancePresetID},
	}
}

func fenceLibrarian(f *fx, run kernel.RunID, ok bool) rundomain.RunEnded {
	return maintEnded(f.owner, kernel.BranchID("b-lib-"+string(run)), run, "m", ok)
}

// fenceAcquire is the dispatch step: run claims the slot for target under epoch.
func fenceAcquire(f *fx, run kernel.RunID, target domain.ActiveTarget, epoch int64) bool {
	f.t.Helper()
	var won bool
	f.inTx(func(_ context.Context, _ store.Tx, r app.Repos) (err error) {
		won, err = r.V2.TryAcquireActiveRun(f.owner, fenceScope, run, target, epoch)
		return err
	})
	return won
}

func fenceCursor(f *fx, b kernel.BranchID) (domain.Cursor, bool) {
	f.t.Helper()
	var (
		c  domain.Cursor
		ok bool
	)
	f.inTx(func(_ context.Context, _ store.Tx, r app.Repos) (err error) {
		c, ok, err = r.V2.GetCursor(f.owner, fenceScope, b)
		return err
	})
	return c, ok
}

// fenceMaintainDue is the due time of the owner's one live maintain item.
func fenceMaintainDue(f *fx) time.Time {
	f.t.Helper()
	live := f.live(app.KindMaintain)
	if len(live) != 1 {
		f.t.Fatalf("live maintain items = %d, want 1", len(live))
	}
	it, _, err := f.work.Get(f.ctx(), workapp.RefID(live[0].ID))
	must(f.t, "get maintain item", err)
	return it.Due()
}

// fenceCleanup is the cleanup task enqueued for run.
func fenceCleanup(f *fx, run kernel.RunID) app.Task {
	f.t.Helper()
	it, _, err := f.work.Get(f.ctx(), workapp.RefKey(app.KindCleanup, workdomain.DedupeKey(run)))
	must(f.t, "cleanup item of "+string(run), err)
	task, err := app.ParseTask(it.Payload())
	must(f.t, "parse cleanup", err)
	return task
}

// The run holding the slot that succeeds commits the slot's target as the
// source cursor's progress, frees the slot, clears failure backoff and queues
// the cleanup of its temporary branch.
func TestFenceHolderSuccessCommitsSlotTarget(t *testing.T) {
	t.Parallel()
	runMatrix(t, func(t *testing.T, db store.DB) {
		f := fenceFx(t, db)
		src := fenceBranch("src")
		fenceForeground(f, src)
		f.inTx(func(_ context.Context, _ store.Tx, r app.Repos) error {
			_, err := r.V2.RecordRunFailure(f.owner, fenceScope, f.clock.Now().Add(time.Minute), f.clock.Now())
			return err
		})
		run := fenceRun("lib")
		if !fenceAcquire(f, run, domain.ActiveTarget{Branch: src, ToSeq: 7}, 0) {
			t.Fatal("free slot not acquired")
		}
		if fenceAcquire(f, fenceRun("other"), domain.ActiveTarget{Branch: src, ToSeq: 9}, 0) {
			t.Fatal("a second run took a held slot")
		}
		e := fenceLibrarian(f, run, true)
		must(t, "librarian end", fenceEnd(f, e))

		if c, ok := fenceCursor(f, src); !ok || c.BranchUpToSeq != 7 || c.DueAt != nil {
			t.Fatalf("source cursor = %+v (found %v), want up to 7 and not due", c, ok)
		}
		st := f.state()
		if st.ActiveRunID != "" || st.Active != (domain.ActiveTarget{}) {
			t.Fatalf("slot not cleared: %q %+v", st.ActiveRunID, st.Active)
		}
		if st.FailCount != 0 || st.BackoffUntil != nil || st.LastRunAt == nil {
			t.Fatalf("backoff not cleared: fail %d backoff %v last run %v", st.FailCount, st.BackoffUntil, st.LastRunAt)
		}
		if task := fenceCleanup(f, run); !task.Succeeded || task.Branch != e.Branch || task.Epoch != 0 {
			t.Fatalf("cleanup task = %+v", task)
		}
	})
}

// A run a reset overtook no longer holds the slot: it moves no cursor and
// leaves the slot, target and failure count of the new epoch as they are.
func TestFenceOvertakenRunMovesNothing(t *testing.T) {
	t.Parallel()
	runMatrix(t, func(t *testing.T, db store.DB) {
		f := fenceFx(t, db)
		src := fenceBranch("src")
		fenceForeground(f, src)
		old := fenceRun("old")
		if !fenceAcquire(f, old, domain.ActiveTarget{Branch: src, ToSeq: 7}, 0) {
			t.Fatal("free slot not acquired")
		}
		must(t, "reset", f.svc.Reset(f.ctx(), f.owner))
		st := f.state()
		if st.ResetEpoch != 1 || st.ActiveRunID != "" || st.Active != (domain.ActiveTarget{}) {
			t.Fatalf("after reset: epoch %d slot %q %+v", st.ResetEpoch, st.ActiveRunID, st.Active)
		}
		epoch := st.ResetEpoch
		if fenceAcquire(f, fenceRun("stale"), domain.ActiveTarget{Branch: src, ToSeq: 7}, 0) {
			t.Fatal("a dispatch prepared before the reset took the slot")
		}

		fenceForeground(f, src)
		cur := fenceRun("cur")
		target := domain.ActiveTarget{Branch: src, ToSeq: 3}
		if !fenceAcquire(f, cur, target, epoch) {
			t.Fatal("slot not acquired under the new epoch")
		}
		must(t, "overtaken success", fenceEnd(f, fenceLibrarian(f, old, true)))
		must(t, "overtaken failure", fenceEnd(f, fenceLibrarian(f, fenceRun("gone"), false)))

		if c, ok := fenceCursor(f, src); !ok || c.BranchUpToSeq != 0 || c.ResetEpoch != epoch {
			t.Fatalf("source cursor = %+v (found %v), want untouched under epoch %d", c, ok, epoch)
		}
		st = f.state()
		if st.ResetEpoch != epoch || st.ActiveRunID != cur || st.Active != target {
			t.Fatalf("new slot disturbed: epoch %d slot %q %+v", st.ResetEpoch, st.ActiveRunID, st.Active)
		}
		if st.FailCount != 0 || st.BackoffUntil != nil {
			t.Fatalf("overtaken failure backed off: fail %d backoff %v", st.FailCount, st.BackoffUntil)
		}
		if task := fenceCleanup(f, old); task.Succeeded || task.Epoch != epoch {
			t.Fatalf("overtaken cleanup task = %+v", task)
		}
	})
}

// A failed holder frees the slot, counts the failure and backs off
// exponentially; the next maintain pass is not due before the backoff ends.
func TestFenceHolderFailureBacksOff(t *testing.T) {
	t.Parallel()
	runMatrix(t, func(t *testing.T, db store.DB) {
		f := fenceFx(t, db)
		src := fenceBranch("src")
		fenceForeground(f, src)
		f.advance(domain.IdleDelay + time.Minute)
		for i := int64(1); i <= 3; i++ {
			run := fenceRun("lib")
			if !fenceAcquire(f, run, domain.ActiveTarget{Branch: src, ToSeq: 5}, 0) {
				t.Fatalf("failure %d: slot not acquired", i)
			}
			now := f.clock.Now()
			must(t, "librarian failure", fenceEnd(f, fenceLibrarian(f, run, false)))

			st := f.state()
			want := now.Add(domain.BackoffBase << (i - 1))
			if st.ActiveRunID != "" || st.FailCount != i || st.BackoffUntil == nil || !st.BackoffUntil.Equal(want) {
				t.Fatalf("failure %d: slot %q fail %d backoff %v, want backoff %v", i, st.ActiveRunID, st.FailCount, st.BackoffUntil, want)
			}
			if due := fenceMaintainDue(f); due.Before(want) {
				t.Fatalf("failure %d: maintain due %v before backoff %v", i, due, want)
			}
			if _, ok := f.claim(app.KindMaintain); ok {
				t.Fatalf("failure %d: maintain claimable inside backoff", i)
			}
			if c, ok := fenceCursor(f, src); !ok || c.BranchUpToSeq != 0 {
				t.Fatalf("failure %d: cursor moved: %+v", i, c)
			}
			if task := fenceCleanup(f, run); task.Succeeded {
				t.Fatalf("failure %d: cleanup marked succeeded", i)
			}
		}
	})
}

// Hidden maintenance writes and deletes commit only while their run holds
// memory_state.active_run_id under LockScope: another run, a run that ended,
// and a run a reset overtook are all refused with ErrCardConflict.
func TestFenceHiddenCardWriteFollowsActiveSlot(t *testing.T) {
	t.Parallel()
	runMatrix(t, func(t *testing.T, db store.DB) {
		f := fenceFx(t, db)
		raw, err := domain.FormatCard(domain.Card{
			ID: "c-slot", Title: "Slot", Summary: "slot test", Origin: domain.OriginBackground, UpdatedAt: start, Body: "body",
		})
		must(t, "format card", err)
		rel := domain.GlobalCardsPrefix + "slot.md"

		tryWrite := func(run kernel.RunID, expected string) (string, error) {
			res, err := f.cards.Write(f.ctx(), app.WriteCardReq{
				Owner: f.owner, RunID: run, Hidden: true, RelPath: rel, Content: string(raw), ExpectedHash: expected,
			})
			return res.Card.ContentHash, err
		}

		src := fenceBranch("src")
		run, other := fenceRun("lib"), fenceRun("other")
		if _, err := tryWrite(run, ""); !errors.Is(err, domain.ErrCardConflict) {
			t.Fatalf("write without slot = %v, want ErrCardConflict", err)
		}
		if !fenceAcquire(f, run, domain.ActiveTarget{Branch: src, ToSeq: 2}, 0) {
			t.Fatal("slot not acquired")
		}
		hash, err := tryWrite(run, "")
		must(t, "holder create", err)
		if _, err := tryWrite(other, hash); !errors.Is(err, domain.ErrCardConflict) {
			t.Fatalf("non-holder write = %v, want ErrCardConflict", err)
		}
		must(t, "librarian end", fenceEnd(f, fenceLibrarian(f, run, true)))
		if _, err := tryWrite(run, hash); !errors.Is(err, domain.ErrCardConflict) {
			t.Fatalf("write after end = %v, want ErrCardConflict", err)
		}

		next := fenceRun("lib2")
		if !fenceAcquire(f, next, domain.ActiveTarget{Branch: src, ToSeq: 4}, 0) {
			t.Fatal("slot not acquired again")
		}
		hash2, err := tryWrite(next, hash)
		must(t, "next holder replace", err)
		must(t, "reset", f.svc.Reset(f.ctx(), f.owner))
		if _, err := tryWrite(next, hash2); !errors.Is(err, domain.ErrCardConflict) {
			t.Fatalf("write after reset = %v, want ErrCardConflict", err)
		}
		if err := f.cards.Delete(f.ctx(), app.DeleteCardReq{
			Owner: f.owner, RunID: next, Hidden: true, RelPath: rel, ExpectedHash: hash2,
		}); !errors.Is(err, domain.ErrCardConflict) {
			t.Fatalf("delete after reset = %v, want ErrCardConflict", err)
		}
	})
}
