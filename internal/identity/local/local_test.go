package local_test

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/mochyai/mochy/internal/identity"
	"github.com/mochyai/mochy/internal/identity/identitytest"
	"github.com/mochyai/mochy/internal/identity/local"
	"github.com/mochyai/mochy/internal/testkit/contract"
)

func request(remote, host string) *http.Request {
	r := httptest.NewRequest(http.MethodGet, "http://localhost/api/me", nil)
	r.RemoteAddr, r.Host = remote, host
	return r
}

func TestContract(t *testing.T) {
	identitytest.Run(t, func(t *testing.T) identitytest.Env {
		p := local.New()
		tok := p.LaunchToken().Reveal()
		stale := local.New().LaunchToken().Reveal()
		withTok := func(remote, host, tok string) func(*testing.T) *http.Request {
			return func(*testing.T) *http.Request {
				r := request(remote, host)
				r.Header.Set("Authorization", "Bearer "+tok)
				return r
			}
		}
		return identitytest.Env{
			Provider: p,
			NotApplicable: contract.NotApplicable{
				"Other":  "each process has its own launch token; TestContractSharedToken covers a shared one",
				"Break":  "the token is compared in memory; there is no backend to lose",
				"Stall":  "the token is compared in memory; no call can block",
				"Expire": "the launch token is valid for the life of the process",
				"Logout": "one token per process; there is no session to end",
				"Routes": "the launch token is handed over out of band; there is no login route",
				"Logs":   "the provider logs nothing",
			},
			Request: func() *http.Request { return request("127.0.0.1:50000", "localhost:8080") },
			Issue:   func(*testing.T) string { return tok },
			Invalid: map[string]func(*testing.T) *http.Request{
				"lan source":             withTok("192.168.1.5:50000", "localhost:8080", tok),
				"public ipv6 source":     withTok("[2001:db8::1]:50000", "localhost", tok),
				"empty source":           withTok("", "localhost", tok),
				"rebinding host":         withTok("127.0.0.1:50000", "evil.example:8080", tok),
				"localhost subdomain":    withTok("127.0.0.1:50000", "localhost.evil.example", tok),
				"non-loopback ipv6 host": withTok("127.0.0.1:50000", "[2001:db8::1]:8080", tok),
				"empty host":             withTok("127.0.0.1:50000", "", tok),
				"token from restart":     withTok("127.0.0.1:50000", "localhost:8080", stale),
				"token with suffix":      withTok("127.0.0.1:50000", "localhost:8080", tok+"x"),
				"token in wrong slot":    withTok("127.0.0.1:50000", "localhost:8080", "x "+tok),
				"token prefix only":      withTok("127.0.0.1:50000", "localhost:8080", tok[:len(tok)-1]),
				"empty bearer":           withTok("127.0.0.1:50000", "localhost:8080", "")},
			Secrets: []string{tok, stale},
		}
	})
}

func TestAccepted(t *testing.T) {
	p := local.New()
	tok := p.LaunchToken().Reveal()
	tests := []struct {
		name, remote, host, auth string
	}{
		{"ipv4 loopback, port", "127.0.0.1:1", "localhost:8080", "Bearer " + tok},
		{"other 127/8 source", "127.0.0.2:1", "127.0.0.1:8080", "Bearer " + tok},
		{"ipv6 loopback source", "[::1]:1", "localhost", "Bearer " + tok},
		{"ipv6 loopback host with port", "[::1]:1", "[::1]:8080", "Bearer " + tok},
		{"ipv6 loopback host bracketed", "[::1]:1", "[::1]", "Bearer " + tok},
		{"ipv6 loopback host bare", "127.0.0.1:1", "::1", "Bearer " + tok},
		{"ipv4-mapped loopback", "[::ffff:127.0.0.1]:1", "localhost", "Bearer " + tok},
		{"host without port", "127.0.0.1:1", "127.0.0.1", "Bearer " + tok},
		{"host case", "127.0.0.1:1", "LocalHost:1", "Bearer " + tok},
		{"scheme case", "127.0.0.1:1", "localhost", "bearer " + tok},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := request(tt.remote, tt.host)
			r.Header.Set("Authorization", tt.auth)
			ext, err := p.Authenticate(context.Background(), r)
			if err != nil {
				t.Fatalf("Authenticate: %v", err)
			}
			if ext != p.External() || ext.Issuer != local.Issuer || ext.Subject != local.Subject {
				t.Fatalf("got %+v, want %+v", ext, p.External())
			}
			if !ext.Expires.IsZero() || ext.SessionID != "" {
				t.Fatalf("launch credential must carry no expiry or session: %+v", ext)
			}
		})
	}
}

func TestCancelledBeforeChecks(t *testing.T) {
	p := local.New()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := p.Authenticate(ctx, request("192.168.1.5:1", "evil.example"))
	if !errors.Is(err, identity.ErrUndetermined) || errors.Is(err, identity.ErrRejected) {
		t.Fatalf("got %v, want only ErrUndetermined", err)
	}
}

func TestTokenNotPrinted(t *testing.T) {
	p := local.New()
	tok := p.LaunchToken().Reveal()
	if len(tok) < 26 {
		t.Fatalf("launch token %d chars, want at least 128 bits", len(tok))
	}
	for _, s := range []string{fmt.Sprintf("%v", p), fmt.Sprintf("%+v", p), fmt.Sprintf("%#v", p), fmt.Sprintf("%+v", p.External())} {
		if strings.Contains(s, tok) {
			t.Fatalf("formatted provider leaks the launch token: %s", s)
		}
	}
	if p.ID() != "local" || p.Routes() != nil {
		t.Fatalf("ID %q Routes %v, want local and nil", p.ID(), p.Routes())
	}
}

func TestWithToken(t *testing.T) {
	shared := strings.Repeat("a", local.MinTokenLen)
	tests := []struct {
		name    string
		tok     string
		wantErr error
	}{
		{"min length", shared, nil},
		{"longer", shared + "bcd", nil},
		{"one short", shared[1:], local.ErrWeakToken},
		{"empty", "", local.ErrWeakToken},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			p, err := local.WithToken(tc.tok)
			if !errors.Is(err, tc.wantErr) {
				t.Fatalf("WithToken err = %v, want %v", err, tc.wantErr)
			}
			if err != nil {
				return
			}
			if p.LaunchToken().Reveal() != tc.tok {
				t.Fatal("LaunchToken is not the given token")
			}
		})
	}
}

// Two processes given the same token accept each other's credential.
func TestWithTokenShared(t *testing.T) {
	tok := strings.Repeat("s", local.MinTokenLen)
	a, _ := local.WithToken(tok)
	b, _ := local.WithToken(tok)
	r := request("127.0.0.1:50000", "localhost:8080")
	r.AddCookie(&http.Cookie{Name: local.CookieName, Value: a.LaunchToken().Reveal()})
	if _, err := b.Authenticate(context.Background(), r); err != nil {
		t.Fatalf("b rejected a's cookie: %v", err)
	}
	other := local.New()
	if _, err := other.Authenticate(context.Background(), r); !errors.Is(err, identity.ErrRejected) {
		t.Fatalf("a generated token accepted a shared one: %v", err)
	}
}

func TestBootIDUniqueAcrossRestarts(t *testing.T) {
	tok := strings.Repeat("b", local.MinTokenLen)
	a, err := local.WithToken(tok)
	if err != nil {
		t.Fatal(err)
	}
	b, err := local.WithToken(tok)
	if err != nil {
		t.Fatal(err)
	}
	if a.BootID() == "" || b.BootID() == "" {
		t.Fatal("BootID must be non-empty")
	}
	if a.BootID() == b.BootID() {
		t.Fatalf("distinct process instances with same WithToken shared BootID %q", a.BootID())
	}
	if len(a.BootID()) < 26 {
		t.Fatalf("BootID %q shorter than 128 bits", a.BootID())
	}
}

// Two processes given one token are the contract's two instances. A
// supplied token survives restart by design (D-id-38), so local_only's
// restart case is replaced by a token this deployment never issued.
func TestContractSharedToken(t *testing.T) {
	identitytest.Run(t, func(t *testing.T) identitytest.Env {
		tok := strings.Repeat("k", local.MinTokenLen)
		p, _ := local.WithToken(tok)
		other, _ := local.WithToken(tok)
		stale := local.New().LaunchToken().Reveal()
		return identitytest.Env{
			Provider: p,
			Other:    other,
			NotApplicable: contract.NotApplicable{
				"Break":  "the token is compared in memory; there is no backend to lose",
				"Stall":  "the token is compared in memory; no call can block",
				"Expire": "the launch token is valid for the life of the process",
				"Logout": "one token per process; there is no session to end",
				"Routes": "the launch token is handed over out of band; there is no login route",
				"Logs":   "the provider logs nothing",
			},
			Request: func() *http.Request { return request("127.0.0.1:50000", "localhost:8080") },
			Issue:   func(*testing.T) string { return tok },
			Invalid: map[string]func(*testing.T) *http.Request{"token not of this deployment": func(*testing.T) *http.Request {
				r := request("127.0.0.1:50000", "localhost:8080")
				r.Header.Set("Authorization", "Bearer "+stale)
				return r
			}},
			Secrets: []string{tok, stale},
		}
	})
}
