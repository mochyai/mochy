package httpapi

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/mochyai/mochy/internal/host/app"
	"github.com/mochyai/mochy/internal/host/domain"
	"github.com/mochyai/mochy/internal/httpkit"
	"github.com/mochyai/mochy/internal/obs"
	"github.com/mochyai/mochy/internal/testkit/logicalclock"
)

func newTestLogger(level slog.Level) (*slog.Logger, *bytes.Buffer) {
	var buf bytes.Buffer
	h := obs.NewLogHandler(slog.NewJSONHandler(&buf, &slog.HandlerOptions{Level: level}))
	return slog.New(h), &buf
}

func scrapeMetrics(m *obs.Metrics) string {
	var buf bytes.Buffer
	m.WritePrometheus(&buf)
	return buf.String()
}

func TestObserveTraceParentAndServerSpans(t *testing.T) {
	const (
		clientTraceID = "4bf92f3577b34da6a3ce929d0e0e4736"
		clientSpanID  = "00f067aa0ba902b7"
	)
	clk := logicalclock.New(time.Date(2026, 12, 20, 10, 0, 0, 0, time.UTC))
	logger, logs := newTestLogger(slog.LevelDebug)
	var exported []obs.SpanData
	tracer := obs.NewTracer(obs.TracerConfig{
		Now:    clk.Now,
		Export: func(d obs.SpanData) { exported = append(exported, d) },
	})

	var seenSC obs.SpanContext
	ready := true
	rest := http.NewServeMux()
	rest.HandleFunc("GET /ping", func(w http.ResponseWriter, r *http.Request) {
		seenSC = obs.SpanContextOf(r.Context())
		w.WriteHeader(http.StatusOK)
	})
	h := New(Config{
		Ready:      func() app.Readiness { return app.Readiness{Ready: ready} },
		Caps:       func() domain.Capabilities { return domain.Capabilities{} },
		Identity:   provider{},
		Rest:       tag("rest"),
		Stream:     tag("stream"),
		NativeRest: rest,
		Tracer:     tracer,
		Clock:      clk,
		Log:        logger,
	})

	// Valid incoming traceparent preserves trace_id, sets parent span, mints server span_id, and logs both.
	req := httptest.NewRequest(http.MethodGet, "/api/ping", nil)
	req.Header.Set("traceparent", "00-"+clientTraceID+"-"+clientSpanID+"-01")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	respSC, ok := obs.ParseTraceParent(rec.Header().Get("traceparent"))
	if !ok {
		t.Fatalf("invalid response traceparent = %q", rec.Header().Get("traceparent"))
	}
	if respSC.TraceID != clientTraceID || respSC.SpanID == clientSpanID || respSC.SpanID != seenSC.SpanID {
		t.Fatalf("response traceparent = %+v, seenInCtx = %+v", respSC, seenSC)
	}
	if !strings.Contains(logs.String(), `"trace_id":"`+clientTraceID+`"`) || !strings.Contains(logs.String(), `"span_id":"`+seenSC.SpanID+`"`) {
		t.Fatalf("logs missing trace_id/span_id: %s", logs.String())
	}
	if len(exported) != 1 || exported[0].ParentSpanID != clientSpanID || exported[0].Name != "GET /api/ping" || exported[0].Kind != obs.SpanKindServer {
		t.Fatalf("unexpected exported span: %+v", exported)
	}
	exported = nil

	// Invalid incoming traceparent starts a fresh valid trace.
	req2 := httptest.NewRequest(http.MethodGet, "/api/ping", nil)
	req2.Header.Set("traceparent", "bad-header-value")
	rec2 := httptest.NewRecorder()
	h.ServeHTTP(rec2, req2)
	respSC2, ok := obs.ParseTraceParent(rec2.Header().Get("traceparent"))
	if !ok || respSC2.TraceID == clientTraceID || respSC2.SpanID != seenSC.SpanID {
		t.Fatalf("sanitized traceparent = %q (ctx=%+v)", rec2.Header().Get("traceparent"), seenSC)
	}
	if len(exported) != 1 || exported[0].ParentSpanID != "" {
		t.Fatalf("expected root span on invalid traceparent: %+v", exported)
	}
	exported = nil

	// Missing traceparent starts a fresh trace distinct from the previous one.
	req3 := httptest.NewRequest(http.MethodGet, "/api/ping", nil)
	rec3 := httptest.NewRecorder()
	h.ServeHTTP(rec3, req3)
	respSC3, ok := obs.ParseTraceParent(rec3.Header().Get("traceparent"))
	if !ok || respSC3.TraceID == respSC2.TraceID || respSC3.SpanID != seenSC.SpanID {
		t.Fatalf("generated traceparent = %q (ctx=%+v)", rec3.Header().Get("traceparent"), seenSC)
	}
	exported = nil

	// Unsampled incoming traceparent propagates unsampled flag and suppresses export.
	req4 := httptest.NewRequest(http.MethodGet, "/api/ping", nil)
	req4.Header.Set("traceparent", "00-"+clientTraceID+"-"+clientSpanID+"-00")
	rec4 := httptest.NewRecorder()
	h.ServeHTTP(rec4, req4)
	respSC4, ok := obs.ParseTraceParent(rec4.Header().Get("traceparent"))
	if !ok || respSC4.TraceID != clientTraceID || respSC4.Sampled() {
		t.Fatalf("unsampled response traceparent = %q", rec4.Header().Get("traceparent"))
	}
	if len(exported) != 0 {
		t.Fatalf("unsampled request exported spans: %+v", exported)
	}

	// Healthy /livez and /readyz drop their spans; unhealthy /readyz (503) exports an error span.
	h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/livez", nil))
	h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/readyz", nil))
	if len(exported) != 0 {
		t.Fatalf("healthy probes exported spans: %+v", exported)
	}
	ready = false
	h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/readyz", nil))
	if len(exported) != 1 || exported[0].Name != "GET /readyz" || !exported[0].Err {
		t.Fatalf("unhealthy /readyz span = %+v, want error span", exported)
	}
}

func TestObserveBoundedRoutesAndStreamClassification(t *testing.T) {
	clk := logicalclock.New(time.Date(2026, 12, 20, 10, 0, 0, 0, time.UTC))
	metrics := obs.NewMetrics(obs.Config{Now: clk.Now})
	logger, _ := newTestLogger(slog.LevelInfo)

	public := http.NewServeMux()
	public.HandleFunc("POST /hooks/{name}", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	})
	public.Handle("POST /runs/run-1111/stop", text("shadow"))
	public.Handle("GET /branches/br-9999/events", text("shadow"))
	nativeRest := http.NewServeMux()
	nativeRest.HandleFunc("POST /runs/{id}/stop", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	})
	nativeStream := http.NewServeMux()
	nativeStream.HandleFunc("GET /branches/{id}/events", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	})

	h := New(Config{
		Ready:        func() app.Readiness { return app.Readiness{Ready: true} },
		Caps:         func() domain.Capabilities { return domain.Capabilities{} },
		Identity:     provider{routes: text("auth")},
		Rest:         tag("rest"),
		Stream:       tag("stream"),
		Blob:         text("blob"),
		Signed:       text("signed"),
		Daemon:       text("machine"),
		Public:       public,
		NativeRest:   nativeRest,
		NativeStream: nativeStream,
		Metrics:      metrics,
		Clock:        clk,
		Log:          logger,
	})

	requests := []struct {
		method, target string
		upgradeWS      bool
	}{
		{http.MethodGet, "/livez", false},
		{http.MethodGet, "/readyz", false},
		{http.MethodGet, "/capabilities", false},
		{http.MethodGet, "/api/health", false},
		{http.MethodGet, "/api/blob/some-uuid/file.png", false},
		{http.MethodGet, "/api/signed/token-abc", false},
		{http.MethodGet, "/api/auth/callback?code=xyz", false},
		{http.MethodPost, "/api/hooks/opaque-example", false},
		{http.MethodOptions, "/api/hooks/opaque-example", false},
		{http.MethodPost, "/api/runs/run-1111/stop", false},
		{http.MethodPost, "/api/runs/run-2222/stop", false},
		{http.MethodGet, "/api/branches/br-9999/events", false},
		{http.MethodGet, "/api/machine/ws", true},
		{http.MethodPost, "/api/machine/pair", false},
		// Random 404s must all collapse to "unmatched".
		{http.MethodGet, "/api/random-404-aaaa", false},
		{http.MethodGet, "/api/random-404-bbbb", false},
		{http.MethodGet, "/not-found-cccc", false},
		{http.MethodGet, "/not-found-dddd", false},
	}

	for _, r := range requests {
		req := httptest.NewRequest(r.method, r.target, nil)
		if r.upgradeWS {
			req.Header.Set("Upgrade", "websocket")
		}
		h.ServeHTTP(httptest.NewRecorder(), req)
	}

	out := scrapeMetrics(metrics)
	wantLines := []string{
		`mochy_http_requests_total{method="GET",route="/livez",status="200"} 1`,
		`mochy_http_requests_total{method="GET",route="/readyz",status="200"} 1`,
		`mochy_http_requests_total{method="GET",route="/capabilities",status="200"} 1`,
		`mochy_http_requests_total{method="GET",route="/api/health",status="200"} 1`,
		`mochy_http_requests_total{method="GET",route="/api/blob",status="200"} 1`,
		`mochy_http_requests_total{method="GET",route="/api/signed",status="200"} 1`,
		`mochy_http_requests_total{method="GET",route="/api/auth",status="200"} 1`,
		`mochy_http_requests_total{method="POST",route="/api/hooks/{name}",status="500"} 1`,
		`mochy_http_requests_total{method="OPTIONS",route="/api/hooks/{name}",status="204"} 1`,
		`mochy_http_requests_total{method="POST",route="/api/runs/{id}/stop",status="204"} 2`,
		`mochy_http_requests_total{method="GET",route="/api/branches/{id}/events",status="200"} 1`,
		`mochy_http_requests_total{method="GET",route="/api/machine",status="200"} 1`,
		`mochy_http_requests_total{method="POST",route="/api/machine",status="200"} 1`,
		`mochy_http_requests_total{method="GET",route="unmatched",status="404"} 4`,
		`mochy_http_inflight_requests{kind="rest"} 0`,
		`mochy_http_inflight_requests{kind="stream"} 0`,
	}
	for _, want := range wantLines {
		if !strings.Contains(out, want) {
			t.Errorf("metrics missing %q\nfull output:\n%s", want, out)
		}
	}

	// None of the raw UUIDs or random 404 paths may appear anywhere in metrics.
	for _, forbidden := range []string{"opaque-example", "run-1111", "run-2222", "br-9999", "aaaa", "bbbb", "cccc", "dddd", "token-abc"} {
		if strings.Contains(out, forbidden) {
			t.Errorf("metrics leaked raw path segment %q:\n%s", forbidden, out)
		}
	}

	// Stream routes must NOT record into non-streaming duration histogram.
	for _, streamRoute := range []string{`route="/api/branches/{id}/events"`} {
		for _, line := range strings.Split(out, "\n") {
			if strings.HasPrefix(line, "mochy_http_request_duration_seconds") && strings.Contains(line, streamRoute) {
				t.Errorf("stream route recorded in non-stream duration histogram: %s", line)
			}
		}
	}

	// Frontend GET/HEAD collapses to "/frontend", while non-GET is "unmatched".
	metricsFE := obs.NewMetrics(obs.Config{Now: clk.Now})
	loggerFE, logsFE := newTestLogger(slog.LevelDebug)
	var exportedFE []obs.SpanData
	tracerFE := obs.NewTracer(obs.TracerConfig{
		Now:    clk.Now,
		Export: func(d obs.SpanData) { exportedFE = append(exportedFE, d) },
	})
	hFE := New(Config{
		Ready:    func() app.Readiness { return app.Readiness{Ready: true} },
		Caps:     func() domain.Capabilities { return domain.Capabilities{} },
		Identity: provider{},
		Rest:     tag("rest"),
		Stream:   tag("stream"),
		Frontend: fstest.MapFS{"index.html": {Data: []byte("<html></html>")}},
		Metrics:  metricsFE,
		Tracer:   tracerFE,
		Clock:    clk,
		Log:      loggerFE,
	})
	hFE.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/chat/session-uuid-1", nil))
	hFE.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodHead, "/settings/profile", nil))
	hFE.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodPost, "/chat/session-uuid-1", nil))
	exportedFE = nil
	logsFE.Reset()
	// Untrusted custom HTTP methods must collapse to "OTHER" across metrics,
	// spans, and logs so clients cannot create unbounded series or noisy labels.
	hFE.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest("ARBITRARY_UUID_METHOD", "/api/health", nil))
	hFE.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest("PROPFIND", "/no-such-route", nil))
	feOut := scrapeMetrics(metricsFE)
	for _, want := range []string{
		`mochy_http_requests_total{method="GET",route="/frontend",status="200"} 1`,
		`mochy_http_requests_total{method="HEAD",route="/frontend",status="200"} 1`,
		`mochy_http_requests_total{method="POST",route="unmatched",status="404"} 1`,
		`mochy_http_requests_total{method="OTHER",route="/api/health",status="405"} 1`,
		`mochy_http_requests_total{method="OTHER",route="unmatched",status="404"} 1`,
		`mochy_http_request_duration_seconds_count{method="OTHER",route="/api/health"} 1`,
	} {
		if !strings.Contains(feOut, want) {
			t.Errorf("frontend metrics missing %q:\n%s", want, feOut)
		}
	}
	for _, forbidden := range []string{"ARBITRARY_UUID_METHOD", "PROPFIND"} {
		if strings.Contains(feOut, forbidden) {
			t.Errorf("metrics leaked raw untrusted HTTP method %q:\n%s", forbidden, feOut)
		}
		if strings.Contains(logsFE.String(), forbidden) {
			t.Errorf("logs leaked raw untrusted HTTP method %q:\n%s", forbidden, logsFE.String())
		}
	}
	if !strings.Contains(logsFE.String(), `"method":"OTHER"`) {
		t.Errorf("logs missing normalized method OTHER:\n%s", logsFE.String())
	}
	if len(exportedFE) != 2 || exportedFE[0].Name != "OTHER /api/health" || exportedFE[1].Name != "OTHER unmatched" {
		t.Fatalf("unexpected untrusted-method spans: %+v", exportedFE)
	}
	for _, sp := range exportedFE {
		assertSpanStringAttr(t, sp, "http.method", "OTHER")
	}
}

func TestObserveHealthUsesInjectedClock(t *testing.T) {
	fixed := time.Date(2026, 12, 20, 12, 34, 56, 0, time.UTC)
	clk := logicalclock.New(fixed)
	h := New(Config{
		Ready:    func() app.Readiness { return app.Readiness{Ready: true} },
		Caps:     func() domain.Capabilities { return domain.Capabilities{} },
		Identity: provider{},
		Rest:     tag("rest"),
		Stream:   tag("stream"),
		Clock:    clk,
		Version:  "v-test",
	})
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/health", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	var body health
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if body.Timestamp != fixed.Unix() || body.Version != "v-test" {
		t.Fatalf("health = %+v, want timestamp %d version v-test", body, fixed.Unix())
	}
}

func assertSpanStringAttr(t *testing.T, sp obs.SpanData, key, want string) {
	t.Helper()
	for _, a := range sp.Attrs {
		if a.Key == key && a.Kind == obs.AttrString && a.Str == want {
			return
		}
	}
	t.Fatalf("span %q missing string attr %s=%q (attrs=%+v)", sp.Name, key, want, sp.Attrs)
}

func assertSpanIntAttr(t *testing.T, sp obs.SpanData, key string, want int64) {
	t.Helper()
	for _, a := range sp.Attrs {
		if a.Key == key && a.Kind == obs.AttrInt && a.Int == want {
			return
		}
	}
	t.Fatalf("span %q missing int attr %s=%d (attrs=%+v)", sp.Name, key, want, sp.Attrs)
}

func assertSpanBoolAttr(t *testing.T, sp obs.SpanData, key string, want bool) {
	t.Helper()
	for _, a := range sp.Attrs {
		if a.Key == key && a.Kind == obs.AttrBool && a.Bool == want {
			return
		}
	}
	t.Fatalf("span %q missing bool attr %s=%v (attrs=%+v)", sp.Name, key, want, sp.Attrs)
}

func TestObservePanicRecoveryAndErrAbortHandlerPassthrough(t *testing.T) {
	clk := logicalclock.New(time.Date(2026, 12, 20, 10, 0, 0, 0, time.UTC))
	metrics := obs.NewMetrics(obs.Config{Now: clk.Now})
	logger, logs := newTestLogger(slog.LevelDebug)
	var exported []obs.SpanData
	tracer := obs.NewTracer(obs.TracerConfig{
		Now:    clk.Now,
		Export: func(d obs.SpanData) { exported = append(exported, d) },
	})

	rest := http.NewServeMux()
	rest.HandleFunc("GET /boom", func(http.ResponseWriter, *http.Request) {
		panic("unexpected crash")
	})
	rest.HandleFunc("GET /abort", func(http.ResponseWriter, *http.Request) {
		panic(http.ErrAbortHandler)
	})
	streamMux := http.NewServeMux()
	streamMux.HandleFunc("GET /stream-abort", func(http.ResponseWriter, *http.Request) {
		panic(http.ErrAbortHandler)
	})
	h := New(Config{
		Ready:        func() app.Readiness { return app.Readiness{Ready: true} },
		Caps:         func() domain.Capabilities { return domain.Capabilities{} },
		Identity:     provider{},
		Rest:         tag("rest"),
		Stream:       tag("stream"),
		NativeRest:   rest,
		NativeStream: streamMux,
		Metrics:      metrics,
		Tracer:       tracer,
		Clock:        clk,
		Log:          logger,
	})

	// Ordinary panic recovers to 500 JSON, increments panic metric, logs stack once.
	const panicTraceID = "4bf92f3577b34da6a3ce929d0e0e4736"
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/boom", nil)
	req.Header.Set("traceparent", "00-"+panicTraceID+"-00f067aa0ba902b7-01")
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("panic status = %d, want 500", rec.Code)
	}
	var errBody map[string]string
	if err := json.Unmarshal(rec.Body.Bytes(), &errBody); err != nil {
		t.Fatalf("panic body not json: %v (%s)", err, rec.Body.String())
	}
	if errBody["error"] != "INTERNAL_ERROR" || errBody["message"] != "internal server error" {
		t.Fatalf("panic body = %v, want INTERNAL_ERROR", errBody)
	}
	out := scrapeMetrics(metrics)
	for _, want := range []string{
		`mochy_http_panics_total{route="/api/boom"} 1`,
		`mochy_http_requests_total{method="GET",route="/api/boom",status="500"} 1`,
		`mochy_http_inflight_requests{kind="rest"} 0`,
	} {
		if !strings.Contains(out, want) {
			t.Errorf("metrics missing %q:\n%s", want, out)
		}
	}
	logStr := logs.String()
	if !strings.Contains(logStr, `"msg":"http: handler panic"`) || !strings.Contains(logStr, `"trace_id":"`+panicTraceID+`"`) {
		t.Fatalf("panic log missing expected fields: %s", logStr)
	}
	if strings.Contains(logStr, `"msg":"http: server error"`) {
		t.Fatalf("panic logged duplicate server error line: %s", logStr)
	}

	// REST http.ErrAbortHandler MUST re-panic untouched, record request metrics + error span,
	// decrement inflight, and NOT increment panic or stream abort counters.
	exported = nil
	var recovered any
	func() {
		defer func() { recovered = recover() }()
		h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/api/abort", nil))
	}()
	if recovered != http.ErrAbortHandler {
		t.Fatalf("REST ErrAbortHandler recovered = %v, want http.ErrAbortHandler", recovered)
	}
	out = scrapeMetrics(metrics)
	if strings.Contains(out, `mochy_http_panics_total{route="/api/abort"}`) {
		t.Fatalf("ErrAbortHandler must not count as panic:\n%s", out)
	}
	if strings.Contains(out, `mochy_http_stream_aborts_total{route="/api/abort"}`) {
		t.Fatalf("REST ErrAbortHandler must not count as stream abort:\n%s", out)
	}
	for _, want := range []string{
		`mochy_http_requests_total{method="GET",route="/api/abort",status="200"} 1`,
		`mochy_http_inflight_requests{kind="rest"} 0`,
	} {
		if !strings.Contains(out, want) {
			t.Errorf("REST abort metrics missing %q:\n%s", want, out)
		}
	}
	if len(exported) != 1 || !exported[0].Err || exported[0].ErrMsg != "http: handler aborted" {
		t.Fatalf("REST abort span = %+v, want Err=true 'http: handler aborted'", exported)
	}
	assertSpanBoolAttr(t, exported[0], "http.aborted", true)
	assertSpanIntAttr(t, exported[0], "http.status_code", http.StatusOK)

	// Stream http.ErrAbortHandler MUST re-panic untouched, record request + stream abort metrics
	// and error span, decrement stream inflight, and NOT increment panic counter.
	exported = nil
	recovered = nil
	func() {
		defer func() { recovered = recover() }()
		h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/api/stream-abort", nil))
	}()
	if recovered != http.ErrAbortHandler {
		t.Fatalf("stream ErrAbortHandler recovered = %v, want http.ErrAbortHandler", recovered)
	}
	out = scrapeMetrics(metrics)
	if strings.Contains(out, `mochy_http_panics_total{route="/api/stream-abort"}`) {
		t.Fatalf("stream ErrAbortHandler must not count as panic:\n%s", out)
	}
	for _, want := range []string{
		`mochy_http_requests_total{method="GET",route="/api/stream-abort",status="200"} 1`,
		`mochy_http_stream_aborts_total{route="/api/stream-abort"} 1`,
		`mochy_http_inflight_requests{kind="stream"} 0`,
	} {
		if !strings.Contains(out, want) {
			t.Errorf("stream abort metrics missing %q:\n%s", want, out)
		}
	}
	if len(exported) != 1 || !exported[0].Err || exported[0].ErrMsg != "http: handler aborted" {
		t.Fatalf("stream abort span = %+v, want Err=true 'http: handler aborted'", exported)
	}
	assertSpanBoolAttr(t, exported[0], "http.aborted", true)
	assertSpanIntAttr(t, exported[0], "http.status_code", http.StatusOK)
}

type hijackWriter struct {
	header   http.Header
	flushed  bool
	hijacked bool
	code     int
}

func (w *hijackWriter) Header() http.Header {
	if w.header == nil {
		w.header = make(http.Header)
	}
	return w.header
}
func (w *hijackWriter) WriteHeader(code int) { w.code = code }
func (w *hijackWriter) Write(b []byte) (int, error) {
	if w.code == 0 {
		w.code = http.StatusOK
	}
	return len(b), nil
}
func (w *hijackWriter) Flush() { w.flushed = true }
func (w *hijackWriter) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	w.hijacked = true
	c1, c2 := net.Pipe()
	c2.Close()
	return c1, bufio.NewReadWriter(bufio.NewReader(c1), bufio.NewWriter(c1)), nil
}

func TestObserveFlushHijackAndUnwrap(t *testing.T) {
	clk := logicalclock.New(time.Date(2026, 12, 20, 10, 0, 0, 0, time.UTC))
	metrics := obs.NewMetrics(obs.Config{Now: clk.Now})
	logger, _ := newTestLogger(slog.LevelInfo)

	streamMux := http.NewServeMux()
	streamMux.HandleFunc("GET /sse", func(w http.ResponseWriter, _ *http.Request) {
		if _, err := io.WriteString(w, "data: hi\n\n"); err != nil {
			t.Errorf("write: %v", err)
		}
		if err := http.NewResponseController(w).Flush(); err != nil {
			t.Errorf("ResponseController.Flush: %v", err)
		}
	})
	streamMux.HandleFunc("GET /ws", func(w http.ResponseWriter, _ *http.Request) {
		hj, ok := w.(http.Hijacker)
		if !ok {
			t.Error("ResponseWriter does not implement http.Hijacker")
			return
		}
		conn, _, err := hj.Hijack()
		if err != nil {
			t.Errorf("Hijack: %v", err)
			return
		}
		conn.Close()
	})
	h := New(Config{
		Ready:        func() app.Readiness { return app.Readiness{Ready: true} },
		Caps:         func() domain.Capabilities { return domain.Capabilities{} },
		Identity:     provider{},
		Rest:         tag("rest"),
		Stream:       tag("stream"),
		NativeStream: streamMux,
		Metrics:      metrics,
		Clock:        clk,
		Log:          logger,
	})

	hwFlush := &hijackWriter{}
	h.ServeHTTP(hwFlush, httptest.NewRequest(http.MethodGet, "/api/sse", nil))
	if !hwFlush.flushed {
		t.Fatal("Flush was not forwarded to underlying ResponseWriter")
	}

	hwHijack := &hijackWriter{}
	wsReq := httptest.NewRequest(http.MethodGet, "/api/ws", nil)
	wsReq.Header.Set("Upgrade", "websocket")
	h.ServeHTTP(hwHijack, wsReq)
	if !hwHijack.hijacked {
		t.Fatal("Hijack was not forwarded to underlying ResponseWriter")
	}
	out := scrapeMetrics(metrics)
	if !strings.Contains(out, `mochy_http_requests_total{method="GET",route="/api/ws",status="101"} 1`) {
		t.Fatalf("hijacked request status not recorded as 101:\n%s", out)
	}

	// Non-hijacker underlying writer returns http.ErrNotSupported.
	rr := &responseRecorder{w: httptest.NewRecorder(), status: http.StatusOK}
	if _, _, err := rr.Hijack(); !errors.Is(err, http.ErrNotSupported) {
		t.Fatalf("Hijack on non-hijacker = %v, want http.ErrNotSupported", err)
	}
}

type flushErrWriter struct {
	header   http.Header
	code     int
	flushErr error
}

func (w *flushErrWriter) Header() http.Header {
	if w.header == nil {
		w.header = make(http.Header)
	}
	return w.header
}
func (w *flushErrWriter) WriteHeader(code int)        { w.code = code }
func (w *flushErrWriter) Write(b []byte) (int, error) { return len(b), nil }
func (w *flushErrWriter) Flush()                      {}
func (w *flushErrWriter) FlushError() error           { return w.flushErr }

func TestObserveFlushErrorPropagatesToControllerAndSSE(t *testing.T) {
	clk := logicalclock.New(time.Date(2026, 12, 20, 10, 0, 0, 0, time.UTC))
	logger, _ := newTestLogger(slog.LevelInfo)
	errFlushFailed := errors.New("client disconnected during flush")

	var rcErr, sseFrameErr, sseCtxErr error
	streamMux := http.NewServeMux()
	streamMux.HandleFunc("GET /flush-err", func(w http.ResponseWriter, _ *http.Request) {
		if _, err := io.WriteString(w, "data: hi\n\n"); err != nil {
			t.Errorf("write: %v", err)
		}
		rcErr = http.NewResponseController(w).Flush()
	})
	streamMux.HandleFunc("GET /sse-flush-err", func(w http.ResponseWriter, r *http.Request) {
		sse := httpkit.StartSSE(r.Context(), w)
		sseFrameErr = sse.Frame([]byte("data: hi\n\n"))
		sseCtxErr = context.Cause(sse.Context())
	})
	h := New(Config{
		Ready:        func() app.Readiness { return app.Readiness{Ready: true} },
		Caps:         func() domain.Capabilities { return domain.Capabilities{} },
		Identity:     provider{},
		Rest:         tag("rest"),
		Stream:       tag("stream"),
		NativeStream: streamMux,
		Clock:        clk,
		Log:          logger,
	})

	h.ServeHTTP(&flushErrWriter{flushErr: errFlushFailed}, httptest.NewRequest(http.MethodGet, "/api/flush-err", nil))
	if !errors.Is(rcErr, errFlushFailed) {
		t.Fatalf("ResponseController.Flush err = %v, want %v", rcErr, errFlushFailed)
	}

	h.ServeHTTP(&flushErrWriter{flushErr: errFlushFailed}, httptest.NewRequest(http.MethodGet, "/api/sse-flush-err", nil))
	if !errors.Is(sseFrameErr, httpkit.ErrWrite) || !errors.Is(sseFrameErr, errFlushFailed) {
		t.Fatalf("SSE.Frame err = %v, want ErrWrite wrapping %v", sseFrameErr, errFlushFailed)
	}
	if !errors.Is(sseCtxErr, errFlushFailed) {
		t.Fatalf("SSE context cause = %v, want %v", sseCtxErr, errFlushFailed)
	}
}

func TestObserveAdaptiveLoggingAndSecretRedaction(t *testing.T) {
	start := time.Date(2026, 12, 20, 10, 0, 0, 0, time.UTC)
	clk := logicalclock.New(start)
	logger, logs := newTestLogger(slog.LevelDebug)

	rest := http.NewServeMux()
	rest.HandleFunc("GET /fast", func(w http.ResponseWriter, _ *http.Request) {
		clk.AdvanceTo(clk.Now().Add(50 * time.Millisecond))
		w.WriteHeader(http.StatusOK)
	})
	rest.HandleFunc("GET /slow", func(w http.ResponseWriter, _ *http.Request) {
		clk.AdvanceTo(clk.Now().Add(1500 * time.Millisecond))
		w.WriteHeader(http.StatusOK)
	})
	rest.HandleFunc("GET /fail", func(w http.ResponseWriter, _ *http.Request) {
		clk.AdvanceTo(clk.Now().Add(10 * time.Millisecond))
		w.WriteHeader(http.StatusBadGateway)
	})
	streamMux := http.NewServeMux()
	streamMux.HandleFunc("GET /long-stream", func(w http.ResponseWriter, _ *http.Request) {
		clk.AdvanceTo(clk.Now().Add(5 * time.Second))
		w.WriteHeader(http.StatusOK)
	})

	ready := true
	h := New(Config{
		Ready:        func() app.Readiness { return app.Readiness{Ready: ready} },
		Caps:         func() domain.Capabilities { return domain.Capabilities{} },
		Identity:     provider{},
		Rest:         tag("rest"),
		Stream:       tag("stream"),
		NativeRest:   rest,
		NativeStream: streamMux,
		Clock:        clk,
		Log:          logger,
	})

	// /livez and healthy /readyz must not emit access logs even at DEBUG.
	h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/livez", nil))
	h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/readyz", nil))
	if logs.Len() != 0 {
		t.Fatalf("healthy probes should not log, got: %s", logs.String())
	}

	// Unhealthy /readyz (503) logs at ERROR.
	ready = false
	h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/readyz", nil))
	if !strings.Contains(logs.String(), `"level":"ERROR"`) || !strings.Contains(logs.String(), `"route":"/readyz"`) {
		t.Fatalf("unhealthy readyz missing ERROR log: %s", logs.String())
	}
	logs.Reset()

	// Fast request logs at DEBUG and never leaks query params or auth/cookie headers.
	reqFast := httptest.NewRequest(http.MethodGet, "/api/fast?ticket=secret-token&code=secret-code", nil)
	reqFast.Header.Set("Authorization", "Bearer secret-bearer")
	reqFast.Header.Set("Cookie", "mochy_session=secret-cookie")
	h.ServeHTTP(httptest.NewRecorder(), reqFast)
	if !strings.Contains(logs.String(), `"level":"DEBUG"`) || !strings.Contains(logs.String(), `"msg":"http: request"`) {
		t.Fatalf("fast request log = %s, want DEBUG http: request", logs.String())
	}
	for _, secret := range []string{"secret-token", "secret-code", "secret-bearer", "secret-cookie"} {
		if strings.Contains(logs.String(), secret) {
			t.Fatalf("access log leaked secret %q: %s", secret, logs.String())
		}
	}
	logs.Reset()

	// Slow non-stream request (>= 1s via logical clock) logs at WARN.
	reqSlow := httptest.NewRequest(http.MethodGet, "/api/slow?ticket=secret-token&code=secret-code", nil)
	reqSlow.Header.Set("Authorization", "Bearer secret-bearer")
	h.ServeHTTP(httptest.NewRecorder(), reqSlow)
	if !strings.Contains(logs.String(), `"level":"WARN"`) || !strings.Contains(logs.String(), `"msg":"http: slow request"`) {
		t.Fatalf("slow request log = %s, want WARN http: slow request", logs.String())
	}
	for _, secret := range []string{"secret-token", "secret-code", "secret-bearer"} {
		if strings.Contains(logs.String(), secret) {
			t.Fatalf("slow request log leaked secret %q: %s", secret, logs.String())
		}
	}
	logs.Reset()

	// Long-lived stream request (> 1s) stays DEBUG, never WARN.
	h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/api/long-stream", nil))
	if !strings.Contains(logs.String(), `"level":"DEBUG"`) || strings.Contains(logs.String(), `"level":"WARN"`) {
		t.Fatalf("long stream log = %s, want DEBUG (not WARN)", logs.String())
	}
	logs.Reset()

	// 5xx response logs at ERROR and never leaks secrets.
	reqFail := httptest.NewRequest(http.MethodGet, "/api/fail?ticket=secret-token&code=secret-code", nil)
	reqFail.Header.Set("Authorization", "Bearer secret-bearer")
	h.ServeHTTP(httptest.NewRecorder(), reqFail)
	if !strings.Contains(logs.String(), `"level":"ERROR"`) || !strings.Contains(logs.String(), `"msg":"http: server error"`) || !strings.Contains(logs.String(), `"status":502`) {
		t.Fatalf("5xx log = %s, want ERROR http: server error status 502", logs.String())
	}
	for _, secret := range []string{"secret-token", "secret-code", "secret-bearer"} {
		if strings.Contains(logs.String(), secret) {
			t.Fatalf("5xx log leaked secret %q: %s", secret, logs.String())
		}
	}
}

func TestObservePathSecretsNeverLogged(t *testing.T) {
	clk := logicalclock.New(time.Date(2026, 12, 20, 10, 0, 0, 0, time.UTC))
	logger, logs := newTestLogger(slog.LevelDebug)

	dispatchMode := func(w http.ResponseWriter, r *http.Request) {
		switch r.Header.Get("X-Mode") {
		case "slow":
			clk.AdvanceTo(clk.Now().Add(1500 * time.Millisecond))
			w.WriteHeader(http.StatusOK)
		case "5xx":
			w.WriteHeader(http.StatusBadGateway)
		case "panic":
			panic("boom on secret path")
		default:
			w.WriteHeader(http.StatusOK)
		}
	}

	nativeRest := http.NewServeMux()
	nativeRest.HandleFunc("GET /machines/pair/{code}", dispatchMode)

	h := New(Config{
		Ready:      func() app.Readiness { return app.Readiness{Ready: true} },
		Caps:       func() domain.Capabilities { return domain.Capabilities{} },
		Identity:   provider{},
		Rest:       tag("rest"),
		Stream:     tag("stream"),
		Signed:     http.HandlerFunc(dispatchMode),
		NativeRest: nativeRest,
		Clock:      clk,
		Log:        logger,
	})

	cases := []struct {
		name      string
		method    string
		target    string
		wantRoute string
	}{
		{
			name:      "signed",
			method:    http.MethodPut,
			target:    "/api/signed/put/SECRET_GRANT",
			wantRoute: "/api/signed",
		},
		{
			name:      "api_pair",
			method:    http.MethodGet,
			target:    "/api/machines/pair/SECRET_CODE",
			wantRoute: "/api/machines/pair/{code}",
		},
	}

	for _, tc := range cases {
		for _, mode := range []string{"fast", "slow", "5xx", "panic"} {
			t.Run(tc.name+"/"+mode, func(t *testing.T) {
				logs.Reset()
				req := httptest.NewRequest(tc.method, tc.target, nil)
				req.Header.Set("X-Mode", mode)
				h.ServeHTTP(httptest.NewRecorder(), req)

				out := logs.String()
				if out == "" {
					t.Fatalf("expected log line for %s %s (%s)", tc.method, tc.target, mode)
				}
				for _, secret := range []string{"SECRET_GRANT", "SECRET_CODE"} {
					if strings.Contains(out, secret) {
						t.Fatalf("log leaked path secret %q: %s", secret, out)
					}
				}
				if strings.Contains(out, `"path":`) {
					t.Fatalf("log must not emit raw path field: %s", out)
				}
				if !strings.Contains(out, `"route":"`+tc.wantRoute+`"`) {
					t.Fatalf("log missing route %q: %s", tc.wantRoute, out)
				}
				if !strings.Contains(out, `"method":"`+tc.method+`"`) {
					t.Fatalf("log missing method %q: %s", tc.method, out)
				}
			})
		}
	}
}

func TestObserveOwnerSlotAndStreamSuppressesChildSpans(t *testing.T) {
	clk := logicalclock.New(time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC))
	logger, logs := newTestLogger(slog.LevelDebug)
	var exported []obs.SpanData
	tracer := obs.NewTracer(obs.TracerConfig{
		Now:    clk.Now,
		Export: func(d obs.SpanData) { exported = append(exported, d) },
	})

	authWrap := func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			ctx := obs.WithOwner(r.Context(), "u_owner_42")
			next.ServeHTTP(w, r.WithContext(ctx))
		})
	}

	restMux := http.NewServeMux()
	restMux.HandleFunc("GET /slow-err", func(w http.ResponseWriter, r *http.Request) {
		_, child := tracer.Start(r.Context(), "store.read", obs.SpanKindInternal)
		child.End(nil)
		w.WriteHeader(http.StatusInternalServerError)
	})

	streamMux := http.NewServeMux()
	var streamTraceID string
	streamMux.HandleFunc("GET /branches/{id}/events", func(w http.ResponseWriter, r *http.Request) {
		sc := obs.SpanContextOf(r.Context())
		streamTraceID = sc.TraceID
		if sc.Sampled() {
			t.Errorf("stream handler ctx must carry unsampled SpanContext, got %+v", sc)
		}
		_, child := tracer.Start(r.Context(), "store.read", obs.SpanKindInternal)
		if child != nil {
			t.Errorf("stream handler child span should be suppressed, got %+v", child)
			child.End(nil)
		}
		logger.InfoContext(r.Context(), "stream tick")
		w.WriteHeader(http.StatusOK)
	})

	h := New(Config{
		Ready:        func() app.Readiness { return app.Readiness{Ready: true} },
		Caps:         func() domain.Capabilities { return domain.Capabilities{} },
		Identity:     provider{},
		Rest:         authWrap,
		Stream:       authWrap,
		NativeRest:   restMux,
		NativeStream: streamMux,
		Tracer:       tracer,
		Clock:        clk,
		Log:          logger,
	})

	// 1. REST request exports both child and root spans, and root span + 5xx log carry owner_id.
	h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/api/slow-err", nil))
	if len(exported) != 2 {
		t.Fatalf("REST exported spans = %d, want 2: %+v", len(exported), exported)
	}
	root := exported[1]
	foundOwner := false
	for _, a := range root.Attrs {
		if a.Key == "mochy.owner.id" && a.Str == "u_owner_42" {
			foundOwner = true
		}
	}
	if !foundOwner {
		t.Fatalf("REST root span missing mochy.owner.id: %+v", root.Attrs)
	}
	if !strings.Contains(logs.String(), `"msg":"http: server error"`) || !strings.Contains(logs.String(), `"owner_id":"u_owner_42"`) {
		t.Fatalf("REST 5xx log missing owner_id: %s", logs.String())
	}

	// 2. Stream request suppresses child spans while preserving trace_id/owner_id in logs and root span.
	exported = nil
	logs.Reset()
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/branches/b1/events", nil))
	if len(exported) != 1 || exported[0].Kind != obs.SpanKindServer {
		t.Fatalf("stream exported spans = %+v, want single root server span", exported)
	}
	if streamTraceID == "" || exported[0].TraceID != streamTraceID {
		t.Fatalf("stream trace_id mismatch: handler=%q root=%q", streamTraceID, exported[0].TraceID)
	}
	foundOwner = false
	for _, a := range exported[0].Attrs {
		if a.Key == "mochy.owner.id" && a.Str == "u_owner_42" {
			foundOwner = true
		}
	}
	if !foundOwner {
		t.Fatalf("stream root span missing mochy.owner.id: %+v", exported[0].Attrs)
	}
	if !strings.Contains(logs.String(), `"msg":"stream tick"`) ||
		!strings.Contains(logs.String(), `"trace_id":"`+streamTraceID+`"`) ||
		!strings.Contains(logs.String(), `"owner_id":"u_owner_42"`) {
		t.Fatalf("stream log missing trace_id or owner_id: %s", logs.String())
	}
}
