//go:build darwin || linux || windows

package main

import (
	"context"
	"runtime"
	"sync/atomic"
	"testing"

	"github.com/mochyai/mochy/internal/testkit"
)

func TestConfirmIfBusyProbesOffCallerThread(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()

	unblock := make(chan struct{})
	probed := make(chan struct{})
	var posted atomic.Bool
	w := &windows{
		ctx:  ctx,
		stop: cancel,
		runs: func(context.Context) (int, error) {
			close(probed)
			<-unblock
			return 1, nil
		},
		postMain: func(fn func()) {
			posted.Store(true)
			fn()
		},
		showConfirm: func(_, _, _ string, _, onCancel func()) {
			onCancel()
		},
	}

	// confirmIfBusy must return immediately without blocking on w.running().
	w.confirmIfBusy("Quit?", "Quit", "1", "%d", "?", func() {})
	if !w.asking.Load() {
		t.Fatal("asking = false while async probe is blocked, want true")
	}
	<-probed
	if posted.Load() {
		t.Fatal("dialog posted before w.running() returned")
	}
	close(unblock)

	testkit.Eventually(t, "dialog posted and asking cleared on cancel", testkit.Patience, func() bool {
		return posted.Load() && !w.asking.Load()
	})
}

func TestConfirmIfBusyIdleClearsAskingAndRunsAction(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()

	var confirmed atomic.Bool
	w := &windows{
		ctx:  ctx,
		stop: cancel,
		runs: func(context.Context) (int, error) { return 0, nil },
	}

	w.confirmIfBusy("Quit?", "Quit", "1", "%d", "?", func() { confirmed.Store(true) })
	testkit.Eventually(t, "onConfirm called and asking cleared", testkit.Patience, func() bool {
		return confirmed.Load() && !w.asking.Load()
	})
}

func TestConfirmIfBusyResetsAskingOnDismissWithoutCallback(t *testing.T) {
	if runtime.GOOS == "linux" {
		t.Skip("linux GTK Show dispatches asynchronously and does not reset on Show return")
	}
	t.Parallel()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()

	var shown atomic.Bool
	w := &windows{
		ctx:      ctx,
		stop:     cancel,
		runs:     func(context.Context) (int, error) { return 2, nil },
		postMain: func(fn func()) { fn() },
		showConfirm: func(_, _, _ string, _, _ func()) {
			// Simulate synchronous modal dismissal without firing confirm/cancel callback.
			shown.Store(true)
		},
	}

	w.confirmIfBusy("Quit?", "Quit", "1", "%d", "?", func() {})
	testkit.Eventually(t, "asking reset after callbackless modal dismissal", testkit.Patience, func() bool {
		return shown.Load() && !w.asking.Load()
	})
}
