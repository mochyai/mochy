package app

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/mochyai/mochy/internal/tools/app/toolbase"
	"github.com/mochyai/mochy/internal/tools/domain"
)

func TestWithDisplayNullJSONAndNonObjectSafety(t *testing.T) {
	t.Parallel()
	// Null JSON must never panic on nil map write.
	raw := toolbase.WithDisplay(json.RawMessage("null"), domain.ToolDisplayKey, domain.NewGlobDisplay([]string{"a.go"}, false))
	var env struct {
		ToolDisplay *domain.GlobDisplay `json:"tool_display"`
	}
	if err := json.Unmarshal(raw, &env); err != nil || env.ToolDisplay == nil || env.ToolDisplay.Total != 1 {
		t.Fatalf("withDisplay(null) = %s (err=%v)", raw, err)
	}

	// Non-object display is replaced cleanly without panicking.
	raw2 := toolbase.WithDisplay(json.RawMessage(`["bad"]`), domain.ToolDisplayKey, domain.NewDeleteDisplay("a.txt", false, 1))
	var env2 struct {
		ToolDisplay *domain.DeleteDisplay `json:"tool_display"`
	}
	if err := json.Unmarshal(raw2, &env2); err != nil || env2.ToolDisplay == nil || env2.ToolDisplay.Target != "a.txt" {
		t.Fatalf("withDisplay(array) = %s (err=%v)", raw2, err)
	}

	// Any tool_display exceeding 32 KiB (e.g. huge fixed field) is omitted cleanly.
	huge := domain.WebSearchDisplay{Kind: domain.DisplayKindWebSearch, Query: strings.Repeat("q", domain.MaxToolDisplayBytes+100)}
	if got := toolbase.WithDisplay(nil, domain.ToolDisplayKey, huge); got != nil {
		t.Fatalf("expected nil display when tool_display exceeds 32 KiB, got %d bytes", len(got))
	}
}

func TestPrependCommandCreatedNoteSyncsOnlyCommandDisplay(t *testing.T) {
	t.Parallel()
	// Command display gets Notes prepended and HeaderLines bumped.
	cmdDisp := toolbase.WithDisplay(nil, domain.ToolDisplayKey, domain.CommandDisplay{
		Kind:        domain.DisplayKindCommand,
		Exited:      true,
		HeaderLines: 3,
		Notes:       []string{"existing note"},
	})
	updated := prependCommandCreatedNote(cmdDisp, "Environment auto-created: env-1 (workdir: /workspace)\n")
	var env struct {
		ToolDisplay domain.CommandDisplay `json:"tool_display"`
	}
	if err := json.Unmarshal(updated, &env); err != nil {
		t.Fatalf("unmarshal updated: %v", err)
	}
	if env.ToolDisplay.HeaderLines != 4 || len(env.ToolDisplay.Notes) != 2 ||
		env.ToolDisplay.Notes[0] != "Environment auto-created: env-1 (workdir: /workspace)" ||
		env.ToolDisplay.Notes[1] != "existing note" {
		t.Fatalf("unexpected updated command display: %+v", env.ToolDisplay)
	}

	// Non-command tool_display (e.g. glob) is left untouched.
	globDisp := toolbase.WithDisplay(nil, domain.ToolDisplayKey, domain.NewGlobDisplay([]string{"a.go"}, false))
	unchanged := prependCommandCreatedNote(globDisp, "Environment auto-created: env-1\n")
	if string(unchanged) != string(globDisp) {
		t.Fatalf("non-command display modified:\ngot:  %s\nwant: %s", unchanged, globDisp)
	}
}
