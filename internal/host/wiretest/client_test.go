package wiretest

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/testkit/fakeoai"
)

type client struct {
	t                     *testing.T
	h                     http.Handler
	agent, model, channel string
	credential            string
}

func newClient(t *testing.T, db store.DB, up *fakeoai.Server) *client {
	t.Helper()
	rt := assemble(t, db)
	if err := rt.Start(t.Context()); err != nil {
		t.Fatal(err)
	}
	return clientAs(t, rt.Handler(), up, token)
}

func clientAs(t *testing.T, h http.Handler, up *fakeoai.Server, credential string) *client {
	t.Helper()
	c := &client{t: t, h: h, credential: credential}
	var ch, m, a struct {
		ID      string `json:"id"`
		Version int    `json:"version"`
	}
	c.call("POST", "/api/channels", map[string]any{"name": "test", "base_url": up.URL(), "format": "openai", "location": map[string]any{"kind": "server"}, "key": map[string]any{"plain": "test-key"}}, 201, &ch)
	c.call("POST", "/api/catalog", map[string]any{"name": "Test", "capabilities": map[string]any{"in": []string{"text"}, "out": []string{"text"}, "context_window": 128000, "max_output": 8192}}, 201, &m)
	c.call("POST", "/api/catalog/"+m.ID+"/bind", map[string]any{"version": m.Version, "channel": ch.ID, "upstream": "test-model"}, 200, nil)
	c.call("POST", "/api/agents", map[string]any{"id": "test-agent", "spec": map[string]any{"name": "Test", "instructions": "test", "model": m.ID, "mode": "chat", "tool_groups": []string{}, "skills": []string{}}}, 201, &a)
	c.agent, c.model, c.channel = a.ID, m.ID, ch.ID
	return c
}

func (c *client) request(method, path, body, credential string, headers ...string) *httptest.ResponseRecorder {
	c.t.Helper()
	req := httptest.NewRequestWithContext(c.t.Context(), method, path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+credential)
	if strings.HasSuffix(strings.SplitN(path, "?", 2)[0], "/terminal") {
		req.Header.Set("Origin", "http://"+req.Host)
		req.Header.Set("Connection", "Upgrade")
		req.Header.Set("Upgrade", "websocket")
		req.Header.Set("Sec-WebSocket-Protocol", "terminal.v1")
		req.Header.Set("Sec-WebSocket-Version", "13")
		req.Header.Set("Sec-WebSocket-Key", "dGhlIHNhbXBsZSBub25jZQ==")
	}
	for i := 0; i < len(headers); i += 2 {
		req.Header.Set(headers[i], headers[i+1])
	}
	rec := httptest.NewRecorder()
	c.h.ServeHTTP(rec, req)
	return rec
}
func (c *client) call(method, path string, body any, status int, out any) {
	c.t.Helper()
	var b bytes.Buffer
	if body != nil {
		if err := json.NewEncoder(&b).Encode(body); err != nil {
			c.t.Fatal(err)
		}
	}
	rec := c.request(method, path, b.String(), c.credential)
	if rec.Code != status {
		c.t.Fatalf("%s %s = %d %s, want %d", method, path, rec.Code, rec.Body.String(), status)
	}
	if out != nil {
		if err := json.Unmarshal(rec.Body.Bytes(), out); err != nil {
			c.t.Fatalf("%s %s: %s: %v", method, path, rec.Body.String(), err)
		}
	}
}
func (c *client) chat(key, text string) string {
	c.t.Helper()
	b, err := json.Marshal(map[string]any{
		"key":     key,
		"message": map[string]any{"content": text},
		"agent":   map[string]any{"preset_id": c.agent},
	})
	if err != nil {
		c.t.Fatal(err)
	}
	return string(b)
}
func frames(t *testing.T, body string) []map[string]any {
	t.Helper()
	var out []map[string]any
	for line := range strings.SplitSeq(body, "\n") {
		if data, ok := strings.CutPrefix(line, "data: "); ok {
			var f map[string]any
			if err := json.Unmarshal([]byte(data), &f); err != nil {
				t.Fatal(err)
			}
			out = append(out, f)
		}
	}
	return out
}
