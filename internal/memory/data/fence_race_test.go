package data_test

import (
	"context"
	"sync"
	"testing"

	"github.com/mochyai/mochy/internal/kernel"
	memorydata "github.com/mochyai/mochy/internal/memory/data"
	"github.com/mochyai/mochy/internal/memory/domain"
	"github.com/mochyai/mochy/internal/store"
)

// fenceRace runs each fn in its own goroutine, all released together, and
// returns their errors in order.
func fenceRace(fns ...func() error) []error {
	errs := make([]error, len(fns))
	start := make(chan struct{})
	var wg sync.WaitGroup
	for i, fn := range fns {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			errs[i] = fn()
		}()
	}
	close(start)
	wg.Wait()
	return errs
}

// Dispatchers racing for one owner's free slot, each in its own transaction:
// the slot admits exactly one librarian run.
func TestFenceSlotAdmitsOneRacer(t *testing.T) {
	t.Parallel()
	runMatrix(t, func(t *testing.T, db store.DB) {
		for round := range 3 {
			f := fenceFx(t, db)
			const n = 8
			runs := make([]kernel.RunID, n)
			won := make([]bool, n)
			fns := make([]func() error, n)
			for i := range fns {
				runs[i] = fenceRun("racer")
				fns[i] = func() error {
					return db.InTx(f.ctx(), func(_ context.Context, tx store.Tx) (err error) {
						v2 := memorydata.Binder(db)(tx).V2
						won[i], err = v2.TryAcquireActiveRun(f.owner, fenceScope, runs[i], domain.ActiveTarget{Branch: "b-src", ToSeq: 3}, 0)
						return err
					})
				}
			}
			var winners []kernel.RunID
			for i, err := range fenceRace(fns...) {
				must(t, "racer", err)
				if won[i] {
					winners = append(winners, runs[i])
				}
			}
			if len(winners) != 1 {
				t.Fatalf("round %d: winners %v, want exactly one", round, winners)
			}
			if st := f.state(); st.ActiveRunID != winners[0] {
				t.Fatalf("round %d: slot held by %q, winner %q", round, st.ActiveRunID, winners[0])
			}
		}
	})
}

// A reset racing the holder's RunEnded: whichever commits first, the source
// cursor never carries the holder's progress into the new epoch and the slot
// ends free.
func TestFenceResetRacingHolderEnd(t *testing.T) {
	t.Parallel()
	runMatrix(t, func(t *testing.T, db store.DB) {
		for round := range 6 {
			f := fenceFx(t, db)
			src := fenceBranch("src")
			fenceForeground(f, src)
			run := fenceRun("lib")
			if !fenceAcquire(f, run, domain.ActiveTarget{Branch: src, ToSeq: 7}, 0) {
				t.Fatalf("round %d: slot not acquired", round)
			}
			errs := fenceRace(
				func() error { return f.svc.Reset(f.ctx(), f.owner) },
				func() error { return fenceEnd(f, fenceLibrarian(f, run, true)) },
			)
			must(t, "reset", errs[0])
			must(t, "librarian end", errs[1])

			st := f.state()
			if st.ResetEpoch <= 0 || st.ActiveRunID != "" || st.FailCount != 0 {
				t.Fatalf("round %d: epoch %d slot %q fail %d", round, st.ResetEpoch, st.ActiveRunID, st.FailCount)
			}
			if c, ok := fenceCursor(f, src); ok && c.BranchUpToSeq != 0 {
				t.Fatalf("round %d: cursor advanced under the new epoch: %+v", round, c)
			}
		}
	})
}

// Reset succeeds with memory off and with nothing to reset; each completed
// reset advances the epoch atomically.
func TestFenceResetOffOrEmpty(t *testing.T) {
	t.Parallel()
	runMatrix(t, func(t *testing.T, db store.DB) {
		empty := newFx(t, db)
		must(t, "reset untouched owner", empty.svc.Reset(empty.ctx(), empty.owner))
		first := empty.state().ResetEpoch
		must(t, "reset again", empty.svc.Reset(empty.ctx(), empty.owner))
		if st := empty.state(); first != 1 || st.ResetEpoch != 2 || st.ActiveRunID != "" {
			t.Fatalf("untouched owner: epoch %d after one reset, state %+v after two; want each reset to advance it by one", first, st)
		}

		f := fenceFx(t, db)
		src := fenceBranch("src")
		fenceForeground(f, src)
		if !fenceAcquire(f, fenceRun("lib"), domain.ActiveTarget{Branch: src, ToSeq: 2}, 0) {
			t.Fatal("slot not acquired")
		}
		f.putCard(domain.GlobalCardsPrefix+"a.md", domain.Card{ID: "c-a", Title: "A", Summary: "a", Origin: domain.OriginBackground, UpdatedAt: start, Body: "a"})
		f.enable(false)
		must(t, "reset with memory off", f.svc.Reset(f.ctx(), f.owner))
		if st := f.state(); st.ResetEpoch <= 0 || st.ActiveRunID != "" || !st.Seeded {
			t.Fatalf("after reset with memory off: %+v", st)
		}
		if _, ok := f.getCard(domain.GlobalCardsPrefix + "a.md"); ok {
			t.Fatal("memory_cards not emptied")
		}
		if _, ok := fenceCursor(f, src); ok {
			t.Fatal("cursor survived the reset")
		}
	})
}

// Concurrent Reset calls serialize cleanly under LockScope and each advances
// reset_epoch without errors or lost updates.
func TestFenceConcurrentResetsSerialize(t *testing.T) {
	t.Parallel()
	runMatrix(t, func(t *testing.T, db store.DB) {
		f := fenceFx(t, db)
		f.putCard(domain.GlobalCardsPrefix+"a.md", domain.Card{ID: "c-a", Title: "A", Summary: "a", Origin: domain.OriginBackground, UpdatedAt: start, Body: "a"})
		errs := fenceRace(
			func() error { return f.svc.Reset(f.ctx(), f.owner) },
			func() error { return f.svc.Reset(f.ctx(), f.owner) },
			func() error { return f.svc.Reset(f.ctx(), f.owner) },
		)
		for i, err := range errs {
			must(t, "concurrent reset", err)
			_ = i
		}
		if st := f.state(); st.ResetEpoch != 3 || !st.Seeded {
			t.Fatalf("after 3 concurrent resets: epoch=%d seeded=%v, want 3 and true", st.ResetEpoch, st.Seeded)
		}
	})
}
