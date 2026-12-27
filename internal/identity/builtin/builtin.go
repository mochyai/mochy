// Package builtin is the single-password identity provider for single-server
// deployments configured with MOCHY_PASSWORD. It maps authenticated sessions
// to the single-user subject (single/owner) so switching from local loopback
// keeps the existing OwnerID, and future multi-user builtin identity can adopt
// that owner as the bootstrap admin without migrating data.
package builtin

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/mochyai/mochy/internal/identity"
	"github.com/mochyai/mochy/internal/kernel"
)

// ID is the provider id host reports in /capabilities.
const ID = "builtin"

// SessionCookie holds the deployment session's token, shared with interactive
// browser sessions across restarts.
const SessionCookie = "mochy_session"

// StateTTL is how long a native PKCE authorize request stays valid for login.
const StateTTL = 10 * time.Minute

// Issuer and Subject match identity/local's sole owner so data ownership
// stays continuous when toggling MOCHY_PASSWORD on a single-user deployment;
// DisplayName is the initial profile name filled on first login.
const (
	Issuer      = "single"
	Subject     = "owner"
	DisplayName = "Owner"
)

// Failure rate-limit parameters: up to failureBurst wrong passwords before
// throttling, replenishing one attempt every failureRefill.
const (
	failureBurst  = 10
	failureRefill = 6 * time.Second
)

// ErrConfig: a required setting is missing or blank.
var ErrConfig = errors.New("builtin: invalid config")

// Config configures the builtin password provider.
type Config struct {
	Password     kernel.Secret
	SiteURL      string
	CookieSecure bool
}

// Deps are the provider's collaborators.
type Deps struct {
	Sessions identity.Sessions
	States   identity.LoginStates
	Clock    kernel.Clock
	Log      *slog.Logger
}

// Provider authenticates sessions started with the configured password.
// It is safe for concurrent use.
type Provider struct {
	hmacKey      [32]byte
	passwordMAC  [sha256.Size]byte
	site         string
	cookieSecure bool
	sessions     identity.Sessions
	states       identity.LoginStates
	clock        kernel.Clock
	log          *slog.Logger
	limiter      failureLimiter
}

var _ identity.Provider = (*Provider)(nil)

// Check reports whether cfg holds a non-blank password.
func Check(cfg Config) error {
	if strings.TrimSpace(cfg.Password.Reveal()) == "" {
		return fmt.Errorf("%w: password is empty", ErrConfig)
	}
	return nil
}

// New builds a Provider; Password, Sessions, States, and Clock are required.
func New(cfg Config, d Deps) (*Provider, error) {
	if err := Check(cfg); err != nil {
		return nil, err
	}
	if d.Sessions == nil || d.States == nil || d.Clock == nil {
		return nil, fmt.Errorf("%w: sessions, login states, and clock are required", ErrConfig)
	}
	log := d.Log
	if log == nil {
		log = slog.Default()
	}
	var key [32]byte
	if _, err := rand.Read(key[:]); err != nil {
		return nil, fmt.Errorf("builtin: random key: %w", err)
	}
	return &Provider{
		hmacKey:      key,
		passwordMAC:  macPassword(key, cfg.Password.Reveal()),
		site:         identity.SiteOrigin(cfg.SiteURL),
		cookieSecure: cfg.CookieSecure,
		sessions:     d.Sessions,
		states:       d.States,
		clock:        d.Clock,
		log:          log,
		limiter:      newFailureLimiter(d.Clock.Now()),
	}, nil
}

// ID returns "builtin".
func (p *Provider) ID() string { return ID }

// Authenticate verifies a bearer token or same-origin mochy_session cookie
// against the deployment session store.
func (p *Provider) Authenticate(ctx context.Context, r *http.Request) (identity.External, error) {
	if err := ctx.Err(); err != nil {
		return identity.External{}, fmt.Errorf("%w: %w", identity.ErrUndetermined, err)
	}
	tok, err := identity.Credential(r, SessionCookie, p.site)
	if err != nil {
		return identity.External{}, err
	}
	ext, err := p.sessions.Verify(ctx, tok)
	if err != nil {
		return identity.External{}, err
	}
	if ext.Issuer != Issuer || ext.Subject != Subject {
		return identity.External{}, fmt.Errorf("builtin: %w: session belongs to another provider", identity.ErrRejected)
	}
	return ext, nil
}

func (p *Provider) matchesPassword(candidate string) bool {
	if candidate == "" {
		return false
	}
	got := macPassword(p.hmacKey, candidate)
	return subtle.ConstantTimeCompare(got[:], p.passwordMAC[:]) == 1
}

func (p *Provider) secureCookie(r *http.Request) bool {
	if p.cookieSecure || r.TLS != nil || strings.HasPrefix(strings.ToLower(p.site), "https://") {
		return true
	}
	origin := strings.TrimSpace(r.Header.Get("Origin"))
	return strings.HasPrefix(strings.ToLower(origin), "https://")
}

func macPassword(key [32]byte, password string) [sha256.Size]byte {
	m := hmac.New(sha256.New, key[:])
	_, _ = m.Write([]byte(password)) // hash.Hash.Write never errors
	var sum [sha256.Size]byte
	copy(sum[:], m.Sum(nil))
	return sum
}

// failureLimiter bounds failed password attempts globally in O(1) memory so
// reverse-proxied requests cannot bypass throttling via spoofed X-Forwarded-For.
type failureLimiter struct {
	mu     sync.Mutex
	tokens float64
	last   time.Time
}

func newFailureLimiter(now time.Time) failureLimiter {
	return failureLimiter{tokens: failureBurst, last: now}
}

func (l *failureLimiter) refillLocked(now time.Time) {
	if now.After(l.last) {
		elapsed := now.Sub(l.last)
		l.tokens = min(failureBurst, l.tokens+float64(elapsed)/float64(failureRefill))
		l.last = now
	}
}

func (l *failureLimiter) waitLocked(now time.Time) time.Duration {
	l.refillLocked(now)
	if l.tokens >= 1 {
		return 0
	}
	need := 1 - l.tokens
	d := time.Duration(need * float64(failureRefill))
	if d < time.Second {
		return time.Second
	}
	return d
}

// retryAfter returns 0 when an attempt may proceed, or the positive wait
// duration until one attempt token replenishes.
func (l *failureLimiter) retryAfter(now time.Time) time.Duration {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.waitLocked(now)
}

// verifyPassword checks the rate-limit budget, compares candidate in constant
// time, and deducts one token on mismatch under a single lock so concurrent
// requests cannot exceed failureBurst.
func (p *Provider) verifyPassword(now time.Time, candidate string) (bool, time.Duration) {
	p.limiter.mu.Lock()
	defer p.limiter.mu.Unlock()
	if wait := p.limiter.waitLocked(now); wait > 0 {
		return false, wait
	}
	if p.matchesPassword(candidate) {
		return true, 0
	}
	p.limiter.tokens = max(0, p.limiter.tokens-1)
	return false, 0
}
