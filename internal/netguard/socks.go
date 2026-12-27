package netguard

import (
	"net"
	"net/netip"
)

const (
	socksVersion   = 5
	socksNoAuth    = 0
	socksUserPass  = 2
	socksNoMethods = 0xff
	socksConnect   = 1
	socksIPv4      = 1
	socksIPv6      = 4
	socksDomain    = 3
)

var socksReplies = [...]string{
	1: "general failure",
	2: "connection not allowed by ruleset",
	3: "network unreachable",
	4: "host unreachable",
	5: "connection refused",
	6: "TTL expired",
	7: "command not supported",
	8: "address type not supported",
}

// socksConnect runs a SOCKS5 (RFC 1928, RFC 1929) CONNECT to target, an
// "ip:port" the guard has checked. The request carries the IP, never a name.
func (p *proxy) socksConnect(c net.Conn, target string) error {
	host, portText, err := net.SplitHostPort(target)
	if err != nil {
		return err
	}
	port, err := net.LookupPort("tcp", portText)
	if err != nil {
		return err
	}
	method := byte(socksNoAuth)
	if p.hasAuth {
		method = socksUserPass
	}
	if _, err := c.Write([]byte{socksVersion, 1, method}); err != nil {
		return err
	}
	var reply [2]byte
	if _, err := readFull(c, reply[:]); err != nil {
		return err
	}
	if reply[0] != socksVersion || reply[1] != method {
		return textError("netguard: socks proxy rejected the authentication method")
	}
	if p.hasAuth {
		if err := p.socksAuth(c); err != nil {
			return err
		}
	}
	addr, err := netip.ParseAddr(host)
	if err != nil {
		return textError("netguard: socks target is not a valid IP")
	}
	addr = addr.WithZone("").Unmap()
	req := []byte{socksVersion, socksConnect, 0}
	if addr.Is4() {
		a4 := addr.As4()
		req = append(append(req, socksIPv4), a4[:]...)
	} else {
		a16 := addr.As16()
		req = append(append(req, socksIPv6), a16[:]...)
	}
	req = append(req, byte(port>>8), byte(port))
	if _, err := c.Write(req); err != nil {
		return err
	}
	return socksReadReply(c)
}

// socksAuth runs the username/password subnegotiation (RFC 1929).
func (p *proxy) socksAuth(c net.Conn) error {
	if len(p.user) > 255 || len(p.pass) > 255 {
		return textError("netguard: socks username or password longer than 255 bytes")
	}
	req := append([]byte{1, byte(len(p.user))}, p.user...)
	req = append(append(req, byte(len(p.pass))), p.pass...)
	if _, err := c.Write(req); err != nil {
		return err
	}
	var reply [2]byte
	if _, err := readFull(c, reply[:]); err != nil {
		return err
	}
	if reply[1] != 0 {
		return textError("netguard: socks proxy rejected the credentials")
	}
	return nil
}

// socksReadReply reads the CONNECT reply including its bound address, so
// the connection is positioned at the first tunnel byte.
func socksReadReply(c net.Conn) error {
	var head [4]byte
	if _, err := readFull(c, head[:]); err != nil {
		return err
	}
	if head[0] != socksVersion {
		return errProxyResponse
	}
	if code := head[1]; code != 0 {
		if int(code) < len(socksReplies) {
			return textError("netguard: socks proxy: " + socksReplies[code])
		}
		return textError("netguard: socks proxy: unknown failure")
	}
	var n int
	switch head[3] {
	case socksIPv4:
		n = 4
	case socksIPv6:
		n = 16
	case socksDomain:
		var l [1]byte
		if _, err := readFull(c, l[:]); err != nil {
			return err
		}
		n = int(l[0])
	default:
		return errProxyResponse
	}
	_, err := readFull(c, make([]byte, n+2))
	return err
}

// readFull reads exactly len(b) bytes, guarding against 0-byte busy loops.
func readFull(c net.Conn, b []byte) (int, error) {
	const maxZeroReads = 16
	n := 0
	zeros := 0
	for n < len(b) {
		m, err := c.Read(b[n:])
		n += m
		if err != nil && n < len(b) {
			return n, err
		}
		if m == 0 && n < len(b) {
			zeros++
			if zeros >= maxZeroReads {
				return n, errProxyResponse
			}
			continue
		}
		zeros = 0
	}
	return n, nil
}

const base64Alphabet = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789+/"

// base64 is standard padded base64 (RFC 4648), for Proxy-Authorization.
func base64(s string) string {
	out := make([]byte, 0, (len(s)+2)/3*4)
	for i := 0; i < len(s); i += 3 {
		var v uint32
		n := min(3, len(s)-i)
		for j := range 3 {
			v <<= 8
			if j < n {
				v |= uint32(s[i+j])
			}
		}
		for j := range 4 {
			if j <= n {
				out = append(out, base64Alphabet[v>>(18-6*j)&0x3f])
			} else {
				out = append(out, '=')
			}
		}
	}
	return string(out)
}
