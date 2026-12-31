package app_test

import (
	"context"
	"time"

	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/machine/app"
	"github.com/mochyai/mochy/internal/machine/domain"
	"github.com/mochyai/mochy/internal/store"
)

// lockedReader reads committed state outside a Tx.
type lockedReader struct{ s *memStore }

func (r lockedReader) with() (*state, func()) { r.s.mu.Lock(); return r.s.st, r.s.mu.Unlock }

// Snapshot holds the lock for all of fn, so no commit lands between its
// reads.
func (r lockedReader) Snapshot(_ context.Context, fn func(app.Reader) error) error {
	st, done := r.with()
	defer done()
	return fn(st)
}

func (r lockedReader) GetMachine(ctx context.Context, id kernel.MachineID) (*domain.Machine, int64, error) {
	st, done := r.with()
	defer done()
	return st.GetMachine(ctx, id)
}
func (r lockedReader) ListMachines(ctx context.Context, o kernel.OwnerID) ([]*domain.Machine, error) {
	st, done := r.with()
	defer done()
	return st.ListMachines(ctx, o)
}
func (r lockedReader) Holding(ctx context.Context, id kernel.MachineID) (domain.Holding, error) {
	st, done := r.with()
	defer done()
	return st.Holding(ctx, id)
}
func (r lockedReader) GetCall(ctx context.Context, id domain.CallID) (*domain.Call, int64, error) {
	st, done := r.with()
	defer done()
	return st.GetCall(ctx, id)
}
func (r lockedReader) ListCalls(ctx context.Context, f app.CallFilter) ([]*domain.Call, error) {
	st, done := r.with()
	defer done()
	return st.ListCalls(ctx, f)
}
func (r lockedReader) ReadBody(ctx context.Context, id domain.CallID, after kernel.Seq, limit int) ([]domain.BodyChunk, error) {
	st, done := r.with()
	defer done()
	return st.ReadBody(ctx, id, after, limit)
}
func (r lockedReader) DeadCallers(ctx context.Context, refs []kernel.LeaseRef) (map[kernel.LeaseRef]bool, error) {
	st, done := r.with()
	defer done()
	return st.DeadCallers(ctx, refs)
}
func (r lockedReader) ListDue(ctx context.Context, now time.Time) (app.DueSet, error) {
	st, done := r.with()
	defer done()
	return st.ListDue(ctx, now)
}

// procAtomic runs transactions as one process, the lease holder name. It
// is a Transactor, bind its Binder; Do is the tests' shorthand.
type procAtomic struct {
	s    *memStore
	proc string
}

// memHandle is the store.Tx procAtomic's InTx hands out.
type memHandle struct {
	store.TxSeal
	tx        app.Tx
	committed []func()
	done      chan struct{}
}

func (h *memHandle) OnCommit(fn func())    { h.committed = append(h.committed, fn) }
func (h *memHandle) Done() <-chan struct{} { return h.done }

func (a procAtomic) InTx(ctx context.Context, fn func(context.Context, store.Tx) error, _ ...store.TxOption) error {
	h := &memHandle{done: make(chan struct{})}
	err := a.Do(ctx, func(tx app.Tx) error { h.tx = tx; return fn(ctx, h) })
	close(h.done)
	if err == nil {
		for _, fn := range h.committed {
			fn()
		}
	}
	return err
}
func (procAtomic) bind(h store.Tx) app.Tx { return h.(*memHandle).tx }

func (a procAtomic) Do(ctx context.Context, fn func(app.Tx) error) error {
	a.s.mu.Lock()
	backup := a.s.st.clone()
	tx := &memTx{state: a.s.st, proc: a.proc}
	err := fn(tx)
	if err != nil {
		*a.s.st = backup
	} else {
		a.s.emitted = append(a.s.emitted, tx.topics...)
	}
	a.s.mu.Unlock()
	if err == nil {
		for _, t := range tx.topics {
			a.s.bus.publish(t)
		}
	}
	return err
}

type memTx struct {
	*state
	proc   string
	topics []string
}

func (t *memTx) Err() error { return nil }

func (t *memTx) CreateMachine(m *domain.Machine) error {
	if _, ok := t.machines[m.ID()]; ok {
		return app.ErrConflict
	}
	if fp := m.Snapshot().Fingerprint; fp != "" {
		for _, row := range t.machines {
			if row.snap.Fingerprint == fp {
				return app.ErrConflict
			}
		}
	}
	t.machines[m.ID()] = machineRow{snap: m.Snapshot(), ver: 1}
	return nil
}

// SaveMachine keeps the stored HoldingEnded, as the SQL adapter does.
func (t *memTx) SaveMachine(m *domain.Machine, ver int64) error {
	r := t.machines[m.ID()]
	if r.ver != ver {
		return app.ErrConflict
	}
	snap := m.Snapshot()
	snap.HoldingEnded = r.snap.HoldingEnded
	t.machines[m.ID()] = machineRow{snap: snap, ver: ver + 1}
	return nil
}

func (t *memTx) EndHolding(id kernel.MachineID, end domain.HoldingEnd) error {
	if r, ok := t.machines[id]; ok && r.snap.HoldingEnded.Epoch < end.Epoch {
		r.snap.HoldingEnded = end
		t.machines[id] = r
	}
	return nil
}

func (t *memTx) CreateCall(c *domain.Call) error {
	if _, ok := t.calls[c.ID()]; ok {
		return app.ErrConflict
	}
	t.calls[c.ID()] = callRow{snap: c.Snapshot(), ver: 1}
	return nil
}

func (t *memTx) SaveCall(c *domain.Call, ver int64) error {
	if t.calls[c.ID()].ver != ver {
		return app.ErrConflict
	}
	t.calls[c.ID()] = callRow{snap: c.Snapshot(), ver: ver + 1}
	return nil
}

func (t *memTx) PurgeCalls(before time.Time, limit int) (int, error) {
	n := 0
	for id, r := range t.calls {
		if n < limit && r.snap.State == domain.CallEndedState && !r.snap.Deadline.After(before) && !r.snap.EndedAt.After(before) {
			delete(t.calls, id)
			delete(t.bodies, id)
			n++
		}
	}
	return n, nil
}

func (t *memTx) valid(ref kernel.LeaseRef) bool {
	l, ok := t.leases[ref.Key]
	return ok && l.holder != "" && l.gen == ref.Gen
}

func (t *memTx) AppendChunks(id domain.CallID, expected kernel.Seq, lease kernel.LeaseRef, chunks []domain.BodyChunk) error {
	if !t.valid(lease) {
		return app.ErrLeaseLost
	}
	if kernel.Seq(len(t.bodies[id])) != expected {
		return app.ErrConflict
	}
	t.bodies[id] = append(t.bodies[id], chunks...)
	t.appends++
	return nil
}

func (t *memTx) AcquireLease(key string) (kernel.LeaseRef, error) {
	l := t.leases[key]
	l.gen, l.holder = l.gen+1, t.proc
	t.leases[key] = l
	return kernel.LeaseRef{Key: key, Gen: l.gen}, nil
}

func (t *memTx) CheckLease(ref kernel.LeaseRef) error {
	if !t.valid(ref) {
		return app.ErrLeaseLost
	}
	return nil
}

func (t *memTx) CheckCaller(ref kernel.LeaseRef) (bool, error) {
	if ref == (kernel.LeaseRef{}) {
		return true, nil
	}
	l, ok := t.leases[ref.Key]
	return ok && l.gen == ref.Gen && t.live(l), nil
}

func (t *memTx) ReleaseLease(ref kernel.LeaseRef) error {
	if !t.valid(ref) {
		return app.ErrLeaseLost
	}
	l := t.leases[ref.Key]
	l.holder = ""
	t.leases[ref.Key] = l
	return nil
}

// FenceLease releases the key as the store does: its gen is kept.
func (t *memTx) FenceLease(key string) error {
	if l, ok := t.leases[key]; ok {
		l.holder = ""
		t.leases[key] = l
	}
	return nil
}

func (t *memTx) Emit(topic string) { t.topics = append(t.topics, topic) }
