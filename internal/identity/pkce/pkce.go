// Package pkce implements OAuth2 Authorization Code + PKCE (S256) primitives
// and shared token/code issuance handlers for native clients across identity
// providers.
package pkce

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"mime"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/mochyai/mochy/internal/httpkit"
	"github.com/mochyai/mochy/internal/identity"
	"github.com/mochyai/mochy/internal/kernel"
)

// NativeRedirectURI is the single redirect URI allowed for native PKCE logins.
const NativeRedirectURI = "mochy://auth/callback"

// MethodS256 is the only PKCE code_challenge_method accepted.
const MethodS256 = "S256"

// CodeTTL is the lifetime of a single-use authorization code issued to a
// native client before exchange at POST /auth/token.
const CodeTTL = 60 * time.Second

const (
	returnPrefix      = "pkce:"
	reqKeyPrefix      = "pkce_req:"
	codeKeyPrefix     = "pkce_code:"
	kindReq           = "pkce_req"
	kindCode          = "pkce_code"
	maxTokenBodyBytes = 8 << 10
	tokenRetryAfter   = "5"
)

// ReqKey namespaces an interactive PKCE authorize request key inside
// LoginStates, isolating it from web login states and short-lived auth codes.
func ReqKey(state string) string { return reqKeyPrefix + state }

// CodeKey namespaces a short-lived PKCE authorization code key inside
// LoginStates so POST /auth/token can never consume web or pkce_req states.
func CodeKey(code string) string { return codeKeyPrefix + code }

// IsCodeKey reports whether key carries the pkce_code namespace prefix.
func IsCodeKey(key string) bool { return strings.HasPrefix(key, codeKeyPrefix) }

// IsReqKey reports whether key carries the pkce_req namespace prefix.
func IsReqKey(key string) bool { return strings.HasPrefix(key, reqKeyPrefix) }

// AuthRequest holds the validated query parameters of GET /auth/authorize.
type AuthRequest struct {
	ClientID            string
	RedirectURI         string
	CodeChallenge       string
	CodeChallengeMethod string
	State               string
}

// ParseAuthRequest validates the OAuth2 Authorization Code + PKCE (S256)
// request query parameters.
func ParseAuthRequest(q url.Values) (AuthRequest, error) {
	if q.Get("response_type") != "code" {
		return AuthRequest{}, errors.New("response_type must be code")
	}
	clientID := q.Get("client_id")
	if !isValidClientID(clientID) {
		return AuthRequest{}, errors.New("invalid client_id")
	}
	redirectURI := q.Get("redirect_uri")
	if redirectURI != NativeRedirectURI {
		return AuthRequest{}, errors.New("invalid redirect_uri")
	}
	method := q.Get("code_challenge_method")
	if method != MethodS256 {
		return AuthRequest{}, errors.New("code_challenge_method must be S256")
	}
	challenge := q.Get("code_challenge")
	if !IsValidChallenge(challenge) {
		return AuthRequest{}, errors.New("invalid code_challenge")
	}
	state := q.Get("state")
	if !isValidState(state) {
		return AuthRequest{}, errors.New("invalid state")
	}
	return AuthRequest{
		ClientID:            clientID,
		RedirectURI:         redirectURI,
		CodeChallenge:       challenge,
		CodeChallengeMethod: method,
		State:               state,
	}, nil
}

func isValidClientID(s string) bool {
	if len(s) == 0 || len(s) > 128 {
		return false
	}
	for i := range len(s) {
		if s[i] < 0x21 || s[i] > 0x7E {
			return false
		}
	}
	return true
}

func isValidState(s string) bool {
	if len(s) == 0 || len(s) > 512 {
		return false
	}
	for i := range len(s) {
		if s[i] < 0x20 || s[i] > 0x7E {
			return false
		}
	}
	return true
}

// IsValidChallenge reports whether s is a valid RFC 7636 base64url S256
// code challenge (43..128 unpadded base64url characters).
func IsValidChallenge(s string) bool {
	if len(s) < 43 || len(s) > 128 {
		return false
	}
	for i := range len(s) {
		c := s[i]
		if !((c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || c == '-' || c == '_') {
			return false
		}
	}
	_, err := base64.RawURLEncoding.DecodeString(s)
	return err == nil
}

// IsValidVerifier reports whether s satisfies RFC 7636 section 4.1
// (43..128 unreserved URI characters [A-Za-z0-9\-._~]).
func IsValidVerifier(s string) bool {
	if len(s) < 43 || len(s) > 128 {
		return false
	}
	for i := range len(s) {
		c := s[i]
		if !((c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || c == '-' || c == '.' || c == '_' || c == '~') {
			return false
		}
	}
	return true
}

// Challenge computes the RFC 7636 S256 code challenge
// BASE64URL-ENCODE(SHA256(verifier)).
func Challenge(verifier string) string {
	sum := sha256.Sum256([]byte(verifier))
	return base64.RawURLEncoding.EncodeToString(sum[:])
}

// VerifyS256 verifies BASE64URL-ENCODE(SHA256(verifier)) == challenge in
// constant time.
func VerifyS256(verifier, challenge string) bool {
	if !IsValidVerifier(verifier) || !IsValidChallenge(challenge) {
		return false
	}
	got := Challenge(verifier)
	return subtle.ConstantTimeCompare([]byte(got), []byte(challenge)) == 1
}

// NewRandomToken returns 32 cryptographically random bytes encoded as unpadded
// base64url.
func NewRandomToken() (string, error) {
	var raw [32]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", fmt.Errorf("pkce: random token: %w", err)
	}
	return base64.RawURLEncoding.EncodeToString(raw[:]), nil
}

// BuildCallbackURL builds redirectURI?code=...&state=... for handing an
// authorization code back to the native app.
func BuildCallbackURL(redirectURI, code, state string) string {
	q := url.Values{}
	q.Set("code", code)
	q.Set("state", state)
	return redirectURI + "?" + q.Encode()
}

// ReqPayload is stored inside LoginStates under kind "pkce_req" while the
// user authenticates interactively.
type ReqPayload struct {
	ClientID      string `json:"client_id"`
	RedirectURI   string `json:"redirect_uri"`
	CodeChallenge string `json:"code_challenge"`
	ClientState   string `json:"client_state"`
}

// CodePayload is stored inside LoginStates under kind "pkce_code" for
// CodeTTL after the user authenticates, awaiting exchange at /auth/token.
type CodePayload struct {
	ClientID      string `json:"client_id"`
	RedirectURI   string `json:"redirect_uri"`
	CodeChallenge string `json:"code_challenge"`
	Issuer        string `json:"issuer"`
	Subject       string `json:"subject"`
	DisplayName   string `json:"display_name,omitempty"`
	Email         string `json:"email,omitempty"`
	EmailVerified bool   `json:"email_verified,omitempty"`
}

type envelope struct {
	Kind string       `json:"kind"`
	Req  *ReqPayload  `json:"req,omitempty"`
	Code *CodePayload `json:"code,omitempty"`
}

// IsState reports whether st carries any PKCE envelope (distinct from a
// plain web LoginState whose ReturnTo is an http(s) URL or empty).
func IsState(st identity.LoginState) bool {
	return strings.HasPrefix(st.ReturnTo, returnPrefix)
}

// EncodeReq wraps req and an optional upstream OIDC verifier in a
// kind-tagged LoginState.
func EncodeReq(upstreamVerifier string, req ReqPayload, expiresAt time.Time) (identity.LoginState, error) {
	b, err := json.Marshal(envelope{Kind: kindReq, Req: &req})
	if err != nil {
		return identity.LoginState{}, fmt.Errorf("pkce: encode pkce_req: %w", err)
	}
	return identity.LoginState{Verifier: upstreamVerifier, ReturnTo: returnPrefix + string(b), ExpiresAt: expiresAt}, nil
}

// DecodeReq extracts a "pkce_req" payload from st. Plain web states and
// "pkce_code" states return ok=false.
func DecodeReq(st identity.LoginState) (ReqPayload, bool) {
	raw, ok := strings.CutPrefix(st.ReturnTo, returnPrefix)
	if !ok {
		return ReqPayload{}, false
	}
	var env envelope
	if err := json.Unmarshal([]byte(raw), &env); err != nil || env.Kind != kindReq || env.Req == nil {
		return ReqPayload{}, false
	}
	if !isValidClientID(env.Req.ClientID) || env.Req.RedirectURI != NativeRedirectURI ||
		!IsValidChallenge(env.Req.CodeChallenge) || !isValidState(env.Req.ClientState) {
		return ReqPayload{}, false
	}
	return *env.Req, true
}

// EncodeCode wraps a verified External identity and PKCE binding into a
// kind-tagged single-use "pkce_code" LoginState.
func EncodeCode(ext identity.External, req ReqPayload, expiresAt time.Time) (identity.LoginState, error) {
	cp := CodePayload{
		ClientID:      req.ClientID,
		RedirectURI:   req.RedirectURI,
		CodeChallenge: req.CodeChallenge,
		Issuer:        ext.Issuer,
		Subject:       ext.Subject,
		DisplayName:   ext.Profile.DisplayName,
		Email:         ext.Profile.Email,
		EmailVerified: ext.Profile.EmailVerified,
	}
	b, err := json.Marshal(envelope{Kind: kindCode, Code: &cp})
	if err != nil {
		return identity.LoginState{}, fmt.Errorf("pkce: encode pkce_code: %w", err)
	}
	return identity.LoginState{Verifier: "", ReturnTo: returnPrefix + string(b), ExpiresAt: expiresAt}, nil
}

// DecodeCode extracts a "pkce_code" payload from st. Plain web states and
// "pkce_req" states return ok=false.
func DecodeCode(st identity.LoginState) (CodePayload, bool) {
	raw, ok := strings.CutPrefix(st.ReturnTo, returnPrefix)
	if !ok {
		return CodePayload{}, false
	}
	var env envelope
	if err := json.Unmarshal([]byte(raw), &env); err != nil || env.Kind != kindCode || env.Code == nil {
		return CodePayload{}, false
	}
	if env.Code.Issuer == "" || env.Code.Subject == "" || !isValidClientID(env.Code.ClientID) ||
		env.Code.RedirectURI != NativeRedirectURI || !IsValidChallenge(env.Code.CodeChallenge) {
		return CodePayload{}, false
	}
	return *env.Code, true
}

// External reconstructs the verified identity stored in a pkce_code payload.
func (c CodePayload) External() identity.External {
	return identity.External{
		Issuer:  c.Issuer,
		Subject: c.Subject,
		Profile: identity.ProfileClaims{
			DisplayName:   c.DisplayName,
			Email:         c.Email,
			EmailVerified: c.EmailVerified,
		},
	}
}

// IssueConfig wires the shared authorization-code issuance helper used by
// both oidc and builtin providers after interactive authentication succeeds.
type IssueConfig struct {
	States   identity.LoginStates
	Clock    kernel.Clock
	Log      *slog.Logger
	Provider string
}

// IssueCode mints a single-use authorization code, stores it under the
// pkce_code key namespace for CodeTTL, and redirects the native client to
// mochy://auth/callback?code=...&state=....
func IssueCode(w http.ResponseWriter, r *http.Request, cfg IssueConfig, ext identity.External, req ReqPayload) {
	log := cfg.Log
	if log == nil {
		log = slog.Default()
	}
	provider := cfg.Provider
	if provider == "" {
		provider = "identity"
	}
	fail := func(step string, err error) {
		log.WarnContext(r.Context(), provider+": "+step, "err", err)
		w.Header().Set("Retry-After", tokenRetryAfter)
		http.Error(w, "authentication unavailable", http.StatusServiceUnavailable)
	}
	authCode, err := NewRandomToken()
	if err != nil {
		fail("mint pkce code", err)
		return
	}
	now := cfg.Clock.Now()
	codeState, err := EncodeCode(ext, req, now.Add(CodeTTL))
	if err != nil {
		fail("encode pkce code", err)
		return
	}
	if err := cfg.States.Put(r.Context(), CodeKey(authCode), codeState, now); err != nil {
		fail("store pkce code", err)
		return
	}
	status := http.StatusFound
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		status = http.StatusSeeOther
	}
	w.Header().Set("Cache-Control", "no-store")
	http.Redirect(w, r, BuildCallbackURL(req.RedirectURI, authCode, req.ClientState), status)
}

// TokenConfig wires the shared POST /auth/token exchange handler.
type TokenConfig struct {
	States   identity.LoginStates
	Sessions identity.Sessions
	Clock    kernel.Clock
	Issuer   string
	Log      *slog.Logger
}

type tokenRequest struct {
	GrantType    string `json:"grant_type"`
	Code         string `json:"code"`
	CodeVerifier string `json:"code_verifier"`
	RedirectURI  string `json:"redirect_uri"`
	ClientID     string `json:"client_id"`
}

// ServeToken handles POST /auth/token for both oidc and builtin providers:
// it atomically consumes a single-use "pkce_code", verifies client_id,
// redirect_uri, and PKCE S256 code_verifier, and mints a deployment session
// Bearer token.
func ServeToken(w http.ResponseWriter, r *http.Request, cfg TokenConfig) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Pragma", "no-cache")
	log := cfg.Log
	if log == nil {
		log = slog.Default()
	}

	req, err := parseTokenRequest(w, r)
	if err != nil {
		writeOAuthError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	if req.GrantType == "" {
		writeOAuthError(w, http.StatusBadRequest, "invalid_request", "grant_type is required")
		return
	}
	if req.GrantType != "authorization_code" {
		writeOAuthError(w, http.StatusBadRequest, "unsupported_grant_type", "only authorization_code is supported")
		return
	}
	if req.Code == "" || req.CodeVerifier == "" || req.RedirectURI == "" || req.ClientID == "" {
		writeOAuthError(w, http.StatusBadRequest, "invalid_request", "code, code_verifier, redirect_uri, and client_id are required")
		return
	}
	if !IsValidVerifier(req.CodeVerifier) {
		writeOAuthError(w, http.StatusBadRequest, "invalid_request", "invalid code_verifier")
		return
	}
	if req.RedirectURI != NativeRedirectURI {
		writeOAuthError(w, http.StatusBadRequest, "invalid_grant", "redirect_uri mismatch")
		return
	}

	now := cfg.Clock.Now()
	st, err := cfg.States.Take(r.Context(), CodeKey(req.Code), now)
	switch {
	case errors.Is(err, identity.ErrRejected):
		writeOAuthError(w, http.StatusBadRequest, "invalid_grant", "invalid or expired authorization code")
		return
	case err != nil:
		log.WarnContext(r.Context(), "identity: take pkce code", "err", err)
		w.Header().Set("Retry-After", tokenRetryAfter)
		writeOAuthError(w, http.StatusServiceUnavailable, "temporarily_unavailable", "authentication unavailable")
		return
	}

	payload, ok := DecodeCode(st)
	if !ok {
		writeOAuthError(w, http.StatusBadRequest, "invalid_grant", "invalid authorization code")
		return
	}
	if cfg.Issuer != "" && subtle.ConstantTimeCompare([]byte(payload.Issuer), []byte(cfg.Issuer)) != 1 {
		writeOAuthError(w, http.StatusBadRequest, "invalid_grant", "invalid authorization code")
		return
	}
	if subtle.ConstantTimeCompare([]byte(payload.ClientID), []byte(req.ClientID)) != 1 ||
		subtle.ConstantTimeCompare([]byte(payload.RedirectURI), []byte(req.RedirectURI)) != 1 ||
		!VerifyS256(req.CodeVerifier, payload.CodeChallenge) {
		writeOAuthError(w, http.StatusBadRequest, "invalid_grant", "authorization code verification failed")
		return
	}

	tok, expires, err := cfg.Sessions.Start(r.Context(), payload.External())
	if err != nil {
		if errors.Is(err, identity.ErrRejected) {
			writeOAuthError(w, http.StatusBadRequest, "invalid_grant", "session rejected")
			return
		}
		log.WarnContext(r.Context(), "identity: start pkce session", "err", err)
		w.Header().Set("Retry-After", tokenRetryAfter)
		writeOAuthError(w, http.StatusServiceUnavailable, "temporarily_unavailable", "authentication unavailable")
		return
	}

	expiresIn := max(0, int(expires.Sub(cfg.Clock.Now())/time.Second))
	httpkit.WriteJSON(w, http.StatusOK, map[string]any{
		"access_token": tok,
		"token_type":   "Bearer",
		"expires_in":   expiresIn,
	})
}

func parseTokenRequest(w http.ResponseWriter, r *http.Request) (tokenRequest, error) {
	body := http.MaxBytesReader(w, r.Body, maxTokenBodyBytes)
	defer body.Close()
	raw, err := io.ReadAll(body)
	if err != nil {
		return tokenRequest{}, errors.New("request body unreadable or too large")
	}
	ct := strings.TrimSpace(r.Header.Get("Content-Type"))
	mediaType := "application/x-www-form-urlencoded"
	if ct != "" {
		parsed, _, err := mime.ParseMediaType(ct)
		if err != nil {
			return tokenRequest{}, errors.New("invalid content-type")
		}
		mediaType = parsed
	}
	switch mediaType {
	case "application/json":
		var req tokenRequest
		dec := json.NewDecoder(bytes.NewReader(raw))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&req); err != nil {
			return tokenRequest{}, errors.New("invalid JSON payload")
		}
		var extra any
		if !errors.Is(dec.Decode(&extra), io.EOF) {
			return tokenRequest{}, errors.New("unexpected trailing data")
		}
		return req, nil
	case "application/x-www-form-urlencoded":
		vals, err := url.ParseQuery(string(raw))
		if err != nil {
			return tokenRequest{}, errors.New("invalid form payload")
		}
		return tokenRequest{
			GrantType:    vals.Get("grant_type"),
			Code:         vals.Get("code"),
			CodeVerifier: vals.Get("code_verifier"),
			RedirectURI:  vals.Get("redirect_uri"),
			ClientID:     vals.Get("client_id"),
		}, nil
	default:
		return tokenRequest{}, errors.New("unsupported content-type")
	}
}

func writeOAuthError(w http.ResponseWriter, status int, code, desc string) {
	httpkit.WriteJSON(w, status, map[string]string{
		"error":             code,
		"error_description": desc,
	})
}
