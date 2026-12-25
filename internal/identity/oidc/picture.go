package oidc

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"time"
)

const maxPictureRedirects = 10

type allowIssuerOriginKey struct{}

// blockedPicturePrefixes are special-use IP ranges refused for profile picture
// fetches in addition to netip.Addr's loopback, private, link-local, multicast
// and unspecified checks.
var blockedPicturePrefixes = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"),          // "this network" (RFC 1122)
	netip.MustParsePrefix("100.64.0.0/10"),      // CGNAT / shared address space (RFC 6598) and cloud IMDS
	netip.MustParsePrefix("255.255.255.255/32"), // limited broadcast
	netip.MustParsePrefix("fc00::/7"),           // IPv6 ULA (includes AWS IPv6 IMDS fd00:ec2::254)
	netip.MustParsePrefix("fe80::/10"),          // IPv6 link-local
	netip.MustParsePrefix("64:ff9b::/96"),       // NAT64 well-known prefix (RFC 6052)
	netip.MustParsePrefix("64:ff9b:1::/48"),     // NAT64 local-use prefix (RFC 8215)
	netip.MustParsePrefix("2002::/16"),          // 6to4 (RFC 3056)
	netip.MustParsePrefix("2001::/32"),          // Teredo (RFC 4380)
	netip.MustParsePrefix("::/96"),              // deprecated IPv4-compatible IPv6
	netip.MustParsePrefix("::ffff:0:0:0/96"),    // IPv4-translated (RFC 2765)
}

// checkPictureAddr rejects non-public and special-use IP addresses (including
// IPv4-mapped IPv6 forms) so profile picture URLs cannot reach loopback,
// private networks, link-local services, or cloud metadata endpoints.
func checkPictureAddr(addr netip.Addr) error {
	if !addr.IsValid() {
		return errors.New("oidc: picture address is invalid")
	}
	ip := addr.WithZone("").Unmap()
	if ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() ||
		ip.IsLinkLocalMulticast() || ip.IsInterfaceLocalMulticast() ||
		ip.IsMulticast() || ip.IsUnspecified() {
		return fmt.Errorf("oidc: picture address %s is not allowed", ip)
	}
	for _, p := range blockedPicturePrefixes {
		if p.Contains(ip) {
			return fmt.Errorf("oidc: picture address %s is not allowed", ip)
		}
	}
	return nil
}

type pictureGuard struct {
	issuerScheme string
	issuerHost   string
	issuerPort   string
	lookup       func(ctx context.Context, host string) ([]netip.Addr, error)
	dial         func(ctx context.Context, network, addr string) (net.Conn, error)
}

func newPictureGuard(issuerRaw string) *pictureGuard {
	d := &net.Dialer{
		Timeout:   5 * time.Second,
		KeepAlive: 30 * time.Second,
	}
	g := &pictureGuard{
		lookup: func(ctx context.Context, host string) ([]netip.Addr, error) {
			return net.DefaultResolver.LookupNetIP(ctx, "ip", host)
		},
		dial: d.DialContext,
	}
	if u, err := url.Parse(issuerRaw); err == nil && (u.Scheme == "http" || u.Scheme == "https") && u.Hostname() != "" {
		g.issuerScheme = strings.ToLower(u.Scheme)
		g.issuerHost = strings.ToLower(u.Hostname())
		g.issuerPort = defaultPortForScheme(g.issuerScheme, u.Port())
	}
	return g
}

func newPictureHTTPClient(issuerRaw string) *http.Client {
	return newPictureGuard(issuerRaw).client()
}

func (g *pictureGuard) client() *http.Client {
	tr := &http.Transport{
		Proxy:                 nil,
		DialContext:           g.dialContext,
		ForceAttemptHTTP2:     true,
		MaxIdleConns:          16,
		IdleConnTimeout:       30 * time.Second,
		TLSHandshakeTimeout:   5 * time.Second,
		ExpectContinueTimeout: time.Second,
	}
	return &http.Client{
		Transport:     &pictureRoundTripper{guard: g, base: tr},
		CheckRedirect: g.checkRedirect,
	}
}

type pictureRoundTripper struct {
	guard *pictureGuard
	base  http.RoundTripper
}

func (rt *pictureRoundTripper) RoundTrip(req *http.Request) (*http.Response, error) {
	if req.URL == nil || (req.URL.Scheme != "http" && req.URL.Scheme != "https") || req.URL.Hostname() == "" {
		return nil, fmt.Errorf("oidc: picture URL %v is not an http(s) URL", req.URL)
	}
	allowIssuer := rt.guard.isIssuerOrigin(req.URL)
	ctx := context.WithValue(req.Context(), allowIssuerOriginKey{}, allowIssuer)
	return rt.base.RoundTrip(req.WithContext(ctx))
}

func (g *pictureGuard) isIssuerOrigin(u *url.URL) bool {
	if g.issuerHost == "" || u == nil {
		return false
	}
	return strings.EqualFold(u.Scheme, g.issuerScheme) &&
		strings.EqualFold(u.Hostname(), g.issuerHost) &&
		defaultPortForScheme(strings.ToLower(u.Scheme), u.Port()) == g.issuerPort
}

func defaultPortForScheme(scheme, port string) string {
	if port != "" {
		return port
	}
	if scheme == "https" {
		return "443"
	}
	return "80"
}

func (g *pictureGuard) checkRedirect(req *http.Request, via []*http.Request) error {
	if len(via) >= maxPictureRedirects {
		return fmt.Errorf("oidc: picture redirect stopped after %d redirects", maxPictureRedirects)
	}
	if req.URL == nil || (req.URL.Scheme != "http" && req.URL.Scheme != "https") || req.URL.Hostname() == "" {
		return fmt.Errorf("oidc: picture redirect %v is not an http(s) URL", req.URL)
	}
	if g.isIssuerOrigin(req.URL) {
		return nil
	}
	_, err := g.resolveAndCheck(req.Context(), req.URL.Hostname())
	return err
}

func (g *pictureGuard) dialContext(ctx context.Context, network, addr string) (net.Conn, error) {
	if network != "tcp" && network != "tcp4" && network != "tcp6" {
		return nil, &net.OpError{Op: "dial", Net: network, Err: errors.New("oidc: unsupported picture network")}
	}
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, err
	}
	if allow, _ := ctx.Value(allowIssuerOriginKey{}).(bool); allow &&
		g.issuerHost != "" && strings.EqualFold(host, g.issuerHost) && port == g.issuerPort {
		return g.dial(ctx, network, addr)
	}
	addrs, err := g.resolveAndCheck(ctx, host)
	if err != nil {
		return nil, err
	}
	filtered := filterAddrsForNetwork(addrs, network)
	if len(filtered) == 0 {
		return nil, &net.DNSError{Err: "no " + network + " address", Name: host, IsNotFound: true}
	}
	var lastErr error
	for _, ip := range filtered {
		conn, derr := g.dial(ctx, network, net.JoinHostPort(ip.String(), port))
		if derr == nil {
			return conn, nil
		}
		if ctx.Err() != nil {
			return nil, derr
		}
		lastErr = derr
	}
	return nil, lastErr
}

func (g *pictureGuard) resolveAndCheck(ctx context.Context, host string) ([]netip.Addr, error) {
	if ip, err := netip.ParseAddr(host); err == nil {
		if err := checkPictureAddr(ip); err != nil {
			return nil, err
		}
		return []netip.Addr{ip.WithZone("").Unmap()}, nil
	}
	addrs, err := g.lookup(ctx, host)
	if err != nil {
		return nil, err
	}
	if len(addrs) == 0 {
		return nil, &net.DNSError{Err: "no such host", Name: host, IsNotFound: true}
	}
	// Reject the entire dial if any resolved address is blocked (defeats dual-record rebinding).
	out := make([]netip.Addr, 0, len(addrs))
	for _, ip := range addrs {
		if err := checkPictureAddr(ip); err != nil {
			return nil, err
		}
		out = append(out, ip.WithZone("").Unmap())
	}
	return out, nil
}

func filterAddrsForNetwork(addrs []netip.Addr, network string) []netip.Addr {
	if network == "tcp" {
		return addrs
	}
	wantV4 := network == "tcp4"
	out := make([]netip.Addr, 0, len(addrs))
	for _, ip := range addrs {
		if ip.Is4() == wantV4 {
			out = append(out, ip)
		}
	}
	return out
}
