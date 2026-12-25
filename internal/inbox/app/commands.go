package app

import (
	"context"
	"errors"
	"fmt"

	"github.com/mochyai/mochy/internal/inbox/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/store"
)

// WithdrawItem cancels a caller's Pending Item. Errors: ErrNotFound,
// domain.ErrItemClaimed. Withdrawing twice is nil.
type WithdrawItem struct{ deps Deps }

func NewWithdrawItem(d Deps) *WithdrawItem { return &WithdrawItem{deps: d} }

func (c *WithdrawItem) Do(ctx context.Context, p kernel.Principal, id domain.ItemID) error {
	return c.deps.inTx(ctx, func(r Repos) error {
		it, ver, err := r.Items.Get(ctx, id)
		if err != nil {
			return err
		}
		if !domain.OwnedBy(it.Owner(), p.Owner) {
			return fmt.Errorf("%w: item %s", ErrNotFound, id)
		}
		_, err = withdrawItem(ctx, r, &it, ver)
		return err
	})
}

// WithdrawPendingTurnsIn withdraws every Pending Turn of b in the caller's
// Tx and publishes ItemWithdrawnV1 for each; it returns them withdrawn, in
// Seq order. TaskNotices are left pending. It is what a user stop does to
// the branch's queued input: the user stopped to rewrite it (memory-1#22).
func WithdrawPendingTurnsIn(ctx context.Context, r Repos, b kernel.BranchID) ([]domain.Item, error) {
	turns, err := r.Items.PendingTurns(ctx, b)
	if err != nil {
		return nil, err
	}
	return withdrawAll(ctx, r, turns)
}

// WithdrawNoticeIn withdraws a Pending TaskNotice owned by owner on branch in
// the caller's Tx and publishes ItemWithdrawnV1. It returns false with nil
// error when the item is missing, belongs to another owner or branch, is not a
// TaskNotice, is already withdrawn, was already claimed, or lost the version
// CAS to a concurrent claim or withdrawal (a TaskNotice has only terminal
// transitions out of Pending).
func WithdrawNoticeIn(ctx context.Context, r Repos, owner kernel.OwnerID, branch kernel.BranchID, id domain.ItemID) (bool, error) {
	it, ver, err := r.Items.Get(ctx, id)
	if errors.Is(err, ErrNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if !domain.OwnedBy(it.Owner(), owner) || it.Branch() != branch || it.Kind() != domain.TaskNotice {
		return false, nil
	}
	withdrew, err := withdrawItem(ctx, r, &it, ver)
	if errors.Is(err, domain.ErrItemClaimed) || errors.Is(err, store.ErrVersionConflict) {
		return false, nil
	}
	return withdrew, err
}

func withdrawItem(ctx context.Context, r Repos, it *domain.Item, ver int64) (bool, error) {
	e, changed, err := it.Withdraw()
	if err != nil || !changed {
		return false, err
	}
	if err := r.Items.Save(ctx, *it, ver); err != nil {
		return false, err
	}
	if err := r.Facts.Publish(ctx, ItemWithdrawnV1{Item: e.Item, Owner: e.Owner, Branch: e.Branch}); err != nil {
		return false, err
	}
	return true, nil
}

// WithdrawBranchIn withdraws every Pending Item of a deleted branch, turns
// and notices alike, in the caller's Tx and publishes ItemWithdrawnV1 for
// each; it returns them withdrawn, in Seq order. A deleted branch is no
// leaf, so nothing it queued is delivered (old truncateSession;
// TestInboxDeleteSessionDropsPending).
func WithdrawBranchIn(ctx context.Context, r Repos, b kernel.BranchID) ([]domain.Item, error) {
	items, err := r.Items.Pending(ctx, b)
	if err != nil {
		return nil, err
	}
	return withdrawAll(ctx, r, items)
}

func withdrawAll(ctx context.Context, r Repos, vs []VersionedItem) ([]domain.Item, error) {
	var out []domain.Item
	for _, v := range vs {
		it := v.Item
		withdrew, err := withdrawItem(ctx, r, &it, v.Version)
		if err != nil {
			return nil, err
		}
		if !withdrew {
			continue
		}
		out = append(out, it)
	}
	return out, nil
}

// SetDelivery changes when the caller's Pending Turn is delivered and
// returns it. Errors: ErrNotFound, domain.ErrNotPending,
// domain.ErrInvalidDelivery, domain.ErrNotPromotable.
type SetDelivery struct{ deps Deps }

func NewSetDelivery(d Deps) *SetDelivery { return &SetDelivery{deps: d} }

func (c *SetDelivery) Do(ctx context.Context, p kernel.Principal, id domain.ItemID, d domain.Delivery) (domain.Item, error) {
	var out domain.Item
	err := c.deps.inTx(ctx, func(r Repos) error {
		it, ver, err := r.Items.Get(ctx, id)
		if err != nil {
			return err
		}
		if !domain.OwnedBy(it.Owner(), p.Owner) {
			return fmt.Errorf("%w: item %s", ErrNotFound, id)
		}
		changed, err := it.SetDelivery(d)
		if err != nil {
			return err
		}
		out = it
		if !changed {
			return nil
		}
		return r.Items.Save(ctx, it, ver)
	})
	return out, err
}
