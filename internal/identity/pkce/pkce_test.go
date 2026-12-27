package pkce_test

import (
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/identity"
	"github.com/mochyai/mochy/internal/identity/pkce"
)

func TestParseAuthRequestValidation(t *testing.T) {
	verifier := strings.Repeat("a", 43)
	challenge := pkce.Challenge(verifier)
	valid := func() url.Values {
		q := url.Values{}
		q.Set("response_type", "code")
		q.Set("client_id", "mochy-ios")
		q.Set("redirect_uri", pkce.NativeRedirectURI)
		q.Set("code_challenge", challenge)
		q.Set("code_challenge_method", pkce.MethodS256)
		q.Set("state", "st-123")
		return q
	}

	got, err := pkce.ParseAuthRequest(valid())
	if err != nil {
		t.Fatalf("valid request rejected: %v", err)
	}
	if got.ClientID != "mochy-ios" || got.RedirectURI != pkce.NativeRedirectURI || got.CodeChallenge != challenge || got.State != "st-123" {
		t.Fatalf("unexpected parsed request: %+v", got)
	}

	cases := map[string]func(url.Values){
		"wrong response_type":        func(q url.Values) { q.Set("response_type", "token") },
		"empty client_id":            func(q url.Values) { q.Set("client_id", "") },
		"long client_id":             func(q url.Values) { q.Set("client_id", strings.Repeat("c", 129)) },
		"space in client_id":         func(q url.Values) { q.Set("client_id", "mochy ios") },
		"wrong scheme redirect_uri":  func(q url.Values) { q.Set("redirect_uri", "https://evil.example/callback") },
		"extra path redirect_uri":    func(q url.Values) { q.Set("redirect_uri", "mochy://auth/callback/extra") },
		"userinfo redirect_uri":      func(q url.Values) { q.Set("redirect_uri", "mochy://user@auth/callback") },
		"fragment redirect_uri":      func(q url.Values) { q.Set("redirect_uri", "mochy://auth/callback#frag") },
		"query redirect_uri":         func(q url.Values) { q.Set("redirect_uri", "mochy://auth/callback?x=1") },
		"plain challenge method":     func(q url.Values) { q.Set("code_challenge_method", "plain") },
		"empty challenge method":     func(q url.Values) { q.Del("code_challenge_method") },
		"short challenge":            func(q url.Values) { q.Set("code_challenge", strings.Repeat("a", 42)) },
		"long challenge":             func(q url.Values) { q.Set("code_challenge", strings.Repeat("a", 129)) },
		"padded challenge":           func(q url.Values) { q.Set("code_challenge", challenge+"=") },
		"non-base64url challenge":    func(q url.Values) { q.Set("code_challenge", strings.Repeat("+", 43)) },
		"empty state":                func(q url.Values) { q.Del("state") },
		"long state":                 func(q url.Values) { q.Set("state", strings.Repeat("s", 513)) },
		"control character in state": func(q url.Values) { q.Set("state", "ok\r\nheader") },
	}
	for name, mutate := range cases {
		t.Run(name, func(t *testing.T) {
			q := valid()
			mutate(q)
			if _, err := pkce.ParseAuthRequest(q); err == nil {
				t.Fatalf("%s: expected error, got nil", name)
			}
		})
	}
}

func TestEnvelopeKindIsolation(t *testing.T) {
	exp := time.Date(2026, 12, 1, 12, 10, 0, 0, time.UTC)
	challenge := pkce.Challenge(strings.Repeat("v", 43))
	reqPayload := pkce.ReqPayload{
		ClientID:      "mochy-ios",
		RedirectURI:   pkce.NativeRedirectURI,
		CodeChallenge: challenge,
		ClientState:   "client-st",
	}

	webState := identity.LoginState{Verifier: "upstream-v", ReturnTo: "https://app.example/chat", ExpiresAt: exp}
	if pkce.IsState(webState) {
		t.Fatal("web state misclassified as PKCE")
	}
	if _, ok := pkce.DecodeReq(webState); ok {
		t.Fatal("web state decoded as pkce_req")
	}
	if _, ok := pkce.DecodeCode(webState); ok {
		t.Fatal("web state decoded as pkce_code")
	}

	reqState, err := pkce.EncodeReq("upstream-v", reqPayload, exp)
	if err != nil {
		t.Fatal(err)
	}
	if !pkce.IsState(reqState) {
		t.Fatal("pkce_req not classified as PKCE")
	}
	gotReq, ok := pkce.DecodeReq(reqState)
	if !ok || gotReq != reqPayload {
		t.Fatalf("DecodeReq = %+v, %v", gotReq, ok)
	}
	if _, ok := pkce.DecodeCode(reqState); ok {
		t.Fatal("pkce_req decoded as pkce_code")
	}

	ext := identity.External{
		Issuer:  "https://idp.example",
		Subject: "sub-1",
		Profile: identity.ProfileClaims{
			DisplayName:   "Alice",
			Email:         "alice@example.com",
			EmailVerified: true,
			Picture:       &identity.Picture{ContentType: "image/png", Data: []byte("fake-avatar-bytes")},
		},
	}
	codeState, err := pkce.EncodeCode(ext, reqPayload, exp)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(codeState.ReturnTo, "fake-avatar") || strings.Contains(codeState.ReturnTo, "picture") {
		t.Fatalf("pkce_code must not inline binary picture data: %s", codeState.ReturnTo)
	}
	if !pkce.IsState(codeState) {
		t.Fatal("pkce_code not classified as PKCE")
	}
	if _, ok := pkce.DecodeReq(codeState); ok {
		t.Fatal("pkce_code decoded as pkce_req")
	}
	gotCode, ok := pkce.DecodeCode(codeState)
	if !ok || gotCode.External().Subject != "sub-1" || gotCode.ClientID != "mochy-ios" || gotCode.External().Profile.Picture != nil {
		t.Fatalf("DecodeCode = %+v, %v", gotCode, ok)
	}
	if pkce.ReqKey("abc") == pkce.CodeKey("abc") || !pkce.IsReqKey(pkce.ReqKey("abc")) || !pkce.IsCodeKey(pkce.CodeKey("abc")) {
		t.Fatal("PKCE key namespaces are not isolated")
	}
}

func TestVerifyS256(t *testing.T) {
	verifier := "dBjftJeZ4CVP-mB92K27uhbUJU1p1r_wW1gFWFOEjXk"
	challenge := pkce.Challenge(verifier)
	if !pkce.VerifyS256(verifier, challenge) {
		t.Fatal("valid verifier rejected")
	}
	if pkce.VerifyS256(verifier+"x", challenge) {
		t.Fatal("wrong verifier accepted")
	}
	if pkce.VerifyS256("too-short", challenge) {
		t.Fatal("short verifier accepted")
	}
}
