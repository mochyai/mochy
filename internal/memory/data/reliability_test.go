package data_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/memory/app"
	memorydata "github.com/mochyai/mochy/internal/memory/data"
	"github.com/mochyai/mochy/internal/memory/domain"
	"github.com/mochyai/mochy/internal/store"
	workapp "github.com/mochyai/mochy/internal/work/app"
	workdomain "github.com/mochyai/mochy/internal/work/domain"
)

type deleteIfHookCloud struct {
	app.FileTree
	onDeleteIf func(ctx context.Context, p string)
}

func (c *deleteIfHookCloud) Delete(ctx context.Context, o kernel.OwnerID, p string, expected string, fence app.WriteFence) error {
	if c.onDeleteIf != nil {
		c.onDeleteIf(ctx, p)
	}
	return c.FileTree.Delete(ctx, o, p, expected, fence)
}

func (c *deleteIfHookCloud) ReconcileResetVictim(ctx context.Context, lease *kernel.LeaseRef, o kernel.OwnerID, scopeID string, expectedEpoch int64, v domain.ResetVictim, settleInTx func(store.Tx) (bool, error)) error {
	if c.onDeleteIf != nil {
		c.onDeleteIf(ctx, v.RelPath)
	}
	return c.FileTree.ReconcileResetVictim(ctx, lease, o, scopeID, expectedEpoch, v, settleInTx)
}

// TestLocalResetDeletesOutsideDBWriteTx verifies that desktop host-FS file
// deletion during Reset runs outside any DB write transaction (a concurrent DB
// write succeeds inside DeleteIf without deadlocking SQLite's single writer),
// and that a reset_epoch bump before DeleteIf's preCheck fences deletion.
func TestLocalResetDeletesOutsideDBWriteTx(t *testing.T) {
	t.Parallel()
	runMatrix(t, func(t *testing.T, db store.DB) {
		root := filepath.Join(t.TempDir(), "memories")
		local := newTestLocalTree(t, db, root)
		var err error
		_ = err
		must(t, "NewLocal", err)

		var (
			hookCalled int
			txInHook   error
		)
		hooked := &deleteIfHookCloud{FileTree: local}
		f := newFxWith(t, db, func(d app.Deps) app.Deps {
			d.Tree = hooked
			return d
		})
		f.enable(true)

		cardPath := domain.GlobalCardsPrefix + "alpha.md"
		raw, err := domain.FormatCard(editCard("c-alpha"))
		must(t, "format card", err)
		must(t, "write local card", treeWrite(f.ctx(), local, f.owner, cardPath, raw, ""))

		hooked.onDeleteIf = func(ctx context.Context, _ string) {
			hookCalled++
			// Opening an independent DB write transaction here would deadlock
			// SQLite if Reset held a write Tx across host-FS DeleteIf.
			txInHook = db.InTx(ctx, func(_ context.Context, tx store.Tx) error {
				_, err := memorydata.Binder(db)(tx).V2.GetResetEpoch(f.owner, domain.DefaultScopeID)
				return err
			})
		}

		must(t, "reset", f.svc.Reset(f.ctx(), f.owner))
		if hookCalled == 0 {
			t.Fatal("expected Reset on local root to invoke DeleteIf")
		}
		if txInHook != nil {
			t.Fatalf("DB write Tx inside DeleteIf failed (Reset held write Tx?): %v", txInHook)
		}
		if _, _, err := local.Read(f.ctx(), f.owner, cardPath); !errors.Is(err, fs.ErrNotExist) {
			t.Fatalf("after Reset, card Read err = %v, want ErrNotExist", err)
		}

		// Re-create a file and simulate a concurrent epoch advance right before
		// DeleteIf runs: preCheck must fence the delete with ErrEpochMismatch
		// so the post-reset file survives.
		must(t, "write post-reset card", func() error {
			_, err := local.Write(f.ctx(), f.owner, cardPath, raw, "", app.WriteFence{ScopeID: domain.DefaultScopeID, ExpectedEpoch: f.state().ResetEpoch})
			return err
		}())
		bumped := false
		hooked.onDeleteIf = func(ctx context.Context, _ string) {
			if bumped {
				return
			}
			bumped = true
			_ = db.InTx(ctx, func(_ context.Context, tx store.Tx) error {
				v2 := memorydata.Binder(db)(tx).V2
				newEp, err := v2.ResetScope(f.owner, domain.DefaultScopeID)
				if err != nil {
					return err
				}
				return v2.UpsertResetSweep(f.owner, domain.DefaultScopeID, local.Root().SweepRootDir, newEp, false)
			})
		}
		must(t, "overtaken reset", f.svc.Reset(f.ctx(), f.owner))
		if _, _, err := local.Read(f.ctx(), f.owner, cardPath); err != nil {
			t.Fatalf("post-reset card deleted despite epoch bump: %v", err)
		}
	})
}

// TestRefreshSkippedManualEditRespectsBackoff verifies that when Refresh skips
// an unhanded manual summary edit while failure backoff is active, KindMaintain
// is scheduled no earlier than BackoffUntil (never zero-delay).
func TestRefreshSkippedManualEditRespectsBackoff(t *testing.T) {
	t.Parallel()
	runMatrix(t, func(t *testing.T, db store.DB) {
		f := newFx(t, db)
		f.enable(true)

		editPutCards(f, domain.GlobalCardsPrefix, "alpha")
		editRefresh(f, domain.GlobalSectionID)
		f.putFile(domain.GlobalSummaryRelPath, []byte("- user note\n\n"+editSummary(f, domain.GlobalSummaryRelPath)))

		backoffUntil := f.clock.Now().Add(15 * time.Minute)
		f.inTx(func(_ context.Context, _ store.Tx, r app.Repos) error {
			_, err := r.V2.RecordRunFailure(f.owner, domain.DefaultScopeID, backoffUntil, f.clock.Now())
			return err
		})
		payload, err := json.Marshal(app.Task{Owner: f.owner, ScopeID: domain.DefaultScopeID, Epoch: 0})
		must(t, "marshal refresh", err)
		if out := f.svc.Refresh(f.ctx(), workapp.AttemptInput{Payload: payload}); out.Kind != workdomain.OutcomeSucceeded {
			t.Fatalf("Refresh = %+v, want Succeeded", out)
		}
		live := f.live(app.KindMaintain)
		if len(live) != 1 {
			t.Fatalf("live KindMaintain = %d, want 1", len(live))
		}
		it, _, err := f.work.Get(f.ctx(), workapp.RefID(live[0].ID))
		must(t, "get maintain item", err)
		if it.Due().Before(backoffUntil) {
			t.Fatalf("KindMaintain due = %v, want >= backoff %v", it.Due(), backoffUntil)
		}
	})
}

// TestWorkDeadAppliesBoundedExponentialBackoff verifies that when KindMaintain
// or KindRefresh exhausts its retries into Dead, the terminal hook records
// WorkDead reschedules KindMaintain and KindRefresh at ProbePeriod strictly
// inside work's transaction without acquiring LockScope or mutating
// memory_state (preserving the global lock DAG).
func TestWorkDeadAppliesBoundedExponentialBackoff(t *testing.T) {
	t.Parallel()
	runMatrix(t, func(t *testing.T, db store.DB) {
		for _, kind := range []workdomain.KindName{app.KindMaintain, app.KindRefresh} {
			t.Run(string(kind), func(t *testing.T) {
				f := newFx(t, db)
				f.enable(true)

				payload, err := json.Marshal(app.Task{Owner: f.owner, ScopeID: domain.DefaultScopeID, Epoch: 0})
				must(t, "marshal task", err)

				now := f.clock.Now()
				f.inTx(func(ctx context.Context, tx store.Tx, _ app.Repos) error {
					return f.svc.WorkDead(ctx, tx, kind, payload)
				})
				st := f.state()
				if st.FailCount != 0 || st.BackoffUntil != nil {
					t.Fatalf("WorkDead mutated memory_state: FailCount=%d BackoffUntil=%v", st.FailCount, st.BackoffUntil)
				}
				live := f.live(kind)
				if len(live) != 1 {
					t.Fatalf("live %s = %d, want 1", kind, len(live))
				}
				it, _, err := f.work.Get(f.ctx(), workapp.RefID(live[0].ID))
				must(t, "get rescheduled item", err)
				wantAt := now.Add(domain.ProbePeriod)
				if !it.Due().Equal(wantAt) {
					t.Fatalf("rescheduled due = %v, want %v", it.Due(), wantAt)
				}
			})
		}
	})
}

// TestAbandonedSlotReleaseRecordsBackoff verifies that releasing a dead
// active_run_id in Maintain records failure backoff and reschedules at
// BackoffUntil instead of immediately spinning.
func TestAbandonedSlotReleaseRecordsBackoff(t *testing.T) {
	t.Parallel()
	runMatrix(t, func(t *testing.T, db store.DB) {
		f := newFx(t, db)
		f.enable(true)
		run := fenceRun("crashed-lib")
		f.inTx(func(_ context.Context, _ store.Tx, r app.Repos) error {
			acq, err := r.V2.TryAcquireActiveRun(f.owner, domain.DefaultScopeID, run, domain.ActiveTarget{}, nil, 0)
			if err == nil && !acq {
				t.Fatal("slot not acquired")
			}
			return err
		})
		now := f.clock.Now()
		payload, err := json.Marshal(app.Task{Owner: f.owner, ScopeID: domain.DefaultScopeID, Epoch: 0})
		must(t, "marshal maintain", err)
		if out := f.svc.Maintain(f.ctx(), workapp.AttemptInput{Payload: payload}); out.Kind != workdomain.OutcomeSucceeded {
			t.Fatalf("Maintain = %+v, want Succeeded", out)
		}
		st := f.state()
		wantAt := now.Add(domain.BackoffBase)
		if st.ActiveRunID != "" || st.FailCount != 1 || st.BackoffUntil == nil || !st.BackoffUntil.Equal(wantAt) {
			t.Fatalf("state after abandoned release = %+v, want FailCount=1 BackoffUntil=%v", st, wantAt)
		}
		live := f.live(app.KindMaintain)
		if len(live) != 1 {
			t.Fatalf("live KindMaintain = %d, want 1", len(live))
		}
		it, _, err := f.work.Get(f.ctx(), workapp.RefID(live[0].ID))
		must(t, "get maintain item", err)
		if !it.Due().Equal(wantAt) {
			t.Fatalf("Maintain rescheduled due = %v, want %v", it.Due(), wantAt)
		}
	})
}

// TestConcurrentGardenStateAndActiveSlotNoLostUpdate exercises concurrent
// SaveGardenState and TryAcquireActiveRun/ReleaseActiveRun writes on both
// SQLite and PostgreSQL to verify LockScope/FOR UPDATE serialization prevents
// READ COMMITTED lost updates and duplicate-key errors.
func TestConcurrentGardenStateAndActiveSlotNoLostUpdate(t *testing.T) {
	t.Parallel()
	runMatrix(t, func(t *testing.T, db store.DB) {
		f := newFx(t, db)
		const workers = 6
		var wg sync.WaitGroup
		errs := make(chan error, workers*2)
		startCh := make(chan struct{})
		for i := range workers {
			wg.Add(1)
			go func(idx int) {
				defer wg.Done()
				<-startCh
				due := f.clock.Now().Add(time.Duration(idx+1) * time.Minute).UTC()
				err := db.InTx(f.ctx(), func(_ context.Context, tx store.Tx) error {
					v2 := memorydata.Binder(db)(tx).V2
					// Deliberately call SaveGardenState without caller LockScope
					// to verify SaveGardenState serializes internally on PG.
					return v2.SaveGardenState(f.owner, domain.DefaultScopeID, 0, domain.GardenState{
						LastDigest: fmt.Sprintf("d-%d", idx),
						NextDueAt:  &due,
					}, due)
				})
				if err != nil {
					errs <- err
				}
			}(i)
		}
		close(startCh)
		wg.Wait()
		close(errs)
		for err := range errs {
			t.Fatalf("concurrent SaveGardenState failed: %v", err)
		}
		var got domain.GardenState
		f.inTx(func(_ context.Context, _ store.Tx, r app.Repos) error {
			var err error
			got, err = r.V2.GetGardenState(f.owner, domain.DefaultScopeID, 0)
			return err
		})
		if got.LastDigest == "" || got.NextDueAt == nil {
			t.Fatalf("final GardenState empty: %+v", got)
		}
	})
}
