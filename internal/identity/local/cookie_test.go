package local_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/mochyai/mochy/internal/identity"
	"github.com/mochyai/mochy/internal/identity/local"
)

// grantCookie is the cookie Grant sets on a direct local request.
func grantCookie(t *testing.T, p *local.Provider) *http.Cookie {
	t.Helper()
	w := httptest.NewRecorder()
	if err := p.Grant(w, request("127.0.0.1:1", "127.0.0.1:52538")); err != nil {
		t.Fatal(err)
	}
	cs := w.Result().Cookies()
	if len(cs) != 1 || cs[0].Name != local.CookieName {
		t.Fatalf("cookies %v", cs)
	}
	return cs[0]
}

// TestCookieDirectLocal ports TestIsDirectLocalRequest onto the launch
// cookie: loopback, an allowed Host and a same-origin page authenticate;
// a remote peer, a rebinding Host or an Origin that is not this server's
// own are ErrRejected even with the cookie. The browser rule's own matrix
// (null origin, fetch metadata) is identity.TestSameOrigin.
func TestCookieDirectLocal(t *testing.T) {
	p := local.New()
	c := grantCookie(t, p)
	cases := []struct {
		name, remote, host string
		header             map[string]string
		ok                 bool
	}{
		{"loopback no origin", "127.0.0.1:5000", "127.0.0.1:52538", nil, true},
		{"ipv6 loopback", "[::1]:5000", "localhost:52538", nil, true},
		{"ipv6 loopback host", "[::1]:5000", "[::1]:52538",
			map[string]string{"Origin": "http://[::1]:52538", "Sec-Fetch-Site": "same-origin"}, true},
		{"own origin", "127.0.0.1:5000", "localhost:52538",
			map[string]string{"Origin": "http://localhost:52538", "Sec-Fetch-Site": "same-origin"}, true},
		{"remote peer", "10.0.0.2:5000", "127.0.0.1:52538", nil, false},
		{"dns rebinding host", "127.0.0.1:5000", "evil.example:52538", nil, false},
		{"cross-site origin", "127.0.0.1:5000", "127.0.0.1:52538", map[string]string{"Origin": "https://evil.example"}, false},
		{"other local origin", "127.0.0.1:5000", "localhost:52538", map[string]string{"Origin": "http://localhost:5173"}, false},
		{"malformed bearer wins", "127.0.0.1:5000", "127.0.0.1:52538", map[string]string{"Authorization": "Basic x"}, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := request(tc.remote, tc.host)
			r.AddCookie(c)
			for k, v := range tc.header {
				r.Header.Set(k, v)
			}
			ext, err := p.Authenticate(context.Background(), r)
			if tc.ok && (err != nil || ext != p.External()) {
				t.Fatalf("got %+v, %v; want accepted", ext, err)
			}
			if !tc.ok && !errors.Is(err, identity.ErrRejected) {
				t.Fatalf("got %v, want ErrRejected", err)
			}
		})
	}
}

func TestCookieFromRestartRejected(t *testing.T) {
	stale := grantCookie(t, local.New())
	r := request("127.0.0.1:1", "localhost")
	r.AddCookie(stale)
	if _, err := local.New().Authenticate(context.Background(), r); !errors.Is(err, identity.ErrRejected) {
		t.Fatalf("got %v, want ErrRejected", err)
	}
}

// TestGrantOnlyDirectLocal: a remote device, a foreign Host or a request
// through a local proxy gets no cookie.
func TestGrantOnlyDirectLocal(t *testing.T) {
	p := local.New()
	for _, tc := range []struct {
		name, remote, host, proxy string
	}{
		{"remote peer", "192.168.1.5:1", "127.0.0.1:52538", ""},
		{"foreign host", "127.0.0.1:1", "mochy.example", ""},
		{"proxied", "127.0.0.1:1", "127.0.0.1:52538", "X-Forwarded-For"},
		{"cloudflare", "127.0.0.1:1", "127.0.0.1:52538", "Cf-Connecting-Ip"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := request(tc.remote, tc.host)
			if tc.proxy != "" {
				r.Header.Set(tc.proxy, "1.2.3.4")
			}
			w := httptest.NewRecorder()
			if err := p.Grant(w, r); !errors.Is(err, identity.ErrRejected) {
				t.Fatalf("Grant: %v, want ErrRejected", err)
			}
			if c := w.Result().Header.Values("Set-Cookie"); len(c) != 0 {
				t.Fatalf("set cookies %q", c)
			}
		})
	}
}
