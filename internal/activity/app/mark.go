package app

import (
	"context"
	"fmt"
	"slices"

	"github.com/mochyai/mochy/internal/activity/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/store"
)

// markAttempts bounds the retries on ErrVersionConflict. Retrying is safe
// because MarkRead takes a maximum and MarkUnread is idempotent (D-act-25).
const markAttempts = 3

// MarkRead records that the caller has read a branch up to upTo, the
// LastEndedSeq the client showed; the server never reads the current value
// itself, or a run ending after the user looked would count as read
// (D-act-16). Errors: domain.ErrEntryNotFound, domain.ErrVersionConflict.
type MarkRead struct{ tx txRepos }

func NewMarkRead(t Transactor, b Binder) *MarkRead { return &MarkRead{tx: txRepos{t: t, b: b}} }

func (c *MarkRead) Do(ctx context.Context, p kernel.Principal, b kernel.BranchID, upTo kernel.Seq) error {
	return mark(ctx, c.tx, p, b, func(_ domain.Entry, r domain.ReadReceipt) (domain.ReadReceipt, bool) {
		return r.MarkRead(upTo)
	})
}

// Ended marks read every run that has ended on the branch so far, as the
// old PUT read {read:true} did; a run still open stays unacknowledged.
func (c *MarkRead) Ended(ctx context.Context, p kernel.Principal, b kernel.BranchID) error {
	return mark(ctx, c.tx, p, b, func(e domain.Entry, r domain.ReadReceipt) (domain.ReadReceipt, bool) {
		return r.MarkRead(e.LastEndedSeq)
	})
}

// MarkUnread flags a branch unread for the caller. Errors as MarkRead.
type MarkUnread struct{ tx txRepos }

func NewMarkUnread(t Transactor, b Binder) *MarkUnread {
	return &MarkUnread{tx: txRepos{t: t, b: b}}
}

func (c *MarkUnread) Do(ctx context.Context, p kernel.Principal, b kernel.BranchID) error {
	return mark(ctx, c.tx, p, b, func(_ domain.Entry, r domain.ReadReceipt) (domain.ReadReceipt, bool) {
		return r.MarkUnread()
	})
}

type receiptCmd func(domain.Entry, domain.ReadReceipt) (domain.ReadReceipt, bool)

func mark(ctx context.Context, a txRepos, p kernel.Principal, b kernel.BranchID, cmd receiptCmd) error {
	return retry(ctx, a, func(r Repos) error {
		e, found, err := r.Entries.Get(ctx, b)
		if err != nil {
			return err
		}
		if !found || e.Owner != p.Owner {
			return fmt.Errorf("%w: branch %s", domain.ErrEntryNotFound, b)
		}
		// Lock the tree version row and re-read the entry under that lock so
		// a concurrent deletion cannot slip past the read and leave an orphan
		// receipt or recreate a dropped tree row.
		locked, err := r.Trees.Lock(ctx, p.Owner, e.Tree)
		if err != nil {
			return err
		}
		if !locked {
			return fmt.Errorf("%w: branch %s", domain.ErrEntryNotFound, b)
		}
		e, found, err = r.Entries.Get(ctx, b)
		if err != nil {
			return err
		}
		if !found || e.Owner != p.Owner {
			return fmt.Errorf("%w: branch %s", domain.ErrEntryNotFound, b)
		}
		return saveReceipts(ctx, r, p.Owner, []domain.Entry{e}, cmd)
	})
}

// txRepos opens one Tx and binds the Repos of it, or reads via a snapshot
// when rb is configured and t supports Read.
type txRepos struct {
	t  Transactor
	b  Binder
	rb ReadBinder
}

func (a txRepos) do(ctx context.Context, fn func(Repos) error) error {
	return a.t.InTx(ctx, func(_ context.Context, tx store.Tx) error { return fn(a.b(tx)) })
}

func (a txRepos) read(ctx context.Context, fn func(Repos) error) error {
	if a.rb != nil {
		if rdb, ok := a.t.(interface {
			Read(ctx context.Context, fn func(ctx context.Context, s store.Snapshot) error) error
		}); ok {
			return rdb.Read(ctx, func(_ context.Context, sn store.Snapshot) error {
				return fn(a.rb(sn))
			})
		}
	}
	return a.do(ctx, fn)
}

func retry(ctx context.Context, a txRepos, fn func(Repos) error) error {
	return kernel.RetryConflict(markAttempts, domain.ErrVersionConflict, func() error { return a.do(ctx, fn) })
}

// saveReceipts runs cmd on the receipt of each entry; the tree of every
// changed one takes one Bump and one Changed Hint.
func saveReceipts(ctx context.Context, r Repos, o kernel.OwnerID, es []domain.Entry, cmd receiptCmd) error {
	var trees []kernel.TreeID
	for _, e := range es {
		rc, rcRev, err := r.Receipts.Get(ctx, o, e.Branch)
		if err != nil {
			return err
		}
		next, ok := cmd(e, rc)
		if !ok {
			continue
		}
		if err := r.Receipts.Save(ctx, next, rcRev); err != nil {
			return err
		}
		if !slices.Contains(trees, e.Tree) {
			trees = append(trees, e.Tree)
		}
	}
	for _, t := range trees {
		if _, err := r.Trees.Bump(ctx, o, t); err != nil {
			return err
		}
		if err := r.Publisher.Changed(ctx, o, t); err != nil {
			return err
		}
	}
	return nil
}

// AckRuns is the automatic receipt a client sends for the runs of a tree
// it has shown: it moves each branch's read mark past the named ended runs
// and never clears a manual unread mark (code:conversation#22). Runs still
// open or unknown are ignored. Errors: domain.ErrEntryNotFound for a tree
// with no entry of the caller, domain.ErrVersionConflict.
type AckRuns struct{ tx txRepos }

func NewAckRuns(t Transactor, b Binder) *AckRuns { return &AckRuns{tx: txRepos{t: t, b: b}} }

func (c *AckRuns) Do(ctx context.Context, p kernel.Principal, t kernel.TreeID, runs []kernel.RunID) error {
	return retry(ctx, c.tx, func(r Repos) error {
		locked, err := r.Trees.Lock(ctx, p.Owner, t)
		if err != nil {
			return err
		}
		if !locked {
			return fmt.Errorf("%w: tree %s", domain.ErrEntryNotFound, t)
		}
		es, err := r.Entries.ListByTree(ctx, t)
		if err != nil {
			return err
		}
		if len(es) == 0 || es[0].Owner != p.Owner {
			return fmt.Errorf("%w: tree %s", domain.ErrEntryNotFound, t)
		}
		return saveReceipts(ctx, r, p.Owner, es, func(e domain.Entry, rc domain.ReadReceipt) (domain.ReadReceipt, bool) {
			return rc.Ack(domain.AckUpTo(e, runs))
		})
	})
}
