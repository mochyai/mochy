// Package logicalclock is a kernel.Clock that moves only when AdvanceTo is
// called. Time-dependent tests use it; when to advance is the caller's.
package logicalclock

import (
	"sync"
	"time"

	"github.com/mochyai/mochy/internal/kernel"
)

// Clock is a logical clock. Create it with New.
type Clock struct {
	advancing sync.Mutex // serializes AdvanceTo calls

	mu      sync.Mutex // guards the fields below and every timer's state
	now     time.Time
	created uint64
	pending []*timer
}

// New returns a clock whose Now is start until the first AdvanceTo.
func New(start time.Time) *Clock { return &Clock{now: start} }

// Now returns the current logical time.
func (c *Clock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

// NewTimer returns a timer due at Now()+d; d <= 0 fires at once.
func (c *Clock) NewTimer(d time.Duration) kernel.Timer {
	c.mu.Lock()
	defer c.mu.Unlock()
	t := &timer{c: c, ch: make(chan time.Time, 1), deadline: c.now.Add(d), order: c.created}
	c.created++
	if d <= 0 {
		t.fire(c.now)
		return t
	}
	c.pending = append(c.pending, t)
	return t
}

// AdvanceTo moves time to t. Before returning it fires every timer due by t,
// by ascending deadline and then creation order, with Now() equal to that
// timer's deadline at each fire. It does nothing when t <= Now(). It does not
// wait for consumers to handle the fires.
func (c *Clock) AdvanceTo(t time.Time) {
	c.advancing.Lock()
	defer c.advancing.Unlock()
	for c.fireNext(t) {
	}
}

// fireNext fires the earliest timer due by t and reports whether it did.
// The lock is released between fires so that consumers and new timers can
// interleave with a long advance.
func (c *Clock) fireNext(t time.Time) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	i := c.earliest()
	if i < 0 || c.pending[i].deadline.After(t) {
		if t.After(c.now) {
			c.now = t
		}
		return false
	}
	tm := c.pending[i]
	c.pending = append(c.pending[:i], c.pending[i+1:]...)
	c.now = tm.deadline
	tm.fire(tm.deadline)
	return true
}

// NextDeadline returns the earliest pending deadline.
func (c *Clock) NextDeadline() (time.Time, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if i := c.earliest(); i >= 0 {
		return c.pending[i].deadline, true
	}
	return time.Time{}, false
}

func (c *Clock) earliest() int {
	best := -1
	for i, t := range c.pending {
		if best < 0 || t.before(c.pending[best]) {
			best = i
		}
	}
	return best
}

func (c *Clock) remove(t *timer) {
	for i, p := range c.pending {
		if p == t {
			c.pending = append(c.pending[:i], c.pending[i+1:]...)
			return
		}
	}
}
