package oidc

import (
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
)

func TestFetchPictureBlocksPrivateLoopbackMetadataAndRedirects(t *testing.T) {
	var secretHits atomic.Int32
	secretSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		secretHits.Add(1)
		w.Header().Set("Content-Type", "image/png")
		_, _ = w.Write(pngBytes)
	}))
	defer secretSrv.Close()

	g := newRig(t)
	// Direct third-party loopback (different port from configured IdP), metadata,
	// and NAT64-wrapped metadata must all be refused by netguard.
	for _, raw := range []string{
		secretSrv.URL + "/avatar.png",
		"http://169.254.169.254/latest/meta-data/",
		"http://100.100.100.200/latest/meta-data/",
		"http://[fd00:ec2::254]/latest/meta-data/",
		"http://[64:ff9b::a9fe:a9fe]/",
		"http://10.0.0.1/internal.png",
	} {
		pic, err := g.p.fetchPicture(t.Context(), raw)
		if pic != nil || err == nil {
			t.Fatalf("fetchPicture(%q) = %+v, %v; want blocked error", raw, pic, err)
		}
	}
	if n := secretHits.Load(); n != 0 {
		t.Fatalf("secret loopback server saw %d requests, want 0", n)
	}

	// Even when the initial picture URL is on the same host:port as the IdP,
	// redirecting to a foreign loopback/private server must be refused by netguard.
	redirIdp := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, secretSrv.URL+"/stolen.png", http.StatusFound)
	}))
	defer redirIdp.Close()
	g2 := newRig(t, func(c *Config) { c.Issuer = redirIdp.URL })
	if pic, err := g2.p.fetchPicture(t.Context(), redirIdp.URL+"/avatar"); pic != nil || err == nil {
		t.Fatalf("redirected picture to foreign loopback = %+v, %v; want error", pic, err)
	}
	if n := secretHits.Load(); n != 0 {
		t.Fatalf("secret loopback server saw %d redirected requests, want 0", n)
	}
}
