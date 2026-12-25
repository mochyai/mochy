package oidc

import (
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"golang.org/x/oauth2"

	"github.com/mochyai/mochy/internal/identity"
)

const (
	desktopStartKeyPrefix       = "desktop-start:"
	desktopCompleteKeyPrefix    = "desktop-complete:"
	desktopCallbackReturnPrefix = "desktop\n"
	desktopCompleteTTL          = time.Minute
	desktopStartMaxBody         = 4 << 10
)

type desktopStartRequest struct {
	LoopbackPort  int    `json:"loopback_port"`
	CodeChallenge string `json:"code_challenge"`
	ReturnTo      string `json:"return_to"`
}

type desktopStartResponse struct {
	AuthorizeURL string `json:"authorize_url"`
}

type desktopStartMeta struct {
	LoopbackPort int    `json:"loopback_port"`
	ReturnTo     string `json:"return_to"`
}

type desktopCallbackMeta struct {
	LoopbackPort  int    `json:"loopback_port"`
	CodeChallenge string `json:"code_challenge"`
	ReturnTo      string `json:"return_to"`
}

type desktopCompletePayload struct {
	Challenge string            `json:"challenge"`
	External  identity.External `json:"external"`
}

func validLoopbackPort(port int) bool { return port >= 1 && port <= 65535 }

func validPKCEChallenge(s string) bool {
	if len(s) < 43 || len(s) > 128 {
		return false
	}
	for i := range len(s) {
		c := s[i]
		if !((c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || c == '-' || c == '_') {
			return false
		}
	}
	return true
}

func encodeDesktopStart(port int, returnTo string) (string, error) {
	b, err := json.Marshal(desktopStartMeta{LoopbackPort: port, ReturnTo: returnTo})
	return string(b), err
}

func decodeDesktopStart(raw string) (desktopStartMeta, error) {
	var m desktopStartMeta
	if err := json.Unmarshal([]byte(raw), &m); err != nil {
		return desktopStartMeta{}, err
	}
	if !validLoopbackPort(m.LoopbackPort) {
		return desktopStartMeta{}, errors.New("invalid loopback port")
	}
	return m, nil
}

func encodeDesktopCallback(port int, challenge, returnTo string) (string, error) {
	b, err := json.Marshal(desktopCallbackMeta{LoopbackPort: port, CodeChallenge: challenge, ReturnTo: returnTo})
	if err != nil {
		return "", err
	}
	return desktopCallbackReturnPrefix + string(b), nil
}

func decodeDesktopCallback(raw string) (desktopCallbackMeta, bool, error) {
	body, ok := strings.CutPrefix(raw, desktopCallbackReturnPrefix)
	if !ok {
		return desktopCallbackMeta{}, false, nil
	}
	var m desktopCallbackMeta
	if err := json.Unmarshal([]byte(body), &m); err != nil {
		return desktopCallbackMeta{}, true, err
	}
	if !validLoopbackPort(m.LoopbackPort) || !validPKCEChallenge(m.CodeChallenge) {
		return desktopCallbackMeta{}, true, errors.New("invalid desktop callback metadata")
	}
	return m, true, nil
}

func (p *Provider) desktopOrigin(r *http.Request) string {
	if u, err := url.Parse(p.cfg.FrontendURL); err == nil && u.Scheme != "" && u.Host != "" {
		return u.Scheme + "://" + u.Host
	}
	scheme := "https"
	if r.TLS == nil {
		scheme = "http"
	}
	if proto := r.Header.Get("X-Forwarded-Proto"); proto == "http" || proto == "https" {
		scheme = proto
	}
	return scheme + "://" + r.Host
}

// desktopStart registers a one-time desktop browser login attempt and returns
// the authorize URL the desktop app opens in the system browser.
func (p *Provider) desktopStart(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, desktopStartMaxBody)
	var req desktopStartRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "invalid request body", http.StatusBadRequest)
		return
	}
	if !validLoopbackPort(req.LoopbackPort) || !validPKCEChallenge(req.CodeChallenge) {
		http.Error(w, "invalid desktop login parameters", http.StatusBadRequest)
		return
	}
	safeReturnTo := p.returnTo(req.ReturnTo)
	meta, err := encodeDesktopStart(req.LoopbackPort, safeReturnTo)
	if err != nil {
		p.log.WarnContext(r.Context(), "oidc: encode desktop start state", "err", err)
		unavailable(w)
		return
	}
	attempt := oauth2.GenerateVerifier()
	now := p.clock.Now()
	st := identity.LoginState{Verifier: req.CodeChallenge, ReturnTo: meta, ExpiresAt: now.Add(StateTTL)}
	if err := p.states.Put(r.Context(), desktopStartKeyPrefix+attempt, st, now); err != nil {
		p.log.WarnContext(r.Context(), "oidc: store desktop start state", "err", err)
		unavailable(w)
		return
	}
	authorizeURL := p.desktopOrigin(r) + "/api/auth/login?desktop_attempt=" + url.QueryEscape(attempt)
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, desktopStartResponse{AuthorizeURL: authorizeURL})
}

// consumeDesktopStart atomically consumes a one-time desktop_attempt and
// returns the encoded callback metadata to attach to the OIDC login state.
func (p *Provider) consumeDesktopStart(w http.ResponseWriter, r *http.Request, attempt string, now time.Time) (string, bool) {
	st, err := p.states.Take(r.Context(), desktopStartKeyPrefix+attempt, now)
	switch {
	case errors.Is(err, identity.ErrRejected):
		http.Error(w, "invalid or expired desktop login attempt", http.StatusBadRequest)
		return "", false
	case err != nil:
		p.log.WarnContext(r.Context(), "oidc: take desktop start state", "err", err)
		unavailable(w)
		return "", false
	}
	meta, err := decodeDesktopStart(st.ReturnTo)
	if err != nil || !validPKCEChallenge(st.Verifier) {
		http.Error(w, "invalid desktop login state", http.StatusBadRequest)
		return "", false
	}
	encoded, err := encodeDesktopCallback(meta.LoopbackPort, st.Verifier, meta.ReturnTo)
	if err != nil {
		p.log.WarnContext(r.Context(), "oidc: encode desktop callback state", "err", err)
		unavailable(w)
		return "", false
	}
	return encoded, true
}

// finishDesktopCallback stores a short-lived one-time handoff containing the
// verified external identity and PKCE challenge (never a session token) and
// redirects the system browser to the desktop loopback callback.
func (p *Provider) finishDesktopCallback(w http.ResponseWriter, r *http.Request, cb desktopCallbackMeta, ext identity.External, now time.Time) {
	raw, err := json.Marshal(desktopCompletePayload{Challenge: cb.CodeChallenge, External: ext})
	if err != nil {
		p.log.WarnContext(r.Context(), "oidc: encode desktop complete state", "err", err)
		unavailable(w)
		return
	}
	handoff := oauth2.GenerateVerifier()
	st := identity.LoginState{Verifier: string(raw), ReturnTo: cb.ReturnTo, ExpiresAt: now.Add(desktopCompleteTTL)}
	if err := p.states.Put(r.Context(), desktopCompleteKeyPrefix+handoff, st, now); err != nil {
		p.log.WarnContext(r.Context(), "oidc: store desktop complete state", "err", err)
		unavailable(w)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
	target := fmt.Sprintf("http://127.0.0.1:%d/callback?handoff=%s", cb.LoopbackPort, url.QueryEscape(handoff))
	http.Redirect(w, r, target, http.StatusFound)
}

// desktopComplete verifies the one-time handoff and PKCE S256 verifier posted
// from the desktop WebView body, mints a fresh desktop session, sets the
// session cookie, and redirects to the saved return_to URL.
func (p *Provider) desktopComplete(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, desktopStartMaxBody)
	if err := r.ParseForm(); err != nil {
		http.Error(w, "invalid request body", http.StatusBadRequest)
		return
	}
	handoff := r.PostFormValue("handoff")
	verifier := r.PostFormValue("verifier")
	if handoff == "" || verifier == "" {
		http.Error(w, "missing handoff parameters", http.StatusBadRequest)
		return
	}
	now := p.clock.Now()
	st, err := p.states.Take(r.Context(), desktopCompleteKeyPrefix+handoff, now)
	switch {
	case errors.Is(err, identity.ErrRejected):
		http.Error(w, "invalid or expired handoff", http.StatusBadRequest)
		return
	case err != nil:
		p.log.WarnContext(r.Context(), "oidc: take desktop complete state", "err", err)
		unavailable(w)
		return
	}
	var payload desktopCompletePayload
	if err := json.Unmarshal([]byte(st.Verifier), &payload); err != nil || !validPKCEChallenge(payload.Challenge) {
		http.Error(w, "invalid handoff state", http.StatusBadRequest)
		return
	}
	computed := oauth2.S256ChallengeFromVerifier(verifier)
	if subtle.ConstantTimeCompare([]byte(computed), []byte(payload.Challenge)) != 1 {
		http.Error(w, "invalid verifier", http.StatusBadRequest)
		return
	}
	token, expires, err := p.sessions.Start(r.Context(), payload.External)
	if err != nil {
		p.log.WarnContext(r.Context(), "oidc: start desktop session", "err", err)
		unavailable(w)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
	p.clearLegacy(w)
	maxAge := int(expires.Sub(p.clock.Now()) / time.Second)
	http.SetCookie(w, identity.SessionCookie(SessionCookie, token, maxAge, p.cfg.CookieSecure))
	http.Redirect(w, r, p.returnTo(st.ReturnTo), http.StatusSeeOther)
}
