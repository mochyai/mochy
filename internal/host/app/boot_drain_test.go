package app

import (
	"context"
	"errors"
	"runtime"
	"slices"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/host/domain"
	"github.com/mochyai/mochy/internal/testkit"
)

// A signal can arrive before Boot has run at all (the shell captures signals
// first). Boot then refuses to start anything: nothing is opened, the boot
// ends interrupted, and the drain that was waiting returns the recorded
// reason.
func TestBootAfterDrainBeganIsRefused(t *testing.T) {
	h := newHarness()
	b := h.boot()
	reason := make(chan domain.StopReason, 1)
	go func() {
		r, _ := NewDrain(b.Process(), h.clk).Run(context.Background())
		reason <- r
	}()
	testkit.Eventually(t, "the drain to begin", testkit.Patience, func() bool {
		return b.Process().CheckReadiness().State == "draining"
	})
	run, err := b.Run(context.Background(), desktopInput())
	if run != nil || !errors.Is(err, ErrBootInterrupted) {
		t.Fatalf("Run = %v, %v; want ErrBootInterrupted", run, err)
	}
	if r := <-reason; r != domain.StopDrained {
		t.Fatalf("Drain reason = %q", r)
	}
	if got := h.rec.list(); len(got) != 0 {
		t.Fatalf("a refused boot opened %v", got)
	}
	assertStopped(t, b.Process(), domain.StopDrained)
}

// Once a drain began the process never serves: the hand-over of the runtime
// and the store is refused and leaves the holder with nothing to release, so
// the boot that lost the race is the only one that releases them.
func TestServingNeverFollowsDrain(t *testing.T) {
	h := newHarness()
	in := desktopInput()
	plan, err := domain.Plan(in.Bin, in.Cfg)
	if err != nil {
		t.Fatal(err)
	}
	p := newProcessHolder()
	if err := p.boot(plan); err != nil {
		t.Fatal(err)
	}
	if _, _, err := p.beginDrain(time.Now(), 0); err != nil {
		t.Fatal(err)
	}
	if err := p.markServing(h.rt, h.db); !errors.Is(err, domain.ErrInvalidTransition) {
		t.Fatalf("markServing after a drain began = %v, want ErrInvalidTransition", err)
	}
	if rt, db, _ := p.handedOver(); rt != nil || db != nil {
		t.Fatalf("a refused hand-over left rt %v and db %v with the holder", rt, db)
	}
	if r := p.CheckReadiness(); r.Ready || r.State != "draining" || r.StoreAlive {
		t.Fatalf("readiness after a refused hand-over = %+v", r)
	}
}

// A drain landing at any point of a boot, including the instant between
// Boot's last look and its hand-over, ends the same way: the process is
// stopped as drained, Boot either serves (and Drain released it) or reports
// the interruption, and whatever was opened is released exactly once in the
// shutdown order. The scheduler decides where the drain lands; every landing
// has to satisfy the same rule, so the test names no landing in particular.
func TestDrainRacesEveryBootStep(t *testing.T) {
	released := map[string][]string{
		"before anything":   nil,
		"store only":        {"Store", "db.Retire", "db.Close"},
		"assembled":         {"Store", "Assemble", "rt.Drain", "db.Retire", "rt.Close", "db.Close"},
		"started or served": {"Store", "Assemble", "rt.Start", "rt.Drain", "db.Retire", "rt.Close", "db.Close"},
	}
	seen := map[string]int{}
	for trial := range 300 {
		h := newHarness()
		b := h.boot()
		type bootEnd struct {
			run *Running
			err error
		}
		booted := make(chan bootEnd, 1)
		drained := make(chan domain.StopReason, 1)
		drainErr := make(chan error, 1)
		begin := make(chan struct{})
		go func() {
			<-begin
			run, err := b.Run(context.Background(), desktopInput())
			booted <- bootEnd{run, err}
		}()
		go func() {
			<-begin
			// Spread the drain over the boot's steps; it orders nothing the
			// assertions rely on.
			for range trial % 50 {
				runtime.Gosched()
			}
			ctx, cancel := context.WithTimeout(context.Background(), testkit.Patience)
			defer cancel()
			r, err := NewDrain(b.Process(), h.clk).Run(ctx)
			drained <- r
			drainErr <- err
		}()
		close(begin)
		end := recvWithin(t, booted, "Boot to return")
		if r := recvWithin(t, drained, "Drain to return"); r != domain.StopDrained {
			t.Fatalf("trial %d: Drain reason = %q", trial, r)
		}
		if err := recvWithin(t, drainErr, "Drain's error"); err != nil {
			t.Fatalf("trial %d: Drain = %v", trial, err)
		}
		if (end.run == nil) != errors.Is(end.err, ErrBootInterrupted) || (end.run != nil) != (end.err == nil) {
			t.Fatalf("trial %d: Boot = %v, %v; want a running process or ErrBootInterrupted", trial, end.run, end.err)
		}
		got := h.rec.list()
		name := ""
		for n, want := range released {
			if slices.Equal(got, want) {
				name = n
			}
		}
		if name == "" {
			t.Fatalf("trial %d: released %v, want one of %v", trial, got, released)
		}
		if end.run != nil && name != "started or served" {
			t.Fatalf("trial %d: Boot served but only %v ran", trial, got)
		}
		seen[name]++
		assertStopped(t, b.Process(), domain.StopDrained)
	}
	t.Logf("where the drain landed over 300 trials: %v", seen)
}

func recvWithin[T any](t *testing.T, ch <-chan T, what string) T {
	t.Helper()
	select {
	case v := <-ch:
		return v
	case <-time.After(testkit.Patience):
		t.Fatalf("timed out waiting for %s", what)
		panic("unreachable")
	}
}
