package wire

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/obs"
	"github.com/mochyai/mochy/internal/obs/otlp"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/storetest/matrix"
	"github.com/mochyai/mochy/internal/testkit"
	"github.com/mochyai/mochy/internal/testkit/fakeoai"
)

type otlpPayload struct {
	ResourceSpans []struct {
		Resource struct {
			Attributes []otlpKV `json:"attributes"`
		} `json:"resource"`
		ScopeSpans []struct {
			Spans []otlpExportedSpan `json:"spans"`
		} `json:"scopeSpans"`
	} `json:"resourceSpans"`
}

type otlpKV struct {
	Key   string `json:"key"`
	Value struct {
		StringValue *string `json:"stringValue"`
		IntValue    *string `json:"intValue"`
		BoolValue   *bool   `json:"boolValue"`
	} `json:"value"`
}

type otlpExportedSpan struct {
	TraceID      string   `json:"traceId"`
	SpanID       string   `json:"spanId"`
	ParentSpanID string   `json:"parentSpanId"`
	Name         string   `json:"name"`
	Kind         int      `json:"kind"`
	Attributes   []otlpKV `json:"attributes"`
}

func otlpStringAttr(attrs []otlpKV, key string) (string, bool) {
	for _, kv := range attrs {
		if kv.Key == key && kv.Value.StringValue != nil {
			return *kv.Value.StringValue, true
		}
	}
	return "", false
}

func TestTraceWaterfallAndOTLPExportEndToEnd(t *testing.T) {
	t.Parallel()
	matrix.One(t, Migrations(), func(t *testing.T, db store.DB) {
		var (
			mu       sync.Mutex
			payloads []otlpPayload
			badReqs  []string
		)
		collector := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method != http.MethodPost || r.URL.Path != "/v1/traces" {
				mu.Lock()
				badReqs = append(badReqs, r.Method+" "+r.URL.Path)
				mu.Unlock()
				w.WriteHeader(http.StatusNotFound)
				return
			}
			if r.Header.Get("X-OTLP-Test") != "secret-ok" {
				mu.Lock()
				badReqs = append(badReqs, "missing custom header")
				mu.Unlock()
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			body, err := io.ReadAll(r.Body)
			if err != nil {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			var p otlpPayload
			if err := json.Unmarshal(body, &p); err != nil {
				mu.Lock()
				badReqs = append(badReqs, "invalid json: "+err.Error())
				mu.Unlock()
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			mu.Lock()
			payloads = append(payloads, p)
			mu.Unlock()
			w.WriteHeader(http.StatusOK)
		}))
		t.Cleanup(collector.Close)

		up := fakeoai.New(t, fakeoai.Text("traced reply"))
		var metricsHandler http.Handler
		p := newWireProcWith(t, db, Options{
			Version: "test-trace-e2e",
			OnMetrics: func(h http.Handler) {
				metricsHandler = h
			},
			OTLP: &otlp.Config{
				Endpoint:      collector.URL + "/v1/traces",
				Headers:       map[string]string{"X-OTLP-Test": "secret-ok"},
				ServiceName:   "mochy-trace-e2e",
				FlushInterval: 10 * time.Second, // force graceful-shutdown drain to flush buffered spans
			},
		})
		p.start()
		p.configure(up)

		// Probes return 200, echo W3C traceparent without X-Request-Id, and export zero spans.
		const (
			readyzTraceID = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
			livezTraceID  = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
			probeSpanID   = "1111111111111111"
		)
		for _, tc := range []struct {
			path    string
			traceID string
		}{
			{"/readyz", readyzTraceID},
			{"/livez", livezTraceID},
		} {
			req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, p.srv.URL+tc.path, nil)
			if err != nil {
				t.Fatal(err)
			}
			req.Header.Set("traceparent", "00-"+tc.traceID+"-"+probeSpanID+"-01")
			resp, err := testClient.Do(req)
			if err != nil {
				t.Fatalf("GET %s: %v", tc.path, err)
			}
			_, _ = io.Copy(io.Discard, resp.Body)
			resp.Body.Close()
			if resp.StatusCode != http.StatusOK {
				t.Fatalf("GET %s status = %d, want 200", tc.path, resp.StatusCode)
			}
			if got := resp.Header.Get("X-Request-Id"); got != "" {
				t.Fatalf("GET %s returned unexpected X-Request-Id = %q", tc.path, got)
			}
			sc, ok := obs.ParseTraceParent(resp.Header.Get("traceparent"))
			if !ok || sc.TraceID != tc.traceID || sc.SpanID == probeSpanID {
				t.Fatalf("GET %s traceparent = %q, want trace_id=%s with fresh span_id", tc.path, resp.Header.Get("traceparent"), tc.traceID)
			}
		}

		// Trigger a real async run.attempt + model call with an incoming W3C traceparent.
		const (
			clientTraceID = "4bf92f3577b34da6a3ce929d0e0e4736"
			clientSpanID  = "00f067aa0ba902b7"
		)
		admitReq := p.request(http.MethodPost, "/api/trees", map[string]any{
			"key":     "run-trace-1",
			"message": map[string]any{"content": "hello traced world"},
			"agent":   map[string]any{"preset_id": p.agent},
		})
		admitReq.Header.Set("traceparent", "00-"+clientTraceID+"-"+clientSpanID+"-01")
		admitResp, err := testClient.Do(admitReq)
		if err != nil {
			t.Fatalf("POST /api/trees: %v", err)
		}
		admitBody, _ := io.ReadAll(admitResp.Body)
		admitResp.Body.Close()
		if admitResp.StatusCode != http.StatusAccepted {
			t.Fatalf("POST /api/trees = %d %s, want 202", admitResp.StatusCode, admitBody)
		}
		if got := admitResp.Header.Get("X-Request-Id"); got != "" {
			t.Fatalf("POST /api/trees returned unexpected X-Request-Id = %q", got)
		}
		serverSC, ok := obs.ParseTraceParent(admitResp.Header.Get("traceparent"))
		if !ok || serverSC.TraceID != clientTraceID || serverSC.SpanID == clientSpanID {
			t.Fatalf("POST /api/trees traceparent = %q, want trace_id=%s with fresh span_id", admitResp.Header.Get("traceparent"), clientTraceID)
		}
		var adm struct {
			Run    string `json:"run"`
			Branch string `json:"branch"`
		}
		if err := json.Unmarshal(admitBody, &adm); err != nil {
			t.Fatalf("decode /api/trees: %v %s", err, admitBody)
		}
		if end := readNativeTerminalType(t, p, adm.Branch, adm.Run, testClient); end != "RUN_FINISHED" {
			t.Fatalf("run stream ended with %s, want RUN_FINISHED", end)
		}

		// Upstream LLM calls must never leak Mochy's internal traceparent header.
		upReqs := up.Requests()
		if len(upReqs) == 0 {
			t.Fatal("fake upstream received zero model requests")
		}
		for i, r := range upReqs {
			if tp := r.Header.Get("traceparent"); tp != "" {
				t.Fatalf("upstream request %d leaked traceparent = %q", i, tp)
			}
		}

		// While the runtime is still active, the work scheduler must report running=1.
		if metricsHandler == nil {
			t.Fatal("OnMetrics handler was not captured")
		}
		testkit.Eventually(t, "work scheduler running gauge", 5*time.Second, func() bool {
			rec := httptest.NewRecorder()
			metricsHandler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/metrics", nil))
			if rec.Code != http.StatusOK {
				return false
			}
			v, ok := lookupMetricSample(rec.Body.String(), "mochy_work_scheduler_running")
			return ok && v == 1
		})

		// Wait for httptest HTTP handlers to return (ending the SERVER span),
		// then drain workers and close runtime so exp.Close() flushes all spans.
		p.srv.Close()
		stop(t, p.rt)

		mu.Lock()
		gotBad := append([]string(nil), badReqs...)
		gotPayloads := append([]otlpPayload(nil), payloads...)
		mu.Unlock()

		if len(gotBad) > 0 {
			t.Fatalf("fake OTLP collector rejected requests: %v", gotBad)
		}
		if len(gotPayloads) == 0 {
			t.Fatal("fake OTLP collector received zero payloads after graceful shutdown")
		}

		wantInstanceID := db.Process().Holder()
		if wantInstanceID == "" {
			t.Fatal("db.Process().Holder() is empty")
		}
		var (
			sawResource bool
			allSpans    []otlpExportedSpan
		)
		for _, pl := range gotPayloads {
			for _, rs := range pl.ResourceSpans {
				svc, _ := otlpStringAttr(rs.Resource.Attributes, "service.name")
				ver, _ := otlpStringAttr(rs.Resource.Attributes, "service.version")
				inst, _ := otlpStringAttr(rs.Resource.Attributes, "service.instance.id")
				form, _ := otlpStringAttr(rs.Resource.Attributes, "mochy.form")
				engine, _ := otlpStringAttr(rs.Resource.Attributes, "mochy.engine")
				if svc == "mochy-trace-e2e" && ver == "test-trace-e2e" && inst == wantInstanceID && form == "single" && engine == "sqlite" {
					sawResource = true
				}
				for _, ss := range rs.ScopeSpans {
					allSpans = append(allSpans, ss.Spans...)
				}
			}
		}
		if !sawResource {
			t.Fatalf("OTLP resourceSpans missing expected service.name/service.version/service.instance.id(%q)/mochy.form/mochy.engine attributes", wantInstanceID)
		}

		// Assert zero probe spans exported.
		for _, sp := range allSpans {
			route, _ := otlpStringAttr(sp.Attributes, "http.route")
			if sp.TraceID == readyzTraceID || sp.TraceID == livezTraceID || route == "/readyz" || route == "/livez" {
				t.Fatalf("probe span unexpectedly exported: %+v", sp)
			}
		}

		// Collect spans belonging to the traced chat request.
		byID := make(map[string]otlpExportedSpan)
		var (
			serverSpan   *otlpExportedSpan
			consumerSpan *otlpExportedSpan
			driveSpan    *otlpExportedSpan
			clientSpan   *otlpExportedSpan
			storeSpans   int
		)
		for i := range allSpans {
			sp := &allSpans[i]
			if sp.TraceID != clientTraceID {
				continue
			}
			byID[sp.SpanID] = *sp
			switch {
			case sp.Kind == int(obs.SpanKindServer) && sp.SpanID == serverSC.SpanID:
				serverSpan = sp
			case sp.Kind == int(obs.SpanKindConsumer) && sp.Name == "work.attempt run.attempt":
				consumerSpan = sp
			case sp.Name == "run.drive":
				driveSpan = sp
			case sp.Kind == int(obs.SpanKindClient) && strings.HasPrefix(sp.Name, "model.attempt "):
				clientSpan = sp
			case sp.Name == "store.tx" || sp.Name == "store.read":
				storeSpans++
			}
		}

		if serverSpan == nil {
			t.Fatalf("missing SERVER span %s under trace %s", serverSC.SpanID, clientTraceID)
		}
		if serverSpan.ParentSpanID != clientSpanID {
			t.Fatalf("SERVER span parentSpanId = %q, want %q", serverSpan.ParentSpanID, clientSpanID)
		}
		if consumerSpan == nil {
			t.Fatalf("missing CONSUMER 'work.attempt run.attempt' span under trace %s", clientTraceID)
		}
		if !isDescendant(byID, consumerSpan.SpanID, serverSpan.SpanID) {
			t.Fatalf("CONSUMER span %s (parent %s) is not a descendant of SERVER span %s", consumerSpan.SpanID, consumerSpan.ParentSpanID, serverSpan.SpanID)
		}
		if driveSpan == nil {
			t.Fatalf("missing 'run.drive' span under trace %s", clientTraceID)
		}
		if driveSpan.ParentSpanID != consumerSpan.SpanID {
			t.Fatalf("run.drive parentSpanId = %q, want CONSUMER span %q", driveSpan.ParentSpanID, consumerSpan.SpanID)
		}
		if clientSpan == nil {
			t.Fatalf("missing CLIENT 'model.attempt ...' span under trace %s", clientTraceID)
		}
		if clientSpan.ParentSpanID != driveSpan.SpanID {
			t.Fatalf("model.attempt parentSpanId = %q, want run.drive span %q", clientSpan.ParentSpanID, driveSpan.SpanID)
		}
		if storeSpans == 0 {
			t.Fatalf("expected at least one store.tx or store.read span under trace %s", clientTraceID)
		}

		// Verify /metrics reports exported spans, run delivery, and work queue/claim counts.
		rec := httptest.NewRecorder()
		metricsHandler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/metrics", nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("/metrics status = %d, want 200", rec.Code)
		}
		body := rec.Body.String()
		exported := parseMetricSample(t, body, `mochy_trace_spans_exported_total{outcome="ok"}`)
		if exported <= 0 {
			t.Fatalf("mochy_trace_spans_exported_total{outcome=\"ok\"} = %v, want > 0\nmetrics:\n%s", exported, body)
		}
		if got := parseMetricSample(t, body, `mochy_runs_total{kind="user",outcome="completed"}`); got != 1 {
			t.Fatalf("mochy_runs_total{kind=\"user\",outcome=\"completed\"} = %v, want 1\nmetrics:\n%s", got, body)
		}
		if got := parseMetricSample(t, body, `mochy_run_first_output_seconds_count{kind="user"}`); got != 1 {
			t.Fatalf("mochy_run_first_output_seconds_count{kind=\"user\"} = %v, want 1\nmetrics:\n%s", got, body)
		}
		if got := parseMetricSample(t, body, `mochy_work_enqueued_total{kind="run.attempt"}`); got != 1 {
			t.Fatalf("mochy_work_enqueued_total{kind=\"run.attempt\"} = %v, want 1\nmetrics:\n%s", got, body)
		}
		localClaims, _ := lookupMetricSample(body, `mochy_work_claims_total{kind="run.attempt",mode="local"}`)
		schedClaims, _ := lookupMetricSample(body, `mochy_work_claims_total{kind="run.attempt",mode="scheduled"}`)
		if localClaims+schedClaims < 1 {
			t.Fatalf("mochy_work_claims_total for run.attempt (local=%v, scheduled=%v) < 1\nmetrics:\n%s", localClaims, schedClaims, body)
		}
	})
}

func isDescendant(byID map[string]otlpExportedSpan, spanID, ancestorID string) bool {
	cur := spanID
	for range len(byID) + 1 {
		sp, ok := byID[cur]
		if !ok || sp.ParentSpanID == "" {
			return false
		}
		if sp.ParentSpanID == ancestorID {
			return true
		}
		cur = sp.ParentSpanID
	}
	return false
}

func lookupMetricSample(body, name string) (float64, bool) {
	for line := range strings.SplitSeq(body, "\n") {
		if strings.HasPrefix(line, name+" ") {
			valStr := strings.TrimSpace(strings.TrimPrefix(line, name+" "))
			v, err := strconv.ParseFloat(valStr, 64)
			if err == nil {
				return v, true
			}
		}
	}
	return 0, false
}

func parseMetricSample(t *testing.T, body, name string) float64 {
	t.Helper()
	if v, ok := lookupMetricSample(body, name); ok {
		return v
	}
	t.Fatalf("metric %s not found in /metrics output:\n%s", name, body)
	return 0
}
