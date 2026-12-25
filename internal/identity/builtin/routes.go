package builtin

import (
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/mochyai/mochy/internal/httpkit"
	"github.com/mochyai/mochy/internal/identity"
)

const (
	maxLoginBodyBytes     = 4096
	retryAfterUnavailable = "5"
)

// Routes serves the public authentication endpoints mounted under /api/auth/
// (with /api stripped): GET /auth/login redirects browsers to the SPA /login
// route, POST /auth/login verifies the password and sets mochy_session, and
// POST /auth/logout revokes the session and clears the cookie.
func (p *Provider) Routes() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /auth/login", p.loginRedirect)
	mux.HandleFunc("POST /auth/login", p.login)
	mux.HandleFunc("POST /auth/logout", p.logout)
	return mux
}

func (p *Provider) loginRedirect(w http.ResponseWriter, r *http.Request) {
	target := "/login"
	if ret := safeRelativeReturnTo(r.URL.Query().Get("return_to"), r.Host, p.site); ret != "" {
		target += "?return_to=" + url.QueryEscape(ret)
	}
	w.Header().Set("Cache-Control", "no-store")
	http.Redirect(w, r, target, http.StatusFound)
}

type loginRequest struct {
	Account  string `json:"account,omitempty"`
	Username string `json:"username,omitempty"`
	Password string `json:"password"`
}

func (r loginRequest) accountKey() string {
	if r.Account != "" {
		return r.Account
	}
	return r.Username
}

func writeRateLimited(w http.ResponseWriter, wait time.Duration) {
	secs := max(1, int((wait+time.Second-1)/time.Second))
	w.Header().Set("Retry-After", strconv.Itoa(secs))
	httpkit.WriteJSON(w, http.StatusTooManyRequests, map[string]string{
		"code":  "RATE_LIMITED",
		"error": "too many failed login attempts, please try again shortly",
	})
}

func (p *Provider) login(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if !identity.SameOrigin(r, p.site) {
		httpkit.WriteJSON(w, http.StatusForbidden, map[string]string{
			"code":  "FORBIDDEN",
			"error": "cross-origin login rejected",
		})
		return
	}
	body := http.MaxBytesReader(w, r.Body, maxLoginBodyBytes)
	defer body.Close()
	var req loginRequest
	dec := json.NewDecoder(body)
	if err := dec.Decode(&req); err != nil {
		httpkit.WriteJSON(w, http.StatusBadRequest, map[string]string{
			"code":  "INVALID_REQUEST",
			"error": "invalid login payload",
		})
		return
	}
	if err := dec.Decode(&struct{}{}); err != io.EOF {
		httpkit.WriteJSON(w, http.StatusBadRequest, map[string]string{
			"code":  "INVALID_REQUEST",
			"error": "unexpected trailing data",
		})
		return
	}

	account := req.accountKey()
	if wait := p.limiter.retryAfter(account, p.clock.Now()); wait > 0 {
		writeRateLimited(w, wait)
		return
	}
	ok, wait := p.verifyPassword(account, p.clock.Now(), req.Password)
	if wait > 0 {
		writeRateLimited(w, wait)
		return
	}
	if !ok {
		httpkit.WriteJSON(w, http.StatusUnauthorized, map[string]string{
			"code":  "UNAUTHORIZED",
			"error": "invalid password",
		})
		return
	}

	token, expires, err := p.sessions.Start(r.Context(), identity.External{
		Issuer:  Issuer,
		Subject: Subject,
		Profile: identity.ProfileClaims{DisplayName: DisplayName},
	})
	if err != nil {
		p.log.WarnContext(r.Context(), "builtin: start session", "err", err)
		w.Header().Set("Retry-After", retryAfterUnavailable)
		httpkit.WriteJSON(w, http.StatusServiceUnavailable, map[string]string{
			"code":  "UNAVAILABLE",
			"error": "authentication unavailable",
		})
		return
	}

	maxAge := max(0, int(expires.Sub(p.clock.Now())/time.Second))
	http.SetCookie(w, identity.SessionCookie(SessionCookie, token, maxAge, p.secureCookie(r)))
	httpkit.WriteJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (p *Provider) logout(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if tok, err := identity.Credential(r, SessionCookie, p.site); err == nil {
		if err := p.sessions.End(r.Context(), tok); err != nil {
			p.log.WarnContext(r.Context(), "builtin: end session", "err", err)
		}
	}
	if len(r.Header.Values("Authorization")) > 0 || identity.SameOrigin(r, p.site) {
		http.SetCookie(w, identity.SessionCookie(SessionCookie, "", -1, p.secureCookie(r)))
	}
	httpkit.WriteJSON(w, http.StatusOK, map[string]string{"message": "logged out"})
}

// safeRelativeReturnTo normalizes raw to a local path+query+fragment starting
// with a single '/' (never '//' or '/\') when it is already relative or targets
// this deployment's host/site; anything else returns "".
func safeRelativeReturnTo(raw, reqHost, siteOrigin string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" || strings.Contains(raw, `\`) {
		return ""
	}
	u, err := url.Parse(raw)
	if err != nil || u.User != nil || strings.Contains(u.Path, `\`) {
		return ""
	}
	if u.Scheme != "" || u.Host != "" {
		sameHost := reqHost != "" && strings.EqualFold(u.Host, reqHost) && (u.Scheme == "http" || u.Scheme == "https")
		sameSite := siteOrigin != "" && strings.EqualFold(u.Scheme+"://"+u.Host, siteOrigin)
		if !sameHost && !sameSite {
			return ""
		}
	}
	path := u.EscapedPath()
	if path == "" {
		path = "/"
	}
	if !strings.HasPrefix(path, "/") || strings.HasPrefix(path, "//") {
		return ""
	}
	out := path
	if u.RawQuery != "" {
		out += "?" + u.RawQuery
	}
	if u.Fragment != "" {
		out += "#" + u.Fragment
	}
	return out
}
