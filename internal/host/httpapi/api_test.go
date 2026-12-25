package httpapi

import (
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"testing/fstest"

	"github.com/mochyai/mochy/internal/host/app"
	"github.com/mochyai/mochy/internal/host/domain"
	"github.com/mochyai/mochy/internal/identity"
)

var wantCORS = map[string]string{
	"Access-Control-Allow-Origin":   "*",
	"Access-Control-Allow-Methods":  "GET, POST, PUT, DELETE, OPTIONS, PATCH",
	"Access-Control-Allow-Headers":  "*",
	"Access-Control-Expose-Headers": "*",
	"Access-Control-Max-Age":        "86400",
}

// denyRest stands in for the identity middleware: it refuses any request
// without a bearer, so a route reached without one shows it skipped auth.
func denyRest(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") == "" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// testAPI answers the stripped path and counts every request reaching it.
func testAPI(hits *int) *http.ServeMux {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /x", func(w http.ResponseWriter, r *http.Request) {
		if hits != nil {
			*hits++
		}
		_, _ = io.WriteString(w, "path="+r.URL.Path)
	})
	mux.HandleFunc("POST /items", func(w http.ResponseWriter, _ *http.Request) {
		if hits != nil {
			*hits++
		}
		w.WriteHeader(http.StatusCreated)
	})
	return mux
}

type apiEnv struct {
	idp      identity.Provider
	account  identity.AccountRoutes
	frontend fstest.MapFS
	drain    chan struct{}
	rest     *http.ServeMux
	stream   *http.ServeMux
}

func (e apiEnv) handler(hits *int) http.Handler {
	rest := e.rest
	if rest == nil {
		rest = testAPI(hits)
	}
	idp := e.idp
	if idp == nil {
		idp = provider{}
	}
	c := Config{
		Ready:        func() app.Readiness { return app.Readiness{Ready: true} },
		Caps:         func() domain.Capabilities { return domain.Capabilities{} },
		Identity:     idp,
		Rest:         denyRest,
		Stream:       denyRest,
		Account:      e.account,
		Blob:         text("blob"),
		NativeRest:   rest,
		NativeStream: e.stream,
		Version:      "abc123",
		Drain:        e.drain,
	}
	if e.frontend != nil {
		c.Frontend = e.frontend
	}
	return New(c)
}

func serve(h http.Handler, method, path string, bearer bool) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	r := httptest.NewRequest(method, path, nil)
	r.Header.Set("Origin", "https://app.example.com")
	if bearer {
		r.Header.Set("Authorization", "Bearer x")
	}
	h.ServeHTTP(rec, r)
	return rec
}

func TestNativeRoutesKeepTheirMiddlewareOnPublicOverlap(t *testing.T) {
	rest, stream, public := http.NewServeMux(), http.NewServeMux(), http.NewServeMux()
	rest.Handle("GET /items/{id}", text("rest"))
	stream.Handle("GET /items/{id}/events", text("stream"))
	for _, path := range []string{"/items/one", "/items/one/events", "/hooks/incoming"} {
		public.Handle("GET "+path, text("public"))
	}
	h := New(Config{NativeRest: rest, NativeStream: stream, Rest: denyRest, Stream: denyRest, Public: public})
	for path, want := range map[string]string{"/api/items/one": "rest", "/api/items/one/events": "stream"} {
		if rec := serve(h, http.MethodGet, path, false); rec.Code != http.StatusUnauthorized {
			t.Errorf("anonymous %s: %d", path, rec.Code)
		}
		if got := serve(h, http.MethodGet, path, true).Body.String(); got != want {
			t.Errorf("%s: got %q, want %q", path, got, want)
		}
	}
	if got := serve(h, http.MethodGet, "/api/hooks/incoming", false).Body.String(); got != "public" {
		t.Fatalf("independent route: %q", got)
	}
}

func TestAPIPrefixRoutesToStrippedPath(t *testing.T) {
	var hits int
	h := apiEnv{}.handler(&hits)
	if rec := serve(h, "GET", "/api/x", true); rec.Code != 200 || rec.Body.String() != "path=/x" {
		t.Fatalf("GET /api/x = %d %q, want 200 path=/x", rec.Code, rec.Body.String())
	}
	if rec := serve(h, "POST", "/api/items", true); rec.Code != http.StatusCreated {
		t.Fatalf("POST /api/items = %d, want 201", rec.Code)
	}
	if rec := serve(h, "GET", "/api/x", false); rec.Code != http.StatusUnauthorized {
		t.Fatalf("GET /api/x without a credential = %d, want the middleware's 401", rec.Code)
	}
	if rec := serve(h, "GET", "/api/blob/k", false); rec.Body.String() != "blob" {
		t.Fatalf("GET /api/blob/k = %d %q, want the unauthenticated blob handler", rec.Code, rec.Body.String())
	}
	if rec := serve(h, "GET", "/blob/k", false); rec.Code != http.StatusNotFound {
		t.Fatalf("GET /blob/k = %d, want 404 (blobs moved under /api)", rec.Code)
	}
}

// An unclean path is redirected to its cleaned form with /api kept.
func TestUncleanPathRedirectKeepsAPIPrefix(t *testing.T) {
	var hits int
	h := apiEnv{}.handler(&hits)
	for _, p := range []string{"/api//x", "//api/x", "/api/./x"} {
		rec := serve(h, "GET", p, true)
		if rec.Code != http.StatusTemporaryRedirect || rec.Header().Get("Location") != "/api/x" {
			t.Errorf("GET %s = %d Location %q, want 307 /api/x", p, rec.Code, rec.Header().Get("Location"))
		}
	}
	if hits != 0 {
		t.Fatalf("redirects reached the API %d times", hits)
	}
}

func TestPathsOutsideAPIPrefixAreNotFound(t *testing.T) {
	for _, method := range []string{"GET", "POST"} {
		for _, p := range []string{"/", "/health", "/x", "/items", "/other/path", "/chat/abc"} {
			var hits int
			rec := serve(apiEnv{}.handler(&hits), method, p, true)
			if rec.Code != http.StatusNotFound || hits != 0 {
				t.Errorf("%s %s = %d (API hits %d), want 404 and no hit", method, p, rec.Code, hits)
			}
		}
	}
}

func TestCORSHeadersOnEveryResponse(t *testing.T) {
	var hits int
	h := apiEnv{}.handler(&hits)
	for _, tc := range []struct {
		method, path string
		bearer       bool
	}{{"GET", "/capabilities", false}, {"POST", "/capabilities", false},
		{"GET", "/api/health", false}, {"POST", "/api/items", true}, {"GET", "/api/missing", true},
		{"GET", "/api/x", false}, {"GET", "/api/blob/k", false}} {
		rec := serve(h, tc.method, tc.path, tc.bearer)
		for k, v := range wantCORS {
			if got := rec.Header().Get(k); got != v {
				t.Errorf("%s %s: %s = %q, want %q", tc.method, tc.path, k, got, v)
			}
		}
	}
	if rec := serve(h, "POST", "/capabilities", false); rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("POST /capabilities = %d, want 405", rec.Code)
	}
}

// A preflight is 204 before routing and authentication, with no
// credential, and nothing reaches the API.
func TestPreflightAnsweredBeforeRouting(t *testing.T) {
	for _, p := range []string{"/capabilities", "/api/items", "/api/x", "/api/health", "/api/missing"} {
		var hits int
		rec := serve(apiEnv{}.handler(&hits), http.MethodOptions, p, false)
		if rec.Code != http.StatusNoContent || rec.Body.Len() != 0 || hits != 0 {
			t.Errorf("OPTIONS %s = %d body %q hits %d, want 204, empty, none", p, rec.Code, rec.Body.String(), hits)
		}
		if got := rec.Header().Get("Access-Control-Allow-Origin"); got != "*" {
			t.Errorf("OPTIONS %s: Allow-Origin %q", p, got)
		}
	}
}

// loginProvider has public login routes, as the oidc provider does, and
// accountRoutes the signed-in account routes wire hands with it; each
// answers its name and the path it saw.
type loginProvider struct{ provider }

func (loginProvider) Routes() http.Handler {
	mux := http.NewServeMux()
	for _, pattern := range []string{"GET /auth/login", "GET /auth/callback", "POST /auth/logout"} {
		mux.HandleFunc(pattern, func(w http.ResponseWriter, r *http.Request) { _, _ = io.WriteString(w, "login "+r.URL.Path) })
	}
	return mux
}

type accountRoutes struct{}

func (accountRoutes) AccountRoutes() ([]string, http.Handler) {
	return []string{"/auth/userinfo", "/user/"}, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, "account "+r.URL.Path)
	})
}

// TestAuthRoutesUnderAPI: login routes live at /api/auth/ without a
// credential, and account routes behind the middleware; every other /api/
// path is still the API's. A bare /auth/ path is 404.
func TestAuthRoutesUnderAPI(t *testing.T) {
	var hits int
	h := apiEnv{idp: loginProvider{}, account: accountRoutes{}}.handler(&hits)
	for _, c := range []struct {
		method, path string
		bearer       bool
		code         int
		body         string
	}{
		{"GET", "/api/auth/login", false, 200, "login /auth/login"},
		{"GET", "/api/auth/callback", false, 200, "login /auth/callback"},
		{"POST", "/api/auth/logout", false, 200, "login /auth/logout"},
		{"GET", "/auth/login", false, 404, "404 page not found\n"},
		{"GET", "/api/auth/userinfo", false, 401, ""},
		{"GET", "/api/auth/userinfo", true, 200, "account /auth/userinfo"},
		{"POST", "/api/user/avatar", false, 401, ""},
		{"POST", "/api/user/avatar", true, 200, "account /user/avatar"},
		{"GET", "/api/user/u1/avatar", true, 200, "account /user/u1/avatar"},
		{"GET", "/api/x", true, 200, "path=/x"},
		{"POST", "/api/auth/ticket", true, 404, "404 page not found\n"},
	} {
		rec := serve(h, c.method, c.path, c.bearer)
		if rec.Code != c.code || c.body != "" && rec.Body.String() != c.body {
			t.Errorf("%s %s (bearer %v) = %d %q, want %d %q", c.method, c.path, c.bearer, rec.Code, rec.Body, c.code, c.body)
		}
	}
	if hits != 1 {
		t.Fatalf("the API was reached %d times; want only by /api/x", hits)
	}

	hits = 0
	plain := apiEnv{}.handler(&hits)
	if rec := serve(plain, "GET", "/api/auth/userinfo", true); rec.Code != http.StatusNotFound || hits != 0 {
		t.Fatalf("without login routes /api/auth/userinfo = %d (hits %d); want fallback JSON 404", rec.Code, hits)
	}
}

// TestBareAuthIsNotFound: a bare /auth/ path is 404 even with the SPA
// fallback mounted, as the old system served pages only under /api/; the
// login routes stay at /api/auth/.
func TestBareAuthIsNotFound(t *testing.T) {
	var hits int
	h := apiEnv{idp: loginProvider{}, frontend: fstest.MapFS{
		"index.html": &fstest.MapFile{Data: []byte("spa")},
	}}.handler(&hits)
	for _, c := range []struct{ method, path string }{
		{"GET", "/auth"}, {"GET", "/auth/login"}, {"GET", "/auth/callback"}, {"POST", "/auth/logout"},
	} {
		if rec := serve(h, c.method, c.path, false); rec.Code != http.StatusNotFound {
			t.Errorf("%s %s = %d %q; want 404", c.method, c.path, rec.Code, rec.Body)
		}
	}
	if rec := serve(h, "GET", "/api/auth/login", false); rec.Code != 200 || rec.Body.String() != "login /auth/login" {
		t.Fatalf("GET /api/auth/login = %d %q; want the provider's login", rec.Code, rec.Body)
	}
	if rec := serve(h, "GET", "/chat/abc", false); rec.Code != 200 || rec.Body.String() != "spa" {
		t.Fatalf("GET /chat/abc = %d %q; want the SPA fallback", rec.Code, rec.Body)
	}
}

// Native stream routes under /api/ run behind Stream; every other method or
// path under /api/ stays behind Rest, with the /api prefix stripped and
// escaped path segments preserved.
func TestNativeStreamRoutesUseStreamMiddleware(t *testing.T) {
	rest := http.NewServeMux()
	stream := http.NewServeMux()
	echo := func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Path", r.URL.Path)
		w.Header().Set("X-ID", r.PathValue("id"))
	}
	stream.HandleFunc("GET /activity/stream", echo)
	stream.HandleFunc("GET /branches/{id}/events", echo)
	stream.HandleFunc("GET /environments/{id}/terminal", echo)
	rest.HandleFunc("GET /branches/{id}/leaf", echo)
	rest.HandleFunc("GET /environments/{id}", echo)

	h := New(Config{
		Ready:        func() app.Readiness { return app.Readiness{Ready: true} },
		Caps:         func() domain.Capabilities { return domain.Capabilities{} },
		Identity:     provider{},
		Rest:         tag("rest"),
		Stream:       tag("stream"),
		NativeRest:   rest,
		NativeStream: stream,
	})
	for _, c := range []struct {
		method, target, mw, wantPath, wantID string
		wantCode                             int
	}{
		{"GET", "/api/activity/stream", "stream", "/activity/stream", "", http.StatusOK},
		{"GET", "/api/branches/s1/events", "stream", "/branches/s1/events", "s1", http.StatusOK},
		{"GET", "/api/branches/a%2Fb/events", "stream", "/branches/a/b/events", "a/b", http.StatusOK},
		{"POST", "/api/branches/s1/events", "rest", "", "", http.StatusMethodNotAllowed},
		{"GET", "/api/branches/s1/leaf", "rest", "/branches/s1/leaf", "s1", http.StatusOK},
		{"GET", "/api/environments/c1/terminal", "stream", "/environments/c1/terminal", "c1", http.StatusOK},
		{"GET", "/api/environments/a%2Fb/terminal", "stream", "/environments/a/b/terminal", "a/b", http.StatusOK},
		{"GET", "/api/environments/c1", "rest", "/environments/c1", "c1", http.StatusOK},
	} {
		rec := serve(h, c.method, c.target, true)
		if rec.Code != c.wantCode || rec.Header().Get("X-MW") != c.mw ||
			rec.Header().Get("X-Path") != c.wantPath || rec.Header().Get("X-ID") != c.wantID {
			t.Errorf("%s %s = %d mw=%q path=%q id=%q, want %d mw=%q path=%q id=%q",
				c.method, c.target, rec.Code, rec.Header().Get("X-MW"), rec.Header().Get("X-Path"),
				rec.Header().Get("X-ID"), c.wantCode, c.mw, c.wantPath, c.wantID)
		}
	}
	if rec := serve(h, "GET", "/api/missing", true); rec.Code != http.StatusNotFound || rec.Header().Get("X-MW") != "rest" {
		t.Fatalf("GET /api/missing = %d mw=%q, want fallback 404 behind rest", rec.Code, rec.Header().Get("X-MW"))
	}
	if rec := serve(h, http.MethodOptions, "/api/branches/s1/events", false); rec.Code != http.StatusNoContent || rec.Header().Get("X-MW") != "" {
		t.Fatalf("OPTIONS /api/branches/s1/events = %d mw=%q, want 204 before auth", rec.Code, rec.Header().Get("X-MW"))
	}
}
