// Package previewproxy serves user-accessible web previews on strictly
// isolated origins (distinct eTLD+1 in cloud deployments, non-overlapping
// subdomain or per-preview dedicated port in single-server deployments, and
// <id>.localhost:<port> on loopback Single/Desktop), blocking Service Workers,
// CSWSH/CSRF, and credential/cookie leakage.
package previewproxy

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"

	"golang.org/x/net/publicsuffix"

	"github.com/mochyai/mochy/internal/environment/app"
)

const (
	// ModeDisabled indicates no isolated preview origin is available.
	ModeDisabled = "disabled"
	// ModeIsolatedProxy indicates previews run on an isolated origin proxy.
	ModeIsolatedProxy = "isolated_proxy"

	// AuthPath is the reserved platform route that exchanges a single-use
	// preview ticket for a host-only preview cookie.
	AuthPath = "/_mochy_preview_auth"
)

// OriginMode selects the mutually exclusive preview origin isolation strategy.
// Its string values mirror host/domain.PreviewOriginKind.
type OriginMode string

const (
	// OriginDisabled keeps previews fail-closed.
	OriginDisabled OriginMode = "disabled"
	// OriginDomain serves previews on <id>.<PreviewDomain>.
	OriginDomain OriginMode = "domain"
	// OriginDedicatedPort serves each active preview on its own dedicated HTTP port.
	OriginDedicatedPort OriginMode = "dedicated_port"
	// OriginLoopback serves previews on http://<id>.localhost:<ListenPort>.
	OriginLoopback OriginMode = "loopback"
)

var (
	// ErrInvalidPreviewDomain reports a malformed preview domain or mode configuration.
	ErrInvalidPreviewDomain = errors.New("previewproxy: invalid preview domain")
	// ErrSameOriginPreviewDomain reports that the configured preview domain
	// overlaps the main site or violates the required domain separation boundary.
	ErrSameOriginPreviewDomain = errors.New("previewproxy: preview domain overlaps or shares registrable domain with main site")
)

// OriginConfig describes how preview origins are formed and matched.
type OriginConfig struct {
	// Mode selects the active origin isolation mode explicitly.
	Mode OriginMode
	// PreviewDomain is the wildcard preview domain (e.g. "mochyai.app" or
	// "preview.example.com") used in OriginDomain mode (<id>.<PreviewDomain>).
	PreviewDomain string
	// AllowSameRegistrableDomain permits PreviewDomain to share the registrable
	// domain (eTLD+1) with SiteURLs (for self-hosted single-server deployments)
	// while still rejecting exact or overlapping host namespaces.
	AllowSameRegistrableDomain bool
	// SiteURLs are the main site URLs checked against PreviewDomain and used
	// for fixed external host resolution in OriginDedicatedPort mode.
	SiteURLs []string
	// PreviewPorts are the dedicated TCP ports available in OriginDedicatedPort mode.
	PreviewPorts []uint16
	// GrantActive checks whether a port holder's grant is still active so expired
	// grants can be evicted when all configured dedicated preview ports are full.
	GrantActive func(ctx context.Context, previewID string) bool
	// ListenPort is the HTTP port used in OriginLoopback (<id>.localhost:<port>) mode.
	ListenPort uint16
	// InsecureHosted uses http:// instead of https:// for OriginDomain (tests only).
	InsecureHosted bool
}

// OriginResolver validates and constructs isolated preview origins and parses
// incoming Host headers.
type OriginResolver struct {
	mode          OriginMode
	previewDomain string // lowercase without leading/trailing dot; non-empty only in OriginDomain
	fixedHost     string // optional non-loopback host from SiteURLs in OriginDedicatedPort
	grantActive   func(ctx context.Context, previewID string) bool
	port          atomic.Uint32 // ListenPort in OriginLoopback
	https         bool

	mu            sync.Mutex
	ports         []uint16
	portByPreview map[string]uint16
	previewByPort map[uint16]string
}

// NewOriginResolver validates cfg and returns an OriginResolver.
func NewOriginResolver(cfg OriginConfig) (*OriginResolver, error) {
	dom := strings.ToLower(strings.TrimSpace(cfg.PreviewDomain))
	switch cfg.Mode {
	case "", OriginDisabled:
		if dom != "" || len(cfg.PreviewPorts) > 0 {
			return nil, fmt.Errorf("%w: preview config requires an explicit active mode", ErrInvalidPreviewDomain)
		}
		return &OriginResolver{mode: OriginDisabled}, nil
	case OriginDomain:
		if err := validateDomainSeparation(dom, cfg.AllowSameRegistrableDomain, cfg.SiteURLs...); err != nil {
			return nil, err
		}
		return &OriginResolver{
			mode:          OriginDomain,
			previewDomain: dom,
			https:         !cfg.InsecureHosted,
		}, nil
	case OriginDedicatedPort:
		if dom != "" {
			return nil, fmt.Errorf("%w: preview domain and dedicated port are mutually exclusive", ErrInvalidPreviewDomain)
		}
		r := &OriginResolver{
			mode:          OriginDedicatedPort,
			fixedHost:     firstNonLoopbackSiteHost(cfg.SiteURLs),
			grantActive:   cfg.GrantActive,
			portByPreview: make(map[string]uint16),
			previewByPort: make(map[uint16]string),
		}
		r.SetPreviewPorts(cfg.PreviewPorts)
		return r, nil
	case OriginLoopback:
		if dom != "" {
			return nil, fmt.Errorf("%w: preview domain and loopback mode are mutually exclusive", ErrInvalidPreviewDomain)
		}
		r := &OriginResolver{mode: OriginLoopback}
		if cfg.ListenPort > 0 {
			r.port.Store(uint32(cfg.ListenPort))
		}
		return r, nil
	default:
		return nil, fmt.Errorf("%w: unknown preview origin mode %q", ErrInvalidPreviewDomain, cfg.Mode)
	}
}

// SetListenPort updates the bound HTTP port used for OriginLoopback
// (<id>.localhost:<port>) origins when bound with port :0.
func (r *OriginResolver) SetListenPort(port uint16) {
	if r == nil || r.mode != OriginLoopback || port == 0 {
		return
	}
	r.port.Store(uint32(port))
}

// IsDedicatedPort reports whether previews are served on dedicated listener ports.
func (r *OriginResolver) IsDedicatedPort() bool {
	return r != nil && r.mode == OriginDedicatedPort
}

// Mode returns ModeIsolatedProxy or ModeDisabled.
func (r *OriginResolver) Mode() string {
	if r.Enabled() {
		return ModeIsolatedProxy
	}
	return ModeDisabled
}

// Enabled reports whether previews are enabled.
func (r *OriginResolver) Enabled() bool {
	if r == nil {
		return false
	}
	switch r.mode {
	case OriginDomain:
		return r.previewDomain != ""
	case OriginDedicatedPort:
		return r.hasPorts()
	case OriginLoopback:
		return r.port.Load() > 0
	default:
		return false
	}
}

// SecureCookie reports whether preview cookies must use __Host- + Secure.
func (r *OriginResolver) SecureCookie() bool { return r.https }

// OriginForRequest resolves the preview origin URL for previewID, using
// requestHost in OriginDedicatedPort mode when no non-loopback SiteURL is set.
func (r *OriginResolver) OriginForRequest(previewID, requestHost string) (string, error) {
	if !r.Enabled() {
		return "", app.ErrPreviewsDisabled
	}
	if !validLabel(previewID) {
		return "", fmt.Errorf("%w: invalid preview id %q", ErrInvalidPreviewDomain, previewID)
	}
	switch r.mode {
	case OriginDomain:
		scheme := "https"
		if !r.https {
			scheme = "http"
		}
		return fmt.Sprintf("%s://%s.%s", scheme, previewID, r.previewDomain), nil
	case OriginDedicatedPort:
		p := r.portForDisplay(previewID)
		if p == 0 {
			return "", app.ErrPreviewsDisabled
		}
		return formatDedicatedHTTPOrigin(r.dedicatedHost(requestHost), p), nil
	case OriginLoopback:
		return fmt.Sprintf("http://%s.localhost:%d", previewID, r.port.Load()), nil
	default:
		return "", app.ErrPreviewsDisabled
	}
}

// AuthURL validates availability and constructs the preview auth exchange URL
// for previewID and ticket. When ticket is empty, it validates availability
// without claiming a dedicated port and returns the preview origin URL.
func (r *OriginResolver) AuthURL(ctx context.Context, previewID, ticket, requestHost string) (string, error) {
	if ticket == "" || r == nil || r.mode != OriginDedicatedPort {
		origin, err := r.OriginForRequest(previewID, requestHost)
		if err != nil {
			return "", err
		}
		if ticket == "" {
			return origin, nil
		}
		return origin + AuthPath + "?ticket=" + ticket, nil
	}
	if !r.Enabled() {
		return "", app.ErrPreviewsDisabled
	}
	if !validLabel(previewID) {
		return "", fmt.Errorf("%w: invalid preview id %q", ErrInvalidPreviewDomain, previewID)
	}
	port, err := r.allocateDedicatedPort(ctx, previewID)
	if err != nil {
		return "", err
	}
	return formatDedicatedHTTPOrigin(r.dedicatedHost(requestHost), port) + AuthPath + "?ticket=" + ticket, nil
}

// ParseHost classifies an incoming HTTP Host header on the main listener:
//   - isPreviewHost: true whenever the host belongs to the preview namespace
//     (so unknown subdomains return 404 on previewproxy and NEVER fall back to
//     the main app). In OriginDedicatedPort mode ParseHost always returns false
//     so the main listener never serves previews.
//   - previewID: the single DNS label before the preview suffix when valid,
//     else "".
func (r *OriginResolver) ParseHost(hostHeader string) (previewID string, isPreviewHost bool) {
	if !r.Enabled() {
		return "", false
	}
	host := strings.TrimSuffix(stripPort(strings.ToLower(strings.TrimSpace(hostHeader))), ".")
	if host == "" {
		return "", false
	}
	switch r.mode {
	case OriginDomain:
		if host == r.previewDomain {
			return "", true
		}
		suffix := "." + r.previewDomain
		if !strings.HasSuffix(host, suffix) {
			return "", false
		}
		sub := strings.TrimSuffix(host, suffix)
		if validLabel(sub) {
			return sub, true
		}
		return "", true
	case OriginLoopback:
		// Loopback mode: <preview_id>.localhost (never bare "localhost" which is the main app).
		const localSuffix = ".localhost"
		if !strings.HasSuffix(host, localSuffix) {
			return "", false
		}
		sub := strings.TrimSuffix(host, localSuffix)
		if validLabel(sub) {
			return sub, true
		}
		return "", true
	default:
		return "", false
	}
}

// ExpectedOrigin returns the canonical Origin header value expected for
// requests targeting hostHeader in domain or loopback mode.
func (r *OriginResolver) ExpectedOrigin(hostHeader string) string {
	scheme := "http"
	if r.https {
		scheme = "https"
	}
	return scheme + "://" + strings.ToLower(strings.TrimSpace(hostHeader))
}

// validateDomainSeparation verifies previewDomain against siteURLs.
// When allowSameRegistrable is false (cloud), previewDomain must have a
// strictly different eTLD+1 from every siteURL. When allowSameRegistrable is
// true (self-hosted single), same-eTLD+1 non-overlapping subdomains are
// permitted while exact matches and wildcard namespaces covering siteHost are
// still rejected.
func validateDomainSeparation(previewDomain string, allowSameRegistrable bool, siteURLs ...string) error {
	dom := strings.ToLower(strings.TrimSpace(previewDomain))
	if dom == "" || strings.Contains(dom, "://") || strings.ContainsAny(dom, "/:\\ \t\r\n") ||
		strings.HasPrefix(dom, ".") || strings.HasSuffix(dom, ".") {
		return fmt.Errorf("%w: %q", ErrInvalidPreviewDomain, previewDomain)
	}
	if _, err := netip.ParseAddr(dom); err == nil {
		return fmt.Errorf("%w: IP literals are not allowed (%q)", ErrInvalidPreviewDomain, previewDomain)
	}
	if dom == "localhost" || strings.HasSuffix(dom, ".localhost") {
		return fmt.Errorf("%w: localhost is reserved for loopback mode", ErrInvalidPreviewDomain)
	}
	previewETLD, err := publicsuffix.EffectiveTLDPlusOne(dom)
	if err != nil {
		return fmt.Errorf("%w: %q: %w", ErrInvalidPreviewDomain, previewDomain, err)
	}

	for _, raw := range siteURLs {
		raw = strings.TrimSpace(raw)
		if raw == "" {
			continue
		}
		siteHost := extractHost(raw)
		if siteHost == "" {
			continue
		}
		if _, err := netip.ParseAddr(siteHost); err == nil {
			continue
		}
		if siteHost == dom || strings.HasSuffix(siteHost, "."+dom) {
			return fmt.Errorf("%w: preview domain %q must not match or cover main site %q", ErrSameOriginPreviewDomain, dom, siteHost)
		}
		if allowSameRegistrable {
			continue
		}
		if strings.HasSuffix(dom, "."+siteHost) {
			return fmt.Errorf("%w: preview %q overlaps site %q", ErrSameOriginPreviewDomain, dom, siteHost)
		}
		siteETLD, err := publicsuffix.EffectiveTLDPlusOne(siteHost)
		if err != nil {
			continue
		}
		if strings.EqualFold(previewETLD, siteETLD) {
			return fmt.Errorf("%w: preview %q and site %q share eTLD+1 %q", ErrSameOriginPreviewDomain, dom, siteHost, previewETLD)
		}
	}
	return nil
}

func firstNonLoopbackSiteHost(siteURLs []string) string {
	for _, raw := range siteURLs {
		raw = strings.TrimSpace(raw)
		if raw == "" {
			continue
		}
		h := extractHost(raw)
		if h == "" || isLoopbackHost(h) {
			continue
		}
		return h
	}
	return ""
}

func normalizeRequestHost(raw string) string {
	h := strings.ToLower(strings.TrimSpace(stripPort(raw)))
	if strings.HasPrefix(h, "[") && strings.HasSuffix(h, "]") {
		h = h[1 : len(h)-1]
	}
	if h == "" || strings.ContainsAny(h, "/\\@ \t\r\n") {
		return ""
	}
	if ip, err := netip.ParseAddr(h); err == nil {
		return ip.Unmap().String()
	}
	h = strings.TrimSuffix(h, ".")
	if h == "" || strings.HasPrefix(h, ".") || strings.Contains(h, "..") {
		return ""
	}
	for _, label := range strings.Split(h, ".") {
		if !validLabel(label) {
			return ""
		}
	}
	return h
}

func isLoopbackHost(host string) bool {
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip, err := netip.ParseAddr(host)
	return err == nil && ip.Unmap().IsLoopback()
}

func extractHost(rawURL string) string {
	s := rawURL
	if !strings.Contains(s, "://") {
		s = "https://" + s
	}
	u, err := url.Parse(s)
	if err != nil {
		return ""
	}
	return strings.ToLower(stripPort(u.Host))
}

func stripPort(host string) string {
	if h, _, err := net.SplitHostPort(host); err == nil {
		return h
	}
	return host
}

func validLabel(s string) bool {
	if len(s) == 0 || len(s) > 63 {
		return false
	}
	for i := range len(s) {
		c := s[i]
		if !((c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || (c == '-' && i > 0 && i < len(s)-1)) {
			return false
		}
	}
	return true
}
