package domain

import (
	"errors"
	"net/http"
	"strings"
	"testing"

	"github.com/mochyai/mochy/internal/kernel"
)

var limits = Guard{MaxRequestBytes: 1 << 20, MaxHeaderBytes: 1 << 10}

func check(t *testing.T, g Guard, bound, method, target string, header http.Header) error {
	t.Helper()
	if _, err := g.ParseBound(bound); err != nil {
		t.Fatalf("parse %s: %v", bound, err)
	}
	return g.Check(Request{Method: method, URL: target, Bound: bound, Header: header})
}

// Old TestCheck_KeepsRequestsWithinBaseURL: scheme and host compare
// case-insensitively, the path by segment, dot segments decoded; userinfo,
// a fragment or another port leave the bound.
func TestCheck_KeepsRequestsWithinBaseURL(t *testing.T) {
	base := "https://api.example.com/v1"
	for _, ok := range []string{"https://api.example.com/v1", "https://api.example.com/v1/chat/completions",
		"https://API.example.com/v1/models?x=1", "HTTPS://api.example.com/v1/chat"} {
		if err := check(t, limits, base, http.MethodPost, ok, nil); err != nil {
			t.Errorf("%s: %v", ok, err)
		}
	}
	for _, bad := range []string{
		"https://evil.example/v1/chat",
		"https://api.example.com/v10/chat",
		"https://api.example.com/v1/../admin",
		"https://api.example.com/v1/%2e%2e/admin",
		"https://api.example.com/v1/./chat",
		"https://api.example.com:8443/v1/chat",
		"https://user@api.example.com/v1/chat",
		"https://api.example.com/v1/chat#frag",
		"http://api.example.com/v1/chat",
		"/v1/chat",
	} {
		if err := check(t, limits, base, http.MethodPost, bad, nil); !blocked(err) {
			t.Errorf("%s: err = %v, want a Blocked refusal", bad, err)
		}
	}
	// An empty base path allows any path on the host.
	if err := check(t, limits, "https://api.example.com", http.MethodGet, "https://api.example.com/anything", nil); err != nil {
		t.Errorf("host-only bound: %v", err)
	}
}

// Old TestParseBaseURL_RejectsMalformed.
func TestParseBaseURL_RejectsMalformed(t *testing.T) {
	for _, bad := range []string{"", "/v1", "ftp://api.example.com", "https://api.example.com/v1?key=1",
		"https://user@api.example.com", "http://[::1"} {
		if _, err := limits.ParseBound(bad); !blocked(err) {
			t.Errorf("%q: err = %v, want a Blocked refusal", bad, err)
		}
	}
	if err := limits.Check(Request{Method: http.MethodGet, URL: "https://api.example.com/v1"}); !blocked(err) {
		t.Errorf("no bound: err = %v", err)
	}
}

// Old TestCheck_MethodsAndLimits: CONNECT, TRACE and a method that is not
// a token are refused; the body and the headers sent are bounded; a CR or
// LF in a header is refused; hop-by-hop headers are not counted.
func TestCheck_MethodsAndLimits(t *testing.T) {
	base := "https://api.example.com/v1"
	for _, m := range []string{http.MethodConnect, http.MethodTrace, "GET POST", "PO(ST", "", "PÖST"} {
		if err := check(t, limits, base, m, base+"/chat", nil); !blocked(err) {
			t.Errorf("method %q: err = %v", m, err)
		}
	}
	big := Request{Method: http.MethodPost, URL: base + "/chat", Bound: base, Body: []byte(strings.Repeat("x", 2<<20))}
	if err := limits.Check(big); !blocked(err) {
		t.Error("oversized body: expected refusal")
	}
	if err := check(t, limits, base, http.MethodPost, base+"/chat", http.Header{"X-Big": {strings.Repeat("v", 2<<10)}}); !blocked(err) {
		t.Error("oversized headers: expected refusal")
	}
	for _, h := range []http.Header{{"X-Test": {"ok\r\nbad"}}, {"X-Test\nInjected": {"v"}}} {
		var e *Error
		if err := check(t, limits, base, http.MethodPost, base+"/chat", h); !errors.As(err, &e) || e.Reason != ReasonForbiddenHeader {
			t.Errorf("%v: err = %v, want forbidden_header", h, err)
		}
	}
	// The credential is part of what is sent: its bytes count and its
	// value is checked like any header.
	auth := Request{Method: http.MethodPost, URL: base + "/chat", Bound: base,
		Auth: Auth{Header: "Authorization", Prefix: "Bearer ", Value: kernel.NewSecret("k\r\nX-Evil: 1")}}
	if err := limits.Check(auth); !blocked(err) {
		t.Error("credential with a newline: expected refusal")
	}
	if err := check(t, limits, base, http.MethodPost, base+"/chat", http.Header{"Connection": {strings.Repeat("v", 2<<10)}}); err != nil {
		t.Errorf("hop header counted: %v", err)
	}
}

// Old TestCleanHeader_DropsHopHeadersAndCopies.
func TestCleanHeader_DropsHopHeadersAndCopies(t *testing.T) {
	in := http.Header{"Authorization": {"Bearer k"}, "Connection": {"close"}, "Transfer-Encoding": {"chunked"}, "content-length": {"5"}}
	out := CleanHeader(in)
	if len(out) != 1 || out.Get("Authorization") != "Bearer k" {
		t.Fatalf("clean = %v", out)
	}
	out["Authorization"][0] = "changed"
	if in.Get("Authorization") != "Bearer k" {
		t.Fatal("CleanHeader must copy values")
	}
}

// Old TestCheck_PlainHTTP: without AnyHTTP (the browser) plain http goes
// to loopback only; with it (the computer) anywhere, its own LAN included.
func TestCheck_PlainHTTP(t *testing.T) {
	for _, local := range []string{"http://localhost:11434", "http://127.0.0.1:8080", "http://[::1]:8080", "http://LOCALHOST:1"} {
		if err := check(t, limits, local, http.MethodPost, local+"/v1/chat", nil); err != nil {
			t.Errorf("loopback %s: %v", local, err)
		}
	}
	var e *Error
	if _, err := limits.ParseBound("http://192.168.1.20:8000/v1"); !errors.As(err, &e) || e.Reason != ReasonMixedContent {
		t.Errorf("a browser must not reach the LAN over plain http: %v", err)
	}
	lan := Guard{AnyHTTP: true, MaxRequestBytes: 1 << 20, MaxHeaderBytes: 1 << 10}
	if err := check(t, lan, "http://192.168.1.20:8000/v1", http.MethodPost, "http://192.168.1.20:8000/v1/chat", nil); err != nil {
		t.Errorf("computer to its LAN: %v", err)
	}
}

func TestCheckBrowserHeaderAndGuardFlag(t *testing.T) {
	t.Parallel()
	base := "https://api.example.com/v1"
	browserGuard := Guard{BrowserForbidden: true, MaxRequestBytes: 1 << 20, MaxHeaderBytes: 1 << 10}

	forbidden := []string{
		"Accept-Charset", "accept-charset",
		"Accept-Encoding", "ACCEPT-ENCODING",
		"Access-Control-Request-Headers",
		"Access-Control-Request-Method",
		"Connection", "connection",
		"Content-Length", "content-length",
		"Cookie", "cookie",
		"Cookie2",
		"Date",
		"DNT", "dnt",
		"Expect",
		"Host", "HOST",
		"Keep-Alive",
		"Origin", "origin",
		"Permissions-Policy",
		"Referer",
		"Set-Cookie",
		"TE", "te",
		"Trailer",
		"Transfer-Encoding",
		"Upgrade",
		"Via",
		"Proxy-Authorization", "proxy-custom",
		"Sec-Fetch-Mode", "sec-ch-ua", "SEC-Custom",
	}
	for _, name := range forbidden {
		h := http.Header{name: {"v"}}
		var e *Error
		if err := CheckBrowserHeader(h); !errors.As(err, &e) || e.Reason != ReasonForbiddenHeader || !blocked(err) {
			t.Errorf("CheckBrowserHeader(%q) = %v, want blocked ReasonForbiddenHeader", name, err)
		}
		if err := check(t, browserGuard, base, http.MethodPost, base+"/chat", h); !errors.As(err, &e) || e.Reason != ReasonForbiddenHeader || !blocked(err) {
			t.Errorf("browserGuard.Check(%q) = %v, want blocked ReasonForbiddenHeader", name, err)
		}
	}

	// Auth applying a browser-forbidden header is also refused.
	authForbidden := Request{
		Method: http.MethodPost,
		URL:    base + "/chat",
		Bound:  base,
		Auth:   Auth{Header: "Cookie", Value: kernel.NewSecret("sid=1")},
	}
	var e *Error
	if err := browserGuard.Check(authForbidden); !errors.As(err, &e) || e.Reason != ReasonForbiddenHeader {
		t.Errorf("browserGuard.Check(Cookie auth) = %v, want ReasonForbiddenHeader", err)
	}

	// Method-override headers targeting CONNECT/TRACE/TRACK are refused per WHATWG Fetch.
	for _, hdr := range []http.Header{
		{"X-HTTP-Method": {"CONNECT"}},
		{"X-HTTP-Method-Override": {"trace"}},
		{"x-method-override": {"POST, Track"}},
	} {
		var e *Error
		if err := CheckBrowserHeader(hdr); !errors.As(err, &e) || e.Reason != ReasonForbiddenHeader || !blocked(err) {
			t.Errorf("CheckBrowserHeader(%v) = %v, want blocked ReasonForbiddenHeader", hdr, err)
		}
		if err := check(t, browserGuard, base, http.MethodPost, base+"/chat", hdr); !errors.As(err, &e) || e.Reason != ReasonForbiddenHeader || !blocked(err) {
			t.Errorf("browserGuard.Check(%v) = %v, want blocked ReasonForbiddenHeader", hdr, err)
		}
	}

	// Explicitly allowed headers pass under BrowserForbidden.
	allowed := http.Header{
		"User-Agent":   {"mochy-test/1.0"},
		"HTTP-Referer": {"https://app.example.com"},
		"Anthropic-Dangerous-Direct-Browser-Access": {"true"},
		"Content-Type":           {"application/json"},
		"X-Api-Key":              {"k"},
		"X-HTTP-Method-Override": {"PUT"},
	}
	if err := CheckBrowserHeader(allowed); err != nil {
		t.Errorf("CheckBrowserHeader(allowed) = %v, want nil", err)
	}
	if err := check(t, browserGuard, base, http.MethodPost, base+"/chat", allowed); err != nil {
		t.Errorf("browserGuard.Check(allowed) = %v, want nil", err)
	}
}

// blocked: a refusal that proves nothing was sent.
func blocked(err error) bool {
	var e *Error
	return errors.As(err, &e) && e.Kind == KindBlocked && !e.MaybeSent
}
