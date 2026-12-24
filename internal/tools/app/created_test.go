//go:build darwin || linux

package app_test

import (
	"encoding/json"
	"strings"
	"testing"

	envapp "github.com/mochyai/mochy/internal/environment/app"
	"github.com/mochyai/mochy/internal/execenv"
	"github.com/mochyai/mochy/internal/tools/app"
	"github.com/mochyai/mochy/internal/tools/domain"
)

// createdWorld is a call's world whose first operation made it.
type createdWorld struct {
	execenv.World
	c *envapp.Created
}

func (w createdWorld) Created() *envapp.Created { return w.c }

var newEnvCreated = &envapp.Created{ID: "new-env", WorkDir: "/workspace"}

// Port of internal/tools/glob_test.go::TestGlob_AutoCreatesEnvironment:
// the call that made the world notes it after its result, the work dir as
// its info.
func TestGlob_AutoCreatesEnvironment(t *testing.T) {
	t.Parallel()
	s := newSession(t)
	s.put(t, "file.go", "x")
	s.world = createdWorld{World: s.e.world, c: newEnvCreated}
	o := s.call(t, app.ToolGlob, args("pattern", "*.go"))
	if got, want := text(o), "file.go\nEnvironment auto-created: new-env (workdir: /workspace)"; o.IsError || got != want {
		t.Fatalf("Glob = %q, want %q", got, want)
	}
	// A call whose world was made before notes nothing.
	s.world = createdWorld{World: s.e.world}
	if got := text(s.call(t, app.ToolGlob, args("pattern", "*.go"))); got != "file.go" {
		t.Fatalf("Glob in an existing world = %q", got)
	}
}

// The other file tools note the world after their result too, its image
// with the work dir; an error result notes nothing.
func TestFileToolsNoteAutoCreatedEnvironment(t *testing.T) {
	t.Parallel()
	s := newSession(t)
	s.world = createdWorld{World: s.e.world, c: &envapp.Created{ID: "c1", WorkDir: "/root", Image: "img:1"}}
	const note = "\nEnvironment auto-created: c1 (workdir: /root, image: img:1)"
	for _, c := range []struct {
		name string
		args map[string]any
	}{
		{app.ToolWriteFile, args("file_path", "a.txt", "content", "one\n")},
		{app.ToolReadFile, args("file_path", "a.txt")},
		{app.ToolEditFile, args("file_path", "a.txt", "old_string", "one", "new_string", "two")},
		{app.ToolGrep, args("pattern", "two")},
		{app.ToolTree, args("depth", 1)},
	} {
		if o := s.call(t, c.name, c.args); o.IsError || !strings.HasSuffix(text(o), note) {
			t.Fatalf("%s = %q, want the note at the end", c.name, text(o))
		}
	}
	if o := s.call(t, domain.ToolMove, args("source", "a.txt", "dest", "b.txt")); o.IsError {
		t.Fatalf("Move = %q", text(o))
	} else {
		var mv app.MoveOutput
		if err := json.Unmarshal([]byte(text(o)), &mv); err != nil {
			t.Fatalf("Move JSON %q: %v", text(o), err)
		}
		if mv.CreatedEnvID != "c1" || mv.CreatedEnvInfo != "/root, image: img:1" {
			t.Fatalf("Move created_env = %+v", mv)
		}
	}
	if o := s.call(t, app.ToolReadFile, args("file_path", "missing.txt")); !o.IsError || strings.Contains(text(o), "auto-created") {
		t.Fatalf("an error result = %q", text(o))
	}
}

// Port of internal/tools/exec_command_test.go::
// TestExecCommandNotesAutoCreatedEnvironment: the note is the first line,
// above the wall time.
func TestExecCommandNotesAutoCreatedEnvironment(t *testing.T) {
	t.Parallel()
	e := frozenEnv(t)
	inv := e.inv(app.ToolExecCommand, execArgs("ls"))
	inv.World = createdWorld{World: inv.World, c: newEnvCreated}
	inv.YieldNow = make(chan struct{})
	o := e.exec(t, inv)
	if got := text(o); o.IsError || !strings.HasPrefix(got, "Environment auto-created: new-env (/workspace)\nWall time: ") {
		t.Fatalf("output = %q", got)
	}
}
