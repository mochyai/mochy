package wiretest

import (
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/mochyai/mochy/internal/host/wire"
	memorydomain "github.com/mochyai/mochy/internal/memory/domain"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/storetest/matrix"
	"github.com/mochyai/mochy/internal/testkit/fakeoai"
	"github.com/mochyai/mochy/internal/tool"
)

// A run with the old frontend's tool groups and a skill is shown the
// registered tools in the old system's order: the runner group's (the
// cloud transfer tools last, as with an object store), the s3 group's,
// the web group's (WebSearch whatever backend the deployment has),
// activate_skill, the background tools, AskUserQuestion. The
// order the groups are named in does not change it. Web without runner
// still brings Read and Grep, after its own tools; an agent whose model
// sees images gets Read in that same place for its attachment references,
// with no file tools. TaskStop, write_stdin, AskUserQuestion, MonitorList and
// SetSessionTitle are in every main agent run without needing their groups,
// whereas chat mode sends zero tools and no system-reminder tool preamble.
// Monitor and MonitorOutput come with the shell group; none has a place of its
// own in the order, so they follow the rest.
func TestRunToolOrder(t *testing.T) {
	t.Parallel()
	matrix.Run(t, wire.Migrations(), func(t *testing.T, db store.DB) {
		p, up := toolOrderRig(t, db, 11, memorydomain.Config{})
		full := []string{"exec_command", "Environment",
			"Read", "Edit", "Write", "Delete", "Glob", "Tree", "Grep", "update_plan", "Copy", "Move", "FileInfo", "FileDownloadLink",
			"WebSearch", "WebFetch",
			"activate_skill", "TaskStop", "write_stdin", "AskUserQuestion", "Monitor", "MonitorList", "MonitorOutput", "Preview", "SetSessionTitle"}
		s3Only := []string{"Read", "Edit", "Write", "Delete", "Glob", "Tree", "Copy", "Move", "FileInfo", "FileDownloadLink",
			"TaskStop", "write_stdin", "AskUserQuestion", "MonitorList", "SetSessionTitle"}
		everyAgent := []string{"Read", "TaskStop", "write_stdin", "AskUserQuestion", "MonitorList", "SetSessionTitle"}
		pdf := []string{"pdf"}
		for i, tc := range []struct {
			sel  tool.Selection
			want []string
		}{
			{tool.Selection{Mode: "agent", Groups: []string{"runner", "web", "interaction"}, Skills: pdf}, full},
			{tool.Selection{Mode: "agent", Groups: []string{"interaction", "web", "runner"}, Skills: pdf}, full},
			{tool.Selection{Mode: "agent", Groups: []string{"runner", "web"}, Skills: pdf}, full},
			{tool.Selection{Mode: "agent", Groups: []string{"web", "s3", "runner"}, Skills: pdf}, full},
			{tool.Selection{Mode: "agent", Groups: []string{"s3"}}, s3Only},
			{tool.Selection{Mode: "agent", Groups: []string{"web"}, Skills: pdf},
				[]string{"WebSearch", "WebFetch", "Read", "Grep", "activate_skill", "TaskStop", "write_stdin", "AskUserQuestion", "MonitorList", "SetSessionTitle"}},
			{tool.Selection{Mode: "agent", Groups: []string{"shell"}},
				[]string{"exec_command", "Environment", "Read", "TaskStop", "write_stdin", "AskUserQuestion",
					"Monitor", "MonitorList", "MonitorOutput", "Preview", "SetSessionTitle"}},
			{tool.Selection{Mode: "agent", Groups: []string{"fs", "todo"}},
				[]string{"Read", "Edit", "Write", "Delete", "Glob", "Tree", "Grep", "update_plan", "Copy", "Move", "FileInfo", "FileDownloadLink",
					"TaskStop", "write_stdin", "AskUserQuestion", "MonitorList", "SetSessionTitle"}},
			{tool.Selection{Mode: "agent", Groups: []string{"image"}},
				[]string{"Read", "generate_image", "TaskStop", "write_stdin", "AskUserQuestion", "MonitorList", "SetSessionTitle"}},
			{tool.Selection{Mode: "agent", Groups: []string{}}, everyAgent},
			{tool.Selection{Mode: "chat", Groups: []string{}}, nil},
		} {
			p.send("", toolSelectionChat(fmt.Sprintf("tools-%d", i), tc.sel))
			req := upRequests(t, up)[i]
			var got []string
			for _, tool := range req.Tools {
				got = append(got, tool.Function.Name)
			}

			if !slices.Equal(got, tc.want) {
				t.Fatalf("%+v: got %v, want %v", tc.sel, got, tc.want)
			}
			if tc.sel.Mode == "chat" && req.has("<system-reminder>") {
				t.Fatalf("chat mode emitted unexpected reminder message: %+v", req.Messages)
			}
		}
	})
}

// Switching an existing Agent conversation to Chat mode keeps the frozen
// tool declarations for protocol validity, marks every previously active tool
// (including EveryRun tools) disabled via context_delta, rejects a hallucinated
// call to an EveryRun tool, and re-enables them when switching back to Agent.
func TestModeSwitchDisablesAndReenablesEveryRunTools(t *testing.T) {
	t.Parallel()
	matrix.Run(t, wire.Migrations(), func(t *testing.T, db store.DB) {
		up := fakeoai.New(t,
			fakeoai.Text("agent turn"),
			fakeoai.Reply{ToolCalls: []fakeoai.ToolCall{{ID: "call_hallucinated", Name: "MonitorList", Arguments: "{}"}}},
			fakeoai.Text("chat turn"),
			fakeoai.Reply{ToolCalls: []fakeoai.ToolCall{{ID: "call_ok", Name: "MonitorList", Arguments: "{}"}}},
			fakeoai.Text("agent back"),
		)
		p := newWireProcWith(t, db, wire.Options{Deploy: upDeploy(up)})
		p.start()

		first := p.send("", toolSelectionChat("switch-1", tool.Selection{Mode: "agent", Groups: []string{}}))
		branch := first.branch
		if branch == "" {
			t.Fatal("missing branch id")
		}

		p.send(branch, toolSelectionChat("switch-2", tool.Selection{Mode: "chat", Groups: []string{}}))
		p.send(branch, toolSelectionChat("switch-3", tool.Selection{Mode: "agent", Groups: []string{}}))

		reqs := upRequests(t, up)
		if len(reqs) != 5 {
			t.Fatalf("upstream requests = %d, want 5", len(reqs))
		}
		// Tool declaration list remains frozen across the epoch.
		wantTools := []string{"Read", "TaskStop", "write_stdin", "AskUserQuestion", "MonitorList", "SetSessionTitle"}
		for idx, r := range reqs {
			var got []string
			for _, tl := range r.Tools {
				got = append(got, tl.Function.Name)
			}
			if !slices.Equal(got, wantTools) {
				t.Fatalf("req[%d] tools = %v, want %v", idx, got, wantTools)
			}
		}
		// Turn 2 (Chat) must disable every active tool including EveryRun tools.
		for _, name := range wantTools {
			if !reqs[1].has(name) {
				t.Errorf("chat switch request missing disabled tool %q", name)
			}
		}
		if !reqs[1].has("disabled or unavailable") {
			t.Errorf("chat switch request missing disable notice")
		}
		// Hallucinated MonitorList call in Chat mode must be rejected, not executed.
		if res := reqs[2].toolResult(); res == "" || res == `{"monitors":[]}` {
			t.Fatalf("chat mode executed disabled MonitorList instead of rejecting it: %q", res)
		}
		// Turn 3 (back to Agent) re-enables tools and MonitorList succeeds.
		if !reqs[3].has("enabled and available again") {
			t.Errorf("agent switch-back request missing re-enable notice")
		}
		if res := reqs[4].toolResult(); res != `{"monitors":[]}` {
			t.Fatalf("agent switch-back MonitorList result = %q, want empty monitors list", res)
		}
	})
}

// A run whose preset names either the canonical "memory" group or the legacy
// "memories" alias selects the five database-backed memory tools, while
// GET /api/tools advertises the canonical "memory" group (not "memories").
func TestLegacyMemoriesAliasSelectsMemoryTools(t *testing.T) {
	t.Parallel()
	matrix.Run(t, wire.Migrations(), func(t *testing.T, db store.DB) {
		mem := memorydomain.DefaultConfig()
		mem.Enabled = true
		p, up := toolOrderRig(t, db, 2, mem)

		var registry struct {
			Groups []string `json:"groups"`
		}
		p.call(http.MethodGet, "/api/tools", nil, http.StatusOK, &registry)
		if !slices.Contains(registry.Groups, tool.GroupMemory) || slices.Contains(registry.Groups, "memories") {
			t.Fatalf("GET /api/tools groups = %v, want %q and not \"memories\"", registry.Groups, tool.GroupMemory)
		}

		want := []string{
			"WebSearch", "WebFetch", "Read", "Grep", "activate_skill",
			"TaskStop", "write_stdin", "AskUserQuestion",
			"MemoryDelete", "MemoryList", "MemoryRead", "MemorySearch", "MemoryWrite",
			"MonitorList", "SetSessionTitle",
		}
		for i, grp := range []string{"memories", tool.GroupMemory} {
			p.send("", toolSelectionChat(fmt.Sprintf("memory-tools-%d", i), tool.Selection{Mode: "agent", Groups: []string{"web", grp}, Skills: []string{"pdf"}}))
			var got []string
			for _, tl := range upRequests(t, up)[i].Tools {
				got = append(got, tl.Function.Name)
			}
			if !slices.Equal(got, want) {
				t.Fatalf("group %q: got %v, want %v", grp, got, want)
			}
		}
	})
}

// Every registered tool's parameter schema is closed at every object level:
// a strict model rejects an argument the tool does not declare.
func TestToolSchemasAreClosed(t *testing.T) {
	t.Parallel()
	matrix.Run(t, wire.Migrations(), func(t *testing.T, db store.DB) {
		p, up := toolOrderRig(t, db, 1, memorydomain.Config{})
		var registry struct {
			Groups []string `json:"groups"`
		}
		p.call(http.MethodGet, "/api/tools", nil, http.StatusOK, &registry)
		p.send("", toolSelectionChat("schemas", tool.Selection{Mode: "agent", Groups: registry.Groups, Skills: []string{"pdf"}}))
		tools := upRequests(t, up)[0].Tools
		if len(tools) == 0 {
			t.Fatal("no tools registered")
		}
		for _, tl := range tools {
			if schema := tl.Function.Parameters; schema == nil || len(openObjects(schema, "$")) > 0 {
				t.Errorf("%s: open schema %v", tl.Function.Name, schema)
			}
		}
	})
}

// Desktop deployments disable cloud space: Copy and Move remain registered in
// the fs group (for local/world and attachment transfers), while cloud-only
// FileInfo and FileDownloadLink are omitted.
func TestDesktopDisableCloudSpaceToolOrder(t *testing.T) {
	t.Parallel()
	matrix.One(t, wire.Migrations(), func(t *testing.T, db store.DB) {
		up := fakeoai.New(t, fakeoai.Text("done"))
		p := newWireProcWith(t, db, wire.Options{Deploy: upDeploy(up), DisableCloudSpace: true})
		p.start()

		p.send("", toolSelectionChat("desktop-fs", tool.Selection{Mode: "agent", Groups: []string{"fs"}}))
		var got []string
		for _, tl := range upRequests(t, up)[0].Tools {
			got = append(got, tl.Function.Name)
		}
		want := []string{"Read", "Edit", "Write", "Delete", "Glob", "Tree", "Grep", "Copy", "Move",
			"TaskStop", "write_stdin", "AskUserQuestion", "MonitorList", "SetSessionTitle"}
		if !slices.Equal(got, want) {
			t.Fatalf("desktop fs tools = %v, want %v", got, want)
		}
	})
}

func toolOrderRig(t *testing.T, db store.DB, n int, mem memorydomain.Config) (*wireProc, *fakeoai.Server) {
	t.Helper()
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "pdf"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "pdf", "SKILL.md"), []byte("---\nname: pdf\ndescription: Read PDFs.\n---\nPDF instructions\n"), 0600); err != nil {
		t.Fatal(err)
	}
	up := fakeoai.New(t, fakeoai.Times(n, fakeoai.Text("done"))...)
	p := newWireProcWith(t, db, wire.Options{Deploy: upDeploy(up), SkillsDirs: dir, Memory: mem})
	p.start()
	return p, up
}

func toolSelectionChat(key string, sel tool.Selection) map[string]any {
	skills := slices.Clone(sel.Skills)
	if skills == nil {
		skills = []string{}
	}
	if sel.Mode == "chat" {
		return map[string]any{
			"key":     key,
			"message": map[string]any{"content": "show tools"},
			"agent": map[string]any{
				"chat":          true,
				"system_prompt": "test",
			},
		}
	}
	groups := slices.Clone(sel.Groups)
	if groups == nil {
		groups = []string{}
	}
	return map[string]any{
		"key":     key,
		"message": map[string]any{"content": "show tools"},
		"agent": map[string]any{
			"inline": map[string]any{
				"instructions": "test",
				"tools":        groups,
				"skills":       skills,
			},
		},
	}
}

// openObjects lists the paths of the objects in a JSON schema that do not
// set additionalProperties false.
func openObjects(v any, path string) []string {
	var out []string
	switch v := v.(type) {
	case map[string]any:
		if v["type"] == "object" && v["additionalProperties"] != false {
			out = append(out, path)
		}
		for k, c := range v {
			out = append(out, openObjects(c, path+"."+k)...)
		}
	case []any:
		for i, c := range v {
			out = append(out, openObjects(c, fmt.Sprintf("%s[%d]", path, i))...)
		}
	}
	return out
}
