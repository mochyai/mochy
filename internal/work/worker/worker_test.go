package worker_test

import (
	"context"
	"testing"
	"testing/synctest"
	"time"

	"github.com/mochyai/mochy/internal/testkit"
	"github.com/mochyai/mochy/internal/testkit/logicalclock"
	"github.com/mochyai/mochy/internal/work/app"
	"github.com/mochyai/mochy/internal/work/domain"
	"github.com/mochyai/mochy/internal/work/worker"
)

type handler func(ctx context.Context, in app.AttemptInput) domain.Outcome

func (h handler) Handle(ctx context.Context, in app.AttemptInput) domain.Outcome { return h(ctx, in) }

type rig struct {
	w     *worker.Worker
	items *items
	hints *hints
}

func newRig(t *testing.T, h handler) *rig {
	t.Helper()
	reg := app.NewRegistry()
	spec := domain.KindSpec{MaxAttempts: 3, Backoff: domain.BackoffPolicy{Base: time.Second, Cap: time.Minute},
		Timeout: time.Minute, Retention: time.Hour}
	if err := reg.Register(app.KindReg{Name: "job", Spec: spec, Handler: h, MaxConcurrent: 2}); err != nil {
		t.Fatal(err)
	}
	r := &rig{items: newItems(), hints: &hints{}}
	proc := app.NewProcess(live{}, app.Options{
		TimeoutGrace: time.Second, EndTimeout: time.Second,
	})
	r.w = worker.New(worker.Config{Items: r.items, Hints: r.hints,
		Clock: logicalclock.New(time.Now()), Kinds: reg, Process: proc})
	return r
}

func recv[T any](t *testing.T, ch <-chan T, what string) T {
	t.Helper()
	select {
	case v := <-ch:
		return v
	case <-time.After(testkit.Patience):
		t.Fatalf("timed out waiting for %s", what)
	}
	var zero T
	return zero
}

func TestClaimRunsAndEnds(t *testing.T) {
	got := make(chan app.AttemptInput, 1)
	r := newRig(t, func(_ context.Context, in app.AttemptInput) domain.Outcome {
		got <- in
		return domain.Outcome{Kind: domain.OutcomeSucceeded}
	})
	r.items.add("i1", "job")
	r.w.Start(t.Context())
	in := recv(t, got, "the handler")
	if in.ItemID != "i1" || in.Lease.Key != "work:i1" || in.Yield == nil {
		t.Fatalf("AttemptInput = %+v; want i1 under its lease with a Yield channel", in)
	}
	if out := recv(t, r.items.endedCh, "End"); out.Kind != domain.OutcomeSucceeded {
		t.Fatalf("End outcome %v, want Succeeded", out.Kind)
	}
	if forced := r.w.Drain(t.Context(), time.Second); forced != 0 {
		t.Fatalf("Drain forced %d, want 0", forced)
	}
}

// TestDrainForwardsGraceToTheProcess: Worker.Drain is app.Drain's wiring,
// and the grace it is given is the grace the process waits: a handler that
// yields inside it is not forced; one that ignores Yield is forced when it
// runs out, no sooner and no later, the count comes back, and the claim
// loop has returned. Time is virtual, so the wait is measured exactly.
// What the ended attempt records is app.TestDrainStopsClaiming's and
// TestAbandonCancelsInFlightCommit's.
func TestDrainForwardsGraceToTheProcess(t *testing.T) {
	const grace = time.Second
	for _, c := range []struct {
		name       string
		yieldAfter time.Duration // 0: the handler ignores Yield
		forced     int
		waited     time.Duration
	}{
		{"yields inside the grace", grace / 2, 0, grace / 2},
		{"ignores Yield", 0, 1, grace},
	} {
		t.Run(c.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				started := make(chan struct{})
				r := newRig(t, func(ctx context.Context, in app.AttemptInput) domain.Outcome {
					close(started)
					if c.yieldAfter == 0 {
						<-ctx.Done()
					} else {
						<-in.Yield
						<-time.After(c.yieldAfter)
					}
					return domain.Outcome{Kind: domain.OutcomeYielded}
				})
				ctx, cancel := context.WithCancel(context.Background())
				defer cancel()
				r.items.add("i1", "job")
				r.w.Start(ctx)
				recv(t, started, "the handler to start")
				begin := time.Now()
				if forced := r.w.Drain(ctx, grace); forced != c.forced {
					t.Fatalf("Drain forced %d, want %d", forced, c.forced)
				}
				if waited := time.Since(begin); waited != c.waited {
					t.Fatalf("Drain waited %v, want %v", waited, c.waited)
				}
				ended := len(r.items.endedCh)
				if want := 1 - c.forced; ended != want {
					t.Fatalf("%d End calls, want %d: a yielded attempt ends, a forced one is left to its next holder", ended, want)
				}
				r.items.add("i2", "job")
				synctest.Wait()
				if n := r.items.acquires(); n != 1 {
					t.Fatalf("%d acquires after Drain, want no new claim", n)
				}
			})
		})
	}
}
