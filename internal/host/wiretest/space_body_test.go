package wiretest

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/mochyai/mochy/internal/host/domain"
)

// The cloud space takes a granted upload only whole: more than the file
// limit is 413 and a body shorter than its Content-Length (the browser
// went away mid-upload) is refused as a bad request, not stored and not
// reported as a server fault. Neither leaves an entry behind, and the
// same grant still stores a file that fits. The plan refuses a file over
// the limit before any bytes are sent, and its own body is bounded at
// 2 MiB.
func TestCloudSpaceUploadBounds(t *testing.T) {
	t.Parallel()
	const limit = 1000
	rt := assemble(t, sqliteDB(t), func(c *domain.RawConfig) { c.MaxFileSize = limit })
	c := &client{t: t, h: rt.Handler(), credential: token}
	srv := httptest.NewServer(rt.Handler())
	defer srv.Close()

	type planned struct {
		Files []struct {
			Status      string
			Error       string
			UploadURL   string `json:"upload_url"`
			ContentType string `json:"content_type"`
		}
	}
	var plan planned
	c.call(http.MethodPost, "/api/cloud-space/upload-plan", map[string]any{"files": []map[string]any{
		{"rel": "fits.txt", "size": limit, "content_type": "text/plain"},
		{"rel": "over.txt", "size": limit + 1, "content_type": "text/plain"},
	}}, http.StatusOK, &plan)
	if len(plan.Files) != 2 || plan.Files[0].Status != "upload" || plan.Files[1].Status != "rejected" ||
		plan.Files[1].Error != "file too large: max 1000 bytes" {
		t.Fatalf("plan = %+v", plan)
	}
	url, ct := plan.Files[0].UploadURL, plan.Files[0].ContentType
	if !strings.HasPrefix(url, "/api/signed/cloud-space/") || ct != "text/plain" {
		t.Fatalf("grant url %q, content type %q", url, ct)
	}
	stored := func() int {
		t.Helper()
		var l struct {
			Files []struct {
				IsDir bool `json:"is_dir"`
			} `json:"files"`
		}
		c.call(http.MethodGet, "/api/cloud-space/files", nil, http.StatusOK, &l)
		n := 0
		for _, f := range l.Files {
			if !f.IsDir {
				n++
			}
		}
		return n
	}
	put := func(length int, body string) (int, string) {
		t.Helper()
		return rawExchange(t, srv.URL, http.MethodPut, url, length, body, "Content-Type: "+ct)
	}

	if status, raw := put(10, "abc"); status != http.StatusBadRequest || stored() != 0 {
		t.Fatalf("truncated PUT = %d %s, entries %d", status, raw, stored())
	}
	over := strings.Repeat("a", limit+1)
	if status, raw := put(len(over), over); status != http.StatusRequestEntityTooLarge || stored() != 0 {
		t.Fatalf("PUT over the limit = %d %s, entries %d", status, raw, stored())
	}
	exact := strings.Repeat("a", limit)
	if status, raw := put(len(exact), exact); status != http.StatusOK || stored() != 1 {
		t.Fatalf("PUT at the limit = %d %s, entries %d", status, raw, stored())
	}

	const planBody = `{"files":[{"rel":"a","size":1}]}`
	for _, n := range []int{2 << 20, 2<<20 + 1} {
		rec := c.request(http.MethodPost, "/api/cloud-space/upload-plan", strings.Repeat(" ", n-len(planBody))+planBody, token)
		want := http.StatusOK
		if n > 2<<20 {
			want = http.StatusBadRequest
		}
		if rec.Code != want {
			t.Fatalf("plan of %d bytes = %d %.200s", n, rec.Code, rec.Body)
		}
	}
}

// The multipart upload bounds the uploaded file at the configured file limit
// (leaving headroom for multipart framing): a file of exactly the limit is
// stored, one byte more is 413 and stores nothing, and a body that is not as
// long as it says, either way, is a bad request and stores nothing, never a
// server fault.
func TestCloudSpaceMultipartUploadBounds(t *testing.T) {
	t.Parallel()
	const limit = 4096
	const boundary = "testboundary"
	rt := assemble(t, sqliteDB(t), func(c *domain.RawConfig) { c.MaxFileSize = limit })
	c := &client{t: t, h: rt.Handler(), credential: token}
	srv := httptest.NewServer(rt.Handler())
	defer srv.Close()
	form := func(content int) string {
		return "--" + boundary + "\r\nContent-Disposition: form-data; name=\"file\"; filename=\"a.txt\"\r\nContent-Type: text/plain\r\n\r\n" +
			strings.Repeat("a", content) + "\r\n--" + boundary + "--\r\n"
	}
	headers := []string{"Authorization: Bearer " + token, "Content-Type: multipart/form-data; boundary=" + boundary}
	upload := func(length int, body string) (int, string) {
		t.Helper()
		return rawExchange(t, srv.URL, http.MethodPost, "/api/cloud-space/files", length, body, headers...)
	}
	stored := func() int {
		t.Helper()
		var l struct {
			Files []struct {
				IsDir bool `json:"is_dir"`
			} `json:"files"`
		}
		c.call(http.MethodGet, "/api/cloud-space/files", nil, http.StatusOK, &l)
		n := 0
		for _, f := range l.Files {
			if !f.IsDir {
				n++
			}
		}
		return n
	}

	atLimit := form(limit)
	over := form(limit + 1)
	if status, raw := upload(len(over), over); status != http.StatusRequestEntityTooLarge ||
		!strings.Contains(raw, "file too large: max 4096 bytes") || stored() != 0 {
		t.Fatalf("a file one byte over the limit = %d %s, entries %d", status, raw, stored())
	}
	// Ten bytes cut the closing boundary; the last newline alone would not.
	const cut = 10
	for name, send := range map[string]struct {
		length int
		body   string
	}{"length too long": {len(atLimit), atLimit[:len(atLimit)-cut]}, "length too short": {len(atLimit) - cut, atLimit}} {
		if status, raw := upload(send.length, send.body); status != http.StatusBadRequest || stored() != 0 {
			t.Fatalf("%s = %d %s, entries %d", name, status, raw, stored())
		}
	}
	if status, raw := upload(len(atLimit), atLimit); status != http.StatusCreated || stored() != 1 {
		t.Fatalf("a file of exactly the limit = %d %s, entries %d", status, raw, stored())
	}
}

// Every JSON write refuses a body that is not the whole JSON document as a bad
// request and writes nothing, whether the Content-Length is one byte too long
// for what arrives or one byte too short for the document; none answers a
// server error.
func TestTruncatedJSONWritesNothing(t *testing.T) {
	t.Parallel()
	rt := assemble(t, sqliteDB(t))
	c := &client{t: t, h: rt.Handler(), credential: token}
	srv := httptest.NewServer(rt.Handler())
	defer srv.Close()
	for _, route := range []struct{ name, method, path, body string }{
		{"agent", http.MethodPost, "/api/agents", `{"id":"cut","spec":{"name":"cut","mode":"chat"}}`},
		{"channel", http.MethodPost, "/api/channels", `{"name":"cut","base_url":"https://cut.test/v1","format":"openai","location":{"kind":"server"},"no_key":true}`},
		{"memory_settings", http.MethodPut, "/api/memory/settings", `{"enabled":true}`},
		{"model_settings", http.MethodPut, "/api/model/settings", `{"manual_channel_switch":true}`},
		{"folder", http.MethodPost, "/api/cloud-space/folders", `{"path":"cut"}`},
	} {
		t.Run(route.name, func(t *testing.T) {
			headers := []string{"Authorization: Bearer " + token, "Content-Type: application/json"}
			n := len(route.body)
			for name, send := range map[string]struct {
				length int
				body   string
			}{"length too long": {n, route.body[:n-1]}, "length too short": {n - 1, route.body}} {
				status, raw := rawExchange(t, srv.URL, route.method, route.path, send.length, send.body, headers...)
				if status != http.StatusBadRequest {
					t.Fatalf("%s: %d %s", name, status, raw)
				}
			}
		})
	}
	var agents struct {
		Agents []struct {
			ReadOnly bool `json:"read_only"`
		} `json:"agents"`
	}
	var channels []json.RawMessage
	var settings struct {
		ManualChannelSwitch bool `json:"manual_channel_switch"`
	}
	c.call(http.MethodGet, "/api/agents", nil, http.StatusOK, &agents)
	c.call(http.MethodGet, "/api/channels", nil, http.StatusOK, &channels)
	c.call(http.MethodGet, "/api/model/settings", nil, http.StatusOK, &settings)
	var folders struct {
		Files []struct {
			Name string `json:"name"`
		} `json:"files"`
	}
	c.call(http.MethodGet, "/api/cloud-space/files", nil, http.StatusOK, &folders)
	cutFolder := false
	for _, f := range folders.Files {
		if f.Name == "cut" {
			cutFolder = true
		}
	}
	userAgents := 0
	for _, a := range agents.Agents {
		if !a.ReadOnly {
			userAgents++
		}
	}
	if len(channels) != 0 || cutFolder || userAgents != 0 || settings.ManualChannelSwitch {
		t.Fatalf("a cut body wrote: userAgents %d, channels %d, cutFolder %t, manualSwitch %t",
			userAgents, len(channels), cutFolder, settings.ManualChannelSwitch)
	}
}
