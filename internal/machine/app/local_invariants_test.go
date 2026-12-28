package app_test

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/machine/app"
	"github.com/mochyai/mochy/internal/machine/domain"
	"github.com/mochyai/mochy/internal/testkit"
	"github.com/mochyai/mochy/internal/testkit/logicalclock"
)

// High-frequency ephemeral ops (preview.loopback, process.input, process.resize)
// on RouteLocal execute purely in memory without inserting machine_calls rows,
// while still enforcing disconnect termination and consumer cancellation.
func TestLocalEphemeralOpsBypassMachineCallsTable(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	a := w.service("pa", func(cfg *app.Config) {
		cfg.Supported = domain.Supported{Min: v1, Max: domain.ProtoPreview}
	})
	id := w.local(a)
	c := &conn{}
	caps := allCaps
	caps.Preview = true
	epoch, err := a.Connect(t.Context(), c, domain.TransportInproc, domain.Nonce{},
		domain.HelloFrame{Machine: id, Version: domain.ProtoPreview, Capabilities: caps}, nil)
	if err != nil {
		t.Fatal(err)
	}
	daemon(a, id, c, "ok")

	for i, kind := range []domain.OpKind{domain.OpPreview, "process.input", "process.resize"} {
		cid := domain.CallID(fmt.Sprintf("eph-%d", i))
		data, end, err := collect(a.Invoke(t.Context(), app.InvokeRequest{
			Owner: "alice", Machine: id, CallID: cid,
			Op: domain.Op{Kind: kind}, Deadline: t0.Add(time.Minute),
		}))
		if err != nil || data != "ok" || end == nil || *end != domain.Completed() {
			t.Fatalf("op %s (%d): got %q %v %v", kind, i, data, end, err)
		}
		if _, _, err := w.reader().GetCall(t.Context(), cid); !errors.Is(err, app.ErrNotFound) {
			t.Fatalf("ephemeral op %s wrote a machine_calls row: err=%v", kind, err)
		}
	}

	// Disconnect aborts an in-flight ephemeral call with OutcomeLost.
	c.onCall = nil
	done := streamAsync(t, a, app.InvokeRequest{
		Owner: "alice", Machine: id, CallID: "eph-drop",
		Op: domain.Op{Kind: "process.input"}, Deadline: t0.Add(time.Hour),
	})
	waitSent(t, c, 4)
	if err := a.Disconnect(t.Context(), id, epoch); err != nil {
		t.Fatal(err)
	}
	got := <-done
	if got.err != nil {
		t.Fatalf("disconnected ephemeral call err = %v", got.err)
	}
	_, out := checkBody(t, got.chunks)
	if out != domain.Lost() {
		t.Fatalf("disconnected ephemeral outcome = %+v, want Lost", out)
	}
}

// RouteLocal enforces the same seq-gap, chunk-size, and holder-lease invariants
// as the remote storage path.
func TestRouteLocalEnforcesSeqSizeAndLeaseChecks(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	a := w.process("pa")
	id := w.local(a)
	c := &conn{}
	epoch := w.connect(a, id, c)
	req := execReq("local-checks", id)
	req.Deadline = t0.Add(time.Minute)
	done := streamAsync(t, a, req)
	waitSent(t, c, 1)

	// 1. Seq gap (seq 2 before seq 1) must be rejected unacked with ErrBodyGap.
	if err := a.ReceiveFrame(t.Context(), c, frame(id, epoch, req.CallID, 2, "gap", nil)); !errors.Is(err, domain.ErrBodyGap) {
		t.Fatalf("gap frame err = %v, want ErrBodyGap", err)
	}
	if _, _, acks, _ := c.snapshot(); len(acks) != 0 {
		t.Fatalf("gap frame was acked: %+v", acks)
	}

	// 2. Oversized chunk (> MaxChunkBytes) must be rejected unacked with ErrBodyTooLarge.
	huge := strings.Repeat("x", domain.MaxChunkBytes+1)
	if err := a.ReceiveFrame(t.Context(), c, frame(id, epoch, req.CallID, 1, huge, nil)); !errors.Is(err, domain.ErrBodyTooLarge) {
		t.Fatalf("oversized frame err = %v, want ErrBodyTooLarge", err)
	}
	if _, _, acks, _ := c.snapshot(); len(acks) != 0 {
		t.Fatalf("oversized frame was acked: %+v", acks)
	}

	// 3. Valid seq 1 succeeds and is acked.
	if err := a.ReceiveFrame(t.Context(), c, frame(id, epoch, req.CallID, 1, "ok", nil)); err != nil {
		t.Fatalf("valid frame err = %v", err)
	}

	// 4. After losing the holder lease (Disconnect), a frame on the stale
	// epoch is not delivered through the memory shortcut and fails with ErrLeaseLost.
	if err := a.Disconnect(t.Context(), id, epoch); err != nil {
		t.Fatal(err)
	}
	if err := a.ReceiveFrame(t.Context(), c, frame(id, epoch, req.CallID, 2, "stale", completed())); !errors.Is(err, app.ErrLeaseLost) {
		t.Fatalf("post-disconnect frame err = %v, want ErrLeaseLost", err)
	}
	if _, _, acks, _ := c.snapshot(); len(acks) != 1 {
		t.Fatalf("stale-lease frame was acked: %+v", acks)
	}

	// Settle so the background stream terminates cleanly.
	w.clock.Set(t0.Add(grace))
	if err := a.Sweep(t.Context()); err != nil {
		t.Fatal(err)
	}
	requireOneEnd(t, done)
}

// silentWakeups drops every Hint so only the stream's periodic resync timer can
// wake a waiting stream before its deadline.
type silentWakeups struct{}

func (silentWakeups) Subscribe(context.Context, string) (<-chan struct{}, func()) {
	return make(chan struct{}), func() {}
}

// A lost CallTopic hint on a long-deadline (1 hour) call must not stall until
// the deadline: the periodic resync timer wakes follow and delivers the body,
// while staying above relay timeout floors (> 180s) so it does not shadow
// shorter attempt timers on a shared clock.
func TestStreamPeriodicResyncRecoversLostHint(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	a := w.process("holder")
	clk := logicalclock.New(t0)
	b := w.service("caller", func(cfg *app.Config) {
		cfg.Wakeups = silentWakeups{}
		cfg.Clock = clk
	})
	id := w.local(a)
	c := &conn{}
	w.hold(a, id, w.connect(a, id, c))

	req := execReq("lost-hint-resync", id)
	req.Deadline = t0.Add(time.Hour)
	done := streamAsync(t, b, req)
	waitSent(t, c, 1)

	var resyncAt time.Time
	testkit.Eventually(t, "stream resync timer armed", testkit.Patience, func() bool {
		dl, ok := clk.NextDeadline()
		if !ok || !dl.Before(req.Deadline) {
			return false
		}
		resyncAt = dl
		return true
	})
	if delay := resyncAt.Sub(t0); delay <= 180*time.Second {
		t.Fatalf("stream resync delay = %v, want > 180s so it does not shadow relay timeouts", delay)
	}

	// Daemon delivers full body on holder while caller is parked; caller never
	// receives the CallTopic hint.
	if err := a.ReceiveFrame(t.Context(), c, frame(id, 1, req.CallID, 1, "resynced", completed())); err != nil {
		t.Fatal(err)
	}

	// Advance clock to the periodic resync deadline (far short of the 1h call
	// deadline) so the resync timer fires and wakes stream.follow.
	clk.AdvanceTo(resyncAt)
	select {
	case got := <-done:
		if got.err != nil {
			t.Fatalf("stream err = %v", got.err)
		}
		data, end := checkBody(t, got.chunks)
		if data != "resynced" || end != domain.Completed() {
			t.Fatalf("got %q %+v", data, end)
		}
	case <-time.After(testkit.Patience):
		t.Fatal("stream stalled after lost hint despite periodic resync timer")
	}
	if dl, ok := clk.NextDeadline(); ok {
		t.Fatalf("leaked stream timer at %v after stream completed", dl)
	}
}
