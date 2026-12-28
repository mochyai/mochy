package app

import (
	"context"
	"sync"
	"time"

	"github.com/mochyai/mochy/internal/kernel"
)

// The cache's timings: an entry not looked up for consentIdleTTL is
// evicted (swept every consentSweep); one read waits at most
// consentReadLimit; a failed read is retried from consentBackoffMin,
// doubling up to consentBackoffMax.
const (
	consentIdleTTL    = 10 * time.Minute
	consentSweep      = time.Minute
	consentReadLimit  = 5 * time.Second
	consentBackoffMin = 100 * time.Millisecond
	consentBackoffMax = 10 * time.Second
)

// ConsentCache keeps the switch of the owners that used capture recently,
// so a model call of an owner who opted out passes through untouched. It is
// a pruning hint, never the authority: the recorder judges every event
// against the ledger when it writes, so a stale or missing entry only costs
// a call recorded and then dropped, never one stored outside consent. One
// shared subscription reloads cached owners on their hints and all of them
// on a resync; reads are temporary workers, so an idle owner keeps only its
// entry, which goes after the idle TTL.
type ConsentCache struct {
	repo  ConsentRepo
	hints PrefHints
	clock kernel.Clock
	ttl   time.Duration
	sweep time.Duration

	mu     sync.Mutex
	owners map[kernel.OwnerID]*consentEntry
	ctx    context.Context // cancelled when Run ends
	cancel context.CancelFunc
	ready  chan struct{} // closed once the subscription is live
	wg     sync.WaitGroup
}

type consentEntry struct {
	ready    chan struct{} // closed after the first load attempt
	loaded   bool          // a load has ever succeeded
	on       bool
	lastUsed time.Time
	ctx      context.Context
	cancel   context.CancelFunc
	loading  bool
	reload   bool
}

func NewConsentCache(repo ConsentRepo, hints PrefHints, clock kernel.Clock) *ConsentCache {
	return newConsentCache(repo, hints, clock, consentIdleTTL, consentSweep)
}

func newConsentCache(repo ConsentRepo, hints PrefHints, clock kernel.Clock, ttl, sweep time.Duration) *ConsentCache {
	clock = clockOrWall(clock)
	ctx, cancel := context.WithCancel(context.Background())
	return &ConsentCache{repo: repo, hints: hints, clock: clock, ttl: ttl, sweep: sweep,
		owners: map[kernel.OwnerID]*consentEntry{}, ctx: ctx, cancel: cancel, ready: make(chan struct{})}
}

// Run subscribes, then serves reloads and evicts idle owners until ctx
// ends; it returns once every read it started has. A lookup before Run
// waits at most for its own read.
func (c *ConsentCache) Run(ctx context.Context) {
	hints := c.hints.Subscribe(ctx)
	close(c.ready)
	c.wg.Go(c.janitor)
	defer func() {
		c.mu.Lock()
		// Every entry's ctx derives from c.ctx, so cancel ends them all; with
		// the map cleared, a later lookup takes the closed path and never
		// waits.
		clear(c.owners)
		c.cancel()
		c.mu.Unlock()
		c.wg.Wait()
	}()
	for {
		select {
		case <-ctx.Done():
			return
		case o, ok := <-hints:
			if !ok {
				return
			}
			c.mu.Lock()
			if o == "" {
				for owner, e := range c.owners {
					c.refreshLocked(owner, e)
				}
			} else if e := c.owners[o]; e != nil {
				c.refreshLocked(o, e)
			}
			c.mu.Unlock()
		}
	}
}

// Await waits, bounded by ctx, for the first load attempt of owner's
// entry, so a call of an owner who opted out is pruned from the first.
func (c *ConsentCache) Await(ctx context.Context, owner kernel.OwnerID) {
	c.mu.Lock()
	ready := c.entryLocked(owner).ready
	c.mu.Unlock()
	select {
	case <-ready:
	case <-ctx.Done():
	}
}

// State is the cached switch without waiting, and whether it is known (a
// load has succeeded). A cold miss starts a background load and reports
// unknown; a failed first load stays unknown while it is retried.
func (c *ConsentCache) State(owner kernel.OwnerID) (on, known bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	e := c.entryLocked(owner)
	return e.on, e.loaded
}

// Refused reports whether capture may skip owner: the switch is known to
// be off. Unknown is not refused; the ledger decides.
func (c *ConsentCache) Refused(owner kernel.OwnerID) bool {
	on, known := c.State(owner)
	return known && !on
}

// entryLocked returns owner's entry, starting a background read on a miss.
func (c *ConsentCache) entryLocked(owner kernel.OwnerID) *consentEntry {
	e := c.owners[owner]
	if e == nil {
		e = &consentEntry{ready: make(chan struct{})}
		e.ctx, e.cancel = context.WithCancel(c.ctx)
		if e.ctx.Err() != nil { // Run ended
			e.cancel()
			close(e.ready)
			return e
		}
		c.owners[owner] = e
		c.refreshLocked(owner, e)
	}
	e.lastUsed = c.clock.Now()
	return e
}

func markReady(e *consentEntry) {
	select {
	case <-e.ready:
	default:
		close(e.ready)
	}
}

// load reads the ledger once. A failed read keeps the last confirmed value
// (an outage must not flip consent); an unknown owner stays off.
func (c *ConsentCache) load(ctx context.Context, owner kernel.OwnerID, e *consentEntry) bool {
	var on bool
	err := ctx.Err()
	if err == nil {
		readCtx, cancel := context.WithTimeout(ctx, consentReadLimit)
		l, _, rerr := c.repo.Get(readCtx, owner)
		cancel()
		on, _ = l.On()
		err = rerr
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	defer markReady(e)
	if err != nil {
		return false
	}
	e.on, e.loaded = on, true
	return true
}

// refreshLocked coalesces hints while a read is in flight. A successful
// read ends its worker; only failed reads keep retrying, until they succeed
// or the entry is evicted. A read waits until the subscription is live, so
// no change between the read and the subscription is missed.
func (c *ConsentCache) refreshLocked(owner kernel.OwnerID, e *consentEntry) {
	e.reload = true
	if e.loading {
		return
	}
	e.loading = true
	c.wg.Go(func() {
		select {
		case <-c.ready:
		case <-e.ctx.Done():
			return
		}
		backoff := consentBackoffMin
		for e.ctx.Err() == nil {
			c.mu.Lock()
			e.reload = false
			c.mu.Unlock()
			ok := c.load(e.ctx, owner, e)
			c.mu.Lock()
			if ok && !e.reload {
				e.loading = false
				c.mu.Unlock()
				return
			}
			c.mu.Unlock()
			if !ok {
				c.wait(e.ctx, backoff)
				backoff = min(backoff*2, consentBackoffMax)
			}
		}
	})
}

// wait sleeps d on the clock unless ctx ends first.
func (c *ConsentCache) wait(ctx context.Context, d time.Duration) {
	t := c.clock.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
	case <-t.C():
	}
}

func (c *ConsentCache) janitor() {
	for c.ctx.Err() == nil {
		c.wait(c.ctx, c.sweep)
		c.evictIdle(c.clock.Now())
	}
}

// evictIdle drops owners not looked up for the TTL.
func (c *ConsentCache) evictIdle(now time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for o, e := range c.owners {
		if now.Sub(e.lastUsed) >= c.ttl {
			e.cancel()
			delete(c.owners, o)
		}
	}
}
