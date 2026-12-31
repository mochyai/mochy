package app

import (
	"context"
	"time"

	"github.com/mochyai/mochy/internal/kernel"
)

// WaitResult identifies which event woke StreamWaiter.Wait.
type WaitResult uint8

const (
	WaitCtxDone WaitResult = iota + 1
	WaitWoken
	WaitExtra
	WaitResync
	WaitDeadline
)

// StreamWaiter multiplexes context cancellation, hint wakeups, an extra signal
// channel, a periodic resync timer, and a call deadline timer while reusing
// active timers across Wait calls.
type StreamWaiter struct {
	clk    kernel.Clock
	until  time.Time
	resync time.Duration

	deadlineTimer kernel.Timer
	deadlineCh    <-chan time.Time
	deadlineFired bool

	resyncTimer kernel.Timer
	resyncCh    <-chan time.Time
}

// NewStreamWaiter constructs a StreamWaiter on clk. A zero until disables the
// deadline timer; a non-positive resync disables the periodic resync timer.
func NewStreamWaiter(clk kernel.Clock, until time.Time, resync time.Duration) *StreamWaiter {
	return &StreamWaiter{
		clk:    clk,
		until:  until,
		resync: resync,
	}
}

// Wait blocks until ctx ends, wake or extra fires, resync elapses, or until is
// reached. Active deadline and resync timers are kept running across Wait calls
// until they fire or Stop is called.
func (w *StreamWaiter) Wait(ctx context.Context, wake, extra <-chan struct{}) WaitResult {
	if ctx.Err() != nil {
		return WaitCtxDone
	}
	var left time.Duration
	hasLeft := false
	if !w.until.IsZero() && !w.deadlineFired {
		left = w.until.Sub(w.clk.Now())
		hasLeft = true
		if w.deadlineTimer == nil {
			w.deadlineTimer = w.clk.NewTimer(left)
			w.deadlineCh = w.deadlineTimer.C()
		}
	}
	if w.resync > 0 && w.resyncTimer == nil {
		if w.until.IsZero() || w.deadlineFired || (hasLeft && left > w.resync) {
			w.resyncTimer = w.clk.NewTimer(w.resync)
			w.resyncCh = w.resyncTimer.C()
		}
	}
	select {
	case <-ctx.Done():
		return WaitCtxDone
	case <-wake:
		return WaitWoken
	case <-extra:
		return WaitExtra
	case <-w.resyncCh:
		w.resyncTimer = nil
		w.resyncCh = nil
		return WaitResync
	case <-w.deadlineCh:
		w.deadlineFired = true
		w.deadlineTimer = nil
		w.deadlineCh = nil
		if w.resyncTimer != nil {
			w.resyncTimer.Stop()
			w.resyncTimer = nil
			w.resyncCh = nil
		}
		return WaitDeadline
	}
}

// Stop releases any active deadline and resync timers.
func (w *StreamWaiter) Stop() {
	if w.deadlineTimer != nil {
		w.deadlineTimer.Stop()
		w.deadlineTimer = nil
		w.deadlineCh = nil
	}
	if w.resyncTimer != nil {
		w.resyncTimer.Stop()
		w.resyncTimer = nil
		w.resyncCh = nil
	}
}
