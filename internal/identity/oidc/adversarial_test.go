package oidc

import (
	"bytes"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/mochyai/mochy/internal/identity/oidc/oidctest"
)

// hostileReturnTo are return_to values that try to land a login somewhere
// other than the frontend's own origin.
var hostileReturnTo = []string{
	`/\evil.example`,
	`\\evil.example/x`,
	`/\/evil.example`,
	`%2F%2Fevil.example`,
	`/%2Fevil.example`,
	`https:evil.example`,
	`https:/evil.example`,
	`HTTPS://EVIL.EXAMPLE/x`,
	`HTTPS://APP.EXAMPLE`,
	`https://app.example@evil.example/x`,
	`https://app.example:8443/x`,
	`https://user@app.example/x`,
	`https://user:pass@app.example/x`,
	`http://app.example/x`,
	`https://app.example.evil.example/x`,
	`javascript:alert(1)`,
	`data:text/html,x`,
	"https://app.example/\n@evil.example",
	"/\tevil.example",
	`///evil.example`,
	`?next=//evil.example`,
}

func frontendOrigin(t testing.TB, landing string) {
	t.Helper()
	u, err := url.Parse(landing)
	if err != nil || u.Scheme != "https" || u.Host != "app.example" || u.User != nil || u.Opaque != "" {
		t.Fatalf("login lands on %q; want a page of https://app.example", landing)
	}
}

// Whatever return_to holds, the page login lands on is on the frontend's
// origin.
func FuzzReturnTo(f *testing.F) {
	for _, raw := range hostileReturnTo {
		f.Add(raw)
	}
	f.Add("")
	f.Add("/chat/t1?x=1")
	f.Add(frontend + "/settings")
	p := &Provider{cfg: Config{FrontendURL: frontend}}
	f.Fuzz(func(t *testing.T, raw string) {
		frontendOrigin(t, p.returnTo(raw))
	})
}

// The profile of userinfo is used only for the subject the ID token
// names; a userinfo answer for another subject falls back to the ID
// token's own claims.
func TestLoginIgnoresUserinfoOfAnotherSubject(t *testing.T) {
	g := newRig(t)
	g.idp.SetUser("victim", oidctest.User{Name: "Victim", Email: "victim@example.com"})
	g.idp.MintWith(func(string) string {
		return g.idp.Sign(oidctest.Claims{Subject: "attacker", Profile: oidctest.User{Name: "Attacker", InToken: true}})
	})
	g.signIn("victim")
	ext := g.sessions.lastStarted()
	if ext.Subject != "attacker" || ext.Profile.DisplayName != "Attacker" || ext.Profile.Email != "" {
		t.Fatalf("started %+v; want the ID token's subject and claims, none of userinfo's", ext)
	}
}

// requests records the requests of the provider's HTTP client.
type requests struct {
	mu   sync.Mutex
	seen []*http.Request
}

func (r *requests) wrap(next http.RoundTripper) roundTripper {
	return func(req *http.Request) (*http.Response, error) {
		r.mu.Lock()
		r.seen = append(r.seen, req)
		r.mu.Unlock()
		return next.RoundTrip(req)
	}
}

func (r *requests) to(path string) []*http.Request {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []*http.Request
	for _, q := range r.seen {
		if q.URL.Path == path {
			out = append(out, q)
		}
	}
	return out
}

// The access token goes to userinfo only: the picture, which may be hosted
// anywhere, is fetched without credentials.
func TestLoginPictureFetchCarriesNoCredentials(t *testing.T) {
	g := newRig(t)
	g.idp.SetAvatar("u1", pngBytes)
	g.idp.SetUser("u1", oidctest.User{Name: "Ann", Picture: g.idp.AvatarURL("u1")})
	var rec requests
	hc := &http.Client{Transport: rec.wrap(http.DefaultTransport)}
	g.p.http = hc
	g.p.pictureHTTP = hc
	g.signIn("u1")
	pics := rec.to("/assets/v1/users/u1/avatar")
	if len(pics) != 1 {
		t.Fatalf("%d picture requests; want 1", len(pics))
	}
	if h := pics[0].Header; h.Get("Authorization") != "" || h.Get("Cookie") != "" {
		t.Fatalf("the picture request carries credentials: %v", h)
	}
	infos := rec.to("/oidc/userinfo")
	if len(infos) != 1 || !strings.HasPrefix(infos[0].Header.Get("Authorization"), "Bearer ") {
		t.Fatalf("userinfo requests %v; want one with the bearer token", infos)
	}
}

func pictureOf(t *testing.T, p *Provider, rt roundTripper, raw string) (int, error) {
	hc := &http.Client{Transport: rt}
	p.http = hc
	p.pictureHTTP = hc
	pic, err := p.fetchPicture(t.Context(), raw)
	if pic == nil {
		return -1, err
	}
	return len(pic.Data), err
}

// The picture URL is the IdP's to name, so what the provider fetches is
// bounded: http(s) only, one request, at most 5 MiB, and never the
// 10-second fetch window exceeded. Which hosts may be reached is the
// injected HTTP client's policy, not the provider's: an address it would
// not dial comes back as an error and the login goes on without a picture.
func TestLoginPictureLimits(t *testing.T) {
	image := func(n int) []byte { return append(bytes.Clone(pngBytes), make([]byte, n-len(pngBytes))...) }
	serve := func(body []byte, code int) roundTripper {
		return func(*http.Request) (*http.Response, error) {
			return &http.Response{StatusCode: code, Body: io.NopCloser(bytes.NewReader(body)), Header: http.Header{}}, nil
		}
	}
	g := newRig(t)
	for _, c := range []struct {
		name, url string
		rt        roundTripper
		wantBytes int // -1: no picture
	}{
		{"exactly the limit", "https://img.example/a", serve(image(maxPictureBytes), 200), maxPictureBytes},
		{"one byte over", "https://img.example/a", serve(image(maxPictureBytes+1), 200), -1},
		{"empty", "https://img.example/a", serve(nil, 200), -1},
		{"not found", "https://img.example/a", serve(pngBytes, 404), -1},
		{"file", "file:///etc/passwd", nil, -1},
		{"ftp", "ftp://img.example/a", nil, -1},
		{"scheme-relative", "//img.example/a", nil, -1},
		{"data", "data:image/png;base64,AAAA", nil, -1},
		{"a refused address", "http://169.254.169.254/latest/meta-data/", func(*http.Request) (*http.Response, error) {
			return nil, io.ErrClosedPipe
		}, -1},
	} {
		t.Run(c.name, func(t *testing.T) {
			rt := c.rt
			if rt == nil {
				rt = func(r *http.Request) (*http.Response, error) {
					t.Errorf("a request went out for %s", r.URL)
					return nil, io.ErrClosedPipe
				}
			}
			n, err := pictureOf(t, g.p, rt, c.url)
			if n != c.wantBytes || (n < 0) != (err != nil) {
				t.Fatalf("picture of %d bytes, err %v; want %d bytes", n, err, c.wantBytes)
			}
		})
	}
}

// A picture host that never answers is given up on after the fetch
// window; the login does not wait longer.
func TestLoginPictureStallsForTheFetchWindowOnly(t *testing.T) {
	g := newRig(t)
	hc := &http.Client{Transport: roundTripper(func(r *http.Request) (*http.Response, error) {
		<-r.Context().Done()
		return nil, r.Context().Err()
	})}
	g.p.http = hc
	g.p.pictureHTTP = hc
	synctest.Test(t, func(t *testing.T) {
		t0 := time.Now()
		pic, err := g.p.fetchPicture(t.Context(), "https://img.example/a")
		if pic != nil || err == nil {
			t.Fatalf("picture %v, err %v; want a failure", pic, err)
		}
		if waited := time.Since(t0); waited != fetchTimeout {
			t.Fatalf("waited %v; want %v", waited, fetchTimeout)
		}
	})
}
