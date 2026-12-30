// Package previewproxy serves user-accessible web previews on strictly
// isolated origins (distinct eTLD+1 in cloud deployments, non-overlapping
// subdomain or dedicated port in single-server deployments, and
// <id>.localhost:<port> on loopback Single/Desktop), blocking Service Workers,
// CSWSH/CSRF, and credential/cookie leakage.
package previewproxy

import (
	"errors"
	"fmt"
	"net"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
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
type OriginMode uint8

const (
	// OriginDisabled keeps previews fail-closed.
	OriginDisabled OriginMode = iota
	// OriginDomain serves previews on <id>.<PreviewDomain>.
	OriginDomain
	// OriginDedicatedPort serves previews on http://<host>:<PreviewPort>.
	OriginDedicatedPort
	// OriginLoopback serves previews on http://<id>.localhost:<ListenPort>.
	OriginLoopback
)

var (
	// ErrInvalidPreviewDomain reports a malformed preview domain configuration.
	ErrInvalidPreviewDomain = errors.New("previewproxy: invalid preview domain")
	// ErrSameOriginPreviewDomain reports that the configured preview domain
	// overlaps the main site or violates the required domain separation boundary.
	ErrSameOriginPreviewDomain = errors.New("previewproxy: preview domain overlaps or shares registrable domain with main site")
)

// OriginConfig describes how preview origins are formed and matched.
type OriginConfig struct {
	// Mode selects the active origin isolation mode. When zero and
	// PreviewDomain is non-empty, OriginDomain is inferred.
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
	// PreviewPort is the TCP port used in OriginDedicatedPort mode.
	PreviewPort uint16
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
	port          atomic.Uint32
	https         bool
}

// NewOriginResolver validates cfg and returns an OriginResolver.
func NewOriginResolver(cfg OriginConfig) (*OriginResolver, error) {
	dom := strings.ToLower(strings.TrimSpace(cfg.PreviewDomain))
	mode := cfg.Mode
	if mode == OriginDisabled && dom != "" {
		mode = OriginDomain
	}
	switch mode {
	case OriginDisabled:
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
			mode:      OriginDedicatedPort,
			fixedHost: firstNonLoopbackSiteHost(cfg.SiteURLs),
		}
		if cfg.PreviewPort > 0 {
			r.port.Store(uint32(cfg.PreviewPort))
		}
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
		return nil, fmt.Errorf("%w: unknown preview origin mode %d", ErrInvalidPreviewDomain, mode)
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

// SetPreviewPort updates the bound HTTP port used for OriginDedicatedPort
// origins when bound with port :0.
func (r *OriginResolver) SetPreviewPort(port uint16) {
	if r == nil || r.mode != OriginDedicatedPort || port == 0 {
		return
	}
	r.port.Store(uint32(port))
}

// IsDedicatedPort reports whether previews are served on a dedicated listener port.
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
	case OriginDedicatedPort, OriginLoopback:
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
		port := strconv.FormatUint(uint64(r.port.Load()), 10)
		host := r.fixedHost
		if host == "" {
			host = normalizeRequestHost(requestHost)
			if host == "" {
				host = "localhost"
			}
		}
		return "http://" + net.JoinHostPort(host, port), nil
	case OriginLoopback:
		return fmt.Sprintf("http://%s.localhost:%d", previewID, r.port.Load()), nil
	default:
		return "", app.ErrPreviewsDisabled
	}
}

// AuthURL validates availability and constructs the preview auth exchange URL
// for previewID and ticket. When ticket is empty, it validates availability and
// returns the preview origin URL.
func (r *OriginResolver) AuthURL(previewID, ticket, requestHost string) (string, error) {
	origin, err := r.OriginForRequest(previewID, requestHost)
	if err != nil {
		return "", err
	}
	if ticket == "" {
		return origin, nil
	}
	if r.mode == OriginDedicatedPort {
		return origin + AuthPath + "?preview=" + previewID + "&ticket=" + ticket, nil
	}
	return origin + AuthPath + "?ticket=" + ticket, nil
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

// ExpectedDedicatedOrigin validates hostHeader on the dedicated plain-HTTP
// preview listener and returns its canonical Origin. Requests whose Host port
// does not match the active dedicated preview port are rejected.
func (r *OriginResolver) ExpectedDedicatedOrigin(hostHeader string) (string, bool) {
	if !r.Enabled() || r.mode != OriginDedicatedPort {
		return "", false
	}
	raw := strings.ToLower(strings.TrimSpace(hostHeader))
	host, portStr, err := net.SplitHostPort(raw)
	if err != nil || host == "" || normalizeRequestHost(host) == "" {
		return "", false
	}
	port, err := strconv.ParseUint(portStr, 10, 16)
	if err != nil || uint32(port) != r.port.Load() {
		return "", false
	}
	return "http://" + net.JoinHostPort(host, portStr), true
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
