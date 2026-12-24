package httpapi

import (
	"bufio"
	"log/slog"
	"net"
	"net/http"
	"runtime/debug"
	"strings"
	"time"

	"github.com/mochyai/mochy/internal/httpkit"
	"github.com/mochyai/mochy/internal/obs"
)

const slowRequestThreshold = time.Second

// observe wraps the root HTTP handler with W3C traceparent propagation, server
// spans, bounded route classification, panic recovery, Prometheus metrics, and
// low-noise access logging.
func observe(next http.Handler, c Config, outerMux, apiRoutes *http.ServeMux) http.Handler {
	rc := newRouteClassifier(c, outerMux, apiRoutes)
	clk := c.Clock
	metrics := c.Metrics
	tracer := c.Tracer
	if tracer == nil {
		tracer = obs.NewTracer(obs.TracerConfig{Now: clk.Now})
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		route, isStream := rc.classify(r)
		method := obs.NormalizeHTTPMethod(r.Method)
		ctx := obs.WithRemoteTraceParent(r.Context(), r.Header.Get("traceparent"))
		ctx, span := tracer.Start(ctx, method+" "+route, obs.SpanKindServer,
			obs.String("http.method", method),
			obs.String("http.route", route),
		)
		if tp := obs.TraceParentOf(ctx); tp != "" {
			w.Header().Set("traceparent", tp)
		}
		r = r.WithContext(ctx)

		inflightKind := "rest"
		if isStream {
			inflightKind = "stream"
		}
		start := clk.Now()
		metrics.HTTPInflightInc(inflightKind)
		defer metrics.HTTPInflightDec(inflightKind)

		rw := &responseRecorder{w: w, status: http.StatusOK}
		log := c.Log
		if log == nil {
			log = slog.Default()
		}

		defer func() {
			panicked := false
			status := rw.status
			if rec := recover(); rec != nil {
				if rec == http.ErrAbortHandler {
					dur := clk.Now().Sub(start)
					metrics.ObserveHTTPRequest(method, route, status, dur, isStream)
					if isStream {
						metrics.IncHTTPStreamAbort(route)
					}
					span.SetAttrs(
						obs.Int("http.status_code", int64(status)),
						obs.Bool("http.aborted", true),
					)
					span.Fail("http: handler aborted")
					span.End(nil)
					panic(http.ErrAbortHandler)
				}
				panicked = true
				status = http.StatusInternalServerError
				metrics.IncHTTPPanic(route)
				log.ErrorContext(ctx, "http: handler panic",
					"method", method,
					"route", route,
					"panic", rec,
					"stack", string(debug.Stack()),
				)
				if !rw.wroteHeader {
					httpkit.WriteJSON(rw, http.StatusInternalServerError, map[string]string{
						"code":  "INTERNAL_ERROR",
						"error": "internal server error",
					})
				}
			}

			dur := clk.Now().Sub(start)
			metrics.ObserveHTTPRequest(method, route, status, dur, isStream)
			span.SetAttrs(obs.Int("http.status_code", int64(status)))
			if panicked {
				span.SetAttrs(obs.Bool("http.panic", true))
				span.Fail("http: handler panic")
				span.End(nil)
				return
			}
			if (route == "/livez" || route == "/readyz") && status < http.StatusInternalServerError {
				span.Drop()
				span.End(nil)
				return
			}
			if status >= http.StatusInternalServerError {
				span.Fail(http.StatusText(status))
			}
			span.End(nil)
			switch {
			case status >= http.StatusInternalServerError:
				log.ErrorContext(ctx, "http: server error",
					"method", method, "route", route, "status", status, "dur", dur)
			case !isStream && dur >= slowRequestThreshold:
				log.WarnContext(ctx, "http: slow request",
					"method", method, "route", route, "status", status, "dur", dur)
			default:
				log.DebugContext(ctx, "http: request",
					"method", method, "route", route, "status", status, "dur", dur)
			}
		}()

		next.ServeHTTP(rw, r)
	})
}

type responseRecorder struct {
	w           http.ResponseWriter
	status      int
	wroteHeader bool
}

func (r *responseRecorder) Header() http.Header { return r.w.Header() }

func (r *responseRecorder) WriteHeader(code int) {
	if code >= 100 && code < 200 && code != http.StatusSwitchingProtocols {
		r.w.WriteHeader(code)
		return
	}
	if r.wroteHeader {
		return
	}
	r.status = code
	r.wroteHeader = true
	r.w.WriteHeader(code)
}

func (r *responseRecorder) Write(b []byte) (int, error) {
	if !r.wroteHeader {
		r.status = http.StatusOK
		r.wroteHeader = true
	}
	return r.w.Write(b)
}

func (r *responseRecorder) Flush() {
	if !r.wroteHeader {
		r.status = http.StatusOK
		r.wroteHeader = true
	}
	if f, ok := r.w.(http.Flusher); ok {
		f.Flush()
	}
}

func (r *responseRecorder) FlushError() error {
	if !r.wroteHeader {
		r.status = http.StatusOK
		r.wroteHeader = true
	}
	return http.NewResponseController(r.w).Flush()
}

func (r *responseRecorder) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	h, ok := r.w.(http.Hijacker)
	if !ok {
		return nil, nil, http.ErrNotSupported
	}
	conn, rw, err := h.Hijack()
	if err == nil {
		r.wroteHeader = true
		r.status = http.StatusSwitchingProtocols
	}
	return conn, rw, err
}

func (r *responseRecorder) Unwrap() http.ResponseWriter { return r.w }

// routeClassifier maps every HTTP request to a bounded route pattern and
// stream flag using ServeMux matchers so raw request paths never enter metrics.
type routeClassifier struct {
	outerMux       *http.ServeMux
	apiMux         *http.ServeMux
	public         *http.ServeMux
	nativeStream   *http.ServeMux
	nativeRest     *http.ServeMux
	compatMux      *http.ServeMux
	streamPatterns map[string]bool
	hasFrontend    bool
	previewHost    func(string) bool
}

func newRouteClassifier(c Config, outerMux, apiRoutes *http.ServeMux) routeClassifier {
	sp := make(map[string]bool, len(apiStreamPatterns))
	for _, p := range apiStreamPatterns {
		sp[p] = true
	}
	var compatMux *http.ServeMux
	if m, ok := c.API.(*http.ServeMux); ok {
		compatMux = m
	}
	var previewHost func(string) bool
	if c.Preview != nil && c.PreviewHost != nil {
		previewHost = c.PreviewHost
	}
	return routeClassifier{
		outerMux:       outerMux,
		apiMux:         apiRoutes,
		public:         c.Public,
		nativeStream:   c.NativeStream,
		nativeRest:     c.NativeRest,
		compatMux:      compatMux,
		streamPatterns: sp,
		hasFrontend:    c.Frontend != nil,
		previewHost:    previewHost,
	}
}

func (rc routeClassifier) classify(r *http.Request) (route string, isStream bool) {
	ws := isWebSocketUpgrade(r)
	if rc.previewHost != nil && rc.previewHost(r.Host) {
		return "/preview", ws
	}
	switch r.URL.Path {
	case "/livez", "/readyz", "/capabilities":
		return r.URL.Path, false
	}
	_, outerPat := rc.outerMux.Handler(r)
	if outerPat == "/api/" || strings.HasPrefix(r.URL.Path, "/api/") {
		return rc.classifyAPI(r, ws)
	}
	if rc.hasFrontend && (r.Method == http.MethodGet || r.Method == http.MethodHead) && unrouted(rc.outerMux, r) {
		return "/frontend", false
	}
	return "unmatched", ws
}

func (rc routeClassifier) classifyAPI(r *http.Request, ws bool) (string, bool) {
	if _, pat := rc.apiMux.Handler(r); pat != "" {
		if rc.streamPatterns[pat] {
			return normalizePattern(pat), true
		}
		if pat == "/api/v1/" {
			return rc.classifyCompat(r), ws
		}
		return normalizePattern(pat), ws
	}
	stripped, ok := stripAPIPrefix(r)
	if ok {
		if rc.nativeStream != nil {
			if _, sp := rc.nativeStream.Handler(stripped); sp != "" {
				return "/api" + normalizePattern(sp), true
			}
		}
		if rc.nativeRest != nil {
			if _, rp := rc.nativeRest.Handler(stripped); rp != "" {
				return "/api" + normalizePattern(rp), ws
			}
		}
		if rc.public != nil {
			if _, pat := rc.public.Handler(stripped); pat != "" {
				return "/api" + normalizePattern(pat), ws
			}
		}
	}
	// Recover the bounded route pattern on method mismatch (405) or CORS
	// preflight (OPTIONS) without classifying it as an active stream.
	if pat := probePattern(rc.apiMux, r); pat != "" {
		if pat == "/api/v1/" {
			return rc.classifyCompat(r), false
		}
		return normalizePattern(pat), false
	}
	if ok {
		if rc.nativeStream != nil {
			if sp := probePattern(rc.nativeStream, stripped); sp != "" {
				return "/api" + normalizePattern(sp), false
			}
		}
		if rc.nativeRest != nil {
			if rp := probePattern(rc.nativeRest, stripped); rp != "" {
				return "/api" + normalizePattern(rp), false
			}
		}
		if rc.public != nil {
			if pat := probePattern(rc.public, stripped); pat != "" {
				return "/api" + normalizePattern(pat), false
			}
		}
	}
	return "unmatched", ws
}

func (rc routeClassifier) classifyCompat(r *http.Request) string {
	if rc.compatMux == nil {
		return "/api/v1"
	}
	stripped, ok := stripAPIPrefix(r)
	if !ok {
		return "/api/v1"
	}
	if pat := resolveMuxPattern(rc.compatMux, stripped); pat != "" {
		return "/api" + normalizePattern(pat)
	}
	if pat := probePattern(rc.compatMux, stripped); pat != "" {
		return "/api" + normalizePattern(pat)
	}
	return "/api/v1"
}

func normalizePattern(pattern string) string {
	if _, rest, ok := strings.Cut(pattern, " "); ok {
		pattern = strings.TrimLeft(rest, " ")
	}
	pattern = strings.TrimSuffix(pattern, "{$}")
	if len(pattern) > 1 {
		pattern = strings.TrimRight(pattern, "/")
	}
	return pattern
}

func isWebSocketUpgrade(r *http.Request) bool {
	return strings.EqualFold(r.Header.Get("Upgrade"), "websocket")
}
