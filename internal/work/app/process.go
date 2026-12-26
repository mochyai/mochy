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

	free         map[domain.KindName]int
	claiming     map[domain.ItemID]claimEntry
	orphanNotify map[domain.KindName]struct{}
	run          context.Context // nil until ClaimLoop runs and after it closed
	attempts     sync.WaitGroup
	released     chan struct{} // a slot came back; capacity 1
}

// claimEntry records an in-flight local or loop claim before it registers a
// running slot. orphanSkipped marks that an orphan pass observed and excluded
// this item while it was still in claiming, so if the claim ends uncommitted
// (e.g. ErrCommitUnknown whose commit landed after Resync raced Tx.Done) the
// cleanup re-arms an orphan pass for kind.
type claimEntry struct {
	kind          domain.KindName
	orphanSkipped bool
}

// slot is one running attempt.
type slot struct {
	kind   domain.KindName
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
		free: map[domain.KindName]int{}, claiming: map[domain.ItemID]claimEntry{},
		orphanNotify: map[domain.KindName]struct{}{},
		released:     make(chan struct{}, 1),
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
func (p *Process) register(id domain.ItemID, kind domain.KindName, lease kernel.LeaseRef, cancel context.CancelCauseFunc) (*slot, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.draining {
		return nil, false
	}
	force, ended := make(chan struct{}), make(chan struct{})
	s := &slot{
		kind: kind, lease: lease, cancel: cancel, force: force, ended: ended,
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

// activeForKind returns up to cap active (running or claiming) item IDs of
// kind for SQL exclusion in Orphans without copying unrelated kinds. Every
// claiming entry of kind is marked orphanSkipped (even beyond cap) so a
// Resync racing ClaimLocal's Tx.Done cleanup cannot miss an uncommitted
// ClaimLocal orphan, while pre-Resync ClaimLocal endings and ordinary
// rollbacks do not spuriously self-reclaim before Resync.
func (p *Process) activeForKind(kind domain.KindName, cap int) []domain.ItemID {
	if cap <= 0 {
		return nil
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	var out []domain.ItemID
	// Walk claiming first and mark every entry of kind unconditionally so
	// saturation beyond cap (len(slots) >= cap) can never leave orphanSkipped
	// unset on an in-flight ClaimLocal.
	for id, c := range p.claiming {
		if c.kind != kind {
			continue
		}
		c.orphanSkipped = true
		p.claiming[id] = c
		if _, inSlots := p.slots[id]; !inSlots && len(out) < cap {
			out = append(out, id)
		}
	}
	for id, s := range p.slots {
		if s.kind != kind {
			continue
		}
		if len(out) >= cap {
			break
		}
		out = append(out, id)
	}
	return out
}

// activeMask reports, for each view in views, whether its item is currently
// running or being claimed in this process, under one brief lock acquisition.
func (p *Process) activeMask(views []domain.ClaimableView) []bool {
	mask := make([]bool, len(views))
	p.mu.Lock()
	defer p.mu.Unlock()
	for i, v := range views {
		if _, ok := p.slots[v.ID]; ok {
			mask[i] = true
			continue
		}
		if c, ok := p.claiming[v.ID]; ok {
			c.orphanSkipped = true
			p.claiming[v.ID] = c
			mask[i] = true
		}
	}
	return mask
}

// takeOrphanNotices returns and clears kinds whose uncommitted ClaimLocal
// released claiming on Tx.Done without OnCommit running.
func (p *Process) takeOrphanNotices() []domain.KindName {
	p.mu.Lock()
	defer p.mu.Unlock()
	if len(p.orphanNotify) == 0 {
		return nil
	}
	out := make([]domain.KindName, 0, len(p.orphanNotify))
	for k := range p.orphanNotify {
		out = append(out, k)
	}
	clear(p.orphanNotify)
	return out
}
