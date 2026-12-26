package app

import (
	"context"
	"slices"
	"time"

	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/memory/domain"
	"github.com/mochyai/mochy/internal/store"
	workapp "github.com/mochyai/mochy/internal/work/app"
	workdomain "github.com/mochyai/mochy/internal/work/domain"
)

// Cleanup deletes the ephemeral hidden maintenance branch after a librarian or
// gardener run completes.
func (s *Service) Cleanup(ctx context.Context, in workapp.AttemptInput) workdomain.Outcome {
	t, err := ParseTask(in.Payload)
	if err != nil {
		return invalidOutcome
	}
	if t.Branch != "" && s.d.DeleteBranch != nil {
		if _, err := s.d.DeleteBranch.Do(ctx, t.Owner, t.Branch); err != nil && !isGone(err) {
			return s.failed(ctx, err)
		}
	}
	return succeededOutcome
}

// Mirror executes best-effort one-way export of authoritative database cards to
// an optional desktop directory (KindMirror). It never holds any DB write lock.
func (s *Service) Mirror(ctx context.Context, in workapp.AttemptInput) workdomain.Outcome {
	t, err := ParseTask(in.Payload)
	if err != nil {
		return invalidOutcome
	}
	if s.d.MirrorSync == nil {
		return succeededOutcome
	}
	if err := s.d.MirrorSync(ctx, t.Owner, t.ScopeID); err != nil {
		return s.failed(ctx, err)
	}
	return succeededOutcome
}

// DrainRefresh is the rolling-upgrade drain handler for pre-upgrade
// KindRefresh items. Summaries and Garden state are now derived and reconciled
// inline from memory_cards.
func (s *Service) DrainRefresh(_ context.Context, in workapp.AttemptInput) workdomain.Outcome {
	if _, err := ParseTask(in.Payload); err != nil {
		return invalidOutcome
	}
	return succeededOutcome
}

// DrainPostRun is the rolling-upgrade drain handler for pre-upgrade KindPostRun
// items. If FirstEnable was set, it preserves the durable cold-start backfill
// marker and schedules KindMaintain.
func (s *Service) DrainPostRun(ctx context.Context, in workapp.AttemptInput) workdomain.Outcome {
	t, err := ParseTask(in.Payload)
	if err != nil {
		return invalidOutcome
	}
	if !t.FirstEnable {
		return succeededOutcome
	}
	now := s.d.Clock.Now()
	if err := s.d.DB.InTx(ctx, func(txCtx context.Context, tx store.Tx) error {
		r := s.d.Bind(tx)
		if err := r.V2.LockScope(t.Owner, t.ScopeID); err != nil {
			return err
		}
		on, err := r.V2.SettingsEnabled(txCtx, t.Owner)
		if err != nil || !on {
			return err
		}
		st, _, err := r.V2.GetState(t.Owner, t.ScopeID)
		if err != nil || st.ResetEpoch != t.Epoch {
			return err
		}
		if _, err := r.V2.MarkMigrated(t.Owner, t.ScopeID, pendingBackfillKey, now); err != nil {
			return err
		}
		return s.scheduleMaintainTx(txCtx, tx, t.Owner, t.ScopeID, t.Epoch, now)
	}); err != nil {
		return s.failed(ctx, err)
	}
	return succeededOutcome
}

// WorkDead runs in the Terminal hook transaction when a KindMaintain item
// exhausts its work retries and transitions to Dead. Because work.End already
// holds a FOR UPDATE lock on work_items inside tx, WorkDead NEVER acquires
// LockScope or touches memory_state (preventing work_items -> memory_state
// lock-order inversion against business transactions that lock memory_state ->
// work_items). It only re-enqueues KindMaintain at now + ProbePeriod; bounded
// exponential failure backoff is recorded separately by Maintain in its own
// fresh transaction.
func (s *Service) WorkDead(ctx context.Context, tx store.Tx, kind workdomain.KindName, payload []byte) error {
	if kind != KindMaintain {
		return nil
	}
	t, err := ParseTask(payload)
	if err != nil {
		return nil
	}
	now := s.d.Clock.Now()
	return s.scheduleMaintainTx(ctx, tx, t.Owner, t.ScopeID, t.Epoch, now.Add(domain.ProbePeriod))
}

// DrainLegacy hands off any queued historical work items (memory.generate,
// memory.stage1, memory.consolidate) into memory_cursors + KindMaintain before
// completing them cleanly.
func (s *Service) DrainLegacy(ctx context.Context, in workapp.AttemptInput) workdomain.Outcome {
	t, err := ParseTask(in.Payload)
	if err != nil {
		return invalidOutcome
	}
	now := s.d.Clock.Now()
	if err := s.d.DB.InTx(ctx, func(txCtx context.Context, tx store.Tx) error {
		repos := s.d.Bind(tx)
		if err := repos.V2.LockScope(t.Owner, t.ScopeID); err != nil {
			return err
		}
		st, _, err := repos.V2.GetState(t.Owner, t.ScopeID)
		if err != nil {
			return err
		}
		var minDue *time.Time
		if t.Branch != "" {
			if err := s.ensureCursorIn(txCtx, tx, repos, t.Owner, t.ScopeID, t.Branch); err != nil {
				return err
			}
			minDue, err = repos.V2.ScheduleBranchDue(t.Owner, t.ScopeID, t.Branch, now)
			if err != nil {
				return err
			}
		} else {
			minDue = &now
		}
		if minDue != nil {
			return s.scheduleMaintainTx(txCtx, tx, t.Owner, t.ScopeID, st.ResetEpoch, *minDue)
		}
		return nil
	}); err != nil {
		return s.failed(ctx, err)
	}
	return succeededOutcome
}

// PurgeBranches returns a run/app.OnBranchesPurged callback that deletes
// orphaned memory_cursors and legacy memory_threads rows for permanently
// purged branches inside the purge transaction. Safe whether memory is
// currently enabled or disabled.
func PurgeBranches(bind Binder) func(ctx context.Context, tx store.Tx, byOwner map[kernel.OwnerID][]kernel.BranchID) error {
	return func(_ context.Context, tx store.Tx, byOwner map[kernel.OwnerID][]kernel.BranchID) error {
		if bind == nil || len(byOwner) == 0 {
			return nil
		}
		owners := make([]kernel.OwnerID, 0, len(byOwner))
		for o := range byOwner {
			owners = append(owners, o)
		}
		slices.Sort(owners)
		r := bind(tx)
		for _, o := range owners {
			bs := slices.Clone(byOwner[o])
			if len(bs) == 0 {
				continue
			}
			slices.Sort(bs)
			bs = slices.Compact(bs)
			if err := r.V2.DeleteBranchCursors(o, bs); err != nil {
				return err
			}
		}
		return nil
	}
}
