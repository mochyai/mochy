package builtin_test

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/identity"
	"github.com/mochyai/mochy/internal/identity/builtin"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/testkit/logicalclock"
)

func TestConfigValidation(t *testing.T) {
	t.Parallel()
	clk := logicalclock.New(start)
	sess := &fakeSessions{clock: clk, rows: map[string]sessionRow{}}
	st := &fakeStates{rows: map[string]identity.LoginState{}}
	for _, pw := range []string{"", "   ", "\t\n", "short", "1234567"} {
		_, err := builtin.New(builtin.Config{Password: kernel.NewSecret(pw)}, builtin.Deps{Sessions: sess, States: st, Clock: clk})
		if !errors.Is(err, builtin.ErrConfig) {
			t.Fatalf("password %q: err = %v, want ErrConfig", pw, err)
		}
	}
	if _, err := builtin.New(builtin.Config{Password: kernel.NewSecret("valid-pass")}, builtin.Deps{States: st, Clock: clk}); !errors.Is(err, builtin.ErrConfig) {
		t.Fatalf("nil sessions: err = %v, want ErrConfig", err)
	}
	if _, err := builtin.New(builtin.Config{Password: kernel.NewSecret("valid-pass")}, builtin.Deps{Sessions: sess, Clock: clk}); !errors.Is(err, builtin.ErrConfig) {
		t.Fatalf("nil states: err = %v, want ErrConfig", err)
	}
}

func TestLoginPasswordCheckAndRateLimit(t *testing.T) {
	t.Parallel()
	g := newRig(t)
	if g.p.ID() != "builtin" {
		t.Fatalf("ID = %q, want builtin", g.p.ID())
	}

	// Wrong passwords fail with 401 up to the burst budget (10 attempts).
	for i := range 10 {
		w := serveRoute(g.p, loginReq("wrong-password"))
		if w.Code != http.StatusUnauthorized {
			t.Fatalf("attempt %d: code = %d, want 401 (%s)", i+1, w.Code, w.Body.String())
		}
	}

	// Next attempt is rate-limited with 429 + Retry-After, even with the right password.
	w := serveRoute(g.p, loginReq(testPassword))
	if w.Code != http.StatusTooManyRequests || w.Header().Get("Retry-After") == "" {
		t.Fatalf("throttled attempt: code = %d, Retry-After = %q", w.Code, w.Header().Get("Retry-After"))
	}

	// Advancing the injected clock by one refill interval restores an attempt.
	g.advance(6 * time.Second)
	w = serveRoute(g.p, loginReq(testPassword))
	if w.Code != http.StatusOK {
		t.Fatalf("after refill: code = %d, want 200 (%s)", w.Code, w.Body.String())
	}
}

func TestLoginRejectsCrossOriginAndBadJSON(t *testing.T) {
	t.Parallel()
	g := newRig(t)

	cross := loginReq(testPassword)
	cross.Header.Set("Origin", "https://evil.example")
	if w := serveRoute(g.p, cross); w.Code != http.StatusForbidden {
		t.Fatalf("cross-origin login: code = %d, want 403", w.Code)
	}

	for name, payload := range map[string]string{
		"malformed": "{bad",
		"trailing":  `{"password":"x"}{"extra":1}`,
	} {
		r := httptest.NewRequest(http.MethodPost, "http://api.example/auth/login", bytes.NewBufferString(payload))
		if w := serveRoute(g.p, r); w.Code != http.StatusBadRequest {
			t.Errorf("%s: code = %d, want 400", name, w.Code)
		}
	}
}

func TestHTTPSReverseProxyWithoutSiteURL(t *testing.T) {
	t.Parallel()
	g := newRig(t)

	// Plain HTTP behind a TLS-terminating proxy: browser sends Origin: https://chat.example
	// and Sec-Fetch-Site: same-origin while r.TLS is nil and SiteURL is empty.
	login := httptest.NewRequest(http.MethodPost, "http://chat.example/auth/login",
		bytes.NewBufferString(`{"password":"`+testPassword+`"}`))
	login.Header.Set("Origin", "https://chat.example")
	login.Header.Set("Sec-Fetch-Site", "same-origin")
	w := serveRoute(g.p, login)
	if w.Code != http.StatusOK {
		t.Fatalf("HTTPS proxy login = %d: %s", w.Code, w.Body.String())
	}
	var session *http.Cookie
	for _, c := range w.Result().Cookies() {
		if c.Name == builtin.SessionCookie {
			session = c
			break
		}
	}
	if session == nil || !session.Secure || !session.HttpOnly || session.SameSite != http.SameSiteStrictMode {
		t.Fatalf("HTTPS proxy cookie = %+v, want Secure+HttpOnly+Strict", session)
	}

	// Subsequent same-origin API call behind the same TLS proxy authenticates cleanly.
	apiReq := httptest.NewRequest(http.MethodPost, "http://chat.example/api/chat", nil)
	apiReq.Header.Set("Origin", "https://chat.example")
	apiReq.Header.Set("Sec-Fetch-Site", "same-origin")
	apiReq.AddCookie(&http.Cookie{Name: builtin.SessionCookie, Value: session.Value})
	ext, err := g.p.Authenticate(context.Background(), apiReq)
	if err != nil || ext.Issuer != builtin.Issuer || ext.Subject != builtin.Subject {
		t.Fatalf("Authenticate behind TLS proxy = %+v, %v", ext, err)
	}

	// A cross-scheme request from http://chat.example carries Sec-Fetch-Site: same-site
	// (not same-origin) and must be rejected.
	downgrade := httptest.NewRequest(http.MethodPost, "http://chat.example/api/chat", nil)
	downgrade.Header.Set("Origin", "https://chat.example")
	downgrade.Header.Set("Sec-Fetch-Site", "same-site")
	downgrade.AddCookie(&http.Cookie{Name: builtin.SessionCookie, Value: session.Value})
	if _, err := g.p.Authenticate(context.Background(), downgrade); !errors.Is(err, identity.ErrRejected) {
		t.Fatalf("same-site downgrade err = %v, want ErrRejected", err)
	}
}

func TestLoginRedirectSanitizesReturnTo(t *testing.T) {
	t.Parallel()
	g := newRig(t)
	cases := []struct {
		raw  string
		want string
	}{
		{"", "/login"},
		{"/chat/c/abc?x=1#top", "/login?return_to=%2Fchat%2Fc%2Fabc%3Fx%3D1%23top"},
		{"http://api.example/chat/settings", "/login?return_to=%2Fchat%2Fsettings"},
		{"https://evil.example/chat", "/login"},
		{"//evil.example/chat", "/login"},
		{`/\evil.example/chat`, "/login"},
		{"/%5Cevil.example/chat", "/login"},
		{"https://user@api.example/chat", "/login"},
	}
	for _, tc := range cases {
		target := "http://api.example/auth/login"
		if tc.raw != "" {
			target += "?return_to=" + url.QueryEscape(tc.raw)
		}
		w := serveRoute(g.p, httptest.NewRequest(http.MethodGet, target, nil))
		if w.Code != http.StatusFound || w.Header().Get("Location") != tc.want {
			t.Errorf("return_to=%q: got %d %q, want 302 %q", tc.raw, w.Code, w.Header().Get("Location"), tc.want)
		}
	}
}

func TestConcurrentWrongPasswordsNeverExceedBurst(t *testing.T) {
	t.Parallel()
	g := newRig(t)
	const workers = 40
	var (
		wg             sync.WaitGroup
		got401, got429 atomic.Int32
		gotUnexpected  atomic.Int32
		startGate      = make(chan struct{})
	)
	for range workers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			req := loginReq("wrong-password")
			<-startGate
			w := serveRoute(g.p, req)
			switch w.Code {
			case http.StatusUnauthorized:
				got401.Add(1)
			case http.StatusTooManyRequests:
				got429.Add(1)
			default:
				gotUnexpected.Add(1)
			}
		}()
	}
	close(startGate)
	wg.Wait()
	if gotUnexpected.Load() != 0 || got401.Load() != 10 || got429.Load() != workers-10 {
		t.Fatalf("concurrent failures: 401=%d 429=%d other=%d, want 401=10 429=%d",
			got401.Load(), got429.Load(), gotUnexpected.Load(), workers-10)
	}
}

func TestRejectsForeignProviderSession(t *testing.T) {
	t.Parallel()
	g := newRig(t)
	tok, _, err := g.sessions.Start(context.Background(), identity.External{
		Issuer:  "https://idp.example",
		Subject: "user-1",
	})
	if err != nil {
		t.Fatalf("Start foreign session: %v", err)
	}
	req := httptest.NewRequest(http.MethodGet, "http://api.example/api/chat", nil)
	req.Header.Set("Authorization", "Bearer "+tok)
	if _, err := g.p.Authenticate(context.Background(), req); !errors.Is(err, identity.ErrRejected) {
		t.Fatalf("foreign session err = %v, want ErrRejected", err)
	}
}

func TestPerAccountRateLimitIsolation(t *testing.T) {
	t.Parallel()
	g := newRig(t)
	accountReq := func(account, pw string) *http.Request {
		r := httptest.NewRequest(http.MethodPost, "http://api.example/auth/login",
			bytes.NewBufferString(`{"account":"`+account+`","password":"`+pw+`"}`))
		r.Header.Set("Content-Type", "application/json")
		return r
	}
	// Exhaust account "alice".
	for range 10 {
		if w := serveRoute(g.p, accountReq("alice", "wrong-password")); w.Code != http.StatusUnauthorized {
			t.Fatalf("alice attempt: got %d, want 401", w.Code)
		}
	}
	if w := serveRoute(g.p, accountReq("alice", testPassword)); w.Code != http.StatusTooManyRequests {
		t.Fatalf("alice locked: got %d, want 429", w.Code)
	}
	// Another account "bob" is unaffected by alice's failures.
	if w := serveRoute(g.p, accountReq("bob", testPassword)); w.Code != http.StatusOK {
		t.Fatalf("bob login while alice throttled: got %d, want 200", w.Code)
	}
}

func TestRandomUsernameSprayBoundedByGlobalRateLimit(t *testing.T) {
	t.Parallel()
	g := newRig(t)
	accountReq := func(account, pw string) *http.Request {
		r := httptest.NewRequest(http.MethodPost, "http://api.example/auth/login",
			bytes.NewBufferString(`{"account":"`+account+`","password":"`+pw+`"}`))
		r.Header.Set("Content-Type", "application/json")
		return r
	}
	// Rotating arbitrary usernames cannot bypass the global single-password burst (30).
	for i := range 30 {
		w := serveRoute(g.p, accountReq("spray-"+string(rune('a'+i/26))+string(rune('a'+i%26)), "wrong-password"))
		if w.Code != http.StatusUnauthorized {
			t.Fatalf("spray attempt %d: got %d, want 401", i+1, w.Code)
		}
	}
	w := serveRoute(g.p, accountReq("spray-overflow", "wrong-password"))
	if w.Code != http.StatusTooManyRequests || w.Header().Get("Retry-After") == "" {
		t.Fatalf("31st distinct username: got %d (Retry-After=%q), want 429", w.Code, w.Header().Get("Retry-After"))
	}
	// Advancing the clock replenishes one global token.
	g.advance(6 * time.Second)
	if w := serveRoute(g.p, accountReq("fresh-user", testPassword)); w.Code != http.StatusOK {
		t.Fatalf("after global refill: got %d, want 200", w.Code)
	}
}
