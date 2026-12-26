package app

import (
	"context"
	"fmt"
	"sync"

	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/machine/domain"
)

// Connections is the in-process table of daemon connections this process
// holds, plus the in-memory waiters of Local call bodies.
type Connections struct {
	mu      sync.Mutex
	held    map[kernel.MachineID]heldConn
	waiters map[domain.CallID]*waiter
}

// heldConn is one connection with the Hold of its holder key and the
// subscription to its machine topic: held ends when the process stops
// itself or the entry leaves the table; done ends the Hold, the
// subscription and held.
type heldConn struct {
	epoch domain.Epoch
	conn  Conn
	held  context.Context
	wake  <-chan struct{}
	done  func()
}

// newHeldConn also ends the Hold when the process stops itself, whether or
// not KeepHolding runs, so the store's re-registration is not held up.
func newHeldConn(epoch domain.Epoch, c Conn, held context.Context, wake <-chan struct{}, release func()) heldConn {
	release = sync.OnceFunc(release)
	context.AfterFunc(held, release)
	held, cancel := context.WithCancelCause(held)
	return heldConn{epoch: epoch, conn: c, held: held, wake: wake, done: func() {
		cancel(ErrLeaseLost)
		release()
	}}
}

func newConnections() *Connections {
	return &Connections{held: map[kernel.MachineID]heldConn{}, waiters: map[domain.CallID]*waiter{}}
}

// put records conn as the holder of epoch, Held by held and done and woken
// by wake, and returns the connection it replaces, which the caller
// closes. The replaced entry's Hold, or this one's when it lost, ends.
func (t *Connections) put(id kernel.MachineID, epoch domain.Epoch, c Conn, held context.Context, wake <-chan struct{}, done func()) Conn {
	t.mu.Lock()
	old, had := t.held[id]
	if had && old.epoch > epoch {
		t.mu.Unlock()
		done()
		return c
	}
	t.held[id] = newHeldConn(epoch, c, held, wake, done)
	var aborted []*waiter
	if had {
		aborted = t.collectEphemeralLocked(id, old.epoch)
	}
	t.mu.Unlock()
	if had {
		old.done()
		for _, w := range aborted {
			w.abort(domain.Lost())
		}
	}
	if had && old.conn != c {
		return old.conn
	}
	return nil
}

// heldCtx is the Hold ctx and the machine-topic wakeups of id's connection
// at epoch.
func (t *Connections) heldCtx(id kernel.MachineID, epoch domain.Epoch) (context.Context, <-chan struct{}, bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	h, ok := t.held[id]
	if !ok || h.epoch != epoch {
		return nil, nil, false
	}
	return h.held, h.wake, true
}

// Get returns the connection held for id and its epoch.
func (t *Connections) Get(id kernel.MachineID) (Conn, domain.Epoch, bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	h, ok := t.held[id]
	return h.conn, h.epoch, ok
}

// drop removes the entry for id if it is still at epoch.
func (t *Connections) drop(id kernel.MachineID, epoch domain.Epoch) (Conn, bool) {
	t.mu.Lock()
	h, ok := t.held[id]
	if !ok || h.epoch != epoch {
		t.mu.Unlock()
		return nil, false
	}
	delete(t.held, id)
	aborted := t.collectEphemeralLocked(id, epoch)
	t.mu.Unlock()
	h.done()
	for _, w := range aborted {
		w.abort(domain.Lost())
	}
	return h.conn, true
}

func (t *Connections) collectEphemeralLocked(id kernel.MachineID, epoch domain.Epoch) []*waiter {
	var out []*waiter
	for _, w := range t.waiters {
		if w.ephemeral && w.machine == id && w.epoch == epoch {
			out = append(out, w)
		}
	}
	return out
}

// Held lists the machines held now with their epochs.
func (t *Connections) Held() map[kernel.MachineID]domain.Epoch {
	t.mu.Lock()
	defer t.mu.Unlock()
	out := make(map[kernel.MachineID]domain.Epoch, len(t.held))
	for id, h := range t.held {
		out[id] = h.epoch
	}
	return out
}

// Count returns the number of machines currently held by this process.
func (t *Connections) Count() int {
	t.mu.Lock()
	defer t.mu.Unlock()
	return len(t.held)
}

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
