package oidc

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/identity/pkce"
)

func pkcePair() (verifier, challenge string) {
	verifier = "native-pkce-verifier-0123456789abcdef-ABCDEF-xyz"
	sum := sha256.Sum256([]byte(verifier))
	return verifier, base64.RawURLEncoding.EncodeToString(sum[:])
}

func authorizeURL(clientID, redirectURI, challenge, method, state string) string {
	q := url.Values{}
	q.Set("response_type", "code")
	q.Set("client_id", clientID)
	q.Set("redirect_uri", redirectURI)
	q.Set("code_challenge", challenge)
	q.Set("code_challenge_method", method)
	q.Set("state", state)
	return "/auth/authorize?" + q.Encode()
}

func (g *rig) nativeAuthorizeAndCallback(subject, clientID, challenge, clientState string) *httptest.ResponseRecorder {
	g.t.Helper()
	w := serveRoute(g.p, httptest.NewRequest(http.MethodGet, authorizeURL(clientID, pkce.NativeRedirectURI, challenge, "S256", clientState), nil))
	if w.Code != http.StatusFound {
		g.t.Fatalf("GET /auth/authorize = %d %s", w.Code, w.Body.String())
	}
	cb := g.callbackFor(w, subject)
	return serveRoute(g.p, cb)
}

func postTokenForm(p *Provider, form url.Values) *httptest.ResponseRecorder {
	r := httptest.NewRequest(http.MethodPost, "/auth/token", strings.NewReader(form.Encode()))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	return serveRoute(p, r)
}

func postTokenJSON(p *Provider, body map[string]string) *httptest.ResponseRecorder {
	b, _ := json.Marshal(body)
	r := httptest.NewRequest(http.MethodPost, "/auth/token", bytes.NewReader(b))
	r.Header.Set("Content-Type", "application/json")
	return serveRoute(p, r)
}

func TestPKCEHappyPathAndLogout(t *testing.T) {
	for _, asJSON := range []bool{false, true} {
		name := "form"
		if asJSON {
			name = "json"
		}
		t.Run(name, func(t *testing.T) {
			g := newRig(t)
			verifier, challenge := pkcePair()
			cbResp := g.nativeAuthorizeAndCallback("native-user-1", "mochy-ios", challenge, "client-st-1")
			if cbResp.Code != http.StatusFound {
				t.Fatalf("callback = %d %s", cbResp.Code, cbResp.Body.String())
			}
			if cbResp.Header().Get("Cache-Control") != "no-store" {
				t.Fatalf("Cache-Control = %q, want no-store", cbResp.Header().Get("Cache-Control"))
			}
			if cookieOf(cbResp.Result(), SessionCookie) != nil {
				t.Fatal("native callback must not set browser session cookie")
			}
			loc, err := url.Parse(cbResp.Header().Get("Location"))
			if err != nil || loc.Scheme != "mochy" || loc.Host != "auth" || loc.Path != "/callback" {
				t.Fatalf("Location = %q", cbResp.Header().Get("Location"))
			}
			code := loc.Query().Get("code")
			if code == "" || loc.Query().Get("state") != "client-st-1" {
				t.Fatalf("redirect query = %v", loc.Query())
			}

			var tokResp *httptest.ResponseRecorder
			if asJSON {
				tokResp = postTokenJSON(g.p, map[string]string{
					"grant_type":    "authorization_code",
					"code":          code,
					"code_verifier": verifier,
					"redirect_uri":  pkce.NativeRedirectURI,
					"client_id":     "mochy-ios",
				})
			} else {
				form := url.Values{
					"grant_type":    {"authorization_code"},
					"code":          {code},
					"code_verifier": {verifier},
					"redirect_uri":  {pkce.NativeRedirectURI},
					"client_id":     {"mochy-ios"},
				}
				tokResp = postTokenForm(g.p, form)
			}
			if tokResp.Code != http.StatusOK {
				t.Fatalf("POST /auth/token = %d %s", tokResp.Code, tokResp.Body.String())
			}
			if tokResp.Header().Get("Cache-Control") != "no-store" || tokResp.Header().Get("Pragma") != "no-cache" {
				t.Fatalf("token headers = %v", tokResp.Header())
			}
			var out struct {
				AccessToken string `json:"access_token"`
				TokenType   string `json:"token_type"`
				ExpiresIn   int    `json:"expires_in"`
			}
			if err := json.Unmarshal(tokResp.Body.Bytes(), &out); err != nil {
				t.Fatal(err)
			}
			if out.AccessToken == "" || out.TokenType != "Bearer" || out.ExpiresIn <= 0 {
				t.Fatalf("token response = %+v", out)
			}

			// Bearer authenticates API calls and is revoked by POST /auth/logout.
			ext, err := g.p.Authenticate(t.Context(), bearer(out.AccessToken))
			if err != nil || ext.Subject != "native-user-1" || ext.Issuer != g.idp.URL() {
				t.Fatalf("Authenticate(bearer) = %+v, %v", ext, err)
			}
			outReq := httptest.NewRequest(http.MethodPost, "https://api.example/auth/logout", nil)
			outReq.Header.Set("Authorization", "Bearer "+out.AccessToken)
			if lw := serveRoute(g.p, outReq); lw.Code != http.StatusOK {
				t.Fatalf("logout = %d", lw.Code)
			}
			if _, err := g.p.Authenticate(t.Context(), bearer(out.AccessToken)); err == nil {
				t.Fatal("revoked bearer still accepted")
			}

			// Code replay must fail with invalid_grant.
			replay := postTokenJSON(g.p, map[string]string{
				"grant_type":    "authorization_code",
				"code":          code,
				"code_verifier": verifier,
				"redirect_uri":  pkce.NativeRedirectURI,
				"client_id":     "mochy-ios",
			})
			if replay.Code != http.StatusBadRequest || !strings.Contains(replay.Body.String(), `"invalid_grant"`) {
				t.Fatalf("replay = %d %s, want 400 invalid_grant", replay.Code, replay.Body.String())
			}
		})
	}
}

func TestPKCEAdversarialRejections(t *testing.T) {
	verifier, challenge := pkcePair()

	t.Run("bad authorize params", func(t *testing.T) {
		g := newRig(t)
		badURLs := []string{
			authorizeURL("mochy-ios", "https://evil.example/cb", challenge, "S256", "s1"),
			authorizeURL("mochy-ios", "mochy://auth/callback#frag", challenge, "S256", "s1"),
			authorizeURL("mochy-ios", pkce.NativeRedirectURI, challenge, "plain", "s1"),
			authorizeURL("", pkce.NativeRedirectURI, challenge, "S256", "s1"),
			authorizeURL("mochy-ios", pkce.NativeRedirectURI, "short", "S256", "s1"),
		}
		for _, u := range badURLs {
			w := serveRoute(g.p, httptest.NewRequest(http.MethodGet, u, nil))
			if w.Code != http.StatusBadRequest {
				t.Errorf("GET %s = %d, want 400", u, w.Code)
			}
		}
	})

	t.Run("wrong verifier consumes code", func(t *testing.T) {
		g := newRig(t)
		cbResp := g.nativeAuthorizeAndCallback("u1", "mochy-ios", challenge, "s1")
		loc, _ := url.Parse(cbResp.Header().Get("Location"))
		code := loc.Query().Get("code")

		bad := postTokenJSON(g.p, map[string]string{
			"grant_type":    "authorization_code",
			"code":          code,
			"code_verifier": strings.Repeat("z", 48),
			"redirect_uri":  pkce.NativeRedirectURI,
			"client_id":     "mochy-ios",
		})
		if bad.Code != http.StatusBadRequest || !strings.Contains(bad.Body.String(), `"invalid_grant"`) {
			t.Fatalf("wrong verifier = %d %s", bad.Code, bad.Body.String())
		}
		// Even with the right verifier afterward, code is gone.
		after := postTokenJSON(g.p, map[string]string{
			"grant_type":    "authorization_code",
			"code":          code,
			"code_verifier": verifier,
			"redirect_uri":  pkce.NativeRedirectURI,
			"client_id":     "mochy-ios",
		})
		if after.Code != http.StatusBadRequest {
			t.Fatalf("code survived failed verify: %d", after.Code)
		}
	})

	t.Run("expired code rejected", func(t *testing.T) {
		g := newRig(t)
		cbResp := g.nativeAuthorizeAndCallback("u1", "mochy-ios", challenge, "s1")
		loc, _ := url.Parse(cbResp.Header().Get("Location"))
		code := loc.Query().Get("code")

		g.advance(pkce.CodeTTL + time.Second)
		w := postTokenJSON(g.p, map[string]string{
			"grant_type":    "authorization_code",
			"code":          code,
			"code_verifier": verifier,
			"redirect_uri":  pkce.NativeRedirectURI,
			"client_id":     "mochy-ios",
		})
		if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), `"invalid_grant"`) {
			t.Fatalf("expired code = %d %s", w.Code, w.Body.String())
		}
	})

	t.Run("cross redemption rejected", func(t *testing.T) {
		g := newRig(t)
		// 1. Web login state cannot be exchanged at /auth/token AND stays intact for /auth/callback.
		webW := g.begin(g.p, "/chat")
		webState := stateCookieOf(webW.Result()).Value
		w1 := postTokenJSON(g.p, map[string]string{
			"grant_type":    "authorization_code",
			"code":          webState,
			"code_verifier": verifier,
			"redirect_uri":  pkce.NativeRedirectURI,
			"client_id":     "mochy-ios",
		})
		if w1.Code != http.StatusBadRequest || !strings.Contains(w1.Body.String(), `"invalid_grant"`) {
			t.Fatalf("web state at /auth/token = %d %s", w1.Code, w1.Body.String())
		}
		if webCB := serveRoute(g.p, g.callbackFor(webW, "web-user")); webCB.Code != http.StatusFound || cookieOf(webCB.Result(), SessionCookie) == nil {
			t.Fatalf("web login state was destroyed by /auth/token: %d %s", webCB.Code, webCB.Body.String())
		}

		// 2. pkce_req state cannot be exchanged at /auth/token AND stays intact for /auth/callback.
		authW := serveRoute(g.p, httptest.NewRequest(http.MethodGet, authorizeURL("mochy-ios", pkce.NativeRedirectURI, challenge, "S256", "s1"), nil))
		reqState := stateCookieOf(authW.Result()).Value
		if !pkce.IsReqKey(reqState) {
			t.Fatalf("pkce_req state = %q, want pkce_req: prefix", reqState)
		}
		w2 := postTokenJSON(g.p, map[string]string{
			"grant_type":    "authorization_code",
			"code":          reqState,
			"code_verifier": verifier,
			"redirect_uri":  pkce.NativeRedirectURI,
			"client_id":     "mochy-ios",
		})
		if w2.Code != http.StatusBadRequest || !strings.Contains(w2.Body.String(), `"invalid_grant"`) {
			t.Fatalf("pkce_req at /auth/token = %d %s", w2.Code, w2.Body.String())
		}
		if pkceCB := serveRoute(g.p, g.callbackFor(authW, "pkce-user")); pkceCB.Code != http.StatusFound || !strings.HasPrefix(pkceCB.Header().Get("Location"), pkce.NativeRedirectURI+"?") {
			t.Fatalf("pkce_req state was destroyed by /auth/token: %d %s", pkceCB.Code, pkceCB.Body.String())
		}

		// 3. pkce_code cannot be fed back into /auth/callback AND stays intact for /auth/token.
		cbResp := g.nativeAuthorizeAndCallback("u1", "mochy-ios", challenge, "s1")
		loc, _ := url.Parse(cbResp.Header().Get("Location"))
		authCode := loc.Query().Get("code")
		for _, forgedState := range []string{authCode, pkce.CodeKey(authCode)} {
			forgedCB := httptest.NewRequest(http.MethodGet, "/auth/callback?state="+url.QueryEscape(forgedState)+"&code=fake", nil)
			forgedCB.AddCookie(&http.Cookie{Name: stateCookie(forgedState), Value: forgedState})
			w3 := serveRoute(g.p, forgedCB)
			if w3.Code != http.StatusBadRequest {
				t.Fatalf("pkce_code (%q) at /auth/callback = %d %s, want 400", forgedState, w3.Code, w3.Body.String())
			}
		}
		okTok := postTokenJSON(g.p, map[string]string{
			"grant_type":    "authorization_code",
			"code":          authCode,
			"code_verifier": verifier,
			"redirect_uri":  pkce.NativeRedirectURI,
			"client_id":     "mochy-ios",
		})
		if okTok.Code != http.StatusOK {
			t.Fatalf("pkce_code was destroyed by /auth/callback probe: %d %s", okTok.Code, okTok.Body.String())
		}
	})

	t.Run("unsupported grant type", func(t *testing.T) {
		g := newRig(t)
		w := postTokenJSON(g.p, map[string]string{"grant_type": "client_credentials"})
		if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), `"unsupported_grant_type"`) {
			t.Fatalf("unsupported grant = %d %s", w.Code, w.Body.String())
		}
	})
}
