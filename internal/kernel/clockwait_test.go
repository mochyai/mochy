package kernel_test

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"
	"time"

	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/testkit/logicalclock"
)

var clockStart = time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)

func TestClockTimeoutEndsWhenClockPassesBudget(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := logicalclock.New(clockStart)
		ctx, cancel := kernel.ClockTimeout(t.Context(), c, time.Minute)
		defer cancel()
		c.AdvanceTo(clockStart.Add(time.Minute - time.Nanosecond))
		synctest.Wait()
		if ctx.Err() != nil {
			t.Fatal("ended before the budget passed on the clock")
		}
		c.AdvanceTo(clockStart.Add(time.Minute))
		synctest.Wait()
		if !errors.Is(ctx.Err(), context.Canceled) {
			t.Fatalf("Err() = %v once the budget passed, want Canceled", ctx.Err())
		}
	})
}

func TestClockTimeoutNonPositiveEndsAtOnce(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := logicalclock.New(clockStart)
		ctx, cancel := kernel.ClockTimeout(t.Context(), c, -time.Second)
		defer cancel()
		synctest.Wait()
		if ctx.Err() == nil {
			t.Fatal("a negative budget did not end ctx at once")
		}
	})
}

func TestPause(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := logicalclock.New(clockStart)
		got := make(chan error, 1)
		go func() { got <- kernel.Pause(t.Context(), c, time.Second) }()
		synctest.Wait()
		select {
		case err := <-got:
			t.Fatalf("returned %v before the clock moved", err)
		default:
		}
		c.AdvanceTo(clockStart.Add(time.Second))
		if err := <-got; err != nil {
			t.Fatalf("Pause() = %v after the full wait, want nil", err)
		}

		ctx, cancel := context.WithCancel(t.Context())
		go func() { got <- kernel.Pause(ctx, c, time.Hour) }()
		cancel()
		if err := <-got; !errors.Is(err, context.Canceled) {
			t.Fatalf("Pause() = %v once ctx ended, want Canceled", err)
		}
	})
}

func TestCancelOnClose(t *testing.T) {
	cause := errors.New("closed")
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancelCause(t.Context())
		defer cancel(nil)
		ch := make(chan struct{})
		stop := kernel.CancelOnClose(ctx, cancel, ch, cause)
		defer stop()
		synctest.Wait()
		if ctx.Err() != nil {
			t.Fatal("cancelled before ch closed")
		}
		close(ch)
		synctest.Wait()
		if got := context.Cause(ctx); !errors.Is(got, cause) {
			t.Fatalf("Cause() = %v once ch closed, want the given cause", got)
		}
	})
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancelCause(t.Context())
		defer cancel(nil)
		stop := kernel.CancelOnClose(ctx, cancel, make(chan struct{}), cause)
		stop()
		// The watcher has exited once the bubble is idle with stop called.
		synctest.Wait()
		if ctx.Err() != nil {
			t.Fatal("stop cancelled ctx")
		}
	})
}
