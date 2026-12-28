package app

import (
	"context"
	"fmt"
	"sync"

	"github.com/mochyai/mochy/internal/execution/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/store"
)

type fakeStream struct{ u *fakeUnit }

func (r fakeStream) Create(_ context.Context, id kernel.ExecID, fenceKey string) error {
	if _, ok := r.u.st.streams[id]; ok {
		return store.ErrStreamExists
	}
	r.u.st.streams[id] = streamRow{fence: fenceKey}
	return nil
}

func (r fakeStream) Head(_ context.Context, id kernel.ExecID) (domain.StreamHead, error) {
	if r.u.heads != nil {
		r.u.heads.Add(1)
	}
	s, ok := r.u.st.streams[id]
	if !ok {
		return domain.StreamHead{}, ErrNotFound
	}
	var control []domain.Chunk
	for _, c := range s.chunks {
		if c.Control() {
			control = append(control, c)
		}
	}
	if n := len(s.chunks); n > 0 {
		return domain.Fold(control, &s.chunks[n-1]), nil
	}
	return domain.Fold(nil, nil), nil
}

func (r fakeStream) PlanHead(ctx context.Context, id kernel.ExecID) (domain.StreamHead, error) {
	return r.Head(ctx, id)
}

func (r fakeStream) ReadRange(_ context.Context, id kernel.ExecID, from int64, limit int) ([]domain.Chunk, error) {
	if r.u.ranges != nil {
		r.u.ranges.Add(1)
	}
	s, ok := r.u.st.streams[id]
	if !ok {
		return nil, ErrNotFound
	}
	if from < 1 || from > int64(len(s.chunks)) {
		return nil, nil
	}
	cs := s.chunks[from-1:]
	return append([]domain.Chunk(nil), cs[:min(limit, len(cs))]...), nil
}

func (r fakeStream) Append(_ context.Context, id kernel.ExecID, expectedSeq int64, lease kernel.LeaseRef, cs []domain.Chunk) error {
	if r.u.onAppend != nil {
		r.u.onAppend(id)
	}
	s, ok := r.u.st.streams[id]
	switch {
	case !ok:
		return ErrNotFound
	case lease.Key != s.fence:
		return store.ErrFenceMismatch
	}
	if l := r.u.st.leases[lease.Key]; !l.held || l.gen != lease.Gen {
		return store.ErrLeaseLost
	}
	if expectedSeq != int64(len(s.chunks)) {
		return fmt.Errorf("%w: expected %d, tail %d", store.ErrSeqConflict, expectedSeq, len(s.chunks))
	}
	for i, c := range cs {
		if c.Seq != expectedSeq+1+int64(i) {
			return fmt.Errorf("fake stream: chunk seq %d at %d", c.Seq, expectedSeq+1+int64(i))
		}
	}
	s.chunks = append(s.chunks, cs...)
	r.u.st.streams[id] = s
	return nil
}

// fakeLeases keeps lease rows in the Tx's state, so they roll back with it.
type fakeLeases struct{}

func state(tx store.Tx) *fakeState { return tx.(fakeTx).u.st }

func (fakeLeases) Acquire(tx store.Tx, key string, _ ...store.AcquireOption) (kernel.LeaseRef, error) {
	st := state(tx)
	l := st.leases[key]
	if l.held {
		return kernel.LeaseRef{}, store.ErrLeaseHeld
	}
	l.gen, l.held = l.gen+1, true
	st.leases[key] = l
	return kernel.LeaseRef{Key: key, Gen: l.gen}, nil
}

// fakeHolds counts the open Holds per key, as store.Process's register;
// stop ends the identity, cancelling every Held ctx.
type fakeHolds struct {
	mu   sync.Mutex
	open map[string]int
	life context.Context
	end  context.CancelFunc
}

func (h *fakeHolds) Hold(ctx context.Context, key string) (context.Context, func()) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.open == nil {
		h.open = map[string]int{}
		h.life, h.end = context.WithCancel(context.Background())
	}
	h.open[key]++
	held, cancel := context.WithCancel(ctx)
	stop := context.AfterFunc(h.life, cancel)
	return held, sync.OnceFunc(func() {
		stop()
		cancel()
		h.mu.Lock()
		defer h.mu.Unlock()
		h.open[key]--
	})
}

func (h *fakeHolds) stop() {
	h.mu.Lock()
	end := h.end
	h.mu.Unlock()
	end()
}

func (h *fakeHolds) count(key string) int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.open[key]
}

func (fakeLeases) Release(tx store.Tx, ref kernel.LeaseRef) error {
	st := state(tx)
	l := st.leases[ref.Key]
	if l.gen != ref.Gen {
		return store.ErrLeaseLost
	}
	l.held = false
	st.leases[ref.Key] = l
	return nil
}

func (fakeLeases) Forget(tx store.Tx, key string) error {
	st := state(tx)
	if st.leases[key].held {
		return store.ErrLeaseHeld
	}
	delete(st.leases, key)
	return nil
}
