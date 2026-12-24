package httpkit_test

import (
	"net/http"
	"net/http/httptest"
	"net/netip"
	"testing"

	"github.com/mochyai/mochy/internal/httpkit"
)

func TestParseTrustedProxies(t *testing.T) {
	got, err := httpkit.ParseTrustedProxies([]string{"10.0.0.0/8", " 2001:db8::/32 ", "172.16.0.5/16"})
	if err != nil {
		t.Fatalf("ParseTrustedProxies: %v", err)
	}
	if len(got) != 3 {
		t.Fatalf("len = %d, want 3", len(got))
	}
	if got[2].String() != "172.16.0.0/16" {
		t.Errorf("masked prefix = %q, want 172.16.0.0/16", got[2])
	}
	if !got.Contains(netip.MustParseAddr("::ffff:10.1.2.3")) {
		t.Error("expected IPv4-mapped IPv6 address to match IPv4 CIDR")
	}
	if got.Contains(netip.Addr{}) {
		t.Error("invalid addr must not match")
	}

	for _, bad := range [][]string{{"10.0.0.1"}, {"proxy.example"}, {""}} {
		if _, err := httpkit.ParseTrustedProxies(bad); err == nil {
			t.Errorf("ParseTrustedProxies(%q) = nil, want error", bad)
		}
	}
}

func TestTrustedProxiesClientAddrAndIP(t *testing.T) {
	proxies, err := httpkit.ParseTrustedProxies([]string{"10.0.0.0/8", "172.16.0.0/16", "2001:db8::/32"})
	if err != nil {
		t.Fatal(err)
	}

	cases := []struct {
		name     string
		proxies  httpkit.TrustedProxies
		remote   string
		headers  http.Header
		wantAddr string
		wantIP   string
		wantErr  bool
	}{
		{
			name:     "empty proxies ignores forwarded headers",
			proxies:  nil,
			remote:   "10.1.2.3:443",
			headers:  http.Header{"X-Forwarded-For": {"203.0.113.9"}, "Cf-Connecting-Ip": {"203.0.113.8"}},
			wantAddr: "10.1.2.3",
			wantIP:   "10.1.2.3",
		},
		{
			name:     "untrusted peer ignores forwarded headers",
			proxies:  proxies,
			remote:   "198.51.100.4:443",
			headers:  http.Header{"X-Forwarded-For": {"203.0.113.9"}, "X-Real-Ip": {"203.0.113.8"}, "Cf-Connecting-Ip": {"203.0.113.7"}},
			wantAddr: "198.51.100.4",
			wantIP:   "198.51.100.4",
		},
		{
			name:     "trusted peer peels X-Forwarded-For right-to-left",
			proxies:  proxies,
			remote:   "172.16.0.2:443",
			headers:  http.Header{"X-Forwarded-For": {"198.51.100.1, 203.0.113.9, 172.16.0.1"}},
			wantAddr: "203.0.113.9",
			wantIP:   "203.0.113.9",
		},
		{
			name:     "trusted peer ignores forged garbage to the left of real client in XFF",
			proxies:  proxies,
			remote:   "172.16.0.2:443",
			headers:  http.Header{"X-Forwarded-For": {"forged, 203.0.113.9, 10.0.0.1"}},
			wantAddr: "203.0.113.9",
			wantIP:   "203.0.113.9",
		},
		{
			name:     "multiple X-Forwarded-For header lines are peeled in order",
			proxies:  proxies,
			remote:   "172.16.0.2:443",
			headers:  http.Header{"X-Forwarded-For": {"203.0.113.9", "10.0.0.1"}},
			wantAddr: "203.0.113.9",
			wantIP:   "203.0.113.9",
		},
		{
			name:     "all-trusted X-Forwarded-For returns leftmost hop",
			proxies:  proxies,
			remote:   "172.16.0.2:443",
			headers:  http.Header{"X-Forwarded-For": {"10.0.0.2, 172.16.0.1"}},
			wantAddr: "10.0.0.2",
			wantIP:   "10.0.0.2",
		},
		{
			name:     "IPv4-mapped IPv6 peer and hops unmap cleanly",
			proxies:  proxies,
			remote:   "[::ffff:10.1.2.3]:443",
			headers:  http.Header{"X-Forwarded-For": {"::ffff:203.0.113.9, ::ffff:172.16.0.1"}},
			wantAddr: "203.0.113.9",
			wantIP:   "203.0.113.9",
		},
		{
			name:     "X-Real-IP used when X-Forwarded-For is absent",
			proxies:  proxies,
			remote:   "10.1.2.3:443",
			headers:  http.Header{"X-Real-Ip": {"203.0.113.10"}, "Cf-Connecting-Ip": {"203.0.113.11"}},
			wantAddr: "203.0.113.10",
			wantIP:   "203.0.113.10",
		},
		{
			name:     "CF-Connecting-IP used when XFF and X-Real-IP are absent",
			proxies:  proxies,
			remote:   "[2001:db8::1]:443",
			headers:  http.Header{"Cf-Connecting-Ip": {"203.0.113.9"}},
			wantAddr: "203.0.113.9",
			wantIP:   "203.0.113.9",
		},
		{
			name:     "trusted peer with no forwarded headers returns peer",
			proxies:  proxies,
			remote:   "10.1.2.3:443",
			wantAddr: "10.1.2.3",
			wantIP:   "10.1.2.3",
		},
		{
			name:    "malformed X-Forwarded-For errors on ClientAddr and falls back on ClientIP",
			proxies: proxies,
			remote:  "10.1.2.3:443",
			headers: http.Header{"X-Forwarded-For": {"not-an-ip"}},
			wantIP:  "10.1.2.3",
			wantErr: true,
		},
		{
			name:    "malformed X-Real-IP errors on ClientAddr and falls back on ClientIP",
			proxies: proxies,
			remote:  "10.1.2.3:443",
			headers: http.Header{"X-Real-Ip": {"not-an-ip"}},
			wantIP:  "10.1.2.3",
			wantErr: true,
		},
		{
			name:    "malformed CF-Connecting-IP errors on ClientAddr and falls back on ClientIP",
			proxies: proxies,
			remote:  "10.1.2.3:443",
			headers: http.Header{"Cf-Connecting-Ip": {"not an ip"}},
			wantIP:  "10.1.2.3",
			wantErr: true,
		},
		{
			name:    "malformed RemoteAddr errors on ClientAddr and falls back on ClientIP",
			proxies: proxies,
			remote:  "bogus",
			headers: http.Header{"Cf-Connecting-Ip": {"203.0.113.9"}},
			wantIP:  "bogus",
			wantErr: true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := httptest.NewRequest(http.MethodGet, "/", nil)
			r.RemoteAddr = tc.remote
			for k, vs := range tc.headers {
				r.Header[k] = vs
			}
			addr, err := tc.proxies.ClientAddr(r)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("ClientAddr = %v, want error", addr)
				}
			} else {
				if err != nil {
					t.Fatalf("ClientAddr error: %v", err)
				}
				if addr.String() != tc.wantAddr {
					t.Errorf("ClientAddr = %q, want %q", addr.String(), tc.wantAddr)
				}
			}
			if gotIP := tc.proxies.ClientIP(r); gotIP != tc.wantIP {
				t.Errorf("ClientIP = %q, want %q", gotIP, tc.wantIP)
			}
		})
	}
}
