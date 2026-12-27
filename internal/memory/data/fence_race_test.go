package data_test

import (
	"context"
	"errors"
	"sync"
	"testing"

	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/memory/app"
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
			f, _ := fenceFx(t, db)
			const n = 8
			runs := make([]kernel.RunID, n)
			won := make([]bool, n)
			fns := make([]func() error, n)
			for i := range fns {
				runs[i] = fenceRun("racer")
				fns[i] = func() error {
					return db.InTx(f.ctx(), func(_ context.Context, tx store.Tx) (err error) {
						v2 := memorydata.Binder(db)(tx).V2
						won[i], err = v2.TryAcquireActiveRun(f.owner, fenceScope, runs[i], domain.ActiveTarget{Branch: "b-src", ToSeq: 3}, nil, 0)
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
			f, _ := fenceFx(t, db)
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
// reset advances the epoch.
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

		f, _ := fenceFx(t, db)
		src := fenceBranch("src")
		fenceForeground(f, src)
		if !fenceAcquire(f, fenceRun("lib"), domain.ActiveTarget{Branch: src, ToSeq: 2}, 0) {
			t.Fatal("slot not acquired")
		}
		f.putCard(domain.GlobalCardsPrefix+"a.md", domain.Card{ID: "c-a", Title: "A", Summary: "a", Origin: domain.OriginBackground, UpdatedAt: start, Body: "a"})
		f.enable(false)
		must(t, "reset with memory off", f.svc.Reset(f.ctx(), f.owner))
		if st := f.state(); st.ResetEpoch <= 0 || st.ActiveRunID != "" {
			t.Fatalf("after reset with memory off: %+v", st)
		}
		if _, ok := f.file(domain.GlobalCardsPrefix + "a.md"); ok {
			t.Fatal("memory root not emptied")
		}
		if _, ok := fenceCursor(f, src); ok {
			t.Fatal("cursor survived the reset")
		}
	})
}

// A reset requested while another reset of the owner is still emptying the
// root is refused with ErrBusy and changes nothing; once the first finishes,
// a reset runs again.
func TestFenceConcurrentResetIsBusy(t *testing.T) {
	t.Parallel()
	runMatrix(t, func(t *testing.T, db store.DB) {
		f, fc := fenceFx(t, db)
		f.putCard(domain.GlobalCardsPrefix+"busy.md", domain.Card{ID: "c-busy", Title: "Busy", Summary: "b", Origin: domain.OriginBackground, UpdatedAt: start, Body: "b"})
		entered, release := make(chan struct{}), make(chan struct{})
		var once sync.Once
		fc.onReconcile = func() {
			once.Do(func() {
				close(entered)
				<-release
			})
		}
		free := sync.OnceFunc(func() { close(release) })
		defer free()
		first := make(chan error, 1)
		go func() { first <- f.svc.Reset(f.ctx(), f.owner) }()
		<-entered

		during := f.state().ResetEpoch
		if err := f.svc.Reset(f.ctx(), f.owner); !errors.Is(err, app.ErrBusy) {
			t.Fatalf("second reset = %v, want ErrBusy", err)
		}
		if st := f.state(); during <= 0 || st.ResetEpoch != during {
			t.Fatalf("busy reset moved the epoch from %d to %d", during, st.ResetEpoch)
		}
		free()
		must(t, "first reset", <-first)

		done := f.state().ResetEpoch
		must(t, "reset after the first finished", f.svc.Reset(f.ctx(), f.owner))
		if st := f.state(); st.ResetEpoch <= done {
			t.Fatalf("epoch %d after a completed reset, was %d", st.ResetEpoch, done)
		}
	})
}
