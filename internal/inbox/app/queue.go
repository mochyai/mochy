package app

import (
	"context"
	"errors"
	"time"

	"github.com/mochyai/mochy/internal/inbox/domain"
	"github.com/mochyai/mochy/internal/kernel"
)

// NewItem is the EnqueueIn input.
type NewItem struct {
	Owner   kernel.OwnerID
	Branch  kernel.BranchID
	Kind    domain.ItemKind
	Content domain.Content
	Mode    domain.Mode
	Key     domain.IdempotencyKey
	// RequestHash is the client request's hash for a Turn, nil otherwise.
	RequestHash []byte
	// SentHash, when set, is the hash of the Turn before inline images were stored.
	SentHash []byte
	// Config is the run config a Turn's request resolved, opaque here.
	Config []byte
}

// EnqueueIn is the only enqueue write. The questions a new SendNow Turn
// replaces are run's to end (domain.SupersededBy), and only when it
// was inserted: a retry of the same key is not a new turn.
// inserted is false for a retry, which returns the stored Item; comparing its request hash is
// the caller's. A new Turn is refused with domain.ErrInboxFull or
// domain.ErrItemTooLarge past the branch's bounds; a TaskNotice records a
// task that already ended, so it is never refused.
func EnqueueIn(ctx context.Context, r Repos, now time.Time, in NewItem) (domain.Item, bool, error) {
	it, _, err := domain.NewItem(domain.ItemIDFor(in.Owner, in.Key), in.Branch, in.Owner,
		in.Kind, in.Mode, in.Content, in.Key, now)
	if err != nil {
		return domain.Item{}, false, err
	}
	it = it.WithRequest(in.RequestHash, in.SentHash).WithConfig(in.Config)
	if it.Kind() == domain.Turn {
		if stored, found, err := r.admitTurn(ctx, it); err != nil || found {
			return stored, false, err
		}
	}
	stored, inserted, err := r.Items.InsertIfAbsent(ctx, it)
	if err != nil || !inserted {
		return stored, false, err
	}
	if err := r.Facts.Publish(ctx, queuedFact(stored.Queued())); err != nil {
		return domain.Item{}, false, err
	}
	return stored, true, nil
}

// admitTurn returns the item already under it's key (found), or checks
// that it fits the branch's pending items.
func (r Repos) admitTurn(ctx context.Context, it domain.Item) (domain.Item, bool, error) {
	stored, _, err := r.Items.Get(ctx, it.ID())
	if err == nil {
		return stored, true, nil
	}
	if !errors.Is(err, ErrNotFound) {
		return domain.Item{}, false, err
	}
	pending, err := r.Items.Pending(ctx, it.Branch())
	if err != nil {
		return domain.Item{}, false, err
	}
	return domain.Item{}, false, domain.CheckCapacity(it, itemsOf(pending))
}

// HasPendingIn reports whether branch b currently has any Pending inbox item
// (Turn or TaskNotice) inside r's transaction.
func HasPendingIn(ctx context.Context, r Repos, b kernel.BranchID) (bool, error) {
	return r.Items.HasPending(ctx, b)
}

// PromoteIn turns a Pending Turn into SendNow; an Item already SendNow is
// left as is.
func PromoteIn(ctx context.Context, r Repos, id domain.ItemID) error {
	it, ver, err := r.Items.Get(ctx, id)
	if err != nil {
		return err
	}
	if _, changed, err := it.Promote(); err != nil || !changed {
		return err
	}
	return r.Items.Save(ctx, it, ver)
}

// ClaimIn hands run the batch claimable at the boundary, in Seq order. A
// version conflict fails the whole Tx for the caller to retry.
func ClaimIn(ctx context.Context, r Repos, b kernel.BranchID, run kernel.RunID, at domain.Boundary) ([]domain.Item, error) {
	return claimSelected(ctx, r, b, run, at, func(items []domain.Item) []int {
		return domain.SelectClaimable(items, at)
	})
}

// ClaimAdmissionIn claims pending items at run admission with optional item
// limit (limit=1 for isolated pure-image runs) and stop-before-isolated cutoff
// (for normal runs so they never absorb queued isolated turns).
func ClaimAdmissionIn(ctx context.Context, r Repos, b kernel.BranchID, run kernel.RunID, limit int, stopBeforeIsolated bool) ([]domain.Item, error) {
	return claimSelected(ctx, r, b, run, domain.Admission, func(items []domain.Item) []int {
		return domain.SelectClaimableAdmission(items, limit, stopBeforeIsolated)
	})
}

// ClaimItemIn claims a single planned pending Turn identified by (id, seq) at
// run admission, leaving unrelated items (such as pending TaskNotices) intact.
// Returns nil when the planned item is no longer pending.
func ClaimItemIn(ctx context.Context, r Repos, b kernel.BranchID, run kernel.RunID, id domain.ItemID, seq domain.Seq) ([]domain.Item, error) {
	return claimSelected(ctx, r, b, run, domain.Admission, func(items []domain.Item) []int {
		for i, it := range items {
			if it.Kind() == domain.Turn && it.ID() == id && it.Seq() == seq && domain.Claimable(it, domain.Admission) {
				return []int{i}
			}
		}
		return nil
	})
}

func claimSelected(ctx context.Context, r Repos, b kernel.BranchID, run kernel.RunID, at domain.Boundary, sel func([]domain.Item) []int) ([]domain.Item, error) {
	pending, err := r.Items.Pending(ctx, b)
	if err != nil {
		return nil, err
	}
	idx := sel(itemsOf(pending))
	if len(idx) == 0 {
		return nil, nil
	}
	claimed := make([]domain.Item, 0, len(idx))
	ids := make([]domain.ItemID, 0, len(idx))
	for _, i := range idx {
		it := pending[i].Item
		if err := it.Claim(run, at); err != nil {
			return nil, err
		}
		if err := r.Items.Save(ctx, it, pending[i].Version); err != nil {
			return nil, err
		}
		claimed, ids = append(claimed, it), append(ids, it.ID())
	}
	return claimed, r.Facts.Publish(ctx, ItemsClaimedV1{Branch: b, Run: run, Items: ids})
}

// ForgetBranches drops the rows of deleted branches; the worker calls it
// with the Repos of the tail Tx.
func ForgetBranches(ctx context.Context, r Repos, bs []kernel.BranchID) error {
	if err := r.Items.ForgetBranches(ctx, bs); err != nil {
		return err
	}
	return r.Questions.ForgetBranches(ctx, bs)
}

func itemsOf(vs []VersionedItem) []domain.Item {
	out := make([]domain.Item, len(vs))
	for i, v := range vs {
		out[i] = v.Item
	}
	return out
}
