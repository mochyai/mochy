package oidc

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"sync/atomic"
	"testing"
)

func TestCheckPictureAddr(t *testing.T) {
	cases := []struct {
		name  string
		ip    string
		allow bool
	}{
		// Public unicast addresses allowed
		{"public ipv4", "93.184.216.34", true},
		{"public ipv4 dns", "8.8.8.8", true},
		{"public ipv6", "2606:2800:220:1:248:1893:25c8:1946", true},
		{"ipv4-mapped public ipv6", "::ffff:93.184.216.34", true},

		// Loopback
		{"ipv4 loopback", "127.0.0.1", false},
		{"ipv4 loopback alt", "127.255.255.254", false},
		{"ipv6 loopback", "::1", false},
		{"ipv4-mapped loopback", "::ffff:127.0.0.1", false},

		// Private RFC 1918
		{"rfc1918 10/8", "10.0.0.1", false},
		{"rfc1918 172.16/12", "172.16.0.1", false},
		{"rfc1918 192.168/16", "192.168.1.1", false},
		{"ipv4-mapped rfc1918", "::ffff:10.0.0.1", false},

		// Link-local & IMDS
		{"ipv4 link-local imds", "169.254.169.254", false},
		{"ipv4-mapped imds", "::ffff:169.254.169.254", false},
		{"ipv6 link-local", "fe80::1", false},
		{"ipv6 link-local with zone", "fe80::1%eth0", false},

		// Unspecified & 0.0.0.0/8
		{"unspecified v4", "0.0.0.0", false},
		{"this-network 0.0.0.1", "0.0.0.1", false},
		{"this-network 0.255.255.255", "0.255.255.255", false},
		{"ipv4-mapped this-network", "::ffff:0.0.0.1", false},
		{"unspecified v6", "::", false},

		// CGNAT 100.64.0.0/10 & Alibaba IMDS
		{"cgnat start", "100.64.0.1", false},
		{"alibaba imds", "100.100.100.200", false},
		{"cgnat end", "100.127.255.254", false},
		{"ipv4-mapped cgnat", "::ffff:100.64.0.1", false},

		// IPv6 ULA & AWS IPv6 IMDS
		{"ipv6 ula fc00", "fc00::1", false},
		{"ipv6 ula fd00", "fd00::1", false},
		{"aws ipv6 imds", "fd00:ec2::254", false},

		// NAT64, 6to4, Teredo, IPv4-compatible/translated
		{"nat64 loopback", "64:ff9b::127.0.0.1", false},
		{"nat64 imds", "64:ff9b::169.254.169.254", false},
		{"nat64 local", "64:ff9b:1::10.0.0.1", false},
		{"6to4 loopback", "2002:7f00:0001::1", false},
		{"6to4 imds", "2002:a9fe:a9fe::1", false},
		{"teredo", "2001::4136:e378:8000:63bf:3fff:fdd2", false},
		{"ipv4-compatible v6", "::127.0.0.1", false},
		{"ipv4-translated v6", "::ffff:0:127.0.0.1", false},

		// Multicast & broadcast
		{"broadcast", "255.255.255.255", false},
		{"ipv4 multicast", "224.0.0.1", false},
		{"ipv6 multicast", "ff02::1", false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			addr := netip.MustParseAddr(tc.ip)
			err := checkPictureAddr(addr)
			if tc.allow && err != nil {
				t.Fatalf("checkPictureAddr(%s) = %v, want nil", tc.ip, err)
			}
			if !tc.allow && err == nil {
				t.Fatalf("checkPictureAddr(%s) = nil, want blocked error", tc.ip)
			}
		})
	}
	if err := checkPictureAddr(netip.Addr{}); err == nil {
		t.Fatal("checkPictureAddr(invalid) = nil, want error")
	}
}

func TestPictureGuardDialContextBlocksResolvedPrivateAndDualRecord(t *testing.T) {
	var dialed atomic.Int32
	g := newPictureGuard("https://idp.example")
	g.dial = func(_ context.Context, _, addr string) (net.Conn, error) {
		dialed.Add(1)
		c1, c2 := net.Pipe()
		_ = c2.Close()
		return c1, nil
	}

	// Single blocked IP resolved via DNS must not dial.
	g.lookup = func(context.Context, string) ([]netip.Addr, error) {
		return []netip.Addr{netip.MustParseAddr("169.254.169.254")}, nil
	}
	if _, err := g.dialContext(t.Context(), "tcp", "metadata.evil:80"); err == nil {
		t.Fatal("dialContext allowed metadata IP")
	}
	if dialed.Load() != 0 {
		t.Fatalf("dialed %d times for blocked IP, want 0", dialed.Load())
	}

	// Dual-record DNS (public + private) must fail closed without dialing.
	g.lookup = func(context.Context, string) ([]netip.Addr, error) {
		return []netip.Addr{
			netip.MustParseAddr("93.184.216.34"),
			netip.MustParseAddr("10.0.0.5"),
		}, nil
	}
	if _, err := g.dialContext(t.Context(), "tcp", "rebind.evil:443"); err == nil {
		t.Fatal("dialContext allowed dual-record response with private IP")
	}
	if dialed.Load() != 0 {
		t.Fatalf("dialed %d times for dual-record blocked host, want 0", dialed.Load())
	}

	// Public-only resolution dials the checked IP literal directly (pinning IP).
	var gotAddr string
	g.dial = func(_ context.Context, _, addr string) (net.Conn, error) {
		dialed.Add(1)
		gotAddr = addr
		c1, c2 := net.Pipe()
		_ = c2.Close()
		return c1, nil
	}
	g.lookup = func(context.Context, string) ([]netip.Addr, error) {
		return []netip.Addr{netip.MustParseAddr("93.184.216.34")}, nil
	}
	conn, err := g.dialContext(t.Context(), "tcp", "cdn.example:443")
	if err != nil {
		t.Fatalf("dialContext public = %v", err)
	}
	_ = conn.Close()
	if dialed.Load() != 1 || gotAddr != "93.184.216.34:443" {
		t.Fatalf("dialed=%d addr=%q, want 1 and 93.184.216.34:443", dialed.Load(), gotAddr)
	}
}

func TestPictureGuardCheckRedirectBlocksPrivateAndBadScheme(t *testing.T) {
	g := newPictureGuard("https://idp.example")
	g.lookup = func(_ context.Context, host string) ([]netip.Addr, error) {
		switch host {
		case "public.example":
			return []netip.Addr{netip.MustParseAddr("93.184.216.34")}, nil
		case "internal.example":
			return []netip.Addr{netip.MustParseAddr("127.0.0.1")}, nil
		default:
			return nil, &net.DNSError{Err: "no such host", Name: host, IsNotFound: true}
		}
	}

	for _, tc := range []struct {
		name  string
		raw   string
		allow bool
	}{
		{"public redirect", "https://public.example/avatar.png", true},
		{"loopback literal redirect", "http://127.0.0.1:8080/secret", false},
		{"imds literal redirect", "http://169.254.169.254/latest/meta-data/", false},
		{"ipv6 imds redirect", "http://[fd00:ec2::254]/latest/meta-data/", false},
		{"cgnat literal redirect", "http://100.64.0.1/internal", false},
		{"nat64 literal redirect", "http://[64:ff9b::127.0.0.1]/secret", false},
		{"dns resolving to loopback", "http://internal.example/secret", false},
		{"non-http scheme file", "file:///etc/passwd", false},
		{"non-http scheme gopher", "gopher://public.example:70/1", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			u, err := url.Parse(tc.raw)
			if err != nil {
				t.Fatal(err)
			}
			req := httptest.NewRequest(http.MethodGet, "https://cdn.example/start", nil)
			req.URL = u
			err = g.checkRedirect(req, []*http.Request{req})
			if tc.allow && err != nil {
				t.Fatalf("checkRedirect(%s) = %v, want nil", tc.raw, err)
			}
			if !tc.allow && err == nil {
				t.Fatalf("checkRedirect(%s) = nil, want error", tc.raw)
			}
		})
	}
}

func TestFetchPictureDefaultClientBlocksLoopbackAndRedirects(t *testing.T) {
	// Start an internal target server on loopback that must NEVER be hit.
	var secretHits atomic.Int32
	secret := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		secretHits.Add(1)
		_, _ = w.Write(pngBytes)
	}))
	defer secret.Close()

	// Start a redirector server (simulating an IdP or public server redirecting to secret).
	var redirHits atomic.Int32
	redir := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		redirHits.Add(1)
		http.Redirect(w, r, secret.URL+"/stolen", http.StatusFound)
	}))
	defer redir.Close()

	// Provider with Deps.HTTP == nil uses the SSRF-hardened default picture client.
	// Configure Issuer as redir.URL so the initial request to redir is allowed as
	// the IdP's own origin, while redirecting off-origin to secret MUST be blocked.
	g := newRig(t, func(cfg *Config) {
		cfg.Issuer = redir.URL
	})

	// Direct fetch to a different loopback port (secret) is blocked.
	if pic, err := g.p.fetchPicture(t.Context(), secret.URL+"/avatar.png"); err == nil || pic != nil {
		t.Fatalf("direct loopback fetch = (%v, %v), want error", pic, err)
	}
	if secretHits.Load() != 0 {
		t.Fatalf("secret server hit %d times on direct fetch, want 0", secretHits.Load())
	}

	// Redirect from issuer origin to a different loopback server is blocked.
	if pic, err := g.p.fetchPicture(t.Context(), redir.URL+"/redirect"); err == nil || pic != nil {
		t.Fatalf("redirect to loopback = (%v, %v), want error", pic, err)
	}
	if redirHits.Load() != 1 || secretHits.Load() != 0 {
		t.Fatalf("redirHits=%d secretHits=%d, want 1 and 0", redirHits.Load(), secretHits.Load())
	}

	// Injected Deps.HTTP != nil remains intact for callers/tests.
	injected, err := New(Config{
		Issuer:      "https://idp.example",
		ClientID:    "cid",
		RedirectURL: "https://api.example/callback",
		FrontendURL: frontend,
	}, Deps{
		Sessions: g.sessions,
		States:   g.states,
		Clock:    g.clock,
		HTTP:     secret.Client(),
	})
	if err != nil {
		t.Fatal(err)
	}
	pic, err := injected.fetchPicture(t.Context(), secret.URL+"/avatar.png")
	if err != nil || pic == nil || string(pic.Data) != string(pngBytes) {
		t.Fatalf("injected HTTP client fetch = (%+v, %v), want pngBytes", pic, err)
	}
}
