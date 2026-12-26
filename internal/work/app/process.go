package app

import (
	"context"
	"log/slog"
	"sync"
	"time"

	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/obs"
	"github.com/mochyai/mochy/internal/work/domain"
)

// Options are the mechanism rhythm of the job use cases. These intervals
// are real time; only Due, Deadline and Next go through kernel.Clock. The
// liveness rhythm is the store's (D-r2-1); work has no heartbeat.
type Options struct {
	TimeoutGrace time.Duration // after Deadline, before End(TimedOut)
	EndTimeout   time.Duration // bound of a closing End or Release
	ClaimBatch   int           // candidates read per claim round
	Logger       *slog.Logger
	Metrics      *obs.Metrics
	Tracer       *obs.Tracer
}

func (o Options) withDefaults() Options {
	def := func(d *time.Duration, v time.Duration) {
		if *d <= 0 {
			*d = v
		}
	}
	def(&o.TimeoutGrace, 10*time.Second)
	def(&o.EndTimeout, 10*time.Second)
	if o.ClaimBatch <= 0 {
		o.ClaimBatch = 32
	}
	if o.Logger == nil {
		o.Logger = slog.Default()
	}
	return o
}

// Process is the in-process state the job use cases share: the store's
// process identity, the draining switch with its Yield channel, the running
// attempts (for Resync and Drain), and the claim state ClaimLoop and
// ClaimLocal share: the free slots of each kind, the claim mark
// of each item being claimed, the run ctx attempts run on and the group
// ClaimLoop waits for.
type Process struct {
	live Liveness
	opts Options

	mu       sync.Mutex
	draining bool
	yield    chan struct{}
	slots    map[domain.ItemID]*slot

	free     map[domain.KindName]int
	claiming map[domain.ItemID]bool
	run      context.Context // nil until ClaimLoop runs and after it closed
	attempts sync.WaitGroup
	released chan struct{} // a slot came back; capacity 1
}

// slot is one running attempt.
type slot struct {
	lease  kernel.LeaseRef
	cancel context.CancelCauseFunc
	force  chan struct{} // closed by Drain when grace runs out
	ended  chan struct{} // closed once the attempt is ended or given up
	stop   func()        // closes force once
	end    func()        // closes ended once
}

// NewProcess returns the state of the process whose identity live is.
func NewProcess(live Liveness, opts Options) *Process {
	return &Process{
		live: live, opts: opts.withDefaults(),
		yield: make(chan struct{}), slots: map[domain.ItemID]*slot{},
		free: map[domain.KindName]int{}, claiming: map[domain.ItemID]bool{},
		released: make(chan struct{}, 1),
	}
}

// Holder is the current process identity; it changes after a self-stop.
func (p *Process) Holder() domain.HolderID { return domain.HolderID(p.live.Holder()) }

// Draining reports that Drain began; no new claim may start.
func (p *Process) Draining() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.draining
}

// register adds a running attempt; it fails once draining. A newer slot
// for the same item replaces an older one still winding down.
func (p *Process) register(id domain.ItemID, lease kernel.LeaseRef, cancel context.CancelCauseFunc) (*slot, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.draining {
		return nil, false
	}
	force, ended := make(chan struct{}), make(chan struct{})
	s := &slot{
		lease: lease, cancel: cancel, force: force, ended: ended,
		stop: sync.OnceFunc(func() { close(force) }),
		end:  sync.OnceFunc(func() { close(ended) }),
	}
	p.slots[id] = s
	delete(p.claiming, id)
	return s, true
}

func (p *Process) unregister(id domain.ItemID, s *slot) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.slots[id] == s {
		delete(p.slots, id)
	}
}

// beginDrain turns draining on, closes Yield and returns the running slots.
func (p *Process) beginDrain() []*slot {
	p.mu.Lock()
	defer p.mu.Unlock()
	if !p.draining {
		p.draining = true
		close(p.yield)
	}
	out := make([]*slot, 0, len(p.slots))
	for _, s := range p.slots {
		out = append(out, s)
	}
	return out
}

// active includes claims whose handler has not registered yet, so a
// recovery read cannot spend its batch on locally owned attempts.
func (p *Process) active() []domain.ItemID {
	p.mu.Lock()
	defer p.mu.Unlock()
	out := make([]domain.ItemID, 0, len(p.slots)+len(p.claiming))
	for id := range p.slots {
		out = append(out, id)
	}
	for id := range p.claiming {
		out = append(out, id)
	}
	return out
}

// activeChanged reports whether the process's locally active item set moved
// since a snapshot. Map iteration order is intentionally not part of active.
func (p *Process) activeChanged(before []domain.ItemID) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	if len(before) != len(p.slots)+len(p.claiming) {
		return true
	}
	seen := make(map[domain.ItemID]struct{}, len(before))
	for _, id := range before {
		seen[id] = struct{}{}
	}
	for id := range p.slots {
		if _, ok := seen[id]; !ok {
			return true
		}
		delete(seen, id)
	}
	for id := range p.claiming {
		if _, ok := seen[id]; !ok {
			return true
		}
		delete(seen, id)
	}
	return len(seen) != 0
}
