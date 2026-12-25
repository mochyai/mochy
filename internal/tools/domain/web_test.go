package domain

import (
	"strings"
	"testing"
)

// Port of web_test.go TestValidateWebFetchURL: a URL is checked before any
// fetch, whichever fetcher serves it. A single-label host is left to the
// fetcher: the direct one's dial guard judges what it resolves to.
func TestFetchURL(t *testing.T) {
	for _, tc := range []struct{ name, raw, want, err string }{
		{"https", "https://example.com/page", "https://example.com/page", ""},
		{"http upgraded", "http://example.com/", "https://example.com/", ""},
		{"too long", "https://e.com/" + strings.Repeat("a", MaxFetchURL), "", "exceeds maximum length of 2000"},
		{"unparseable", "://nope", "", "could not be parsed"},
		{"no host", "https:///a", "", "could not be parsed"},
		{"ftp scheme", "ftp://example.com/file", "", "Only http and https URLs are allowed."},
		{"file scheme", "file://localhost/etc/passwd", "", "Only http and https URLs are allowed."},
		{"gopher scheme", "gopher://example.com/", "", "Only http and https URLs are allowed."},
		{"credentials", "https://user:s3cretpass@example.com", "", "embedded credentials"},
		{"loopback", "http://127.0.0.1/admin", "", "Private/loopback addresses are not allowed."},
		{"loopback v6", "http://[::1]/", "", "Private/loopback"},
		{"private", "http://10.0.0.5/", "", "Private/loopback"},
		{"cgnat deferred to dial guard", "https://100.64.0.1/internal", "https://100.64.0.1/internal", ""},
		{"metadata", "http://100.100.100.200/latest/meta-data/", "", "Private/loopback"},
		{"link-local", "http://169.254.169.254/latest/meta-data/", "", "Private/loopback"},
		{"nat64 loopback", "http://[64:ff9b::7f00:1]/", "", "Private/loopback"},
		{"public ip", "http://93.184.216.34/", "https://93.184.216.34/", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := FetchURL(tc.raw)
			if tc.err == "" && (err != nil || got != tc.want) || tc.err != "" && (err == nil || !strings.Contains(err.Error(), tc.err)) {
				t.Fatalf("FetchURL(%q) = %q, %v", tc.raw, got, err)
			}
			if err != nil && strings.Contains(err.Error(), "s3cretpass") {
				t.Fatalf("FetchURL(%q) leaked password in error: %v", tc.raw, err)
			}
		})
	}

	// Scheme-rejected URLs with credentials must also redact the password.
	if _, err := FetchURL("ftp://alice:topsecret@example.com/f"); err == nil || strings.Contains(err.Error(), "topsecret") {
		t.Fatalf("FetchURL ftp with credentials leaked password or succeeded: %v", err)
	}
}
