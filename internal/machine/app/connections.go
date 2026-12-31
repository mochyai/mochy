package app

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"sync/atomic"

	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/machine/domain"
	relayapp "github.com/mochyai/mochy/internal/relay/app"
)

type coalescerEntry struct {
	co              *relayapp.Coalescer[pendingFrame]
	nonEmptyFlushed atomic.Int32
}

// Connections is the in-process table of daemon connections this process
// holds, plus the in-memory waiters of Local call bodies and per-call log
// coalescers.
type Connections struct {
	table *relayapp.Table[kernel.MachineID, Conn]

	mu         sync.Mutex
	waiters    map[domain.CallID]*waiter
	coalescers map[coalescerKey]*coalescerEntry
}

func newConnections() *Connections {
	return &Connections{
		table:      relayapp.NewTable[kernel.MachineID, Conn](),
		waiters:    map[domain.CallID]*waiter{},
		coalescers: map[coalescerKey]*coalescerEntry{},
	}
}

// StartDrain marks this process's connection table as draining.
func (t *Connections) StartDrain() { t.table.StartDrain() }

// putIfOpen records c as the holder of epoch when this process is not draining
// and no newer epoch is already held. It returns whether c was installed, any
// evicted prior connection for the caller to close, and whether drain rejected
// the connection.
func (t *Connections) putIfOpen(id kernel.MachineID, epoch domain.Epoch, c Conn, held context.Context, wake <-chan struct{}, done func()) (installed bool, evicted Conn, draining bool) {
	var hasEvicted bool
	installed, evicted, hasEvicted, draining = t.table.PutIfOpen(id, int64(epoch), c, held, wake, done)
	if !installed {
		return false, nil, draining
	}
	if hasEvicted {
		t.abortEphemeralBefore(id, epoch)
		t.closeCoalescersBefore(id, epoch)
		return true, evicted, false
	}
	return true, nil, false
}

// heldCtx is the Hold ctx and the machine-topic wakeups of id's connection
// at epoch.
func (t *Connections) heldCtx(id kernel.MachineID, epoch domain.Epoch) (context.Context, <-chan struct{}, bool) {
	return t.table.HeldCtx(id, int64(epoch))
}

// Get returns the connection held for id and its epoch.
func (t *Connections) Get(id kernel.MachineID) (Conn, domain.Epoch, bool) {
	c, e, ok := t.table.Get(id)
	return c, domain.Epoch(e), ok
}

// drop removes the entry for id if it is still at epoch.
func (t *Connections) drop(id kernel.MachineID, epoch domain.Epoch) (Conn, bool) {
	c, ok := t.table.Drop(id, int64(epoch))
	if !ok {
		return nil, false
	}
	t.abortEphemeral(id, epoch)
	t.closeCoalescers(id, epoch)
	return c, true
}

func (t *Connections) abortEphemeral(id kernel.MachineID, epoch domain.Epoch) {
	t.mu.Lock()
	var aborted []*waiter
	for _, w := range t.waiters {
		if w.ephemeral && w.machine == id && w.epoch == epoch {
			aborted = append(aborted, w)
		}
	}
	t.mu.Unlock()
	for _, w := range aborted {
		w.abort(domain.Lost())
	}
}

func (t *Connections) abortEphemeralBefore(id kernel.MachineID, epoch domain.Epoch) {
	t.mu.Lock()
	var aborted []*waiter
	for _, w := range t.waiters {
		if w.ephemeral && w.machine == id && w.epoch < epoch {
			aborted = append(aborted, w)
		}
	}
	t.mu.Unlock()
	for _, w := range aborted {
		w.abort(domain.Lost())
	}
}

func (t *Connections) getOrCreateCoalescer(key coalescerKey, build func(*coalescerEntry) *relayapp.Coalescer[pendingFrame]) (*coalescerEntry, bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if e, ok := t.coalescers[key]; ok {
		return e, false
	}
	e := &coalescerEntry{}
	e.co = build(e)
	t.coalescers[key] = e
	return e, true
}

func (t *Connections) takeCoalescer(key coalescerKey) (*relayapp.Coalescer[pendingFrame], bool) {
	t.mu.Lock()
	e, ok := t.coalescers[key]
	if ok {
		delete(t.coalescers, key)
	}
	t.mu.Unlock()
	if !ok {
		return nil, false
	}
	return e.co, true
}

func (t *Connections) deleteCoalescerIf(key coalescerKey, target *relayapp.Coalescer[pendingFrame]) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	if e, ok := t.coalescers[key]; ok && e.co == target {
		delete(t.coalescers, key)
		return true
	}
	return false
}

func (t *Connections) closeCallCoalescer(id kernel.MachineID, cid domain.CallID) {
	t.mu.Lock()
	var list []*relayapp.Coalescer[pendingFrame]
	for k, e := range t.coalescers {
		if k.machine == id && k.callID == cid {
			list = append(list, e.co)
			delete(t.coalescers, k)
		}
	}
	t.mu.Unlock()
	closeCoalescerList(id, list)
}

func (t *Connections) closeCoalescers(id kernel.MachineID, epoch domain.Epoch) {
	t.mu.Lock()
	var list []*relayapp.Coalescer[pendingFrame]
	for k, e := range t.coalescers {
		if k.machine == id && k.epoch == epoch {
			list = append(list, e.co)
			delete(t.coalescers, k)
		}
	}
	t.mu.Unlock()
	closeCoalescerList(id, list)
}

func (t *Connections) closeCoalescersBefore(id kernel.MachineID, epoch domain.Epoch) {
	t.mu.Lock()
	var list []*relayapp.Coalescer[pendingFrame]
	for k, e := range t.coalescers {
		if k.machine == id && k.epoch < epoch {
			list = append(list, e.co)
			delete(t.coalescers, k)
		}
	}
	t.mu.Unlock()
	closeCoalescerList(id, list)
}

func closeCoalescerList(id kernel.MachineID, list []*relayapp.Coalescer[pendingFrame]) {
	for _, co := range list {
		if err := co.Close(); err != nil && !errors.Is(err, ErrLeaseLost) {
			slog.Warn("machine: flush body coalescer on connection end", "machine_id", id, "err", err)
		}
	}
}

// Held lists the machines held now with their epochs.
func (t *Connections) Held() map[kernel.MachineID]domain.Epoch {
	raw := t.table.Held()
	out := make(map[kernel.MachineID]domain.Epoch, len(raw))
	for id, e := range raw {
		out[id] = domain.Epoch(e)
	}
	return out
}

// Count returns the number of machines currently held by this process.
func (t *Connections) Count() int { return t.table.Count() }

func (t *Connections) addWaiter(id domain.CallID, w *waiter) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	if _, exists := t.waiters[id]; exists {
		return false
	}
	t.waiters[id] = w
	return true
}

func (t *Connections) waiter(id domain.CallID) (*waiter, bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	w, ok := t.waiters[id]
	return w, ok
}

func (t *Connections) removeWaiter(id domain.CallID, w *waiter) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.waiters[id] == w {
		delete(t.waiters, id)
	}
	w.close()
}

// waiterBuffer bounds how far memory delivery may run ahead of the reader;
// past it a durable body switches to the log, and an ephemeral body truncates.
const waiterBuffer = 256

type deliverStatus uint8

const (
	deliverOK deliverStatus = iota + 1
	deliverDup
	deliverSpill
	deliverTruncated
)

// waiter is the in-process reader of one Local call body. Once closed,
// every later frame of a durable call goes to the log, so order is kept.
type waiter struct {
	machine   kernel.MachineID
	epoch     domain.Epoch
	caller    kernel.LeaseRef
	ephemeral bool
	conn      Conn

	mu     sync.Mutex
	buf    []domain.BodyChunk
	last   kernel.Seq
	bytes  int64
	ended  bool
	closed bool
	notify chan struct{}
}

func newWaiter(id kernel.MachineID, epoch domain.Epoch, caller kernel.LeaseRef) *waiter {
	return &waiter{machine: id, epoch: epoch, caller: caller, notify: make(chan struct{}, 1)}
}

func newEphemeralWaiter(id kernel.MachineID, epoch domain.Epoch, conn Conn) *waiter {
	return &waiter{machine: id, epoch: epoch, ephemeral: true, conn: conn, notify: make(chan struct{}, 1)}
}

// deliver validates ch against the same seq and size invariants as
// domain.AppendChunks and buffers it for the reader. A gap returns
// domain.ErrBodyGap and an oversized chunk returns domain.ErrBodyTooLarge,
// both unacked. Passing MaxBodyBytes ends the body with FailureTruncated.
func (w *waiter) deliver(ch domain.BodyChunk) (deliverStatus, domain.BodyChunk, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.ended || ch.Seq <= w.last {
		return deliverDup, domain.BodyChunk{}, nil
	}
	if ch.Seq != w.last+1 {
		return 0, domain.BodyChunk{}, fmt.Errorf("%w: seq %d after %d", domain.ErrBodyGap, ch.Seq, w.last)
	}
	if len(ch.Data) > domain.MaxChunkBytes {
		return 0, domain.BodyChunk{}, fmt.Errorf("%w: chunk %d bytes", domain.ErrBodyTooLarge, len(ch.Data))
	}
	if w.closed || len(w.buf) >= waiterBuffer {
		if w.ephemeral {
			end := domain.Failed(domain.FailureTruncated)
			trunc := domain.BodyChunk{Seq: ch.Seq, End: &end}
			w.buf, w.last, w.ended, w.closed = append(w.buf, trunc), ch.Seq, true, true
			w.signalLocked()
			return deliverTruncated, trunc, nil
		}
		w.closed = true
		return deliverSpill, domain.BodyChunk{}, nil
	}
	if w.bytes+int64(len(ch.Data)) > domain.MaxBodyBytes {
		end := domain.Failed(domain.FailureTruncated)
		trunc := domain.BodyChunk{Seq: ch.Seq, End: &end}
		w.buf, w.last, w.ended = append(w.buf, trunc), ch.Seq, true
		w.signalLocked()
		return deliverTruncated, trunc, nil
	}
	w.bytes += int64(len(ch.Data))
	w.buf, w.last = append(w.buf, ch), ch.Seq
	if ch.End != nil {
		w.ended = true
	}
	w.signalLocked()
	return deliverOK, ch, nil
}

// abort terminates an ephemeral waiter with outcome o when its connection
// closes or is superseded.
func (w *waiter) abort(o domain.Outcome) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.ended || w.closed {
		w.closed = true
		w.signalLocked()
		return
	}
	w.last++
	w.buf = append(w.buf, domain.BodyChunk{Seq: w.last, End: &o})
	w.ended = true
	w.closed = true
	w.signalLocked()
}

func (w *waiter) signalLocked() {
	select {
	case w.notify <- struct{}{}:
	default:
	}
}

// take returns the buffered chunks; closed reports that no more will come.
func (w *waiter) take() (chunks []domain.BodyChunk, closed bool) {
	w.mu.Lock()
	defer w.mu.Unlock()
	chunks, w.buf = w.buf, nil
	return chunks, w.closed
}

func (w *waiter) close() {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.closed = true
	w.signalLocked()
}
