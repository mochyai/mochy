package main

import (
	"bytes"
	"encoding/json"
	"io"
	"mime/multipart"
	"net/http"
	"net/url"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mochyai/mochy/internal/blob/blobtest/s3server"
	"github.com/mochyai/mochy/internal/store/storetest/matrix"
)

// TestSmokeS3SQLite: with an s3:// blob URL the server keeps its files in
// the bucket under the URL's prefix and signs downloads at the presign
// endpoint; the startup summary names blob/s3 and a public blob URL.
func TestSmokeS3SQLite(t *testing.T) {
	dir := t.TempDir()
	smokeS3(t, "sqlite:"+filepath.Join(dir, "db"), dir, nil)
}

// TestSmokeS3Postgres: on PG, blob/s3 lets more than one process share the
// deployment, so the root key is configured rather than kept in the state
// dir.
func TestSmokeS3Postgres(t *testing.T) {
	smokeS3(t, matrix.PGDatabase(t), t.TempDir(), []string{"MOCHY_ROOT_KEY=smoke-s3-root-key"})
}

func smokeS3(t *testing.T, dsn, dir string, env []string) {
	srv := s3server.Start(t)
	srv.Bucket(t, "smoke")
	smoke(t, dsn, dir, smokeRun{
		args:   []string{"--blob-url", srv.URL("smoke", "mochy/"), "--presign-endpoint", srv.Endpoint},
		env:    env,
		logged: []string{"blob=s3", "blob_public_url=true"},
		step: func(t *testing.T, base, token string) {
			key := uploadFile(t, base, token, "note.txt", "s3 bytes")
			signed := downloadURL(t, base, token, key)
			u, err := url.Parse(signed)
			if err != nil {
				t.Fatal(err)
			}
			if want := "/smoke/mochy/" + key; "http://"+u.Host != srv.Endpoint || u.Path != want {
				t.Fatalf("signed URL %s, want %s%s", signed, srv.Endpoint, want)
			}
			resp, err := testClient.Get(signed)
			if err != nil {
				t.Fatal(err)
			}
			b, _ := io.ReadAll(resp.Body)
			resp.Body.Close()
			if resp.StatusCode != http.StatusOK || string(b) != "s3 bytes" {
				t.Fatalf("signed GET from the store = %d %q", resp.StatusCode, b)
			}
		},
	})
}

// uploadFile stores data through the native upload route and returns its key.
func uploadFile(t *testing.T, base, token, name, data string) string {
	t.Helper()
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	fw, err := mw.CreateFormFile("file", name)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = io.WriteString(fw, data)
	_ = mw.Close()
	var out struct {
		S3Key string `json:"s3_key"`
	}
	call(t, http.MethodPost, base+"/api/files/upload", token, mw.FormDataContentType(), &body, &out)
	if !strings.HasPrefix(out.S3Key, "u/") {
		t.Fatalf("upload key %q", out.S3Key)
	}
	return out.S3Key
}

func downloadURL(t *testing.T, base, token, key string) string {
	t.Helper()
	var out struct {
		URL string `json:"url"`
	}
	call(t, http.MethodGet, base+"/api/files/download-url?s3_key="+url.QueryEscape(key), token, "", nil, &out)
	return out.URL
}

func call(t *testing.T, method, u, token, ct string, body io.Reader, out any) {
	t.Helper()
	req, err := http.NewRequest(method, u, body)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+token)
	if ct != "" {
		req.Header.Set("Content-Type", ct)
	}
	resp, err := testClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("%s %s = %d %s", method, u, resp.StatusCode, b)
	}
	if err := json.Unmarshal(b, out); err != nil {
		t.Fatalf("%s %s: %v %s", method, u, err, b)
	}
}
