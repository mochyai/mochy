package oidc

import (
	"bytes"
	"context"
	"crypto/rand"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/identity"
	"github.com/mochyai/mochy/internal/identity/oidc/oidctest"
	"github.com/mochyai/mochy/internal/testkit/logicalclock"
)

var start = time.Date(2026, 11, 1, 12, 0, 0, 0, time.UTC)

// states is an in-memory identity.LoginStates shared by a rig's providers.
type states struct {
	mu   sync.Mutex
	rows map[string]identity.LoginState
}

func (s *states) Put(_ context.Context, state string, st identity.LoginState, _ time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.rows[state] = st
	return nil
}

func (s *states) Take(_ context.Context, state string, now time.Time) (identity.LoginState, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	st, ok := s.rows[state]
	delete(s.rows, state)
	if !ok || !now.Before(st.ExpiresAt) {
		return identity.LoginState{}, identity.ErrRejected
	}
	return st, nil
}

// sessions is an in-memory identity.Sessions shared by a rig's providers,
// standing in for the deployment's session rows (identity/app's Sessions
// on identity/data is tested against both engines on its own). down makes
// every call undetermined; stall makes the next Verify wait for its ctx.
type sessions struct {
	clock *logicalclock.Clock

	mu      sync.Mutex
	rows    map[string]sessionRow
	started []identity.External
	down    bool
	stall   bool
}

type sessionRow struct {
	ext     identity.External
	expires time.Time
}

const sessionTTL = 30 * 24 * time.Hour

func (s *sessions) Start(_ context.Context, ext identity.External) (string, time.Time, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.down {
		return "", time.Time{}, fmt.Errorf("sessions: %w", identity.ErrUndetermined)
	}
	tok := rand.Text()
	exp := s.clock.Now().Add(sessionTTL)
	s.rows[tok] = sessionRow{ext, exp}
	s.started = append(s.started, ext)
	return tok, exp, nil
}

func (s *sessions) Verify(ctx context.Context, tok string) (identity.External, error) {
	s.mu.Lock()
	down, stall := s.down, s.stall
	s.stall = false
	row, ok := s.rows[tok]
	s.mu.Unlock()
	if stall {
		<-ctx.Done()
		return identity.External{}, fmt.Errorf("sessions: %w: %w", identity.ErrUndetermined, ctx.Err())
	}
	switch {
	case down:
		return identity.External{}, fmt.Errorf("sessions: %w", identity.ErrUndetermined)
	case !ok || !s.clock.Now().Before(row.expires):
		return identity.External{}, fmt.Errorf("sessions: %w", identity.ErrRejected)
	}
	ext := identity.External{Issuer: row.ext.Issuer, Subject: row.ext.Subject, SessionID: tok[:8], Expires: row.expires}
	return ext, nil
}

func (s *sessions) End(_ context.Context, tok string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.down {
		return fmt.Errorf("sessions: %w", identity.ErrUndetermined)
	}
	delete(s.rows, tok)
	return nil
}

func (s *sessions) lastStarted() identity.External {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.started) == 0 {
		return identity.External{}
	}
	return s.started[len(s.started)-1]
}

// syncBuffer is a log sink safe for the concurrent case.
type syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

// rig is one fake issuer with a provider on it.
type rig struct {
	t        *testing.T
	clock    *logicalclock.Clock
	idp      *oidctest.IdP
	states   *states
	sessions *sessions
	logs     *syncBuffer
	p        *Provider
}

const frontend = "https://app.example"

func newRig(t *testing.T, edit ...func(*Config)) *rig {
	t.Helper()
	clock := logicalclock.New(start)
	g := &rig{t: t, clock: clock, idp: oidctest.New(t, clock.Now), states: &states{rows: map[string]identity.LoginState{}},
		sessions: &sessions{clock: clock, rows: map[string]sessionRow{}}, logs: &syncBuffer{}}
	g.p = g.provider(edit...)
	return g
}

// provider is another instance on the rig's issuer, state store and
// session store, as a second process of one deployment is.
func (g *rig) provider(edit ...func(*Config)) *Provider {
	g.t.Helper()
	cfg := Config{Issuer: g.idp.URL(), ClientID: oidctest.ClientID, RedirectURL: "https://api.example/api/auth/callback",
		FrontendURL: frontend}
	for _, e := range edit {
		e(&cfg)
	}
	p, err := New(cfg, Deps{Sessions: g.sessions, States: g.states, Clock: g.clock,
		Log: slog.New(slog.NewTextHandler(g.logs, nil))})
	if err != nil {
		g.t.Fatal(err)
	}
	return p
}

func (g *rig) advance(d time.Duration) { g.clock.AdvanceTo(g.clock.Now().Add(d)) }

// request is a same-origin request to the API as the deployment serves it.
func request() *http.Request {
	return httptest.NewRequest(http.MethodGet, "https://api.example/api/x", nil)
}

func bearer(tok string) *http.Request {
	r := request()
	r.Header.Set("Authorization", "Bearer "+tok)
	return r
}

func withCookies(r *http.Request, kv ...string) *http.Request {
	for i := 0; i+1 < len(kv); i += 2 {
		r.AddCookie(&http.Cookie{Name: kv[i], Value: kv[i+1]})
	}
	return r
}

func serveRoute(p *Provider, r *http.Request) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	p.Routes().ServeHTTP(w, r)
	return w
}

// begin runs /auth/login on p; it returns the response and the IdP's
// authorize URL.
func (g *rig) begin(p *Provider, returnTo string) *httptest.ResponseRecorder {
	g.t.Helper()
	target := "/auth/login"
	if returnTo != "" {
		target += "?return_to=" + url.QueryEscape(returnTo)
	}
	w := serveRoute(p, httptest.NewRequest(http.MethodGet, target, nil))
	if w.Code != http.StatusFound {
		g.t.Fatalf("login = %d %s", w.Code, w.Body)
	}
	return w
}

// callbackFor is the callback request a browser sends after the IdP
// approved subject at the login w started, with the cookies that login
// set (the state cookie).
func (g *rig) callbackFor(w *httptest.ResponseRecorder, subject string) *http.Request {
	g.t.Helper()
	back, err := url.Parse(g.idp.Approve(w.Header().Get("Location"), subject))
	if err != nil {
		g.t.Fatal(err)
	}
	r := httptest.NewRequest(http.MethodGet, "/auth/callback?"+back.RawQuery, nil)
	for _, c := range w.Result().Cookies() {
		r.AddCookie(&http.Cookie{Name: c.Name, Value: c.Value})
	}
	return r
}

// login runs /auth/login on the rig's provider and the IdP's approval for
// subject; it returns the callback request the browser then sends.
func (g *rig) login(subject, returnTo string) *http.Request {
	g.t.Helper()
	return g.callbackFor(g.begin(g.p, returnTo), subject)
}

// signIn completes a login of subject and returns the session token.
func (g *rig) signIn(subject string) string {
	g.t.Helper()
	w := serveRoute(g.p, g.login(subject, ""))
	c := cookieOf(w.Result(), SessionCookie)
	if w.Code != http.StatusFound || c == nil || c.Value == "" {
		g.t.Fatalf("callback = %d, session cookie %+v (%s)", w.Code, c, w.Body)
	}
	return c.Value
}

func cookieOf(resp *http.Response, name string) *http.Cookie {
	for _, c := range resp.Cookies() {
		if c.Name == name {
			return c
		}
	}
	return nil
}

// stateCookieOf is the state cookie a login response set.
func stateCookieOf(resp *http.Response) *http.Cookie {
	for _, c := range resp.Cookies() {
		if strings.HasPrefix(c.Name, StateCookiePrefix) {
			return c
		}
	}
	return nil
}
