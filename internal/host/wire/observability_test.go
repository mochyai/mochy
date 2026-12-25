package wire

import (
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/host/app"
	hostdomain "github.com/mochyai/mochy/internal/host/domain"
	"github.com/mochyai/mochy/internal/obs"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/storetest/matrix"
	"github.com/mochyai/mochy/internal/testkit"
)

func TestObservabilityEndToEnd(t *testing.T) {
	t.Parallel()
	matrix.One(t, Migrations(), func(t *testing.T, db store.DB) {
		ctx := t.Context()
		var onMetricsCalled atomic.Bool
		var onMetricsHandler http.Handler
		asm := New(catalog(nil), nil, &keyStore{}, Options{
			Version: "test-obs",
			OnMetrics: func(h http.Handler) {
				onMetricsHandler = h
				onMetricsCalled.Store(true)
			},
		})
		plan, err := hostdomain.Plan(hostdomain.BinaryServer, hostdomain.RawConfig{
			Form:        hostdomain.FormSingle,
			DSN:         "sqlite:unused",
			BlobDir:     t.TempDir(),
			Listen:      "127.0.0.1:0",
			MetricsAddr: "127.0.0.1:0",
			Timings:     hostdomain.DefaultTimings(),
		})
		if err != nil {
			t.Fatalf("Plan: %v", err)
		}
		var ready atomic.Bool
		getReady := func() app.Readiness {
			if ready.Load() {
				return app.Readiness{
					Ready:      true,
					State:      string(hostdomain.StateServing),
					StoreAlive: true,
				}
			}
			return app.Readiness{
				State:      string(hostdomain.StateDraining),
				StoreAlive: true,
			}
		}
		rt, err := asm.Assemble(ctx, plan, db, getReady)
		if err != nil {
			t.Fatalf("Assemble: %v", err)
		}
		if !onMetricsCalled.Load() || onMetricsHandler == nil {
			t.Fatal("OnMetrics callback was not invoked with a metrics handler")
		}
		if err := rt.Start(ctx); err != nil {
			t.Fatalf("Start: %v", err)
		}
		t.Cleanup(func() { stop(t, rt) })
		ready.Store(true)

		wireRT, ok := rt.(*Runtime)
		if !ok {
			t.Fatalf("runtime type = %T, want *Runtime", rt)
		}
		metricsAddr := wireRT.MetricsAddr()
		if metricsAddr == "" {
			t.Fatal("MetricsAddr is empty after Start")
		}

		// 1. GET /readyz returns a valid W3C traceparent header.
		readyResp, err := testClient.Get("http://" + rt.Addr() + "/readyz")
		if err != nil {
			t.Fatalf("GET /readyz: %v", err)
		}
		readyResp.Body.Close()
		if readyResp.StatusCode != http.StatusOK {
			t.Fatalf("GET /readyz status = %d, want 200", readyResp.StatusCode)
		}
		if _, ok := obs.ParseTraceParent(readyResp.Header.Get("traceparent")); !ok {
			t.Fatalf("GET /readyz invalid traceparent header: %q", readyResp.Header.Get("traceparent"))
		}

		// 2. Authenticated REST API propagates client trace_id and mints a server span_id.
		const (
			clientTraceID = "4bf92f3577b34da6a3ce929d0e0e4736"
			clientSpanID  = "00f067aa0ba902b7"
		)
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+rt.Addr()+"/api/runs/active", nil)
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Authorization", "Bearer "+testToken)
		req.Header.Set("traceparent", "00-"+clientTraceID+"-"+clientSpanID+"-01")
		apiResp, err := testClient.Do(req)
		if err != nil {
			t.Fatalf("GET /api/runs/active: %v", err)
		}
		apiResp.Body.Close()
		if apiResp.StatusCode != http.StatusOK {
			t.Fatalf("GET /api/runs/active status = %d, want 200", apiResp.StatusCode)
		}
		gotSC, ok := obs.ParseTraceParent(apiResp.Header.Get("traceparent"))
		if !ok || gotSC.TraceID != clientTraceID || gotSC.SpanID == clientSpanID {
			t.Fatalf("traceparent = %q, want trace_id=%s with fresh span_id", apiResp.Header.Get("traceparent"), clientTraceID)
		}

		// 2b. Parameterized native route resolves to its bounded pattern rather than leaking IDs.
		modelsReq, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+rt.Addr()+"/api/models", nil)
		if err != nil {
			t.Fatal(err)
		}
		modelsReq.Header.Set("Authorization", "Bearer "+testToken)
		modelsResp, err := testClient.Do(modelsReq)
		if err != nil {
			t.Fatalf("GET /api/models: %v", err)
		}
		modelsResp.Body.Close()
		if modelsResp.StatusCode != http.StatusOK {
			t.Fatalf("GET /api/models status = %d, want 200", modelsResp.StatusCode)
		}

		// 3. Main listener MUST NOT expose Prometheus metrics.
		mainMetricsResp, err := testClient.Get("http://" + rt.Addr() + "/metrics")
		if err != nil {
			t.Fatalf("GET main /metrics: %v", err)
		}
		mainMetricsBody, err := io.ReadAll(mainMetricsResp.Body)
		mainMetricsResp.Body.Close()
		if err != nil {
			t.Fatal(err)
		}
		if mainMetricsResp.StatusCode == http.StatusOK || strings.Contains(string(mainMetricsBody), "mochy_build_info") {
			t.Fatalf("main listener exposed /metrics: status=%d body=%q", mainMetricsResp.StatusCode, string(mainMetricsBody))
		}

		// 4. Dedicated metrics listener MUST NOT expose pprof and rejects POST /metrics with 405.
		pprofResp, err := testClient.Get("http://" + metricsAddr + "/debug/pprof/")
		if err != nil {
			t.Fatalf("GET metrics /debug/pprof/: %v", err)
		}
		pprofResp.Body.Close()
		if pprofResp.StatusCode != http.StatusNotFound {
			t.Fatalf("metrics listener /debug/pprof/ status = %d, want 404", pprofResp.StatusCode)
		}

		postResp, err := testClient.Post("http://"+metricsAddr+"/metrics", "text/plain", nil)
		if err != nil {
			t.Fatalf("POST /metrics: %v", err)
		}
		postResp.Body.Close()
		if postResp.StatusCode != http.StatusMethodNotAllowed {
			t.Fatalf("POST /metrics status = %d, want 405", postResp.StatusCode)
		}

		// 5. Dedicated metrics listener serves Prometheus 0.0.4 exposition with all expected families.
		var scrapeBody string
		var scrapeCT string
		testkit.Eventually(t, "work attempt metric recorded after startup purges", 10*time.Second, func() bool {
			resp, err := testClient.Get("http://" + metricsAddr + "/metrics")
			if err != nil {
				return false
			}
			body, rerr := io.ReadAll(resp.Body)
			resp.Body.Close()
			if rerr != nil || resp.StatusCode != http.StatusOK {
				return false
			}
			scrapeCT = resp.Header.Get("Content-Type")
			scrapeBody = string(body)
			return strings.Contains(scrapeBody, "mochy_work_attempts_total")
		})
		if !strings.HasPrefix(scrapeCT, "text/plain; version=0.0.4") {
			t.Fatalf("Content-Type = %q, want text/plain; version=0.0.4*", scrapeCT)
		}
		wantMetrics := []string{
			`mochy_build_info{version="test-obs",form="single",engine="sqlite"} 1`,
			"mochy_process_ready 1",
			"mochy_store_alive 1",
			`mochy_http_requests_total{method="GET",route="/api/models",status="200"} 1`,
			"mochy_http_requests_total",
			"mochy_store_ops_total",
			"mochy_store_pool_connections",
			"mochy_work_attempts_total",
			"mochy_machine_connected_daemons 0",
			"mochy_runtime_goroutines",
			"mochy_runtime_memory_heap_alloc_bytes",
			"mochy_runtime_gc_cycles_total",
		}
		for _, want := range wantMetrics {
			if !strings.Contains(scrapeBody, want) {
				t.Errorf("/metrics missing %q\nfull output:\n%s", want, scrapeBody)
			}
		}

		// 6. OnMetrics handler serves the same registry.
		rec := httptest.NewRecorder()
		onMetricsHandler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/metrics", nil))
		if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "mochy_build_info") {
			t.Fatalf("OnMetrics handler status=%d missing mochy_build_info", rec.Code)
		}

		// 7. Drain and Close shut down the metrics listener cleanly too.
		stop(t, rt)
		if c, err := net.DialTimeout("tcp", metricsAddr, time.Second); err == nil {
			c.Close()
			t.Fatal("metrics listener still accepts after Close")
		}
	})
}
