package data_test

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	environmentdata "github.com/mochyai/mochy/internal/environment/data"
	"github.com/mochyai/mochy/internal/environment/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/storetest"
	"github.com/mochyai/mochy/internal/store/storetest/matrix"
)

// TestPrimaryWorldUniquenessRacePG races 16 concurrent EnsureDefaultPrimary
// calls for the same owner: exactly one inserts, all 16 converge on the same
// world ID, and only one live primary exists in storage.
func TestPrimaryWorldUniquenessRacePG(t *testing.T) {
	t.Parallel()
	matrix.Run(t, []store.Migrations{environmentdata.Migrations()}, func(t *testing.T, db store.DB) {
		ctx := t.Context()
		repo := environmentdata.NewWorldsRepo(db)
		const workers = 16
		const raceOwner kernel.OwnerID = "owner-race-primary"

		start := make(chan struct{})
		type res struct {
			w       domain.World
			created bool
			err     error
		}
		results := make([]res, workers)
		var wg sync.WaitGroup
		for i := range workers {
			wg.Go(func() {
				w := makePrimaryWorld(fmt.Sprintf("w-race-%02d", i), raceOwner, t0)
				w.ContainerName = fmt.Sprintf("mochy-race-%02d", i)
				<-start
				got, created, err := repo.EnsureDefaultPrimary(ctx, w)
				results[i] = res{got, created, err}
			})
		}
		close(start)
		wg.Wait()

		var (
			createdCount int
			winnerID     string
		)
		for i, r := range results {
			if r.err != nil {
				t.Fatalf("worker %d failed: %v", i, r.err)
			}
			if r.created {
				createdCount++
			}
			if winnerID == "" {
				winnerID = r.w.ID
			} else if r.w.ID != winnerID {
				t.Fatalf("worker %d got %q, want converged %q", i, r.w.ID, winnerID)
			}
		}
		if createdCount != 1 {
			t.Fatalf("createdCount = %d, want 1", createdCount)
		}
		all, err := repo.ListByOwner(ctx, raceOwner, false)
		must(t, "list", err)
		if len(all) != 1 || all[0].ID != winnerID {
			t.Fatalf("stored worlds = %+v, want single %q", all, winnerID)
		}
	})
}

// TestProviderDaemonColdBindRacePG races concurrent cold-start provider daemon
// bindings: all workers claiming the winner's daemon ID succeed, while workers
// with a conflicting daemon ID receive ErrProviderDaemonMismatch.
func TestProviderDaemonColdBindRacePG(t *testing.T) {
	t.Parallel()
	matrix.Run(t, []store.Migrations{environmentdata.Migrations()}, func(t *testing.T, db store.DB) {
		ctx := t.Context()
		repo := environmentdata.NewProviderStateRepo(db)
		const workers = 12
		start := make(chan struct{})
		errs := make([]error, workers)
		ids := make([]string, workers)
		var wg sync.WaitGroup
		for i := range workers {
			wg.Go(func() {
				id := "daemon-A"
				if i%2 == 1 {
					id = "daemon-B"
				}
				ids[i] = id
				<-start
				_, errs[i] = repo.BindOrCheck(ctx, "docker-race", id, t0)
			})
		}
		close(start)
		wg.Wait()

		winner, err := repo.Get(ctx, "docker-race")
		must(t, "get winner", err)
		for i := range workers {
			if ids[i] == winner {
				if errs[i] != nil {
					t.Errorf("worker %d with winner %s failed: %v", i, winner, errs[i])
				}
			} else if !errors.Is(errs[i], domain.ErrProviderDaemonMismatch) {
				t.Errorf("worker %d with loser %s err = %v, want ErrProviderDaemonMismatch", i, ids[i], errs[i])
			}
		}
	})
}

// TestConcurrentAcquireHoldNoDeadlockPG stresses concurrent AcquireHold and
// ReleaseHold calls on the same primary world to prove the canonical
// environment_worlds-first exclusive lock order produces zero deadlocks.
func TestConcurrentAcquireHoldNoDeadlockPG(t *testing.T) {
	t.Parallel()
	matrix.Run(t, []store.Migrations{environmentdata.Migrations()}, func(t *testing.T, db store.DB) {
		ctx := t.Context()
		repo := environmentdata.NewWorldsRepo(db)
		w := makePrimaryWorld("w-nodeadlock", "owner-nd", t0)
		_, _, err := repo.CreateOrGet(ctx, w)
		must(t, "create", err)

		const workers = 12
		const rounds = 10
		start := make(chan struct{})
		var wg sync.WaitGroup
		errCh := make(chan error, workers*rounds)
		for i := range workers {
			wg.Go(func() {
				<-start
				for r := range rounds {
					key := fmt.Sprintf("run:w%d", i)
					att := fmt.Sprintf("att-%d-%d", i, r)
					at := t0.Add(time.Duration(r+1) * time.Second)
					h := domain.Hold{
						WorldID: w.ID, HoldKey: key, Kind: domain.HoldRun,
						PreventsSleep: true, Holder: fmt.Sprintf("proc-%d", i), AttemptID: att,
					}
					if _, err := repo.AcquireHold(ctx, w.ID, h, at); err != nil {
						errCh <- fmt.Errorf("worker %d round %d acquire: %w", i, r, err)
						return
					}
					if _, err := repo.ReleaseHold(ctx, w.ID, key, att, at.Add(500*time.Millisecond)); err != nil {
						errCh <- fmt.Errorf("worker %d round %d release: %w", i, r, err)
						return
					}
				}
			})
		}
		close(start)
		wg.Wait()
		close(errCh)
		for err := range errCh {
			t.Fatal(err)
		}
		holds, err := repo.ListHolds(ctx, w.ID)
		must(t, "list holds", err)
		if len(holds) != 0 {
			t.Fatalf("leftover holds = %+v", holds)
		}
	})
}

// TestSweepVsRunningHoldRacePG proves that TryStartStopIn's two-statement
// protocol (FOR UPDATE on environment_worlds, then a separate fresh-snapshot
// query on environment_world_holds) deterministically waits behind an in-flight
// AcquireHoldIn transaction on PostgreSQL and sees the newly committed hold
// rather than setting stopping_by on a busy world.
func TestSweepVsRunningHoldRacePG(t *testing.T) {
	t.Parallel()
	var lw storetest.LockWaits
	matrix.Run(t, []store.Migrations{environmentdata.Migrations()}, func(t *testing.T, db store.DB) {
		ctx := t.Context()
		repo := environmentdata.NewWorldsRepo(db)
		w := makePrimaryWorld("w-sweep-race", "owner-sr", t0)
		_, _, err := repo.CreateOrGet(ctx, w)
		must(t, "create", err)

		hold := domain.Hold{
			WorldID: w.ID, HoldKey: "run:race", Kind: domain.HoldRun,
			PreventsSleep: true, Holder: "proc-run", AttemptID: "att-race",
		}
		cutoff := t0.Add(time.Hour)

		if db.Engine() != store.EnginePG {
			// On SQLite, single-writer serialization orders AcquireHold before TryStartStop.
			_, err := repo.AcquireHold(ctx, w.ID, hold, t0.Add(time.Second))
			must(t, "acquire", err)
			res, err := repo.TryStartStop(ctx, w.ID, "proc-sweep", cutoff, true, cutoff)
			must(t, "try stop", err)
			if res.Started || !res.Busy || len(res.BlockingHolds) != 1 || res.BlockingHolds[0] != domain.HoldRun {
				t.Fatalf("sqlite stop result = %+v", res)
			}
			return
		}

		// PostgreSQL: deterministically hold the AcquireHoldIn Tx open while
		// TryStartStopIn blocks on SELECT ... FOR UPDATE.
		locked, release := make(chan struct{}), make(chan struct{})
		holdDone := make(chan error, 1)
		go func() {
			holdDone <- db.InTx(ctx, func(_ context.Context, tx store.Tx) error {
				if _, err := repo.AcquireHoldIn(tx, w.ID, hold, t0.Add(time.Second)); err != nil {
					return err
				}
				close(locked)
				<-release
				return nil
			})
		}()
		<-locked

		type stopOut struct {
			res environmentdata.StartStopResult
			err error
		}
		stopCh := make(chan stopOut, 1)
		go func() {
			var out environmentdata.StartStopResult
			err := db.InTx(lw.Watch(ctx), func(_ context.Context, tx store.Tx) error {
				r, err := repo.TryStartStopIn(tx, w.ID, "proc-sweep", cutoff, true, cutoff)
				if err != nil {
					return err
				}
				tx.OnCommit(func() { out = r })
				return nil
			})
			stopCh <- stopOut{out, err}
		}()

		lw.Await(t, 1)
		close(release)

		must(t, "hold tx", <-holdDone)
		got := <-stopCh
		must(t, "sweep tx", got.err)
		if got.res.Started || !got.res.Busy || len(got.res.BlockingHolds) != 1 || got.res.BlockingHolds[0] != domain.HoldRun {
			t.Fatalf("sweep saw %+v, want Started=false BlockingHolds=[run]", got.res)
		}
		after, err := repo.Get(ctx, w.ID)
		must(t, "get after", err)
		if after.StoppingBy != "" {
			t.Fatalf("stopping_by = %q, want empty", after.StoppingBy)
		}
	}, matrix.Wrap(lw.Wrap))
}

// TestTicketSingleUseRacePG races 16 concurrent ConsumeTicket calls against one
// ticket nonce: exactly one succeeds and the remaining 15 fail with ErrTicketInvalid.
func TestTicketSingleUseRacePG(t *testing.T) {
	t.Parallel()
	matrix.Run(t, []store.Migrations{environmentdata.Migrations()}, func(t *testing.T, db store.DB) {
		ctx := t.Context()
		repo := environmentdata.NewPreviewsRepo(db)

		tk := domain.PreviewTicket{
			Nonce: "nonce-race-1", PreviewID: "prev-race-1", Owner: "owner-tr",
			SessionID: "sess-race", ExpiresAt: t0.Add(time.Minute),
		}
		must(t, "create ticket", repo.CreateTicket(ctx, tk))

		const workers = 16
		start := make(chan struct{})
		var (
			won     atomic.Int32
			invalid atomic.Int32
			wg      sync.WaitGroup
			errCh   = make(chan error, workers)
		)
		for range workers {
			wg.Go(func() {
				<-start
				_, err := repo.ConsumeTicket(ctx, tk.Nonce, tk.PreviewID, t0.Add(5*time.Second))
				switch {
				case err == nil:
					won.Add(1)
				case errors.Is(err, domain.ErrTicketInvalid):
					invalid.Add(1)
				default:
					errCh <- err
				}
			})
		}
		close(start)
		wg.Wait()
		close(errCh)
		for err := range errCh {
			t.Fatalf("unexpected error: %v", err)
		}
		if won.Load() != 1 || invalid.Load() != workers-1 {
			t.Fatalf("won=%d invalid=%d, want 1 and %d", won.Load(), invalid.Load(), workers-1)
		}
	})
}
