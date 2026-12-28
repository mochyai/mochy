package logicalclock_test

import (
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/kernel/clocktest"
	"github.com/mochyai/mochy/internal/testkit/logicalclock"
)

var start = time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)

func TestContract(t *testing.T) {
	clocktest.Run(t, func(*testing.T) (kernel.Clock, func(time.Duration)) {
		c := logicalclock.New(start)
		return c, func(d time.Duration) { c.AdvanceTo(c.Now().Add(d)) }
	})
}

func TestNowAtFire(t *testing.T) {
	c := logicalclock.New(start)
	ds := []time.Duration{3 * time.Second, time.Second, 2 * time.Second, time.Second}
	timers := make([]kernel.Timer, len(ds))
	for i, d := range ds {
		timers[i] = c.NewTimer(d)
	}
	c.AdvanceTo(start.Add(10 * time.Second))
	for i, tm := range timers {
		select {
		case v := <-tm.C():
			if want := start.Add(ds[i]); !v.Equal(want) {
				t.Errorf("timer %d fired with %v, want its deadline %v", i, v, want)
			}
		default:
			t.Fatalf("timer %d not fired when AdvanceTo returned", i)
		}
	}
	if now := c.Now(); !now.Equal(start.Add(10 * time.Second)) {
		t.Fatalf("Now() after AdvanceTo = %v, want target", now)
	}
}

func TestAdvanceToPastIsNoop(t *testing.T) {
	c := logicalclock.New(start)
	c.AdvanceTo(start.Add(time.Minute))
	tm := c.NewTimer(time.Second)
	for _, target := range []time.Time{start.Add(time.Minute), start} {
		c.AdvanceTo(target)
		if now := c.Now(); !now.Equal(start.Add(time.Minute)) {
			t.Fatalf("AdvanceTo(%v) moved Now to %v", target, now)
		}
		select {
		case v := <-tm.C():
			t.Fatalf("AdvanceTo(%v) fired a timer with %v", target, v)
		default:
		}
	}
}

func TestNextDeadline(t *testing.T) {
	c := logicalclock.New(start)
	if _, ok := c.NextDeadline(); ok {
		t.Fatal("NextDeadline on an idle clock reported a deadline")
	}
	a := c.NewTimer(2 * time.Second)
	c.NewTimer(5 * time.Second)
	steps := []struct {
		name string
		do   func()
		want time.Time
		ok   bool
	}{
		{"earliest of two", func() {}, start.Add(2 * time.Second), true},
		{"after stopping earliest", func() { a.Stop() }, start.Add(5 * time.Second), true},
		{"after all fired", func() { c.AdvanceTo(start.Add(time.Hour)) }, time.Time{}, false},
	}
	for _, s := range steps {
		s.do()
		got, ok := c.NextDeadline()
		if ok != s.ok || !got.Equal(s.want) {
			t.Errorf("%s: NextDeadline = %v, %v; want %v, %v", s.name, got, ok, s.want, s.ok)
		}
	}
}
