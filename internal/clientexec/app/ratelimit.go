package app

import (
	"sync"
	"time"

	"github.com/mochyai/mochy/internal/clientexec/domain"
	"github.com/mochyai/mochy/internal/kernel"
)

const (
	rateWindow        = time.Minute
	rateSweepMinCount = 4096
)

type rateBucket struct {
	start time.Time
	used  int64
}

type minuteLimiter struct {
	clock     kernel.Clock
	mu        sync.Mutex
	buckets   map[kernel.OwnerID]rateBucket
	lastSweep time.Time
}

func newMinuteLimiter(clk kernel.Clock) *minuteLimiter {
	return &minuteLimiter{
		clock:   clk,
		buckets: map[kernel.OwnerID]rateBucket{},
	}
}

func (l *minuteLimiter) peek(owner kernel.OwnerID, limit, cost int64) bool {
	if limit <= 0 || cost <= 0 {
		return true
	}
	now := l.clock.Now()
	l.mu.Lock()
	defer l.mu.Unlock()
	b, ok := l.buckets[owner]
	if !ok || now.Sub(b.start) >= rateWindow || now.Before(b.start) {
		return cost <= limit
	}
	return b.used+cost <= limit
}

func (l *minuteLimiter) allow(owner kernel.OwnerID, limit, cost int64) bool {
	if limit <= 0 || cost <= 0 {
		return true
	}
	now := l.clock.Now()
	l.mu.Lock()
	defer l.mu.Unlock()
	if len(l.buckets) >= rateSweepMinCount && (l.lastSweep.IsZero() || now.Sub(l.lastSweep) >= rateWindow || now.Before(l.lastSweep)) {
		for k, v := range l.buckets {
			if now.Sub(v.start) >= rateWindow || now.Before(v.start) {
				delete(l.buckets, k)
			}
		}
		l.lastSweep = now
	}
	b, ok := l.buckets[owner]
	if !ok || now.Sub(b.start) >= rateWindow || now.Before(b.start) {
		if cost > limit {
			return false
		}
		l.buckets[owner] = rateBucket{start: now, used: cost}
		return true
	}
	if b.used+cost > limit {
		return false
	}
	b.used += cost
	l.buckets[owner] = b
	return true
}

type ownerLimits struct {
	cfg      domain.RateLimits
	connects *minuteLimiter
	leases   *minuteLimiter
	requests *minuteLimiter
	transfer *minuteLimiter
}

func newOwnerLimits(clk kernel.Clock, cfg domain.RateLimits) *ownerLimits {
	return &ownerLimits{
		cfg:      cfg,
		connects: newMinuteLimiter(clk),
		leases:   newMinuteLimiter(clk),
		requests: newMinuteLimiter(clk),
		transfer: newMinuteLimiter(clk),
	}
}

func (o *ownerLimits) peekConnect(owner kernel.OwnerID) bool {
	return o.connects.peek(owner, int64(o.cfg.ConnectsPerMinute), 1)
}

func (o *ownerLimits) allowConnect(owner kernel.OwnerID) bool {
	return o.connects.allow(owner, int64(o.cfg.ConnectsPerMinute), 1)
}

func (o *ownerLimits) allowLease(owner kernel.OwnerID) bool {
	return o.leases.allow(owner, int64(o.cfg.LeasesPerMinute), 1)
}

func (o *ownerLimits) allowRequest(owner kernel.OwnerID) bool {
	return o.requests.allow(owner, int64(o.cfg.RequestsPerMinute), 1)
}

func (o *ownerLimits) allowTransfer(owner kernel.OwnerID, n int64) bool {
	return o.transfer.allow(owner, o.cfg.TransferBytesPerMinute, n)
}
