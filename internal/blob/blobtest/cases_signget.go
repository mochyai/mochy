package blobtest

import (
	"bytes"
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/blob"
)

func signGet(t *testing.T, s Subject, key string, ttl time.Duration, filename string) blob.Signed {
	t.Helper()
	sg, err := s.Store.SignedURL(context.Background(), key, blob.SignOpts{Method: http.MethodGet, TTL: ttl, Filename: filename})
	if err != nil {
		t.Fatalf("SignedURL GET %q: %v", key, err)
	}
	return sg
}

func testSignedGet(t *testing.T, s Subject) {
	ctx := context.Background()
	img := payload(2<<10, 20)
	mustPut(t, s.Store, "sg/img", img, "image/png")
	page := []byte("<script>alert(1)</script>")
	mustPut(t, s.Store, "sg/page", page, "text/html")
	doc := []byte("# heading\nbody\n")
	mustPut(t, s.Store, "sg/doc", doc, "text/markdown")

	t.Run("fetch inline type", func(t *testing.T) {
		before := time.Now()
		sg := signGet(t, s, "sg/img", time.Hour, "")
		wantExpiry(t, sg, before, time.Hour)
		r := send(t, s, sg.Method, sg.URL, sg, nil, nil)
		if !r.ok() || !bytes.Equal(r.body, img) {
			t.Fatalf("GET status %d, %d bytes; want 2xx and the object", r.status, len(r.body))
		}
		if ct := r.header.Get("Content-Type"); ct != "image/png" {
			t.Fatalf("Content-Type %q, want image/png", ct)
		}
		if cd := r.header.Get("Content-Disposition"); strings.HasPrefix(cd, "attachment") {
			t.Fatalf("inline-safe type forced to download: %q", cd)
		}
	})
	t.Run("force attachment on inline type", func(t *testing.T) {
		sg, err := s.Store.SignedURL(ctx, "sg/img", blob.SignOpts{
			Method:     http.MethodGet,
			TTL:        time.Hour,
			Filename:   "photo.png",
			Attachment: true,
		})
		if err != nil {
			t.Fatalf("SignedURL GET attachment: %v", err)
		}
		r := send(t, s, sg.Method, sg.URL, sg, nil, nil)
		if !r.ok() || !bytes.Equal(r.body, img) {
			t.Fatalf("GET status %d, %d bytes; want 2xx and the object", r.status, len(r.body))
		}
		if ct := r.header.Get("Content-Type"); ct != "image/png" {
			t.Fatalf("Content-Type %q, want image/png", ct)
		}
		cd := r.header.Get("Content-Disposition")
		if !strings.HasPrefix(cd, "attachment") || !strings.Contains(cd, "photo.png") {
			t.Fatalf("Content-Disposition %q, want attachment naming photo.png", cd)
		}
	})
	t.Run("unsafe type downloads", func(t *testing.T) {
		sg := signGet(t, s, "sg/page", time.Hour, "report.html")
		r := send(t, s, sg.Method, sg.URL, sg, nil, nil)
		if !r.ok() || !bytes.Equal(r.body, page) {
			t.Fatalf("GET status %d; want 2xx and the object", r.status)
		}
		cd := r.header.Get("Content-Disposition")
		if !strings.HasPrefix(cd, "attachment") || !strings.Contains(cd, "report.html") {
			t.Fatalf("Content-Disposition %q, want attachment naming report.html", cd)
		}
		if ct := r.header.Get("Content-Type"); ct != "application/octet-stream" {
			t.Fatalf("Content-Type %q, want application/octet-stream", ct)
		}
		if !s.NotApplicable.Has(t, "OwnHandler", s.OwnHandler) {
			return
		}
		if v := r.header.Get("X-Content-Type-Options"); v != "nosniff" {
			t.Fatalf("X-Content-Type-Options %q, want nosniff", v)
		}
		if v := r.header.Get("Content-Security-Policy"); !strings.Contains(v, "sandbox") {
			t.Fatalf("Content-Security-Policy %q, want sandbox", v)
		}
	})
	t.Run("explicit content type inline", func(t *testing.T) {
		sg, err := s.Store.SignedURL(ctx, "sg/img", blob.SignOpts{
			Method:      http.MethodGet,
			TTL:         time.Hour,
			ContentType: "image/png",
		})
		if err != nil {
			t.Fatalf("SignedURL GET explicit inline: %v", err)
		}
		r := send(t, s, sg.Method, sg.URL, sg, nil, nil)
		if !r.ok() || !bytes.Equal(r.body, img) {
			t.Fatalf("GET status %d, %d bytes; want 2xx and the object", r.status, len(r.body))
		}
		if ct := r.header.Get("Content-Type"); ct != "image/png" {
			t.Fatalf("Content-Type %q, want image/png", ct)
		}
		if cd := r.header.Get("Content-Disposition"); strings.HasPrefix(cd, "attachment") {
			t.Fatalf("explicit inline-safe type forced to download: %q", cd)
		}
	})
	t.Run("explicit content type attachment", func(t *testing.T) {
		sg, err := s.Store.SignedURL(ctx, "sg/img", blob.SignOpts{
			Method:      http.MethodGet,
			TTL:         time.Hour,
			ContentType: "image/png",
			Filename:    "photo.png",
			Attachment:  true,
		})
		if err != nil {
			t.Fatalf("SignedURL GET explicit attachment: %v", err)
		}
		r := send(t, s, sg.Method, sg.URL, sg, nil, nil)
		if !r.ok() || !bytes.Equal(r.body, img) {
			t.Fatalf("GET status %d, %d bytes; want 2xx and the object", r.status, len(r.body))
		}
		if ct := r.header.Get("Content-Type"); ct != "image/png" {
			t.Fatalf("Content-Type %q, want image/png", ct)
		}
		cd := r.header.Get("Content-Disposition")
		if !strings.HasPrefix(cd, "attachment") || !strings.Contains(cd, "photo.png") {
			t.Fatalf("Content-Disposition %q, want attachment naming photo.png", cd)
		}
	})
	t.Run("explicit unsafe content types download", func(t *testing.T) {
		for _, tc := range []struct {
			key, ct, filename string
			wantBody          []byte
		}{
			{"sg/page", "text/html", "report.html", page},
			{"sg/doc", "text/markdown", "notes.md", doc},
		} {
			sg, err := s.Store.SignedURL(ctx, tc.key, blob.SignOpts{
				Method:      http.MethodGet,
				TTL:         time.Hour,
				ContentType: tc.ct,
				Filename:    tc.filename,
			})
			if err != nil {
				t.Fatalf("SignedURL GET %s: %v", tc.key, err)
			}
			r := send(t, s, sg.Method, sg.URL, sg, nil, nil)
			if !r.ok() || !bytes.Equal(r.body, tc.wantBody) {
				t.Fatalf("%s: GET status %d; want 2xx and the object", tc.key, r.status)
			}
			if ct := r.header.Get("Content-Type"); ct != "application/octet-stream" {
				t.Fatalf("%s: Content-Type %q, want application/octet-stream", tc.key, ct)
			}
			cd := r.header.Get("Content-Disposition")
			if !strings.HasPrefix(cd, "attachment") || !strings.Contains(cd, tc.filename) {
				t.Fatalf("%s: Content-Disposition %q, want attachment naming %s", tc.key, cd, tc.filename)
			}
		}
	})
	t.Run("tampered rejected", func(t *testing.T) {
		sg := signGet(t, s, "sg/img", time.Hour, "")
		for _, u := range tampered(t, sg.URL) {
			if r := send(t, s, sg.Method, u, sg, nil, nil); r.ok() {
				t.Fatalf("tampered URL %s accepted", u)
			}
		}
	})
	t.Run("wrong method rejected", func(t *testing.T) {
		sg := signGet(t, s, "sg/img", time.Hour, "")
		other := payload(len(img), 21)
		r := send(t, s, http.MethodPut, sg.URL, sg, other, func(req *http.Request) {
			req.Header.Set("Content-Type", "image/png")
		})
		if r.ok() {
			t.Fatal("PUT through a GET URL accepted")
		}
		wantContent(t, s.Store, "sg/img", img, "image/png")
	})
	t.Run("expired rejected", func(t *testing.T) {
		before := time.Now()
		sg := signGet(t, s, "sg/img", 2*time.Second, "")
		wantExpiry(t, sg, before, 2*time.Second)
		waitPast(sg)
		if r := send(t, s, sg.Method, sg.URL, sg, nil, nil); r.ok() {
			t.Fatal("expired URL accepted")
		}
	})
	t.Run("ttl limit", func(t *testing.T) {
		_, err := s.Store.SignedURL(ctx, "sg/img", blob.SignOpts{Method: http.MethodGet, TTL: blob.MaxGetTTL + time.Second})
		if err == nil {
			t.Fatal("GET TTL over 7 days signed")
		}
	})
}
