package netguard

import (
	"context"
	"net"
	"net/url"
)

const errNetwork = textError("netguard: only tcp, tcp4 and tcp6 are supported")

// guard holds a Dialer's configuration. lookup and dial are the resolver and
// the raw dialer; tests replace them.
type guard struct {
	policy Policy
	proxy  *proxy // nil dials the checked IP directly
	lookup func(ctx context.Context, host string) ([]net.IPAddr, error)
	dial   func(ctx context.Context, network, addr string) (net.Conn, error)
}

// Dialer returns the dial function host injects into web providers as
// web.DialFunc. It resolves addr, refuses the dial when any resolved IP
// (IPv4-mapped IPv6 included) is refused by p, and otherwise dials the
// checked IPs in order until one connects. With proxy set (http, socks5 or
// socks5h), the target IP is checked first and the proxy is then asked to
// CONNECT to that IP, never to the name. A refusal returns an error whose
// Blocked method reports true. A proxy with another scheme fails every dial.
func Dialer(p Policy, proxy *url.URL) func(ctx context.Context, network, addr string) (net.Conn, error) {
	return newGuard(p, proxy).Dial
}

func newGuard(p Policy, proxyURL *url.URL) *guard {
	var d net.Dialer
	g := &guard{policy: p, lookup: net.DefaultResolver.LookupIPAddr, dial: d.DialContext}
	if proxyURL != nil {
		g.proxy = parseProxy(proxyURL)
	}
	return g
}

func (g *guard) Dial(ctx context.Context, network, addr string) (net.Conn, error) {
	if network != "tcp" && network != "tcp4" && network != "tcp6" {
		return nil, &net.OpError{Op: "dial", Net: network, Err: errNetwork}
	}
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, err
	}
	all, err := g.lookup(ctx, host)
	if err != nil {
		return nil, err
	}
	// One refused address refuses the dial: a name answering both a public
	// and a private IP is treated as a rebinding attempt.
	for _, ip := range all {
		if reason := g.policy.refusal(ip.IP); reason != "" {
			return nil, &blockedError{addr: addr, ip: ip.String(), reason: reason}
		}
	}
	ips := onNetwork(all, network)
	if len(ips) == 0 {
		return nil, &net.DNSError{Err: "no " + network + " address", Name: host, IsNotFound: true}
	}
	var last error
	for _, ip := range ips {
		target := net.JoinHostPort(ip.String(), port)
		var c net.Conn
		if g.proxy == nil {
			c, err = g.dial(ctx, network, target)
		} else {
			c, err = g.proxy.connect(ctx, g.dial, target)
		}
		if err == nil {
			return c, nil
		}
		if ctx.Err() != nil {
			return nil, err
		}
		last = err
	}
	return nil, last
}

// onNetwork keeps the addresses network can dial.
func onNetwork(all []net.IPAddr, network string) []net.IPAddr {
	if network == "tcp" {
		return all
	}
	var ips []net.IPAddr
	for _, ip := range all {
		if (ip.IP.To4() != nil) == (network == "tcp4") {
			ips = append(ips, ip)
		}
	}
	return ips
}
