package data

import (
	"context"
	"errors"
	"fmt"
	"time"
	"unicode/utf8"

	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/query"
	"github.com/mochyai/mochy/internal/work/app"
	"github.com/mochyai/mochy/internal/work/domain"
)

// EnqueueTx inserts item id, or answers with the item already holding
// {Kind, Key}; an insert that loses a race under the key is redone.
func (s *Store) EnqueueTx(ctx context.Context, tx store.Tx, req app.EnqueueReq, id domain.ItemID, now time.Time) (domain.ItemID, bool, error) {
	return s.enqueue(ctx, tx, req, id, now)
}

func (s *Store) WakeTx(ctx context.Context, tx store.Tx, ref app.ItemRef, at, now time.Time) error {
	return s.wake(ctx, tx, ref, at, now)
}

// LiveTx reads, inside the caller's Tx, the live items of kind whose
// dedupe key starts with prefix, oldest first. It takes no lock: a claim
// or end committed after the caller's snapshot is not seen.
func (s *Store) LiveTx(_ context.Context, tx store.Tx, kind domain.KindName, prefix string) ([]app.LiveItem, error) {
	return s.liveItems(query.Of(tx), kind, prefix)
}

// LiveAt reads the live items of kind whose dedupe key starts with prefix on a
// read-only store.Snapshot.
func (s *Store) LiveAt(_ context.Context, sn store.Snapshot, kind domain.KindName, prefix string) ([]app.LiveItem, error) {
	return s.liveItems(query.Of(sn), kind, prefix)
}

func (s *Store) liveItems(q query.Q, kind domain.KindName, prefix string) ([]app.LiveItem, error) {
	rows, err := q.Query(`SELECT id, dedupe_key, payload, state, seq FROM work_items
		WHERE kind = ? AND state IN (?, ?, ?) AND substr(dedupe_key, 1, ?) = ? ORDER BY due, id`,
		string(kind), int64(domain.Scheduled), int64(domain.Running), int64(domain.Parked), int64(utf8.RuneCountInString(prefix)), prefix)
	if err != nil {
		return nil, fmt.Errorf("work: live %s: %w", kind, err)
	}
	defer rows.Close()
	var out []app.LiveItem
	for rows.Next() {
		var (
			it        app.LiveItem
			key       string
			state, no int64
		)
		if err := rows.Scan(&it.ID, &key, &it.Payload, &state, &no); err != nil {
			return nil, fmt.Errorf("work: live %s: %w", kind, err)
		}
		it.Key, it.Running, it.Started = domain.DedupeKey(key), domain.ItemState(state) == domain.Running, no > 0
		out = append(out, it)
	}
	return out, rows.Err()
}

// LockLiveItemTx locks and reads the live work_items row id inside the caller's
// Tx (using FOR UPDATE on PostgreSQL). Returns found=false when id is absent or
// already terminal.
func (s *Store) LockLiveItemTx(_ context.Context, tx store.Tx, id domain.ItemID) (app.LiveItem, bool, error) {
	stmt := `SELECT id, dedupe_key, payload, state, seq FROM work_items
		WHERE id = ? AND state IN (?, ?, ?)` + s.forUpdate()
	var (
		it        app.LiveItem
		key       string
		state, no int64
	)
	err := query.Of(tx).QueryRow(stmt,
		string(id), int64(domain.Scheduled), int64(domain.Running), int64(domain.Parked)).Scan(
		&it.ID, &key, &it.Payload, &state, &no)
	if errors.Is(err, store.ErrNotFound) {
		return app.LiveItem{}, false, nil
	}
	if err != nil {
		return app.LiveItem{}, false, fmt.Errorf("work: lock live %s: %w", id, err)
	}
	it.Key, it.Running, it.Started = domain.DedupeKey(key), domain.ItemState(state) == domain.Running, no > 0
	return it, true, nil
}

func (s *Store) RescheduleTx(ctx context.Context, tx store.Tx, ref app.ItemRef, at, now time.Time) error {
	r, err := s.load(query.Of(tx), ref, true)
	if err != nil {
		return err
	}
	return s.mutate(ctx, effects{tx: tx, r: r, now: now}, func(it *domain.Item) ([]domain.Event, error) {
		ev, err := it.Reschedule(at)
		return []domain.Event{ev}, err
	})
}

// VoidTx ends a never-started Scheduled item at once. Any other live item is domain.ErrNotVoidable and
// is left as it is, so the caller wakes it (D-r4-2); a terminal one is
// domain.ErrTerminal. When the kind has a Terminal hook, the hook runs
// under an Acquire of the FenceKey, Held for this Tx and released in it, as
// the process identity. The key is taken before the item row is locked,
// the order a claim takes them in (D-r4-7); a key another item holds is
// ErrNotVoidable too.
func (s *Store) VoidTx(ctx context.Context, tx store.Tx, ref app.ItemRef, now time.Time) error {
	q := query.Of(tx)
	r, err := s.load(q, ref, false)
	if err != nil {
		return err
	}
	if err := voidable(r.it); err != nil {
		return err
	}
	// Bind to the specific item ID loaded above so a concurrent replacement
	// under RefKey cannot void a newly superseded item under the wrong lease.
	target := app.RefID(r.it.ID())
	if s.opts.Terminal[r.it.Kind()] == nil {
		return s.void(ctx, effects{tx: tx, r: r, now: now}, target)
	}
	_, done := s.db.Process().Hold(ctx, r.it.FenceKey())
	// The key is released in this Tx or never taken, so a rollback leaves
	// nothing for the Hold to protect.
	defer done()
	lease, err := s.db.Leases().Acquire(tx, r.it.FenceKey())
	if errors.Is(err, store.ErrLeaseHeld) || errors.Is(err, store.ErrProcessStopped) {
		return fmt.Errorf("%w: %w", domain.ErrNotVoidable, err)
	}
	if err != nil {
		return err
	}
	verr := s.void(ctx, effects{tx: tx, now: now, lease: lease}, target)
	if verr != nil {
		if errors.Is(verr, domain.ErrNotVoidable) || errors.Is(verr, domain.ErrTerminal) {
			// Undo the uncommitted Acquire in place on soft refusal (before any
			// Terminal hook ran) so committing the caller's Tx leaves no stale
			// gen advance in store_leases, with zero statements on the happy path.
			if uerr := s.undoVoidAcquire(tx, lease); uerr != nil && !errors.Is(uerr, store.ErrTxAborted) {
				return errors.Join(verr, uerr)
			}
		}
		return verr
	}
	return s.db.Leases().Release(tx, lease)
}

func (s *Store) undoVoidAcquire(tx store.Tx, lease kernel.LeaseRef) error {
	if err := s.db.Leases().Release(tx, lease); err != nil {
		return err
	}
	if lease.Gen == 1 {
		return s.db.Leases().Forget(tx, lease.Key)
	}
	_, err := query.Of(tx).Exec(
		`UPDATE store_leases SET gen = gen - 1 WHERE key = ? AND gen = ? AND holder = ''`,
		lease.Key, lease.Gen,
	)
	return err
}

// voidable is Void's own check on an unlocked read, so a started item
// costs no lock and no Acquire.
func voidable(it *domain.Item) error {
	switch st := it.State(); {
	case st.Terminal():
		return domain.ErrTerminal
	case st != domain.Scheduled || it.No() != 0:
		return fmt.Errorf("%w: state %v, attempt %d", domain.ErrNotVoidable, st, it.No())
	}
	return nil
}

// void locks the item and runs Void on it.
func (s *Store) void(ctx context.Context, e effects, ref app.ItemRef) error {
	r, err := s.load(query.Of(e.tx), ref, true)
	if err != nil {
		return err
	}
	e.r = r
	return s.mutate(ctx, e, func(it *domain.Item) ([]domain.Event, error) {
		ev, err := it.Void(e.now)
		return []domain.Event{ev}, err
	})
}

func (s *Store) enqueue(ctx context.Context, tx store.Tx, req app.EnqueueReq, id domain.ItemID, now time.Time) (domain.ItemID, bool, error) {
	spec, err := s.opts.Kinds(req.Kind)
	if err != nil {
		return "", false, err
	}
	it, ev, err := domain.NewItem(id, req.Kind, req.Key, req.Payload, req.Due, spec)
	if err != nil {
		return "", false, err
	}
	for range 2 {
		if req.Key != "" {
			r, err := s.holderOfKey(tx, req.Kind, req.Key)
			if err == nil {
				return s.resubmit(ctx, tx, r, req, now)
			}
			if !errors.Is(err, store.ErrNotFound) {
				return "", false, err
			}
		}
		created, err := s.insertItem(tx, it)
		if err != nil {
			return "", false, err
		}
		if created {
			r := row{it: it, version: 1}
			return id, true, s.apply(ctx, effects{tx: tx, r: r, now: now}, []domain.Event{ev})
		}
		// A concurrent Tx inserted the item under the key first.
	}
	return "", false, store.ErrVersionConflict
}

// holderOfKey locks the item that holds {kind, key}: the live one, or an
// ended one whose kind keeps the key (old task_store.go insertTx).
func (s *Store) holderOfKey(tx store.Tx, kind domain.KindName, key domain.DedupeKey) (row, error) {
	return scanItem(query.Of(tx).QueryRow(`SELECT `+itemCols+` FROM work_items WHERE kind = ? AND dedupe_key = ?
		AND (state IN (1, 2, 3) OR spec_keep_key)`+s.forUpdate(), string(kind), string(key)))
}

// resubmit answers an Enqueue under a key r already holds: the item
// Keeps the payload as it is, or is woken to req.Due.
func (s *Store) resubmit(ctx context.Context, tx store.Tx, r row, req app.EnqueueReq, now time.Time) (domain.ItemID, bool, error) {
	kept, err := r.it.Keeps(req.Payload)
	if err != nil {
		return "", false, fmt.Errorf("%w: %s %s", err, req.Kind, req.Key)
	}
	if kept {
		return r.it.ID(), false, nil
	}
	return r.it.ID(), false, s.wakeRow(ctx, tx, r, req.Due, now)
}

func (s *Store) wake(ctx context.Context, tx store.Tx, ref app.ItemRef, at, now time.Time) error {
	r, err := s.load(query.Of(tx), ref, true)
	if err != nil {
		return err
	}
	return s.wakeRow(ctx, tx, r, at, now)
}

func (s *Store) wakeRow(ctx context.Context, tx store.Tx, r row, at, now time.Time) error {
	return s.mutate(ctx, effects{tx: tx, r: r, now: now}, func(it *domain.Item) ([]domain.Event, error) {
		ev, err := it.Wake(at)
		return []domain.Event{ev}, err
	})
}
