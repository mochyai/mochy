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
// throttling per account, replenishing one attempt every failureRefill, with
// at most maxLimiterAccounts tracked in memory.
const (
	failureBurst       = 10
	globalFailureBurst = 30
	failureRefill      = 6 * time.Second
	maxLimiterAccounts = 1024
)

// MinPasswordLen is the shortest password Check accepts.
const MinPasswordLen = 8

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

// Check reports whether cfg holds a non-blank password meeting MinPasswordLen.
func Check(cfg Config) error {
	pw := cfg.Password.Reveal()
	if strings.TrimSpace(pw) == "" {
		return fmt.Errorf("%w: password is empty", ErrConfig)
	}
	if len(pw) < MinPasswordLen {
		return fmt.Errorf("%w: password must be at least %d characters", ErrConfig, MinPasswordLen)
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

type accountBucket struct {
	tokens   float64
	last     time.Time
	lastSeen time.Time
}

// failureLimiter enforces a two-tier token bucket: a bounded per-account bucket
// prevents one mistyping client from immediately starving another, while a
// global bucket bounds total failed guesses against the single builtin password
// even when an attacker rotates arbitrary usernames.
type failureLimiter struct {
	mu      sync.Mutex
	global  accountBucket
	buckets map[string]*accountBucket
}

func newFailureLimiter(now time.Time) failureLimiter {
	return failureLimiter{
		global:  accountBucket{tokens: globalFailureBurst, last: now, lastSeen: now},
		buckets: map[string]*accountBucket{},
	}
}

func normalizeAccountKey(account string) string {
	k := strings.ToLower(strings.TrimSpace(account))
	if k == "" {
		return Subject
	}
	return k
}

func (b *accountBucket) refill(now time.Time, burst float64) {
	if now.After(b.last) {
		elapsed := now.Sub(b.last)
		b.tokens = min(burst, b.tokens+float64(elapsed)/float64(failureRefill))
		b.last = now
	}
}

func (b *accountBucket) wait(now time.Time, burst float64) time.Duration {
	b.refill(now, burst)
	if b.tokens >= 1 {
		return 0
	}
	need := 1 - b.tokens
	d := time.Duration(need * float64(failureRefill))
	if d < time.Second {
		return time.Second
	}
	return d
}

func (l *failureLimiter) bucketLocked(account string, now time.Time) *accountBucket {
	key := normalizeAccountKey(account)
	if b, ok := l.buckets[key]; ok {
		b.lastSeen = now
		return b
	}
	if len(l.buckets) >= maxLimiterAccounts {
		// Evict any fully replenished idle buckets first; if still at capacity,
		// evict the least-recently-seen entry.
		for k, b := range l.buckets {
			b.refill(now, failureBurst)
			if b.tokens >= failureBurst {
				delete(l.buckets, k)
			}
		}
		if len(l.buckets) >= maxLimiterAccounts {
			var oldestKey string
			var oldestTime time.Time
			for k, b := range l.buckets {
				if oldestKey == "" || b.lastSeen.Before(oldestTime) {
					oldestKey, oldestTime = k, b.lastSeen
				}
			}
			delete(l.buckets, oldestKey)
		}
	}
	b := &accountBucket{tokens: failureBurst, last: now, lastSeen: now}
	l.buckets[key] = b
	return b
}

// retryAfter returns 0 when an attempt for account may proceed, or the positive
// wait duration until both the global and per-account budgets allow an attempt.
func (l *failureLimiter) retryAfter(account string, now time.Time) time.Duration {
	l.mu.Lock()
	defer l.mu.Unlock()
	wait := l.global.wait(now, globalFailureBurst)
	if b, ok := l.buckets[normalizeAccountKey(account)]; ok {
		b.lastSeen = now
		wait = max(wait, b.wait(now, failureBurst))
	}
	return wait
}

// verifyPassword checks both global and per-account rate-limit budgets,
// compares candidate in constant time, and deducts one token from each on
// mismatch under a single lock so concurrent requests cannot exceed burst.
func (p *Provider) verifyPassword(account string, now time.Time, candidate string) (bool, time.Duration) {
	p.limiter.mu.Lock()
	defer p.limiter.mu.Unlock()
	b := p.limiter.bucketLocked(account, now)
	if wait := max(p.limiter.global.wait(now, globalFailureBurst), b.wait(now, failureBurst)); wait > 0 {
		return false, wait
	}
	if p.matchesPassword(candidate) {
		return true, 0
	}
	b.tokens = max(0, b.tokens-1)
	p.limiter.global.tokens = max(0, p.limiter.global.tokens-1)
	return false, 0
}
