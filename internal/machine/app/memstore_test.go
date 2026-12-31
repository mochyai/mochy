package app_test

import (
	"context"
	"maps"
	"slices"
	"sort"
	"sync"
	"time"

	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/machine/app"
	"github.com/mochyai/mochy/internal/machine/domain"
)

type (
	machineRow struct {
		snap domain.MachineSnapshot
		ver  int64
	}
	callRow struct {
		snap domain.CallSnapshot
		ver  int64
	}
	// leaseRow is a key: holder "" is released, and a held one lapses when
	// its holder process dies.
	leaseRow struct {
		gen    int64
		holder string
	}
)

// state is the fake database; its methods assume the store lock is held.
type state struct {
	machines map[kernel.MachineID]machineRow
	calls    map[domain.CallID]callRow
	bodies   map[domain.CallID][]domain.BodyChunk
	leases   map[string]leaseRow
	dead     map[string]bool // holder processes whose liveness row expired
	appends  int
	pairings map[domain.PairingID]pairingRow
	// pairingReads counts pairing lookups by id, code or token.
	pairingReads int
	dbNow        func() time.Time
}

func (s *state) clone() state {
	c := *s
	c.machines, c.calls = maps.Clone(s.machines), maps.Clone(s.calls)
	c.leases, c.bodies = maps.Clone(s.leases), map[domain.CallID][]domain.BodyChunk{}
	c.pairings = maps.Clone(s.pairings)
	for k, v := range s.bodies {
		c.bodies[k] = slices.Clone(v)
	}
	return c
}

// Snapshot: the state is read under its store's lock already.
func (s *state) Snapshot(_ context.Context, fn func(app.Reader) error) error { return fn(s) }

func (s *state) GetMachine(_ context.Context, id kernel.MachineID) (*domain.Machine, int64, error) {
	r, ok := s.machines[id]
	if !ok {
		return nil, 0, app.ErrNotFound
	}
	return domain.RestoreMachine(r.snap), r.ver, nil
}

func (s *state) ListMachines(_ context.Context, o kernel.OwnerID) ([]*domain.Machine, error) {
	var out []*domain.Machine
	for _, id := range slices.Sorted(maps.Keys(s.machines)) {
		if r := s.machines[id]; r.snap.Owner == o {
			out = append(out, domain.RestoreMachine(r.snap))
		}
	}
	return out, nil
}

func (s *state) Holding(_ context.Context, id kernel.MachineID) (domain.Holding, error) {
	l, ok := s.leases[domain.LeaseKey(id)]
	if !ok {
		return domain.Holding{}, nil
	}
	return domain.Holding{Epoch: domain.Epoch(l.gen), Held: l.holder != "", Live: s.live(l)}, nil
}

func (s *state) live(l leaseRow) bool { return l.holder != "" && !s.dead[l.holder] }

func (s *state) GetCall(_ context.Context, id domain.CallID) (*domain.Call, int64, error) {
	r, ok := s.calls[id]
	if !ok {
		return nil, 0, app.ErrNotFound
	}
	return domain.RestoreCall(r.snap), r.ver, nil
}

func (s *state) ListCalls(_ context.Context, f app.CallFilter) ([]*domain.Call, error) {
	var out []*domain.Call
	for _, id := range slices.Sorted(maps.Keys(s.calls)) {
		r := s.calls[id]
		if r.snap.Machine != f.Machine {
			continue
		}
		open := r.snap.State != domain.CallEndedState
		if (len(f.States) == 0 && open) || slices.Contains(f.States, r.snap.State) {
			out = append(out, domain.RestoreCall(r.snap))
		}
	}
	return out, nil
}

func (s *state) ReadBody(_ context.Context, id domain.CallID, after kernel.Seq, limit int) ([]domain.BodyChunk, error) {
	b := s.bodies[id]
	if int(after) >= len(b) {
		return nil, nil
	}
	b = b[after:]
	return slices.Clone(b[:min(limit, len(b))]), nil
}

func (s *state) DeadCallers(_ context.Context, refs []kernel.LeaseRef) (map[kernel.LeaseRef]bool, error) {
	if len(refs) == 0 {
		return nil, nil
	}
	dead := make(map[kernel.LeaseRef]bool)
	for _, ref := range refs {
		if ref == (kernel.LeaseRef{}) {
			continue
		}
		l, ok := s.leases[ref.Key]
		if !ok || l.gen != ref.Gen || !s.live(l) {
			dead[ref] = true
		}
	}
	return dead, nil
}

func (s *state) ListDue(_ context.Context, now time.Time) (app.DueSet, error) {
	var d app.DueSet
	for id, r := range s.calls {
		if r.snap.State != domain.CallEndedState && !now.Before(r.snap.Deadline) {
			d.Calls = append(d.Calls, id)
		}
	}
	due := map[kernel.MachineID]bool{}
	for _, r := range s.calls {
		st := r.snap.State
		if st == domain.CallDispatchedState || st == domain.CallCancelRequestedState || st == domain.CallQueuedState && !r.snap.Durable {
			due[r.snap.Machine] = true
		}
	}
	for id, r := range s.machines {
		l, ok := s.leases[domain.LeaseKey(id)]
		if ok && r.snap.RevokedAt.IsZero() && !s.live(l) && domain.Epoch(l.gen) > r.snap.HoldingEnded.Epoch {
			due[id] = true
		}
	}
	d.Machines = slices.Sorted(maps.Keys(due))
	sort.Slice(d.Calls, func(i, j int) bool { return d.Calls[i] < d.Calls[j] })
	return d, nil
}

// memStore guards state with one lock; Do holds it for the whole Tx, so
// transactions are serial.
type memStore struct {
	mu      sync.Mutex
	st      *state
	bus     *bus
	emitted []string
}
