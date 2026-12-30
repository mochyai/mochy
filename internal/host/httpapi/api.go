package httpapi

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"strings"

	"github.com/mochyai/mochy/internal/host/app"
	"github.com/mochyai/mochy/internal/httpkit"
	"github.com/mochyai/mochy/internal/identity"
	identityhttp "github.com/mochyai/mochy/internal/identity/httpapi"
	"github.com/mochyai/mochy/internal/kernel/wallclock"
)

// launchRedirectHTML commits a same-origin document after GET /api/launch sets
// the SameSite=Strict launch cookie so WebKit/WKWebView sends that cookie on
// the subsequent navigation to / even when transitioning from a cross-site page.
const launchRedirectHTML = "<!doctype html><meta charset=\"utf-8\"><meta http-equiv=\"refresh\" content=\"0;url=/\"><script>window.location.replace(\"/\");</script>\n"

// apiMux is everything under /api/: the public health and capabilities probes,
// signed blob URLs and signed routes, the identity provider's login routes
// (public), identity's account routes (behind Rest), machine daemon routes,
// and every native context mount (behind Rest or drainedAt+Stream), all seeing
// paths with /api stripped. Unmatched /api/* requests stay behind Rest so
// unauthenticated probes get 401 and authenticated misses get a JSON 404 (or
// 405 on a method mismatch). The outer mux has already cleaned the full path,
// so a redirect for /api//x stays under /api.
func apiMux(c Config) (http.Handler, *http.ServeMux) {
	clk := c.Clock
	if clk == nil {
		clk = wallclock.Clock{}
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/health", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusOK, health{Status: "healthy", Timestamp: clk.Now().Unix(), Version: c.Version})
	})
	mux.Handle("GET /api/capabilities", capabilities(c.Caps))
	if c.Blob != nil {
		mux.Handle(app.BlobPath+"/", c.Blob)
	}
	if c.Signed != nil {
		mux.Handle(app.SignedPath+"/", c.Signed)
	}
	if c.Identity != nil {
		if rt := c.Identity.Routes(); rt != nil {
			mux.Handle("/api/auth/", http.StripPrefix("/api", rt))
		}
		if g, ok := c.Identity.(identity.BrowserGrant); ok {
			mux.HandleFunc("GET /api/launch", func(w http.ResponseWriter, r *http.Request) {
				gw := &wrote{ResponseWriter: w}
				if err := g.Grant(gw, r); err != nil {
					if !gw.done {
						refuse(w, err)
					}
					return
				}
				w.Header().Set("Content-Type", "text/html; charset=utf-8")
				w.Header().Set("Cache-Control", "no-store")
				w.Header().Set("Referrer-Policy", "no-referrer")
				w.WriteHeader(http.StatusOK)
				if r.Method != http.MethodHead {
					if _, err := io.WriteString(w, launchRedirectHTML); err != nil {
						slog.WarnContext(r.Context(), "httpapi: write launch redirect", "err", err)
					}
				}
			})
		}
	}
	if c.Account != nil {
		patterns, h := c.Account.AccountRoutes()
		for _, p := range patterns {
			mux.Handle(prefixAPI(p), c.Rest(http.StripPrefix("/api", h)))
		}
	}
	if c.TimeZone != nil {
		mux.Handle(prefixAPI(identityhttp.TimeZonePath), c.Rest(http.StripPrefix("/api", c.TimeZone)))
	}
	if c.Daemon != nil {
		mux.Handle("/api/machine/", http.StripPrefix("/api", c.Daemon))
	}
	var streamH, stream405, restH http.Handler
	if c.NativeStream != nil {
		stripped := http.StripPrefix("/api", c.NativeStream)
		streamH = drainedAt(c.Drain, c.Stream(stripped))
		stream405 = c.Rest(stripped)
	}
	if c.NativeRest != nil {
		restH = c.Rest(http.StripPrefix("/api", c.NativeRest))
	}
	notFound := c.Rest(http.HandlerFunc(jsonNotFound))
	gatedMux := c.Rest(mux)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if _, p := mux.Handler(r); p != "" {
			mux.ServeHTTP(w, r)
			return
		}
		stripped, ok := stripAPIPrefix(r)
		if ok {
			if c.NativeStream != nil {
				if _, p := c.NativeStream.Handler(stripped); p != "" {
					streamH.ServeHTTP(w, r)
					return
				}
			}
			if c.NativeRest != nil {
				if _, p := c.NativeRest.Handler(stripped); p != "" {
					restH.ServeHTTP(w, r)
					return
				}
			}
			// An independently authenticated extension must never shadow a
			// built-in route when the server adds a new endpoint.
			if c.Public != nil {
				if _, p := c.Public.Handler(stripped); p != "" {
					c.Public.ServeHTTP(w, stripped)
					return
				}
			}
		}
		if !unrouted(mux, r) {
			gatedMux.ServeHTTP(w, r)
			return
		}
		if ok {
			if c.NativeStream != nil && !unrouted(c.NativeStream, stripped) {
				stream405.ServeHTTP(w, r)
				return
			}
			if c.NativeRest != nil && !unrouted(c.NativeRest, stripped) {
				restH.ServeHTTP(w, r)
				return
			}
		}
		notFound.ServeHTTP(w, r)
	}), mux
}

// stripAPIPrefix returns a shallow copy of r with the leading "/api" removed
// from Path (and RawPath when set), requiring a leading "/" on the stripped
// path so bare "/api" or mismatched encodings never match native muxes.
func stripAPIPrefix(r *http.Request) (*http.Request, bool) {
	p, ok := strings.CutPrefix(r.URL.Path, "/api")
	if !ok || !strings.HasPrefix(p, "/") {
		return nil, false
	}
	var rp string
	if r.URL.RawPath != "" {
		var rok bool
		rp, rok = strings.CutPrefix(r.URL.RawPath, "/api")
		if !rok || !strings.HasPrefix(rp, "/") {
			return nil, false
		}
	}
	r2 := new(http.Request)
	*r2 = *r
	u := *r.URL
	u.Path = p
	u.RawPath = rp
	r2.URL = &u
	return r2, true
}

// prefixAPI inserts /api before the path part of a ServeMux pattern
// ("/x" -> "/api/x", "GET /x" -> "GET /api/x").
func prefixAPI(pattern string) string {
	if method, path, ok := strings.Cut(pattern, " "); ok {
		return method + " /api" + strings.TrimLeft(path, " ")
	}
	return "/api" + pattern
}

func jsonNotFound(w http.ResponseWriter, _ *http.Request) {
	httpkit.WriteError(w, http.StatusNotFound, "NOT_FOUND", "not found")
}

type health struct {
	Status    string `json:"status"`
	Timestamp int64  `json:"timestamp"`
	Version   string `json:"version"`
}

// cors is the old allow-all CORS: every response carries the headers and
// a preflight is answered 204 before routing or authentication.
func cors(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Access-Control-Allow-Origin", "*")
		h.Set("Access-Control-Allow-Methods", "GET, POST, PUT, DELETE, OPTIONS, PATCH")
		h.Set("Access-Control-Allow-Headers", "*")
		h.Set("Access-Control-Expose-Headers", "*")
		h.Set("Access-Control-Max-Age", "86400")
		if r.Method == http.MethodOptions {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// drained ends /api/ routes once drain closes: a request that arrives after
// the close has its connection dropped so it never answers 5xx or hits
// authentication with a cancelled context. A request already in flight is
// left alone so ordinary routes complete; only streams follow the drain via
// drainedAt around native stream mounts.
func drained(drain <-chan struct{}, next http.Handler) http.Handler {
	if drain == nil {
		return next
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-drain:
			panic(http.ErrAbortHandler)
		default:
		}
		next.ServeHTTP(w, r)
	})
}

// DrainedStream wraps next so long-lived requests cancel with
// http.ErrServerClosed when drain closes.
func DrainedStream(drain <-chan struct{}, next http.Handler) http.Handler {
	return drainedAt(drain, next)
}

// drainedAt releases a long-lived stream request when drain closes: its ctx is
// cancelled with cause http.ErrServerClosed so its reader ends instead of
// holding shutdown. Late arrivals after drain closes are dropped earlier by
// the outer drained wrapper on /api/.
func drainedAt(drain <-chan struct{}, next http.Handler) http.Handler {
	if drain == nil {
		return next
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithCancelCause(r.Context())
		defer cancel(nil)
		go func() {
			select {
			case <-drain:
				cancel(http.ErrServerClosed)
			case <-ctx.Done():
			}
		}()
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}
