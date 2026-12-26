package app

import (
	"context"
	"errors"
	"slices"
	"testing"
	"testing/synctest"
	"time"

	"github.com/mochyai/mochy/internal/host/domain"
)

func serving(t *testing.T, h *harness) *Running {
	t.Helper()
	run, err := h.boot().Run(context.Background(), desktopInput())
	if err != nil {
		t.Fatal(err)
	}
	return run
}

// The runtime's Drain is where in-flight work reaches its committed boundary
// and yields; Drain must wait for it, then release in order: Retire marks
// the liveness row dead after the attempts let go, before Close (D-r2-9).
func TestDrainYieldsAtCommittedBoundary(t *testing.T) {
	h := newHarness()
	run := serving(t, h)
	committed := false
	var during Readiness
	var deadline time.Time
	h.rt.drain = func(ctx context.Context) error {
		during = run.Proc.CheckReadiness()
		deadline, _ = ctx.Deadline()
		committed = true
		return nil
	}
	// The App clock is an hour behind real time, as in a replay: the ctx
	// deadline must carry the remaining grace, not the App-clock instant.
	h.clk.set(time.Now().Add(-time.Hour))
	before := time.Now()
	reason, err := NewDrain(run.Proc, h.clk).Run(context.Background())
	after := time.Now()
	if err != nil || reason != domain.StopDrained {
		t.Fatalf("Run = %q, %v; want drained", reason, err)
	}
	if !committed {
		t.Fatal("runtime Drain did not run")
	}
	if during.Ready || during.State != "draining" {
		t.Fatalf("readiness while draining = %+v", during)
	}
	grace := domain.DefaultTimings().DrainGrace
	if deadline.Before(before.Add(grace)) || deadline.After(after.Add(grace)) {
		t.Fatalf("drain deadline = %v, want real now + %v", deadline, grace)
	}
	want := []string{"Store", "Assemble", "rt.Start", "rt.Drain", "db.Retire", "rt.Close", "db.Close"}
	if got := h.rec.list(); !slices.Equal(got, want) {
		t.Fatalf("calls = %v, want %v", got, want)
	}
	assertStopped(t, run.Proc, domain.StopDrained)
}

func TestDrainPastDeadline(t *testing.T) {
	h := newHarness()
	run := serving(t, h)
	h.rt.drain = func(context.Context) error {
		h.clk.set(h.clk.Now().Add(domain.DefaultTimings().DrainGrace + time.Second))
		return context.DeadlineExceeded
	}
	reason, err := NewDrain(run.Proc, h.clk).Run(context.Background())
	if reason != domain.StopDeadline || !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("Run = %q, %v; want deadline", reason, err)
	}
	assertStopped(t, run.Proc, domain.StopDeadline)
}

func TestDrainWorkDeadlineBeforeReserveSetsStopDeadline(t *testing.T) {
	h := newHarness()
	run := serving(t, h)
	// Simulate work.Drain exhausting its sub-budget while HTTP shutdown
	// completes before the outer deadline: Drain must still report StopDeadline.
	h.rt.drain = func(context.Context) error {
		return context.DeadlineExceeded
	}
	reason, err := NewDrain(run.Proc, h.clk).Run(context.Background())
	if reason != domain.StopDeadline || !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("Run = %q, %v; want deadline", reason, err)
	}
	assertStopped(t, run.Proc, domain.StopDeadline)
}

func TestDrainRepeatedReturnsRecordedReason(t *testing.T) {
	h := newHarness()
	run := serving(t, h)
	release := make(chan struct{})
	entered := make(chan struct{})
	h.rt.drain = func(context.Context) error { close(entered); <-release; return nil }
	d := NewDrain(run.Proc, h.clk)
	first := make(chan domain.StopReason)
	go func() { r, _ := d.Run(context.Background()); first <- r }()
	<-entered
	second := make(chan domain.StopReason)
	go func() { r, _ := d.Run(context.Background()); second <- r }()
	close(release)
	if r1, r2 := <-first, <-second; r1 != domain.StopDrained || r2 != domain.StopDrained {
		t.Fatalf("reasons = %q, %q", r1, r2)
	}
	// A second drain during the first releases nothing again: each resource
	// closes once, in the shutdown order.
	want := []string{"Store", "Assemble", "rt.Start", "rt.Drain", "db.Retire", "rt.Close", "db.Close"}
	if got := h.rec.list(); !slices.Equal(got, want) {
		t.Fatalf("calls = %v, want %v", got, want)
	}
	if r, err := d.Run(context.Background()); r != domain.StopDrained || err != nil {
		t.Fatalf("Run after stop = %q, %v", r, err)
	}
}

func TestDrainDuringBoot(t *testing.T) {
	for _, stage := range []string{"assemble", "start"} {
		t.Run(stage, func(t *testing.T) {
			h := newHarness()
			b := h.boot()
			reason := make(chan domain.StopReason)
			var bootCtxErr error
			interrupt := func(ctx context.Context) {
				go func() { r, _ := NewDrain(b.Process(), h.clk).Run(context.Background()); reason <- r }()
				<-ctx.Done() // BeginDrain cancels Boot's ctx
				bootCtxErr = ctx.Err()
			}
			if stage == "assemble" {
				h.asm.assemble = interrupt
			} else {
				h.rt.start = interrupt
			}
			run, err := b.Run(context.Background(), desktopInput())
			if run != nil || !errors.Is(err, ErrBootInterrupted) {
				t.Fatalf("Run = %v, %v; want ErrBootInterrupted", run, err)
			}
			if !errors.Is(bootCtxErr, context.Canceled) {
				t.Fatalf("boot ctx err = %v", bootCtxErr)
			}
			if r := <-reason; r != domain.StopDrained {
				t.Fatalf("Drain reason = %q", r)
			}
			want := []string{"Store", "Assemble", "rt.Drain", "db.Retire", "rt.Close", "db.Close"}
			if stage == "start" {
				want = slices.Insert(want, 2, "rt.Start")
			}
			if got := h.rec.list(); !slices.Equal(got, want) {
				t.Fatalf("calls = %v, want %v", got, want)
			}
			assertStopped(t, b.Process(), domain.StopDrained)
		})
	}
}

func TestDrainAfterBootFailure(t *testing.T) {
	h := newHarness()
	b := h.boot()
	if _, err := b.Run(context.Background(), singleInput("mysql://h")); err == nil {
		t.Fatal("boot should fail")
	}
	r, err := NewDrain(b.Process(), h.clk).Run(context.Background())
	if r != domain.StopBootFailed || err != nil {
		t.Fatalf("Run = %q, %v; want boot-failed", r, err)
	}
}

func TestDrainCtxCancelledWhileWaiting(t *testing.T) {
	h := newHarness()
	b := h.boot() // never run: the process stays booting
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := NewDrain(b.Process(), h.clk).Run(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("Run = %v, want context.Canceled", err)
	}
	if r := b.Process().CheckReadiness(); r.Ready || r.State != "draining" {
		t.Fatalf("readiness = %+v", r)
	}
}

// Drain takes its grace and probe delay from the booted plan.
func TestDrainUsesConfiguredTimings(t *testing.T) {
	h := newHarness()
	in := desktopInput()
	in.Cfg.Timings = domain.Timings{LivenessTTL: 2 * time.Second, DrainGrace: 7 * time.Second, DrainProbeDelay: time.Second}
	run, err := h.boot().Run(context.Background(), in)
	if err != nil {
		t.Fatal(err)
	}
	var deadline time.Time
	h.rt.drain = func(ctx context.Context) error { deadline, _ = ctx.Deadline(); return nil }
	before := time.Now()
	if _, err := NewDrain(run.Proc, h.clk).Run(context.Background()); err != nil {
		t.Fatal(err)
	}
	if deadline.Before(before.Add(7*time.Second)) || deadline.After(time.Now().Add(7*time.Second)) {
		t.Fatalf("drain deadline = %v, want now + 7s", deadline)
	}
	h.clk.mu.Lock()
	timers := slices.Clone(h.clk.timers)
	h.clk.mu.Unlock()
	if !slices.Equal(timers, []time.Duration{time.Second}) {
		t.Fatalf("timers = %v, want the 1s probe delay", timers)
	}
}

// TestShutdownCloseStaysWithinBudget: a Close that never returns does not
// hold the process past its deadline; Run returns StopDeadline by then.
func TestShutdownCloseStaysWithinBudget(t *testing.T) {
	h := newHarness()
	in := desktopInput()
	const grace = 300 * time.Millisecond
	in.Cfg.Timings = domain.Timings{LivenessTTL: 2 * time.Second, DrainGrace: grace}
	run, err := h.boot().Run(context.Background(), in)
	if err != nil {
		t.Fatal(err)
	}
	block := make(chan struct{})
	defer close(block)
	h.rt.close = func() { <-block }
	h.clk.set(time.Now())
	start := time.Now()
	reason, err := NewDrain(run.Proc, h.clk).Run(context.Background())
	if took := time.Since(start); took > grace+200*time.Millisecond {
		t.Fatalf("Run took %v, want it bounded by the %v grace", took, grace)
	}
	if reason != domain.StopDeadline || !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("Run = %q, %v; want deadline", reason, err)
	}
	assertStopped(t, run.Proc, domain.StopDeadline)
}

func TestDrainRetireFailureStillCloses(t *testing.T) {
	h := newHarness()
	run := serving(t, h)
	h.db.retireErr = errors.New("retire unavailable")
	reason, err := NewDrain(run.Proc, h.clk).Run(t.Context())
	if reason != domain.StopDrained || !errors.Is(err, h.db.retireErr) {
		t.Fatalf("Run = %q, %v", reason, err)
	}
	want := []string{"Store", "Assemble", "rt.Start", "rt.Drain", "db.Retire", "rt.Close", "db.Close"}
	if got := h.rec.list(); !slices.Equal(got, want) {
		t.Fatalf("calls = %v, want %v", got, want)
	}
	assertStopped(t, run.Proc, domain.StopDrained)
}

// A drain makes the process unready at once and leaves the runtime alone
// for the probe delay, so the load balancer sees /readyz fail while requests
// still get served; only when the delay has passed does the runtime drain
// and release.
func TestReadinessFlipsBeforeTheProbeDelayEnds(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := newHarness()
		run := serving(t, h)
		hold := make(chan struct{})
		h.clk.mu.Lock()
		h.clk.hold = hold
		h.clk.mu.Unlock()
		done := make(chan domain.StopReason, 1)
		go func() { r, _ := NewDrain(run.Proc, h.clk).Run(t.Context()); done <- r }()
		synctest.Wait()
		if r := run.Proc.CheckReadiness(); r.Ready || r.State != "draining" {
			t.Fatalf("readiness during the probe delay = %+v, want draining and not ready", r)
		}
		if got := h.rec.list(); slices.Contains(got, "rt.Drain") {
			t.Fatalf("the runtime drained during the probe delay: %v", got)
		}
		close(hold)
		if r := <-done; r != domain.StopDrained {
			t.Fatalf("Run = %q", r)
		}
		want := []string{"Store", "Assemble", "rt.Start", "rt.Drain", "db.Retire", "rt.Close", "db.Close"}
		if got := h.rec.list(); !slices.Equal(got, want) {
			t.Fatalf("calls = %v, want %v", got, want)
		}
	})
}

func TestDrainCapGrace(t *testing.T) {
	h := newHarness()
	in := desktopInput()
	in.Cfg.Timings = domain.Timings{LivenessTTL: 2 * time.Second, DrainGrace: 20 * time.Second, DrainProbeDelay: 5 * time.Second}
	run, err := h.boot().Run(context.Background(), in)
	if err != nil {
		t.Fatal(err)
	}
	var gotDeadline time.Time
	h.rt.drain = func(ctx context.Context) error {
		gotDeadline, _ = ctx.Deadline()
		return nil
	}
	d := NewDrain(run.Proc, h.clk)
	d.CapGrace(3 * time.Second)
	before := time.Now()
	reason, err := d.Run(context.Background())
	after := time.Now()
	if reason != domain.StopDrained || err != nil {
		t.Fatalf("Run = %q, %v; want drained, nil", reason, err)
	}
	if gotDeadline.Before(before.Add(3*time.Second)) || gotDeadline.After(after.Add(3*time.Second)) {
		t.Fatalf("drain deadline = %v, want within [%v, %v]", gotDeadline, before.Add(3*time.Second), after.Add(3*time.Second))
	}
}
