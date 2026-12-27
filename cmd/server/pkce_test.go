package main

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"testing"

	"github.com/mochyai/mochy/internal/host/app"
	"github.com/mochyai/mochy/internal/host/domain"
	"github.com/mochyai/mochy/internal/host/wire"
	"github.com/mochyai/mochy/internal/identity/builtin"
	"github.com/mochyai/mochy/internal/identity/local"
	"github.com/mochyai/mochy/internal/identity/pkce"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/kernel/wallclock"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/sqlite"
	"github.com/mochyai/mochy/internal/store/storetest/matrix"
)

var reqStateInputRE = regexp.MustCompile(`name="req_state"\s+value="([^"]+)"`)

func TestBuiltinPKCEUserInfoAndLogout(t *testing.T) {
	db, err := sqlite.Open(t.Context(), matrix.Storage(t, store.EngineSQLite, wire.Migrations()), wire.Migrations())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })

	pw := "native-pkce-test-password"
	cfg := config{Builtin: &builtin.Config{Password: kernel.NewSecret(pw)}}
	idp := local.New()
	cat := catalog(app.IdentityProvider{Provider: idp, BootID: idp.BootID()}, builtinProvider(cfg, wallclock.Clock{}, nil), nil)
	raw := domain.RawConfig{
		Form:     domain.FormSingle,
		Identity: domain.IdentityBuiltin,
		DSN:      "sqlite:unused",
		BlobDir:  t.TempDir(),
		Listen:   "127.0.0.1:0",
		RootKey:  kernel.NewSecret("test-root"),
		Timings:  domain.DefaultTimings(),
	}
	plan, err := domain.Plan(domain.BinaryServer, raw)
	if err != nil {
		t.Fatal(err)
	}
	rt, err := wire.New(cat, nil, nil, wire.Options{}).Assemble(t.Context(), plan, db, func() app.Readiness {
		return app.Readiness{Ready: true, State: string(domain.StateServing)}
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = rt.Close() })
	h := rt.Handler()

	verifier := "server-e2e-pkce-verifier-0123456789abcdef-ABCDEF"
	sum := sha256.Sum256([]byte(verifier))
	challenge := base64.RawURLEncoding.EncodeToString(sum[:])

	q := url.Values{
		"response_type":         {"code"},
		"client_id":             {"mochy-ios"},
		"redirect_uri":          {pkce.NativeRedirectURI},
		"code_challenge":        {challenge},
		"code_challenge_method": {"S256"},
		"state":                 {"s-e2e"},
	}
	formRec := httptest.NewRecorder()
	h.ServeHTTP(formRec, httptest.NewRequest(http.MethodGet, "/api/auth/authorize?"+q.Encode(), nil))
	if formRec.Code != http.StatusOK {
		t.Fatalf("GET /api/auth/authorize = %d %s", formRec.Code, formRec.Body.String())
	}
	m := reqStateInputRE.FindStringSubmatch(formRec.Body.String())
	if len(m) != 2 {
		t.Fatalf("missing req_state in form: %s", formRec.Body.String())
	}
	if cookies := formRec.Result().Cookies(); len(cookies) != 0 {
		t.Fatalf("GET /api/auth/authorize set unexpected cookies: %+v", cookies)
	}

	subForm := url.Values{"req_state": {m[1]}, "password": {pw}}
	subReq := httptest.NewRequest(http.MethodPost, "/api/auth/authorize", strings.NewReader(subForm.Encode()))
	subReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	subReq.Header.Set("Origin", "http://example.com")
	subReq.Header.Set("Sec-Fetch-Site", "same-origin")
	subRec := httptest.NewRecorder()
	h.ServeHTTP(subRec, subReq)
	if subRec.Code != http.StatusSeeOther {
		t.Fatalf("POST /api/auth/authorize = %d %s, want 303", subRec.Code, subRec.Body.String())
	}
	loc, err := url.Parse(subRec.Header().Get("Location"))
	if err != nil || loc.Query().Get("code") == "" || loc.Query().Get("state") != "s-e2e" {
		t.Fatalf("Location = %q", subRec.Header().Get("Location"))
	}

	tokForm := url.Values{
		"grant_type":    {"authorization_code"},
		"code":          {loc.Query().Get("code")},
		"code_verifier": {verifier},
		"redirect_uri":  {pkce.NativeRedirectURI},
		"client_id":     {"mochy-ios"},
	}
	tokReq := httptest.NewRequest(http.MethodPost, "/api/auth/token", strings.NewReader(tokForm.Encode()))
	tokReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	tokRec := httptest.NewRecorder()
	h.ServeHTTP(tokRec, tokReq)
	if tokRec.Code != http.StatusOK {
		t.Fatalf("POST /api/auth/token = %d %s", tokRec.Code, tokRec.Body.String())
	}
	var tokResp struct {
		AccessToken string `json:"access_token"`
		TokenType   string `json:"token_type"`
	}
	if err := json.Unmarshal(tokRec.Body.Bytes(), &tokResp); err != nil {
		t.Fatal(err)
	}
	if tokResp.AccessToken == "" || tokResp.TokenType != "Bearer" {
		t.Fatalf("unexpected token response: %+v", tokResp)
	}

	// Bearer token accepted by GET /api/auth/userinfo.
	uiReq := httptest.NewRequest(http.MethodGet, "/api/auth/userinfo", nil)
	uiReq.Header.Set("Authorization", "Bearer "+tokResp.AccessToken)
	uiRec := httptest.NewRecorder()
	h.ServeHTTP(uiRec, uiReq)
	if uiRec.Code != http.StatusOK || !strings.Contains(uiRec.Body.String(), `"sub":"owner"`) {
		t.Fatalf("GET /api/auth/userinfo = %d %s", uiRec.Code, uiRec.Body.String())
	}

	// Revoke via POST /api/auth/logout and confirm userinfo now rejects with 401.
	loReq := httptest.NewRequest(http.MethodPost, "/api/auth/logout", nil)
	loReq.Header.Set("Authorization", "Bearer "+tokResp.AccessToken)
	loRec := httptest.NewRecorder()
	h.ServeHTTP(loRec, loReq)
	if loRec.Code != http.StatusOK {
		t.Fatalf("POST /api/auth/logout = %d %s", loRec.Code, loRec.Body.String())
	}
	uiAfter := httptest.NewRecorder()
	h.ServeHTTP(uiAfter, uiReq)
	if uiAfter.Code != http.StatusUnauthorized {
		t.Fatalf("GET /api/auth/userinfo after logout = %d %s, want 401", uiAfter.Code, uiAfter.Body.String())
	}
}
