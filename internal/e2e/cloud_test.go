//go:build e2e

package e2e

import (
	"bytes"
	"encoding/json"
	"io"
	"mime/multipart"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/blob/blobtest/s3server"
	"github.com/mochyai/mochy/internal/identity/oidc/oidctest"
	"github.com/mochyai/mochy/internal/testkit/fakeoai"
)

// TestCloudForm: --form=cloud assembles PostgreSQL, S3 and OIDC. It
// reports the form, keeps an uploaded file in the bucket, and its model
// requests may not reach a private network: listing a loopback channel's
// models fails, a run on it fails at once, and the upstream sees no request. Started with local
// identity or localfs blobs, it refuses to boot.
func TestCloudForm(t *testing.T) {
	dsn := pgEngine.dsn(t)
	idp := oidctest.New(t, time.Now)
	srv := s3server.Start(t)
	srv.Bucket(t, "cloud")
	dir := t.TempDir()
	conf := filepath.Join(dir, "config.yaml")
	body := "auth:\n  enabled: true\n  provider: " + idp.URL() + "\n  client_id: " + oidctest.ClientID +
		"\n  frontend_url: https://app.example\n"
	if err := os.WriteFile(conf, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	p := startServer(t, "cloud", dsn, filepath.Join(dir, "state"), "--form=cloud", "-conf", conf,
		"--blob-url", srv.URL("cloud", "mochy/"))
	o := signedIn(t, idp, strings.TrimPrefix(p.client.base, "http://"), "cloud-sub")

	var caps struct{ Form, Identity string }
	o.call(http.MethodGet, "/capabilities", nil, http.StatusOK, &caps)
	if caps.Form != "cloud" || caps.Identity != "oidc" {
		t.Fatalf("capabilities %+v, want cloud and oidc", caps)
	}

	key := upload(t, o, "note.txt", "cloud bytes")
	var signed struct {
		URL string `json:"url"`
	}
	o.call(http.MethodGet, "/api/files/download-url?s3_key="+url.QueryEscape(key), nil, http.StatusOK, &signed)
	resp, err := http.Get(signed.URL)
	if err != nil {
		t.Fatal(err)
	}
	got, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK || string(got) != "cloud bytes" || !strings.HasPrefix(signed.URL, srv.Endpoint+"/cloud/mochy/") {
		t.Fatalf("signed GET %s = %d %q", signed.URL, resp.StatusCode, got)
	}

	// The models list is one request, without the run's retries.
	up := fakeoai.New(t)
	var ch struct {
		ID string `json:"id"`
	}
	o.call(http.MethodPost, "/api/channels", map[string]any{
		"name": "loopback", "base_url": up.URL(), "format": "openai",
		"location": map[string]any{"kind": "server"}, "key": map[string]any{"plain": "sk-e2e"},
	}, http.StatusCreated, &ch)
	if code, b := o.do(http.MethodGet, "/api/channels/"+ch.ID+"/remote-models", nil); code == http.StatusOK {
		t.Fatalf("models of a loopback channel = %d %s, want a refusal", code, b)
	}
	// A run on it ends at once: the refusal is the same on every retry.
	start := time.Now()
	a := o.newTree(o.configure(up), "hi")
	end := o.follow(a, "").toEnd(t)
	if last := end[len(end)-1]; last.Type != "RUN_ERROR" || !strings.Contains(last.Raw, "private network") {
		t.Fatalf("run on a loopback channel ended %s, want RUN_ERROR naming the private network", last.Raw)
	}
	if took := time.Since(start); took > 30*time.Second {
		t.Fatalf("run on a loopback channel took %v to fail; a refused address is not retried", took)
	}
	if n := len(up.Requests()); n != 0 {
		t.Fatalf("the loopback upstream saw %d requests", n)
	}

	for name, extra := range map[string][]string{
		"local identity": {"--form=cloud", "--blob-url", srv.URL("cloud", "mochy/")},
		"localfs blobs":  {"--form=cloud", "-conf", conf},
	} {
		cmd := spawn(t, name, bins.server, append([]string{"--dsn", dsn, "--state-dir", filepath.Join(t.TempDir(), "state"),
			"--listen", "127.0.0.1:0"}, extra...)...)
		cmd.cmd.Env = append(os.Environ(), "MOCHY_ROOT_KEY="+rootKey)
		cmd.begin()
		select {
		case <-cmd.exited:
			if !strings.Contains(cmd.logs(), "axis provider not allowed") {
				t.Errorf("cloud with %s exited without the axis refusal:\n%s", name, cmd.logs())
			}
		case <-time.After(bootTimeout):
			t.Errorf("cloud with %s did not refuse to boot", name)
		}
	}
}

// upload stores data through POST /api/files/upload and returns its key.
func upload(t *testing.T, c *client, name, data string) string {
	t.Helper()
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	fw, err := mw.CreateFormFile("file", name)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = io.WriteString(fw, data)
	_ = mw.Close()
	req, err := http.NewRequest(http.MethodPost, c.base+"/api/files/upload", &body)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", mw.FormDataContentType())
	req.Header.Set("Authorization", "Bearer "+c.token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	var out struct {
		S3Key string `json:"s3_key"`
	}
	if resp.StatusCode != http.StatusOK || json.Unmarshal(b, &out) != nil || out.S3Key == "" {
		t.Fatalf("upload = %d %s", resp.StatusCode, b)
	}
	return out.S3Key
}
