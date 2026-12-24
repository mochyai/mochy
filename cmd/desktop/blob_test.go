//go:build darwin || linux || windows

package main

import (
	"bytes"
	"crypto/sha256"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/blob"
	"github.com/mochyai/mochy/internal/host/app"
	"github.com/mochyai/mochy/internal/host/domain"
)

// blobServer serves the desktop blob provider the way host/httpapi mounts
// it: unauthenticated at app.BlobPath, prefix kept.
func blobServer(t *testing.T) (blob.Store, *httptest.Server) {
	t.Helper()
	bp, err := openBlob(domain.RawConfig{BlobDir: t.TempDir()})
	if err != nil {
		t.Fatalf("openBlob: %v", err)
	}
	t.Cleanup(func() { bp.Closer.Close() })
	mux := http.NewServeMux()
	mux.Handle(app.BlobPath+"/", bp.Handler)
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return bp.Store, srv
}

func TestBlobSignedGetIsServed(t *testing.T) {
	t.Parallel()
	s, srv := blobServer(t)
	body := []byte("png bytes")
	if _, err := s.Put(t.Context(), "u/a.png", bytes.NewReader(body), blob.PutOpts{
		ContentType: "image/png", Size: int64(len(body)), SHA256: sha256.Sum256(body)}); err != nil {
		t.Fatalf("Put: %v", err)
	}
	signed, err := s.SignedURL(t.Context(), "u/a.png", blob.SignOpts{Method: http.MethodGet, TTL: time.Minute})
	if err != nil {
		t.Fatalf("SignedURL: %v", err)
	}
	resp, err := testClient.Get(srv.URL + signed.URL)
	if err != nil {
		t.Fatalf("GET %s: %v", signed.URL, err)
	}
	defer resp.Body.Close()
	got, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK || !bytes.Equal(got, body) {
		t.Fatalf("GET %s = %d %q, want 200 %q", signed.URL, resp.StatusCode, got, body)
	}
}

func TestBlobSignedPutIsServed(t *testing.T) {
	t.Parallel()
	s, srv := blobServer(t)
	body := []byte("upload")
	sum := sha256.Sum256(body)
	signed, err := s.SignedURL(t.Context(), "u/b.txt", blob.SignOpts{
		Method: http.MethodPut, TTL: time.Minute, ContentType: "text/plain", Size: int64(len(body)), SHA256: sum})
	if err != nil {
		t.Fatalf("SignedURL: %v", err)
	}
	req, err := http.NewRequest(http.MethodPut, srv.URL+signed.URL, bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	for k, v := range signed.Headers {
		req.Header[k] = v
	}
	req.Header.Set("Content-Type", "text/plain")
	req.ContentLength = int64(len(body))
	resp, err := testClient.Do(req)
	if err != nil {
		t.Fatalf("PUT %s: %v", signed.URL, err)
	}
	resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		t.Fatalf("PUT %s = %d, want 2xx", signed.URL, resp.StatusCode)
	}
	if _, err := s.Stat(t.Context(), "u/b.txt"); err != nil {
		t.Fatalf("Stat after signed PUT: %v", err)
	}
}
