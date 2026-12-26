package netguard

import (
	"context"
	"errors"
	"net"
	"slices"
	"strings"
	"sync"
	"testing"
)

// fakeNet is a resolver and raw dialer. Names resolve through hosts; dials
// to an address in refuse fail, all others return one end of a pipe.
type fakeNet struct {
	mu     sync.Mutex
	hosts  map[string][]string
	refuse map[string]bool
	dials  []string
}

var errRefused = errors.New("connection refused")

func (f *fakeNet) lookup(_ context.Context, host string) ([]net.IPAddr, error) {
	literal, zone, _ := strings.Cut(host, "%")
	if ip := net.ParseIP(literal); ip != nil {
		return []net.IPAddr{{IP: ip, Zone: zone}}, nil
	}
	names, ok := f.hosts[host]
	if !ok {
		return nil, &net.DNSError{Err: "no such host", Name: host, IsNotFound: true}
	}
	var out []net.IPAddr
	for _, n := range names {
		out = append(out, net.IPAddr{IP: net.ParseIP(n)})
	}
	return out, nil
}

func (f *fakeNet) dial(_ context.Context, network, addr string) (net.Conn, error) {
	f.mu.Lock()
	f.dials = append(f.dials, addr)
	f.mu.Unlock()
	if f.refuse[addr] {
		return nil, &net.OpError{Op: "dial", Net: network, Err: errRefused}
	}
	c, peer := net.Pipe()
	peer.Close()
	return c, nil
}

func (f *fakeNet) guard(p Policy) *guard {
	return &guard{policy: p, lookup: f.lookup, dial: f.dial}
}

func isBlocked(err error) bool {
	var b interface{ Blocked() bool }
	return errors.As(err, &b) && b.Blocked()
}

func TestDialChecksResolvedIPs(t *testing.T) {
	hosts := map[string][]string{
		"public.test":   {"203.0.113.7"},
		"rebind.test":   {"203.0.113.7", "127.0.0.1"},
		"metadata.test": {"169.254.169.254"},
		"private.test":  {"10.0.0.5"},
		"two.test":      {"203.0.113.1", "203.0.113.2"},
		"dual.test":     {"2001:db8::1", "203.0.113.9"},
	}
	cases := []struct {
		name, network, addr string
		policy              Policy
		refuse              []string
		wantBlocked         bool
		wantErr             bool
		wantDials           []string
	}{
		{name: "public name dials the checked IP", addr: "public.test:443",
			wantDials: []string{"203.0.113.7:443"}},
		{name: "loopback literal", addr: "127.0.0.1:80", wantBlocked: true},
		{name: "mapped loopback literal", addr: "[::ffff:127.0.0.1]:80", wantBlocked: true},
		{name: "ipv6 loopback literal", addr: "[::1]:80", wantBlocked: true},
		{name: "unspecified literal", addr: "0.0.0.0:80", wantBlocked: true},
		{name: "link-local zoned literal", addr: "[fe80::1%en0]:80", wantBlocked: true},
		{name: "metadata name", addr: "metadata.test:80", wantBlocked: true},
		{name: "rebinding: any refused IP refuses the dial", addr: "rebind.test:80", wantBlocked: true},
		{name: "private refused by default", addr: "private.test:80", wantBlocked: true},
		{name: "private allowed by policy", addr: "private.test:80", policy: Policy{AllowPrivate: true},
			wantDials: []string{"10.0.0.5:80"}},
		{name: "loopback refused even with AllowPrivate", addr: "127.0.0.1:80",
			policy: Policy{AllowPrivate: true}, wantBlocked: true},
		{name: "falls back to the next checked IP", addr: "two.test:80", refuse: []string{"203.0.113.1:80"},
			wantDials: []string{"203.0.113.1:80", "203.0.113.2:80"}},
		{name: "all IPs unreachable", addr: "two.test:80", refuse: []string{"203.0.113.1:80", "203.0.113.2:80"},
			wantErr: true, wantDials: []string{"203.0.113.1:80", "203.0.113.2:80"}},
		{name: "tcp4 dials only IPv4", network: "tcp4", addr: "dual.test:80",
			wantDials: []string{"203.0.113.9:80"}},
		{name: "tcp6 dials only IPv6", network: "tcp6", addr: "dual.test:80",
			wantDials: []string{"[2001:db8::1]:80"}},
		{name: "no address for network", network: "tcp6", addr: "public.test:80", wantErr: true},
		{name: "unknown name", addr: "missing.test:80", wantErr: true},
		{name: "udp is not supported", network: "udp", addr: "public.test:53", wantErr: true},
		{name: "address without port", addr: "public.test", wantErr: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := &fakeNet{hosts: hosts, refuse: map[string]bool{}}
			for _, a := range tc.refuse {
				f.refuse[a] = true
			}
			network := tc.network
			if network == "" {
				network = "tcp"
			}
			c, err := f.guard(tc.policy).Dial(t.Context(), network, tc.addr)
			if c != nil {
				c.Close()
			}
			switch {
			case tc.wantBlocked:
				if !isBlocked(err) {
					t.Fatalf("err = %v, want a Blocked() error", err)
				}
			case tc.wantErr:
				if err == nil || isBlocked(err) {
					t.Fatalf("err = %v, want a non-blocked error", err)
				}
			case err != nil:
				t.Fatalf("Dial: %v", err)
			}
			if !slices.Equal(f.dials, tc.wantDials) {
				t.Errorf("dials = %q, want %q", f.dials, tc.wantDials)
			}
		})
	}
}

// A dial resolves the name once and dials the IP it checked: an answer that
// changes between lookups (DNS rebinding) cannot send the connection to an
// address the check did not see.
func TestDialResolvesOnceAndDialsTheCheckedIP(t *testing.T) {
	var lookups int
	answers := []string{"203.0.113.7", "127.0.0.1"}
	f := &fakeNet{refuse: map[string]bool{}}
	g := &guard{
		lookup: func(context.Context, string) ([]net.IPAddr, error) {
			ip := net.ParseIP(answers[min(lookups, len(answers)-1)])
			lookups++
			return []net.IPAddr{{IP: ip}}, nil
		},
		dial: f.dial,
	}
	c, err := g.Dial(t.Context(), "tcp", "rebind.test:80")
	if err != nil {
		t.Fatal(err)
	}
	c.Close()
	if lookups != 1 || !slices.Equal(f.dials, []string{"203.0.113.7:80"}) {
		t.Fatalf("lookups %d, dials %q; want one lookup and the IP it returned", lookups, f.dials)
	}
}

// A name that resolves to nothing is a resolution failure, not a refusal and
// not a dial.
func TestDialEmptyAnswerIsNotADial(t *testing.T) {
	f := &fakeNet{refuse: map[string]bool{}}
	g := &guard{
		lookup: func(context.Context, string) ([]net.IPAddr, error) { return nil, nil },
		dial:   f.dial,
	}
	c, err := g.Dial(t.Context(), "tcp", "empty.test:80")
	if c != nil {
		c.Close()
	}
	if err == nil || isBlocked(err) || len(f.dials) != 0 {
		t.Fatalf("err = %v, dials %q; want a non-blocked error and no dial", err, f.dials)
	}
}

func TestDialerRefusesRealLoopbackListener(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	_, port, _ := net.SplitHostPort(ln.Addr().String())
	dial := Dialer(Policy{AllowPrivate: true}, nil)
	for _, host := range []string{"127.0.0.1", "localhost"} {
		_, err := dial(t.Context(), "tcp", net.JoinHostPort(host, port))
		if !isBlocked(err) {
			t.Errorf("dial %s: err = %v, want a Blocked() error", host, err)
		}
		if err != nil && !strings.Contains(err.Error(), "loopback") {
			t.Errorf("dial %s: err = %q, want it to name the loopback refusal", host, err)
		}
	}
}
