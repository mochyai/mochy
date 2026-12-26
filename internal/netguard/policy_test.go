package netguard

import (
	stdbase64 "encoding/base64"
	"errors"
	"net"
	"net/netip"
	"testing"
)

func TestPolicyClassifiesAddresses(t *testing.T) {
	cases := []struct {
		ip string
		// want: Policy{} (strict);
		// wantPrivate: Policy{AllowPrivate: true};
		// wantOpen: Policy{AllowPrivate: true, AllowLoopback: true}.
		want, wantPrivate, wantOpen string
	}{
		{"127.0.0.1", "loopback", "loopback", ""},
		{"127.255.0.9", "loopback", "loopback", ""},
		{"::1", "loopback", "loopback", ""},
		{"::ffff:127.0.0.1", "loopback", "loopback", ""},
		{"0.0.0.0", "unspecified", "unspecified", "unspecified"},
		{"::", "unspecified", "unspecified", "unspecified"},
		{"0.1.2.3", "this-network", "this-network", "this-network"},
		{"169.254.169.254", "link-local", "link-local", "link-local"},
		{"::ffff:169.254.169.254", "link-local", "link-local", "link-local"},
		{"fe80::1", "link-local", "link-local", "link-local"},
		{"100.100.100.200", "metadata", "metadata", "metadata"},
		{"fd00:ec2::254", "metadata", "metadata", "metadata"},
		{"224.0.0.1", "multicast", "multicast", "multicast"},
		{"ff02::1", "multicast", "multicast", "multicast"},
		{"255.255.255.255", "broadcast", "broadcast", "broadcast"},
		{"10.0.0.1", "private", "", ""},
		{"::ffff:10.1.2.3", "private", "", ""},
		{"172.16.0.1", "private", "", ""},
		{"172.31.255.255", "private", "", ""},
		{"192.168.1.1", "private", "", ""},
		{"100.64.0.1", "private", "", ""},
		{"100.127.255.255", "private", "", ""},
		{"fd12:3456::1", "private", "", ""},
		{"198.18.0.1", "private", "", ""},
		{"192.0.0.1", "reserved", "reserved", "reserved"},
		{"240.0.0.1", "reserved", "reserved", "reserved"},
		{"100::1", "reserved", "reserved", "reserved"},
		// IPv6 transition wrappers of refused IPv4 addresses.
		{"64:ff9b::7f00:1", "loopback", "loopback", ""},
		{"64:ff9b::a9fe:a9fe", "link-local", "link-local", "link-local"},
		{"64:ff9b::6464:64c8", "metadata", "metadata", "metadata"},
		{"64:ff9b::0a00:1", "private", "", ""},
		{"64:ff9b::0808:0808", "", "", ""},
		{"64:ff9b:1::a9fe:a9fe", "link-local", "link-local", "link-local"},
		{"64:ff9b:1::0808:0808", "private", "", ""},
		{"2002:7f00:1::", "loopback", "loopback", ""},
		{"2002:a9fe:a9fe::1", "link-local", "link-local", "link-local"},
		{"2002:6464:64c8::1", "metadata", "metadata", "metadata"},
		{"2002:0a00:0001::1", "private", "", ""},
		{"2002:0808:0808::1", "", "", ""},
		// Teredo (2001::/32): client IPv4 is bitwise-inverted in bytes 12..15.
		// ~169.254.169.254 = 0x56015601; ~127.0.0.1 = 0x80fffffe; ~8.8.8.8 = 0xf7f7f7f7.
		{"2001:0000:4136:e378:8000:63bf:5601:5601", "link-local", "link-local", "link-local"},
		{"2001:0000:4136:e378:8000:63bf:80ff:fffe", "loopback", "loopback", ""},
		{"2001:0000:a9fe:a9fe:8000:63bf:f7f7:f7f7", "link-local", "link-local", "link-local"},
		{"2001:0000:4136:e378:8000:63bf:f7f7:f7f7", "", "", ""},
		// Deprecated IPv4-compatible IPv6 (::/96).
		{"::7f00:1", "loopback", "loopback", "reserved"},
		{"::a9fe:a9fe", "link-local", "link-local", "link-local"},
		// Public unicast (including RFC 5737 / RFC 3849 test addresses).
		{"8.8.8.8", "", "", ""},
		{"172.32.0.1", "", "", ""},
		{"100.128.0.1", "", "", ""},
		{"203.0.113.7", "", "", ""},
		{"2606:4700::1111", "", "", ""},
		{"2001:db8::1", "", "", ""},
	}
	for _, tc := range cases {
		ip := net.ParseIP(tc.ip)
		if ip == nil {
			t.Fatalf("bad test IP %q", tc.ip)
		}
		if got := (Policy{}).refusal(ip); got != tc.want {
			t.Errorf("Policy{}.refusal(%s) = %q, want %q", tc.ip, got, tc.want)
		}
		if got := (Policy{AllowPrivate: true}).refusal(ip); got != tc.wantPrivate {
			t.Errorf("Policy{AllowPrivate}.refusal(%s) = %q, want %q", tc.ip, got, tc.wantPrivate)
		}
		if got := (Policy{AllowPrivate: true, AllowLoopback: true}).refusal(ip); got != tc.wantOpen {
			t.Errorf("Policy{AllowPrivate,AllowLoopback}.refusal(%s) = %q, want %q", tc.ip, got, tc.wantOpen)
		}
		addr := netip.MustParseAddr(tc.ip)
		err := (Policy{}).CheckAddr(addr)
		if (tc.want != "") != (err != nil) {
			t.Errorf("Policy{}.CheckAddr(%s) = %v, want refused=%v", tc.ip, err, tc.want != "")
		}
		if err != nil {
			var b interface{ Blocked() bool }
			if !errors.As(err, &b) || !b.Blocked() {
				t.Errorf("CheckAddr(%s) error %v does not implement Blocked()", tc.ip, err)
			}
		}
	}
	if err := (Policy{AllowPrivate: true, AllowLoopback: true}).CheckAddr(netip.Addr{}); err == nil {
		t.Error("CheckAddr(invalid) = nil, want error")
	}
}

func TestBase64MatchesStdlib(t *testing.T) {
	for _, s := range []string{"", "a", "ab", "abc", "abcd", "user:pässwörd", "u:"} {
		if got, want := base64(s), stdbase64.StdEncoding.EncodeToString([]byte(s)); got != want {
			t.Errorf("base64(%q) = %q, want %q", s, got, want)
		}
	}
}
