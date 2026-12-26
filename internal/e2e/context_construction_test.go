//go:build e2e

package e2e

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/mochyai/mochy/internal/model/data/protocol/prefixtest"
	modeldomain "github.com/mochyai/mochy/internal/model/domain"
	"github.com/mochyai/mochy/internal/msg/wire"
	loopdomain "github.com/mochyai/mochy/internal/run/domain/loop"
	"github.com/mochyai/mochy/internal/testkit"
	"github.com/mochyai/mochy/internal/testkit/fakeoai"
)

func configureModel(c *client, up *fakeoai.Server, id string) string {
	c.t.Helper()
	var ch struct {
		ID string `json:"id"`
	}
	c.call(http.MethodPost, "/api/channels", map[string]any{
		"name": id, "base_url": up.URL(), "format": "openai",
		"location": map[string]any{"kind": "server"}, "key": map[string]any{"plain": "sk-" + id},
	}, http.StatusCreated, &ch)
	var m struct {
		ID      string `json:"id"`
		Version int    `json:"version"`
	}
	c.call(http.MethodPost, "/api/catalog", map[string]any{
		"name": "Fake " + id, "capabilities": map[string]any{
			"in": []string{"text"}, "out": []string{"text"}, "context_window": 128000, "max_output": 8192,
		},
	}, http.StatusCreated, &m)
	c.call(http.MethodPost, "/api/catalog/"+m.ID+"/bind", map[string]any{
		"version": m.Version, "channel": ch.ID, "upstream": upstreamModel,
	}, http.StatusOK, nil)
	return m.ID
}

func createPreset(c *client, id, modelID, name, desc, instructions, mode string, groups, skills []string) (string, int) {
	c.t.Helper()
	if groups == nil {
		groups = []string{}
	}
	if skills == nil {
		skills = []string{}
	}
	var out struct {
		ID      string `json:"id"`
		Version int    `json:"version"`
	}
	c.call(http.MethodPost, "/api/agents", map[string]any{
		"id": id,
		"spec": map[string]any{
			"name":         name,
			"description":  desc,
			"instructions": instructions,
			"model":        modelID,
			"mode":         mode,
			"tool_groups":  groups,
			"skills":       skills,
		},
	}, http.StatusCreated, &out)
	return out.ID, out.Version
}

func writeSkillFile(t *testing.T, root, name, desc, body string) {
	t.Helper()
	dir := filepath.Join(root, name)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	content := "---\nname: " + name + "\ndescription: " + desc + "\n---\n" + body + "\n"
	if err := os.WriteFile(filepath.Join(dir, "SKILL.md"), []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func wirePrefixKey() prefixtest.Key {
	return prefixtest.Key{Format: modeldomain.FormatOpenAI, Origin: upstreamModel}
}

func recordWirePrefix(t *testing.T, g *prefixtest.Guard, label string, body []byte, allow prefixtest.Allow) prefixtest.Snapshot {
	t.Helper()
	snap, err := g.Record(wirePrefixKey(), body, allow)
	if err != nil {
		t.Fatalf("%s: %v", label, err)
	}
	return snap
}

func wireToolNames(t *testing.T, body []byte) []string {
	t.Helper()
	var req struct {
		Tools []struct {
			Function struct {
				Name string `json:"name"`
			} `json:"function"`
		} `json:"tools"`
	}
	if err := json.Unmarshal(body, &req); err != nil {
		t.Fatalf("decode tools: %v", err)
	}
	out := make([]string, len(req.Tools))
	for i, tl := range req.Tools {
		out[i] = tl.Function.Name
	}
	return out
}

func wireToolDescriptions(t *testing.T, body []byte) map[string]string {
	t.Helper()
	var req struct {
		Tools []struct {
			Function struct {
				Name        string `json:"name"`
				Description string `json:"description"`
			} `json:"function"`
		} `json:"tools"`
	}
	if err := json.Unmarshal(body, &req); err != nil {
		t.Fatalf("decode tool descriptions: %v", err)
	}
	out := make(map[string]string, len(req.Tools))
	for _, tl := range req.Tools {
		out[tl.Function.Name] = tl.Function.Description
	}
	return out
}

func wireToolResult(t *testing.T, body []byte, callID string) (string, bool) {
	t.Helper()
	var req struct {
		Messages []struct {
			Role       string `json:"role"`
			ToolCallID string `json:"tool_call_id"`
			Content    any    `json:"content"`
		} `json:"messages"`
	}
	if err := json.Unmarshal(body, &req); err != nil {
		t.Fatalf("decode messages: %v", err)
	}
	for _, m := range req.Messages {
		if m.Role == "tool" && m.ToolCallID == callID {
			if s, ok := m.Content.(string); ok {
				return s, true
			}
			b, _ := json.Marshal(m.Content)
			return string(b), true
		}
	}
	return "", false
}

func wireMessagesText(t *testing.T, body []byte) string {
	t.Helper()
	var req struct {
		Messages []struct {
			Content any `json:"content"`
		} `json:"messages"`
	}
	if err := json.Unmarshal(body, &req); err != nil {
		t.Fatalf("decode messages: %v", err)
	}
	var b strings.Builder
	for _, m := range req.Messages {
		if s, ok := m.Content.(string); ok {
			b.WriteString(s)
			b.WriteByte('\n')
		}
	}
	return b.String()
}

// assertMemoryInSnapshot checks that memory is sent once, in the context
// snapshot: the first message after the system prompt, a user message that
// opens with a reminder, and in no system message.
func assertMemoryInSnapshot(t *testing.T, body []byte, memory string) {
	t.Helper()
	if n := strings.Count(string(body), memory); n != 1 {
		t.Fatalf("memory %q appears %d times in the request, want once: %s", memory, n, body)
	}
	var req struct {
		Messages []struct {
			Role    string          `json:"role"`
			Content json.RawMessage `json:"content"`
		} `json:"messages"`
	}
	if err := json.Unmarshal(body, &req); err != nil {
		t.Fatalf("decode messages: %v", err)
	}
	for _, m := range req.Messages {
		if m.Role == "system" {
			if strings.Contains(string(m.Content), memory) {
				t.Fatalf("memory sent in a system message: %s", body)
			}
			continue
		}
		var text string
		if err := json.Unmarshal(m.Content, &text); err != nil || m.Role != "user" ||
			!strings.HasPrefix(text, "<system-reminder>") || !strings.Contains(text, memory) {
			t.Fatalf("first message after the system prompt is not the snapshot holding the memory: %s", body)
		}
		return
	}
	t.Fatalf("request has no message after the system prompt: %s", body)
}

// Multi-turn wire prefix remains byte-identical across turns, a full server
// restart, and a fork: true sub-agent inheriting the pre-delegation prefix.
func TestContextPrefixStableAcrossTurnsRestartsAndFork(t *testing.T) {
	t.Parallel()
	for _, eng := range []engine{sqliteEngine, pgEngine} {
		t.Run(eng.name, func(t *testing.T) {
			dsn := eng.dsn(t)
			stateDir := filepath.Join(t.TempDir(), "state")
			skillsDir := filepath.Join(t.TempDir(), "skills")
			writeSkillFile(t, skillsDir, "alpha", "Alpha skill", "Use alpha.")

			up := fakeoai.New(t,
				fakeoai.Text("answer 1"),
				fakeoai.Text("answer 2"),
				fakeoai.Reply{ToolCalls: []fakeoai.ToolCall{{
					ID:        "fork_call",
					Name:      "Agent",
					Arguments: `{"description":"Forked work","prompt":"do forked work","fork":true}`,
				}}},
				fakeoai.Text("child done"),
				fakeoai.Text("parent done"),
			)

			flags := []string{"--skills-dirs", skillsDir}
			s := startServer(t, "s1", dsn, stateDir, flags...)
			modelID := configureModel(s.client, up, "prefix")
			createPreset(s.client, "helper", modelID, "Helper", "Helper v1", "Help.", "chat", nil, nil)
			mainPreset, _ := createPreset(s.client, "main", modelID, "Main", "", "You are a test agent.",
				"agent", []string{"agent", "web"}, []string{"alpha"})

			adm1 := s.newTree(mainPreset, "turn 1")
			if es := s.follow(adm1, "").toEnd(t); text(es) != "answer 1" {
				t.Fatalf("turn 1 = %q after %s", text(es), types(es))
			}
			adm2 := s.send(adm1.Branch, mainPreset, "turn 2")
			if es := s.follow(adm2, "").toEnd(t); text(es) != "answer 2" {
				t.Fatalf("turn 2 = %q after %s", text(es), types(es))
			}

			s.terminate()
			s = startServer(t, "s2", dsn, stateDir, flags...)

			adm3 := s.send(adm1.Branch, mainPreset, "turn 3")
			if es := s.follow(adm3, "").toEnd(t); text(es) != "parent done" {
				t.Fatalf("turn 3 = %q after %s", text(es), types(es))
			}

			reqs := up.ChatRequests()
			if len(reqs) != 5 {
				t.Fatalf("upstream chat requests = %d, want 5", len(reqs))
			}

			parentGuard := prefixtest.NewGuard()
			recordWirePrefix(t, parentGuard, "turn1", reqs[0].Body, prefixtest.Allow{})
			recordWirePrefix(t, parentGuard, "turn2", reqs[1].Body, prefixtest.Allow{})
			recordWirePrefix(t, parentGuard, "turn3-after-restart", reqs[2].Body, prefixtest.Allow{})
			recordWirePrefix(t, parentGuard, "turn3-after-child", reqs[4].Body, prefixtest.Allow{})

			forkGuard := prefixtest.NewGuard()
			recordWirePrefix(t, forkGuard, "fork-base-turn1", reqs[0].Body, prefixtest.Allow{})
			recordWirePrefix(t, forkGuard, "fork-base-turn2", reqs[1].Body, prefixtest.Allow{})
			recordWirePrefix(t, forkGuard, "fork-base-turn3", reqs[2].Body, prefixtest.Allow{})
			recordWirePrefix(t, forkGuard, "fork-child", reqs[3].Body, prefixtest.Allow{})

			childBody := string(reqs[3].Body)
			if !strings.Contains(childBody, "do forked work") || !strings.Contains(childBody, "subagent-context") {
				t.Fatalf("forked child request missing fork prompt or subagent context: %s", childBody)
			}
		})
	}
}

// Tool declarations are grow-only within an Epoch across Agent -> Chat -> Agent
// and preset switches (fewer and more tools). Disabled tools stay declared,
// announce availability changes via delta, and fail explicitly without
// mounting any execution environment.
func TestToolSetMonotonicAcrossModeAndPresetSwitches(t *testing.T) {
	t.Parallel()
	for _, eng := range []engine{sqliteEngine, pgEngine} {
		t.Run(eng.name, func(t *testing.T) {
			up := fakeoai.New(t,
				fakeoai.Text("ready"),
				fakeoai.Reply{ToolCalls: []fakeoai.ToolCall{{
					ID: "dis_chat", Name: "exec_command", Arguments: `{"cmd":"echo nope"}`,
				}}},
				fakeoai.Text("chat done"),
				fakeoai.Text("back to agent"),
				fakeoai.Reply{ToolCalls: []fakeoai.ToolCall{{
					ID: "dis_fewer", Name: "exec_command", Arguments: `{"cmd":"echo nope"}`,
				}}},
				fakeoai.Text("fewer done"),
				fakeoai.Text("more tools"),
			)

			s := startServer(t, "server", eng.dsn(t), filepath.Join(t.TempDir(), "state"))
			modelID := configureModel(s.client, up, "mono")
			const inst = "You are a monotonic tool agent."
			agentFull, _ := createPreset(s.client, "agent-full", modelID, "Full", "", inst, "agent", []string{"shell", "web"}, nil)
			chatOnly, _ := createPreset(s.client, "chat-only", modelID, "Chat", "", inst, "chat", nil, nil)
			agentFewer, _ := createPreset(s.client, "agent-fewer", modelID, "Fewer", "", inst, "agent", []string{"web"}, nil)
			agentMore, _ := createPreset(s.client, "agent-more", modelID, "More", "", inst, "agent", []string{"shell", "web", "s3"}, nil)

			adm1 := s.newTree(agentFull, "start agent")
			if es := s.follow(adm1, "").toEnd(t); text(es) != "ready" {
				t.Fatalf("turn 1 = %q after %s", text(es), types(es))
			}
			adm2 := s.send(adm1.Branch, chatOnly, "switch to chat")
			if es := s.follow(adm2, "").toEnd(t); text(es) != "chat done" {
				t.Fatalf("turn 2 = %q after %s", text(es), types(es))
			}
			adm3 := s.send(adm1.Branch, agentFull, "back to agent")
			if es := s.follow(adm3, "").toEnd(t); text(es) != "back to agent" {
				t.Fatalf("turn 3 = %q after %s", text(es), types(es))
			}
			adm4 := s.send(adm1.Branch, agentFewer, "switch to fewer")
			if es := s.follow(adm4, "").toEnd(t); text(es) != "fewer done" {
				t.Fatalf("turn 4 = %q after %s", text(es), types(es))
			}
			adm5 := s.send(adm1.Branch, agentMore, "switch to more")
			if es := s.follow(adm5, "").toEnd(t); text(es) != "more tools" {
				t.Fatalf("turn 5 = %q after %s", text(es), types(es))
			}

			reqs := up.ChatRequests()
			if len(reqs) != 7 {
				t.Fatalf("upstream chat requests = %d, want 7", len(reqs))
			}

			g := prefixtest.NewGuard()
			recordWirePrefix(t, g, "t1-agent", reqs[0].Body, prefixtest.Allow{})
			recordWirePrefix(t, g, "t2-chat-r1", reqs[1].Body, prefixtest.Allow{})
			recordWirePrefix(t, g, "t2-chat-r2", reqs[2].Body, prefixtest.Allow{})
			recordWirePrefix(t, g, "t3-agent", reqs[3].Body, prefixtest.Allow{})
			recordWirePrefix(t, g, "t4-fewer-r1", reqs[4].Body, prefixtest.Allow{})
			recordWirePrefix(t, g, "t4-fewer-r2", reqs[5].Body, prefixtest.Allow{})
			recordWirePrefix(t, g, "t5-more", reqs[6].Body, prefixtest.Allow{ToolsAdded: true})

			baseTools := wireToolNames(t, reqs[0].Body)
			if !slices.Contains(baseTools, "exec_command") {
				t.Fatalf("base tools missing exec_command: %v", baseTools)
			}
			if got := wireToolNames(t, reqs[1].Body); !slices.Equal(got, baseTools) {
				t.Fatalf("chat mode tools changed from %v to %v", baseTools, got)
			}
			if !strings.Contains(string(reqs[1].Body), "exec_command") {
				t.Fatalf("chat mode request missing disabled delta for exec_command")
			}
			for _, tc := range []struct {
				reqIdx int
				callID string
			}{
				{2, "dis_chat"},
				{5, "dis_fewer"},
			} {
				res, ok := wireToolResult(t, reqs[tc.reqIdx].Body, tc.callID)
				if !ok || !strings.Contains(res, loopdomain.TextToolDisabled) {
					t.Fatalf("call %s tool result = %q (ok=%v), want %q", tc.callID, res, ok, loopdomain.TextToolDisabled)
				}
			}

			var env struct {
				Focus struct {
					Kind string `json:"kind"`
				} `json:"focus"`
			}
			s.call(http.MethodGet, "/api/branches/"+adm1.Branch+"/environment", nil, http.StatusOK, &env)
			if env.Focus.Kind != "none" && env.Focus.Kind != "" {
				t.Fatalf("disabled exec_command mounted environment focus %+v, want none", env.Focus)
			}
			for _, runID := range []string{adm2.Run, adm4.Run} {
				var q struct {
					Questions []json.RawMessage `json:"questions"`
				}
				s.call(http.MethodGet, "/api/runs/"+runID+"/questions", nil, http.StatusOK, &q)
				if len(q.Questions) != 0 {
					t.Fatalf("run %s asked %d questions for disabled tool, want 0", runID, len(q.Questions))
				}
			}

			moreTools := wireToolNames(t, reqs[6].Body)
			if len(moreTools) <= len(baseTools) || !slices.Equal(moreTools[:len(baseTools)], baseTools) {
				t.Fatalf("added tools did not append cleanly: base=%v more=%v", baseTools, moreTools)
			}
			tail := moreTools[len(baseTools):]
			if !slices.Contains(tail, "FileDownloadLink") || !slices.Contains(tail, "FileInfo") {
				t.Fatalf("appended tools %v missing s3 tools", tail)
			}
		})
	}
}

// Mid-run edits to selected local skills and saved agent presets are picked up
// at the next round boundary and delivered as a trailing delta without mutating
// static tool declarations or the prior message prefix.
func TestLiveSkillAndPresetEditsSurfaceAsNextRoundDelta(t *testing.T) {
	t.Parallel()
	skillsDir := filepath.Join(t.TempDir(), "skills")
	writeSkillFile(t, skillsDir, "alpha", "Alpha v1", "Body v1.")

	gate := fakeoai.NewGate()
	t.Cleanup(gate.Release)
	up := fakeoai.New(t,
		fakeoai.Reply{
			ToolCalls:  []fakeoai.ToolCall{{ID: "ls_1", Name: "ListSessions", Arguments: `{}`}},
			Hold:       gate,
			HoldBefore: 0,
		},
		fakeoai.Text("observed updates"),
	)

	s := startServer(t, "server", sqliteEngine.dsn(t), filepath.Join(t.TempDir(), "state"), "--skills-dirs", skillsDir)
	modelID := configureModel(s.client, up, "live")
	_, helperVer := createPreset(s.client, "helper", modelID, "Helper", "Helper v1", "Help.", "chat", nil, nil)
	mainPreset, _ := createPreset(s.client, "main", modelID, "Main", "", "You track live updates.",
		"agent", []string{"agent"}, []string{"alpha"})

	adm := s.newTree(mainPreset, "inspect sessions")
	st := s.follow(adm, "")
	reached(t, gate)

	writeSkillFile(t, skillsDir, "alpha", "Alpha v2", "Body v2.")
	s.call(http.MethodPut, "/api/agents/helper", map[string]any{
		"version": helperVer,
		"spec": map[string]any{
			"name":         "Helper",
			"description":  "Helper v2",
			"instructions": "Help.",
			"model":        modelID,
			"mode":         "chat",
			"tool_groups":  []string{},
			"skills":       []string{},
		},
	}, http.StatusOK, nil)
	gate.Release()

	if es := st.toEnd(t); text(es) != "observed updates" {
		t.Fatalf("run text = %q after %s", text(es), types(es))
	}

	reqs := up.ChatRequests()
	if len(reqs) != 2 {
		t.Fatalf("upstream chat requests = %d, want 2", len(reqs))
	}
	g := prefixtest.NewGuard()
	s0 := recordWirePrefix(t, g, "round1", reqs[0].Body, prefixtest.Allow{})
	s1 := recordWirePrefix(t, g, "round2", reqs[1].Body, prefixtest.Allow{})

	descs := wireToolDescriptions(t, reqs[0].Body)
	if strings.Contains(descs["activate_skill"], "Alpha v1") || strings.Contains(descs["Agent"], "Helper v1") {
		t.Fatalf("tool descriptions leaked dynamic catalog: activate_skill=%q Agent=%q", descs["activate_skill"], descs["Agent"])
	}
	if !strings.Contains(string(reqs[0].Body), "Alpha v1") || !strings.Contains(string(reqs[0].Body), "Helper v1") {
		t.Fatalf("round 1 epoch missing initial skill/preset summaries: %s", reqs[0].Body)
	}
	if len(s1.Messages) <= len(s0.Messages) {
		t.Fatalf("round 2 did not append delta messages: len %d -> %d", len(s0.Messages), len(s1.Messages))
	}
	deltaTail := strings.Join(s1.Messages[len(s0.Messages):], "\n")
	if !strings.Contains(deltaTail, "Alpha v2") || !strings.Contains(deltaTail, "Helper v2") {
		t.Fatalf("round 2 delta tail missing live edits: %s", deltaTail)
	}
}

// Compaction summarize reuses the active Epoch's prompt prefix, post-compaction
// opens a clean new Epoch dropping disabled zombie tools, and a crash after
// committing the segment recovers cleanly on the replacement server.
func TestCompactionRebakeAndCrashRecovery(t *testing.T) {
	t.Parallel()
	for _, eng := range []engine{sqliteEngine, pgEngine} {
		t.Run(eng.name, func(t *testing.T) {
			dsn := eng.dsn(t)
			dir := t.TempDir()
			stateA := filepath.Join(dir, "a")
			stateB := stateA
			if eng.name == "pg" {
				stateB = filepath.Join(dir, "b")
			}

			gate := fakeoai.NewGate()
			t.Cleanup(gate.Release)
			up := fakeoai.New(t,
				fakeoai.Text("turn 1 ok"),
				fakeoai.Text("turn 2 ok"),
				fakeoai.Fail(400, "This model's maximum context length is 4096 tokens"),
				fakeoai.Text("Summary of turns 1 and 2."),
				held(gate, "par", "tial", "ly"),
				fakeoai.Text("completed after takeover"),
			)

			a := startServer(t, "A", dsn, stateA, leaseFlags...)
			modelID := configureModel(a.client, up, "compact")
			const inst = "You handle compaction cleanly."
			agentFull, _ := createPreset(a.client, "full", modelID, "Full", "", inst, "agent", []string{"web", "s3"}, nil)
			chatOnly, _ := createPreset(a.client, "chat", modelID, "Chat", "", inst, "chat", nil, nil)

			adm1 := a.newTree(agentFull, "turn 1")
			if es := a.follow(adm1, "").toEnd(t); text(es) != "turn 1 ok" {
				t.Fatalf("turn 1 = %q after %s", text(es), types(es))
			}
			adm2 := a.send(adm1.Branch, chatOnly, "turn 2")
			if es := a.follow(adm2, "").toEnd(t); text(es) != "turn 2 ok" {
				t.Fatalf("turn 2 = %q after %s", text(es), types(es))
			}

			adm3 := a.send(adm1.Branch, chatOnly, "turn 3 overflows")
			stA := a.follow(adm3, "")
			stA.until(t, func(e event) bool { return e.Type == "TEXT_MESSAGE_CONTENT" })
			reached(t, gate)
			a.kill()

			b := startServer(t, "B", dsn, stateB, leaseFlags...)
			esB := b.follow(adm3, "").toEnd(t)
			if end := esB[len(esB)-1]; end.Type != "RUN_FINISHED" {
				t.Fatalf("takeover ended with %s after %s", end.Raw, types(esB))
			}
			if got := text(esB); got != "completed after takeover" {
				t.Fatalf("takeover text = %q, want %q", got, "completed after takeover")
			}

			reqs := up.ChatRequests()
			if len(reqs) != 6 {
				t.Fatalf("upstream chat requests = %d, want 6", len(reqs))
			}

			// Turn 1, Turn 2, and Turn 3 overflow advance monotonically on the
			// active Epoch; compaction summarize reuses the exact pre-cut Epoch
			// prefix (identical tools, system, and pre-cut messages).
			g := prefixtest.NewGuard()
			recordWirePrefix(t, g, "turn1", reqs[0].Body, prefixtest.Allow{})
			recordWirePrefix(t, g, "turn2", reqs[1].Body, prefixtest.Allow{})
			recordWirePrefix(t, g, "turn3-overflow", reqs[2].Body, prefixtest.Allow{})

			sumGuard := prefixtest.NewGuard()
			recordWirePrefix(t, sumGuard, "sum-base-turn1", reqs[0].Body, prefixtest.Allow{})
			recordWirePrefix(t, sumGuard, "sum-base-turn2", reqs[1].Body, prefixtest.Allow{})
			recordWirePrefix(t, sumGuard, "compaction-summarize", reqs[3].Body, prefixtest.Allow{})

			// Post-compaction opens a clean new Epoch; crash takeover matches
			// that committed post-compaction prefix without re-summarizing.
			recordWirePrefix(t, sumGuard, "post-compaction-rebake", reqs[4].Body, prefixtest.Allow{NewEpoch: true})
			recordWirePrefix(t, sumGuard, "post-crash-takeover", reqs[5].Body, prefixtest.Allow{})

			if !strings.Contains(string(reqs[4].Body), "Summary of turns 1 and 2.") {
				t.Fatalf("post-compaction request missing summary: %s", reqs[4].Body)
			}
			oldTools := wireToolNames(t, reqs[0].Body)
			newTools := wireToolNames(t, reqs[4].Body)
			if !slices.Contains(oldTools, "WebSearch") || !slices.Contains(oldTools, "FileDownloadLink") {
				t.Fatalf("old epoch tools %v missing web/s3 tools", oldTools)
			}
			for _, zombie := range []string{"WebSearch", "WebFetch", "FileDownloadLink", "FileInfo"} {
				if slices.Contains(newTools, zombie) {
					t.Fatalf("post-compaction epoch kept disabled zombie tool %q: %v", zombie, newTools)
				}
			}
		})
	}
}

// Desktop boots with cloud space disabled, discovers newly added ~/.agents/skills
// live without a restart, injects only selected skills, streams context_state,
// and exposes matching instructions_hash on branch history and messages routes.
func TestDesktopNoCloudSpaceLiveSkillsAndContextState(t *testing.T) {
	if !supported() {
		t.Skip("desktop is built for darwin and linux only")
	}
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("SKILLS_DIRS", "")
	t.Setenv("MOCHY_MEMORIES_DIR", "")

	up := fakeoai.New(t, fakeoai.Text("desktop with skill"), fakeoai.Text("desktop no skill"), fakeoai.Text("desktop with local memory"))
	d := startDesktop(t, filepath.Join(t.TempDir(), "state"))

	var caps struct {
		Form       string   `json:"form"`
		CloudSpace bool     `json:"cloud_space"`
		Sandboxes  []string `json:"sandboxes"`
	}
	d.call(http.MethodGet, "/capabilities", nil, http.StatusOK, &caps)
	if caps.Form != "desktop" || caps.CloudSpace || len(caps.Sandboxes) != 0 {
		t.Fatalf("desktop capabilities = %+v, want form=desktop cloud_space=false sandboxes=[]", caps)
	}
	for _, rt := range []struct{ method, path string }{
		{http.MethodGet, "/api/cloud-space/files"},
		{http.MethodPut, "/api/signed/cloud-space/any-grant"},
	} {
		if code, _ := d.do(rt.method, rt.path, nil); code != http.StatusNotFound {
			t.Fatalf("%s %s = %d, want 404", rt.method, rt.path, code)
		}
	}

	var toolsResp struct {
		Tools []struct {
			Name string `json:"name"`
		} `json:"tools"`
	}
	d.call(http.MethodGet, "/api/tools", nil, http.StatusOK, &toolsResp)
	for _, tl := range toolsResp.Tools {
		switch tl.Name {
		case "cloud_pull", "cloud_push", "cloud_tree", "FileDownloadLink", "FileInfo":
			t.Fatalf("desktop registered cloud tool %q", tl.Name)
		}
	}

	listSkills := func() []string {
		t.Helper()
		var body struct {
			Skills []struct {
				Name string `json:"name"`
			} `json:"skills"`
		}
		d.call(http.MethodGet, "/api/skills", nil, http.StatusOK, &body)
		out := make([]string, len(body.Skills))
		for i, sk := range body.Skills {
			out[i] = sk.Name
		}
		return out
	}
	if got := listSkills(); len(got) != 0 {
		t.Fatalf("initial desktop skills = %v, want empty", got)
	}

	writeSkillFile(t, filepath.Join(home, ".agents", "skills"), "live-demo", "Live desktop skill", "Use live demo.")
	if got := listSkills(); !slices.Equal(got, []string{"live-demo"}) {
		t.Fatalf("desktop skills after creating ~/.agents/skills/live-demo = %v, want [live-demo]", got)
	}

	modelID := configureModel(d.client, up, "desktop-ctx")
	const withInst = "Desktop agent with skill."
	const noInst = "Desktop agent without skill."
	withSkill, _ := createPreset(d.client, "with-skill", modelID, "WithSkill", "", withInst, "agent", []string{"web"}, []string{"live-demo"})
	noSkill, _ := createPreset(d.client, "no-skill", modelID, "NoSkill", "", noInst, "agent", []string{"web"}, nil)

	adm1 := d.newTree(withSkill, "hello desktop")
	es1 := d.follow(adm1, "").toEnd(t)
	if end := es1[len(es1)-1]; end.Type != "RUN_FINISHED" || text(es1) != "desktop with skill" {
		t.Fatalf("with-skill run = %q (%s)", text(es1), types(es1))
	}

	wantHash := wire.InstructionsHash(withInst)
	var gotSSEHash string
	for _, e := range es1 {
		if e.Type == "CUSTOM" && e.Name == "context_state" {
			var cs struct {
				InstructionsHash string `json:"instructions_hash"`
			}
			if err := json.Unmarshal(e.Value, &cs); err != nil {
				t.Fatalf("decode context_state %s: %v", e.Value, err)
			}
			gotSSEHash = cs.InstructionsHash
		}
	}
	if gotSSEHash != wantHash {
		t.Fatalf("SSE context_state instructions_hash = %q, want %q (events %s)", gotSSEHash, wantHash, types(es1))
	}

	var nativeHist struct {
		Entries []struct {
			Kind string `json:"kind"`
			Body struct {
				Role         string          `json:"role"`
				ContextEpoch json.RawMessage `json:"context_epoch"`
				ContextDelta json.RawMessage `json:"context_delta"`
			} `json:"body"`
		} `json:"entries"`
		InstructionsHash string `json:"instructions_hash"`
	}
	d.call(http.MethodGet, "/api/branches/"+adm1.Branch+"/history", nil, http.StatusOK, &nativeHist)
	if nativeHist.InstructionsHash != wantHash {
		t.Fatalf("GET /api/branches/%s/history instructions_hash = %q, want %q", adm1.Branch, nativeHist.InstructionsHash, wantHash)
	}
	var sawNativeEpoch bool
	for _, e := range nativeHist.Entries {
		if e.Kind == wire.KindContextEpoch {
			sawNativeEpoch = true
		}
		if e.Kind == wire.KindNode && (len(e.Body.ContextEpoch) > 0 || len(e.Body.ContextDelta) > 0) {
			t.Fatalf("GET /api/branches/%s/history emitted legacy context node: %+v", adm1.Branch, e)
		}
	}
	if !sawNativeEpoch {
		t.Fatalf("GET /api/branches/%s/history missing native %q entry: %+v", adm1.Branch, wire.KindContextEpoch, nativeHist.Entries)
	}
	var msgsHist struct {
		InstructionsHash string `json:"instructions_hash"`
	}
	d.call(http.MethodGet, "/api/branches/"+adm1.Branch+"/messages", nil, http.StatusOK, &msgsHist)
	if msgsHist.InstructionsHash != wantHash {
		t.Fatalf("GET /api/branches/%s/messages instructions_hash = %q, want %q", adm1.Branch, msgsHist.InstructionsHash, wantHash)
	}

	adm2 := d.newTree(noSkill, "hello unselected")
	es2 := d.follow(adm2, "").toEnd(t)
	if end := es2[len(es2)-1]; end.Type != "RUN_FINISHED" || text(es2) != "desktop no skill" {
		t.Fatalf("no-skill run = %q (%s)", text(es2), types(es2))
	}

	reqs := up.ChatRequests()
	if len(reqs) != 2 {
		t.Fatalf("upstream chat requests = %d, want 2", len(reqs))
	}
	body0 := string(reqs[0].Body)
	if !strings.Contains(body0, "live-demo") || !strings.Contains(body0, "Live desktop skill") {
		t.Fatalf("with-skill request missing selected skill in epoch: %s", body0)
	}
	if strings.Contains(body0, "space:/") {
		t.Fatalf("desktop request with cloud space disabled leaked space:/ guidance: %s", body0)
	}
	if strings.Contains(string(reqs[1].Body), "live-demo") {
		t.Fatalf("no-skill request unexpectedly injected unselected skill: %s", reqs[1].Body)
	}

	// Local memory at ~/.agents/memories: disabled until memory is enabled
	// (empty-dir invariant), pre-existing card seeded once into DB on first
	// access with zero cloud guidance, and DELETE /api/memory clears DB memory
	// without deleting unmanaged legacy files.
	memDir := filepath.Join(home, ".agents", "memories")
	if _, err := os.Stat(memDir); !os.IsNotExist(err) {
		t.Fatalf("~/.agents/memories created while memory is off: %v", err)
	}
	d.call(http.MethodPut, "/api/memory/settings", map[string]any{"enabled": true}, http.StatusOK, nil)
	cardPath := filepath.Join(memDir, "global", "cards", "local-pref.md")
	if err := os.MkdirAll(filepath.Dir(cardPath), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cardPath, []byte("---\nid: c-local\ntitle: Local Pref\nsummary: Prefer local memory.\norigin: explicit\nupdated_at: 2026-12-01T00:00:00Z\n---\nPrefer local memory.\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	adm3 := d.newTree(noSkill, "check my preferences")
	es3 := d.follow(adm3, "").toEnd(t)
	if end := es3[len(es3)-1]; end.Type != "RUN_FINISHED" || text(es3) != "desktop with local memory" {
		t.Fatalf("local-memory run = %q (%s)", text(es3), types(es3))
	}
	reqs = up.ChatRequests()
	assertMemoryInSnapshot(t, reqs[len(reqs)-1].Body, "Prefer local memory.")
	body2 := wireMessagesText(t, reqs[len(reqs)-1].Body)
	if strings.Contains(body2, "cloud_pull") || strings.Contains(body2, "space:/") {
		t.Fatalf("desktop local memory request leaked cloud guidance: %s", body2)
	}
	testkit.EventuallyNoError(t, "desktop DELETE /api/memory succeeds", testkit.Patience, func() error {
		code, body := d.do(http.MethodDelete, "/api/memory", nil)
		if code == http.StatusNoContent {
			return nil
		}
		if code == http.StatusConflict {
			return os.ErrInvalid
		}
		t.Fatalf("DELETE /api/memory = %d %s, want 204", code, body)
		return nil
	})
	var rd struct {
		MaxThreadCount int  `json:"max_thread_count"`
		ValidSummary   bool `json:"valid_summary"`
	}
	d.call(http.MethodGet, "/api/memory/readiness?min_consolidated_threads=1", nil, http.StatusOK, &rd)
	if rd.MaxThreadCount != 0 || rd.ValidSummary {
		t.Fatalf("readiness after reset = %+v, want 0 cards and invalid summary", rd)
	}
	if _, err := os.Stat(cardPath); err != nil {
		t.Fatalf("unmanaged legacy file %s was unexpectedly deleted by reset: %v", cardPath, err)
	}
}

// Skill progressive loading enforces per-skill description truncation, elides
// duplicate activate_skill calls against visible history and post-compaction
// recovered skills (distinguishing full vs truncated recovery vs omitted),
// refreshes compacted recovery priority from kept-tail elided re-invocations,
// packs within the 5K/25K budgets with greedy continue and closing tags, and
// never resurrects revoked or deleted skills — verified on both SQLite and PG.
func TestSkillProgressiveDedupAndCompactionRecovery(t *testing.T) {
	t.Parallel()
	for _, eng := range []engine{sqliteEngine, pgEngine} {
		t.Run(eng.name, func(t *testing.T) {
			dsn := eng.dsn(t)
			skillsDir := filepath.Join(t.TempDir(), "skills")
			longDesc := strings.Repeat("技", 540) // 1620 UTF-8 bytes > 1600B (400 tokens)
			largeBody := strings.Repeat("L", 22000)
			big1Body := strings.Repeat("1", 22000)
			writeSkillFile(t, skillsDir, "alpha", longDesc, "Step 1: verify config.\nStep 2: deploy.")
			writeSkillFile(t, skillsDir, "tiny-fits", "Small earlier skill", "TINY_GREEDY_BODY")
			writeSkillFile(t, skillsDir, "revoked", "Revoked skill", "REVOKED_SECRET_BODY")
			writeSkillFile(t, skillsDir, "ephemeral", "Temporary skill", "EPHEMERAL_SECRET_BODY")
			writeSkillFile(t, skillsDir, "big1", "Big skill 1", big1Body)
			writeSkillFile(t, skillsDir, "big2", "Big skill 2", strings.Repeat("2", 22000))
			writeSkillFile(t, skillsDir, "big3", "Big skill 3", strings.Repeat("3", 22000))
			writeSkillFile(t, skillsDir, "big4", "Big skill 4", strings.Repeat("4", 22000))
			writeSkillFile(t, skillsDir, "large", "Large runbook", largeBody)

			overflowGate := fakeoai.NewGate()
			t.Cleanup(overflowGate.Release)

			up := fakeoai.New(t,
				// Turn 1, round 1: activate earliest skills (alpha, tiny-fits, revoked, ephemeral).
				fakeoai.Reply{ToolCalls: []fakeoai.ToolCall{
					{ID: "c_alpha1", Name: "activate_skill", Arguments: `{"name":"alpha"}`},
					{ID: "c_tiny1", Name: "activate_skill", Arguments: `{"name":"tiny-fits"}`},
					{ID: "c_rev", Name: "activate_skill", Arguments: `{"name":"revoked"}`},
					{ID: "c_eph", Name: "activate_skill", Arguments: `{"name":"ephemeral"}`},
				}},
				// Turn 1, round 2: activate big1 strictly after round 1 and before round 3
				// so 4x5K (round 3) + alpha leaves <5K and deterministically omits big1.
				fakeoai.Reply{ToolCalls: []fakeoai.ToolCall{
					{ID: "c_big1", Name: "activate_skill", Arguments: `{"name":"big1"}`},
				}},
				// Turn 1, round 3: activate four 22KB skills (each truncates to 5000 tokens).
				fakeoai.Reply{ToolCalls: []fakeoai.ToolCall{
					{ID: "c_big2", Name: "activate_skill", Arguments: `{"name":"big2"}`},
					{ID: "c_big3", Name: "activate_skill", Arguments: `{"name":"big3"}`},
					{ID: "c_big4", Name: "activate_skill", Arguments: `{"name":"big4"}`},
					{ID: "c_large1", Name: "activate_skill", Arguments: `{"name":"large"}`},
				}},
				fakeoai.Text("turn 1 done"),
				// Turn 2 (presetTrim revoking "revoked"), round 1: duplicate activate_skill("alpha")
				// -> Match 1 elision; becomes keptTail when round 2 overflows, refreshing alpha to #1!
				fakeoai.Reply{ToolCalls: []fakeoai.ToolCall{
					{ID: "c_alpha_tail", Name: "activate_skill", Arguments: `{"name":"alpha"}`},
				}},
				// Turn 2, round 2: hold before overflow so we delete ephemeral mid-run, then
				// overflow -> summarize -> post-compaction Epoch E2.
				fakeoai.Reply{
					Status:       400,
					ErrorMessage: "This model's maximum context length is 4096 tokens",
					Hold:         overflowGate,
					HoldBefore:   0,
				},
				fakeoai.Text("Summary of turn 1."),
				// Turn 2, round 3: post-compaction re-invocation of alpha (Match 2),
				// large (Match 3), and omitted big1 (full reload).
				fakeoai.Reply{ToolCalls: []fakeoai.ToolCall{
					{ID: "c_alpha_post", Name: "activate_skill", Arguments: `{"name":"alpha"}`},
					{ID: "c_large_post", Name: "activate_skill", Arguments: `{"name":"large"}`},
					{ID: "c_big1_post", Name: "activate_skill", Arguments: `{"name":"big1"}`},
				}},
				fakeoai.Text("turn 2 done"),
			)

			s := startServer(t, "server-"+eng.name, dsn, filepath.Join(t.TempDir(), "state"), "--skills-dirs", skillsDir)
			modelID := configureModel(s.client, up, "skills-prog")
			allSkills := []string{"alpha", "tiny-fits", "revoked", "ephemeral", "big1", "big2", "big3", "big4", "large"}
			trimSkills := []string{"alpha", "tiny-fits", "ephemeral", "big1", "big2", "big3", "big4", "large"}
			presetFull, _ := createPreset(s.client, "skill-full", modelID, "SkillFull", "", "Follow activated skills.",
				"agent", nil, allSkills)
			presetTrim, _ := createPreset(s.client, "skill-trim", modelID, "SkillTrim", "", "Follow activated skills.",
				"agent", nil, trimSkills)

			adm1 := s.newTree(presetFull, "turn 1 activate skills")
			if es := s.follow(adm1, "").toEnd(t); text(es) != "turn 1 done" {
				t.Fatalf("turn 1 = %q after %s", text(es), types(es))
			}

			// Turn 2 switches to presetTrim (revoking "revoked") with ephemeral still on disk;
			// delete ephemeral before releasing the overflow response so compaction recovery
			// skips both revoked and deleted.
			adm2 := s.send(adm1.Branch, presetTrim, "turn 2 overflows")
			st2 := s.follow(adm2, "")
			reached(t, overflowGate)
			if err := os.RemoveAll(filepath.Join(skillsDir, "ephemeral")); err != nil {
				t.Fatal(err)
			}
			overflowGate.Release()
			if es := st2.toEnd(t); text(es) != "turn 2 done" {
				t.Fatalf("turn 2 = %q after %s", text(es), types(es))
			}

			reqs := up.ChatRequests()
			if len(reqs) != 9 {
				t.Fatalf("upstream chat requests = %d, want 9", len(reqs))
			}

			// Wire prefix guard: pre-compaction turns stay monotonic, compaction rebakes cleanly,
			// and post-compaction rounds stay monotonic on the new Epoch.
			g := prefixtest.NewGuard()
			recordWirePrefix(t, g, "t1-r1", reqs[0].Body, prefixtest.Allow{})
			recordWirePrefix(t, g, "t1-r2", reqs[1].Body, prefixtest.Allow{})
			recordWirePrefix(t, g, "t1-r3", reqs[2].Body, prefixtest.Allow{})
			recordWirePrefix(t, g, "t1-r4", reqs[3].Body, prefixtest.Allow{})
			recordWirePrefix(t, g, "t2-r1", reqs[4].Body, prefixtest.Allow{})
			recordWirePrefix(t, g, "t2-overflow", reqs[5].Body, prefixtest.Allow{})
			recordWirePrefix(t, g, "t2-post-compact-r1", reqs[7].Body, prefixtest.Allow{NewEpoch: true})
			recordWirePrefix(t, g, "t2-post-compact-r2", reqs[8].Body, prefixtest.Allow{})

			// 1. Initial Epoch truncated alpha's >1600B CJK description cleanly with "…".
			req0 := wireMessagesText(t, reqs[0].Body)
			if strings.Contains(req0, longDesc) {
				t.Fatalf("initial epoch did not truncate over-long CJK skill description")
			}
			if !strings.Contains(req0, strings.Repeat("技", 532)+"…") {
				t.Fatalf("initial epoch missing rune-safe truncated description")
			}

			// 2. Duplicate activate_skill("alpha") in Turn 2 round 1 (keptTail) was elided (Match 1).
			dupRes, ok := wireToolResult(t, reqs[5].Body, "c_alpha_tail")
			if !ok || dupRes != `Skill "alpha" is already loaded above; instructions unchanged.` {
				t.Fatalf("c_alpha_tail result = %q (ok=%v), want Match 1 elision", dupRes, ok)
			}

			// 3. Post-compaction Epoch E2:
			//    - alpha jumped to #1 priority via kept-tail elided re-invocation and recovered full + Path
			//    - large + big2..4 recovered truncated to 5K with closing </skill_content>
			//    - big1 exceeded remaining <5K budget and landed in the omitted footer
			//    - tiny-fits (older than big1) still recovered via greedy continue
			//    - revoked and deleted ephemeral skills were NOT resurrected
			postBody := wireMessagesText(t, reqs[7].Body)
			for _, want := range []string{
				"NOT a new skill invocation",
				"### Skill: alpha",
				filepath.Join(skillsDir, "alpha"),
				"Step 1: verify config.",
				"### Skill: large",
				"[... skill content truncated for compaction; call activate_skill with name \"large\" if you need the full instructions]\n</skill_content>",
				"### Skill: tiny-fits",
				"TINY_GREEDY_BODY",
				"Previously invoked skills omitted due to recovery budget (call activate_skill to reload): big1.",
			} {
				if !strings.Contains(postBody, want) {
					t.Fatalf("post-compaction request missing %q", want)
				}
			}
			for _, forbidden := range []string{"REVOKED_SECRET_BODY", "EPHEMERAL_SECRET_BODY", "### Skill: big1"} {
				if strings.Contains(postBody, forbidden) {
					t.Fatalf("post-compaction epoch unexpectedly included %q", forbidden)
				}
			}

			// 4. Post-compaction re-invocations:
			//    - alpha (untruncated recovery) -> Match 2 override
			//    - large (truncated recovery) -> Match 3 prefix + full body
			//    - big1 (omitted by budget) -> full body unchanged (neither Match 2 nor Match 3)
			alphaPost, ok := wireToolResult(t, reqs[8].Body, "c_alpha_post")
			wantMatch2 := `Skill "alpha" was loaded earlier (see the recovered-skills reminder above); this is a NEW invocation — follow those instructions now, including any setup steps.`
			if !ok || alphaPost != wantMatch2 {
				t.Fatalf("c_alpha_post = %q (ok=%v), want Match 2 %q", alphaPost, ok, wantMatch2)
			}
			largePost, ok := wireToolResult(t, reqs[8].Body, "c_large_post")
			wantMatch3Prefix := `(Re-invocation of "large" — the previously loaded copy was truncated by compaction; the full instructions follow.)` + "\n\n"
			if !ok || !strings.HasPrefix(largePost, wantMatch3Prefix) || !strings.Contains(largePost, largeBody) {
				t.Fatalf("c_large_post ok=%v len=%d prefix=%q, want Match 3 prefix + full body",
					ok, len(largePost), largePost[:min(140, len(largePost))])
			}
			big1Post, ok := wireToolResult(t, reqs[8].Body, "c_big1_post")
			if !ok || !strings.HasPrefix(big1Post, "<skill_content name=\"big1\">\n") || !strings.Contains(big1Post, big1Body) {
				t.Fatalf("c_big1_post ok=%v len=%d prefix=%q, want full un-elided <skill_content> for omitted skill",
					ok, len(big1Post), big1Post[:min(140, len(big1Post))])
			}
		})
	}
}
