package app

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/mochyai/mochy/internal/tool"
	"github.com/mochyai/mochy/internal/tools/domain"
)

func TestSetDisplayNullJSONAndNonObjectSafety(t *testing.T) {
	t.Parallel()
	// Null JSON must never panic on nil map write.
	raw := tool.SetDisplay(json.RawMessage("null"), domain.DisplayKeyGlob, domain.NewGlobDisplay([]string{"a.go"}, false), tool.MaxDisplayBytes)
	var env struct {
		Glob *domain.GlobDisplay `json:"glob"`
	}
	if err := json.Unmarshal(raw, &env); err != nil || env.Glob == nil || env.Glob.Total != 1 {
		t.Fatalf("SetDisplay(null) = %s (err=%v)", raw, err)
	}

	// Non-object display is replaced cleanly without panicking.
	raw2 := tool.SetDisplay(json.RawMessage(`["bad"]`), domain.DisplayKeyDelete, domain.NewDeleteDisplay("a.txt", false, 1), tool.MaxDisplayBytes)
	var env2 struct {
		Delete *domain.DeleteDisplay `json:"delete"`
	}
	if err := json.Unmarshal(raw2, &env2); err != nil || env2.Delete == nil || env2.Delete.Target != "a.txt" {
		t.Fatalf("SetDisplay(array) = %s (err=%v)", raw2, err)
	}

	// Any capped display exceeding tool.MaxDisplayBytes (e.g. huge fixed field) is omitted cleanly.
	huge := domain.WebSearchDisplay{Query: strings.Repeat("q", tool.MaxDisplayBytes+100)}
	if got := tool.EncodeDisplay(domain.DisplayKeyWebSearch, huge, tool.MaxDisplayBytes); got != nil {
		t.Fatalf("expected nil display when web_search exceeds %d bytes, got %d bytes", tool.MaxDisplayBytes, len(got))
	}
}

func TestPrependCommandCreatedNoteSyncsOnlyCommandDisplay(t *testing.T) {
	t.Parallel()
	// Command display gets Notes prepended and HeaderLines bumped.
	cmdDisp := tool.EncodeDisplay(domain.DisplayKeyCommand, domain.CommandDisplay{
		Exited:      true,
		HeaderLines: 3,
		Notes:       []string{"existing note"},
	}, tool.MaxDisplayBytes)
	updated := prependCommandCreatedNote(cmdDisp, "Environment auto-created: env-1 (workdir: /workspace)\n")
	var env struct {
		Command domain.CommandDisplay `json:"command"`
	}
	if err := json.Unmarshal(updated, &env); err != nil {
		t.Fatalf("unmarshal updated: %v", err)
	}
	if env.Command.HeaderLines != 4 || len(env.Command.Notes) != 2 ||
		env.Command.Notes[0] != "Environment auto-created: env-1 (workdir: /workspace)" ||
		env.Command.Notes[1] != "existing note" {
		t.Fatalf("unexpected updated command display: %+v", env.Command)
	}

	// Non-command display (e.g. glob) is left untouched.
	globDisp := tool.EncodeDisplay(domain.DisplayKeyGlob, domain.NewGlobDisplay([]string{"a.go"}, false), tool.MaxDisplayBytes)
	unchanged := prependCommandCreatedNote(globDisp, "Environment auto-created: env-1\n")
	if string(unchanged) != string(globDisp) {
		t.Fatalf("non-command display modified:\ngot:  %s\nwant: %s", unchanged, globDisp)
	}

	// Null command value is left untouched rather than fabricating CommandDisplay.
	nullDisp := json.RawMessage(`{"command":null}`)
	if got := prependCommandCreatedNote(nullDisp, "Environment auto-created: env-1\n"); string(got) != string(nullDisp) {
		t.Fatalf("null command display modified: got %s, want %s", got, nullDisp)
	}
}
