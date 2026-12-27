// Package httpapi is the host's HTTP entry: the unauthenticated probes,
// /capabilities, everything under /api/ (public /api/health and
// /api/capabilities, /api/blob/, /api/signed/, the identity provider's
// /api/auth/ and account routes, /api/machine/, and every native context
// handler behind identity middleware), and the frontend files for every
// other GET. A bare /auth/ path is not a route: login is reached only under
// /api/.
package httpapi

import (
	"io/fs"
	"log/slog"
	"net/http"

	"github.com/mochyai/mochy/internal/host/app"
	"github.com/mochyai/mochy/internal/host/domain"
	"github.com/mochyai/mochy/internal/httpkit"
	"github.com/mochyai/mochy/internal/identity"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/kernel/wallclock"
	"github.com/mochyai/mochy/internal/obs"
)

// Config is what wire hands the entry. Rest and Stream are
// identity/httpmw.Middleware and StreamMiddleware.
type Config struct {
	Ready    func() app.Readiness
	Caps     func() domain.Capabilities
	Identity identity.Provider
	Rest     func(http.Handler) http.Handler
	Stream   func(http.Handler) http.Handler
	// Account is the old frontend's signed-in account routes, served under
	// /api/ behind Rest; nil when the provider has no interactive login.
	Account identity.AccountRoutes
	// TimeZone is identity's route of the user's time zone, served at
	// /api/user/time-zone behind Rest in every form: it takes the path from
	// Account's /user/ prefix. nil serves none.
	TimeZone http.Handler
	// Blob is localfs.Handler mounted at /api/blob/, which checks its own
	// HMAC; nil otherwise.
	Blob http.Handler
	// Signed is mounted unauthenticated at app.SignedPath, unstripped: its
	// routes check the grant each request carries.
	Signed http.Handler
	// Public holds routes with their own authentication, relative to /api.
	Public *http.ServeMux
	// NativeRest holds the native context REST routes, served under /api/ with
	// the prefix stripped and behind Rest.
	NativeRest *http.ServeMux
	// NativeStream holds the native context SSE/WebSocket routes, served under
	// /api/ with the prefix stripped and behind drainedAt+Stream (method
	// mismatches answer 405 behind Rest).
	NativeStream *http.ServeMux
	// Daemon is machine's pairing routes and daemon WebSocket, served at
	// /api/machine/ with /api stripped and without Rest: a daemon has no
	// account, it signs with its key. nil serves none.
	Daemon http.Handler
	// PushRelay is the stateless push wake relay endpoint served at
	// POST /api/push/relay without session authentication (it enforces its own
	// optional bearer token and per-IP rate limit). nil omits the route.
	PushRelay http.Handler
	// Preview serves isolated web preview origins when PreviewHost(r.Host) is
	// true. Dispatched before cors(), /api/, and the SPA frontend so preview
	// hosts never fall through to the main app.
	Preview     http.Handler
	PreviewHost func(host string) bool
	// Version is the build version /api/health reports.
	Version string
	// Frontend holds the built frontend; nil answers 404 outside the routes.
	Frontend fs.FS
	// Drain closes when the process drains; every stream request then sees
	// its ctx cancelled with cause http.ErrServerClosed, and a new /api/
	// request has its connection dropped. An ordinary request already in
	// flight completes.
	Drain <-chan struct{}
	// Metrics records HTTP request, inflight, duration, and panic counters;
	// nil disables recording.
	Metrics *obs.Metrics
	// Tracer starts root HTTP server spans and propagates W3C traceparent
	// context; nil propagates W3C trace context locally without exporting spans.
	Tracer *obs.Tracer
	// Clock supplies time for /api/health timestamps and request duration;
	// nil defaults to wallclock.Clock{}.
	Clock kernel.Clock
	// Log receives structured HTTP access and panic logs; nil defaults to
	// slog.Default().
	Log *slog.Logger
}

// New builds the root handler.
func New(c Config) http.Handler {
	if c.Clock == nil {
		c.Clock = wallclock.Clock{}
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /livez", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	})
	mux.HandleFunc("GET /readyz", func(w http.ResponseWriter, _ *http.Request) {
		r := c.Ready()
		code := http.StatusOK
		if !r.Ready {
			code = http.StatusServiceUnavailable
		}
		writeJSON(w, code, map[string]any{"ready": r.Ready, "state": r.State, "store_alive": r.StoreAlive,
			"schema_ahead": r.SchemaAhead})
	})
	// cors is registered for every method in front of the GET pattern, so a
	// preflight is answered and the 405 the pattern gives any other method
	// carries the CORS headers too.
	capsMux := http.NewServeMux()
	capsMux.Handle("GET /capabilities", capabilities(c.Caps))
	mux.Handle("/capabilities", cors(capsMux))
	// Login routes are served under /api/auth/ (apiMux). A bare /auth/
	// path is 404 rather than the SPA fallback, as it was in the old
	// system, which served pages only under /api/.
	mux.Handle("/auth/", http.NotFoundHandler())
	mux.Handle("/auth", http.NotFoundHandler())
	apiHandler, apiRoutes := apiMux(c)
	mux.Handle("/api/", cors(drained(c.Drain, apiHandler)))
	root := withFrontend(mux, frontend(c.Frontend, c.Identity))
	if c.Preview != nil && c.PreviewHost != nil {
		preview := drainedAt(c.Drain, c.Preview)
		mainRoot := root
		root = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if c.PreviewHost(r.Host) {
				preview.ServeHTTP(w, r)
				return
			}
			mainRoot.ServeHTTP(w, r)
		})
	}
	return observe(root, c, mux, apiRoutes)
}

type caps struct {
	Form               string   `json:"form"`
	Identity           string   `json:"identity"`
	Sandboxes          []string `json:"sandboxes"`
	SandboxTiers       []string `json:"sandbox_tiers"`
	SandboxProfiles    []string `json:"sandbox_profiles"`
	PreviewMode        string   `json:"preview_mode"`
	IsolationAvailable bool     `json:"isolation_available"`
	StrongIsolation    bool     `json:"strong_isolation"`
	WebSearch          bool     `json:"web_search"`
	BlobPublicURL      bool     `json:"blob_public_url"`
	CloudSpace         bool     `json:"cloud_space"`
	Memory             bool     `json:"memory"`
	MachinesEnabled    bool     `json:"machines_enabled"`
	Push               bool     `json:"push"`
	Extensions         []string `json:"extensions,omitempty"`
}

// capabilities answers GET /capabilities and GET /api/capabilities.
func capabilities(c func() domain.Capabilities) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusOK, capsView(c()))
	})
}

func capsView(c domain.Capabilities) caps {
	sb := make([]string, 0, len(c.Sandboxes))
	for _, s := range c.Sandboxes {
		sb = append(sb, string(s))
	}
	tiers := make([]string, 0, len(c.SandboxTiers))
	tiers = append(tiers, c.SandboxTiers...)
	profiles := make([]string, 0, len(c.SandboxProfiles))
	profiles = append(profiles, c.SandboxProfiles...)
	previewMode := c.PreviewMode
	if previewMode == "" {
		previewMode = domain.PreviewModeDisabled
	}
	return caps{
		Form:               string(c.Form),
		Identity:           c.Identity,
		Sandboxes:          sb,
		SandboxTiers:       tiers,
		SandboxProfiles:    profiles,
		PreviewMode:        previewMode,
		IsolationAvailable: c.IsolationAvailable,
		StrongIsolation:    c.StrongIsolation,
		WebSearch:          c.WebSearch,
		BlobPublicURL:      c.BlobPublicURL,
		CloudSpace:         c.CloudSpace,
		Memory:             c.Memory,
		MachinesEnabled:    c.MachinesEnabled,
		Push:               c.Push,
		Extensions:         c.Extensions,
	}
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	httpkit.WriteJSON(w, code, v)
}
