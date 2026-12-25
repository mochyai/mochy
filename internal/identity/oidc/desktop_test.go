package oidc

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"testing"

	"golang.org/x/oauth2"
)

func postDesktopStart(p *Provider, body string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(http.MethodPost, "https://api.example/auth/desktop/start", strings.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	return serveRoute(p, r)
}

func postDesktopComplete(p *Provider, handoff, verifier string) *httptest.ResponseRecorder {
	form := url.Values{}
	if handoff != "" {
		form.Set("handoff", handoff)
	}
	if verifier != "" {
		form.Set("verifier", verifier)
	}
	r := httptest.NewRequest(http.MethodPost, "https://api.example/auth/desktop/complete", strings.NewReader(form.Encode()))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	return serveRoute(p, r)
}

func startDesktopFlow(t *testing.T, p *Provider, port int, verifier, returnTo string) (authorizeURL, attempt string) {
	t.Helper()
	challenge := oauth2.S256ChallengeFromVerifier(verifier)
	raw, err := json.Marshal(desktopStartRequest{
		LoopbackPort:  port,
		CodeChallenge: challenge,
		ReturnTo:      returnTo,
	})
	if err != nil {
		t.Fatal(err)
	}
	w := postDesktopStart(p, string(raw))
	if w.Code != http.StatusOK {
		t.Fatalf("desktop/start = %d %s", w.Code, w.Body)
	}
	if got := w.Header().Get("Cache-Control"); got != "no-store" {
		t.Fatalf("desktop/start Cache-Control = %q, want no-store", got)
	}
	var resp desktopStartResponse
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode desktop/start: %v", err)
	}
	u, err := url.Parse(resp.AuthorizeURL)
	if err != nil {
		t.Fatalf("parse authorize_url %q: %v", resp.AuthorizeURL, err)
	}
	attempt = u.Query().Get("desktop_attempt")
	if attempt == "" {
		t.Fatalf("authorize_url %q lacks desktop_attempt", resp.AuthorizeURL)
	}
	return resp.AuthorizeURL, attempt
}

func runDesktopCallback(t *testing.T, g *rig, pStart, pLogin, pCallback *Provider, port int, verifier, returnTo, subject string) (attempt, handoff string, cbRes *httptest.ResponseRecorder) {
	t.Helper()
	_, attempt = startDesktopFlow(t, pStart, port, verifier, returnTo)
	loginRes := serveRoute(pLogin, httptest.NewRequest(http.MethodGet, "/auth/login?desktop_attempt="+url.QueryEscape(attempt), nil))
	if loginRes.Code != http.StatusFound {
		t.Fatalf("desktop login = %d %s", loginRes.Code, loginRes.Body)
	}
	cbRes = serveRoute(pCallback, g.callbackFor(loginRes, subject))
	if cbRes.Code != http.StatusFound {
		t.Fatalf("desktop callback = %d %s", cbRes.Code, cbRes.Body)
	}
	loc, err := url.Parse(cbRes.Header().Get("Location"))
	if err != nil {
		t.Fatalf("parse callback Location: %v", err)
	}
	if loc.Scheme != "http" || loc.Host != "127.0.0.1:"+url.PathEscape(loc.Port()) || loc.Path != "/callback" {
		t.Fatalf("callback Location = %q, want loopback /callback", cbRes.Header().Get("Location"))
	}
	handoff = loc.Query().Get("handoff")
	if handoff == "" {
		t.Fatalf("callback Location %q lacks handoff", cbRes.Header().Get("Location"))
	}
	return attempt, handoff, cbRes
}

func TestDesktopHandoffFullRoundTripCrossInstance(t *testing.T) {
	g := newRig(t)
	other := g.provider()
	verifier := oauth2.GenerateVerifier()
	wantReturnTo := frontend + "/chat/settings/devices#login-1-2-3-4"

	authURL, attempt := startDesktopFlow(t, g.p, 41234, verifier, wantReturnTo)
	if !strings.HasPrefix(authURL, frontend+"/api/auth/login?desktop_attempt=") {
		t.Fatalf("authorize_url = %q, want prefix %q", authURL, frontend+"/api/auth/login?desktop_attempt=")
	}

	loginRes := serveRoute(other, httptest.NewRequest(http.MethodGet, "/auth/login?desktop_attempt="+url.QueryEscape(attempt), nil))
	if loginRes.Code != http.StatusFound {
		t.Fatalf("login with desktop_attempt = %d %s", loginRes.Code, loginRes.Body)
	}

	// Replaying desktop_attempt must fail with 400.
	if replay := serveRoute(g.p, httptest.NewRequest(http.MethodGet, "/auth/login?desktop_attempt="+url.QueryEscape(attempt), nil)); replay.Code != http.StatusBadRequest {
		t.Fatalf("replayed desktop_attempt = %d, want 400", replay.Code)
	}

	cbRes := serveRoute(g.p, g.callbackFor(loginRes, "desktop-user"))
	if cbRes.Code != http.StatusFound {
		t.Fatalf("callback = %d %s", cbRes.Code, cbRes.Body)
	}
	if cbRes.Header().Get("Cache-Control") != "no-store" || cbRes.Header().Get("Referrer-Policy") != "no-referrer" {
		t.Fatalf("callback headers Cache-Control=%q Referrer-Policy=%q", cbRes.Header().Get("Cache-Control"), cbRes.Header().Get("Referrer-Policy"))
	}
	if cookieOf(cbRes.Result(), SessionCookie) != nil || len(g.sessions.rows) != 0 {
		t.Fatalf("desktop callback must not set mochy_session or mint a browser session: cookies=%v sessions=%d", cbRes.Result().Cookies(), len(g.sessions.rows))
	}
	loc, err := url.Parse(cbRes.Header().Get("Location"))
	if err != nil {
		t.Fatalf("parse callback Location: %v", err)
	}
	if loc.Scheme != "http" || loc.Host != "127.0.0.1:41234" || loc.Path != "/callback" {
		t.Fatalf("callback Location = %q", cbRes.Header().Get("Location"))
	}
	handoff := loc.Query().Get("handoff")
	if handoff == "" {
		t.Fatal("callback Location missing handoff")
	}

	// Stored handoff state must hold only PKCE challenge + External claims (no session rows exist yet).
	if _, ok := g.states.rows[desktopCompleteKeyPrefix+handoff]; !ok {
		t.Fatal("handoff state not stored")
	}

	// GET with query params must be rejected (405) without consuming the handoff.
	getReq := httptest.NewRequest(http.MethodGet,
		"/auth/desktop/complete?handoff="+url.QueryEscape(handoff)+"&verifier="+url.QueryEscape(verifier), nil)
	if getRes := serveRoute(other, getReq); getRes.Code != http.StatusMethodNotAllowed {
		t.Fatalf("GET desktop/complete = %d, want 405", getRes.Code)
	}

	// POST with query params only and empty body must be rejected (400) without consuming the handoff.
	queryOnlyReq := httptest.NewRequest(http.MethodPost,
		"/auth/desktop/complete?handoff="+url.QueryEscape(handoff)+"&verifier="+url.QueryEscape(verifier), nil)
	queryOnlyReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	if qRes := serveRoute(other, queryOnlyReq); qRes.Code != http.StatusBadRequest {
		t.Fatalf("POST desktop/complete query-only = %d, want 400", qRes.Code)
	}

	compRes := postDesktopComplete(other, handoff, verifier)
	if compRes.Code != http.StatusSeeOther {
		t.Fatalf("desktop/complete = %d %s, want 303", compRes.Code, compRes.Body)
	}
	if got := compRes.Header().Get("Location"); got != wantReturnTo {
		t.Fatalf("desktop/complete Location = %q, want %q", got, wantReturnTo)
	}
	if compRes.Header().Get("Cache-Control") != "no-store" || compRes.Header().Get("Referrer-Policy") != "no-referrer" {
		t.Fatalf("desktop/complete headers Cache-Control=%q Referrer-Policy=%q", compRes.Header().Get("Cache-Control"), compRes.Header().Get("Referrer-Policy"))
	}
	desktopCookie := cookieOf(compRes.Result(), SessionCookie)
	if desktopCookie == nil || desktopCookie.Value == "" || !desktopCookie.HttpOnly || desktopCookie.SameSite != http.SameSiteStrictMode {
		t.Fatalf("desktop session cookie = %+v", desktopCookie)
	}
	if len(g.sessions.rows) != 1 {
		t.Fatalf("sessions count = %d, want 1 (minted only at desktop/complete)", len(g.sessions.rows))
	}
	for _, name := range slices.Clone(legacyCookies) {
		if c := cookieOf(compRes.Result(), name); c == nil || c.MaxAge != -1 {
			t.Fatalf("legacy cookie %s not cleared: %+v", name, c)
		}
	}

	// Desktop session cookie must authenticate subsequent API requests on both instances.
	for _, p := range []*Provider{g.p, other} {
		ext, err := p.Authenticate(t.Context(), withCookies(request(), SessionCookie, desktopCookie.Value))
		if err != nil || ext.Subject != "desktop-user" || ext.Issuer != g.idp.URL() {
			t.Fatalf("Authenticate desktop cookie = %+v, %v", ext, err)
		}
	}

	// Replaying handoff must fail with 400 and set no session cookie.
	replay := postDesktopComplete(g.p, handoff, verifier)
	if replay.Code != http.StatusBadRequest || cookieOf(replay.Result(), SessionCookie) != nil {
		t.Fatalf("replayed handoff = %d cookies=%v, want 400 and no cookie", replay.Code, replay.Result().Cookies())
	}
}

func TestDesktopHandoffWrongVerifierAndExpiry(t *testing.T) {
	t.Run("wrong verifier burns handoff and sets no cookie", func(t *testing.T) {
		g := newRig(t)
		verifier := oauth2.GenerateVerifier()
		_, handoff, _ := runDesktopCallback(t, g, g.p, g.p, g.p, 41235, verifier, "/chat", "user-1")

		bad := postDesktopComplete(g.p, handoff, oauth2.GenerateVerifier())
		if bad.Code != http.StatusBadRequest || cookieOf(bad.Result(), SessionCookie) != nil {
			t.Fatalf("wrong verifier = %d cookies=%v, want 400 and no cookie", bad.Code, bad.Result().Cookies())
		}
		// Handoff was atomically consumed on the failed attempt.
		after := postDesktopComplete(g.p, handoff, verifier)
		if after.Code != http.StatusBadRequest || cookieOf(after.Result(), SessionCookie) != nil {
			t.Fatalf("after wrong verifier = %d, want 400", after.Code)
		}
	})

	t.Run("expired handoff returns 400", func(t *testing.T) {
		g := newRig(t)
		verifier := oauth2.GenerateVerifier()
		_, handoff, _ := runDesktopCallback(t, g, g.p, g.p, g.p, 41236, verifier, "/chat", "user-1")
		g.advance(desktopCompleteTTL)

		res := postDesktopComplete(g.p, handoff, verifier)
		if res.Code != http.StatusBadRequest || cookieOf(res.Result(), SessionCookie) != nil {
			t.Fatalf("expired handoff = %d cookies=%v, want 400", res.Code, res.Result().Cookies())
		}
	})

	t.Run("expired desktop_attempt returns 400", func(t *testing.T) {
		g := newRig(t)
		_, attempt := startDesktopFlow(t, g.p, 41237, oauth2.GenerateVerifier(), "/chat")
		g.advance(StateTTL)

		res := serveRoute(g.p, httptest.NewRequest(http.MethodGet, "/auth/login?desktop_attempt="+url.QueryEscape(attempt), nil))
		if res.Code != http.StatusBadRequest {
			t.Fatalf("expired desktop_attempt = %d, want 400", res.Code)
		}
	})

	t.Run("missing complete body params returns 400", func(t *testing.T) {
		g := newRig(t)
		for _, pair := range [][2]string{{"", ""}, {"x", ""}, {"", "y"}} {
			if res := postDesktopComplete(g.p, pair[0], pair[1]); res.Code != http.StatusBadRequest {
				t.Fatalf("post(%q, %q) = %d, want 400", pair[0], pair[1], res.Code)
			}
		}
	})
}

func TestDesktopStartValidationAndSanitization(t *testing.T) {
	validChallenge := oauth2.S256ChallengeFromVerifier(oauth2.GenerateVerifier())

	invalidBodies := []struct {
		name string
		body string
	}{
		{"invalid json", `{`},
		{"port zero", `{"loopback_port":0,"code_challenge":"` + validChallenge + `"}`},
		{"port negative", `{"loopback_port":-1,"code_challenge":"` + validChallenge + `"}`},
		{"port too high", `{"loopback_port":65536,"code_challenge":"` + validChallenge + `"}`},
		{"challenge too short", `{"loopback_port":1234,"code_challenge":"` + strings.Repeat("a", 42) + `"}`},
		{"challenge too long", `{"loopback_port":1234,"code_challenge":"` + strings.Repeat("a", 129) + `"}`},
		{"challenge invalid char", `{"loopback_port":1234,"code_challenge":"` + strings.Repeat("a", 42) + `+"}`},
		{"challenge padding", `{"loopback_port":1234,"code_challenge":"` + strings.Repeat("a", 42) + `="}`},
		{"body over 4KiB", `{"loopback_port":1234,"code_challenge":"` + validChallenge + `","return_to":"/` + strings.Repeat("x", desktopStartMaxBody) + `"}`},
	}
	for _, tc := range invalidBodies {
		t.Run(tc.name, func(t *testing.T) {
			g := newRig(t)
			w := postDesktopStart(g.p, tc.body)
			if w.Code != http.StatusBadRequest {
				t.Fatalf("%s: status = %d, want 400 (%s)", tc.name, w.Code, w.Body)
			}
			if len(g.states.rows) != 0 {
				t.Fatalf("%s: stored %d states, want 0", tc.name, len(g.states.rows))
			}
		})
	}

	t.Run("off-origin return_to sanitized to FrontendURL", func(t *testing.T) {
		for _, badReturn := range []string{"https://evil.example/steal", "//evil.example/steal", "http://app.example/downgrade"} {
			g := newRig(t)
			verifier := oauth2.GenerateVerifier()
			_, handoff, _ := runDesktopCallback(t, g, g.p, g.p, g.p, 41238, verifier, badReturn, "user-1")
			res := postDesktopComplete(g.p, handoff, verifier)
			if res.Code != http.StatusSeeOther || res.Header().Get("Location") != frontend {
				t.Fatalf("bad return_to %q -> %d %q, want 303 %q", badReturn, res.Code, res.Header().Get("Location"), frontend)
			}
		}
	})

	t.Run("empty FrontendURL falls back to request host for authorize_url", func(t *testing.T) {
		g := newRig(t, func(c *Config) { c.FrontendURL = "" })
		raw, _ := json.Marshal(desktopStartRequest{
			LoopbackPort:  41239,
			CodeChallenge: validChallenge,
		})
		r := httptest.NewRequest(http.MethodPost, "http://mochy.internal:8080/auth/desktop/start", bytes.NewReader(raw))
		r.Header.Set("X-Forwarded-Proto", "https")
		w := serveRoute(g.p, r)
		if w.Code != http.StatusOK {
			t.Fatalf("status = %d %s", w.Code, w.Body)
		}
		var resp desktopStartResponse
		if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
			t.Fatal(err)
		}
		if !strings.HasPrefix(resp.AuthorizeURL, "https://mochy.internal:8080/api/auth/login?desktop_attempt=") {
			t.Fatalf("authorize_url = %q", resp.AuthorizeURL)
		}
	})

	t.Run("cookie secure propagated on desktop complete", func(t *testing.T) {
		g := newRig(t, func(c *Config) { c.CookieSecure = true })
		verifier := oauth2.GenerateVerifier()
		_, handoff, _ := runDesktopCallback(t, g, g.p, g.p, g.p, 41240, verifier, "/chat", "user-1")
		res := postDesktopComplete(g.p, handoff, verifier)
		if res.Code != http.StatusSeeOther {
			t.Fatalf("status = %d", res.Code)
		}
		for _, c := range res.Result().Cookies() {
			if !c.Secure {
				t.Fatalf("cookie %s is not Secure", c.Name)
			}
		}
	})

	t.Run("session store down on complete returns 503", func(t *testing.T) {
		g := newRig(t)
		verifier := oauth2.GenerateVerifier()
		_, handoff, _ := runDesktopCallback(t, g, g.p, g.p, g.p, 41241, verifier, "/chat", "user-1")
		g.sessions.down = true
		res := postDesktopComplete(g.p, handoff, verifier)
		if res.Code != http.StatusServiceUnavailable || cookieOf(res.Result(), SessionCookie) != nil {
			t.Fatalf("status = %d cookies=%v, want 503", res.Code, res.Result().Cookies())
		}
	})
}
