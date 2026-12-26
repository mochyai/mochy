package app

import (
	"context"

	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/memory/domain"
	"github.com/mochyai/mochy/internal/store"
	workapp "github.com/mochyai/mochy/internal/work/app"
	workdomain "github.com/mochyai/mochy/internal/work/domain"
)

// Reset atomically clears all database memory cards, garden state, and legacy
// state under LockScope, increments reset_epoch (fencing any in-flight
// maintenance run), marks seeded=true (so legacy external files are never
// resurrected), bumps cards_rev and export_rev, schedules an optional async
// desktop mirror sync, and cancels any active maintenance run outside the Tx.
func (s *Service) Reset(ctx context.Context, o kernel.OwnerID) error {
	ctx = context.WithoutCancel(ctx)
	const scope = domain.DefaultScopeID
	var activeRun kernel.RunID
	err := s.d.DB.InTx(ctx, func(txCtx context.Context, tx store.Tx) error {
		activeRun = ""
		repos := s.d.Bind(tx)
		if err := repos.V2.LockScope(o, scope); err != nil {
			return err
		}
		st, found, err := repos.V2.GetState(o, scope)
		if err != nil {
			return err
		}
		if found {
			activeRun = st.ActiveRunID
		}
		epoch, err := repos.V2.ResetScope(o, scope)
		if err != nil {
			return err
		}
		if s.d.Cards != nil && s.d.Cards.MirrorEnabled() && s.d.Work != nil {
			if err := scheduleMirrorTx(txCtx, tx, s.d.Work, o, scope, epoch, s.d.Clock.Now().UTC()); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	s.cancelRun(ctx, o, activeRun)
	return nil
}

// ResetItem is the rolling-upgrade drain handler for pre-upgrade KindReset work
// items. If a pre-upgrade process crashed mid-reset before upgrading (seeded
// still false for t.Epoch >= st.ResetEpoch), this finalizes the DB reset
// atomically and marks seeded=true so leftover legacy files are never imported.
func (s *Service) ResetItem(ctx context.Context, in workapp.AttemptInput) workdomain.Outcome {
	t, err := ParseTask(in.Payload)
	if err != nil {
		return invalidOutcome
	}
	if s.d.DB == nil || s.d.Bind == nil {
		return succeededOutcome
	}
	if err := s.d.DB.InTx(ctx, func(txCtx context.Context, tx store.Tx) error {
		r := s.d.Bind(tx)
		if err := r.V2.LockScope(t.Owner, t.ScopeID); err != nil {
			return err
		}
		st, _, err := r.V2.GetState(t.Owner, t.ScopeID)
		if err != nil {
			return err
		}
		if st.Seeded || st.ResetEpoch > t.Epoch {
			return nil
		}
		if err := r.V2.MarkSeeded(t.Owner, t.ScopeID, true); err != nil {
			return err
		}
		if s.d.Cards != nil && s.d.Cards.MirrorEnabled() && s.d.Work != nil {
			return scheduleMirrorTx(txCtx, tx, s.d.Work, t.Owner, t.ScopeID, st.ResetEpoch, s.d.Clock.Now().UTC())
		}
		return nil
	}); err != nil {
		return s.failed(ctx, err)
	}
	return succeededOutcome
}

// ResetEnded is the rolling-upgrade terminal hook for pre-upgrade KindReset
// items.
func (s *Service) ResetEnded(_ context.Context, _ store.Tx, _ []byte) error {
	return nil
}
