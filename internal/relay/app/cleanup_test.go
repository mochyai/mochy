package app_test

import (
	"context"
	"testing"
	"time"

	relayapp "github.com/mochyai/mochy/internal/relay/app"
)

func TestDetachedContext(t *testing.T) {
	t.Parallel()
	type ctxKey struct{}
	t0 := time.Unix(1000, 0)
	clk := newTimerHookClock(t0)

	parent, cancelParent := context.WithCancel(context.WithValue(t.Context(), ctxKey{}, "val"))
	dctx, stop := relayapp.DetachedContext(parent, clk, 5*time.Second)
	defer stop()

	<-clk.timers
	cancelParent()

	if got := dctx.Value(ctxKey{}); got != "val" {
		t.Fatalf("context value = %v, want val", got)
	}
	if dctx.Err() != nil {
		t.Fatalf("detached context canceled with parent: %v", dctx.Err())
	}

	clk.AdvanceTo(t0.Add(4 * time.Second))
	if dctx.Err() != nil {
		t.Fatalf("detached context canceled early: %v", dctx.Err())
	}

	clk.AdvanceTo(t0.Add(5 * time.Second))
	<-dctx.Done()
	if dctx.Err() == nil {
		t.Fatal("expected detached context to cancel at deadline")
	}

	// Explicit stop cancels immediately.
	dctx2, stop2 := relayapp.DetachedContext(parent, clk, 30*time.Second)
	<-clk.timers
	stop2()
	<-dctx2.Done()
}
