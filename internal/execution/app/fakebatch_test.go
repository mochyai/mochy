package app

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/execution/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/store"
	workapp "github.com/mochyai/mochy/internal/work/app"
	workdomain "github.com/mochyai/mochy/internal/work/domain"
)

type batchWrite struct {
	lease kernel.LeaseRef
	cs    []domain.Chunk
	res   chan error
}

// fakeBatcher queues writes until the test calls flush, which appends each
// stream's queue in one fake Tx, like one batch period. A cut settles as
// the real one does: on its Tx's commit, or put back by the next Cut or
// flush once its Tx is done without one.
type fakeBatcher struct {
	db *fakeDB

	mu      sync.Mutex
	opened  map[kernel.ExecID]int64
	queued  map[kernel.ExecID][]batchWrite
	adopted map[kernel.ExecID]kernel.ExecID // child -> parent
	cuts    map[*fakeCut]bool
}

type fakeCut struct {
	id kernel.ExecID
	ws []batchWrite
	tx store.Tx
}

func newFakeBatcher(db *fakeDB) *fakeBatcher {
	return &fakeBatcher{db: db, opened: map[kernel.ExecID]int64{},
		queued: map[kernel.ExecID][]batchWrite{}, adopted: map[kernel.ExecID]kernel.ExecID{},
		cuts: map[*fakeCut]bool{}}
}

func (b *fakeBatcher) Write(id kernel.ExecID, lease kernel.LeaseRef, cs []domain.Chunk) <-chan error {
	res := make(chan error, 1)
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.opened[id] != lease.Gen {
		res <- domain.ErrNoGenStart
		return res
	}
	b.queued[id] = append(b.queued[id], batchWrite{lease, cs, res})
	return res
}

// Settled returns at once: flush runs synchronously in the test.
func (b *fakeBatcher) Settled(context.Context) error { return nil }

func (b *fakeBatcher) Opened(id kernel.ExecID, lease kernel.LeaseRef, _ domain.Kind) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.opened[id] = lease.Gen
}

func (b *fakeBatcher) Adopt(parent, child kernel.ExecID, _ kernel.LeaseRef) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.adopted[child] = parent
}

func (b *fakeBatcher) Cut(tx store.Tx, id kernel.ExecID) ([]domain.Chunk, int64, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.settleEnded()
	ws := b.queued[id]
	delete(b.queued, id)
	if len(ws) == 0 {
		return nil, 0, nil
	}
	c := &fakeCut{id: id, ws: ws, tx: tx}
	b.cuts[c] = true
	tx.OnCommit(func() {
		b.mu.Lock()
		defer b.mu.Unlock()
		b.endCut(c, true)
	})
	var cs []domain.Chunk
	for _, w := range ws {
		cs = append(cs, w.cs...)
	}
	return cs, cs[0].Seq - 1, nil
}

// settleEnded puts back the writes of cuts whose Tx is done uncommitted.
// Caller holds b.mu.
func (b *fakeBatcher) settleEnded() {
	for c := range b.cuts {
		select {
		case <-c.tx.Done():
			b.endCut(c, false)
		default:
		}
	}
}

// endCut settles c once. Caller holds b.mu.
func (b *fakeBatcher) endCut(c *fakeCut, committed bool) {
	if !b.cuts[c] {
		return
	}
	delete(b.cuts, c)
	if committed {
		for _, w := range c.ws {
			w.res <- nil
		}
		return
	}
	b.queued[c.id] = append(c.ws, b.queued[c.id]...)
}

// flush appends every queued stream in its own fake Tx and answers the
// writers with the outcome.
func (b *fakeBatcher) flush() {
	b.mu.Lock()
	b.settleEnded()
	queued := b.queued
	b.queued = map[kernel.ExecID][]batchWrite{}
	b.mu.Unlock()
	for id, ws := range queued {
		var cs []domain.Chunk
		for _, w := range ws {
			cs = append(cs, w.cs...)
		}
		err := b.db.flushDo(func(u Unit) error {
			return u.Stream().Append(context.Background(), id, cs[0].Seq-1, ws[0].lease, cs)
		})
		for _, w := range ws {
			w.res <- err
		}
	}
}

type fakeTail struct {
	mu   sync.Mutex
	subs map[*chan struct{}]bool // Subscribe channels
	wake map[*chan struct{}]bool // SubscribeStream's wake channels
	own  map[*chan struct{}]bool // SubscribeStream's own channels
}

func newFakeTail() *fakeTail {
	return &fakeTail{subs: map[*chan struct{}]bool{}, wake: map[*chan struct{}]bool{}, own: map[*chan struct{}]bool{}}
}

// Subscribe wakes on every commit; the contract allows spurious wakes.
func (t *fakeTail) Subscribe(context.Context, ...string) (<-chan struct{}, func()) {
	return t.add(t.subs)
}

// SubscribeStream wakes own on the batcher's flushes, wake on every other
// commit.
func (t *fakeTail) SubscribeStream(context.Context, kernel.ExecID) (<-chan struct{}, <-chan struct{}, func()) {
	wake, cw := t.add(t.wake)
	own, co := t.add(t.own)
	return wake, own, func() { cw(); co() }
}

func (t *fakeTail) ByIDsAt(context.Context, store.Snapshot, []kernel.ExecID) ([]*domain.Execution, error) {
	return nil, ErrInvalidDeps
}

func (t *fakeTail) add(set map[*chan struct{}]bool) (<-chan struct{}, func()) {
	ch := make(chan struct{}, 1)
	t.mu.Lock()
	set[&ch] = true
	t.mu.Unlock()
	return ch, func() {
		t.mu.Lock()
		delete(set, &ch)
		t.mu.Unlock()
	}
}

// notify wakes the Subscribe channels and, per stream, own for a flush
// and wake for any other commit.
func (t *fakeTail) notify(flush bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	stream := t.wake
	if flush {
		stream = t.own
	}
	for _, set := range []map[*chan struct{}]bool{t.subs, stream} {
		for ch := range set {
			select {
			case *ch <- struct{}{}:
			default:
			}
		}
	}
}

// ownPending counts own wakes no reader has taken yet.
func (t *fakeTail) ownPending() int {
	t.mu.Lock()
	defer t.mu.Unlock()
	n := 0
	for ch := range t.own {
		n += len(*ch)
	}
	return n
}

// wakeAll is another process's commit, or a Resync: every reader wakes.
func (t *fakeTail) wakeAll() { t.notify(false) }

// fakeWork records the work items a stop voided or woke, in the Tx's
// state. An item in started cannot be voided.
type fakeWork struct{}

func (fakeWork) VoidTx(_ context.Context, tx store.Tx, ref workapp.ItemRef) error {
	st := state(tx)
	if st.started[workdomain.ItemID(ref.ID)] {
		return workdomain.ErrNotVoidable
	}
	st.voided = append(st.voided, workdomain.ItemID(ref.ID))
	return nil
}

func (fakeWork) WakeTx(_ context.Context, tx store.Tx, ref workapp.ItemRef, at time.Time) error {
	st := state(tx)
	if st.wakeErr != nil {
		return st.wakeErr
	}
	st.woken = append(st.woken, workdomain.ItemID(ref.ID))
	st.wokenAt = append(st.wokenAt, at)
	return nil
}

// fakeHints delivers only what a test publishes or a resync.
type fakeHints struct {
	mu   sync.Mutex
	subs []chan store.Hint
}

func (h *fakeHints) Subscribe(ctx context.Context, _ ...string) <-chan store.Hint {
	ch := make(chan store.Hint, 16)
	h.mu.Lock()
	h.subs = append(h.subs, ch)
	h.mu.Unlock()
	return ch
}

func (h *fakeHints) send(hint store.Hint) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, ch := range h.subs {
		ch <- hint
	}
}

func (h *fakeHints) publish(topic string, id kernel.ExecID) {
	h.send(store.Hint{Topic: topic, Payload: []byte(id)})
}
func (h *fakeHints) resync() { h.send(store.Hint{Topic: store.ResyncTopic}) }

type harness struct {
	*Service
	db    *fakeDB
	batch *fakeBatcher
	holds *fakeHolds
	hints *fakeHints
}

var t0 = time.Date(2026, 10, 30, 12, 0, 0, 0, time.UTC)

// fixedClock stands still at t0; the use cases only read Now.
type fixedClock struct{}

func (fixedClock) Now() time.Time { return t0 }

func (fixedClock) NewTimer(d time.Duration) kernel.Timer { return wallTimer{time.NewTimer(d)} }

type wallTimer struct{ t *time.Timer }

func (w wallTimer) C() <-chan time.Time { return w.t.C }
func (w wallTimer) Stop() bool          { return w.t.Stop() }

func newHarness(t *testing.T) *harness {
	t.Helper()
	return newHarnessReading(t, 0)
}

// newHarnessReading is newHarness whose Follow reads up to batch chunks
// at a time, the default when batch is 0.
func newHarnessReading(t *testing.T, batch int) *harness {
	t.Helper()
	db := newFakeDB()
	b := newFakeBatcher(db)
	holds := &fakeHolds{}
	hints := &fakeHints{}
	s, err := New(Deps{
		Tx: db, Bind: db.bind, Leases: fakeLeases{}, Holds: holds, Batcher: b, Tail: db.tail,
		Hints: hints, Work: fakeWork{}, Clock: fixedClock{}, ReadBatch: batch,
	})
	if err != nil {
		t.Fatal(err)
	}
	return &harness{Service: s, db: db, batch: b, holds: holds, hints: hints}
}
