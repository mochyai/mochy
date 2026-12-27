//go:build darwin || linux

package app_test

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/mochyai/mochy/internal/tool"
	"github.com/mochyai/mochy/internal/tools/app"
	"github.com/mochyai/mochy/internal/tools/domain"
)

// Select ignores the world: tools needing one are included too, and repeated
// calls give the same order and snapshot hashes. The background tools are in
// every non-chat set, whatever the groups; chat mode selects no tools.
func TestSelect(t *testing.T) {
	t.Parallel()
	e := newEnv(t, allTools(fakeSearcher{}))
	want := []string{"exec_command", "Read", "Edit", "Write", "Delete", "Glob", "Tree", "Grep",
		"update_plan", "Copy", "Move", "WebSearch", "WebFetch", "TaskStop", "write_stdin"}
	background := []string{"TaskStop", "write_stdin"}
	for _, tc := range []struct {
		name string
		sel  tool.Selection
		want []string
	}{
		{"all groups", allGroups, want},
		{"web only", tool.Selection{Groups: []string{app.GroupWeb}}, []string{"WebSearch", "WebFetch", "Read", "Grep", "TaskStop", "write_stdin"}},
		{"no match", tool.Selection{Groups: []string{"nothing"}}, background},
		{"empty", tool.Selection{}, background},
		{"chat", tool.Selection{Mode: "chat"}, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var prevHashes []string
			for range 3 {
				snaps, traits := e.cat.Select(owner, tc.sel)
				got := snapNames(snaps)
				if !slices.Equal(got, tc.want) {
					t.Fatalf("Select = %v, want %v", got, tc.want)
				}
				if len(traits) != len(got) {
					t.Fatalf("traits for %d tools, want %d", len(traits), len(got))
				}
				hashes := make([]string, len(snaps))
				for i, s := range snaps {
					if _, ok := traits[s.Name]; !ok {
						t.Fatalf("no traits for %s", s.Name)
					}
					hashes[i] = s.Hash
				}
				if prevHashes != nil && !slices.Equal(hashes, prevHashes) {
					t.Fatalf("snapshot hashes drifted across calls: %v vs %v", hashes, prevHashes)
				}
				prevHashes = hashes
			}
		})
	}
	snaps, traits := e.cat.Select(owner, allGroups)
	for _, s := range snaps {
		if strings.Contains(s.Desc, "30,000 bytes") || strings.Contains(s.Desc, "Long-running calls move") {
			t.Fatalf("%s includes guidance before a handoff or spill: %q", s.Name, s.Desc)
		}
		if s.Name == app.ToolReadFile && strings.Contains(s.Desc, "space:/") {
			t.Fatalf("Read description must stay form-neutral (no space:/): %q", s.Desc)
		}
	}
	if s := traits[app.ToolExecCommand]; !s.Needs.World || s.Group != app.GroupShell || !s.NoSpill {
		t.Fatalf("exec_command traits = %+v", s)
	}
	for _, name := range []string{app.ToolReadFile, app.ToolWriteFile, app.ToolDeleteFile, app.ToolEditFile, app.ToolGlob, app.ToolTree, domain.ToolCopy, domain.ToolMove} {
		if s := traits[name]; s.Needs.World || s.Group != app.GroupFS {
			t.Fatalf("%s traits = %+v, want Needs.World=false in GroupFS", name, s)
		}
	}
	if s := traits[app.ToolDeleteFile]; s.Idempotent != tool.No || s.Yieldable != tool.No || s.ConcurrentSafe != tool.No {
		t.Fatalf("Delete traits = %+v", s)
	}
	if s := traits[app.ToolWriteFile]; s.Idempotent != tool.No || s.Yieldable != tool.No || s.ConcurrentSafe != tool.No {
		t.Fatalf("Write traits = %+v", s)
	}
	if s := traits[app.ToolEditFile]; s.Idempotent != tool.No || s.Yieldable != tool.No {
		t.Fatalf("Edit traits = %+v", s)
	}
	if s := traits[app.ToolGrep]; s.Needs.World || s.Group != app.GroupFS {
		t.Fatalf("Grep traits = %+v, want Needs.World=false in GroupFS", s)
	}
	if s := traits[app.ToolWriteStdin]; s.Needs.World || s.Idempotent != tool.No || !s.NoSpill {
		t.Fatalf("write_stdin traits = %+v", s)
	}
	for name, tr := range traits {
		wantIdem := tool.Yes
		if name == app.ToolWriteFile || name == app.ToolEditFile || name == app.ToolDeleteFile || name == app.ToolWriteStdin || name == domain.ToolCopy || name == domain.ToolMove {
			wantIdem = tool.No
		}
		if tr.Idempotent != wantIdem {
			t.Fatalf("%s Idempotent = %v, want %v", name, tr.Idempotent, wantIdem)
		}
	}

	withEnv := newEnv(t, append(allTools(fakeSearcher{}), app.EnvTools(app.EnvDeps{})...))
	_, envTraits := withEnv.cat.Select(owner, tool.Selection{Mode: "agent", Groups: []string{app.GroupShell}})
	if s := envTraits["Environment"]; s.Idempotent != tool.No || s.Yieldable != tool.No || s.Group != app.GroupShell || s.Defers != tool.DeferQuestion {
		t.Fatalf("Environment switch traits = %+v", s)
	}
	if s := domain.CallTraits(domain.ToolEnvironment, `{"action":"list"}`, envTraits[domain.ToolEnvironment]); s.Idempotent != tool.Yes || s.Yieldable != tool.No || s.Group != app.GroupShell {
		t.Fatalf("Environment list traits = %+v", s)
	}
}

func TestKnownGroups(t *testing.T) {
	t.Parallel()
	e := newEnv(t, allTools(fakeSearcher{}))
	for _, tc := range []struct {
		name    string
		groups  []string
		unknown bool
	}{
		{"none", nil, false},
		{"registered", []string{app.GroupFS, app.GroupShell, app.GroupTodo, app.GroupWeb}, false},
		{"retired memory alias", []string{app.GroupFS, "memories"}, false},
		{"unknown", []string{app.GroupFS, "nope"}, true},
		{"empty name", []string{""}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := e.cat.KnownGroups(tc.groups)
			if got := errors.Is(err, domain.ErrUnknownToolGroup); got != tc.unknown || (err != nil) != tc.unknown {
				t.Fatalf("KnownGroups(%v) = %v", tc.groups, err)
			}
		})
	}
}
