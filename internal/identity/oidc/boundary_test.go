package oidc

import (
	"strings"
	"testing"

	"github.com/mochyai/mochy/internal/identity"
	"github.com/mochyai/mochy/internal/identity/oidc/oidctest"
)

var pngBytes = []byte("\x89PNG\r\n\x1a\n\x00\x00\x00\rIHDR")

// TestLoginProfile: a login hands the session the subject and the
// profile of userinfo (Zitadel leaves it out of the ID token), the
// display name falling back Name, PreferredUsername, Email, then empty
// for identity's own fallback to the subject.
func TestLoginProfile(t *testing.T) {
	for i, tc := range []struct {
		user oidctest.User
		name string
	}{
		{oidctest.User{Name: "Full", PreferredUsername: "handle", Email: "mail"}, "Full"},
		{oidctest.User{PreferredUsername: "handle", Email: "mail"}, "handle"},
		{oidctest.User{Email: "mail"}, "mail"},
		{oidctest.User{}, ""},
	} {
		g := newRig(t)
		sub := []string{"id-a", "id-b", "id-c", "id-d"}[i]
		g.idp.SetUser(sub, tc.user)
		g.signIn(sub)
		ext := g.sessions.lastStarted()
		if ext.Subject != sub || ext.Issuer != g.idp.URL() || ext.Profile.DisplayName != tc.name ||
			ext.Profile.Email != tc.user.Email || ext.Profile.EmailVerified != (tc.user.Email != "") || ext.Profile.Picture != nil {
			t.Fatalf("%s: started %+v; want display name %q", sub, ext, tc.name)
		}
	}
}

// TestLoginProfileFallsBackToIDToken: when userinfo cannot be read the
// ID token's claims are the profile; the login still succeeds.
func TestLoginProfileFallsBackToIDToken(t *testing.T) {
	g := newRig(t)
	g.idp.SetUser("u1", oidctest.User{Name: "Userinfo Name"})
	g.idp.MintWith(func(s string) string {
		return g.idp.Sign(oidctest.Claims{Subject: s, Nonce: g.idp.LastNonce(), Profile: oidctest.User{Name: "Token Name", Email: "t@x", InToken: true}})
	})
	g.signIn("u1")
	if got := g.sessions.lastStarted().Profile.DisplayName; got != "Userinfo Name" {
		t.Fatalf("with userinfo: %q", got)
	}
	g.idp.FailUserinfo()
	g.signIn("u1")
	if got := g.sessions.lastStarted().Profile; got.DisplayName != "Token Name" || got.Email != "t@x" {
		t.Fatalf("userinfo down: %+v; want the ID token's claims", got)
	}
	if !strings.Contains(g.logs.String(), "userinfo failed") {
		t.Fatalf("no log for the failed userinfo: %s", g.logs)
	}
}

// TestLoginPicture: the profile picture is read once at login and handed
// over as bytes, typed by sniffing them; a page that is not an image, an
// unreachable URL or one that is not http(s) leaves no picture and still
// signs in.
func TestLoginPicture(t *testing.T) {
	cases := []struct {
		name, picture, served string
		body                  []byte
		want                  string
	}{
		{"png", "avatar", "image/png", pngBytes, "image/png"},
		{"png served as text", "avatar", "text/plain", pngBytes, "image/png"},
		{"html served as an image", "avatar", "image/png", []byte("<html><script>x</script>"), "text/html; charset=utf-8"},
		{"missing", "missing", "", nil, ""},
		{"not http", "javascript:alert(1)", "", nil, ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			g := newRig(t)
			pic := c.picture
			switch pic {
			case "avatar":
				g.idp.SetAvatar("u1", c.body)
				g.idp.SetAvatarType(c.served)
				pic = g.idp.AvatarURL("u1")
			case "missing":
				pic = g.idp.AvatarURL("nobody")
			}
			g.idp.SetUser("u1", oidctest.User{Name: "Ann", Picture: pic})
			g.signIn("u1")
			got := g.sessions.lastStarted().Profile.Picture
			if c.want == "" {
				if got != nil {
					t.Fatalf("picture %+v; want none", got)
				}
				if !strings.Contains(g.logs.String(), "profile picture") {
					t.Fatalf("no log for the unread picture: %s", g.logs)
				}
				return
			}
			if got == nil || got.ContentType != c.want || string(got.Data) != string(c.body) {
				t.Fatalf("picture %+v; want %s", got, c.want)
			}
		})
	}
}

// TestAuthenticateSameOriginOnly: the session cookie counts only on a
// request that identity.Credential accepts for the configured frontend
// (the origin rule's own matrix is identity.TestSameOrigin): the
// frontend's origin as a TLS proxy forwards it passes, a foreign one does
// not, and the same holds for a WebSocket handshake. A bearer needs no
// origin; an ID token of the
// IdP is no credential.
func TestAuthenticateSameOriginOnly(t *testing.T) {
	g := newRig(t)
	tok := g.signIn("u1")
	for _, c := range []struct {
		name   string
		header map[string]string
		ok     bool
	}{
		{"no origin headers (older iOS Safari)", nil, true},
		{"the frontend's origin behind a TLS proxy", map[string]string{"Origin": frontend}, true},
		{"same-origin WS handshake", map[string]string{"Origin": frontend, "Upgrade": "websocket", "Connection": "Upgrade",
			"Sec-Fetch-Site": "same-origin"}, true},
		{"cross-site origin", map[string]string{"Origin": "https://evil.example"}, false},
		{"cross-site WS handshake", map[string]string{"Origin": "https://evil.example", "Upgrade": "websocket",
			"Connection": "Upgrade"}, false},
	} {
		r := withCookies(request(), SessionCookie, tok)
		for k, v := range c.header {
			r.Header.Set(k, v)
		}
		_, err := g.p.Authenticate(t.Context(), r)
		if (err == nil) != c.ok {
			t.Errorf("%s: err %v, want ok=%v", c.name, err, c.ok)
		}
	}
	r := bearer(tok)
	r.Header.Set("Origin", "https://evil.example")
	if _, err := g.p.Authenticate(t.Context(), r); err != nil {
		t.Fatalf("a bearer from a non-browser client: %v", err)
	}
	if _, err := g.p.Authenticate(t.Context(), bearer(g.idp.IDToken("u1"))); err == nil {
		t.Fatal("an ID token of the IdP was accepted as a credential")
	}
	r = withCookies(request(), "id_token", g.idp.IDToken("u1"))
	if _, err := g.p.Authenticate(t.Context(), r); err == nil || !strings.Contains(err.Error(), identity.ErrRejected.Error()) {
		t.Fatalf("the old server's id_token cookie: %v; want rejected", err)
	}
}

func TestRejectsForeignProviderSession(t *testing.T) {
	g := newRig(t)
	tok, _, err := g.sessions.Start(t.Context(), identity.External{Issuer: "single", Subject: "owner"})
	if err != nil {
		t.Fatalf("Start foreign session: %v", err)
	}
	if _, err := g.p.Authenticate(t.Context(), bearer(tok)); err == nil || !strings.Contains(err.Error(), identity.ErrRejected.Error()) {
		t.Fatalf("foreign session err = %v; want ErrRejected", err)
	}
}
