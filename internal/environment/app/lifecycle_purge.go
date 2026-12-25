package app

import (
	"context"
	"errors"

	"github.com/mochyai/mochy/internal/environment/domain"
	"github.com/mochyai/mochy/internal/kernel"
)

// ReclaimEphemeralForTree reclaims unheld non-persistent (ephemeral) worlds
// created from tree (personal or isolated). Worlds that are currently held or
// fenced are skipped and left for SweepStep so deletion never blocks or races
// an active session.
func (l *Lifecycle) ReclaimEphemeralForTree(ctx context.Context, owner kernel.OwnerID, tree kernel.TreeID) error {
	if l == nil || l.worlds == nil || l.provider == nil || owner == "" || tree == "" {
		return nil
	}
	rows, err := l.worlds.ListByOwner(ctx, owner, false)
	if err != nil {
		return err
	}
	var errs []error
	now := l.clock.Now()
	for _, w := range rows {
		if !w.CanAutoReclaim() || w.SourceTreeID != tree {
			continue
		}
		if err := l.reclaimWorld(ctx, w.ID, now, true); err != nil && !errors.Is(err, domain.ErrWorldBusy) && !errors.Is(err, domain.ErrWorldReclaimed) {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// ReclaimEphemeralForBranches reclaims unheld non-persistent (ephemeral) worlds
// created from any branch in branches (personal or isolated). Held or fenced
// worlds are skipped cleanly for SweepStep.
func (l *Lifecycle) ReclaimEphemeralForBranches(ctx context.Context, owner kernel.OwnerID, branches []kernel.BranchID) error {
	if l == nil || l.worlds == nil || l.provider == nil || owner == "" || len(branches) == 0 {
		return nil
	}
	want := make(map[kernel.BranchID]bool, len(branches))
	for _, b := range branches {
		if b != "" {
			want[b] = true
		}
	}
	if len(want) == 0 {
		return nil
	}
	rows, err := l.worlds.ListByOwner(ctx, owner, false)
	if err != nil {
		return err
	}
	var errs []error
	now := l.clock.Now()
	for _, w := range rows {
		if !w.CanAutoReclaim() || !want[w.SourceBranchID] {
			continue
		}
		if err := l.reclaimWorld(ctx, w.ID, now, true); err != nil && !errors.Is(err, domain.ErrWorldBusy) && !errors.Is(err, domain.ErrWorldReclaimed) {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}
