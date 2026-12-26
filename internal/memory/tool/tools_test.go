package tool_test

import (
	"slices"
	"testing"

	memoryapp "github.com/mochyai/mochy/internal/memory/app"
	memorytool "github.com/mochyai/mochy/internal/memory/tool"
	"github.com/mochyai/mochy/internal/tool"
	"github.com/mochyai/mochy/internal/toolrt"
)

func TestToolsTraitsAndValidation(t *testing.T) {
	if got := memorytool.Tools(nil); got != nil {
		t.Fatalf("Tools(nil) = %v, want nil", got)
	}
	cards := memoryapp.NewCardService(memoryapp.CardServiceDeps{})
	ts := memorytool.Tools(cards)
	if len(ts) != 5 {
		t.Fatalf("len(Tools) = %d, want 5", len(ts))
	}
	wantNames := []string{
		memoryapp.ToolMemoryList,
		memoryapp.ToolMemorySearch,
		memoryapp.ToolMemoryRead,
		memoryapp.ToolMemoryWrite,
		memoryapp.ToolMemoryDelete,
	}
	byName := map[string]toolrt.OutcomeRunner{}
	var gotNames []string
	for _, tl := range ts {
		info, err := tl.Info(t.Context())
		if err != nil {
			t.Fatalf("Info error: %v", err)
		}
		gotNames = append(gotNames, info.Name)
		tr := tl.Traits()
		if tr.Group != tool.GroupMemory {
			t.Errorf("%s: Group = %q, want %q", info.Name, tr.Group, tool.GroupMemory)
		}
		if !slices.Equal(tr.Modes, []string{"agent"}) {
			t.Errorf("%s: Modes = %v, want [agent]", info.Name, tr.Modes)
		}
		if !tr.NoSpill {
			t.Errorf("%s: NoSpill = false, want true", info.Name)
		}
		if tr.Yieldable != tool.No {
			t.Errorf("%s: Yieldable = %v, want No", info.Name, tr.Yieldable)
		}
		if tr.Idempotent == tool.Unset || tr.ConcurrentSafe == tool.Unset {
			t.Errorf("%s: unset traits %+v", info.Name, tr)
		}
		runner := tl.(toolrt.OutcomeRunner)
		byName[info.Name] = runner
		for _, bad := range []string{
			`null`,
			`[]`,
			`{"unknown_field": 1}`,
			`{"path": "global/cards/a.md", "unknown": 1}`,
			`{"section": null}`,
			`{"limit": 1, "limit": 2}`,
		} {
			out, err := runner.Run(t.Context(), toolrt.Scope{Owner: "u1"}, bad)
			if err != nil || !out.IsError {
				t.Errorf("%s bad args %s: outcome=(IsError=%v, err=%v), want IsError=true, err=nil", info.Name, bad, out.IsError, err)
			}
		}
	}
	if !slices.Equal(gotNames, wantNames) {
		t.Fatalf("tool names = %v, want %v", gotNames, wantNames)
	}

	// Specific strict validation checks per tool.
	cases := []struct {
		tool string
		args string
	}{
		{memoryapp.ToolMemorySearch, `{}`},
		{memoryapp.ToolMemorySearch, `{"query": "   "}`},
		{memoryapp.ToolMemorySearch, `{"query": "ok", "extra": true}`},
		{memoryapp.ToolMemoryRead, `{}`},
		{memoryapp.ToolMemoryRead, `{"path": null}`},
		{memoryapp.ToolMemoryRead, `{"Path": "global/cards/a.md"}`},
		{memoryapp.ToolMemoryRead, `{"path": "global/cards/a.md", "PATH": "global/cards/b.md"}`},
		{memoryapp.ToolMemoryWrite, `{"path": "global/cards/a.md", "old_string": "x", "expected_hash": "h1"}`},
		{memoryapp.ToolMemoryWrite, `{"path": "global/cards/a.md", "new_string": "y", "expected_hash": "h1"}`},
		{memoryapp.ToolMemoryWrite, `{"path": "global/cards/a.md", "content": "full", "new_string": "y"}`},
		{memoryapp.ToolMemoryWrite, `{"path": "global/cards/a.md", "content": "full", "old_string": "x", "new_string": "y"}`},
		{memoryapp.ToolMemoryWrite, `{"path": "global/cards/a.md", "old_string": "x", "new_string": null, "expected_hash": "h1"}`},
		{memoryapp.ToolMemoryWrite, `{"path": "global/cards/a.md"}`},
		{memoryapp.ToolMemoryDelete, `{"path": "global/cards/a.md"}`},
		{memoryapp.ToolMemoryDelete, `{"path": "global/cards/a.md", "expected_hash": null}`},
	}
	for _, tc := range cases {
		out, err := byName[tc.tool].Run(t.Context(), toolrt.Scope{Owner: "u1"}, tc.args)
		if err != nil || !out.IsError {
			t.Errorf("%s(%s): outcome=(IsError=%v, err=%v), want recoverable IsError=true", tc.tool, tc.args, out.IsError, err)
		}
	}
}
