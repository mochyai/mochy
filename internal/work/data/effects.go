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

// load reads the item ref names, locking its row on PG. {Kind, Key} reads
// only the live item under that key. ref is valid: Queue checks the refs
// callers pass, and work builds the rest from an id.
func (s *Store) load(q query.Q, ref app.ItemRef, lock bool) (row, error) {
	sql, args := `SELECT `+itemCols+` FROM work_items WHERE id = ?`, []any{string(ref.ID)}
	if ref.ID == "" {
		sql = `SELECT ` + itemCols + ` FROM work_items WHERE kind = ? AND dedupe_key = ? AND state IN (1, 2, 3)`
		args = []any{string(ref.Kind), string(ref.Key)}
	}
	if lock {
		sql += s.forUpdate()
	}
	r, err := scanItem(q.QueryRow(sql, args...))
	if errors.Is(err, store.ErrNotFound) {
		return row{}, fmt.Errorf("%w: %+v", app.ErrNotFound, ref)
	}
	return r, err
}

// effects are the in-Tx consequences of the events one item command
// returned. prev is the attempt the command ended, if any; lease is valid
// on the FenceKey in this Tx for the Terminal hook; released means the
// command freed a FenceKey lease another item may wait for.
type effects struct {
	tx       store.Tx
	r        row
	prev     domain.Attempt
	lease    kernel.LeaseRef
	now      time.Time
	released bool
}

func (s *Store) apply(ctx context.Context, e effects, evs []domain.Event) error {
	s.Seal()
	ready := e.released
	for _, ev := range evs {
		var err error
		switch ev := ev.(type) {
		case domain.AttemptEnded:
			err = s.attemptEnded(ctx, e, ev)
		case domain.ItemTerminated:
			err = s.terminated(ctx, e, ev)
		}
		if err != nil {
			return err
		}
	}
	// A scheduled item, due now or later (an enqueue, a requeue, a retry
	// backoff), hints its due time so every claim loop arms its timer for
	// it; a released slot hints now.
	it := e.r.it
	switch {
	case it.State() == domain.Scheduled:
		return s.db.Hints().Publish(e.tx, app.TopicReady, app.EncodeReady(it.Due()))
	case ready:
		return s.db.Hints().Publish(e.tx, app.TopicReady, app.EncodeReady(e.now))
	}
	return nil
}

func wrapHookErr(prefix string, err error) error {
	if errors.Is(err, store.ErrLeaseHeld) {
		// Secondary lease contention inside a hook must retry rather than
		// masquerade as contention on the work item's own FenceKey.
		return fmt.Errorf("%s: %v", prefix, err)
	}
	return fmt.Errorf("%s: %w", prefix, err)
}

func (s *Store) attemptEnded(ctx context.Context, e effects, ev domain.AttemptEnded) error {
	if err := s.appendRecord(e.tx, ev.ItemID, domain.NewAttemptRecord(e.prev, ev)); err != nil {
		return fmt.Errorf("work: attempt log %s/%d: %w", ev.ItemID, ev.No, err)
	}
	hooks := s.opts.Hooks
	if own, ok := s.opts.Own[ev.Kind]; ok && !ev.ByWork() {
		hooks = []app.AttemptEndHook{own}
	}
	for _, h := range hooks {
		if err := h(ctx, e.tx, ev, e.lease); err != nil {
			return wrapHookErr(fmt.Sprintf("work: attempt end hook %s/%d", ev.ItemID, ev.No), err)
		}
	}
	return nil
}

func (s *Store) terminated(ctx context.Context, e effects, ev domain.ItemTerminated) error {
	h := s.opts.Terminal[ev.Kind]
	if h == nil || (ev.State != domain.Dead && ev.State != domain.Cancelled) {
		return nil
	}
	if err := h(ctx, e.tx, *e.r.it, ev, e.lease); err != nil {
		return wrapHookErr(fmt.Sprintf("work: terminal hook %s", ev.ItemID), err)
	}
	return nil
}

// mutate runs a pure domain command on the item r (loaded locked), saves
// it and applies its events. The PG row lock and SQLite's one writer
// serialize every write of the row, so the version CAS cannot conflict
// inside the Tx; a conflict surfaces as store.ErrVersionConflict.
func (s *Store) mutate(ctx context.Context, e effects, cmd func(it *domain.Item) ([]domain.Event, error)) error {
	evs, err := cmd(e.r.it)
	if err != nil {
		return err
	}
	if err := s.saveItem(e.tx, e.r); err != nil {
		return err
	}
	return s.apply(ctx, e, evs)
}
