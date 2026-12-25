package data

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/query"
	"github.com/mochyai/mochy/internal/work/app"
	"github.com/mochyai/mochy/internal/work/domain"
)

// Acquire claims a due Scheduled item or takes over a Running one whose
// holder died, both through Leases.Acquire of the FenceKey the caller Held:
// a live holder is store.ErrLeaseHeld. The holder column is written here
// only, in the Tx that takes the key, as the process identity.
// A takeover records the old attempt as Abandoned with the old LeaseRef in
// the same Tx; when that spends the budget the item goes Dead, the new
// lease is released, and Acquire returns domain.ErrTerminal after commit.
// The item's own spec snapshot rules; the registry's spec is not read.
func (s *Store) Acquire(ctx context.Context, id domain.ItemID, now time.Time, _ domain.KindSpec) (app.AttemptInput, error) {
	var in app.AttemptInput
	var after error
	err := s.inTx(ctx, func(ctx context.Context, tx store.Tx) error {
		var err error
		in, after, err = s.acquireIn(ctx, tx, id, now)
		return err
	})
	if err != nil {
		return app.AttemptInput{}, err
	}
	return in, after
}

// AcquireTx is Acquire in the caller's tx, for an item the same Tx
// created: the claim commits with the writes that made the item, so no
// other process can claim it first. The FenceKey must be Held as for
// Acquire.
func (s *Store) AcquireTx(ctx context.Context, tx store.Tx, id domain.ItemID, now time.Time) (app.AttemptInput, error) {
	in, after, err := s.acquireIn(ctx, tx, id, now)
	if err == nil {
		err = after
	}
	return in, err
}

// acquireIn is Acquire's body in tx. after is domain.ErrTerminal when a
// takeover spent the budget: the Dead item commits with tx. The lease key is
// taken before the item row is locked, the same order VoidTx and End take
// them in.
func (s *Store) acquireIn(ctx context.Context, tx store.Tx, id domain.ItemID, now time.Time) (in app.AttemptInput, after error, err error) {
	q := query.Of(tx)
	r, err := s.load(q, app.RefID(id), false)
	if err != nil {
		return in, nil, err
	}
	if err := claimable(r.it, now); err != nil {
		return in, nil, err
	}
	lease, err := s.db.Leases().Acquire(tx, r.it.FenceKey())
	if err != nil {
		return in, nil, err
	}
	r, err = s.load(q, app.RefID(id), true)
	if err != nil {
		return in, nil, err
	}
	if err := claimable(r.it, now); err != nil {
		return in, nil, err
	}
	it := r.it
	prev, takeover := it.Attempt()
	holder := domain.HolderID(s.db.Process().Holder())
	var evs []domain.Event
	if takeover {
		evs, err = it.TakeOver(lease, holder, now)
	} else {
		var ev domain.AttemptStarted
		ev, err = it.Claim(lease, holder, now)
		evs = []domain.Event{ev}
	}
	if err != nil {
		return in, nil, err
	}
	running := it.State() == domain.Running
	if err := s.saveItem(tx, r); err != nil {
		return in, nil, err
	}
	e := effects{tx: tx, r: r, prev: prev, lease: lease, now: now, released: !running}
	if err := s.apply(ctx, e, evs); err != nil {
		return in, nil, err
	}
	if !running {
		return in, domain.ErrTerminal, s.db.Leases().Release(tx, lease)
	}
	started := evs[len(evs)-1].(domain.AttemptStarted)
	return app.AttemptInput{
		ItemID: it.ID(), Kind: it.Kind(), Key: it.Key(), Payload: it.Payload(),
		No: started.No, Lease: started.Lease, Deadline: started.Deadline,
	}, nil, nil
}

func claimable(it *domain.Item, now time.Time) error {
	switch st := it.State(); {
	case st.Terminal():
		return domain.ErrTerminal
	case st == domain.Scheduled && it.Due().After(now):
		return domain.ErrNotDue
	case st != domain.Scheduled && st != domain.Running:
		return fmt.Errorf("%w: state %v", domain.ErrNotClaimable, st)
	}
	return nil
}

// running loads the item whose current attempt holds lease. gen is unique
// per key, so at most one Running item matches.
func (s *Store) running(tx store.Tx, lease kernel.LeaseRef) (row, error) {
	return scanItem(query.Of(tx).QueryRow(`SELECT `+itemCols+` FROM work_items
		WHERE fence_key = ? AND lease_gen = ? AND state = 2`+s.forUpdate(), lease.Key, lease.Gen))
}

// lockLease takes an exclusive row lock on the lease row on PostgreSQL before
// work_items is locked FOR UPDATE, preserving the store_leases -> work_items
// lock order so Release never upgrades a FOR SHARE lock while holding a
// work_items lock.
func (s *Store) lockLease(tx store.Tx, lease kernel.LeaseRef) error {
	if s.db.Engine() != store.EnginePG {
		return nil
	}
	var one int64
	err := query.Of(tx).QueryRow(
		`SELECT 1 FROM store_leases WHERE key = ? AND gen = ? AND holder <> '' FOR UPDATE`,
		lease.Key, lease.Gen,
	).Scan(&one)
	if errors.Is(err, store.ErrNotFound) {
		return nil
	}
	return err
}

// releasedAtGen reports whether lease's row is still at lease.Gen with an
// empty holder (already released by an earlier End or EndTx rather than
// taken over by another holder).
func (s *Store) releasedAtGen(ctx context.Context, lease kernel.LeaseRef) (bool, error) {
	var released bool
	err := s.read(ctx, func(h store.Snapshot) error {
		infos, err := s.db.Leases().Get(h, lease.Key)
		if err != nil {
			return err
		}
		released = len(infos) == 1 && infos[0].Ref.Gen == lease.Gen && infos[0].Holder == ""
		return nil
	})
	return released, err
}

// End closes attempt no under lease: domain End, the attempt log, the
// kind's own end or the AttemptEnd hooks, the Terminal hook on Dead or
// Cancelled, then Release, all in one Tx Fenced by lease, which InTx redoes
// by the store rule (D-r2-6): the old system retried the commit, never the
// work. A redo that finds attempt no ended under lease succeeds with its
// state. A superseded attempt, or one its owner already ended with EndTx,
// is domain.ErrStaleAttempt; a taken lease is ErrLeaseLost. The item's
// spec snapshot classifies out; the registry's spec is not read.
func (s *Store) End(ctx context.Context, no domain.AttemptNo, lease kernel.LeaseRef, out domain.Outcome, now time.Time, _ domain.KindSpec) (domain.ItemState, error) {
	var state domain.ItemState
	runs := 0
	err := s.db.InTx(ctx, func(ctx context.Context, tx store.Tx) error {
		runs++
		if err := s.lockLease(tx, lease); err != nil {
			return err
		}
		r, err := s.running(tx, lease)
		if errors.Is(err, store.ErrNotFound) && runs > 1 {
			var ended bool
			if state, ended, err = s.endedBy(tx, lease, no); err != nil || ended {
				return err
			}
			err = store.ErrNotFound
		}
		if errors.Is(err, store.ErrNotFound) {
			return fmt.Errorf("%w: no item runs under %s/%d", domain.ErrStaleAttempt, lease.Key, lease.Gen)
		}
		if err != nil {
			return err
		}
		if r.it.No() != no {
			return fmt.Errorf("%w: attempt %d, current %d", domain.ErrStaleAttempt, no, r.it.No())
		}
		state, err = s.endRow(ctx, tx, r, lease, out, now)
		return err
	}, store.Fenced(lease))
	if errors.Is(err, store.ErrLeaseLost) {
		if released, rerr := s.releasedAtGen(ctx, lease); rerr == nil && released {
			return 0, fmt.Errorf("%w: no item runs under %s/%d", domain.ErrStaleAttempt, lease.Key, lease.Gen)
		}
	}
	return state, err
}

// EndTx ends, in the caller's Tx, the attempt Running under lease with
// out, as End does, and lets lease go. An owner whose business commit is
// its attempt's end (run's run end) calls it there, so no reader sees the
// business end while the key is still held; the attempt's own End later
// is superseded. No item Running under lease is a no-op.
func (s *Store) EndTx(ctx context.Context, tx store.Tx, lease kernel.LeaseRef, out domain.Outcome, now time.Time) error {
	if err := s.lockLease(tx, lease); err != nil {
		return err
	}
	checkErr := s.db.Leases().Check(tx, lease)
	if checkErr != nil && !errors.Is(checkErr, store.ErrLeaseLost) {
		return checkErr
	}
	r, err := s.running(tx, lease)
	if errors.Is(err, store.ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	if checkErr != nil {
		return checkErr
	}
	_, err = s.endRow(ctx, tx, r, lease, out, now)
	return err
}

// ProgressTx resets, in the caller's Tx, the failures of the item Running
// under lease; it writes only when there were any. No item Running under
// lease is a no-op.
func (s *Store) ProgressTx(_ context.Context, tx store.Tx, lease kernel.LeaseRef) error {
	if err := s.db.Leases().Check(tx, lease); errors.Is(err, store.ErrLeaseLost) {
		return nil
	} else if err != nil {
		return err
	}
	r, err := s.running(tx, lease)
	if errors.Is(err, store.ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	changed, err := r.it.Progress(lease)
	if err != nil || !changed {
		return err
	}
	return s.saveItem(tx, r)
}

// endRow ends r's current attempt under lease and releases lease in tx.
func (s *Store) endRow(ctx context.Context, tx store.Tx, r row, lease kernel.LeaseRef, out domain.Outcome, now time.Time) (domain.ItemState, error) {
	if err := s.db.Leases().Check(tx, lease); err != nil {
		return 0, err
	}
	prev, _ := r.it.Attempt()
	e := effects{tx: tx, r: r, prev: prev, lease: lease, now: now, released: true}
	if err := s.mutate(ctx, e, func(it *domain.Item) ([]domain.Event, error) { return it.End(lease, out, now) }); err != nil {
		return 0, err
	}
	return r.it.State(), s.db.Leases().Release(tx, lease)
}

// endedBy reports whether attempt no under lease already ended: the item
// on lease's key at its gen is past that attempt or no longer Running.
// Only the holder ends its own attempt, so on a redo this is its own last
// run's commit.
func (s *Store) endedBy(tx store.Tx, lease kernel.LeaseRef, no domain.AttemptNo) (domain.ItemState, bool, error) {
	r, err := scanItem(query.Of(tx).QueryRow(`SELECT `+itemCols+` FROM work_items
		WHERE fence_key = ? AND lease_gen = ?`, lease.Key, lease.Gen))
	switch {
	case errors.Is(err, store.ErrNotFound):
		return 0, false, nil
	case err != nil:
		return 0, false, err
	}
	sn := r.it.Snapshot()
	return sn.State, sn.No == no && sn.State != domain.Running, nil
}
