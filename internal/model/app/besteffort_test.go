package app

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/model/domain"
	"github.com/mochyai/mochy/internal/testkit/logicalclock"
	usageapp "github.com/mochyai/mochy/internal/usage/app"
	usagedomain "github.com/mochyai/mochy/internal/usage/domain"
)

var errStoreDown = errors.New("store down")

// captureLog sends the default logger to a buffer for the test.
func captureLog(t *testing.T) *bytes.Buffer {
	var buf bytes.Buffer
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: slog.LevelWarn})))
	t.Cleanup(func() { slog.SetDefault(prev) })
	return &buf
}

// A usage Finish that fails is not dropped silently: it is logged.
func TestFinishUsageFailureIsLogged(t *testing.T) {
	buf := captureLog(t)
	u := UsageLog{Finish: finishFunc(func(context.Context, usageapp.FinishInput) error { return errStoreDown })}
	(&Router{usage: u}).finishUsage(t.Context(), "rq", usagedomain.TokenUsage{Input: 1}, nil)
	if out := buf.String(); !strings.Contains(out, "store down") || !strings.Contains(out, "rq") {
		t.Fatalf("log = %q, want the Finish error with its request", out)
	}
}

// A route write that fails is logged and the chain goes on: a takeover
// starts from the row as it was.
func TestSaveRouteFailureIsLogged(t *testing.T) {
	buf := captureLog(t)
	states := newFakeStates()
	states.fail = errStoreDown
	cl := &call{r: &Router{states: states}, spec: CallSpec{Branch: "b1", Run: "r1", Model: "m"}}
	cl.saveRoute(t.Context(), domain.RouteState{Model: "m", Run: "r1"})
	if !strings.Contains(buf.String(), "store down") || states.saves != 1 {
		t.Fatalf("saves %d, log %q", states.saves, buf.String())
	}
	// Outside a run's branch nothing is written.
	cl.spec.Run = ""
	cl.saveRoute(t.Context(), domain.RouteState{})
	if states.saves != 1 {
		t.Fatalf("saved outside a run: %d", states.saves)
	}
}

// A serve whose route write failed leaves the row as it was, and the next
// serve writes the chain again, even while the row's cache warmth is fresh.
func TestFailedRouteWriteIsWrittenAtTheNextServe(t *testing.T) {
	t0 := time.Date(2026, 7, 1, 10, 0, 0, 0, time.UTC)
	clock := logicalclock.New(t0)
	e := newBindEnv(t, "a", "b")
	e.router.opts.Clock = clock
	e.states.routes["b1"] = domain.RouteState{Model: "m1", Run: "run-0", Channel: ref("a"), WarmAt: t0.Add(-30 * time.Second)}
	b, err := e.router.Bind(context.Background(), e.spec)
	if err != nil {
		t.Fatal(err)
	}
	defer b.Release()
	e.states.mu.Lock()
	e.states.fail = errStoreDown
	e.states.mu.Unlock()
	if _, err := turn(t, b); err != nil {
		t.Fatal(err)
	}
	if r := e.states.route("b1"); r.Run != "run-0" || e.states.saves != 1 {
		t.Fatalf("after the failed write: saves=%d route=%+v", e.states.saves, r)
	}
	e.states.mu.Lock()
	e.states.fail = nil
	e.states.mu.Unlock()
	clock.AdvanceTo(t0.Add(time.Minute))
	if _, err := turn(t, b); err != nil {
		t.Fatal(err)
	}
	if r := e.states.route("b1"); r.Run != e.spec.Run || !r.WarmAt.Equal(t0.Add(time.Minute)) || e.states.saves != 2 {
		t.Fatalf("next serve: saves=%d route=%+v, want this run's chain written", e.states.saves, r)
	}
}
