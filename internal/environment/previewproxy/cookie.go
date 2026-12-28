package previewproxy

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/mochyai/mochy/internal/kernel"
)

const (
	// CookieNameHTTPS is the host-only Secure cookie used on HTTPS preview origins.
	CookieNameHTTPS = "__Host-mochy_preview"
	// CookieNameHTTP is the host-only cookie used on HTTP *.localhost preview origins.
	CookieNameHTTP = "mochy_preview"
)

// CookieNameForPort returns the host-only cookie name scoped to a dedicated
// preview port. Browsers do not scope cookies by port (RFC 6265 §8.5), so
// distinct cookie names prevent concurrent preview ports on the same host
// from overwriting one another.
func CookieNameForPort(port uint16) string {
	return fmt.Sprintf("mochy_preview_%d", port)
}

var errInvalidCookie = errors.New("previewproxy: invalid preview cookie")

// cookieClaims is the signed JSON payload carried inside the preview cookie.
type cookieClaims struct {
	PreviewID      string `json:"pid"`
	Port           uint16 `json:"port,omitempty"`
	Owner          string `json:"o"`
	SessionID      string `json:"sid,omitempty"`
	SessionExpires int64  `json:"se,omitempty"`
	BootID         string `json:"b,omitempty"`
	Lang           string `json:"l,omitempty"`
	Expires        int64  `json:"exp"`
}

type cookieSigner struct {
	key         []byte
	secure      bool
	localBootID string
}

func (s cookieSigner) name() string {
	if s.secure {
		return CookieNameHTTPS
	}
	return CookieNameHTTP
}

func (s cookieSigner) issue(previewID string, port uint16, owner kernel.OwnerID, sessionID string, sessionExp, grantExp, now time.Time, lang string) (*http.Cookie, error) {
	if len(s.key) == 0 {
		return nil, errors.New("previewproxy: empty signing key")
	}
	exp := grantExp.UTC()
	if !sessionExp.IsZero() && sessionExp.Before(exp) {
		exp = sessionExp.UTC()
	}
	claims := cookieClaims{
		PreviewID: previewID,
		Port:      port,
		Owner:     string(owner),
		SessionID: sessionID,
		BootID:    s.localBootID,
		Lang:      lang,
		Expires:   exp.Unix(),
	}
	if !sessionExp.IsZero() {
		claims.SessionExpires = sessionExp.UTC().Unix()
	}
	raw, err := json.Marshal(claims)
	if err != nil {
		return nil, err
	}
	payload := base64.RawURLEncoding.EncodeToString(raw)
	sig := s.sign(payload)
	maxAge := int(exp.Sub(now).Seconds())
	if maxAge < 1 {
		maxAge = 1
	}
	name := s.name()
	secure := s.secure
	if port > 0 {
		name = CookieNameForPort(port)
		secure = false
	}
	// SameSite=Lax allows the initial cross-site top-level 303 redirect from
	// /_mochy_preview_auth to InitialPath to carry the new preview cookie, while
	// checkOrigin enforces strict Sec-Fetch-Site and Origin isolation against
	// cross-site and same-site sibling preview requests.
	return &http.Cookie{
		Name:     name,
		Value:    payload + "." + sig,
		Path:     "/",
		Domain:   "", // strictly host-only
		MaxAge:   maxAge,
		HttpOnly: true,
		Secure:   secure,
		SameSite: http.SameSiteLaxMode,
	}, nil
}

func (s cookieSigner) verify(r *http.Request, hostPreviewID string, now time.Time) (cookieClaims, error) {
	c, err := r.Cookie(s.name())
	if err != nil || c == nil {
		return cookieClaims{}, errInvalidCookie
	}
	claims, err := s.parseAndVerify(c.Value, now)
	if err != nil || claims.Port != 0 || claims.PreviewID != hostPreviewID {
		return cookieClaims{}, errInvalidCookie
	}
	return claims, nil
}

func (s cookieSigner) verifyPort(r *http.Request, boundPort uint16, now time.Time) (cookieClaims, error) {
	if boundPort == 0 {
		return cookieClaims{}, errInvalidCookie
	}
	c, err := r.Cookie(CookieNameForPort(boundPort))
	if err != nil || c == nil {
		return cookieClaims{}, errInvalidCookie
	}
	claims, err := s.parseAndVerify(c.Value, now)
	if err != nil || claims.Port != boundPort {
		return cookieClaims{}, errInvalidCookie
	}
	return claims, nil
}

func (s cookieSigner) parseAndVerify(rawValue string, now time.Time) (cookieClaims, error) {
	if len(s.key) == 0 {
		return cookieClaims{}, errInvalidCookie
	}
	payload, sig, ok := strings.Cut(rawValue, ".")
	if !ok || payload == "" || sig == "" {
		return cookieClaims{}, errInvalidCookie
	}
	wantSig := s.sign(payload)
	if !hmac.Equal([]byte(sig), []byte(wantSig)) {
		return cookieClaims{}, errInvalidCookie
	}
	raw, err := base64.RawURLEncoding.DecodeString(payload)
	if err != nil {
		return cookieClaims{}, errInvalidCookie
	}
	var claims cookieClaims
	if err := json.Unmarshal(raw, &claims); err != nil {
		return cookieClaims{}, errInvalidCookie
	}
	if !validLabel(claims.PreviewID) || claims.Owner == "" {
		return cookieClaims{}, errInvalidCookie
	}
	// On local identity, bind cookie strictly to this process's random BootID so
	// restarts invalidate earlier local preview cookies even with fixed WithToken.
	if s.localBootID != "" && claims.BootID != s.localBootID {
		return cookieClaims{}, errInvalidCookie
	}
	nowUnix := now.UTC().Unix()
	if claims.Expires <= nowUnix {
		return cookieClaims{}, errInvalidCookie
	}
	if claims.SessionExpires > 0 && claims.SessionExpires <= nowUnix {
		return cookieClaims{}, errInvalidCookie
	}
	return claims, nil
}

func (s cookieSigner) sign(payload string) string {
	mac := hmac.New(sha256.New, s.key)
	_, _ = mac.Write([]byte(payload)) // hash.Hash.Write never fails
	return base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}
