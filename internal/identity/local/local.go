// Package local is the desktop and single-user identity provider. A
// request is accepted only from a loopback source, with Host localhost,
// 127.0.0.1 or ::1, carrying this launch's token as a bearer or, for a page host
// serves, in the cookie Grant set (decision M40). The token lives in memory
// only, so a restart invalidates every earlier one, unless the operator
// supplies one token to every process of a deployment (WithToken,
// decision D-id-38); rotating that token is then the operator's job. With
// RequireTickets, a page gets the cookie only through a single-use ticket.
package local

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"os/user"
	"strings"

	"github.com/mochyai/mochy/internal/identity"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/kernel/wallclock"
)

// ID is the provider id host reports in /capabilities.
const ID = "local"

// Issuer and Subject name desktop's only subject; builtin reports the same
// pair, so switching to it keeps the Owner.
const (
	Issuer  = "single"
	Subject = "owner"
)

// Provider authenticates desktop requests. It is safe for concurrent use.
type Provider struct {
	token  kernel.Secret
	digest [sha256.Size]byte
	bootID string
	ext    identity.External
	clk    kernel.Clock
	ticketState
}

// MinTokenLen is the shortest token WithToken accepts: rand.Text's 26
// base32 characters carry 130 bits.
const MinTokenLen = 26

// ErrWeakToken: a token given to WithToken is shorter than MinTokenLen.
var ErrWeakToken = errors.New("local: launch token too short")

// New generates this launch's token. The display name hint is the OS user
// name, left empty when it cannot be read.
func New() *Provider {
	return newProvider(rand.Text())
}

// WithToken uses tok, which the operator gives every process of one
// deployment, so a page granted by one process is accepted by the others.
func WithToken(tok string) (*Provider, error) {
	if len(tok) < MinTokenLen {
		return nil, fmt.Errorf("%w: %d characters, want at least %d", ErrWeakToken, len(tok), MinTokenLen)
	}
	return newProvider(tok), nil
}

func newProvider(tok string) *Provider {
	ext := identity.External{Issuer: Issuer, Subject: Subject}
	if u, err := user.Current(); err == nil {
		ext.Profile.DisplayName = u.Username
	}
	return &Provider{
		token:  kernel.NewSecret(tok),
		digest: sha256.Sum256([]byte(tok)),
		bootID: rand.Text(),
		ext:    ext,
		clk:    wallclock.Clock{},
	}
}

// WithClock replaces the clock used for ticket expiration.
func (p *Provider) WithClock(clk kernel.Clock) *Provider {
	if clk != nil {
		p.clk = clk
	}
	return p
}

// BootID returns a per-process crypto-random identifier generated on startup
// independently of WithToken so local preview cookies invalidate across restarts.
func (p *Provider) BootID() string { return p.bootID }

// LaunchToken is the token host hands to the desktop shell (through
// BootInput) for the webview to send as a bearer.
func (p *Provider) LaunchToken() kernel.Secret { return p.token }

// External is the fixed identity every accepted request maps to; host
// resolves it at desktop start.
func (p *Provider) External() identity.External { return p.ext }

// ID returns "local".
func (p *Provider) ID() string { return ID }

// Routes is nil: there is no interactive login.
func (p *Provider) Routes() http.Handler { return nil }

// Authenticate reads RemoteAddr, Host and the Authorization header; without
// that header it reads the launch cookie on a same-origin request
// (identity.Credential).
func (p *Provider) Authenticate(ctx context.Context, r *http.Request) (identity.External, error) {
	if err := ctx.Err(); err != nil {
		return identity.External{}, fmt.Errorf("%w: %w", identity.ErrUndetermined, err)
	}
	if !loopbackSource(r.RemoteAddr) {
		return identity.External{}, fmt.Errorf("%w: non-loopback source", identity.ErrRejected)
	}
	if !allowedHost(r.Host) {
		return identity.External{}, fmt.Errorf("%w: host not allowed", identity.ErrRejected)
	}
	tok, err := identity.Credential(r, CookieName, "")
	if err != nil {
		return identity.External{}, err
	}
	if !p.matches(tok) {
		return identity.External{}, fmt.Errorf("%w: wrong launch token", identity.ErrRejected)
	}
	return p.ext, nil
}

// matches reports whether tok is this launch's token. Comparing digests
// keeps the comparison constant-time in the token's length too.
func (p *Provider) matches(tok string) bool {
	got := sha256.Sum256([]byte(tok))
	return subtle.ConstantTimeCompare(got[:], p.digest[:]) == 1
}

func loopbackSource(remote string) bool {
	ap, err := netip.ParseAddrPort(remote)
	return err == nil && ap.Addr().Unmap().IsLoopback()
}

func allowedHost(h string) bool {
	if host, _, err := net.SplitHostPort(h); err == nil {
		h = host
	} else if strings.HasPrefix(h, "[") && strings.HasSuffix(h, "]") {
		h = h[1 : len(h)-1]
	}
	return strings.EqualFold(h, "localhost") || h == "127.0.0.1" || h == "::1"
}
