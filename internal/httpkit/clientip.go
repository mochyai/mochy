package httpkit

import (
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"strings"
)

// TrustedProxies is a list of reverse-proxy CIDRs whose forwarded client-IP
// headers (X-Forwarded-For, X-Real-IP, CF-Connecting-IP) are trusted.
// An empty list trusts no proxy headers and always resolves the direct peer.
type TrustedProxies []netip.Prefix

// ParseTrustedProxies parses CIDR entries (such as "10.0.0.0/8" or
// "203.0.113.7/32") into a TrustedProxies list.
func ParseTrustedProxies(raw []string) (TrustedProxies, error) {
	if len(raw) == 0 {
		return nil, nil
	}
	out := make(TrustedProxies, 0, len(raw))
	for _, item := range raw {
		p, err := netip.ParsePrefix(strings.TrimSpace(item))
		if err != nil {
			return nil, fmt.Errorf("invalid trusted proxy entry %q: want a CIDR such as 10.0.0.0/8 or 203.0.113.7/32", item)
		}
		out = append(out, p.Masked())
	}
	return out, nil
}

// Contains reports whether addr falls inside any configured proxy CIDR.
func (p TrustedProxies) Contains(addr netip.Addr) bool {
	if !addr.IsValid() {
		return false
	}
	addr = addr.Unmap()
	for _, prefix := range p {
		if prefix.Contains(addr) {
			return true
		}
	}
	return false
}

// ClientAddr resolves the request's client address. When the direct peer is
// not in p, forwarded headers are ignored and the peer address is returned.
// When the direct peer is in p, X-Forwarded-For is peeled right-to-left until
// the first untrusted hop (falling back to X-Real-IP, CF-Connecting-IP, then
// the peer). Malformed RemoteAddr or trusted forwarded headers return an error.
func (p TrustedProxies) ClientAddr(r *http.Request) (netip.Addr, error) {
	host := r.RemoteAddr
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	peer, err := netip.ParseAddr(strings.TrimSpace(host))
	if err != nil {
		return netip.Addr{}, fmt.Errorf("invalid remote address %q: %w", r.RemoteAddr, err)
	}
	peer = peer.Unmap()
	if !p.Contains(peer) {
		return peer, nil
	}

	if xff := splitForwardedFor(r.Header.Values("X-Forwarded-For")); len(xff) > 0 {
		var leftmost netip.Addr
		for i := len(xff) - 1; i >= 0; i-- {
			raw := strings.TrimSpace(xff[i])
			addr, err := netip.ParseAddr(raw)
			if err != nil {
				return netip.Addr{}, fmt.Errorf("invalid X-Forwarded-For entry %q: %w", raw, err)
			}
			addr = addr.Unmap()
			if !p.Contains(addr) {
				return addr, nil
			}
			leftmost = addr
		}
		return leftmost, nil
	}
	for _, name := range []string{"X-Real-IP", "CF-Connecting-IP"} {
		if raw := strings.TrimSpace(r.Header.Get(name)); raw != "" {
			addr, err := netip.ParseAddr(raw)
			if err != nil {
				return netip.Addr{}, fmt.Errorf("invalid %s %q: %w", name, raw, err)
			}
			return addr.Unmap(), nil
		}
	}
	return peer, nil
}

// ClientIP returns the resolved client IP string, falling back to the direct
// peer host if RemoteAddr or a trusted proxy header cannot be parsed.
func (p TrustedProxies) ClientIP(r *http.Request) string {
	if addr, err := p.ClientAddr(r); err == nil {
		return addr.String()
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

func splitForwardedFor(values []string) []string {
	var parts []string
	for _, v := range values {
		if strings.TrimSpace(v) == "" {
			continue
		}
		parts = append(parts, strings.Split(v, ",")...)
	}
	return parts
}
