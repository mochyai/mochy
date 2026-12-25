package wire

import (
	"bufio"
	"bytes"
	"encoding/json"
	"image"
	"image/color"
	"image/png"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	hostdomain "github.com/mochyai/mochy/internal/host/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/testkit/fakeoai"
)

// wireProc is one assembled server over a shared store, its readiness set by
// the test as Boot's Process would be. Its HTTP is served by a test server;
// its work loops run only after start.
type wireProc struct {
	t     *testing.T
	rt    *Runtime
	proc  *readiness
	srv   *httptest.Server
	agent string
	// model is the catalog model configure made, at its last version.
	model struct {
		ID      string `json:"id"`
		Version int    `json:"version"`
	}
}

func newWireProc(t *testing.T, db store.DB) *wireProc {
	t.Helper()
	return newWireProcWith(t, db, Options{})
}

func newWireProcWith(t *testing.T, db store.DB, opt Options) *wireProc {
	t.Helper()
	return newWireProcPlan(t, db, opt, testPlan(t, hostdomain.BinaryServer, hostdomain.FormSingle, "wire-root"))
}

func newWireProcPlan(t *testing.T, db store.DB, opt Options, plan hostdomain.DeploymentPlan) *wireProc {
	t.Helper()
	p := &wireProc{t: t, proc: &readiness{}}
	rt, err := New(catalog(nil), nil, &keyStore{}, opt).Assemble(t.Context(), plan, db, p.proc.get)
	if err != nil {
		t.Fatalf("Assemble: %v", err)
	}
	p.rt = rt.(*Runtime)
	p.srv = httptest.NewServer(p.rt.Handler())
	// Register runtime stop before srv.Close so LIFO cleanup closes HTTP
	// handlers first, then drains/flushes workers and Batcher before DB close.
	t.Cleanup(func() { stop(t, p.rt) })
	t.Cleanup(p.srv.Close)
	return p
}

// start runs the work loops and marks the process serving.
func (p *wireProc) start() {
	p.t.Helper()
	if err := p.rt.Start(p.t.Context()); err != nil {
		p.t.Fatalf("Start: %v", err)
	}
	p.proc.ready.Store(true)
}

func (p *wireProc) request(method, path string, body any) *http.Request {
	p.t.Helper()
	var r io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			p.t.Fatal(err)
		}
		r = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(p.t.Context(), method, p.srv.URL+path, r)
	if err != nil {
		p.t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+testToken)
	req.Header.Set("Content-Type", "application/json")
	return req
}

func (p *wireProc) do(req *http.Request, want int, out any) {
	p.t.Helper()
	resp, err := testClient.Do(req)
	if err != nil {
		p.t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != want {
		p.t.Fatalf("%s %s = %d %s, want %d", req.Method, req.URL.Path, resp.StatusCode, b, want)
	}
	if out != nil {
		if err := json.Unmarshal(b, out); err != nil {
			p.t.Fatalf("%s %s: %s: %v", req.Method, req.URL.Path, b, err)
		}
	}
}

// call sends a JSON request and decodes a JSON answer into out (nil skips).
func (p *wireProc) call(method, path string, body any, want int, out any) {
	p.t.Helper()
	p.do(p.request(method, path, body), want, out)
}

// configure points the owner at up with a chat-mode preset on a text-only model.
func (p *wireProc) configure(up *fakeoai.Server) {
	p.t.Helper()
	p.configureModel(up, []string{"text"})
}

// configureModel is configure on a model taking the input modalities in.
func (p *wireProc) configureModel(up *fakeoai.Server, in []string) {
	p.t.Helper()
	var ch, m struct {
		ID      string `json:"id"`
		Version int    `json:"version"`
	}
	p.call(http.MethodPost, "/api/channels", map[string]any{"name": "fake", "base_url": up.URL(), "format": "openai",
		"location": map[string]any{"kind": "server"}, "key": map[string]any{"plain": "sk-wire"}}, http.StatusCreated, &ch)
	p.call(http.MethodPost, "/api/catalog", map[string]any{"name": "Fake", "capabilities": map[string]any{
		"in": in, "out": []string{"text"},
		"context_window": 128000, "max_output": 8192}}, http.StatusCreated, &m)
	p.call(http.MethodPost, "/api/catalog/"+m.ID+"/bind", map[string]any{"version": m.Version, "channel": ch.ID,
		"upstream": "fake-model"}, http.StatusOK, &p.model)
	var a struct {
		ID string `json:"id"`
	}
	p.call(http.MethodPost, "/api/agents", map[string]any{"id": "wire-agent", "spec": map[string]any{"name": "wire-agent",
		"instructions": "test", "model": m.ID, "mode": "chat", "tool_groups": []string{}, "skills": []string{}}},
		http.StatusCreated, &a)
	p.agent = a.ID
}

// wireFrame is one native SSE event.
type wireFrame struct {
	id string
	ev map[string]any
}

func (f wireFrame) typ() string { s, _ := f.ev["type"].(string); return s }

// readNativeEvents reads a branch's native SSE stream for run through its
// terminal event (RUN_FINISHED or RUN_ERROR) and returns all frames.
func readNativeEvents(t *testing.T, p *wireProc, branch, run string, client *http.Client) []wireFrame {
	t.Helper()
	q := url.Values{"run": {run}, "profile": {"3"}, "from": {"round"}}
	req := p.request(http.MethodGet, "/api/branches/"+url.PathEscape(branch)+"/events?"+q.Encode(), nil)
	resp, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(resp.Body)
		t.Fatalf("events status = %d %s, want 200", resp.StatusCode, b)
	}
	sc := bufio.NewScanner(resp.Body)
	sc.Buffer(make([]byte, 64<<10), 4<<20)
	var (
		frames []wireFrame
		id     string
		data   []string
	)
	for sc.Scan() {
		line := sc.Text()
		switch {
		case line == "":
			if len(data) == 0 {
				id = ""
				continue
			}
			raw := strings.Join(data, "\n")
			data = nil
			var ev map[string]any
			if err := json.Unmarshal([]byte(raw), &ev); err != nil {
				t.Fatalf("event %q: %v", raw, err)
			}
			f := wireFrame{id: id, ev: ev}
			id = ""
			frames = append(frames, f)
			if typ := f.typ(); typ == "RUN_FINISHED" || typ == "RUN_ERROR" {
				return frames
			}
		case strings.HasPrefix(line, "id:"):
			id = strings.TrimSpace(strings.TrimPrefix(line, "id:"))
		case strings.HasPrefix(line, "data:"):
			data = append(data, strings.TrimPrefix(strings.TrimPrefix(line, "data:"), " "))
		}
	}
	if err := sc.Err(); err != nil {
		t.Fatalf("read events: %v", err)
	}
	t.Fatalf("events stream ended without a terminal event: %v", frameTypes(frames))
	return nil
}

func frameTypes(fs []wireFrame) []string {
	out := make([]string, len(fs))
	for i, f := range fs {
		out[i] = f.typ()
	}
	return out
}

// testDeploy returns a single-channel managed deployment config for wire tests.
func testDeploy() *DeployConfig {
	return &DeployConfig{
		DefaultModel: "test-managed-model",
		Channels: []DeployChannel{{
			ID:      "managed-test",
			Name:    "managed-test",
			Format:  "openai",
			BaseURL: "http://127.0.0.1:9/v1",
			Key:     kernel.NewSecret("sk-deploy-secret-4242"),
			Models:  []DeployBinding{{ID: "test-managed-model"}},
		}},
	}
}

// newModelStack builds an unstarted stack configured with deploy for white-box
// model route tests.
func newModelStack(t *testing.T, db store.DB, deploy *DeployConfig) *stack {
	t.Helper()
	plan := testPlan(t, hostdomain.BinaryServer, hostdomain.FormSingle, "wire-root")
	s, err := buildStack(t.Context(), db, testKeys(t), plan, catalogWith(nil), Options{Deploy: deploy}, "", nil, nil)
	if err != nil {
		t.Fatalf("buildStack: %v", err)
	}
	t.Cleanup(s.releaseBlob)
	return s
}

// testPNG encodes an n-by-n PNG image.
func testPNG(t *testing.T, n int) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, n, n))
	for y := range n {
		for x := range n {
			img.SetRGBA(x, y, color.RGBA{R: byte(x), G: byte(y), B: 0x80, A: 0xff})
		}
	}
	var b bytes.Buffer
	if err := png.Encode(&b, img); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

// dataURLs extracts image_url.url values from fakeoai chat completion requests.
func dataURLs(t *testing.T, up *fakeoai.Server) []string {
	t.Helper()
	var out []string
	for _, r := range up.ChatRequests() {
		var body struct {
			Messages []struct {
				Content any `json:"content"`
			} `json:"messages"`
		}
		if err := json.Unmarshal(r.Body, &body); err != nil {
			t.Fatal(err)
		}
		for _, m := range body.Messages {
			parts, _ := m.Content.([]any)
			for _, p := range parts {
				pm, _ := p.(map[string]any)
				if pm["type"] != "image_url" {
					continue
				}
				iu, _ := pm["image_url"].(map[string]any)
				if u, ok := iu["url"].(string); ok {
					out = append(out, u)
				}
			}
		}
	}
	return out
}

// fallback reports whether method path returned the host's JSON 404 fallback.
func fallback(t *testing.T, p *wireProc, method, path, body string) (int, bool) {
	t.Helper()
	var r io.Reader
	if body != "" {
		r = strings.NewReader(body)
	}
	req, err := http.NewRequestWithContext(t.Context(), method, p.srv.URL+path, r)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+testToken)
	resp, err := testClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	var out struct {
		Code string `json:"code"`
	}
	_ = json.Unmarshal(b, &out)
	return resp.StatusCode, resp.StatusCode == http.StatusNotFound && out.Code == "NOT_FOUND"
}
