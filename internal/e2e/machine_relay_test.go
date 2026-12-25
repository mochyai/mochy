//go:build e2e

package e2e

import (
	"net/http"
	"path/filepath"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/testkit/fakeoai"
)

// A channel sent from the user's computer: the real mochy client relays
// the model request, credential included, and streams the reply back; the
// call leaves one completed usage record. The device list says the
// computer sends model requests.
func TestModelRequestsGoThroughTheComputer(t *testing.T) {
	t.Parallel()
	if !supported() {
		t.Skip("the mochy client runs on darwin and linux only")
	}
	up := fakeoai.New(t, fakeoai.Reply{Content: []string{"from ", "the ", "computer"},
		Usage: &fakeoai.Usage{PromptTokens: 7, CompletionTokens: 3, TotalTokens: 10}})
	s := startServer(t, "server", sqliteEngine.dsn(t), filepath.Join(t.TempDir(), "state"), machinesConfig(t, 120)...)
	pc := pairComputer(t, s)
	pc.start()
	eventually(t, "the computer online", func() bool { return s.online(pc.id) })
	var list struct {
		Machines []struct {
			ID     string `json:"id"`
			Models bool   `json:"supports_model_requests"`
		} `json:"machines"`
	}
	s.call(http.MethodGet, "/api/machines", nil, http.StatusOK, &list)
	if len(list.Machines) != 1 || !list.Machines[0].Models {
		t.Fatalf("machines %+v", list.Machines)
	}

	agent := computerAgent(s, up.URL(), pc.id)

	start := time.Now().UTC().Add(-time.Minute)
	adm := s.newTree(agent, "hi")
	if es := s.follow(adm, "").toEnd(t); text(es) != "from the computer" || es[len(es)-1].Type != "RUN_FINISHED" {
		t.Fatalf("reply %q after %s", text(es), types(es))
	}
	reqs := up.Requests()
	if len(reqs) != 1 || reqs[0].Header.Get("Authorization") != "Bearer sk-home" {
		t.Fatalf("upstream got %d requests: %+v", len(reqs), reqs)
	}
	if u := s.waitUsage(adm.Tree, start, 1); u[0].Status != "completed" || u[0].Usage == nil || u[0].Usage.Output != 3 {
		t.Fatalf("usage %+v", u[0])
	}
}

// computerAgent sets up an agent whose model is sent from the computer
// machine to the upstream at url, and returns its id.
func computerAgent(s *proc, url, machine string) string {
	var ch struct {
		ID string `json:"id"`
	}
	s.call(http.MethodPost, "/api/channels", map[string]any{
		"name": "home", "base_url": url, "format": "openai",
		"location": map[string]any{"kind": "machine", "machine_id": machine}, "key": map[string]any{"plain": "sk-home"},
	}, http.StatusCreated, &ch)
	var m struct {
		ID      string `json:"id"`
		Version int    `json:"version"`
	}
	s.call(http.MethodPost, "/api/catalog", map[string]any{"name": "Home", "capabilities": map[string]any{
		"in": []string{"text"}, "out": []string{"text"}, "context_window": 128000, "max_output": 8192}}, http.StatusCreated, &m)
	s.call(http.MethodPost, "/api/catalog/"+m.ID+"/bind", map[string]any{"version": m.Version, "channel": ch.ID, "upstream": upstreamModel},
		http.StatusOK, nil)
	var a struct {
		ID string `json:"id"`
	}
	s.call(http.MethodPost, "/api/agents", map[string]any{"id": "home", "spec": map[string]any{"name": "home",
		"instructions": "You are a test agent.", "model": m.ID, "mode": "chat", "tool_groups": []string{}, "skills": []string{}}},
		http.StatusCreated, &a)
	return a.ID
}
