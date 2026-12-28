package app

import (
	"context"
	"iter"
	"maps"
	"slices"
	"sync"

	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/domain"
	"github.com/mochyai/mochy/internal/store/query"
)

// fakeLeases keeps key rows in memory and judges them with the domain
// Lease; liveness comes from procs.
type fakeLeases struct {
	mu     sync.Mutex
	rows   map[string]domain.LeaseState
	procs  *fakeProcesses
	shared [][]string
	locked [][]string
}

func newFakeLeases(procs *fakeProcesses) *fakeLeases {
	return &fakeLeases{rows: map[string]domain.LeaseState{}, procs: procs}
}

func (f *fakeLeases) lease(key string) *domain.Lease {
	if s, ok := f.rows[key]; ok {
		return domain.RestoreLease(s)
	}
	return domain.NewLease(key)
}

func (f *fakeLeases) save(l *domain.Lease) { s := l.Snapshot(); f.rows[s.Key] = s }

func (f *fakeLeases) Acquire(_ query.Q, key, me string, steal bool) (kernel.LeaseRef, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if !f.procs.alive(me) {
		return kernel.LeaseRef{}, store.ErrProcessStopped
	}
	l := f.lease(key)
	var ref kernel.LeaseRef
	if steal {
		ref = l.Steal(me)
	} else {
		var err error
		if ref, err = l.Acquire(me, f.procs.alive(l.Snapshot().Holder)); err != nil {
			return kernel.LeaseRef{}, err
		}
	}
	f.save(l)
	return ref, nil
}

func (f *fakeLeases) LockFree(_ query.Q, key, me string) (int64, bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if !f.procs.alive(me) {
		return 0, false, store.ErrProcessStopped
	}
	s, ok := f.rows[key]
	if !ok {
		f.rows[key] = domain.LeaseState{Key: key, Gen: 0, Holder: ""}
		return 0, true, nil
	}
	if s.Holder != "" && f.procs.alive(s.Holder) {
		return 0, false, store.ErrLeaseHeld
	}
	return s.Gen, false, nil
}

func (f *fakeLeases) CommitTransient(_ query.Q, key string, prevGen, nextGen int64) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	s, ok := f.rows[key]
	if !ok || s.Gen != prevGen {
		return false, nil
	}
	f.rows[key] = domain.LeaseState{Key: key, Gen: nextGen, Holder: ""}
	return true, nil
}

func (f *fakeLeases) DiscardTransient(_ query.Q, key string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if s, ok := f.rows[key]; ok && s.Gen == 0 && s.Holder == "" {
		delete(f.rows, key)
	}
	return nil
}

// set writes a row directly, as another process would.
func (f *fakeLeases) set(s domain.LeaseState) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.rows[s.Key] = s
}

func (f *fakeLeases) Release(_ query.Q, ref kernel.LeaseRef) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	l := f.lease(ref.Key)
	if l.Release(ref) != nil {
		return false, nil
	}
	f.save(l)
	return true, nil
}

func (f *fakeLeases) Share(_ query.Q, keys []string) (map[string]domain.LeaseState, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.shared = append(f.shared, keys)
	out := map[string]domain.LeaseState{}
	for _, k := range keys {
		if s, ok := f.rows[k]; ok {
			out[k] = s
		}
	}
	return out, nil
}

func (f *fakeLeases) Lock(_ query.Q, keys []string) (map[string]domain.LeaseState, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.locked = append(f.locked, keys)
	out := map[string]domain.LeaseState{}
	for _, k := range keys {
		if s, ok := f.rows[k]; ok {
			out[k] = s
		}
	}
	return out, nil
}

func (f *fakeLeases) ShareSkipLocked(tx query.Q, keys []string) (map[string]domain.LeaseState, []string, error) {
	rows, err := f.Share(tx, keys)
	return rows, nil, err
}

func (f *fakeLeases) Get(_ query.Q, keys []string) ([]store.LeaseInfo, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []store.LeaseInfo
	for _, k := range keys {
		l := f.lease(k)
		if info, err := l.Info(f.procs.alive(l.Snapshot().Holder)); err == nil {
			out = append(out, info)
		}
	}
	return out, nil
}

func (f *fakeLeases) Forget(_ query.Q, key string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	l := f.lease(key)
	if err := l.Forget(f.procs.alive(l.Snapshot().Holder)); err != nil {
		return err
	}
	delete(f.rows, key)
	return nil
}

func (f *fakeLeases) snapshot() func() {
	f.mu.Lock()
	snap := maps.Clone(f.rows)
	f.mu.Unlock()
	return func() {
		f.mu.Lock()
		f.rows = snap
		f.mu.Unlock()
	}
}

// owned lists the rows holder holds; let releases one of them.
func (f *fakeLeases) owned(holder string) []kernel.LeaseRef {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []kernel.LeaseRef
	for k, s := range f.rows {
		if s.Holder == holder {
			out = append(out, kernel.LeaseRef{Key: k, Gen: s.Gen})
		}
	}
	return out
}

func (f *fakeLeases) let(ref kernel.LeaseRef, holder string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	s, ok := f.rows[ref.Key]
	if !ok || s.Gen != ref.Gen || s.Holder != holder {
		return false
	}
	s.Holder = ""
	f.rows[ref.Key] = s
	return true
}

// fakeLogs keeps heads and rows in memory; lose names heads whose CAS a
// concurrent writer wins.
type fakeLogs struct {
	heads map[string]domain.StreamState
	rows  []domain.KeyedEvent
	lose  map[string]bool
}

func newFakeLogs() *fakeLogs {
	return &fakeLogs{heads: map[string]domain.StreamState{}, lose: map[string]bool{}}
}

func (f *fakeLogs) Create(_ query.Q, _, key, fenceKey string, head kernel.Seq, rows []domain.KeyedEvent) (bool, error) {
	if _, ok := f.heads[key]; ok {
		return false, nil
	}
	f.heads[key] = domain.StreamState{Key: key, Head: head, FenceKey: fenceKey}
	f.rows = append(f.rows, rows...)
	return true, nil
}

func (f *fakeLogs) Heads(_ query.Q, _ string, keys []string) (map[string]domain.StreamState, error) {
	out := map[string]domain.StreamState{}
	for _, k := range keys {
		if s, ok := f.heads[k]; ok {
			out[k] = s
		}
	}
	return out, nil
}

func (f *fakeLogs) AppendFenced(_ query.Q, _ string, adv []domain.Advance, rows []domain.KeyedEvent, ownedFences []string) (map[string]string, error) {
	moved := map[string]string{}
	for _, a := range adv {
		s, ok := f.heads[a.Key]
		if !ok || f.lose[a.Key] || s.Head != a.From {
			continue
		}
		if s.FenceKey != "" && !slices.Contains(ownedFences, s.FenceKey) {
			continue
		}
		s.Head = a.To
		f.heads[a.Key] = s
		moved[a.Key] = s.FenceKey
	}
	for _, r := range rows {
		if _, ok := moved[r.Key]; ok {
			f.rows = append(f.rows, r)
		}
	}
	return moved, nil
}

// snapshot and restore let a COMMIT that did not apply undo the writes.
func (f *fakeLogs) snapshot() func() {
	heads, n := maps.Clone(f.heads), len(f.rows)
	return func() { f.heads, f.rows = heads, f.rows[:n] }
}

func (f *fakeLogs) Range(query.Q, string, string, kernel.Seq, kernel.Seq) iter.Seq2[store.Record, error] {
	return func(func(store.Record, error) bool) {}
}

type fakeBus struct {
	mu        sync.Mutex
	published [][]store.Hint
	resyncs   int
}

func (b *fakeBus) Publish(hs []store.Hint) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.published = append(b.published, hs)
}

func (b *fakeBus) Resync() {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.resyncs++
}

// sentResyncs counts the Resyncs published to every process.
func (b *fakeBus) sentResyncs() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	n := 0
	for _, hs := range b.published {
		for _, h := range hs {
			if h.IsResync() {
				n++
			}
		}
	}
	return n
}

func (b *fakeBus) resynced() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.resyncs
}

func (b *fakeBus) Subscribe(ctx context.Context, _ ...string) <-chan store.Hint {
	return make(chan store.Hint)
}
func (b *fakeBus) Close() error { return nil }
