package httpmw_test

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/identity"
	"github.com/mochyai/mochy/internal/identity/app"
	"github.com/mochyai/mochy/internal/identity/domain"
	"github.com/mochyai/mochy/internal/identity/httpmw"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/testkit/logicalclock"
)

var start = time.Date(2026, 10, 31, 12, 0, 0, 0, time.UTC)

// shortSession is how long "Bearer short" lasts, less than the handshake
// bound of a stream.
const shortSession = 5 * time.Minute

// provider accepts "Bearer good" (session sess-1, expiring after an hour),
// "Bearer short" (sess-short, expiring after shortSession) and fails
// "Bearer down" as undetermined.
type provider struct{}

func (provider) ID() string           { return "fake" }
func (provider) Routes() http.Handler { return nil }

func (provider) Authenticate(_ context.Context, r *http.Request) (identity.External, error) {
	switch r.Header.Get("Authorization") {
	case "Bearer good":
		return identity.External{Issuer: "single", Subject: "owner", SessionID: "sess-1",
			Profile: identity.ProfileClaims{DisplayName: "Ann"}, Expires: start.Add(time.Hour)}, nil
	case "Bearer short":
		return identity.External{Issuer: "single", Subject: "owner", SessionID: "sess-short",
			Profile: identity.ProfileClaims{DisplayName: "Ann"}, Expires: start.Add(shortSession)}, nil
	case "Bearer local":
		return identity.External{Issuer: "single", Subject: "owner",
			Profile: identity.ProfileClaims{DisplayName: "Ann"}}, nil
	case "Bearer down":
		return identity.External{}, fmt.Errorf("fake: %w", identity.ErrUndetermined)
	}
	return identity.External{}, fmt.Errorf("fake: %w", identity.ErrRejected)
}

type env struct {
	accounts *accounts
	clock    *logicalclock.Clock
	feed     feed
	svc      *app.Service
}

func newEnv(t *testing.T) env {
	t.Helper()
	accts := &accounts{rows: make(map[domain.SubjectRef]domain.Account)}
	clock := logicalclock.New(start)
	f := feed{in: make(chan store.Hint)}
	svc := app.NewService(app.Config{Accounts: accts, Sessions: liveSessions{}, Feed: f, Clock: clock})
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	go svc.WatchRevocations(ctx)
	return env{accounts: accts, clock: clock, feed: f, svc: svc}
}

// echo answers 200 with the caller's subject, or 500 without a Principal.
var echo = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
	p, ok := identity.PrincipalFrom(r.Context())
	if !ok {
		http.Error(w, "no principal", http.StatusInternalServerError)
		return
	}
	fmt.Fprint(w, p.Subject)
})

func serve(h http.Handler, method, target, auth string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, target, nil)
	if auth != "" {
		r.Header.Set("Authorization", auth)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

func TestMiddleware(t *testing.T) {
	e := newEnv(t)
	h := httpmw.Middleware(provider{}, e.svc)(echo)
	for _, c := range []struct {
		name, auth string
		code       int
		retryAfter bool
	}{
		{"no credential", "", http.StatusUnauthorized, false},
		{"bad credential", "Bearer nope", http.StatusUnauthorized, false},
		{"provider undetermined", "Bearer down", http.StatusServiceUnavailable, true},
		{"valid", "Bearer good", http.StatusOK, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			w := serve(h, http.MethodGet, "/x", c.auth)
			if w.Code != c.code {
				t.Fatalf("status = %d; want %d (%s)", w.Code, c.code, w.Body)
			}
			if got := w.Header().Get("Retry-After") != ""; got != c.retryAfter {
				t.Fatalf("Retry-After present = %v; want %v", got, c.retryAfter)
			}
			if c.code == http.StatusOK && w.Body.String() != "owner" {
				t.Fatalf("body = %q; want the resolved subject", w.Body)
			}
		})
	}
}

func TestMiddlewareStoreDown(t *testing.T) {
	e := newEnv(t)
	e.accounts.down = true
	w := serve(httpmw.Middleware(provider{}, e.svc)(echo), http.MethodGet, "/x", "Bearer good")
	if w.Code != http.StatusServiceUnavailable || w.Header().Get("Retry-After") == "" {
		t.Fatalf("status = %d, Retry-After %q; want 503 with Retry-After", w.Code, w.Header().Get("Retry-After"))
	}
}

// A successful lookup cannot authorize the next request if its own
// lookup fails. Only the following request can use the recovered store.
func TestMiddlewareTransientLookupFailure(t *testing.T) {
	e := newEnv(t)
	handled := 0
	h := httpmw.Middleware(provider{}, e.svc)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		handled++
		echo.ServeHTTP(w, r)
	}))
	get := func() *httptest.ResponseRecorder { return serve(h, http.MethodGet, "/x", "Bearer local") }
	if w := get(); w.Code != http.StatusOK || handled != 1 {
		t.Fatalf("initial lookup: status %d, handled %d", w.Code, handled)
	}
	e.accounts.nextErr = fmt.Errorf("account lookup: %w", store.ErrRetryable)
	w := get()
	if w.Code != http.StatusServiceUnavailable || w.Header().Get("Retry-After") == "" || handled != 1 {
		t.Fatalf("transient failure: status %d, Retry-After %q, handled %d", w.Code, w.Header().Get("Retry-After"), handled)
	}
	if w := get(); w.Code != http.StatusOK || handled != 2 {
		t.Fatalf("recovered lookup: status %d, handled %d", w.Code, handled)
	}
}

// The handler sees the External the provider verified, so the old
// userinfo can answer the login's email.
func TestMiddlewareCarriesExternal(t *testing.T) {
	e := newEnv(t)
	var got identity.External
	h := httpmw.Middleware(provider{}, e.svc)(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		got, _ = identity.ExternalFrom(r.Context())
	}))
	serve(h, http.MethodGet, "/x", "Bearer good")
	if got.SessionID != "sess-1" || got.Profile.DisplayName != "Ann" {
		t.Fatalf("External in the handler %+v", got)
	}
	if _, ok := identity.ExternalFrom(context.Background()); ok {
		t.Fatal("ExternalFrom outside the middleware")
	}
}
