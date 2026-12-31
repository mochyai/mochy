// Package app holds shared cross-replica relay primitives (connection holding
// tables, caller-lease checks, detached cleanup contexts, reusable stream
// waiters, and bounded write coalescers) for L2+ relay services.
package app

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/store"
)

// HeldEntry is a snapshot of one held connection in a Table.
type HeldEntry[ID comparable, Conn any] struct {
	ID    ID
	Epoch int64
	Conn  Conn
}

type heldEntry[Conn any] struct {
	epoch int64
	conn  Conn
	held  context.Context
	wake  <-chan struct{}
	done  func()
}

func newHeldEntry[Conn any](epoch int64, conn Conn, held context.Context, wake <-chan struct{}, release func()) heldEntry[Conn] {
	if release == nil {
		release = func() {}
	}
	release = sync.OnceFunc(release)
	stopAfter := context.AfterFunc(held, release)
	held, cancel := context.WithCancelCause(held)
	return heldEntry[Conn]{
		epoch: epoch,
		conn:  conn,
		held:  held,
		wake:  wake,
		done: func() {
			cancel(store.ErrLeaseLost)
			stopAfter()
			release()
		},
	}
}

// Table tracks connections currently held by this replica, keyed by ID and
// fenced by a monotonically increasing epoch.
type Table[ID comparable, Conn any] struct {
	mu       sync.Mutex
	draining bool
	entries  map[ID]heldEntry[Conn]
}

// NewTable returns an empty connection table.
func NewTable[ID comparable, Conn any]() *Table[ID, Conn] {
	return &Table[ID, Conn]{entries: make(map[ID]heldEntry[Conn])}
}

// StartDrain marks the table as draining so PutIfOpen refuses new connections.
func (t *Table[ID, Conn]) StartDrain() {
	t.mu.Lock()
	t.draining = true
	t.mu.Unlock()
}

// Draining reports whether StartDrain has been called.
func (t *Table[ID, Conn]) Draining() bool {
	t.mu.Lock()
	d := t.draining
	t.mu.Unlock()
	return d
}

// Put installs conn at epoch for id, attaching release to held's cancellation
// via sync.OnceFunc and context.AfterFunc. If a newer epoch is already held,
// Put calls release and returns (false, zero, false) so the caller can close
// the stale incoming connection. If an older or equal epoch was held, Put
// cancels and releases the prior entry with store.ErrLeaseLost and returns
// (true, old.conn, true).
func (t *Table[ID, Conn]) Put(id ID, epoch int64, conn Conn, held context.Context, wake <-chan struct{}, release func()) (installed bool, evicted Conn, hasEvicted bool) {
	installed, evicted, hasEvicted, _ = t.put(false, id, epoch, conn, held, wake, release)
	return installed, evicted, hasEvicted
}

// PutIfOpen behaves like Put, but atomically checks Draining under the table
// lock. When draining, release is called and (false, zero, false, true) is
// returned.
func (t *Table[ID, Conn]) PutIfOpen(id ID, epoch int64, conn Conn, held context.Context, wake <-chan struct{}, release func()) (installed bool, evicted Conn, hasEvicted bool, draining bool) {
	return t.put(true, id, epoch, conn, held, wake, release)
}

func (t *Table[ID, Conn]) put(checkDrain bool, id ID, epoch int64, conn Conn, held context.Context, wake <-chan struct{}, release func()) (installed bool, evicted Conn, hasEvicted bool, draining bool) {
	if release == nil {
		release = func() {}
	}
	release = sync.OnceFunc(release)

	t.mu.Lock()
	if checkDrain && t.draining {
		t.mu.Unlock()
		release()
		var zero Conn
		return false, zero, false, true
	}
	cur, had := t.entries[id]
	if had && cur.epoch > epoch {
		t.mu.Unlock()
		release()
		var zero Conn
		return false, zero, false, false
	}
	t.entries[id] = newHeldEntry(epoch, conn, held, wake, release)
	t.mu.Unlock()

	if had {
		cur.done()
		return true, cur.conn, true, false
	}
	var zero Conn
	return true, zero, false, false
}

// HeldCtx returns the derived hold context and wakeup channel for id at epoch.
func (t *Table[ID, Conn]) HeldCtx(id ID, epoch int64) (context.Context, <-chan struct{}, bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	e, ok := t.entries[id]
	if !ok || e.epoch != epoch {
		return nil, nil, false
	}
	return e.held, e.wake, true
}

// Get returns the currently held connection and epoch for id.
func (t *Table[ID, Conn]) Get(id ID) (Conn, int64, bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	e, ok := t.entries[id]
	if !ok {
		var zero Conn
		return zero, 0, false
	}
	return e.conn, e.epoch, true
}

// All returns a snapshot of every entry currently held in the table.
func (t *Table[ID, Conn]) All() []HeldEntry[ID, Conn] {
	t.mu.Lock()
	defer t.mu.Unlock()
	out := make([]HeldEntry[ID, Conn], 0, len(t.entries))
	for id, e := range t.entries {
		out = append(out, HeldEntry[ID, Conn]{ID: id, Epoch: e.epoch, Conn: e.conn})
	}
	return out
}

// Held returns a map of every currently held ID to its epoch.
func (t *Table[ID, Conn]) Held() map[ID]int64 {
	t.mu.Lock()
	defer t.mu.Unlock()
	out := make(map[ID]int64, len(t.entries))
	for id, e := range t.entries {
		out[id] = e.epoch
	}
	return out
}

// Count returns the number of entries currently held in the table.
func (t *Table[ID, Conn]) Count() int {
	t.mu.Lock()
	defer t.mu.Unlock()
	return len(t.entries)
}

// Drop removes id if it is still held at epoch, cancelling and releasing its
// hold, and returns the removed connection.
func (t *Table[ID, Conn]) Drop(id ID, epoch int64) (Conn, bool) {
	t.mu.Lock()
	e, ok := t.entries[id]
	if !ok || e.epoch != epoch {
		t.mu.Unlock()
		var zero Conn
		return zero, false
	}
	delete(t.entries, id)
	t.mu.Unlock()
	e.done()
	return e.conn, true
}

// RunHoldLoop runs onTick whenever wake signals or resync elapses on clk,
// until ctx ends, the hold for (id, epoch) ends, or onTick returns an error.
// When the hold was lost (or not present), lost is true and err wraps
// store.ErrLeaseLost.
func (t *Table[ID, Conn]) RunHoldLoop(ctx context.Context, clk kernel.Clock, id ID, epoch int64, resync time.Duration, onTick func(context.Context) error) (lost bool, err error) {
	held, wake, ok := t.HeldCtx(id, epoch)
	if !ok {
		return true, store.ErrLeaseLost
	}
	for {
		var (
			timer    kernel.Timer
			resyncCh <-chan time.Time
		)
		if resync > 0 {
			timer = clk.NewTimer(resync)
			resyncCh = timer.C()
		}
		select {
		case <-ctx.Done():
			if timer != nil {
				timer.Stop()
			}
			return false, ctx.Err()
		case <-held.Done():
			if timer != nil {
				timer.Stop()
			}
			return true, heldLostErr(held)
		case _, wakeOK := <-wake:
			if timer != nil {
				timer.Stop()
			}
			if !wakeOK {
				wake = nil
				continue
			}
		case <-resyncCh:
		}
		if ctx.Err() != nil {
			return false, ctx.Err()
		}
		if held.Err() != nil {
			return true, heldLostErr(held)
		}
		if onTick != nil {
			if err := onTick(ctx); err != nil {
				return errors.Is(err, store.ErrLeaseLost), err
			}
		}
	}
}

func heldLostErr(held context.Context) error {
	if cause := context.Cause(held); cause != nil && !errors.Is(cause, store.ErrLeaseLost) {
		return fmt.Errorf("%w: %w", store.ErrLeaseLost, cause)
	}
	return store.ErrLeaseLost
}
