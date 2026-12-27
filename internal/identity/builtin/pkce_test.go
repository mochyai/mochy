package builtin_test

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/identity/builtin"
	"github.com/mochyai/mochy/internal/identity/pkce"
)

var hiddenReqStateRE = regexp.MustCompile(`name="req_state"\s+value="([^"]+)"`)

func pkcePair() (verifier, challenge string) {
	verifier = "builtin-pkce-verifier-0123456789abcdef-ABCDEF-xyz"
	sum := sha256.Sum256([]byte(verifier))
	return verifier, base64.RawURLEncoding.EncodeToString(sum[:])
}

func authQuery(clientID, redirectURI, challenge, method, state string) string {
	q := url.Values{}
	q.Set("response_type", "code")
	q.Set("client_id", clientID)
	q.Set("redirect_uri", redirectURI)
	q.Set("code_challenge", challenge)
	q.Set("code_challenge_method", method)
	q.Set("state", state)
	return "http://api.example/auth/authorize?" + q.Encode()
}

func openAuthorizeForm(t *testing.T, p *builtin.Provider, challenge, clientState string) (reqState string, rec *httptest.ResponseRecorder) {
	t.Helper()
	rec = serveRoute(p, httptest.NewRequest(http.MethodGet, authQuery("mochy-ios", pkce.NativeRedirectURI, challenge, "S256", clientState), nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /auth/authorize = %d %s", rec.Code, rec.Body.String())
	}
	if cookies := rec.Result().Cookies(); len(cookies) != 0 {
		t.Fatalf("GET /auth/authorize set unexpected cookies: %+v", cookies)
	}
	m := hiddenReqStateRE.FindStringSubmatch(rec.Body.String())
	if len(m) != 2 {
		t.Fatalf("missing hidden req_state in form: %s", rec.Body.String())
	}
	return m[1], rec
}

func submitAuthorize(p *builtin.Provider, reqState, password string) *httptest.ResponseRecorder {
	form := url.Values{"req_state": {reqState}, "password": {password}}
	r := httptest.NewRequest(http.MethodPost, "http://api.example/auth/authorize", strings.NewReader(form.Encode()))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	r.Header.Set("Origin", "http://api.example")
	r.Header.Set("Sec-Fetch-Site", "same-origin")
	return serveRoute(p, r)
}

func exchangeToken(p *builtin.Provider, asJSON bool, code, verifier, clientID, redirectURI string) *httptest.ResponseRecorder {
	if asJSON {
		b, _ := json.Marshal(map[string]string{
			"grant_type":    "authorization_code",
			"code":          code,
			"code_verifier": verifier,
			"redirect_uri":  redirectURI,
			"client_id":     clientID,
		})
		r := httptest.NewRequest(http.MethodPost, "http://api.example/auth/token", bytes.NewReader(b))
		r.Header.Set("Content-Type", "application/json")
		return serveRoute(p, r)
	}
	form := url.Values{
		"grant_type":    {"authorization_code"},
		"code":          {code},
		"code_verifier": {verifier},
		"redirect_uri":  {redirectURI},
		"client_id":     {clientID},
	}
	r := httptest.NewRequest(http.MethodPost, "http://api.example/auth/token", strings.NewReader(form.Encode()))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	return serveRoute(p, r)
}

func TestBuiltinPKCEHappyPathHeadersAndLogout(t *testing.T) {
	for _, asJSON := range []bool{false, true} {
		g := newRig(t)
		verifier, challenge := pkcePair()
		reqState, formRec := openAuthorizeForm(t, g.p, challenge, "st-native")
		if csp := formRec.Header().Get("Content-Security-Policy"); !strings.Contains(csp, "default-src 'none'") || !strings.Contains(csp, "frame-ancestors 'none'") || strings.Contains(csp, "form-action") {
			t.Fatalf("unexpected CSP: %q", csp)
		}
		if formRec.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("Cache-Control = %q", formRec.Header().Get("Cache-Control"))
		}

		// Wrong password re-renders 401 WITHOUT burning req_state (zero cookies).
		badPw := submitAuthorize(g.p, reqState, "wrong-pw")
		if badPw.Code != http.StatusUnauthorized || !strings.Contains(badPw.Body.String(), reqState) {
			t.Fatalf("wrong password = %d, want 401 preserving req_state", badPw.Code)
		}

		// Retrying with the right password succeeds with ZERO cookies using the same req_state.
		okSub := submitAuthorize(g.p, reqState, testPassword)
		if okSub.Code != http.StatusSeeOther {
			t.Fatalf("right password = %d %s, want 303", okSub.Code, okSub.Body.String())
		}
		loc, err := url.Parse(okSub.Header().Get("Location"))
		if err != nil || loc.Scheme != "mochy" || loc.Host != "auth" || loc.Path != "/callback" || loc.Query().Get("state") != "st-native" {
			t.Fatalf("Location = %q", okSub.Header().Get("Location"))
		}
		code := loc.Query().Get("code")
		if code == "" {
			t.Fatal("missing authorization code")
		}

		// Exchange code for Bearer session token.
		tokW := exchangeToken(g.p, asJSON, code, verifier, "mochy-ios", pkce.NativeRedirectURI)
		if tokW.Code != http.StatusOK {
			t.Fatalf("POST /auth/token = %d %s", tokW.Code, tokW.Body.String())
		}
		var out struct {
			AccessToken string `json:"access_token"`
			TokenType   string `json:"token_type"`
			ExpiresIn   int    `json:"expires_in"`
		}
		if err := json.Unmarshal(tokW.Body.Bytes(), &out); err != nil {
			t.Fatal(err)
		}
		if out.AccessToken == "" || out.TokenType != "Bearer" || out.ExpiresIn <= 0 {
			t.Fatalf("token response = %+v", out)
		}

		// Bearer works and logout revokes it.
		ext, err := g.p.Authenticate(t.Context(), bearer(out.AccessToken))
		if err != nil || ext.Issuer != builtin.Issuer || ext.Subject != builtin.Subject {
			t.Fatalf("Authenticate = %+v, %v", ext, err)
		}
		outReq := httptest.NewRequest(http.MethodPost, "http://api.example/auth/logout", nil)
		outReq.Header.Set("Authorization", "Bearer "+out.AccessToken)
		if lw := serveRoute(g.p, outReq); lw.Code != http.StatusOK {
			t.Fatalf("logout = %d", lw.Code)
		}
		if _, err := g.p.Authenticate(t.Context(), bearer(out.AccessToken)); err == nil {
			t.Fatal("revoked bearer still accepted")
		}

		// Code replay rejected.
		if rep := exchangeToken(g.p, true, code, verifier, "mochy-ios", pkce.NativeRedirectURI); rep.Code != http.StatusBadRequest {
			t.Fatalf("replay = %d, want 400", rep.Code)
		}
	}
}

func TestBuiltinPKCERateLimitAndAdversarial(t *testing.T) {
	verifier, challenge := pkcePair()

	t.Run("rate limit shares budget and preserves req_state", func(t *testing.T) {
		g := newRig(t)
		reqState, _ := openAuthorizeForm(t, g.p, challenge, "s-rl")
		for range 10 {
			w := submitAuthorize(g.p, reqState, "bad")
			if w.Code != http.StatusUnauthorized {
				t.Fatalf("expected 401, got %d", w.Code)
			}
		}
		throttled := submitAuthorize(g.p, reqState, testPassword)
		if throttled.Code != http.StatusTooManyRequests || throttled.Header().Get("Retry-After") == "" {
			t.Fatalf("expected 429 + Retry-After, got %d %q", throttled.Code, throttled.Header().Get("Retry-After"))
		}
		g.advance(6 * time.Second)
		okW := submitAuthorize(g.p, reqState, testPassword)
		if okW.Code != http.StatusSeeOther {
			t.Fatalf("after refill = %d, want 303", okW.Code)
		}
	})

	t.Run("cross-origin rejected without burning req_state and bad req_state rejected", func(t *testing.T) {
		g := newRig(t)
		reqState, _ := openAuthorizeForm(t, g.p, challenge, "s-origin")

		// Cross-origin Origin header -> 403, req_state preserved.
		form := url.Values{"req_state": {reqState}, "password": {testPassword}}
		evilOrigin := httptest.NewRequest(http.MethodPost, "http://api.example/auth/authorize", strings.NewReader(form.Encode()))
		evilOrigin.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		evilOrigin.Header.Set("Origin", "https://evil.example")
		if w := serveRoute(g.p, evilOrigin); w.Code != http.StatusForbidden {
			t.Fatalf("cross-origin Origin = %d, want 403", w.Code)
		}

		// Cross-site Sec-Fetch-Site header -> 403, req_state preserved.
		crossSite := httptest.NewRequest(http.MethodPost, "http://api.example/auth/authorize", strings.NewReader(form.Encode()))
		crossSite.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		crossSite.Header.Set("Origin", "http://api.example")
		crossSite.Header.Set("Sec-Fetch-Site", "cross-site")
		if w := serveRoute(g.p, crossSite); w.Code != http.StatusForbidden {
			t.Fatalf("cross-site Sec-Fetch-Site = %d, want 403", w.Code)
		}

		// Missing or unknown req_state -> 400.
		if w := submitAuthorize(g.p, "", testPassword); w.Code != http.StatusBadRequest {
			t.Fatalf("empty req_state = %d, want 400", w.Code)
		}
		if w := submitAuthorize(g.p, "nonexistent-state", testPassword); w.Code != http.StatusBadRequest {
			t.Fatalf("unknown req_state = %d, want 400", w.Code)
		}

		// req_state was not burned by cross-origin rejections and still succeeds.
		if w := submitAuthorize(g.p, reqState, testPassword); w.Code != http.StatusSeeOther {
			t.Fatalf("valid submit after cross-origin probes = %d, want 303", w.Code)
		}

		// WebKit ASWebAuthenticationSession Origin: null with Sec-Fetch-Site: same-origin or none succeeds.
		for _, sfs := range []string{"same-origin", "none"} {
			wkState, _ := openAuthorizeForm(t, g.p, challenge, "s-webkit-"+sfs)
			wkForm := url.Values{"req_state": {wkState}, "password": {testPassword}}
			wkReq := httptest.NewRequest(http.MethodPost, "http://api.example/auth/authorize", strings.NewReader(wkForm.Encode()))
			wkReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
			wkReq.Header.Set("Origin", "null")
			wkReq.Header.Set("Sec-Fetch-Site", sfs)
			wkRec := serveRoute(g.p, wkReq)
			if wkRec.Code != http.StatusSeeOther || !strings.HasPrefix(wkRec.Header().Get("Location"), pkce.NativeRedirectURI+"?") {
				t.Fatalf("Origin: null + Sec-Fetch-Site: %s = %d %q, want 303 mochy://auth/callback", sfs, wkRec.Code, wkRec.Header().Get("Location"))
			}
		}

		// Expired req_state -> 400.
		expiredState, _ := openAuthorizeForm(t, g.p, challenge, "s-expired-req")
		g.advance(builtin.StateTTL + time.Second)
		if w := submitAuthorize(g.p, expiredState, testPassword); w.Code != http.StatusBadRequest {
			t.Fatalf("expired req_state = %d, want 400", w.Code)
		}

		for _, u := range []string{
			authQuery("mochy-ios", "https://evil.example/cb", challenge, "S256", "s"),
			authQuery("mochy-ios", pkce.NativeRedirectURI, challenge, "plain", "s"),
		} {
			if w := serveRoute(g.p, httptest.NewRequest(http.MethodGet, u, nil)); w.Code != http.StatusBadRequest {
				t.Fatalf("GET %s = %d, want 400", u, w.Code)
			}
		}
	})

	t.Run("expired code and wrong verifier and cross redemption rejected", func(t *testing.T) {
		g := newRig(t)
		reqState, _ := openAuthorizeForm(t, g.p, challenge, "s-exp")
		// pkce_req cannot be exchanged at /auth/token directly.
		if w := exchangeToken(g.p, true, reqState, verifier, "mochy-ios", pkce.NativeRedirectURI); w.Code != http.StatusBadRequest {
			t.Fatalf("pkce_req at /auth/token = %d, want 400", w.Code)
		}

		// Fresh flow -> expire code.
		reqState2, _ := openAuthorizeForm(t, g.p, challenge, "s-exp2")
		sub := submitAuthorize(g.p, reqState2, testPassword)
		loc, _ := url.Parse(sub.Header().Get("Location"))
		code := loc.Query().Get("code")

		// pkce_code cannot be submitted back to POST /auth/authorize.
		if w := submitAuthorize(g.p, code, testPassword); w.Code != http.StatusBadRequest {
			t.Fatalf("pkce_code at /auth/authorize = %d, want 400", w.Code)
		}

		g.advance(pkce.CodeTTL + time.Second)
		if w := exchangeToken(g.p, true, code, verifier, "mochy-ios", pkce.NativeRedirectURI); w.Code != http.StatusBadRequest {
			t.Fatalf("expired code = %d, want 400", w.Code)
		}

		// Fresh flow -> wrong verifier rejected.
		reqState3, _ := openAuthorizeForm(t, g.p, challenge, "s-badv")
		sub3 := submitAuthorize(g.p, reqState3, testPassword)
		loc3, _ := url.Parse(sub3.Header().Get("Location"))
		if w := exchangeToken(g.p, true, loc3.Query().Get("code"), strings.Repeat("x", 48), "mochy-ios", pkce.NativeRedirectURI); w.Code != http.StatusBadRequest {
			t.Fatalf("wrong verifier = %d, want 400", w.Code)
		}
	})
}
