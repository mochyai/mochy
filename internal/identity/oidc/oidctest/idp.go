// Package oidctest is a local OpenID Connect issuer for tests: discovery,
// JWKS with key rotation, the authorization code flow with PKCE S256,
// userinfo and a public avatar asset endpoint shaped like Zitadel's. Its
// clock is the caller's, so tokens expire when the test says.
package oidctest

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync"
	"testing"
	"time"

	jose "github.com/go-jose/go-jose/v4"
	"github.com/go-jose/go-jose/v4/jwt"
)

// ClientID is the only client the issuer serves.
const ClientID = "mochy-test"

// TokenTTL is the lifetime of every token the issuer signs.
const TokenTTL = time.Hour

// User is a subject's profile; ID tokens carry Name, PreferredUsername,
// Email and Picture only when InToken is set, as Zitadel leaves them to
// userinfo by default.
type User struct {
	Name, PreferredUsername, Email, Picture string
	InToken                                 bool
}

// Claims are the ID token claims Sign writes; zero fields take the
// issuer's defaults (its URL, ClientID, now and now+TokenTTL).
type Claims struct {
	Issuer, Subject string
	Audience        []string
	AuthorizedParty string
	Nonce           string
	IssuedAt, Exp   time.Time
	NotBefore       time.Time
	Profile         User
}

// IdP is one issuer on an httptest server.
type IdP struct {
	t   *testing.T
	srv *httptest.Server
	now func() time.Time

	mu        sync.Mutex
	keys      []*ecdsa.PrivateKey // published, newest last
	kids      []string
	users     map[string]User
	codes     map[string]grant  // authorization code -> grant
	access    map[string]access // access token -> subject and expiry
	avatars   map[string][]byte // subject -> avatar
	avatarCT  string
	failing   bool
	noInfo    bool
	stall     bool
	mint      func(subject string) string
	lastNonce string
	release   chan struct{}

	// KeyFetches counts JWKS requests.
	KeyFetches int
}

type grant struct{ subject, challenge, redirect, nonce string }

type access struct {
	subject string
	exp     time.Time
}

// New starts an issuer whose tokens are dated by now.
func New(t *testing.T, now func() time.Time) *IdP {
	p := &IdP{t: t, now: now, users: map[string]User{}, codes: map[string]grant{},
		access: map[string]access{}, avatars: map[string][]byte{}, avatarCT: "image/png", release: make(chan struct{})}
	p.Rotate()
	mux := http.NewServeMux()
	mux.HandleFunc("GET /.well-known/openid-configuration", p.discovery)
	mux.HandleFunc("GET /keys", p.jwks)
	mux.HandleFunc("POST /oauth/token", p.token)
	mux.HandleFunc("GET /oidc/userinfo", p.userinfo)
	mux.HandleFunc("GET /assets/v1/users/{id}/avatar", p.avatar)
	p.srv = httptest.NewServer(mux)
	t.Cleanup(p.srv.Close)
	t.Cleanup(func() { close(p.release) }) // runs first: frees stalled handlers before Close waits
	return p
}

// URL is the issuer URL.
func (p *IdP) URL() string { return p.srv.URL }

// LastNonce returns the nonce sent with the most recent authorization_code
// exchange so MintWith test hooks can sign valid nonce-bound ID tokens.
func (p *IdP) LastNonce() string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.lastNonce
}

// SetUser sets subject's profile.
func (p *IdP) SetUser(subject string, u User) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.users[subject] = u
}

// Rotate publishes a new signing key, which signs from now on; earlier keys
// stay published.
func (p *IdP) Rotate() {
	k, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		p.t.Fatal(err)
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.keys = append(p.keys, k)
	p.kids = append(p.kids, rand.Text())
}

// Fail makes discovery, JWKS and the token endpoint answer 500.
func (p *IdP) Fail() { p.set(func() { p.failing = true }) }

// FailUserinfo makes the userinfo endpoint answer 500.
func (p *IdP) FailUserinfo() { p.set(func() { p.noInfo = true }) }

// MintWith replaces the ID token the token endpoint returns; an empty one
// is left out of the response.
func (p *IdP) MintWith(f func(subject string) string) { p.set(func() { p.mint = f }) }

// Stall makes the next discovery or JWKS request hang until the test ends.
func (p *IdP) Stall() { p.set(func() { p.stall = true }) }

func (p *IdP) set(f func()) {
	p.mu.Lock()
	defer p.mu.Unlock()
	f()
}

// KeyFetchCount is how many times the key set was read.
func (p *IdP) KeyFetchCount() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.KeyFetches
}

// SetAvatar publishes subject's avatar at AvatarURL, served with the
// Content-Type set by SetAvatarType (image/png by default).
func (p *IdP) SetAvatar(subject string, b []byte) { p.set(func() { p.avatars[subject] = b }) }

// AvatarURL is where subject's avatar is published.
func (p *IdP) AvatarURL(subject string) string {
	return p.URL() + "/assets/v1/users/" + subject + "/avatar"
}

// SetAvatarType is the Content-Type avatar reads answer with.
func (p *IdP) SetAvatarType(ct string) { p.set(func() { p.avatarCT = ct }) }

// IDToken signs an ID token for subject with the newest key.
func (p *IdP) IDToken(subject string) string { return p.Sign(Claims{Subject: subject}) }

// Sign signs c with the newest key.
func (p *IdP) Sign(c Claims) string {
	p.mu.Lock()
	k, kid := p.keys[len(p.keys)-1], p.kids[len(p.kids)-1]
	if c.Profile == (User{}) {
		c.Profile = p.users[c.Subject]
	}
	p.mu.Unlock()
	return p.sign(k, kid, c)
}

// Unpublished signs an ID token for subject with a key the issuer never
// publishes.
func (p *IdP) Unpublished(subject string) string {
	k, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		p.t.Fatal(err)
	}
	return p.sign(k, rand.Text(), Claims{Subject: subject})
}

func (p *IdP) sign(k *ecdsa.PrivateKey, kid string, c Claims) string {
	now := p.now()
	if c.Issuer == "" {
		c.Issuer = p.URL()
	}
	if c.Audience == nil {
		c.Audience = []string{ClientID}
	}
	if c.IssuedAt.IsZero() {
		c.IssuedAt = now
	}
	if c.Exp.IsZero() {
		c.Exp = c.IssuedAt.Add(TokenTTL)
	}
	s, err := jose.NewSigner(jose.SigningKey{Algorithm: jose.ES256, Key: k},
		(&jose.SignerOptions{}).WithType("JWT").WithHeader("kid", kid))
	if err != nil {
		p.t.Fatal(err)
	}
	std := jwt.Claims{Issuer: c.Issuer, Subject: c.Subject, Audience: jwt.Audience(c.Audience),
		IssuedAt: jwt.NewNumericDate(c.IssuedAt), Expiry: jwt.NewNumericDate(c.Exp)}
	if !c.NotBefore.IsZero() {
		std.NotBefore = jwt.NewNumericDate(c.NotBefore)
	}
	extra := map[string]any{}
	if u := c.Profile; u.InToken {
		extra = map[string]any{"name": u.Name, "preferred_username": u.PreferredUsername, "email": u.Email, "picture": u.Picture}
	}
	if c.AuthorizedParty != "" {
		extra["azp"] = c.AuthorizedParty
	}
	if c.Nonce != "" {
		extra["nonce"] = c.Nonce
	}
	raw, err := jwt.Signed(s).Claims(std).Claims(extra).Serialize()
	if err != nil {
		p.t.Fatal(err)
	}
	return raw
}

// Approve stands in for the user signing in as subject at the authorize
// URL the provider redirected to; it returns the callback URL the browser
// is sent back to.
func (p *IdP) Approve(authorize, subject string) string {
	u, err := url.Parse(authorize)
	if err != nil {
		p.t.Fatal(err)
	}
	q := u.Query()
	if q.Get("response_type") != "code" || q.Get("client_id") != ClientID || q.Get("code_challenge_method") != "S256" ||
		q.Get("code_challenge") == "" || q.Get("state") == "" {
		p.t.Fatalf("authorize URL %s: want a code request with S256 PKCE and a state", authorize)
	}
	code := rand.Text()
	p.set(func() { p.codes[code] = grant{subject, q.Get("code_challenge"), q.Get("redirect_uri"), q.Get("nonce")} })
	back, err := url.Parse(q.Get("redirect_uri"))
	if err != nil {
		p.t.Fatal(err)
	}
	bq := back.Query()
	bq.Set("code", code)
	bq.Set("state", q.Get("state"))
	back.RawQuery = bq.Encode()
	return back.String()
}

// session issues the tokens a completed login returns: an ID token and
// an access token valid for TokenTTL.
func (p *IdP) session(subject, nonce string) (id, accessToken string) {
	accessToken = rand.Text()
	p.set(func() { p.access[accessToken] = access{subject, p.now().Add(TokenTTL)} })
	return p.Sign(Claims{Subject: subject, Nonce: nonce}), accessToken
}

func (p *IdP) gate(w http.ResponseWriter) bool {
	p.mu.Lock()
	fail, stall := p.failing, p.stall
	p.stall = false
	p.mu.Unlock()
	if stall {
		<-p.release
	}
	if fail || stall {
		http.Error(w, "unavailable", http.StatusInternalServerError)
		return false
	}
	return true
}

func (p *IdP) discovery(w http.ResponseWriter, _ *http.Request) {
	if !p.gate(w) {
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"issuer": p.URL(), "authorization_endpoint": p.URL() + "/oauth/authorize",
		"token_endpoint": p.URL() + "/oauth/token", "userinfo_endpoint": p.URL() + "/oidc/userinfo",
		"jwks_uri": p.URL() + "/keys", "id_token_signing_alg_values_supported": []string{"ES256"},
	})
}

func (p *IdP) jwks(w http.ResponseWriter, _ *http.Request) {
	p.set(func() { p.KeyFetches++ })
	if !p.gate(w) {
		return
	}
	p.mu.Lock()
	set := jose.JSONWebKeySet{}
	for i, k := range p.keys {
		set.Keys = append(set.Keys, jose.JSONWebKey{Key: &k.PublicKey, KeyID: p.kids[i], Algorithm: "ES256", Use: "sig"})
	}
	p.mu.Unlock()
	writeJSON(w, http.StatusOK, set)
}

func (p *IdP) token(w http.ResponseWriter, r *http.Request) {
	p.mu.Lock()
	fail := p.failing
	p.mu.Unlock()
	if fail {
		http.Error(w, "unavailable", http.StatusInternalServerError)
		return
	}
	if err := r.ParseForm(); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_request"})
		return
	}
	if id, _, ok := r.BasicAuth(); ok && id != ClientID || !ok && r.PostForm.Get("client_id") != ClientID {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "invalid_client"})
		return
	}
	var subject, nonce string
	switch r.PostForm.Get("grant_type") {
	case "authorization_code":
		p.mu.Lock()
		g, ok := p.codes[r.PostForm.Get("code")]
		delete(p.codes, r.PostForm.Get("code"))
		p.mu.Unlock()
		sum := sha256.Sum256([]byte(r.PostForm.Get("code_verifier")))
		if !ok || base64.RawURLEncoding.EncodeToString(sum[:]) != g.challenge || r.PostForm.Get("redirect_uri") != g.redirect {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_grant"})
			return
		}
		subject, nonce = g.subject, g.nonce
	default:
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "unsupported_grant_type"})
		return
	}
	id, accessToken := p.session(subject, nonce)
	p.mu.Lock()
	p.lastNonce = nonce
	mint := p.mint
	p.mu.Unlock()
	if mint != nil {
		id = mint(subject) // outside the lock: it may Sign
	}
	body := map[string]any{"access_token": accessToken, "token_type": "Bearer",
		"expires_in": int(TokenTTL / time.Second)}
	if id != "" {
		body["id_token"] = id
	}
	writeJSON(w, http.StatusOK, body)
}

func bearer(r *http.Request) (string, bool) {
	const prefix = "Bearer "
	h := r.Header.Get("Authorization")
	if len(h) <= len(prefix) || h[:len(prefix)] != prefix {
		return "", false
	}
	return h[len(prefix):], true
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}
