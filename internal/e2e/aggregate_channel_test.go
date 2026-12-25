//go:build e2e

package e2e

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/testkit/fakeoai"
)

func aggregateDeploy(t *testing.T, dir string, first, second *fakeoai.Server) string {
	t.Helper()
	return writeSourceDeploy(t, dir, first.URL(), "openai", second.URL(), false)
}

func writeSourceDeploy(t *testing.T, dir, firstURL, firstFormat, secondURL string, disableSecond bool) string {
	t.Helper()
	conf := filepath.Join(dir, "deploy.yaml")
	content := fmt.Sprintf(`eino:
  default_model: published
  default_models: [{id: published, name: Published, context_window: 128000}]
  retry: {max_retries: 3}
  channels:
    - id: public
      retry: {max_retries: 0}
      models: [{id: published, source_order: [{source: private-a, api_model_id: private-a-model}, private-b]}]
      sources:
        - {id: private-b, disabled: %t, format: openai, base_url: %q, api_key: example, models: [{id: published, api_model_id: private-b-model}]}
        - {id: private-a, format: %s, base_url: %q, api_key: example, models: [{id: published, api_model_id: private-a-model}]}
`, disableSecond, secondURL, firstFormat, firstURL)
	if err := os.WriteFile(conf, []byte(content), 0600); err != nil {
		t.Fatal(err)
	}
	return conf
}

func TestDeploymentChannelSwitchesSourcesPrivately(t *testing.T) {
	t.Parallel()
	first := fakeoai.New(t, fakeoai.Fail(503, "private-source-failure"))
	second := fakeoai.New(t, fakeoai.Text("done"))
	dir := t.TempDir()
	conf := aggregateDeploy(t, dir, first, second)
	s := startServer(t, "server", sqliteEngine.dsn(t), filepath.Join(dir, "state"), "--deploy-config", conf)
	adm := newAggregateRun(s)
	events := s.follow(adm, "").toEnd(t)
	requireReply(t, events, "done")
	if chatCalls(first) != 1 || chatCalls(second) != 1 || len(modelNotices(t, events)) != 0 {
		t.Fatalf("stream %s, replies %q, calls %d/%d", types(events), text(events), chatCalls(first), chatCalls(second))
	}
	var history struct {
		Entries []struct{ Body json.RawMessage }
	}
	s.call(http.MethodGet, "/api/branches/"+adm.Branch+"/history", nil, http.StatusOK, &history)
	if len(history.Entries) == 0 {
		t.Fatal("missing history")
	}
	for _, entry := range history.Entries {
		if strings.Contains(string(entry.Body), "private:") || strings.Contains(string(entry.Body), "private-") {
			t.Fatalf("private origin in history: %s", entry.Body)
		}
	}
	for _, e := range events {
		if strings.Contains(string(e.Raw), "private-") {
			t.Fatalf("private source in %s", e.Raw)
		}
	}
}

func TestTakeoverResumesSelectedSource(t *testing.T) {
	t.Parallel()
	testSourceTakeover(t, pgEngine.dsn(t), false)
}

func TestTakeoverReplacesDisabledSource(t *testing.T) {
	t.Parallel()
	t.Run("pg", func(t *testing.T) { testSourceTakeover(t, pgEngine.dsn(t), true) })
}

func testSourceTakeover(t *testing.T, dsn string, disableSecond bool) {
	t.Helper()
	dir := t.TempDir()
	first := fakeoai.New(t, fakeoai.Fail(503, "first unavailable"), fakeoai.Text("new source"))
	gate := fakeoai.NewGate()
	second := fakeoai.New(t, held(gate, "par", "tial", "ly"), fakeoai.Text("complete"))
	conf := aggregateDeploy(t, dir, first, second)
	flags := append([]string{"--deploy-config", conf}, leaseFlags...)
	a := startServer(t, "A", dsn, filepath.Join(dir, "a"), flags...)
	adm := newAggregateRun(a)
	seen := a.follow(adm, "").until(t, func(e event) bool { return e.Type == "TEXT_MESSAGE_CONTENT" })
	a.kill()
	wantText, wantFirst, wantSecond := "complete", 1, 2
	if disableSecond {
		writeSourceDeploy(t, dir, first.URL(), "openai", second.URL(), true)
		wantText, wantFirst, wantSecond = "new source", 2, 1
	}
	b := startServer(t, "B", dsn, filepath.Join(dir, "b"), flags...)
	events := b.resume(adm, seen[len(seen)-1].ID).toEnd(t)
	b.checkCompleted(adm, events, wantText)
	if chatCalls(first) != wantFirst || chatCalls(second) != wantSecond || len(modelNotices(t, events)) != 0 {
		t.Fatalf("resumed stream %s, text %q, calls %d/%d", types(events), text(events), chatCalls(first), chatCalls(second))
	}
	gate.Release()
}

func newAggregateRun(s *proc) admission {
	return s.newTree(newAggregateAgent(s), "hello")
}

func newAggregateAgent(s *proc) string {
	var agent struct{ ID string }
	s.call(http.MethodPost, "/api/agents", map[string]any{"id": "group-test", "spec": map[string]any{"name": "Test", "mode": "chat", "instructions": "Reply briefly."}}, http.StatusCreated, &agent)
	return agent.ID
}

func TestSourceSwitchAfterPartialOutput(t *testing.T) {
	t.Parallel()
	first := fakeoai.New(t, fakeoai.Reply{Content: []string{"partial", " output", " abandoned", " tail"}, Inject: fakeoai.MalformedChunk, InjectBefore: 3})
	second := fakeoai.New(t, fakeoai.Text("replacement"))
	dir := t.TempDir()
	s := startServer(t, "server", sqliteEngine.dsn(t), filepath.Join(dir, "state"), "--deploy-config", aggregateDeploy(t, dir, first, second))
	adm := newAggregateRun(s)
	es := s.follow(adm, "").toEnd(t)
	h := s.checkCompleted(adm, es, "replacement")
	if len(modelNotices(t, es)) != 0 || len(h) < 3 || !strings.Contains(h[len(h)-2].text(), "partial") ||
		!h[len(h)-2].Body.Superseded || !h[len(h)-2].Body.Incomplete {
		t.Fatalf("events %s; history %+v", types(es), h)
	}
}

func TestSkipActiveSourceFromPeer(t *testing.T) {
	t.Parallel()
	dsn, dir := pgEngine.dsn(t), t.TempDir()
	gate := fakeoai.NewGate()
	first := fakeoai.New(t, held(gate, "par", "tial", "ly"))
	second := fakeoai.New(t, fakeoai.Text("hidden backup"))
	direct := fakeoai.New(t, fakeoai.Text("selected public channel"))
	conf := aggregateDeploy(t, dir, first, second)
	file, err := os.OpenFile(conf, os.O_APPEND|os.O_WRONLY, 0600)
	if err != nil {
		t.Fatal(err)
	}
	_, err = fmt.Fprintf(file, "    - {id: fallback, format: openai, base_url: %q, api_key: example, models: [{id: published}]}\n", direct.URL())
	if closeErr := file.Close(); closeErr != nil {
		t.Fatal(closeErr)
	}
	if err != nil {
		t.Fatal(err)
	}
	a := startServer(t, "A", dsn, filepath.Join(dir, "a"), "--deploy-config", conf)
	b := startServer(t, "B", dsn, filepath.Join(dir, "b"), "--deploy-config", conf)
	b.signal(syscall.SIGSTOP)
	adm := newAggregateRun(a)
	select {
	case <-gate.Reached():
	case <-time.After(15 * time.Second):
		b.signal(syscall.SIGCONT)
		t.Fatal("source did not receive request")
	}
	b.signal(syscall.SIGCONT)
	b.call(http.MethodPost, "/api/branches/"+adm.Branch+"/switch-channel", nil, http.StatusOK, nil)
	es := a.follow(adm, "").toEnd(t)
	gate.Release()
	b.checkCompleted(adm, es, "selected public channel")
	if chatCalls(second) != 0 || chatCalls(direct) != 1 {
		t.Fatalf("end %s, calls %d/%d", types(es), chatCalls(second), chatCalls(direct))
	}
}

func TestPartialSourceToolCallIsNeverExecuted(t *testing.T) {
	t.Parallel()
	partial := fakeoai.Reply{
		ToolCalls: []fakeoai.ToolCall{{ID: "abandoned-call", Name: "update_plan", ArgPieces: []string{`{"todos":[`, `]}`}}},
		Inject:    fakeoai.MalformedChunk, InjectBefore: 2,
	}
	first := fakeoai.New(t, partial)
	second := fakeoai.New(t, fakeoai.Reply{ToolCalls: []fakeoai.ToolCall{{ID: "complete-call", Name: "update_plan", Arguments: todoArgs}}}, fakeoai.Text("done"))
	s := startServer(t, "server", sqliteEngine.dsn(t), t.TempDir(), "--deploy-config", aggregateDeploy(t, t.TempDir(), first, second))
	var agent struct{ ID string }
	s.call(http.MethodPost, "/api/agents", map[string]any{"id": "with-todo", "spec": map[string]any{"name": "With todo", "mode": "agent", "tool_groups": []string{"todo"}}}, http.StatusCreated, &agent)
	adm := s.newTree(agent.ID, "plan it")
	events := s.follow(adm, "").toEnd(t)
	s.checkCompleted(adm, events, "done")
	if len(modelNotices(t, events)) != 0 || chatCalls(first) != 1 || chatCalls(second) != 2 {
		t.Fatalf("events %s; calls %d/%d", types(events), chatCalls(first), chatCalls(second))
	}
	var toolResults int
	for _, e := range events {
		if e.Type == "TOOL_CALL_RESULT" {
			toolResults++
			if !strings.Contains(e.Raw, "complete-call") {
				t.Fatalf("unexpected tool result %s", e.Raw)
			}
		}
	}
	if toolResults != 1 {
		t.Fatalf("tool results %d, want one", toolResults)
	}
	last := string(second.ChatRequests()[1].Body)
	if strings.Contains(last, "abandoned-call") || !strings.Contains(last, "complete-call") {
		t.Fatalf("next round included the wrong tool call: %s", last)
	}
}

func TestSourceSwitchAfterReasoningAndImage(t *testing.T) {
	t.Parallel()
	first := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.Contains(r.URL.Path, "streamGenerateContent") {
			t.Errorf("unexpected upstream request %s", r.URL.Path)
		}
		w.Header().Set("Content-Type", "text/event-stream")
		const frame = `{"candidates":[{"content":{"role":"model","parts":[{"text":"draft reasoning","thought":true},{"inlineData":{"mimeType":"image/png","data":"iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mP8/x8AAwMCAO+jUaUAAAAASUVORK5CYII="}}]}}]}`
		if _, err := fmt.Fprintf(w, "data: %s\n\ndata: {broken\n\n", frame); err != nil {
			t.Error(err)
		}
	}))
	defer first.Close()
	backup := fakeoai.New(t, fakeoai.Text("replacement"))
	cfg := writeSourceDeploy(t, t.TempDir(), first.URL, "google", backup.URL(), false)
	s := startServer(t, "server", sqliteEngine.dsn(t), t.TempDir(), "--deploy-config", cfg)
	adm := newAggregateRun(s)
	events := s.follow(adm, "").toEnd(t)
	h := s.checkCompleted(adm, events, "replacement")
	if len(modelNotices(t, events)) != 0 || chatCalls(backup) != 1 || len(h) < 3 {
		t.Fatalf("events %s; history %s", types(events), texts(h))
	}
	partial, last := h[len(h)-2], h[len(h)-1]
	var image, reasoning bool
	for _, p := range partial.Body.Parts {
		image = image || p.Type == "image"
		reasoning = reasoning || (p.Type == "reasoning" && p.Text == "draft reasoning")
	}
	if !image || !reasoning || !partial.Body.Superseded || !partial.Body.Incomplete || len(last.Body.Parts) != 1 {
		t.Fatalf("partial %s; replacement %s", partial.Raw, last.Raw)
	}
}
