// Package ratelimit is a bounded, in-memory fixed-window limiter keyed by
// a caller's name (a user, an IP, or one shared key). It keeps no request
// content and forgets keys idle for two windows. Each process counts on its
// own, as the old per-process limits did.
package ratelimit

import (
	"sync"
	"time"

	"github.com/mochyai/mochy/internal/kernel"
)

const maxTrackedKeys = 4096

// Limiter allows limit units per key in each window.
type Limiter struct {
	clock  kernel.Clock
	limit  int64
	window time.Duration

	mu       sync.Mutex
	keys     map[string]usage
	accesses uint64
}

type usage struct {
	started  time.Time
	used     int64
	lastSeen time.Time
}

// New returns a limiter; a limit or window <= 0 is nil, which allows all.
func New(clock kernel.Clock, limit int64, window time.Duration) *Limiter {
	if limit <= 0 || window <= 0 {
		return nil
	}
	return &Limiter{clock: clock, limit: limit, window: window, keys: map[string]usage{}}
}

// Allow takes one unit of key's budget.
func (l *Limiter) Allow(key string) bool { return l.AllowN(key, 1) }

// AllowN takes n units, or none: an amount above what is left is refused
// and leaves the rest of the budget for smaller ones.
func (l *Limiter) AllowN(key string, n int64) bool {
	if l == nil {
		return true
	}
	if n <= 0 {
		return n == 0
	}
	now := l.clock.Now()
	l.mu.Lock()
	defer l.mu.Unlock()
	u, exists := l.keys[key]
	if !exists && len(l.keys) >= maxTrackedKeys {
		l.evictForInsert(now)
	}
	if u.started.IsZero() || now.Sub(u.started) >= l.window {
		u.started, u.used = now, 0
	}
	u.lastSeen = now
	ok := n <= l.limit-u.used
	if ok {
		u.used += n
	}
	l.keys[key] = u
	l.sweep(now)
	return ok
}

// evictForInsert bounds l.keys to maxTrackedKeys before inserting a new key:
// it first sweeps keys idle for two windows, and if the map is still full it
// evicts the entry with the oldest lastSeen timestamp.
func (l *Limiter) evictForInsert(now time.Time) {
	var oldestKey string
	var oldestSeen time.Time
	hasOldest := false
	for k, u := range l.keys {
		if now.Sub(u.lastSeen) >= 2*l.window {
			delete(l.keys, k)
			continue
		}
		if !hasOldest || u.lastSeen.Before(oldestSeen) {
			oldestKey = k
			oldestSeen = u.lastSeen
			hasOldest = true
		}
	}
	if len(l.keys) >= maxTrackedKeys && hasOldest {
		delete(l.keys, oldestKey)
	}
}

// sweep forgets keys idle for two windows, every 256 accesses.
func (l *Limiter) sweep(now time.Time) {
	l.accesses++
	if l.accesses%256 != 0 {
		return
	}
	for k, u := range l.keys {
		if now.Sub(u.lastSeen) >= 2*l.window {
			delete(l.keys, k)
		}
	}
}
