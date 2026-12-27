package app

import (
	"context"
	"time"

	convdomain "github.com/mochyai/mochy/internal/conversation/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/memory/domain"
	"github.com/mochyai/mochy/internal/store"
	workapp "github.com/mochyai/mochy/internal/work/app"
	workdomain "github.com/mochyai/mochy/internal/work/domain"
)

// PostRun is the rolling-upgrade compatibility handler for queued KindPostRun
// items from earlier binaries. It enqueues an idempotent KindRefresh (and sets
// the durable FirstEnable backfill marker + immediate KindMaintain if
// t.FirstEnable is true) before returning succeededOutcome.
func (s *Service) PostRun(ctx context.Context, in workapp.AttemptInput) workdomain.Outcome {
	t, err := ParseTask(in.Payload)
	if err != nil {
		return invalidOutcome
	}
	now := s.d.Clock.Now()
	if err := s.d.DB.InTx(ctx, func(txCtx context.Context, tx store.Tx) error {
		r := s.d.Bind(tx)
		set, _, err := r.Settings.Get(txCtx, t.Owner)
		if err != nil || !set.Enabled() {
			return err
		}
		if err := r.V2.LockScope(t.Owner, t.ScopeID); err != nil {
			return err
		}
		st, _, err := r.V2.GetState(t.Owner, t.ScopeID)
		if err != nil || st.ResetEpoch != t.Epoch {
			return err
		}
		if s.d.Work != nil {
			if err := s.scheduleRefreshTx(txCtx, tx, t.Owner, t.ScopeID, t.Epoch, now); err != nil {
				return err
			}
		}
		if t.FirstEnable {
			if _, err := r.V2.MarkMigrated(t.Owner, t.ScopeID, pendingBackfillKey, now); err != nil {
				return err
			}
			if s.d.Work != nil {
				if err := s.scheduleMaintainTx(txCtx, tx, t.Owner, t.ScopeID, t.Epoch, now); err != nil {
					return err
				}
			}
		}
		return nil
	}); err != nil {
		return s.failed(ctx, err)
	}
	return succeededOutcome
}

// runPendingBackfill executes a durable FirstEnable cold-start backfill if
// pendingBackfillKey is set, registering cursors for recent visible non-hidden
// branches via run/app.SessionReads and clearing the marker in the same Tx.
func (s *Service) runPendingBackfill(ctx context.Context, o kernel.OwnerID, scopeID string, expectedEpoch int64, now time.Time) error {
	var (
		pending  bool
		hasPrior bool
	)
	if err := s.tx.do(ctx, func(r Repos) error {
		pending, hasPrior = false, false
		var err error
		pending, err = r.V2.Migrated(o, scopeID, pendingBackfillKey)
		if err != nil || !pending {
			return err
		}
		consolidated, err := r.State.MaxThreadCount(o)
		if err != nil {
			return err
		}
		outs, err := r.State.ListLegacyOutputs(o)
		if err != nil {
			return err
		}
		hasPrior = consolidated > 0 || len(outs) > 0
		return nil
	}); err != nil || !pending {
		return err
	}

	var branches []kernel.BranchID
	if !hasPrior && s.cfg.MaxRolloutAgeDays > 0 && s.cfg.GenerateMemories && s.d.Sessions != nil {
		from := now.Add(-time.Duration(s.cfg.MaxRolloutAgeDays) * 24 * time.Hour)
		var err error
		branches, err = s.d.Sessions.RecentVisibleBranches(ctx, o, from, domain.ScanLimit)
		if err != nil {
			return err
		}
	}
	return s.inActiveScope(ctx, o, scopeID, expectedEpoch, func(txCtx context.Context, tx store.Tx, repos Repos, _ domain.MemoryState) error {
		treeCache := map[kernel.TreeID]convdomain.TreeMap{}
		for _, br := range branches {
			if err := s.ensureCursorInWithCache(txCtx, tx, repos, o, scopeID, br, treeCache); err != nil {
				return err
			}
			if _, err := repos.V2.ScheduleBranchDue(o, scopeID, br, now); err != nil {
				return err
			}
		}
		return repos.V2.UnmarkMigrated(o, scopeID, pendingBackfillKey)
	})
}
