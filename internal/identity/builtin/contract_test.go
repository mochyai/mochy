package builtin_test

import (
	"bytes"
	"context"
	"crypto/rand"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/identity"
	"github.com/mochyai/mochy/internal/identity/builtin"
	"github.com/mochyai/mochy/internal/identity/identitytest"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/testkit/contract"
	"github.com/mochyai/mochy/internal/testkit/logicalclock"
)

var start = time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)

const (
	testPassword = "correct-horse-battery-staple"
	sessionTTL   = 30 * 24 * time.Hour
)

type fakeSessions struct {
	clock *logicalclock.Clock

	mu    sync.Mutex
	rows  map[string]sessionRow
	down  bool
	stall bool
}

type sessionRow struct {
	ext     identity.External
	expires time.Time
}

func (s *fakeSessions) Start(_ context.Context, ext identity.External) (string, time.Time, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.down {
		return "", time.Time{}, fmt.Errorf("sessions: %w", identity.ErrUndetermined)
	}
	tok := rand.Text()
	exp := s.clock.Now().Add(sessionTTL)
	s.rows[tok] = sessionRow{ext: ext, expires: exp}
	return tok, exp, nil
}

func (s *fakeSessions) Verify(ctx context.Context, tok string) (identity.External, error) {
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
	return identity.External{
		Issuer:    row.ext.Issuer,
		Subject:   row.ext.Subject,
		SessionID: tok[:8],
		Expires:   row.expires,
	}, nil
}

func (s *fakeSessions) End(_ context.Context, tok string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.down {
		return fmt.Errorf("sessions: %w", identity.ErrUndetermined)
	}
	delete(s.rows, tok)
	return nil
}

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

type fakeStates struct {
	mu   sync.Mutex
	rows map[string]identity.LoginState
	down bool
}

func (s *fakeStates) Put(_ context.Context, state string, st identity.LoginState, _ time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.down {
		return fmt.Errorf("states: %w", identity.ErrUndetermined)
	}
	s.rows[state] = st
	return nil
}

func (s *fakeStates) Take(_ context.Context, state string, now time.Time) (identity.LoginState, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.down {
		return identity.LoginState{}, fmt.Errorf("states: %w", identity.ErrUndetermined)
	}
	st, ok := s.rows[state]
	delete(s.rows, state)
	if !ok || !now.Before(st.ExpiresAt) {
		return identity.LoginState{}, identity.ErrRejected
	}
	return st, nil
}

type rig struct {
	t        *testing.T
	clock    *logicalclock.Clock
	sessions *fakeSessions
	states   *fakeStates
	logs     *syncBuffer
	p        *builtin.Provider
}

func newRig(t *testing.T, edit ...func(*builtin.Config)) *rig {
	t.Helper()
	clk := logicalclock.New(start)
	g := &rig{
		t:        t,
		clock:    clk,
		sessions: &fakeSessions{clock: clk, rows: map[string]sessionRow{}},
		states:   &fakeStates{rows: map[string]identity.LoginState{}},
		logs:     &syncBuffer{},
	}
	g.p = g.provider(edit...)
	return g
}

func (g *rig) provider(edit ...func(*builtin.Config)) *builtin.Provider {
	g.t.Helper()
	cfg := builtin.Config{Password: kernel.NewSecret(testPassword)}
	for _, fn := range edit {
		fn(&cfg)
	}
	p, err := builtin.New(cfg, builtin.Deps{
		Sessions: g.sessions,
		States:   g.states,
		Clock:    g.clock,
		Log:      slog.New(slog.NewTextHandler(g.logs, nil)),
	})
	if err != nil {
		g.t.Fatal(err)
	}
	return p
}

func (g *rig) advance(d time.Duration) { g.clock.AdvanceTo(g.clock.Now().Add(d)) }

func request() *http.Request {
	return httptest.NewRequest(http.MethodGet, "http://api.example/api/x", nil)
}

func bearer(tok string) *http.Request {
	r := request()
	r.Header.Set("Authorization", "Bearer "+tok)
	return r
}

func serveRoute(p *builtin.Provider, r *http.Request) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	p.Routes().ServeHTTP(w, r)
	return w
}

func loginReq(password string) *http.Request {
	body := bytes.NewBufferString(`{"password":"` + password + `"}`)
	r := httptest.NewRequest(http.MethodPost, "http://api.example/auth/login", body)
	r.Header.Set("Content-Type", "application/json")
	return r
}

func (g *rig) signIn() string {
	g.t.Helper()
	w := serveRoute(g.p, loginReq(testPassword))
	var session *http.Cookie
	for _, c := range w.Result().Cookies() {
		if c.Name == builtin.SessionCookie {
			session = c
			break
		}
	}
	if w.Code != http.StatusOK || session == nil || session.Value == "" {
		g.t.Fatalf("login = %d, cookie %+v (%s)", w.Code, session, w.Body.String())
	}
	return session.Value
}

func TestContract(t *testing.T) {
	t.Parallel()
	identitytest.Run(t, func(t *testing.T) identitytest.Env {
		g := newRig(t)
		other := newRig(t)
		foreign := other.signIn()
		cross := func(h map[string]string) func(*testing.T) *http.Request {
			return func(t *testing.T) *http.Request {
				r := request()
				r.AddCookie(&http.Cookie{Name: builtin.SessionCookie, Value: g.signIn()})
				for k, v := range h {
					r.Header.Set(k, v)
				}
				return r
			}
		}
		return identitytest.Env{
			Provider:      g.p,
			NotApplicable: contract.NotApplicable{"BrowserGrant": "the login route sets the session cookie; there is no grant"},
			Other:         g.provider(),
			Request:       request,
			Issue:         func(*testing.T) string { return g.signIn() },
			Invalid: map[string]func(*testing.T) *http.Request{
				"another deployment's session":      func(*testing.T) *http.Request { return bearer(foreign) },
				"raw password as bearer":            func(*testing.T) *http.Request { return bearer(testPassword) },
				"session cookie, cross-site origin": cross(map[string]string{"Origin": "https://evil.example"}),
				"session cookie, same-site sibling": cross(map[string]string{"Sec-Fetch-Site": "same-site"}),
				"session cookie, cross-site WS":     cross(map[string]string{"Origin": "https://evil.example", "Upgrade": "websocket"}),
			},
			RouteRequests: func(t *testing.T) []*http.Request {
				return []*http.Request{
					httptest.NewRequest(http.MethodGet, "http://api.example/auth/login", nil),
					loginReq(testPassword),
					httptest.NewRequest(http.MethodPost, "http://api.example/auth/logout", nil),
				}
			},
			SessionCookies:   []string{builtin.SessionCookie},
			CredentialCookie: builtin.SessionCookie,
			Expire:           func(*testing.T) { g.advance(2 * sessionTTL) },
			Break:            func(*testing.T) { g.sessions.mu.Lock(); g.sessions.down = true; g.sessions.mu.Unlock() },
			Stall:            func(*testing.T) { g.sessions.mu.Lock(); g.sessions.stall = true; g.sessions.mu.Unlock() },
			Logout: func(t *testing.T, tok string) {
				r := httptest.NewRequest(http.MethodPost, "http://api.example/auth/logout", nil)
				r.Header.Set("Authorization", "Bearer "+tok)
				if w := serveRoute(g.p, r); w.Code != http.StatusOK {
					t.Fatalf("logout = %d", w.Code)
				}
			},
			Secrets: []string{testPassword},
			Logs:    g.logs.String,
		}
	})
}
