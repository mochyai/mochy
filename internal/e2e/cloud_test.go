//go:build e2e

package e2e

import (
	"bytes"
	"encoding/json"
	"image"
	"image/png"
	"io"
	"mime/multipart"
	"net/http"
	"net/textproto"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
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
		"--blob-url", srv.URL("cloud", "mochy/"), "--presign-endpoint", srv.Endpoint)
	o := signedIn(t, idp, strings.TrimPrefix(p.client.base, "http://"), "cloud-sub")

	var caps struct {
		Form             string `json:"form"`
		Identity         string `json:"identity"`
		BlobPublicURL    bool   `json:"blob_public_url"`
		BlobPublicOrigin string `json:"blob_public_origin"`
	}
	o.call(http.MethodGet, "/capabilities", nil, http.StatusOK, &caps)
	if caps.Form != "cloud" || caps.Identity != "oidc" || !caps.BlobPublicURL || caps.BlobPublicOrigin != srv.Endpoint {
		t.Fatalf("capabilities %+v, want cloud/oidc with blob_public_url=true and blob_public_origin=%q", caps, srv.Endpoint)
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
	got, readErr := io.ReadAll(resp.Body)
	resp.Body.Close()
	if readErr != nil {
		t.Fatal(readErr)
	}
	if resp.StatusCode != http.StatusOK || string(got) != "cloud bytes" || !strings.HasPrefix(signed.URL, srv.Endpoint+"/cloud/mochy/") {
		t.Fatalf("signed GET %s = %d %q", signed.URL, resp.StatusCode, got)
	}

	// Cloud-space metadata, Range/HEAD content, native 302 direct download, and inline image presign.
	mdBody := []byte("# Cloud E2E\nhello")
	var pngBuf bytes.Buffer
	if err := png.Encode(&pngBuf, image.NewRGBA(image.Rect(0, 0, 1, 1))); err != nil {
		t.Fatal(err)
	}
	pngBody := pngBuf.Bytes()
	mdMeta := uploadCloudSpace(t, o, "notes.md", "text/markdown", mdBody)
	pngMeta := uploadCloudSpace(t, o, "pic.png", "image/png", pngBody)

	var fetchedMeta struct {
		FileID      string `json:"file_id"`
		EntryToken  string `json:"entry_token"`
		Size        int64  `json:"size"`
		PreviewKind string `json:"preview_kind"`
	}
	o.call(http.MethodGet, "/api/cloud-space/files/"+mdMeta.FileID, nil, http.StatusOK, &fetchedMeta)
	if fetchedMeta.FileID != mdMeta.FileID || fetchedMeta.EntryToken != mdMeta.EntryToken ||
		fetchedMeta.Size != int64(len(mdBody)) || fetchedMeta.PreviewKind != "markdown" {
		t.Fatalf("GET cloud-space metadata = %+v, want file_id=%q token=%q size=%d markdown",
			fetchedMeta, mdMeta.FileID, mdMeta.EntryToken, len(mdBody))
	}

	noRedirect := &http.Client{
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	authedReq := func(method, target, rng string) *http.Response {
		t.Helper()
		req, err := http.NewRequest(method, o.base+target, nil)
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Authorization", "Bearer "+o.token)
		if rng != "" {
			req.Header.Set("Range", rng)
		}
		r, err := noRedirect.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		return r
	}

	rangeResp := authedReq(http.MethodGet, "/api/cloud-space/files/"+mdMeta.FileID+"/content", "bytes=0-4")
	rangeBytes, err := io.ReadAll(rangeResp.Body)
	rangeResp.Body.Close()
	if err != nil {
		t.Fatal(err)
	}
	if rangeResp.StatusCode != http.StatusPartialContent || string(rangeBytes) != "# Clo" ||
		rangeResp.Header.Get("X-Entry-Token") != mdMeta.EntryToken ||
		rangeResp.Header.Get("X-File-Id") != mdMeta.FileID {
		t.Fatalf("content Range = %d %q headers=%v", rangeResp.StatusCode, rangeBytes, rangeResp.Header)
	}

	headResp := authedReq(http.MethodHead, "/api/cloud-space/files/"+mdMeta.FileID+"/content", "")
	headBytes, err := io.ReadAll(headResp.Body)
	headResp.Body.Close()
	if err != nil {
		t.Fatal(err)
	}
	if headResp.StatusCode != http.StatusOK || len(headBytes) != 0 ||
		headResp.Header.Get("Content-Length") != strconv.Itoa(len(mdBody)) {
		t.Fatalf("content HEAD = %d len=%d CL=%q", headResp.StatusCode, len(headBytes), headResp.Header.Get("Content-Length"))
	}

	dlResp := authedReq(http.MethodGet, "/api/cloud-space/files/"+mdMeta.FileID+"/download", "")
	dlResp.Body.Close()
	dlLoc := dlResp.Header.Get("Location")
	if dlResp.StatusCode != http.StatusFound ||
		dlResp.Header.Get("Cache-Control") != "private, no-store" ||
		dlResp.Header.Get("Referrer-Policy") != "no-referrer" ||
		!strings.HasPrefix(dlLoc, srv.Endpoint+"/") {
		t.Fatalf("direct 302 download = %d headers=%v", dlResp.StatusCode, dlResp.Header)
	}
	s3DlResp, err := http.Get(dlLoc)
	if err != nil {
		t.Fatal(err)
	}
	s3DlBytes, err := io.ReadAll(s3DlResp.Body)
	s3DlResp.Body.Close()
	if err != nil {
		t.Fatal(err)
	}
	if s3DlResp.StatusCode != http.StatusOK || !bytes.Equal(s3DlBytes, mdBody) ||
		!strings.Contains(s3DlResp.Header.Get("Content-Disposition"), "attachment") {
		t.Fatalf("s3 download GET = %d len=%d cd=%q", s3DlResp.StatusCode, len(s3DlBytes), s3DlResp.Header.Get("Content-Disposition"))
	}

	var inlineSigned struct {
		URL  string `json:"url"`
		Mode string `json:"mode"`
	}
	o.call(http.MethodGet, "/api/cloud-space/files/"+pngMeta.FileID+"/download-url?inline=1", nil, http.StatusOK, &inlineSigned)
	if inlineSigned.Mode != "direct" || !strings.HasPrefix(inlineSigned.URL, srv.Endpoint+"/") {
		t.Fatalf("inline download-url = %+v, want direct under %q", inlineSigned, srv.Endpoint)
	}
	s3InlineResp, err := http.Get(inlineSigned.URL)
	if err != nil {
		t.Fatal(err)
	}
	s3InlineBytes, err := io.ReadAll(s3InlineResp.Body)
	s3InlineResp.Body.Close()
	if err != nil {
		t.Fatal(err)
	}
	if s3InlineResp.StatusCode != http.StatusOK || !bytes.Equal(s3InlineBytes, pngBody) ||
		!strings.Contains(s3InlineResp.Header.Get("Content-Disposition"), "inline") {
		t.Fatalf("s3 inline GET = %d len=%d cd=%q", s3InlineResp.StatusCode, len(s3InlineBytes), s3InlineResp.Header.Get("Content-Disposition"))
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

type cloudSpaceUploadMeta struct {
	ID         string `json:"id"`
	FileID     string `json:"file_id"`
	EntryToken string `json:"entry_token"`
}

func uploadCloudSpace(t *testing.T, c *client, name, contentType string, data []byte) cloudSpaceUploadMeta {
	t.Helper()
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	hdr := make(textproto.MIMEHeader)
	hdr.Set("Content-Disposition", `form-data; name="file"; filename="`+name+`"`)
	hdr.Set("Content-Type", contentType)
	fw, err := mw.CreatePart(hdr)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := fw.Write(data); err != nil {
		t.Fatal(err)
	}
	if err := mw.WriteField("path", ""); err != nil {
		t.Fatal(err)
	}
	if err := mw.Close(); err != nil {
		t.Fatal(err)
	}
	req, err := http.NewRequest(http.MethodPost, c.base+"/api/cloud-space/files", &body)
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
	b, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	var out cloudSpaceUploadMeta
	if resp.StatusCode != http.StatusCreated || json.Unmarshal(b, &out) != nil || out.FileID == "" {
		t.Fatalf("cloud-space upload %s = %d %s", name, resp.StatusCode, b)
	}
	return out
}
