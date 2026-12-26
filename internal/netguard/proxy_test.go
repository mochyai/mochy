package netguard

import (
	"context"
	"errors"
	"io"
	"net"
	"net/url"
	"slices"
	"testing"
	"time"
)

// proxiedGuard dials the real fake proxy but resolves targets from a table,
// so targets can be public test-net IPs the proxy never connects to.
func proxiedGuard(p Policy, proxyURL *url.URL) *guard {
	g := newGuard(p, proxyURL)
	f := &fakeNet{hosts: map[string][]string{
		"target.test":  {"203.0.113.7"},
		"target6.test": {"2001:db8::7"},
		"blocked.test": {"127.0.0.1"},
	}}
	g.lookup = f.lookup
	return g
}

func TestProxyConnectsToCheckedIP(t *testing.T) {
	cases := []struct {
		name, scheme, addr string
		user               *url.Userinfo
		wantTarget         string
		wantAuth           string
	}{
		{name: "http CONNECT carries the IP", scheme: "http", addr: "target.test:443",
			wantTarget: "203.0.113.7:443"},
		{name: "http CONNECT with basic auth", scheme: "http", addr: "target.test:443",
			user: url.UserPassword("alice", "s3cret"), wantTarget: "203.0.113.7:443",
			wantAuth: "Basic YWxpY2U6czNjcmV0"},
		{name: "socks5 carries the IPv4", scheme: "socks5", addr: "target.test:80",
			wantTarget: "203.0.113.7:80"},
		{name: "socks5h still sends the IP, not the name", scheme: "socks5h", addr: "target.test:80",
			wantTarget: "203.0.113.7:80"},
		{name: "socks5 carries the IPv6", scheme: "socks5", addr: "target6.test:443",
			wantTarget: "[2001:db8::7]:443"},
		{name: "socks5 with username and password", scheme: "socks5", addr: "target.test:80",
			user: url.UserPassword("bob", "pw"), wantTarget: "203.0.113.7:80", wantAuth: "bob:pw"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			px := startProxy(t, tc.scheme, tc.user, replyOK)
			c, err := proxiedGuard(Policy{}, px.url).Dial(t.Context(), "tcp", tc.addr)
			if err != nil {
				t.Fatalf("Dial: %v", err)
			}
			defer c.Close()
			got, err := io.ReadAll(c)
			if err != nil || string(got) != "tunnel" {
				t.Errorf("tunnel read = %q, %v; want %q", got, err, "tunnel")
			}
			_, targets, auth := px.snapshot()
			if !slices.Equal(targets, []string{tc.wantTarget}) {
				t.Errorf("proxy targets = %q, want [%q]", targets, tc.wantTarget)
			}
			if !slices.Equal(auth, []string{tc.wantAuth}) {
				t.Errorf("proxy auth = %q, want [%q]", auth, tc.wantAuth)
			}
		})
	}
}

func TestProxyChecksTargetBeforeConnecting(t *testing.T) {
	for _, scheme := range []string{"http", "socks5"} {
		for _, addr := range []string{"blocked.test:80", "169.254.169.254:80", "10.0.0.1:80"} {
			px := startProxy(t, scheme, nil, replyOK)
			_, err := proxiedGuard(Policy{}, px.url).Dial(t.Context(), "tcp", addr)
			if !isBlocked(err) {
				t.Errorf("%s %s: err = %v, want a Blocked() error", scheme, addr, err)
			}
			if accepted, _, _ := px.snapshot(); accepted != 0 {
				t.Errorf("%s %s: proxy accepted %d connections, want 0", scheme, addr, accepted)
			}
		}
	}
}

func TestProxyRefusalIsNotBlocked(t *testing.T) {
	for _, tc := range []struct {
		scheme string
		reply  int
	}{{"http", 403}, {"http", 502}, {"socks5", 5}, {"socks5", 2}} {
		px := startProxy(t, tc.scheme, nil, tc.reply)
		c, err := proxiedGuard(Policy{}, px.url).Dial(t.Context(), "tcp", "target.test:80")
		if err == nil {
			c.Close()
			t.Fatalf("%s reply %d: Dial succeeded, want an error", tc.scheme, tc.reply)
		}
		var op *net.OpError
		if isBlocked(err) || !errors.As(err, &op) || op.Op != "proxyconnect" {
			t.Errorf("%s reply %d: err = %v, want a non-blocked proxyconnect error", tc.scheme, tc.reply, err)
		}
	}
}

func TestProxyUnsupportedSchemeFailsEveryDial(t *testing.T) {
	for _, raw := range []string{"https://proxy.test:8443", "socks4://proxy.test:1080"} {
		u, _ := url.Parse(raw)
		_, err := proxiedGuard(Policy{}, u).Dial(t.Context(), "tcp", "target.test:80")
		if !errors.Is(err, errProxyScheme) {
			t.Errorf("%s: err = %v, want errProxyScheme", raw, err)
		}
	}
}

func TestProxyDefaultPorts(t *testing.T) {
	for raw, want := range map[string]string{
		"http://proxy.test":        "proxy.test:80",
		"socks5://proxy.test":      "proxy.test:1080",
		"socks5h://[2001:db8::1]":  "[2001:db8::1]:1080",
		"http://proxy.test:7893/x": "proxy.test:7893",
	} {
		u, _ := url.Parse(raw)
		if got := parseProxy(u).addr; got != want {
			t.Errorf("parseProxy(%s).addr = %q, want %q", raw, got, want)
		}
	}
}

func TestProxyHandshakeHonoursCancel(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() { // accepts and never answers
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			defer c.Close()
		}
	}()
	for _, scheme := range []string{"http", "socks5"} {
		u := &url.URL{Scheme: scheme, Host: ln.Addr().String()}
		ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
		start := time.Now()
		_, err := proxiedGuard(Policy{}, u).Dial(ctx, "tcp", "target.test:80")
		cancel()
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Errorf("%s: err = %v, want context.DeadlineExceeded", scheme, err)
		}
		if el := time.Since(start); el > time.Second {
			t.Errorf("%s: returned after %v, want promptly after the deadline", scheme, el)
		}
	}
}

func TestSocksConnectStripsIPv6Zone(t *testing.T) {
	px := startProxy(t, "socks5", nil, replyOK)
	g := newGuard(Policy{}, px.url)
	g.lookup = func(_ context.Context, _ string) ([]net.IPAddr, error) {
		return []net.IPAddr{{IP: net.ParseIP("2001:db8::7"), Zone: "en0"}}, nil
	}
	c, err := g.Dial(t.Context(), "tcp", "zoned.test:443")
	if err != nil {
		t.Fatalf("Dial zoned IPv6 via socks5: %v", err)
	}
	defer c.Close()
	got, err := io.ReadAll(c)
	if err != nil || string(got) != "tunnel" {
		t.Fatalf("tunnel read = %q, %v; want tunnel", got, err)
	}
	_, targets, _ := px.snapshot()
	if !slices.Equal(targets, []string{"[2001:db8::7]:443"}) {
		t.Fatalf("proxy targets = %q, want [[2001:db8::7]:443]", targets)
	}
}

type zeroReadConn struct {
	net.Conn
	reads int
}

func (z *zeroReadConn) Read([]byte) (int, error) {
	z.reads++
	return 0, nil
}

func TestReadFullAndReadHeadGuardZeroByteBusyLoop(t *testing.T) {
	z1 := &zeroReadConn{}
	var buf [4]byte
	if _, err := readFull(z1, buf[:]); !errors.Is(err, errProxyResponse) {
		t.Fatalf("readFull err = %v, want errProxyResponse", err)
	}
	if z1.reads > 32 {
		t.Fatalf("readFull spun %d times on zero-byte reads", z1.reads)
	}

	z2 := &zeroReadConn{}
	if _, err := readHead(z2); !errors.Is(err, errProxyResponse) {
		t.Fatalf("readHead err = %v, want errProxyResponse", err)
	}
	if z2.reads > 32 {
		t.Fatalf("readHead spun %d times on zero-byte reads", z2.reads)
	}
}
