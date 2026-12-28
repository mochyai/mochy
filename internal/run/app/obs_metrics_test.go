package app_test

import (
	"bytes"
	"context"
	"errors"
	"math"
	"strconv"
	"strings"
	"testing"
	"time"

	execdomain "github.com/mochyai/mochy/internal/execution/domain"
	"github.com/mochyai/mochy/internal/obs"
	runapp "github.com/mochyai/mochy/internal/run/app"
	rundomain "github.com/mochyai/mochy/internal/run/domain"
	"github.com/mochyai/mochy/internal/runevent"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/testkit/logicalclock"
)

func scrapeProm(m *obs.Metrics) string {
	var buf bytes.Buffer
	m.WritePrometheus(&buf)
	return buf.String()
}

func promSample(body, name, labels string) (string, bool) {
	prefix := name + " "
	if labels != "" {
		prefix = name + "{" + labels + "} "
	}
	for line := range strings.SplitSeq(body, "\n") {
		if val, ok := strings.CutPrefix(line, prefix); ok {
			return strings.TrimSpace(val), true
		}
	}
	return "", false
}

func requirePromInt(t *testing.T, body, name, labels string, want int64) {
	t.Helper()
	raw, ok := promSample(body, name, labels)
	if !ok {
		t.Fatalf("missing metric %s{%s} in:\n%s", name, labels, body)
	}
	got, err := strconv.ParseInt(raw, 10, 64)
	if err != nil {
		t.Fatalf("parse %s{%s} = %q: %v", name, labels, raw, err)
	}
	if got != want {
		t.Fatalf("%s{%s} = %d, want %d", name, labels, got, want)
	}
}

func requirePromFloat(t *testing.T, body, name, labels string, want float64) {
	t.Helper()
	raw, ok := promSample(body, name, labels)
	if !ok {
		t.Fatalf("missing metric %s{%s} in:\n%s", name, labels, body)
	}
	got, err := strconv.ParseFloat(raw, 64)
	if err != nil {
		t.Fatalf("parse %s{%s} = %q: %v", name, labels, raw, err)
	}
	if math.Abs(got-want) > 1e-6 {
		t.Fatalf("%s{%s} = %g, want %g", name, labels, got, want)
	}
}

func TestRunEndMetricsOutcomesAndDuration(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name        string
		outcome     execdomain.Outcome
		wantOutcome string
		dur         time.Duration
	}{
		{"completed", rundomain.Completed(), "completed", 3500 * time.Millisecond},
		{"failed", rundomain.Failed(runevent.FailureInternal), "failed", 1250 * time.Millisecond},
		{"cancelled", rundomain.Stopped(), "cancelled", 750 * time.Millisecond},
		{"timed_out", rundomain.TimedOut(), "timed_out", 12 * time.Second},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			one(t, func(t *testing.T, d fx) {
				w, in := claimed(t, d, "1", time.Minute)
				p := endPlan(t, d, w.Ref.Run, in.Lease, tc.outcome)
				clk := logicalclock.New(p.Run.AdmittedAt.Add(tc.dur))
				m := obs.NewMetrics(obs.Config{})
				d.Clock = clk
				d.Metrics = m

				if err := d.EndRun(ctx, p); err != nil {
					t.Fatalf("EndRun: %v", err)
				}

				body := scrapeProm(m)
				labels := `kind="user",outcome="` + tc.wantOutcome + `"`
				requirePromInt(t, body, "mochy_runs_total", labels, 1)
				requirePromInt(t, body, "mochy_run_duration_seconds_count", labels, 1)
				requirePromFloat(t, body, "mochy_run_duration_seconds_sum", labels, tc.dur.Seconds())
			})
		})
	}
}

func TestRunEndMetricsAbandonedRun(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name        string
		timedOut    bool
		wantOutcome string
	}{
		{"failed", false, "failed"},
		{"timed_out", true, "timed_out"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			oneRig(t, func(t *testing.T, r *rig) {
				out, lease := r.admitOn(t, "k1")
				rec := r.run(t, out.Run)
				dur := 2500 * time.Millisecond
				m := obs.NewMetrics(obs.Config{})
				r.Stores.Clock = logicalclock.New(rec.AdmittedAt.Add(dur))
				r.Stores.Metrics = m

				fresh := steal(t, r.fx, lease.Key, "")
				a := r.attempts()
				if err := a.FailAbandonedRun(t.Context(), runapp.GiveUp{Run: out.Run, Lease: fresh, TimedOut: tc.timedOut}); err != nil {
					t.Fatalf("FailAbandonedRun: %v", err)
				}
				// Re-invoking give-up on an already-ended run must not double-count.
				if err := a.FailAbandonedRun(t.Context(), runapp.GiveUp{Run: out.Run, Lease: fresh, TimedOut: tc.timedOut}); err != nil {
					t.Fatalf("second FailAbandonedRun: %v", err)
				}

				body := scrapeProm(m)
				labels := `kind="user",outcome="` + tc.wantOutcome + `"`
				requirePromInt(t, body, "mochy_runs_total", labels, 1)
				requirePromInt(t, body, "mochy_run_duration_seconds_count", labels, 1)
				requirePromFloat(t, body, "mochy_run_duration_seconds_sum", labels, dur.Seconds())
			})
		})
	}
}

func TestRunEndMetricsRollbackAndReplay(t *testing.T) {
	t.Parallel()
	one(t, func(t *testing.T, d fx) {
		w, in := claimed(t, d, "1", time.Minute)
		p := endPlan(t, d, w.Ref.Run, in.Lease, rundomain.Completed())
		dur := 4250 * time.Millisecond
		m := obs.NewMetrics(obs.Config{})
		d.Clock = logicalclock.New(p.Run.AdmittedAt.Add(dur))
		d.Metrics = m

		boom := errors.New("reaction failed")
		d.RunEnded = []runapp.OnRunEnded{func(context.Context, store.Tx, rundomain.RunEnded) error {
			return boom
		}}
		if err := d.EndRun(ctx, p); !errors.Is(err, boom) {
			t.Fatalf("EndRun with failing reaction = %v, want %v", err, boom)
		}
		if body := scrapeProm(m); strings.Contains(body, "mochy_runs_total") || strings.Contains(body, "mochy_run_duration_seconds") {
			t.Fatalf("rolled-back tx recorded run end metrics:\n%s", body)
		}

		// Commit once.
		d.RunEnded = nil
		if err := d.EndRun(ctx, p); err != nil {
			t.Fatalf("EndRun commit: %v", err)
		}
		labels := `kind="user",outcome="completed"`
		body := scrapeProm(m)
		requirePromInt(t, body, "mochy_runs_total", labels, 1)
		requirePromInt(t, body, "mochy_run_duration_seconds_count", labels, 1)
		requirePromFloat(t, body, "mochy_run_duration_seconds_sum", labels, dur.Seconds())

		// Replay on an already-ended run (root.IsEnded()) must record 0 additional counts.
		if err := d.EndRun(ctx, p); err != nil {
			t.Fatalf("EndRun replay: %v", err)
		}
		body = scrapeProm(m)
		requirePromInt(t, body, "mochy_runs_total", labels, 1)
		requirePromInt(t, body, "mochy_run_duration_seconds_count", labels, 1)
		requirePromFloat(t, body, "mochy_run_duration_seconds_sum", labels, dur.Seconds())
	})
}
