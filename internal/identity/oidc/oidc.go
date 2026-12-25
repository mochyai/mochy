// Package oidc is the multi-user identity provider for an OpenID Connect
// IdP (the deployment's Zitadel). The IdP proves who the user is once, at
// login: the server runs the authorization code flow with PKCE S256, its
// one-time state in the store and bound to the browser by a short cookie,
// verifies the ID token, reads userinfo, and starts a deployment session
// (identity.Sessions). From then on a request is checked against the
// session row alone: no token of the IdP is kept or verified.
package oidc

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"time"

	"github.com/mochyai/mochy/internal/identity"
	"github.com/mochyai/mochy/internal/kernel"
)

// ID is the provider id host reports in /capabilities.
const ID = "oidc"

// SessionCookie holds the deployment session's token.
const SessionCookie = "mochy_session"

// StateCookiePrefix names a login's state cookie; the rest of the name is
// a digest of the state, so logins in several tabs do not overwrite one
// another's.
const StateCookiePrefix = "mochy_login_"

// legacyCookies are where the old server kept the IdP's tokens; a login
// and a logout delete them, so no IdP token is left in the browser.
var legacyCookies = []string{"id_token", "access_token", "refresh_token"}

// StateTTL is how long a login state waits for its callback.
const StateTTL = 10 * time.Minute

// DefaultScopes are requested when the config names none. There is no
// offline_access: the deployment keeps no IdP refresh token.
var DefaultScopes = []string{"openid", "profile", "email"}

// ErrConfig: a required setting is missing or malformed.
var ErrConfig = errors.New("oidc: invalid config")

// Config is the old auth section.
type Config struct {
	// Issuer is the IdP's issuer URL (auth.provider).
	Issuer       string
	ClientID     string
	ClientSecret kernel.Secret // empty for a public PKCE client
	// RedirectURL is the callback the IdP sends the browser back to.
	RedirectURL string
	// FrontendURL is where a login lands; return_to must share its origin,
	// and a request from its origin counts as same-origin behind a proxy.
	FrontendURL  string
	Scopes       []string
	CookieSecure bool
}

// Deps are the provider's collaborators.
type Deps struct {
	Sessions identity.Sessions
	States   identity.LoginStates
	Clock    kernel.Clock
	// HTTP calls the IdP; nil is a plain client. The global transport is
	// never replaced.
	HTTP *http.Client
	Log  *slog.Logger
}

// Provider is safe for concurrent use.
type Provider struct {
	cfg         Config
	site        string
	sessions    identity.Sessions
	states      identity.LoginStates
	clock       kernel.Clock
	http        *http.Client
	pictureHTTP *http.Client
	log         *slog.Logger
	issuer      *issuer
}

var _ identity.Provider = (*Provider)(nil)

// Check reports what New would refuse in cfg: a login needs an http(s)
// issuer, a client id and a redirect URL.
func Check(cfg Config) error {
	u, err := url.Parse(cfg.Issuer)
	switch {
	case err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "":
		return fmt.Errorf("%w: issuer %q is not an http(s) URL", ErrConfig, cfg.Issuer)
	case cfg.ClientID == "":
		return fmt.Errorf("%w: client id is empty", ErrConfig)
	case cfg.RedirectURL == "":
		return fmt.Errorf("%w: redirect URL is empty", ErrConfig)
	}
	return nil
}

// New checks cfg and returns the provider; it calls nothing, so a start
// does not wait for the IdP.
func New(cfg Config, d Deps) (*Provider, error) {
	if err := Check(cfg); err != nil {
		return nil, err
	}
	if d.Sessions == nil || d.States == nil || d.Clock == nil {
		return nil, fmt.Errorf("%w: sessions, login states and clock are required", ErrConfig)
	}
	if len(cfg.Scopes) == 0 {
		cfg.Scopes = DefaultScopes
	}
	hc := d.HTTP
	picHC := d.HTTP
	if hc == nil {
		hc = &http.Client{}
		picHC = newPictureHTTPClient(cfg.Issuer)
	}
	log := d.Log
	if log == nil {
		log = slog.Default()
	}
	return &Provider{cfg: cfg, site: identity.SiteOrigin(cfg.FrontendURL), sessions: d.Sessions, states: d.States,
		clock: d.Clock, http: hc, pictureHTTP: picHC, log: log, issuer: &issuer{url: cfg.Issuer, http: hc, log: log}}, nil
}

// ID returns "oidc".
func (p *Provider) ID() string { return ID }

// Authenticate checks the session token of the session cookie (same-origin
// requests only) or of an "Authorization: Bearer" header.
func (p *Provider) Authenticate(ctx context.Context, r *http.Request) (identity.External, error) {
	if err := ctx.Err(); err != nil {
		return identity.External{}, undetermined("authenticate", err)
	}
	tok, err := identity.Credential(r, SessionCookie, p.site)
	if err != nil {
		return identity.External{}, err
	}
	ext, err := p.sessions.Verify(ctx, tok)
	if err != nil {
		return identity.External{}, err
	}
	if ext.Issuer != p.cfg.Issuer {
		return identity.External{}, rejected("session belongs to another provider")
	}
	return ext, nil
}

func undetermined(what string, err error) error {
	return fmt.Errorf("oidc: %s: %w: %w", what, identity.ErrUndetermined, err)
}

func rejected(why string) error { return fmt.Errorf("oidc: %w: %s", identity.ErrRejected, why) }
