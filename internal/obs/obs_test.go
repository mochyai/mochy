package obs_test

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/obs"
)

func TestCorrelationContextAndLogHandler(t *testing.T) {
	t.Parallel()
	if obs.NewLogHandler(nil) != nil {
		t.Fatal("NewLogHandler(nil) != nil")
	}
	if got := obs.CorrelationOf(context.Background()); got != (obs.Correlation{}) {
		t.Fatalf("empty context correlation = %+v", got)
	}

	const (
		traceID = "4bf92f3577b34da6a3ce929d0e0e4736"
		spanID  = "00f067aa0ba902b7"
	)
	ctx := obs.WithSpanContext(context.Background(), obs.SpanContext{
		TraceID: traceID,
		SpanID:  spanID,
		Flags:   obs.TraceFlagSampled,
	})
	if c := obs.CorrelationOf(ctx); c.TraceID != traceID || c.SpanID != spanID {
		t.Fatalf("CorrelationOf = %+v, want trace=%q span=%q", c, traceID, spanID)
	}
	if obs.WithRun(ctx, "") != ctx || obs.WithWorkItem(ctx, "") != ctx {
		t.Fatal("empty WithRun/WithWorkItem should be a no-op")
	}
	ctx = obs.WithWorkItem(obs.WithRun(ctx, "run-7"), "item-9")

	var buf bytes.Buffer
	h := obs.NewLogHandler(slog.NewJSONHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug}))
	if !h.Enabled(ctx, slog.LevelDebug) {
		t.Fatal("Enabled did not forward to inner handler")
	}

	readJSON := func() map[string]any {
		t.Helper()
		var out map[string]any
		if err := json.Unmarshal(buf.Bytes(), &out); err != nil {
			t.Fatalf("unmarshal log %q: %v", buf.String(), err)
		}
		buf.Reset()
		return out
	}

	// Propagation on plain log.
	slog.New(h).InfoContext(ctx, "hello")
	rec := readJSON()
	if rec["trace_id"] != traceID || rec["span_id"] != spanID || rec["run_id"] != "run-7" || rec["work_item"] != "item-9" {
		t.Fatalf("missing correlation fields: %+v", rec)
	}

	// Dedup against explicit canonical record attrs (trace_id, span_id, run_id, work_item).
	slog.New(h).InfoContext(ctx, "dedup",
		"trace_id", "explicit-trace",
		"span_id", "explicit-span",
		"run_id", "explicit-run",
		"work_item", "explicit-item",
	)
	rec = readJSON()
	if rec["trace_id"] != "explicit-trace" || rec["span_id"] != "explicit-span" || rec["run_id"] != "explicit-run" || rec["work_item"] != "explicit-item" {
		t.Fatalf("explicit canonical attrs overwritten: %+v", rec)
	}

	// Non-canonical "run" and "item" attrs must not suppress canonical run_id / work_item.
	slog.New(h).InfoContext(ctx, "aliases",
		"run", "short-run",
		"item", "short-item",
	)
	rec = readJSON()
	if rec["run"] != "short-run" || rec["item"] != "short-item" {
		t.Fatalf("alias attrs lost: %+v", rec)
	}
	if rec["run_id"] != "run-7" || rec["work_item"] != "item-9" {
		t.Fatalf("canonical run_id/work_item suppressed by aliases: %+v", rec)
	}

	// Dedup against WithAttrs preset keys.
	slog.New(h.WithAttrs([]slog.Attr{
		slog.String("span_id", "preset-span"),
		slog.String("run_id", "preset-run"),
		slog.String("work_item", "preset-item"),
	})).InfoContext(ctx, "preset")
	rec = readJSON()
	if rec["trace_id"] != traceID || rec["span_id"] != "preset-span" || rec["run_id"] != "preset-run" || rec["work_item"] != "preset-item" {
		t.Fatalf("preset dedup failed: %+v", rec)
	}

	// WithGroup must not nest correlation fields inside the subgroup.
	slog.New(h.WithGroup("sub")).InfoContext(ctx, "grouped", "k", "v")
	rec = readJSON()
	sub, _ := rec["sub"].(map[string]any)
	if sub["k"] != "v" {
		t.Fatalf("expected subgroup attr k=v: %+v", rec)
	}
	for _, k := range []string{"trace_id", "span_id", "run_id", "work_item"} {
		if _, found := sub[k]; found {
			t.Fatalf("correlation key %q leaked into subgroup: %+v", k, sub)
		}
	}

	// Original slog.Record is not mutated by Handle.
	orig := slog.NewRecord(time.Unix(100, 0), slog.LevelInfo, "immutable", 0)
	orig.AddAttrs(slog.String("a", "b"))
	if err := h.Handle(ctx, orig); err != nil {
		t.Fatalf("Handle error: %v", err)
	}
	if orig.NumAttrs() != 1 {
		t.Fatalf("original record mutated: NumAttrs = %d, want 1", orig.NumAttrs())
	}
	buf.Reset()

	// Empty correlation passes record through untouched.
	slog.New(h).InfoContext(context.Background(), "plain", "k", "v")
	rec = readJSON()
	for _, k := range []string{"trace_id", "span_id", "run_id", "work_item"} {
		if _, found := rec[k]; found {
			t.Fatalf("unexpected correlation key %q: %+v", k, rec)
		}
	}
}

func TestMetricsNilSafe(t *testing.T) {
	t.Parallel()
	var m *obs.Metrics
	m.HTTPInflightInc("rpc")
	m.HTTPInflightDec("rpc")
	m.ObserveHTTPRequest("GET", "/health", 200, time.Millisecond, false)
	m.IncHTTPPanic("/boom")
	m.IncHTTPStreamAbort("/v1/stream")
	m.ObserveStoreOp("get", "ok", time.Millisecond)
	m.IncStoreTxRedo()
	m.IncStoreLivenessEvent("down")
	m.SetWorkSchedulerRunning(true)
	m.ObserveWorkSchedulerRound("ok", time.Unix(100, 0))
	m.IncWorkEnqueued("run")
	m.IncWorkClaim("run", "poll")
	m.ObserveWorkClaimWait("run", time.Millisecond)
	m.WorkInflightInc("run")
	m.WorkInflightDec("run")
	m.ObserveWorkAttempt("run", "ok", time.Second)
	m.IncWorkEndCommit("run", "ok")
	m.ObserveRunEnd("chat", "completed", time.Second)
	m.ObserveRunFirstOutput("chat", time.Millisecond)
	m.ModelInflightInc("openai", "cloud")
	m.ModelInflightDec("openai", "cloud")
	m.ObserveModelTTFT("openai", "cloud", time.Second)
	m.ObserveModelAttempt("openai", "cloud", "stream", "ok", "", time.Second)
	m.IncModelFailover("next", "rate_limit")
	m.AddModelTokens("openai", 10, 20, 5, 3)
	m.IncTraceSpansExported("ok", 5)
	m.IncTraceSpansDropped(2)

	if obs.NormalizeHTTPMethod(http.MethodPost) != http.MethodPost || obs.NormalizeHTTPMethod("PROPFIND") != "OTHER" {
		t.Fatal("NormalizeHTTPMethod returned unexpected value")
	}

	var buf bytes.Buffer
	m.WritePrometheus(&buf)
	if buf.Len() != 0 {
		t.Fatalf("nil WritePrometheus wrote %q", buf.String())
	}

	rec := httptest.NewRecorder()
	m.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("nil Handler GET status = %d, want 200", rec.Code)
	}
}

func TestMetricsExpositionAndHistograms(t *testing.T) {
	t.Parallel()
	now := time.Unix(1000, 0)
	m := obs.NewMetrics(obs.Config{
		Version: "1.2.3",
		Form:    "server",
		Engine:  "postgres",
		Now:     func() time.Time { return now },
		Process: func() obs.ProcessState {
			return obs.ProcessState{Ready: true, Draining: false, StoreAlive: true}
		},
		Pools: func() []obs.PoolStat {
			return []obs.PoolStat{
				{Name: "replica", InUse: 2, Idle: 5, WaitCount: 4, WaitDuration: 250 * time.Millisecond},
				{Name: "primary", InUse: 7, Idle: 1, WaitCount: 9, WaitDuration: 1500 * time.Millisecond},
			}
		},
		ConnectedMachines: func() int { return 3 },
	})
	now = now.Add(42 * time.Second)

	m.HTTPInflightInc("sse")
	m.HTTPInflightInc("sse")
	m.HTTPInflightDec("sse")
	m.ObserveHTTPRequest("GET", `/v1/a"b\c`+"\n", 200, 5*time.Millisecond, false)
	m.ObserveHTTPRequest("GET", `/v1/a"b\c`+"\n", 200, 20*time.Second, false)
	m.ObserveHTTPRequest("POST", "/v1/stream", 200, 3*time.Second, true)
	m.ObserveHTTPRequest("CUSTOM_RANDOM_TOKEN", "/v1/custom", 405, 10*time.Millisecond, false)
	m.IncHTTPPanic("/v1/panic")
	m.IncHTTPStreamAbort("/v1/stream")
	m.ObserveStoreOp("tx", "ok", 2*time.Millisecond)
	m.IncStoreTxRedo()
	m.IncStoreTxRedo()
	m.IncStoreLivenessEvent("down")
	m.IncStoreLivenessEvent("recovered")
	m.SetWorkSchedulerRunning(true)
	m.ObserveWorkSchedulerRound("ok", time.Unix(1700000100, 0))
	m.ObserveWorkSchedulerRound("error", time.Unix(1700000200, 0))
	m.ObserveWorkSchedulerRound("idle", time.Time{})
	m.IncWorkEnqueued("agent")
	m.IncWorkClaim("agent", "scheduled")
	m.IncWorkClaim("agent", "local")
	m.ObserveWorkClaimWait("agent", 50*time.Millisecond)
	m.WorkInflightInc("agent")
	m.ObserveWorkAttempt("agent", "ok", 500*time.Millisecond)
	m.IncWorkEndCommit("agent", "ok")
	m.ObserveRunEnd("chat", "completed", 1500*time.Millisecond)
	m.ObserveRunFirstOutput("chat", 300*time.Millisecond)
	m.ModelInflightInc("anthropic", "remote")
	m.ObserveModelTTFT("anthropic", "remote", 250*time.Millisecond)
	m.ObserveModelAttempt("anthropic", "remote", "stream", "ok", "", 2*time.Second)
	m.IncModelFailover("fallback", "timeout")
	m.AddModelTokens("anthropic", 100, 50, 0, 25)
	m.IncTraceSpansExported("ok", 12)
	m.IncTraceSpansExported("error", 3)
	m.IncTraceSpansDropped(4)

	var buf bytes.Buffer
	m.WritePrometheus(&buf)
	out := buf.String()

	wantLines := []string{
		`mochy_build_info{version="1.2.3",form="server",engine="postgres"} 1`,
		`mochy_process_uptime_seconds 42`, `mochy_process_ready 1`, `mochy_process_draining 0`, `mochy_store_alive 1`,
		`mochy_store_pool_connections{pool="primary",state="idle"} 1`, `mochy_store_pool_connections{pool="primary",state="in_use"} 7`,
		`mochy_store_pool_connections{pool="replica",state="idle"} 5`, `mochy_store_pool_connections{pool="replica",state="in_use"} 2`,
		`mochy_store_pool_waits_total{pool="primary"} 9`, `mochy_store_pool_wait_seconds_total{pool="primary"} 1.5`,
		`mochy_machine_connected_daemons 3`,
		`mochy_runtime_goroutines `, `mochy_runtime_memory_heap_alloc_bytes `, `mochy_runtime_memory_heap_inuse_bytes `,
		`mochy_runtime_memory_sys_bytes `, `mochy_runtime_gc_cycles_total `, `mochy_runtime_cpu_gc_seconds_total `,
		`mochy_http_inflight_requests{kind="sse"} 1`,
		`mochy_http_requests_total{method="GET",route="/v1/a\"b\\c\n",status="200"} 2`,
		`mochy_http_requests_total{method="POST",route="/v1/stream",status="200"} 1`,
		`mochy_http_requests_total{method="OTHER",route="/v1/custom",status="405"} 1`,
		`mochy_http_request_duration_seconds_count{method="OTHER",route="/v1/custom"} 1`,
		`mochy_http_request_duration_seconds_bucket{method="GET",route="/v1/a\"b\\c\n",le="0.005"} 1`,
		`mochy_http_request_duration_seconds_bucket{method="GET",route="/v1/a\"b\\c\n",le="10"} 1`,
		`mochy_http_request_duration_seconds_bucket{method="GET",route="/v1/a\"b\\c\n",le="+Inf"} 2`,
		`mochy_http_request_duration_seconds_sum{method="GET",route="/v1/a\"b\\c\n"} 20.005`,
		`mochy_http_request_duration_seconds_count{method="GET",route="/v1/a\"b\\c\n"} 2`,
		`mochy_http_panics_total{route="/v1/panic"} 1`,
		`mochy_http_stream_aborts_total{route="/v1/stream"} 1`,
		`mochy_store_ops_total{op="tx",outcome="ok"} 1`, `mochy_store_tx_redos_total 2`,
		`mochy_store_liveness_events_total{event="down"} 1`,
		`mochy_store_liveness_events_total{event="recovered"} 1`,
		`mochy_work_scheduler_running 1`,
		`mochy_work_scheduler_rounds_total{outcome="error"} 1`,
		`mochy_work_scheduler_rounds_total{outcome="idle"} 1`,
		`mochy_work_scheduler_rounds_total{outcome="ok"} 1`,
		`mochy_work_scheduler_last_round_timestamp_seconds 1700000100`,
		`mochy_work_enqueued_total{kind="agent"} 1`,
		`mochy_work_claims_total{kind="agent",mode="local"} 1`,
		`mochy_work_claims_total{kind="agent",mode="scheduled"} 1`,
		`mochy_work_claim_wait_seconds_bucket{kind="agent",le="0.1"} 1`,
		`mochy_work_claim_wait_seconds_count{kind="agent"} 1`,
		`mochy_work_inflight_attempts{kind="agent"} 1`, `mochy_work_attempts_total{kind="agent",outcome="ok"} 1`,
		`mochy_work_end_commits_total{kind="agent",outcome="ok"} 1`,
		`mochy_runs_total{kind="chat",outcome="completed"} 1`,
		`mochy_run_duration_seconds_bucket{kind="chat",outcome="completed",le="2.5"} 1`,
		`mochy_run_duration_seconds_count{kind="chat",outcome="completed"} 1`,
		`mochy_run_first_output_seconds_bucket{kind="chat",le="0.5"} 1`,
		`mochy_run_first_output_seconds_count{kind="chat"} 1`,
		`mochy_model_inflight_attempts{format="anthropic",location="remote"} 1`,
		`mochy_model_ttft_seconds_bucket{format="anthropic",location="remote",le="0.25"} 1`,
		`mochy_model_attempts_total{format="anthropic",location="remote",mode="stream",outcome="ok",failure_class=""} 1`,
		`mochy_model_failovers_total{action="fallback",reason="timeout"} 1`,
		`mochy_model_tokens_total{format="anthropic",direction="input"} 100`,
		`mochy_model_tokens_total{format="anthropic",direction="output"} 50`,
		`mochy_model_tokens_total{format="anthropic",direction="cache_read"} 25`,
		`mochy_trace_spans_exported_total{outcome="error"} 3`,
		`mochy_trace_spans_exported_total{outcome="ok"} 12`,
		`mochy_trace_spans_dropped_total 4`,
	}
	for _, want := range wantLines {
		if !strings.Contains(out, want) {
			t.Errorf("prometheus output missing %q", want)
		}
	}
	if strings.Contains(out, `mochy_http_request_duration_seconds_count{method="POST",route="/v1/stream"}`) {
		t.Error("streaming HTTP request must not record duration histogram")
	}
	if strings.Contains(out, "CUSTOM_RANDOM_TOKEN") {
		t.Error("untrusted custom HTTP method must not leak into metrics")
	}
	if strings.Contains(out, `direction="reasoning"`) {
		t.Error("zero token direction must not be emitted")
	}
	if strings.Index(out, `pool="primary"`) > strings.Index(out, `pool="replica"`) {
		t.Error("pool metrics must be sorted deterministically by pool name")
	}

	heapAlloc := parseMetricUint(t, out, "mochy_runtime_memory_heap_alloc_bytes")
	heapInuse := parseMetricUint(t, out, "mochy_runtime_memory_heap_inuse_bytes")
	if heapAlloc == 0 {
		t.Fatalf("mochy_runtime_memory_heap_alloc_bytes = %d, want > 0", heapAlloc)
	}
	if heapInuse < heapAlloc {
		t.Fatalf("mochy_runtime_memory_heap_inuse_bytes = %d < heap_alloc = %d", heapInuse, heapAlloc)
	}

	var sb strings.Builder
	m.WritePrometheus(&sb)
	if stripRuntime(out) != stripRuntime(sb.String()) {
		t.Fatal("WritePrometheus via non-Buffer writer differed from Buffer writer")
	}

	var buf2 bytes.Buffer
	m.WritePrometheus(&buf2)
	if stripRuntime(out) != stripRuntime(buf2.String()) {
		t.Fatal("repeated scrapes produced non-deterministic non-runtime output")
	}

	h := m.Handler()
	for _, tc := range []struct {
		method   string
		wantCode int
		wantBody bool
	}{
		{http.MethodGet, http.StatusOK, true},
		{http.MethodHead, http.StatusOK, false},
		{http.MethodPost, http.StatusMethodNotAllowed, true},
	} {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(tc.method, "/metrics", nil))
		if rec.Code != tc.wantCode {
			t.Errorf("%s status = %d, want %d", tc.method, rec.Code, tc.wantCode)
		}
		if tc.wantCode == http.StatusOK {
			if rec.Header().Get("Content-Type") != "text/plain; version=0.0.4; charset=utf-8" ||
				rec.Header().Get("Cache-Control") != "no-store" {
				t.Errorf("%s unexpected headers: %v", tc.method, rec.Header())
			}
			if tc.wantBody != (rec.Body.Len() > 0) {
				t.Errorf("%s body len = %d, wantBody = %v", tc.method, rec.Body.Len(), tc.wantBody)
			}
		} else if got := rec.Header().Get("Allow"); got != "GET, HEAD" {
			t.Errorf("%s Allow = %q, want GET, HEAD", tc.method, got)
		}
	}
}

func parseMetricUint(t *testing.T, prom, name string) uint64 {
	t.Helper()
	prefix := name + " "
	for line := range strings.SplitSeq(prom, "\n") {
		if valStr, ok := strings.CutPrefix(line, prefix); ok {
			v, err := strconv.ParseUint(strings.TrimSpace(valStr), 10, 64)
			if err != nil {
				t.Fatalf("parse %s=%q: %v", name, valStr, err)
			}
			return v
		}
	}
	t.Fatalf("metric %q not found in exposition", name)
	return 0
}

func stripRuntime(s string) string {
	var b strings.Builder
	for line := range strings.SplitSeq(s, "\n") {
		if !strings.HasPrefix(line, "mochy_runtime_") {
			b.WriteString(line)
			b.WriteByte('\n')
		}
	}
	return b.String()
}

func TestMetricsConcurrentRace(t *testing.T) {
	t.Parallel()
	m := obs.NewMetrics(obs.Config{Version: "dev", Form: "desktop", Engine: "sqlite"})
	const workers, iters = 8, 50
	var wg sync.WaitGroup
	for range workers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range iters {
				m.HTTPInflightInc("rpc")
				m.ObserveHTTPRequest("GET", "/ping", 200, time.Duration(i)*time.Millisecond, false)
				m.HTTPInflightDec("rpc")
				m.IncHTTPStreamAbort("/stream")
				m.ObserveStoreOp("query", "ok", time.Millisecond)
				m.IncStoreTxRedo()
				m.IncStoreLivenessEvent("ok")
				m.SetWorkSchedulerRunning(i%2 == 0)
				m.ObserveWorkSchedulerRound("ok", time.Unix(int64(1000+i), 0))
				m.IncWorkEnqueued("job")
				m.IncWorkClaim("job", "poll")
				m.ObserveWorkClaimWait("job", time.Millisecond)
				m.WorkInflightInc("job")
				m.ObserveWorkAttempt("job", "ok", time.Millisecond)
				m.WorkInflightDec("job")
				m.IncWorkEndCommit("job", "ok")
				m.ObserveRunEnd("chat", "ok", time.Second)
				m.ObserveRunFirstOutput("chat", 100*time.Millisecond)
				m.ModelInflightInc("openai", "cloud")
				m.ObserveModelTTFT("openai", "cloud", 100*time.Millisecond)
				m.ObserveModelAttempt("openai", "cloud", "sync", "ok", "", 500*time.Millisecond)
				m.ModelInflightDec("openai", "cloud")
				m.AddModelTokens("openai", 1, 2, 3, 4)
				m.IncTraceSpansExported("ok", 1)
				m.IncTraceSpansDropped(1)
				var scratch bytes.Buffer
				m.WritePrometheus(&scratch)
			}
		}()
	}
	wg.Wait()

	var buf bytes.Buffer
	m.WritePrometheus(&buf)
	out := buf.String()
	for _, want := range []string{
		`mochy_http_requests_total{method="GET",route="/ping",status="200"} 400`,
		`mochy_store_tx_redos_total 400`,
		`mochy_http_inflight_requests{kind="rpc"} 0`,
		`mochy_trace_spans_exported_total{outcome="ok"} 400`,
		`mochy_trace_spans_dropped_total 400`,
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("missing expected concurrent metric %q", want)
		}
	}
}

func TestOwnerTreeCorrelationAndSlot(t *testing.T) {
	t.Parallel()
	var buf bytes.Buffer
	log := slog.New(obs.NewLogHandler(slog.NewJSONHandler(&buf, nil)))

	ctx, slot := obs.WithOwnerSlot(context.Background())
	inner := obs.WithTree(obs.WithOwner(ctx, "u_opaque_1"), "t_tree_9")
	if got := slot.Get(); got != "u_opaque_1" {
		t.Fatalf("slot.Get() = %q, want u_opaque_1", got)
	}
	c := obs.CorrelationOf(inner)
	if c.OwnerID != "u_opaque_1" || c.TreeID != "t_tree_9" {
		t.Fatalf("CorrelationOf = %+v", c)
	}

	// Outer ctx carrying only OwnerSlot resolves backfilled owner_id via
	// CorrelationOf and slog, and keeps the first-recorded identity even if an
	// inner call scopes its child context to another owner.
	if got := obs.CorrelationOf(ctx).OwnerID; got != "u_opaque_1" {
		t.Fatalf("outer CorrelationOf.OwnerID = %q, want u_opaque_1", got)
	}
	nested := obs.WithOwner(inner, "u_opaque_2")
	if got := slot.Get(); got != "u_opaque_1" {
		t.Fatalf("slot.Get() after nested WithOwner = %q, want u_opaque_1", got)
	}
	if got := obs.CorrelationOf(ctx).OwnerID; got != "u_opaque_1" {
		t.Fatalf("outer CorrelationOf.OwnerID after nested = %q, want u_opaque_1", got)
	}
	if got := obs.CorrelationOf(nested).OwnerID; got != "u_opaque_2" {
		t.Fatalf("nested CorrelationOf.OwnerID = %q, want u_opaque_2", got)
	}

	log.InfoContext(ctx, "outer")
	if !strings.Contains(buf.String(), `"owner_id":"u_opaque_1"`) {
		t.Fatalf("missing backfilled owner_id in outer log: %s", buf.String())
	}
	buf.Reset()

	log.InfoContext(inner, "inside")
	if !strings.Contains(buf.String(), `"owner_id":"u_opaque_1"`) || !strings.Contains(buf.String(), `"tree_id":"t_tree_9"`) {
		t.Fatalf("missing owner_id/tree_id in log: %s", buf.String())
	}

	// Explicit attrs are not duplicated.
	buf.Reset()
	log.InfoContext(inner, "dedup", "owner_id", "explicit", "tree_id", "explicit-tree")
	if strings.Count(buf.String(), `"owner_id"`) != 1 || strings.Count(buf.String(), `"tree_id"`) != 1 {
		t.Fatalf("duplicate owner_id/tree_id in log: %s", buf.String())
	}
}

func TestSpanContextUnsampledAndSandboxAndExtensionMetrics(t *testing.T) {
	t.Parallel()
	sc := obs.SpanContext{
		TraceID: "4bf92f3577b34da6a3ce929d0e0e4736",
		SpanID:  "00f067aa0ba902b7",
		Flags:   obs.TraceFlagSampled,
	}
	u := sc.Unsampled()
	if u.Sampled() || u.TraceID != sc.TraceID || u.SpanID != sc.SpanID || !u.Valid() {
		t.Fatalf("Unsampled() = %+v", u)
	}

	var nilMetrics *obs.Metrics
	var nilCounter *obs.CounterVec
	if c := nilMetrics.RegisterCounterVec("ignored", "help", "k"); c != nil {
		t.Fatalf("nil Metrics.RegisterCounterVec = %v, want nil", c)
	}
	nilCounter.Add(1, "v")
	nilCounter.Init("v")
	nilMetrics.InitSandboxOp("docker", "create", "error")
	nilMetrics.ObserveSandboxOp("docker", "create", "ok", time.Second)

	m := obs.NewMetrics(obs.Config{Version: "dev", Form: "cloud", Engine: "pg"})
	m.InitSandboxOp("docker", "create", "error")
	m.ObserveSandboxOp("docker", "create", "ok", 250*time.Millisecond)
	m.ObserveSandboxOp("docker", "wake", "error", 2*time.Second)
	ext := m.RegisterCounterVec("mochy_ext_events_total", "Extension events.", "kind", "outcome")
	ext.Init("webhook", "pending")
	ext.Add(3, "webhook", "ok")
	ext.Add(1, "webhook", "error")

	var buf bytes.Buffer
	m.WritePrometheus(&buf)
	out := buf.String()
	for _, want := range []string{
		`mochy_sandbox_op_duration_seconds_count{provider="docker",op="create",outcome="error"} 0`,
		`mochy_sandbox_op_duration_seconds_count{provider="docker",op="create",outcome="ok"} 1`,
		`mochy_sandbox_op_duration_seconds_count{provider="docker",op="wake",outcome="error"} 1`,
		`# TYPE mochy_ext_events_total counter`,
		`mochy_ext_events_total{kind="webhook",outcome="pending"} 0`,
		`mochy_ext_events_total{kind="webhook",outcome="ok"} 3`,
		`mochy_ext_events_total{kind="webhook",outcome="error"} 1`,
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("missing %q in prometheus output:\n%s", want, out)
		}
	}
}
