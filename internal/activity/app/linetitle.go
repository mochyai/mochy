package app

import (
	"context"

	"github.com/mochyai/mochy/internal/activity/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/store"
)

// LineTitles inspects a branch's line title projection inside or outside an
// existing transaction.
type LineTitles struct{ tx txRepos }

func NewLineTitles(t store.Transactor, b Binder, rb ...ReadBinder) *LineTitles {
	var readBind ReadBinder
	if len(rb) > 0 {
		readBind = rb[0]
	}
	return &LineTitles{tx: txRepos{t: t, b: b, rb: readBind}}
}

// InspectIn reads the tree of branch b inside tx and returns its line-title
// target if b is a listed non-delegated branch owned by owner.
func (u *LineTitles) InspectIn(ctx context.Context, tx store.Tx, owner kernel.OwnerID, b kernel.BranchID) (domain.LineTitleTarget, bool, error) {
	return inspectLine(ctx, u.tx.b(tx), owner, b)
}

// Inspect reads the tree of branch b in a read-only snapshot (when a
// ReadBinder is configured) and returns its line-title target if b is a listed
// non-delegated branch owned by owner.
func (u *LineTitles) Inspect(ctx context.Context, owner kernel.OwnerID, b kernel.BranchID) (domain.LineTitleTarget, bool, error) {
	var (
		target domain.LineTitleTarget
		ok     bool
	)
	err := u.tx.read(ctx, func(r Repos) error {
		target, ok = domain.LineTitleTarget{}, false
		var err error
		target, ok, err = inspectLine(ctx, r, owner, b)
		return err
	})
	return target, ok, err
}

func inspectLine(ctx context.Context, r Repos, owner kernel.OwnerID, b kernel.BranchID) (domain.LineTitleTarget, bool, error) {
	e, found, err := r.Entries.Get(ctx, b)
	if err != nil || !found || e.Owner != owner {
		return domain.LineTitleTarget{}, false, err
	}
	rows, err := r.Entries.ListByTree(ctx, e.Tree)
	if err != nil {
		return domain.LineTitleTarget{}, false, err
	}
	target, ok := domain.InspectLineForTitle(rows, b)
	return target, ok, nil
}
