package oidc

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"net/http"
	"net/url"
	"time"

	"golang.org/x/oauth2"

	"github.com/mochyai/mochy/internal/httpkit"
	"github.com/mochyai/mochy/internal/identity"
	"github.com/mochyai/mochy/internal/identity/pkce"
)

// retryAfter is the Retry-After of a login the IdP or store cannot serve.
const retryAfter = "5"

// Routes are the public login routes, mounted under /auth/: login,
// callback and logout, as the old frontend calls them. The old server
// answered their failures in plain text.
func (p *Provider) Routes() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /auth/login", p.login)
	mux.HandleFunc("GET /auth/authorize", p.authorize)
	mux.HandleFunc("GET /auth/callback", p.callback)
	mux.HandleFunc("POST /auth/token", p.token)
	mux.HandleFunc("POST /auth/logout", p.logout)
	mux.HandleFunc("POST /auth/desktop/start", p.desktopStart)
	mux.HandleFunc("POST /auth/desktop/complete", p.desktopComplete)
	return mux
}

func unavailable(w http.ResponseWriter) {
	w.Header().Set("Retry-After", retryAfter)
	http.Error(w, "authentication unavailable", http.StatusServiceUnavailable)
}

// exchange trades the callback's authorization code for tokens at the IdP,
// bounded by fetchTimeout like the other IdP calls.
func (p *Provider) exchange(ctx context.Context, md *metadata, code, verifier string) (*oauth2.Token, error) {
	ctx = context.WithValue(ctx, oauth2.HTTPClient, p.http)
	ctx, cancel := context.WithTimeout(ctx, fetchTimeout)
	defer cancel()
	return md.oauth(p.cfg).Exchange(ctx, code, oauth2.VerifierOption(verifier))
}

// loginNonce derives the OIDC nonce deterministically from the per-login PKCE
// verifier so the callback enforces nonce binding without altering login_state.
func loginNonce(verifier string) string {
	sum := sha256.Sum256([]byte("mochy-oidc-nonce:" + verifier))
	return base64.RawURLEncoding.EncodeToString(sum[:])
}

// login starts the code flow: a 32-byte state and PKCE verifier kept for
// StateTTL with where to land, the state also in a Lax cookie of this
// browser (Lax, so the IdP's redirect back carries it), then the redirect
// to the IdP.
func (p *Provider) login(w http.ResponseWriter, r *http.Request) {
	md, err := p.issuer.metadata(r.Context())
	if err != nil {
		unavailable(w)
		return
	}
	state, verifier := oauth2.GenerateVerifier(), oauth2.GenerateVerifier()
	now := p.clock.Now()
	returnTo := p.returnTo(r.URL.Query().Get("return_to"))
	if attempt := r.URL.Query().Get("desktop_attempt"); attempt != "" {
		cbReturnTo, ok := p.consumeDesktopStart(w, r, attempt, now)
		if !ok {
			return
		}
		returnTo = cbReturnTo
	}
	st := identity.LoginState{Verifier: verifier, ReturnTo: returnTo, ExpiresAt: now.Add(StateTTL)}
	if err := p.states.Put(r.Context(), state, st, now); err != nil {
		p.log.WarnContext(r.Context(), "oidc: store login state", "err", err)
		unavailable(w)
		return
	}
	p.setCookie(w, &http.Cookie{Name: stateCookie(state), Value: state, Path: "/", MaxAge: int(StateTTL / time.Second),
		HttpOnly: true, SameSite: http.SameSiteLaxMode})
	http.Redirect(w, r, md.oauth(p.cfg).AuthCodeURL(
		state,
		oauth2.S256ChallengeOption(verifier),
		oauth2.SetAuthURLParam("nonce", loginNonce(verifier)),
	), http.StatusFound)
}

// authorize starts an OAuth2 Authorization Code + PKCE (S256) flow for native
// clients by delegating authentication to the configured OIDC IdP and reusing
// the existing /auth/callback endpoint.
func (p *Provider) authorize(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	req, err := pkce.ParseAuthRequest(r.URL.Query())
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	md, err := p.issuer.metadata(r.Context())
	if err != nil {
		unavailable(w)
		return
	}
	state := pkce.ReqKey(oauth2.GenerateVerifier())
	verifier := oauth2.GenerateVerifier()
	now := p.clock.Now()
	st, err := pkce.EncodeReq(verifier, pkce.ReqPayload{
		ClientID:      req.ClientID,
		RedirectURI:   req.RedirectURI,
		CodeChallenge: req.CodeChallenge,
		ClientState:   req.State,
	}, now.Add(StateTTL))
	if err != nil {
		p.log.WarnContext(r.Context(), "oidc: encode pkce login state", "err", err)
		unavailable(w)
		return
	}
	if err := p.states.Put(r.Context(), state, st, now); err != nil {
		p.log.WarnContext(r.Context(), "oidc: store pkce login state", "err", err)
		unavailable(w)
		return
	}
	p.setCookie(w, &http.Cookie{Name: stateCookie(state), Value: state, Path: "/", MaxAge: int(StateTTL / time.Second),
		HttpOnly: true, SameSite: http.SameSiteLaxMode})
	http.Redirect(w, r, md.oauth(p.cfg).AuthCodeURL(
		state,
		oauth2.S256ChallengeOption(verifier),
		oauth2.SetAuthURLParam("nonce", loginNonce(verifier)),
	), http.StatusFound)
}

func (p *Provider) token(w http.ResponseWriter, r *http.Request) {
	pkce.ServeToken(w, r, pkce.TokenConfig{
		States:   p.states,
		Sessions: p.sessions,
		Clock:    p.clock,
		Issuer:   p.cfg.Issuer,
		Log:      p.log,
	})
}

// returnTo picks where login lands: the requested page when it is on the
// frontend's origin, so a deep link survives the login, and the frontend
// otherwise, so login cannot be used to redirect anywhere else.
func (p *Provider) returnTo(raw string) string {
	front, err := url.Parse(p.cfg.FrontendURL)
	if raw == "" || err != nil || front.Host == "" {
		return p.cfg.FrontendURL
	}
	ref, err := url.Parse(raw)
	if err != nil {
		return p.cfg.FrontendURL
	}
	// A path is taken relative to the frontend; "//host/x" names another host.
	u := front.ResolveReference(ref)
	if u.Scheme != front.Scheme || u.Host != front.Host || u.User != nil {
		return p.cfg.FrontendURL
	}
	return u.String()
}

// stateCookie is the name of the cookie that binds state to the browser
// that started its login.
func stateCookie(state string) string {
	sum := sha256.Sum256([]byte(state))
	return StateCookiePrefix + hex.EncodeToString(sum[:8])
}

func (p *Provider) setCookie(w http.ResponseWriter, c *http.Cookie) {
	c.Secure = p.cfg.CookieSecure
	http.SetCookie(w, c)
}

// callback ends the code flow. The state must match the cookie its login
// set in this browser, so nobody can sign a victim into another account;
// then it is taken once, the code exchanged with its verifier, the ID
// token verified and userinfo read once, and a deployment session begins.
func (p *Provider) callback(w http.ResponseWriter, r *http.Request) {
	state := r.URL.Query().Get("state")
	if state == "" || pkce.IsCodeKey(state) {
		http.Error(w, "invalid state parameter", http.StatusBadRequest)
		return
	}
	name := stateCookie(state)
	c, err := r.Cookie(name)
	if err != nil || subtle.ConstantTimeCompare([]byte(c.Value), []byte(state)) != 1 {
		http.Error(w, "invalid state parameter", http.StatusBadRequest)
		return
	}
	p.setCookie(w, &http.Cookie{Name: name, Path: "/", MaxAge: -1, HttpOnly: true, SameSite: http.SameSiteLaxMode})
	st, err := p.states.Take(r.Context(), state, p.clock.Now())
	switch {
	case errors.Is(err, identity.ErrRejected):
		http.Error(w, "invalid state parameter", http.StatusBadRequest)
		return
	case err != nil:
		p.log.WarnContext(r.Context(), "oidc: take login state", "err", err)
		unavailable(w)
		return
	}
	var (
		pkceReq   pkce.ReqPayload
		isPKCEReq bool
	)
	if pkce.IsReqKey(state) || pkce.IsState(st) {
		if !pkce.IsReqKey(state) {
			http.Error(w, "invalid state parameter", http.StatusBadRequest)
			return
		}
		pkceReq, isPKCEReq = pkce.DecodeReq(st)
		if !isPKCEReq {
			http.Error(w, "invalid state parameter", http.StatusBadRequest)
			return
		}
	}
	code := r.URL.Query().Get("code")
	if code == "" {
		http.Error(w, "missing authorization code", http.StatusBadRequest)
		return
	}
	md, err := p.issuer.metadata(r.Context())
	if err != nil {
		unavailable(w)
		return
	}
	tok, err := p.exchange(r.Context(), md, code, st.Verifier)
	if err != nil {
		p.log.WarnContext(r.Context(), "oidc: code exchange failed", "err", err)
		http.Error(w, "failed to exchange code", http.StatusInternalServerError)
		return
	}
	rawID, _ := tok.Extra("id_token").(string)
	if rawID == "" {
		http.Error(w, "no id_token in response", http.StatusInternalServerError)
		return
	}
	cl, err := p.verifyWithNonce(r.Context(), rawID, loginNonce(st.Verifier))
	if err != nil {
		if !errors.Is(err, identity.ErrRejected) {
			unavailable(w)
			return
		}
		p.log.WarnContext(r.Context(), "oidc: callback id_token rejected", "err", err)
		http.Error(w, "failed to verify ID token", http.StatusUnauthorized)
		return
	}
	ext := p.external(r.Context(), md, cl, tok.AccessToken)
	if isPKCEReq {
		pkce.IssueCode(w, r, pkce.IssueConfig{
			States:   p.states,
			Clock:    p.clock,
			Log:      p.log,
			Provider: "oidc",
		}, ext, pkceReq)
		return
	}
	now := p.clock.Now()
	if cb, ok, err := decodeDesktopCallback(st.ReturnTo); ok {
		if err != nil {
			p.log.WarnContext(r.Context(), "oidc: decode desktop callback state", "err", err)
			http.Error(w, "invalid state parameter", http.StatusBadRequest)
			return
		}
		p.finishDesktopCallback(w, r, cb, ext, now)
		return
	}
	token, expires, err := p.sessions.Start(r.Context(), ext)
	if err != nil {
		p.log.WarnContext(r.Context(), "oidc: start session", "err", err)
		unavailable(w)
		return
	}
	p.clearLegacy(w)
	maxAge := int(expires.Sub(now) / time.Second)
	http.SetCookie(w, identity.SessionCookie(SessionCookie, token, maxAge, p.cfg.CookieSecure))
	http.Redirect(w, r, st.ReturnTo, http.StatusFound)
}

// logout ends the request's session and clears its cookie (and any the
// old server left). Cross-origin browser POSTs without a bearer token are
// rejected to prevent logout CSRF. The browser is logged out even when the
// store cannot delete the row right now; that only logs.
func (p *Provider) logout(w http.ResponseWriter, r *http.Request) {
	if len(r.Header.Values("Authorization")) == 0 && !identity.SameOrigin(r, p.site) {
		http.Error(w, "cross-origin logout rejected", http.StatusForbidden)
		return
	}
	if tok, err := identity.Credential(r, SessionCookie, p.site); err == nil {
		if err := p.sessions.End(r.Context(), tok); err != nil {
			p.log.WarnContext(r.Context(), "oidc: end session", "err", err)
		}
	}
	http.SetCookie(w, identity.SessionCookie(SessionCookie, "", -1, p.cfg.CookieSecure))
	p.clearLegacy(w)
	writeJSON(w, http.StatusOK, map[string]string{"message": "logged out"})
}

// clearLegacy deletes the old server's token cookies.
func (p *Provider) clearLegacy(w http.ResponseWriter) {
	for _, name := range legacyCookies {
		p.setCookie(w, &http.Cookie{Name: name, Path: "/", MaxAge: -1, HttpOnly: true, SameSite: http.SameSiteLaxMode})
	}
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	httpkit.WriteJSON(w, code, v)
}
