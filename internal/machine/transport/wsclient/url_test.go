package wsclient

import (
	"crypto/ed25519"
	"strings"
	"testing"
)

func TestNormalizeServer(t *testing.T) {
	valid := []struct {
		in   string
		want string
	}{
		{"https://mochy.example.com", "https://mochy.example.com"},
		{"  https://mochy.example.com/  ", "https://mochy.example.com"},
		{"https://mochy.example.com///", "https://mochy.example.com"},
		{"https://mochy.example.com/api", "https://mochy.example.com"},
		{"https://mochy.example.com/api/", "https://mochy.example.com"},
		{"https://mochy.example.com/sub/api/", "https://mochy.example.com/sub"},
		{"https://mochy.example.com:8443/sub/", "https://mochy.example.com:8443/sub"},
		{"http://localhost:8080/", "http://localhost:8080"},
		{"http://127.0.0.1:8080/api/", "http://127.0.0.1:8080"},
		{"http://[::1]:8080/", "http://[::1]:8080"},
	}
	for _, tc := range valid {
		got, err := NormalizeServer(tc.in)
		if err != nil {
			t.Errorf("NormalizeServer(%q) unexpected error: %v", tc.in, err)
			continue
		}
		if got != tc.want {
			t.Errorf("NormalizeServer(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}

	invalid := []struct {
		name string
		in   string
		want string
	}{
		{"empty", "", "invalid"},
		{"no scheme", "mochy.example.com", "invalid"},
		{"empty host", "https:///api", "invalid"},
		{"empty hostname", "https://:8443", "invalid"},
		{"non-loopback http", "http://mochy.example.com", "https"},
		{"ftp scheme", "ftp://mochy.example.com", "https://"},
		{"userinfo", "https://user:pass@mochy.example.com", "invalid"},
		{"query", "https://mochy.example.com?foo=bar", "invalid"},
		{"empty query", "https://mochy.example.com?", "invalid"},
		{"fragment", "https://mochy.example.com#frag", "invalid"},
	}
	for _, tc := range invalid {
		t.Run(tc.name, func(t *testing.T) {
			got, err := NormalizeServer(tc.in)
			if err == nil {
				t.Fatalf("NormalizeServer(%q) = %q, want error containing %q", tc.in, got, tc.want)
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("NormalizeServer(%q) err = %q, want %q", tc.in, err.Error(), tc.want)
			}
		})
	}
}

func TestAPIURLAndWSURL(t *testing.T) {
	if got := APIURL("https://mochy.example.com", "/machine/v1/connect"); got != "https://mochy.example.com/api/machine/v1/connect" {
		t.Fatalf("APIURL = %q", got)
	}
	if got := WSURL("https://mochy.example.com", "/machine/v1/connect"); got != "wss://mochy.example.com/api/machine/v1/connect" {
		t.Fatalf("WSURL https = %q", got)
	}
	if got := WSURL("http://127.0.0.1:8080", "/machine/v1/connect"); got != "ws://127.0.0.1:8080/api/machine/v1/connect" {
		t.Fatalf("WSURL http = %q", got)
	}
}

func TestNewKey(t *testing.T) {
	k1, err := NewKey()
	if err != nil {
		t.Fatal(err)
	}
	k2, err := NewKey()
	if err != nil {
		t.Fatal(err)
	}
	if len(k1) != ed25519.PrivateKeySize || len(k2) != ed25519.PrivateKeySize {
		t.Fatalf("unexpected key sizes: %d, %d", len(k1), len(k2))
	}
	if k1.Equal(k2) {
		t.Fatal("two fresh keys must not be equal")
	}
}
