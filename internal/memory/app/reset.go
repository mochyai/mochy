package app

import (
	"context"
	"errors"
	"fmt"

	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/memory/domain"
	"github.com/mochyai/mochy/internal/store"
	workapp "github.com/mochyai/mochy/internal/work/app"
	workdomain "github.com/mochyai/mochy/internal/work/domain"
)

const resetVictimBatchSize = 64

func resetSweepKey(o kernel.OwnerID, scopeID string, epoch int64) workdomain.DedupeKey {
	return workdomain.DedupeKey(fmt.Sprintf("%s/%s/%d", o, domain.NormalizeScopeID(scopeID), epoch))
}

// resetBusy reports whether an N-initiated reset sweep is active for owner.
// Callers in cloud transactions must already hold LockScope.
func (s *Service) resetBusy(_ context.Context, tx store.Tx, o kernel.OwnerID) (bool, error) {
	sw, err := s.d.Bind(tx).V2.GetResetSweep(o, domain.DefaultScopeID, s.sweepRootDir())
	return sw.Active, err
}

// Reset atomically snapshots every existing file into memory_reset_victims,
// marks memory_reset_sweeps.active (when non-empty), advances reset_epoch,
// clears active slots/baselines, enqueues only KindResetSweep (never legacy
// KindReset), cancels active maintenance runs after DB commit, and sweeps
// victims opportunistically in the foreground.
func (s *Service) Reset(ctx context.Context, o kernel.OwnerID) error {
	ctx = context.WithoutCancel(ctx)
	if err := s.EnsureScopeRoot(ctx, o); err != nil {
		return err
	}
	const scope = domain.DefaultScopeID
	var (
		activeLib    kernel.RunID
		activeGarden kernel.RunID
		newEpoch     int64
		needSweep    bool
		sweepRootDir string
	)
	err := s.d.Tree.BeginReset(ctx, o, scope, func(txCtx context.Context, tx store.Tx, rootDir string, victims []domain.ResetVictim) (int64, bool, error) {
		activeLib, activeGarden, newEpoch, needSweep, sweepRootDir = "", "", 0, false, rootDir
		r := s.d.Bind(tx)
		sw, err := r.V2.GetResetSweep(o, scope, rootDir)
		if err != nil {
			return 0, false, err
		}
		if sw.Active {
			return 0, false, ErrBusy
		}
		st, found, err := r.V2.GetState(o, scope)
		if err != nil {
			return 0, false, err
		}
		if found {
			activeLib = st.ActiveRunID
		}
		gs, err := r.V2.GetGardenState(o, scope, st.ResetEpoch)
		if err != nil {
			return 0, false, err
		}
		activeGarden = gs.ActiveRunID
		epoch, err := r.V2.ResetScope(o, scope)
		if err != nil {
			return 0, false, err
		}
		newEpoch = epoch
		if err := r.V2.ClearOldResetVictims(o, scope, rootDir, epoch); err != nil {
			return 0, false, err
		}
		needSweep = len(victims) > 0
		if err := r.V2.UpsertResetSweep(o, scope, rootDir, epoch, needSweep); err != nil {
			return 0, false, err
		}
		if needSweep {
			if err := r.V2.PutResetVictims(o, scope, rootDir, epoch, victims); err != nil {
				return 0, false, err
			}
			if err := scheduleWorkKeyTx(txCtx, tx, s.d.Work, KindResetSweep, resetSweepKey(o, scope, epoch), Task{
				Owner:   o,
				ScopeID: scope,
				RootDir: rootDir,
				Epoch:   epoch,
			}, s.d.Clock.Now().UTC()); err != nil {
				return 0, false, err
			}
		}
		return epoch, needSweep, nil
	})
	if err != nil {
		return err
	}
	s.cancelRun(ctx, o, activeLib)
	s.cancelRun(ctx, o, activeGarden)
	if needSweep {
		if err := s.sweepVictims(ctx, nil, o, scope, sweepRootDir, newEpoch); err != nil {
			s.d.Log.WarnContext(ctx, "memory: foreground reset sweep incomplete; background worker will finish",
				"owner", o, "epoch", newEpoch, "err", err)
		}
	}
	return nil
}

// ResetSweep reconciles persisted reset victims one by one via
// FileTree.ReconcileResetVictim under forward lock ordering. If a desktop
// process switched to a different --memories-dir, it leaves the other root's
// ledger untouched and returns cleanly.
func (s *Service) ResetSweep(ctx context.Context, in workapp.AttemptInput) workdomain.Outcome {
	t, err := ParseTask(in.Payload)
	if err != nil {
		return invalidOutcome
	}
	curRoot := s.sweepRootDir()
	if t.RootDir != curRoot {
		return succeededOutcome
	}
	if err := s.sweepVictims(ctx, &in.Lease, t.Owner, t.ScopeID, curRoot, t.Epoch); err != nil {
		return s.failed(ctx, err)
	}
	return succeededOutcome
}

// ResumeActiveSweep finishes any active reset sweep recorded for the currently
// mounted root directory (for example, when desktop switches back to a
// --memories-dir whose earlier sweep was paused during a directory switch).
func (s *Service) ResumeActiveSweep(ctx context.Context, o kernel.OwnerID) (bool, error) {
	const scope = domain.DefaultScopeID
	curRoot := s.sweepRootDir()
	var (
		active bool
		epoch  int64
	)
	if err := s.d.DB.Read(ctx, func(_ context.Context, sn store.Snapshot) error {
		sw, err := s.d.BindRead(sn).GetResetSweep(o, scope, curRoot)
		active, epoch = sw.Active, sw.ResetEpoch
		return err
	}); err != nil {
		return false, err
	}
	if !active {
		return false, nil
	}
	if err := s.sweepVictims(ctx, nil, o, scope, curRoot, epoch); err != nil {
		return true, err
	}
	return true, nil
}

func (s *Service) sweepVictims(ctx context.Context, lease *kernel.LeaseRef, o kernel.OwnerID, scopeID, rootDir string, expectedEpoch int64) error {
	for {
		var (
			active  bool
			victims []domain.ResetVictim
		)
		if err := s.d.DB.InTx(ctx, func(_ context.Context, tx store.Tx) error {
			active, victims = false, nil
			v2 := s.d.Bind(tx).V2
			sw, err := v2.GetResetSweep(o, scopeID, rootDir)
			if err != nil {
				return err
			}
			if !sw.Active || sw.ResetEpoch != expectedEpoch {
				active = false
				return nil
			}
			active = true
			victims, err = v2.ListResetVictims(o, scopeID, rootDir, expectedEpoch, resetVictimBatchSize)
			if err != nil {
				return err
			}
			if len(victims) == 0 {
				if err := v2.SetResetSweepActive(o, scopeID, rootDir, expectedEpoch, false); err != nil {
					return err
				}
				active = false
			}
			return nil
		}); err != nil {
			return err
		}
		if !active || len(victims) == 0 {
			return nil
		}
		for _, v := range victims {
			var finished bool
			if err := s.d.Tree.ReconcileResetVictim(ctx, lease, o, scopeID, expectedEpoch, v, func(tx store.Tx) (bool, error) {
				v2 := s.d.Bind(tx).V2
				rem, err := v2.DeleteResetVictim(o, scopeID, rootDir, expectedEpoch, v.RelPath)
				if err != nil {
					return false, err
				}
				if rem == 0 {
					finished = true
					return true, v2.SetResetSweepActive(o, scopeID, rootDir, expectedEpoch, false)
				}
				return false, nil
			}); err != nil {
				return err
			}
			if finished {
				// Void pending background work strictly outside LockScope to
				// avoid LockScope -> VoidTx -> store_leases lock inversions.
				if lease == nil && s.d.Work != nil {
					if verr := s.d.DB.InTx(ctx, func(vCtx context.Context, vTx store.Tx) error {
						return s.d.Work.VoidTx(vCtx, vTx, workapp.RefKey(KindResetSweep, resetSweepKey(o, scopeID, expectedEpoch)))
					}); verr != nil && !errors.Is(verr, workapp.ErrNotFound) && !errors.Is(verr, workdomain.ErrTerminal) {
						s.d.Log.WarnContext(ctx, "memory: void completed reset sweep work", "owner", o, "epoch", expectedEpoch, "err", verr)
					}
				}
				return nil
			}
		}
	}
}

// ResetItem is the safe rolling-upgrade drain handler for pre-upgrade legacy
// KindReset items that carry no victim snapshot. It preserves all existing
// files, logs a structured warning, and completes cleanly without blind deletion.
func (s *Service) ResetItem(ctx context.Context, in workapp.AttemptInput) workdomain.Outcome {
	t, err := ParseTask(in.Payload)
	if err != nil {
		return invalidOutcome
	}
	s.d.Log.WarnContext(ctx, "memory: draining un-evidenced legacy memory.reset work item without deleting files",
		"owner", t.Owner, "scope", t.ScopeID, "epoch", t.Epoch)
	return succeededOutcome
}

// ResetEnded is the terminal hook for KindReset and never acquires LockScope.
func (s *Service) ResetEnded(_ context.Context, _ store.Tx, _ []byte) error {
	return nil
}

// ResetSweepDead re-enqueues a dead KindResetSweep inside work's transaction
// without ever acquiring LockScope or touching memory_* tables.
func (s *Service) ResetSweepDead(ctx context.Context, tx store.Tx, payload []byte) error {
	t, err := ParseTask(payload)
	if err != nil {
		return nil
	}
	due := s.d.Clock.Now().UTC().Add(domain.ProbePeriod)
	return scheduleWorkKeyTx(ctx, tx, s.d.Work, KindResetSweep, resetSweepKey(t.Owner, t.ScopeID, t.Epoch), t, due)
}
