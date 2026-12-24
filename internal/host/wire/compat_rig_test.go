package wire

import (
	"bufio"
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	hostdomain "github.com/mochyai/mochy/internal/host/domain"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/testkit/fakeoai"
)

// compatProc is one assembled server over a shared store, its readiness
// set by the test as Boot's Process would be. Its HTTP is served by a
// test server; its work loops run only after start.
type compatProc struct {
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

func newCompatProc(t *testing.T, db store.DB) *compatProc {
	t.Helper()
	return newCompatProcWith(t, db, Options{})
}

// newCompatProcWith is newCompatProc assembled with opt.
func newCompatProcWith(t *testing.T, db store.DB, opt Options) *compatProc {
	t.Helper()
	return newCompatProcPlan(t, db, opt, testPlan(t, hostdomain.BinaryServer, hostdomain.FormSingle, "compat-root"))
}

// newCompatProcPlan is newCompatProcWith on plan.
func newCompatProcPlan(t *testing.T, db store.DB, opt Options, plan hostdomain.DeploymentPlan) *compatProc {
	t.Helper()
	p := &compatProc{t: t, proc: &readiness{}}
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
func (p *compatProc) start() {
	p.t.Helper()
	if err := p.rt.Start(p.t.Context()); err != nil {
		p.t.Fatalf("Start: %v", err)
	}
	p.proc.ready.Store(true)
}

func (p *compatProc) request(method, path string, body any) *http.Request {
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

// call sends a JSON request and decodes a JSON answer into out (nil skips).
func (p *compatProc) call(method, path string, body any, want int, out any) {
	p.t.Helper()
	resp, err := testClient.Do(p.request(method, path, body))
	if err != nil {
		p.t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != want {
		p.t.Fatalf("%s %s = %d %s, want %d", method, path, resp.StatusCode, b, want)
	}
	if out != nil {
		if err := json.Unmarshal(b, out); err != nil {
			p.t.Fatalf("%s %s: %s: %v", method, path, b, err)
		}
	}
}

// configure points the owner at up with a chat-mode preset on a text-only
// model.
func (p *compatProc) configure(up *fakeoai.Server) {
	p.t.Helper()
	p.configureModel(up, []string{"text"})
}

// configureModel is configure on a model taking the input modalities in.
func (p *compatProc) configureModel(up *fakeoai.Server, in []string) {
	p.t.Helper()
	var ch, m struct {
		ID      string `json:"id"`
		Version int    `json:"version"`
	}
	p.call(http.MethodPost, "/api/channels", map[string]any{"name": "fake", "base_url": up.URL(), "format": "openai",
		"location": map[string]any{"kind": "server"}, "key": map[string]any{"plain": "sk-compat"}}, http.StatusCreated, &ch)
	p.call(http.MethodPost, "/api/catalog", map[string]any{"name": "Fake", "capabilities": map[string]any{
		"in": in, "out": []string{"text"},
		"context_window": 128000, "max_output": 8192}}, http.StatusCreated, &m)
	p.call(http.MethodPost, "/api/catalog/"+m.ID+"/bind", map[string]any{"version": m.Version, "channel": ch.ID,
		"upstream": "fake-model"}, http.StatusOK, &p.model)
	var a struct {
		ID string `json:"id"`
	}
	p.call(http.MethodPost, "/api/agents", map[string]any{"id": "compat", "spec": map[string]any{"name": "compat",
		"instructions": "test", "model": m.ID, "mode": "chat", "tool_groups": []string{}, "skills": []string{}}},
		http.StatusCreated, &a)
	p.agent = a.ID
}

// addChannel binds one more channel, named name and pointing at up, to
// configure's model, after the others.
func (p *compatProc) addChannel(up *fakeoai.Server, name string) {
	p.t.Helper()
	p.addChannelServing(up, name, "fake-model")
}

// addChannelServing is addChannel serving the model as upstream.
func (p *compatProc) addChannelServing(up *fakeoai.Server, name, upstream string) {
	p.t.Helper()
	var ch struct {
		ID string `json:"id"`
	}
	p.call(http.MethodPost, "/api/channels", map[string]any{"name": name, "base_url": up.URL(), "format": "openai",
		"location": map[string]any{"kind": "server"}, "key": map[string]any{"plain": "sk-" + name}}, http.StatusCreated, &ch)
	p.call(http.MethodPost, "/api/catalog/"+p.model.ID+"/bind", map[string]any{"version": p.model.Version, "channel": ch.ID,
		"upstream": upstream}, http.StatusOK, &p.model)
}

// chat is an old POST /v1/chat body; session "" starts a conversation.
func (p *compatProc) chat(runID, session, text string) map[string]any {
	b := map[string]any{"runId": runID, "messages": []any{map[string]any{"role": "user",
		"content": []any{map[string]any{"type": "text", "text": text}}}},
		"forwardedProps": map[string]any{"agent": p.agent, "mode": "chat"}}
	if session != "" {
		b["sessionId"] = session
	}
	return b
}

// frame is one old SSE event.
type frame struct {
	id string
	ev map[string]any
}

func (f frame) typ() string { s, _ := f.ev["type"].(string); return s }

// oldStream is an open old event stream.
type oldStream struct {
	t    *testing.T
	resp *http.Response
	sc   *bufio.Scanner
}

// open sends req and returns its stream; a status other than 200 fails.
func (p *compatProc) open(req *http.Request) *oldStream {
	p.t.Helper()
	resp, err := testClient.Do(req)
	if err != nil {
		p.t.Fatal(err)
	}
	p.t.Cleanup(func() { resp.Body.Close() })
	if resp.StatusCode != http.StatusOK || !strings.HasPrefix(resp.Header.Get("Content-Type"), "text/event-stream") {
		b, _ := io.ReadAll(resp.Body)
		p.t.Fatalf("%s %s = %d %s, want a stream", req.Method, req.URL.Path, resp.StatusCode, b)
	}
	return &oldStream{t: p.t, resp: resp, sc: bufio.NewScanner(resp.Body)}
}

// next reads the next frame; ok is false at the end of the stream.
func (s *oldStream) next() (frame, bool) {
	var f frame
	for s.sc.Scan() {
		line := s.sc.Text()
		switch {
		case strings.HasPrefix(line, "id: "):
			f.id = strings.TrimPrefix(line, "id: ")
		case strings.HasPrefix(line, "data: "):
			if err := json.Unmarshal([]byte(strings.TrimPrefix(line, "data: ")), &f.ev); err != nil {
				s.t.Fatalf("frame %q: %v", line, err)
			}
			return f, true
		}
	}
	return f, false
}

// until reads frames through the first of type typ and returns them.
func (s *oldStream) until(typ string) []frame {
	s.t.Helper()
	var fs []frame
	for {
		f, ok := s.next()
		if !ok {
			s.t.Fatalf("stream ended before %s: %v", typ, types(fs))
		}
		fs = append(fs, f)
		if f.typ() == typ {
			return fs
		}
	}
}

// rest reads the stream to its end.
func (s *oldStream) rest() []frame {
	var fs []frame
	for f, ok := s.next(); ok; f, ok = s.next() {
		fs = append(fs, f)
	}
	return fs
}

func types(fs []frame) []string {
	out := make([]string, len(fs))
	for i, f := range fs {
		out[i] = f.typ()
	}
	return out
}

// lastID is the id of the last frame of fs that has one.
func lastID(fs []frame) string {
	for i := len(fs) - 1; i >= 0; i-- {
		if fs[i].id != "" {
			return fs[i].id
		}
	}
	return ""
}
