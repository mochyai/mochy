package netguard

import (
	"context"
	"net"
	"net/url"
)

const (
	errProxyScheme   = textError("netguard: proxy scheme must be http, socks5 or socks5h")
	errProxyResponse = textError("netguard: malformed proxy response")
)

// proxy is a parsed proxy URL. The target handed to connect is always an
// IP the guard has checked; the proxy never resolves names.
type proxy struct {
	socks      bool
	addr       string // host:port of the proxy itself
	user, pass string
	hasAuth    bool
	err        error // set when the URL is unusable; every connect returns it
}

func parseProxy(u *url.URL) *proxy {
	p := &proxy{}
	switch u.Scheme {
	case "http":
		p.addr = hostPort(u, "80")
	case "socks5", "socks5h":
		p.socks = true
		p.addr = hostPort(u, "1080")
	default:
		p.err = errProxyScheme
	}
	if u.User != nil {
		p.user = u.User.Username()
		p.pass, _ = u.User.Password()
		p.hasAuth = true
	}
	return p
}

func hostPort(u *url.URL, defaultPort string) string {
	if port := u.Port(); port != "" {
		return net.JoinHostPort(u.Hostname(), port)
	}
	return net.JoinHostPort(u.Hostname(), defaultPort)
}

type dialFunc func(ctx context.Context, network, addr string) (net.Conn, error)

// connect dials the proxy and asks it for a tunnel to target. Cancelling
// ctx during the handshake closes the connection and returns ctx.Err().
func (p *proxy) connect(ctx context.Context, dial dialFunc, target string) (net.Conn, error) {
	if p.err != nil {
		return nil, &net.OpError{Op: "proxyconnect", Net: "tcp", Err: p.err}
	}
	c, err := dial(ctx, "tcp", p.addr)
	if err != nil {
		return nil, err
	}
	stop := context.AfterFunc(ctx, func() { c.Close() })
	if p.socks {
		err = p.socksConnect(c, target)
	} else {
		err = p.httpConnect(c, target)
	}
	if !stop() {
		c.Close()
		return nil, ctx.Err()
	}
	if err != nil {
		c.Close()
		return nil, &net.OpError{Op: "proxyconnect", Net: "tcp", Addr: c.RemoteAddr(), Err: err}
	}
	return c, nil
}

// httpConnect runs an HTTP/1.1 CONNECT handshake for target.
func (p *proxy) httpConnect(c net.Conn, target string) error {
	req := "CONNECT " + target + " HTTP/1.1\r\nHost: " + target + "\r\n"
	if p.hasAuth {
		req += "Proxy-Authorization: Basic " + base64(p.user+":"+p.pass) + "\r\n"
	}
	if _, err := c.Write([]byte(req + "\r\n")); err != nil {
		return err
	}
	head, err := readHead(c)
	if err != nil {
		return err
	}
	// "HTTP/1.x 200 ..." : the status code sits at bytes 9..11.
	if len(head) < 12 || head[:7] != "HTTP/1." || head[8] != ' ' {
		return errProxyResponse
	}
	if head[9:12] != "200" {
		return textError("netguard: proxy refused CONNECT: " + firstLine(head))
	}
	return nil
}

// readHead reads up to and including the blank line ending a response
// header, one byte at a time so no tunnel bytes are consumed.
func readHead(c net.Conn) (string, error) {
	const (
		maxHead      = 8 << 10
		maxZeroReads = 16
	)
	buf := make([]byte, 0, 256)
	b := make([]byte, 1)
	zeros := 0
	for len(buf) < maxHead {
		n, err := c.Read(b)
		if n > 0 {
			zeros = 0
			buf = append(buf, b[0])
			if l := len(buf); l >= 4 && string(buf[l-4:]) == "\r\n\r\n" {
				return string(buf), nil
			}
		}
		if err != nil {
			return "", err
		}
		if n == 0 {
			zeros++
			if zeros >= maxZeroReads {
				return "", errProxyResponse
			}
		}
	}
	return "", errProxyResponse
}

func firstLine(s string) string {
	for i := 0; i+1 < len(s); i++ {
		if s[i] == '\r' && s[i+1] == '\n' {
			return s[:i]
		}
	}
	return s
}
