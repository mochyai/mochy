package netguard

import (
	"bufio"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"sync"
	"testing"
)

// fakeProxy is a loopback SOCKS5 or HTTP CONNECT proxy. It records each
// requested target and the credentials, answers with reply, then writes
// "tunnel" so the client can check it is positioned at the tunnel's start.
type fakeProxy struct {
	url *url.URL

	mu       sync.Mutex
	accepted int
	targets  []string
	auth     []string
}

// replyOK is the success reply; other values make the proxy refuse.
const replyOK = 0

func startProxy(t *testing.T, scheme string, user *url.Userinfo, reply int) *fakeProxy {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	p := &fakeProxy{url: &url.URL{Scheme: scheme, Host: ln.Addr().String(), User: user}}
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			p.mu.Lock()
			p.accepted++
			p.mu.Unlock()
			go p.serve(c, scheme, reply)
		}
	}()
	return p
}

func (p *fakeProxy) record(target, auth string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.targets = append(p.targets, target)
	p.auth = append(p.auth, auth)
}

func (p *fakeProxy) snapshot() (accepted int, targets, auth []string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.accepted, append([]string(nil), p.targets...), append([]string(nil), p.auth...)
}

func (p *fakeProxy) serve(c net.Conn, scheme string, reply int) {
	defer c.Close()
	if scheme == "http" {
		p.serveHTTP(c, reply)
		return
	}
	p.serveSOCKS(c, reply)
}

func (p *fakeProxy) serveHTTP(c net.Conn, reply int) {
	req, err := http.ReadRequest(bufio.NewReader(c))
	if err != nil || req.Method != http.MethodConnect {
		return
	}
	p.record(req.RequestURI, req.Header.Get("Proxy-Authorization"))
	if reply != replyOK {
		fmt.Fprintf(c, "HTTP/1.1 %d %s\r\n\r\n", reply, http.StatusText(reply))
		return
	}
	io.WriteString(c, "HTTP/1.1 200 Connection established\r\n\r\ntunnel")
}

func (p *fakeProxy) serveSOCKS(c net.Conn, reply int) {
	var greet [2]byte
	if _, err := io.ReadFull(c, greet[:]); err != nil {
		return
	}
	methods := make([]byte, greet[1])
	if _, err := io.ReadFull(c, methods); err != nil {
		return
	}
	auth := ""
	c.Write([]byte{5, methods[0]})
	if methods[0] == socksUserPass {
		auth = readSOCKSAuth(c)
		c.Write([]byte{1, 0})
	}
	var head [4]byte
	if _, err := io.ReadFull(c, head[:]); err != nil {
		return
	}
	n := 4
	if head[3] == socksIPv6 {
		n = 16
	} else if head[3] != socksIPv4 {
		p.record(fmt.Sprintf("atyp %d", head[3]), auth)
		return
	}
	addr := make([]byte, n+2)
	if _, err := io.ReadFull(c, addr); err != nil {
		return
	}
	port := int(addr[n])<<8 | int(addr[n+1])
	p.record(net.JoinHostPort(net.IP(addr[:n]).String(), fmt.Sprint(port)), auth)
	// The bound address is a domain, to check the client skips it fully.
	resp := []byte{5, byte(reply), 0, socksDomain, 3, 'b', 'n', 'd', 0, 80}
	c.Write(resp)
	if reply == replyOK {
		io.WriteString(c, "tunnel")
	}
}

func readSOCKSAuth(c net.Conn) string {
	var b [2]byte
	io.ReadFull(c, b[:])
	user := make([]byte, b[1])
	io.ReadFull(c, user)
	io.ReadFull(c, b[:1])
	pass := make([]byte, b[0])
	io.ReadFull(c, pass)
	return string(user) + ":" + string(pass)
}
