package wiretest

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/host/domain"
	"github.com/mochyai/mochy/internal/host/wire"
	"github.com/mochyai/mochy/internal/kernel"
	machineapp "github.com/mochyai/mochy/internal/machine/app"
	"github.com/mochyai/mochy/internal/machine/app/localroot"
)

// claudeEvents is an Anthropic event stream of one reply whose content
// blocks are given as content_block_start bodies, each followed, when its
// partial JSON is set, by one input_json_delta.
func claudeEvents(stop string, blocks ...[2]string) string {
	var b strings.Builder
	ev := func(name, data string) { b.WriteString("event: " + name + "\ndata: " + data + "\n\n") }
	ev("message_start", `{"type":"message_start","message":{"id":"msg_1","type":"message","role":"assistant",`+
		`"model":"claude-test","content":[],"usage":{"input_tokens":10,"output_tokens":1}}}`)
	for i, bl := range blocks {
		idx := string(rune('0' + i))
		ev("content_block_start", `{"type":"content_block_start","index":`+idx+`,"content_block":`+bl[0]+`}`)
		if bl[1] != "" {
			ev("content_block_delta", `{"type":"content_block_delta","index":`+idx+`,"delta":{"type":"input_json_delta","partial_json":`+
				string(must(json.Marshal(bl[1])))+`}}`)
		}
		ev("content_block_stop", `{"type":"content_block_stop","index":`+idx+`}`)
	}
	ev("message_delta", `{"type":"message_delta","delta":{"stop_reason":"`+stop+`"},"usage":{"output_tokens":5}}`)
	ev("message_stop", `{"type":"message_stop"}`)
	return b.String()
}

func must(b []byte, err error) []byte {
	if err != nil {
		panic(err)
	}
	return b
}

// claudeRequest is the part of a Messages API request the test reads.
type claudeRequest struct {
	Tools      []map[string]any `json:"tools"`
	ToolChoice map[string]any   `json:"tool_choice"`
	Thinking   map[string]any   `json:"thinking"`
	Messages   []struct {
		Role    string `json:"role"`
		Content any    `json:"content"`
	} `json:"messages"`
	raw string
}

func (c claudeRequest) searching() bool {
	for _, t := range c.Tools {
		if t["type"] == "web_search_20250305" {
			return true
		}
	}
	return false
}

// fakeClaude answers a conversation that calls WebSearch once and the
// search request that call makes, keeping every request.
type fakeClaude struct {
	mu   sync.Mutex
	reqs []claudeRequest
}

func (f *fakeClaude) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(r.Body)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	var c claudeRequest
	if err := json.Unmarshal(body, &c); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	c.raw = string(body)
	f.mu.Lock()
	f.reqs = append(f.reqs, c)
	f.mu.Unlock()
	w.Header().Set("Content-Type", "text/event-stream")
	var reply string
	switch {
	case c.searching():
		reply = claudeEvents("end_turn",
			[2]string{`{"type":"server_tool_use","id":"srvtoolu_1","name":"web_search","input":{}}`, `{"query":"go generics"}`},
			[2]string{`{"type":"web_search_tool_result","tool_use_id":"srvtoolu_1","content":[` +
				`{"type":"web_search_result","title":"Tutorial: Getting started with generics","url":"https://go.dev/doc/tutorial/generics","encrypted_content":"e1","page_age":null},` +
				`{"type":"web_search_result","title":"An Introduction To Generics","url":"https://go.dev/blog/intro-generics","encrypted_content":"e2","page_age":null}]}`, ""},
			[2]string{`{"type":"text","text":"OK"}`, ""})
	case strings.Contains(c.raw, `"tool_result"`):
		reply = claudeEvents("end_turn", [2]string{`{"type":"text","text":"done"}`, ""})
	default:
		reply = claudeEvents("tool_use",
			[2]string{`{"type":"tool_use","id":"toolu_1","name":"WebSearch","input":{}}`, `{"query":"go generics"}`})
	}
	_, _ = io.WriteString(w, reply)
}

func (f *fakeClaude) requests() []claudeRequest {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]claudeRequest(nil), f.reqs...)
}

// On the desktop, with no search configured anywhere, WebSearch is in the
// tool set and searches with the conversation model's own search: one
// extra request on the model's channel carries the provider's search tool
// without forcing tool_choice; the conversation's requests never carry it;
// the call's result is the hits the search found, as a hosted provider's
// would read.
func TestDesktopWebSearchUsesTheModelsSearch(t *testing.T) {
	t.Parallel()
	up := &fakeClaude{}
	srv := httptest.NewServer(up)
	t.Cleanup(srv.Close)
	deploy := &wire.DeployConfig{DefaultModel: "claude-test", Channels: []wire.DeployChannel{{ID: "claude", Name: "claude",
		Format: "anthropic", BaseURL: srv.URL, Key: kernel.NewSecret("sk-up"), Models: []wire.DeployBinding{{ID: "claude-test"}}}}}
	noMachine := func(context.Context, *machineapp.Service, kernel.OwnerID, string, *localroot.Root) (io.Closer, error) {
		return io.NopCloser(nil), nil
	}
	rt := assembleWith(t, sqliteDB(t), wire.Options{Deploy: deploy, LocalMachine: noMachine},
		func(r *domain.RawConfig) { r.Form = domain.FormDesktop })
	p := &wireProc{t: t, rt: rt, srv: httptest.NewServer(rt.Handler()), client: &http.Client{Timeout: 30 * time.Second}}
	t.Cleanup(p.srv.Close)
	p.start()

	body := map[string]any{
		"key":     "search-run",
		"message": map[string]any{"content": "find go generics docs"},
		"agent": map[string]any{
			"inline": map[string]any{
				"instructions": "test",
				"tools":        []string{"web"},
				"skills":       []string{},
			},
		},
	}
	p.send("", body)

	reqs := up.requests()
	var chats, searches []claudeRequest
	for _, r := range reqs {
		if r.searching() {
			searches = append(searches, r)
		} else {
			chats = append(chats, r)
		}
	}
	if len(chats) != 2 || len(searches) != 1 {
		t.Fatalf("%d conversation and %d search requests, want 2 and 1", len(chats), len(searches))
	}
	for i, c := range chats {
		var names []string
		for _, tl := range c.Tools {
			names = append(names, tl["name"].(string))
		}
		if !strings.Contains(strings.Join(names, ","), "WebSearch") || strings.Contains(c.raw, "web_search_20250305") {
			t.Fatalf("conversation request %d tools %v", i, names)
		}
	}
	s := searches[0]
	tool := s.Tools[0]
	if len(s.Tools) != 1 || tool["name"] != "web_search" || tool["max_uses"] != float64(1) {
		t.Fatalf("search tools %v", s.Tools)
	}
	if len(s.ToolChoice) != 0 || s.Thinking["type"] != "adaptive" {
		t.Fatalf("search tool_choice %v thinking %v", s.ToolChoice, s.Thinking)
	}
	if !strings.Contains(s.raw, "go generics") {
		t.Fatalf("the search request lacks the query: %s", s.raw)
	}
	result := chats[1].raw
	for _, want := range []string{`Web search results for query: \"go generics\"`,
		`\"url\":\"https://go.dev/doc/tutorial/generics\"`, `\"title\":\"An Introduction To Generics\"`} {
		if !strings.Contains(result, want) {
			t.Fatalf("the tool result lacks %s:\n%s", want, result)
		}
	}
}

// The frontend reaches web settings through /api/tools/web-settings
// (with CORS and OPTIONS preflight).
func TestWebSettingsNativeRoute(t *testing.T) {
	t.Parallel()
	rt := assemble(t, sqliteDB(t))
	h := rt.Handler()
	opt := httptest.NewRequest(http.MethodOptions, "/api/tools/web-settings", nil)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, opt)
	if rec.Code != http.StatusNoContent || rec.Header().Get("Access-Control-Allow-Origin") != "*" {
		t.Fatalf("OPTIONS = %d acao=%q", rec.Code, rec.Header().Get("Access-Control-Allow-Origin"))
	}
	do := func(method, path, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		return w
	}
	put := do(http.MethodPut, "/api/tools/web-settings", `{"method":"provider","provider":"exa","fetch_method":"direct","keys":{"exa":"sk-1"}}`)
	if put.Code != http.StatusOK || put.Header().Get("Access-Control-Allow-Origin") != "*" || strings.Contains(put.Body.String(), "sk-1") {
		t.Fatalf("PUT = %d acao=%q body=%s", put.Code, put.Header().Get("Access-Control-Allow-Origin"), put.Body)
	}
	get := do(http.MethodGet, "/api/tools/web-settings", "")
	if get.Code != http.StatusOK || !strings.Contains(get.Body.String(), `"provider":"exa"`) || !strings.Contains(get.Body.String(), `"exa":true`) {
		t.Fatalf("GET /api/tools/web-settings = %d %s", get.Code, get.Body)
	}
}
