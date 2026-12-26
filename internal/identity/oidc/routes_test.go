package oidc

import (
	"crypto/sha256"
	"encoding/base64"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"testing"
	"testing/synctest"
	"time"

	"github.com/mochyai/mochy/internal/identity/oidc/oidctest"
)

// TestLogin: /auth/login redirects to the IdP with a 32-byte state and a
// PKCE S256 challenge of a 32-byte verifier, both kept for StateTTL with
// where to land; the state is also set in a Lax cookie of this browser;
// return_to lands only on the frontend's origin.
func TestLogin(t *testing.T) {
	for _, c := range []struct{ returnTo, want string }{
		{"", frontend},
		{"/chat/t1?x=1", frontend + "/chat/t1?x=1"},
		{frontend + "/settings", frontend + "/settings"},
		{"https://evil.example/x", frontend},
		{"//evil.example/x", frontend},
		{"https://user@app.example/x", frontend},
		{"http://app.example/x", frontend},
	} {
		g := newRig(t)
		w := g.begin(g.p, c.returnTo)
		loc, err := url.Parse(w.Header().Get("Location"))
		if err != nil || loc.Scheme+"://"+loc.Host != g.idp.URL() || loc.Path != "/oauth/authorize" {
			t.Fatalf("Location %q: want the IdP's authorize endpoint", w.Header().Get("Location"))
		}
		q := loc.Query()
		state, challenge := q.Get("state"), q.Get("code_challenge")
		if raw, err := base64.RawURLEncoding.DecodeString(state); err != nil || len(raw) != 32 {
			t.Fatalf("state %q: want 32 random bytes, base64url", state)
		}
		if q.Get("code_challenge_method") != "S256" || q.Get("redirect_uri") != "https://api.example/api/auth/callback" ||
			q.Get("client_id") != oidctest.ClientID || q.Get("scope") != "openid profile email" {
			t.Fatalf("authorize query %v", q)
		}
		sc := stateCookieOf(w.Result())
		if len(w.Result().Cookies()) != 1 || sc == nil || sc.Value != state || sc.Name != stateCookie(state) || !sc.HttpOnly ||
			sc.SameSite != http.SameSiteLaxMode || sc.Path != "/" || sc.MaxAge != int(StateTTL.Seconds()) {
			t.Fatalf("cookies %v; want one Lax HttpOnly state cookie living StateTTL", w.Result().Cookies())
		}
		st, ok := g.states.rows[state]
		if !ok {
			t.Fatal("state not stored")
		}
		if raw, err := base64.RawURLEncoding.DecodeString(st.Verifier); err != nil || len(raw) != 32 {
			t.Fatalf("verifier %q: want 32 random bytes, base64url", st.Verifier)
		}
		sum := sha256.Sum256([]byte(st.Verifier))
		if challenge != base64.RawURLEncoding.EncodeToString(sum[:]) {
			t.Fatal("challenge is not S256 of the stored verifier")
		}
		if !st.ExpiresAt.Equal(start.Add(StateTTL)) || st.ReturnTo != c.want {
			t.Fatalf("%q: stored %+v; want expiry %v, return to %q", c.returnTo, st, start.Add(StateTTL), c.want)
		}
	}
}

// TestCallback: a valid state and code sign in: one HttpOnly, Strict
// session cookie living as long as the session may, the old server's
// token cookies and the state cookie deleted, a redirect to the saved
// page; the session authenticates later requests. The old status for
// each failure, none of which starts a session, and a state works once.
func TestCallback(t *testing.T) {
	g := newRig(t)
	cb := g.login("user-1", "/chat")
	w := serveRoute(g.p, cb)
	if w.Code != http.StatusFound || w.Header().Get("Location") != frontend+"/chat" {
		t.Fatalf("callback = %d to %q; want 302 to the saved page", w.Code, w.Header().Get("Location"))
	}
	sc := cookieOf(w.Result(), SessionCookie)
	if sc == nil || sc.Value == "" || !sc.HttpOnly || sc.SameSite != http.SameSiteStrictMode || sc.Path != "/" ||
		sc.MaxAge != int(sessionTTL.Seconds()) {
		t.Fatalf("session cookie %+v", sc)
	}
	for _, c := range w.Result().Cookies() {
		if c.Name != SessionCookie && c.MaxAge != -1 {
			t.Fatalf("cookie %+v: only the session cookie may be set, the rest deleted", c)
		}
	}
	for _, name := range append(slices.Clone(legacyCookies), stateCookie(cb.URL.Query().Get("state"))) {
		if c := cookieOf(w.Result(), name); c == nil || c.MaxAge != -1 {
			t.Fatalf("cookie %s not deleted: %+v", name, c)
		}
	}
	if ext, err := g.p.Authenticate(t.Context(), withCookies(request(), SessionCookie, sc.Value)); err != nil || ext.Subject != "user-1" ||
		ext.Issuer != g.idp.URL() {
		t.Fatalf("the login's session: %+v %v", ext, err)
	}
	if w := serveRoute(g.p, cb); w.Code != http.StatusBadRequest {
		t.Fatalf("state reused = %d; want 400", w.Code)
	}

	for _, c := range []struct {
		name string
		req  func(g *rig) *http.Request
		code int
	}{
		{"unknown state", func(g *rig) *http.Request {
			return httptest.NewRequest(http.MethodGet, "/auth/callback?state=nope&code=x", nil)
		}, http.StatusBadRequest},
		{"no code", func(g *rig) *http.Request {
			r := g.login("user-1", "")
			q := r.URL.Query()
			q.Del("code")
			r.URL.RawQuery = q.Encode()
			return r
		}, http.StatusBadRequest},
		{"expired state", func(g *rig) *http.Request {
			r := g.login("user-1", "")
			g.advance(StateTTL)
			return r
		}, http.StatusBadRequest},
		{"exchange fails", func(g *rig) *http.Request {
			r := g.login("user-1", "")
			q := r.URL.Query()
			q.Set("code", "forged")
			r.URL.RawQuery = q.Encode()
			return r
		}, http.StatusInternalServerError},
		{"no id_token", func(g *rig) *http.Request {
			g.idp.MintWith(func(string) string { return "" })
			return g.login("user-1", "")
		}, http.StatusInternalServerError},
		{"issuer down", func(g *rig) *http.Request {
			r := g.login("user-1", "")
			g.idp.Fail()
			return r
		}, http.StatusInternalServerError},
		{"session store down", func(g *rig) *http.Request {
			r := g.login("user-1", "")
			g.sessions.down = true
			return r
		}, http.StatusServiceUnavailable},
	} {
		t.Run(c.name, func(t *testing.T) {
			g := newRig(t)
			w := serveRoute(g.p, c.req(g))
			if w.Code != c.code || cookieOf(w.Result(), SessionCookie) != nil || len(g.sessions.rows) != 0 {
				t.Fatalf("%d, cookies %v, %d sessions; want %d and no session", w.Code, w.Result().Cookies(),
					len(g.sessions.rows), c.code)
			}
		})
	}
}

// TestCallbackVerifiesIDTokenOnce: the login's ID token must be signed
// by a key the IdP publishes, for this client and issuer, unexpired and
// with a subject; anything else is 401 and starts no session.
func TestCallbackVerifiesIDTokenOnce(t *testing.T) {
	for name, mint := range map[string]func(g *rig, sub string) string{
		"wrong audience": func(g *rig, s string) string {
			return g.idp.Sign(oidctest.Claims{Subject: s, Audience: []string{"other"}})
		},
		"wrong issuer": func(g *rig, s string) string {
			return g.idp.Sign(oidctest.Claims{Subject: s, Issuer: "https://other.example"})
		},
		"no subject": func(g *rig, _ string) string { return g.idp.Sign(oidctest.Claims{}) },
		"already expired": func(g *rig, s string) string {
			return g.idp.Sign(oidctest.Claims{Subject: s, Exp: start.Add(-time.Hour)})
		},
		"not yet valid (nbf)": func(g *rig, s string) string {
			return g.idp.Sign(oidctest.Claims{Subject: s, NotBefore: start.Add(time.Minute)})
		},
		"multi audience missing azp": func(g *rig, s string) string {
			return g.idp.Sign(oidctest.Claims{Subject: s, Audience: []string{oidctest.ClientID, "other-client"}})
		},
		"multi audience wrong azp": func(g *rig, s string) string {
			return g.idp.Sign(oidctest.Claims{Subject: s, Audience: []string{oidctest.ClientID, "other-client"}, AuthorizedParty: "other-client"})
		},
		"single audience wrong azp": func(g *rig, s string) string {
			return g.idp.Sign(oidctest.Claims{Subject: s, AuthorizedParty: "other-client"})
		},
		"missing nonce": func(g *rig, s string) string {
			return g.idp.Sign(oidctest.Claims{Subject: s})
		},
		"wrong nonce": func(g *rig, s string) string {
			return g.idp.Sign(oidctest.Claims{Subject: s, Nonce: "wrong-nonce"})
		},
		"unpublished key": func(g *rig, s string) string { return g.idp.Unpublished(s) },
		"unsigned":        func(g *rig, _ string) string { return unsigned(g.idp.URL()) },
		"hmac signed":     func(g *rig, _ string) string { return hmacSigned(t, g.idp.URL()) },
	} {
		t.Run(name, func(t *testing.T) {
			g := newRig(t)
			g.idp.MintWith(func(s string) string { return mint(g, s) })
			w := serveRoute(g.p, g.login("user-1", ""))
			if w.Code != http.StatusUnauthorized || cookieOf(w.Result(), SessionCookie) != nil || len(g.sessions.rows) != 0 {
				t.Fatalf("callback = %d, %d sessions; want 401 and none", w.Code, len(g.sessions.rows))
			}
		})
	}
	g := newRig(t)
	g.idp.Rotate()
	before := g.idp.KeyFetchCount()
	g.signIn("user-1")
	if n := g.idp.KeyFetchCount() - before; n != 1 {
		t.Fatalf("one login read the key set %d times; want once", n)
	}
	for range 5 {
		g.p.Authenticate(t.Context(), bearer(g.signIn("user-1")))
	}
	if n := g.idp.KeyFetchCount() - before; n != 6 {
		t.Fatalf("six logins and their requests read the key set %d times; want once per login", n)
	}
}

// TestCallbackStateBoundToBrowser: a callback whose state this browser
// did not start (an attacker's own login link) is 400, whatever cookie it
// carries, and starts no session; the state is left for its own browser.
func TestCallbackStateBoundToBrowser(t *testing.T) {
	g := newRig(t)
	attacker := g.begin(g.p, "")
	victim := g.begin(g.p, "")
	forged := g.callbackFor(attacker, "attacker")
	bare := httptest.NewRequest(http.MethodGet, forged.URL.String(), nil)
	for _, c := range victim.Result().Cookies() {
		bare.AddCookie(&http.Cookie{Name: c.Name, Value: c.Value})
	}
	wrongValue := httptest.NewRequest(http.MethodGet, forged.URL.String(), nil)
	wrongValue.AddCookie(&http.Cookie{Name: stateCookie(forged.URL.Query().Get("state")), Value: "guess"})
	for name, r := range map[string]*http.Request{
		"no state cookie":             httptest.NewRequest(http.MethodGet, forged.URL.String(), nil),
		"another login's cookie":      bare,
		"the right name, wrong value": wrongValue,
	} {
		w := serveRoute(g.p, r)
		if w.Code != http.StatusBadRequest || cookieOf(w.Result(), SessionCookie) != nil {
			t.Fatalf("%s: %d; want 400 and no session", name, w.Code)
		}
	}
	if len(g.sessions.rows) != 0 {
		t.Fatalf("%d sessions started", len(g.sessions.rows))
	}
	if w := serveRoute(g.p, forged); w.Code != http.StatusFound {
		t.Fatalf("the state's own browser after the refusals = %d; want 302", w.Code)
	}
}

// TestCallbackOtherInstance: the login starts on one process and the IdP
// sends the browser back to another; the second finishes it, and the
// session works on both.
func TestCallbackOtherInstance(t *testing.T) {
	g := newRig(t)
	other := g.provider()
	for _, path := range []string{"/chat", "/chat/c/thread", "/chat/settings/devices#login-1234"} {
		w := serveRoute(other, g.callbackFor(g.begin(g.p, path), "user-1"))
		sc := cookieOf(w.Result(), SessionCookie)
		if w.Code != http.StatusFound || sc == nil || w.Header().Get("Location") != frontend+path {
			t.Fatalf("callback on the other instance = %d to %q, want %q", w.Code, w.Header().Get("Location"), frontend+path)
		}
		for _, p := range []*Provider{g.p, other} {
			if ext, err := p.Authenticate(t.Context(), withCookies(request(), SessionCookie, sc.Value)); err != nil || ext.Subject != "user-1" {
				t.Fatalf("session on an instance: %+v %v", ext, err)
			}
		}
	}
}

// TestConcurrentLogins: two tabs start a login at once; each callback
// finds its own state cookie, both sign in, and neither session ends
// the other.
func TestConcurrentLogins(t *testing.T) {
	g := newRig(t)
	a, b := g.begin(g.p, ""), g.begin(g.p, "")
	jar := map[string]string{}
	for _, w := range []*httptest.ResponseRecorder{a, b} {
		for _, c := range w.Result().Cookies() {
			jar[c.Name] = c.Value
		}
	}
	var tokens []string
	for _, w := range []*httptest.ResponseRecorder{b, a} {
		cb := g.callbackFor(w, "user-1")
		r := httptest.NewRequest(http.MethodGet, cb.URL.String(), nil)
		for k, v := range jar {
			r.AddCookie(&http.Cookie{Name: k, Value: v})
		}
		res := serveRoute(g.p, r)
		sc := cookieOf(res.Result(), SessionCookie)
		if res.Code != http.StatusFound || sc == nil {
			t.Fatalf("a tab's callback = %d; want both tabs signed in", res.Code)
		}
		tokens = append(tokens, sc.Value)
	}
	for _, tok := range tokens {
		if _, err := g.p.Authenticate(t.Context(), bearer(tok)); err != nil {
			t.Fatalf("a tab's session: %v", err)
		}
	}
}

// TestLoginIssuerDown: without discovery there is no authorize URL; the
// login is 503 and stores nothing.
func TestLoginIssuerDown(t *testing.T) {
	g := newRig(t)
	g.idp.Fail()
	w := serveRoute(g.p, httptest.NewRequest(http.MethodGet, "/auth/login", nil))
	if w.Code != http.StatusServiceUnavailable || w.Header().Get("Retry-After") == "" || len(g.states.rows) != 0 {
		t.Fatalf("login = %d, Retry-After %q, %d states; want 503 with Retry-After and none", w.Code, w.Header().Get("Retry-After"), len(g.states.rows))
	}
}

// TestLogout ends the session (on every instance) and deletes its cookie
// and the old server's; only POST; it answers the old body even when the
// store cannot delete the row.
func TestLogout(t *testing.T) {
	g := newRig(t)
	tok := g.signIn("user-1")
	w := serveRoute(g.p, withCookies(httptest.NewRequest(http.MethodPost, "https://api.example/auth/logout", nil), SessionCookie, tok))
	if w.Code != http.StatusOK || w.Body.String() != "{\"message\":\"logged out\"}\n" || len(w.Result().Cookies()) != 4 {
		t.Fatalf("logout = %d %q, %d cookies", w.Code, w.Body, len(w.Result().Cookies()))
	}
	for _, c := range w.Result().Cookies() {
		if c.MaxAge != -1 || c.Value != "" {
			t.Fatalf("cookie %+v not cleared", c)
		}
	}
	if _, err := g.provider().Authenticate(t.Context(), bearer(tok)); err == nil {
		t.Fatal("the session still works on another instance after logout")
	}
	if w := serveRoute(g.p, httptest.NewRequest(http.MethodGet, "/auth/logout", nil)); w.Code != http.StatusMethodNotAllowed {
		t.Fatalf("GET logout = %d; want 405", w.Code)
	}
	other := g.signIn("user-1")
	cross := withCookies(httptest.NewRequest(http.MethodPost, "https://api.example/auth/logout", nil), SessionCookie, other)
	cross.Header.Set("Origin", "https://evil.example")
	if w := serveRoute(g.p, cross); w.Code != http.StatusForbidden || len(w.Result().Cookies()) != 0 {
		t.Fatalf("cross-origin logout = %d, %d cookies; want 403 and no cookie cleared", w.Code, len(w.Result().Cookies()))
	}
	if _, err := g.p.Authenticate(t.Context(), bearer(other)); err != nil {
		t.Fatalf("cross-origin logout revoked session: %v", err)
	}
	g.sessions.down = true
	if w := serveRoute(g.p, withCookies(httptest.NewRequest(http.MethodPost, "/auth/logout", nil), SessionCookie, other)); w.Code != http.StatusOK ||
		cookieOf(w.Result(), SessionCookie).MaxAge != -1 {
		t.Fatalf("logout with the store down = %d; want 200 and the cookie deleted", w.Code)
	}
}

func TestVerifyAlgorithmBindingNonceAndMultiAudienceAZP(t *testing.T) {
	g := newRig(t)
	// Multi-audience with matching azp succeeds.
	multiOK := g.idp.Sign(oidctest.Claims{
		Subject:         "user-1",
		Audience:        []string{oidctest.ClientID, "other-client"},
		AuthorizedParty: oidctest.ClientID,
		Nonce:           "expected-nonce-123",
	})
	if _, err := g.p.verifyWithNonce(t.Context(), multiOK, "expected-nonce-123"); err != nil {
		t.Fatalf("valid multi-aud + azp + nonce failed: %v", err)
	}
	if _, err := g.p.verifyWithNonce(t.Context(), multiOK, "wrong-nonce"); err == nil {
		t.Fatal("mismatched expected nonce was accepted")
	}
	noNonce := g.idp.Sign(oidctest.Claims{Subject: "user-1"})
	if _, err := g.p.verifyWithNonce(t.Context(), noNonce, "expected-nonce-123"); err == nil {
		t.Fatal("missing nonce when expected was accepted")
	}
}

// TestCookieSecure: with cookie_secure every cookie the routes set or
// delete is Secure.
func TestCookieSecure(t *testing.T) {
	g := newRig(t, func(c *Config) { c.CookieSecure = true })
	login := g.begin(g.p, "")
	cb := serveRoute(g.p, g.callbackFor(login, "user-1"))
	out := serveRoute(g.p, httptest.NewRequest(http.MethodPost, "/auth/logout", nil))
	for _, w := range []*httptest.ResponseRecorder{login, cb, out} {
		for _, c := range w.Result().Cookies() {
			if !c.Secure {
				t.Fatalf("cookie %s is not Secure", c.Name)
			}
		}
	}
}

type roundTripper func(*http.Request) (*http.Response, error)

func (f roundTripper) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// TestCallbackCodeExchangeTimeout: the code exchange carries a fetchTimeout
// deadline to the IdP's token endpoint, and a stalled token endpoint cancels
// after fetchTimeout rather than hanging the callback indefinitely.
func TestCallbackCodeExchangeTimeout(t *testing.T) {
	g := newRig(t)
	cb := g.login("user-1", "")
	seen := false
	g.p.http = &http.Client{Transport: roundTripper(func(r *http.Request) (*http.Response, error) {
		if r.URL.Path == "/oauth/token" {
			seen = true
			dl, ok := r.Context().Deadline()
			if !ok {
				t.Error("token exchange request has no deadline")
			} else if rem := time.Until(dl); rem <= 0 || rem > fetchTimeout {
				t.Errorf("token exchange deadline remaining %v; want in (0, %v]", rem, fetchTimeout)
			}
		}
		return http.DefaultTransport.RoundTrip(r)
	})}
	w := serveRoute(g.p, cb)
	if !seen || w.Code != http.StatusFound {
		t.Fatalf("seen=%v status=%d; want token exchange observed and 302", seen, w.Code)
	}

	g = newRig(t)
	stalled := g.login("user-1", "")
	g.p.http = &http.Client{Transport: roundTripper(func(r *http.Request) (*http.Response, error) {
		<-r.Context().Done()
		return nil, r.Context().Err()
	})}
	synctest.Test(t, func(t *testing.T) {
		t0 := time.Now()
		res := serveRoute(g.p, stalled)
		elapsed := time.Since(t0)
		if res.Code != http.StatusInternalServerError || cookieOf(res.Result(), SessionCookie) != nil || len(g.sessions.rows) != 0 {
			t.Fatalf("stalled exchange = %d, %d sessions; want 500 and no session", res.Code, len(g.sessions.rows))
		}
		if elapsed != fetchTimeout {
			t.Fatalf("stalled exchange waited %v; want %v", elapsed, fetchTimeout)
		}
	})
}
