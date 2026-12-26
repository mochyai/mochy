// Package netguard is the L0 SSRF dial guard and IP policy shared across web
// fetches, egress transports, and identity fetches. It resolves the target
// itself, checks every resolved IP against a Policy and dials only an IP it
// has checked, so DNS rebinding and redirects to refused addresses fail at
// dial time. A configured proxy is reached only after the target IP passed.
//
// The package imports only context, net, net/netip and net/url.
package netguard

import (
	"net"
	"net/netip"
)

// Policy configures which non-public IP ranges may be dialed. The zero value
// is strict: only public unicast addresses are allowed.
//
// Invalid, unspecified (0.0.0.0, ::), 0.0.0.0/8, link-local (169.254.0.0/16,
// fe80::/10), cloud metadata (100.100.100.200, fd00:ec2::254), multicast,
// broadcast (255.255.255.255), reserved (240.0.0.0/4, 192.0.0.0/24, 100::/64),
// and IPv6 transition wrappers (NAT64, 6to4, Teredo, IPv4-compatible/translated)
// carrying any refused IPv4 address are always refused.
//
// Loopback (127.0.0.0/8, ::1) is refused unless AllowLoopback is true.
// Private ranges (RFC 1918, IPv6 ULA except AWS IMDS, RFC 6598 CGNAT except
// Alibaba IMDS, RFC 2544 benchmarking, RFC 8215 local-use NAT64) are refused
// unless AllowPrivate is true.
type Policy struct {
	AllowPrivate  bool
	AllowLoopback bool
}

var (
	// Instance-metadata addresses outside link-local space:
	// Alibaba Cloud (inside 100.64.0.0/10) and AWS IPv6 (inside fc00::/7).
	alibabaIMDS   = netip.MustParseAddr("100.100.100.200")
	awsIPv6IMDS   = netip.MustParseAddr("fd00:ec2::254")
	ipv4Broadcast = netip.MustParseAddr("255.255.255.255")

	cgnat          = netip.MustParsePrefix("100.64.0.0/10")
	benchmarkV4    = netip.MustParsePrefix("198.18.0.0/15")
	ietfProtoV4    = netip.MustParsePrefix("192.0.0.0/24")
	reservedV4     = netip.MustParsePrefix("240.0.0.0/4")
	discardV6      = netip.MustParsePrefix("100::/64")
	ipv4CompatV6   = netip.MustParsePrefix("::/96")
	ipv4TransV6    = netip.MustParsePrefix("::ffff:0:0:0/96")
	nat64WellKnown = netip.MustParsePrefix("64:ff9b::/96")
	nat64LocalUse  = netip.MustParsePrefix("64:ff9b:1::/48")
	sixToFourV6    = netip.MustParsePrefix("2002::/16")
	teredoV6       = netip.MustParsePrefix("2001::/32")
)

// CheckAddr checks ip against p and returns a Blocked() error when refused.
func (p Policy) CheckAddr(ip netip.Addr) error {
	if reason := p.refusalAddr(ip); reason != "" {
		return &blockedError{ip: ip.String(), reason: reason}
	}
	return nil
}

// refusal names why ip is refused, or is empty when ip may be dialed.
// net.IP values are converted to netip.Addr so all callers share one rule table.
func (p Policy) refusal(ip net.IP) string {
	addr, ok := netip.AddrFromSlice(ip)
	if !ok {
		return "invalid"
	}
	return p.refusalAddr(addr)
}

func (p Policy) refusalAddr(ip netip.Addr) string {
	if !ip.IsValid() {
		return "invalid"
	}
	ip = ip.WithZone("").Unmap()

	// Metadata must be checked before AllowPrivate because 100.100.100.200
	// sits inside CGNAT and fd00:ec2::254 sits inside IPv6 ULA.
	if ip == alibabaIMDS || ip == awsIPv6IMDS {
		return "metadata"
	}
	switch {
	case ip.IsUnspecified():
		return "unspecified"
	case ip.IsLinkLocalUnicast():
		return "link-local"
	case ip.IsMulticast() || ip.IsLinkLocalMulticast() || ip.IsInterfaceLocalMulticast():
		return "multicast"
	case ip.IsLoopback():
		if !p.AllowLoopback {
			return "loopback"
		}
		return ""
	}

	if ip.Is4() {
		a := ip.As4()
		switch {
		case a[0] == 0:
			return "this-network"
		case ip == ipv4Broadcast:
			return "broadcast"
		case reservedV4.Contains(ip) || ietfProtoV4.Contains(ip):
			return "reserved"
		}
	} else {
		if reason := p.refusalIPv6Special(ip); reason != "" {
			return reason
		}
	}

	if !p.AllowPrivate && (ip.IsPrivate() || cgnat.Contains(ip) || benchmarkV4.Contains(ip)) {
		return "private"
	}
	return ""
}

func (p Policy) refusalIPv6Special(ip netip.Addr) string {
	if discardV6.Contains(ip) {
		return "reserved"
	}
	b := ip.As16()
	switch {
	case ipv4CompatV6.Contains(ip):
		// :: and ::1 were already handled above.
		v4 := netip.AddrFrom4([4]byte(b[12:16]))
		if r := p.refusalAddr(v4); r != "" {
			return r
		}
		return "reserved"
	case ipv4TransV6.Contains(ip):
		v4 := netip.AddrFrom4([4]byte(b[12:16]))
		if r := p.refusalAddr(v4); r != "" {
			return r
		}
		return "reserved"
	case nat64WellKnown.Contains(ip):
		v4 := netip.AddrFrom4([4]byte(b[12:16]))
		return p.refusalAddr(v4)
	case nat64LocalUse.Contains(ip):
		// Check embedded IPv4 under both /96 tail and RFC 6052 /48 layout.
		if r := p.refusalAddr(netip.AddrFrom4([4]byte(b[12:16]))); r != "" {
			return r
		}
		if b[6] != 0 || b[7] != 0 || b[9] != 0 || b[10] != 0 {
			if r := p.refusalAddr(netip.AddrFrom4([4]byte{b[6], b[7], b[9], b[10]})); r != "" {
				return r
			}
		}
		if !p.AllowPrivate {
			return "private"
		}
		return ""
	case sixToFourV6.Contains(ip):
		v4 := netip.AddrFrom4([4]byte(b[2:6]))
		return p.refusalAddr(v4)
	case teredoV6.Contains(ip):
		// RFC 4380 embeds the bitwise-inverted client IPv4 in bytes 12..15
		// and the Teredo server IPv4 in bytes 4..7.
		clientV4 := netip.AddrFrom4([4]byte{^b[12], ^b[13], ^b[14], ^b[15]})
		if r := p.refusalAddr(clientV4); r != "" {
			return r
		}
		if b[4] != 0 || b[5] != 0 || b[6] != 0 || b[7] != 0 {
			serverV4 := netip.AddrFrom4([4]byte(b[4:8]))
			if r := p.refusalAddr(serverV4); r != "" {
				return r
			}
		}
		return ""
	}
	return ""
}

// blockedError is the refusal a Dialer or CheckAddr returns. Callers detect it
// through its Blocked method.
type blockedError struct {
	addr, ip, reason string
}

func (e *blockedError) Error() string {
	if e.addr == "" {
		return "netguard: " + e.ip + " is " + e.reason + " and refused by policy"
	}
	return "netguard: dial " + e.addr + ": " + e.ip + " is " + e.reason + " and refused by policy"
}

func (*blockedError) Blocked() bool { return true }

// textError is a constant error message.
type textError string

func (e textError) Error() string { return string(e) }
