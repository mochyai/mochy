package app_test

import (
	"context"
	"testing"
	"time"

	relayapp "github.com/mochyai/mochy/internal/relay/app"
)

func TestStreamWaiterReusesTimersAndReportsAllEvents(t *testing.T) {
	t.Parallel()
	t0 := time.Unix(1000, 0)
	clk := newTimerHookClock(t0)

	sw := relayapp.NewStreamWaiter(clk, t0.Add(25*time.Second), 10*time.Second)
	defer sw.Stop()

	wake := make(chan struct{}, 1)
	extra := make(chan struct{}, 1)

	// WaitWoken arms deadline (25s) and resync (10s) once.
	wake <- struct{}{}
	if got := sw.Wait(t.Context(), wake, extra); got != relayapp.WaitWoken {
		t.Fatalf("got %v, want WaitWoken", got)
	}
	if d1, d2 := <-clk.timers, <-clk.timers; d1 != 25*time.Second || d2 != 10*time.Second {
		t.Fatalf("armed timers = (%v, %v), want (25s, 10s)", d1, d2)
	}

	// Subsequent WaitExtra reuses existing timers without creating new ones.
	extra <- struct{}{}
	if got := sw.Wait(t.Context(), wake, extra); got != relayapp.WaitExtra {
		t.Fatalf("got %v, want WaitExtra", got)
	}
	select {
	case d := <-clk.timers:
		t.Fatalf("unexpected new timer %v on WaitExtra", d)
	default:
	}

	// Advance 10s -> WaitResync fires.
	resCh := make(chan relayapp.WaitResult, 1)
	go func() { resCh <- sw.Wait(t.Context(), wake, extra) }()
	clk.AdvanceTo(t0.Add(10 * time.Second))
	if got := <-resCh; got != relayapp.WaitResync {
		t.Fatalf("got %v, want WaitResync", got)
	}

	// Next Wait has 15s left (> 10s resync), so a new 10s resync timer is armed.
	go func() { resCh <- sw.Wait(t.Context(), wake, extra) }()
	if d := <-clk.timers; d != 10*time.Second {
		t.Fatalf("re-armed resync timer = %v, want 10s", d)
	}
	clk.AdvanceTo(t0.Add(20 * time.Second))
	if got := <-resCh; got != relayapp.WaitResync {
		t.Fatalf("second resync got %v, want WaitResync", got)
	}

	// Next Wait has only 5s left (<= 10s resync), so no new resync timer is armed; WaitDeadline fires at 25s.
	go func() { resCh <- sw.Wait(t.Context(), wake, extra) }()
	clk.AdvanceTo(t0.Add(25 * time.Second))
	if got := <-resCh; got != relayapp.WaitDeadline {
		t.Fatalf("got %v, want WaitDeadline", got)
	}
	select {
	case d := <-clk.timers:
		t.Fatalf("unexpected timer %v when remaining <= resync", d)
	default:
	}

	// After deadline fires, subsequent Wait calls keep arming the resync timer so
	// transient settlement errors can retry without hanging forever.
	go func() { resCh <- sw.Wait(t.Context(), wake, extra) }()
	if d := <-clk.timers; d != 10*time.Second {
		t.Fatalf("post-deadline resync timer = %v, want 10s", d)
	}
	clk.AdvanceTo(t0.Add(35 * time.Second))
	if got := <-resCh; got != relayapp.WaitResync {
		t.Fatalf("post-deadline Wait got %v, want WaitResync", got)
	}

	// Pre-canceled context returns WaitCtxDone immediately.
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if got := sw.Wait(ctx, wake, extra); got != relayapp.WaitCtxDone {
		t.Fatalf("canceled ctx got %v, want WaitCtxDone", got)
	}
}

func TestStreamWaiterNoDeadlineResyncAndCancel(t *testing.T) {
	t.Parallel()
	t0 := time.Unix(2000, 0)
	clk := newTimerHookClock(t0)

	sw := relayapp.NewStreamWaiter(clk, time.Time{}, 5*time.Second)
	defer sw.Stop()

	resCh := make(chan relayapp.WaitResult, 1)
	go func() { resCh <- sw.Wait(t.Context(), nil, nil) }()
	if d := <-clk.timers; d != 5*time.Second {
		t.Fatalf("armed timer = %v, want 5s", d)
	}
	clk.AdvanceTo(t0.Add(5 * time.Second))
	if got := <-resCh; got != relayapp.WaitResync {
		t.Fatalf("got %v, want WaitResync", got)
	}

	ctx, cancel := context.WithCancel(t.Context())
	go func() { resCh <- sw.Wait(ctx, nil, nil) }()
	<-clk.timers
	cancel()
	if got := <-resCh; got != relayapp.WaitCtxDone {
		t.Fatalf("got %v, want WaitCtxDone", got)
	}
	sw.Stop()
	sw.Stop() // idempotent
}
