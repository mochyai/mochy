package ratelimit

import (
	"strconv"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/kernel"
)

type clock struct{ now time.Time }

func (c *clock) Now() time.Time                      { return c.now }
func (c *clock) NewTimer(time.Duration) kernel.Timer { panic("unused") }

func TestLimiterIsPerKeyAndResetsAfterWindow(t *testing.T) {
	c := &clock{now: time.Unix(100, 0)}
	l := New(c, 2, time.Minute)
	for i, want := range []bool{true, true, false} {
		if got := l.Allow("user-a"); got != want {
			t.Fatalf("request %d of user-a allowed %v, want %v", i+1, got, want)
		}
	}
	if !l.Allow("user-b") {
		t.Fatal("user-b must have an independent budget")
	}
	c.now = c.now.Add(59 * time.Second)
	if l.Allow("user-a") {
		t.Fatal("budget reset before the window ended")
	}
	c.now = c.now.Add(time.Second)
	if !l.Allow("user-a") {
		t.Fatal("budget should reset after the window")
	}
}

func TestLimiterRejectsAmountLargerThanRemainingBudget(t *testing.T) {
	l := New(&clock{now: time.Unix(1, 0)}, 10, time.Minute)
	if !l.AllowN("user", 8) {
		t.Fatal("initial amount should be accepted")
	}
	if l.AllowN("user", 3) {
		t.Fatal("amount above the remaining budget should be rejected")
	}
	if !l.AllowN("user", 2) {
		t.Fatal("a rejected amount must not consume the remaining budget")
	}
	if !l.AllowN("user", 0) || l.AllowN("user", -1) {
		t.Fatal("zero is free, a negative amount is refused")
	}
}

func TestZeroLimitAllowsAll(t *testing.T) {
	var l *Limiter = New(&clock{}, 0, time.Minute)
	for range 1000 {
		if !l.Allow("x") {
			t.Fatal("a disabled limiter refused")
		}
	}
}

func TestIdleKeysAreForgotten(t *testing.T) {
	c := &clock{now: time.Unix(1, 0)}
	l := New(c, 1, time.Minute)
	for i := range 255 {
		l.Allow(strconv.Itoa(i))
	}
	c.now = c.now.Add(2 * time.Minute)
	l.Allow("fresh") // the 256th access sweeps
	if len(l.keys) != 1 {
		t.Fatalf("%d keys kept, want only the fresh one", len(l.keys))
	}
}

func TestTrackedKeysStrictlyBoundedUnderFlood(t *testing.T) {
	c := &clock{now: time.Unix(1_000, 0)}
	l := New(c, 1, time.Minute)

	const total = maxTrackedKeys + 500
	for i := range total {
		c.now = c.now.Add(time.Millisecond)
		if !l.Allow("ip-" + strconv.Itoa(i)) {
			t.Fatalf("first request for distinct key %d was rejected", i)
		}
		if len(l.keys) > maxTrackedKeys {
			t.Fatalf("after %d keys, map size = %d > maxTrackedKeys (%d)", i+1, len(l.keys), maxTrackedKeys)
		}
	}
	if len(l.keys) != maxTrackedKeys {
		t.Fatalf("map size = %d, want %d", len(l.keys), maxTrackedKeys)
	}
	// Oldest keys were evicted while the newest keys remain tracked with spent budgets.
	if _, ok := l.keys["ip-0"]; ok {
		t.Fatal("oldest key ip-0 should have been evicted")
	}
	newest := "ip-" + strconv.Itoa(total-1)
	if l.Allow(newest) {
		t.Fatalf("newest key %s should still be tracked and rate-limited", newest)
	}

	// Advancing past two windows sweeps idle keys before evicting active ones.
	c.now = c.now.Add(2 * time.Minute)
	if !l.Allow("after-idle") {
		t.Fatal("fresh key after idle window rejected")
	}
	if len(l.keys) != 1 {
		t.Fatalf("after idle sweep, map size = %d, want 1", len(l.keys))
	}
}
