//go:build darwin || linux

package app_test

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	envapp "github.com/mochyai/mochy/internal/environment/app"
	envdomain "github.com/mochyai/mochy/internal/environment/domain"
	"github.com/mochyai/mochy/internal/execenv"
	execfake "github.com/mochyai/mochy/internal/execenv/fake"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/tools/app"
	"github.com/mochyai/mochy/internal/tools/domain"
)

type createdInvProv struct {
	*execfake.Provisioner
	ref   execenv.Ref
	image string
}

func (p *createdInvProv) Ensure(_ context.Context, _ execenv.WorldKey, _ execenv.Spec) (execenv.Ref, error) {
	return p.ref, nil
}

func (p *createdInvProv) Describe(_ context.Context, ref execenv.Ref) (execenv.Description, error) {
	return execenv.Description{Ref: ref, Image: p.image, State: "running"}, nil
}

func (p *createdInvProv) Owned(context.Context, kernel.OwnerID) ([]execenv.Description, error) {
	return nil, nil
}

func (p *createdInvProv) driver() execenv.Driver {
	d := p.Provisioner.Driver()
	d.Provisioner = p
	d.Inventory = p
	return d
}

// autoCreatedResolver builds a real ResolveWorld backed by e.prov/e.ref so
// CallWorld marks the first operation on an unfocused branch as auto-created.
func autoCreatedResolver(t *testing.T, e *env, image string) (*envapp.ResolveWorld, string, string) {
	t.Helper()
	b := envdomain.NewBranchEnv("b-auto", owner, "t-auto")
	branches := &pinTestBranches{snap: b.Snapshot(), ver: 1}
	prov := &createdInvProv{Provisioner: e.prov, ref: e.ref, image: image}
	rw, err := envapp.NewResolveWorld(
		envapp.Repos{Branches: branches, Defaults: pinTestDefaults{}},
		envapp.Worlds{
			envapp.MachineProvider: execenv.Driver{},
			execfake.ProviderID:    prov.driver(),
		},
		envapp.SandboxPlan{Provider: execfake.ProviderID},
		pinTestMachines{},
		pinTestStatus{},
		wallClock{},
	)
	if err != nil {
		t.Fatal(err)
	}
	root, err := e.world.FS().Resolve(t.Context(), ".")
	if err != nil {
		t.Fatal(err)
	}
	return rw, envapp.ShortID(e.ref.Handle), root.Path
}

func freshCreatedCallWorld(t *testing.T, e *env, image string) (execenv.World, string, string) {
	t.Helper()
	rw, id, workDir := autoCreatedResolver(t, e, image)
	w, err := rw.Do(t.Context(), "b-auto")
	if err != nil {
		t.Fatal(err)
	}
	return envapp.CallWorld(w), id, workDir
}

// Port of internal/tools/glob_test.go::TestGlob_AutoCreatesEnvironment:
// the call that made the world notes it after its result, the work dir as
// its info.
func TestGlob_AutoCreatesEnvironment(t *testing.T) {
	t.Parallel()
	s := newSession(t)
	s.put(t, "file.go", "x")
	rw, id, workDir := autoCreatedResolver(t, s.e, "")
	bw, err := rw.Do(t.Context(), "b-auto")
	if err != nil {
		t.Fatal(err)
	}
	s.world = envapp.CallWorld(bw)
	o := s.call(t, app.ToolGlob, args("pattern", "*.go"))
	want := fmt.Sprintf("file.go\nEnvironment auto-created: %s (workdir: %s)", id, workDir)
	if got := text(o); o.IsError || got != want {
		t.Fatalf("Glob = %q, want %q", got, want)
	}
	// A later call on the same branch reuses the focused world and notes nothing.
	bw2, err := rw.Do(t.Context(), "b-auto")
	if err != nil {
		t.Fatal(err)
	}
	s.world = envapp.CallWorld(bw2)
	if got := text(s.call(t, app.ToolGlob, args("pattern", "*.go"))); got != "file.go" {
		t.Fatalf("Glob in an existing world = %q", got)
	}
}

// The other file tools note the world after their result too, its image
// with the work dir; an error result notes nothing.
func TestFileToolsNoteAutoCreatedEnvironment(t *testing.T) {
	t.Parallel()
	s := newSession(t)
	root, err := s.e.world.FS().Resolve(t.Context(), ".")
	if err != nil {
		t.Fatal(err)
	}
	id, workDir := envapp.ShortID(s.e.ref.Handle), root.Path
	note := fmt.Sprintf("\nEnvironment auto-created: %s (workdir: %s, image: img:1)", id, workDir)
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
		s.world, _, _ = freshCreatedCallWorld(t, s.e, "img:1")
		if o := s.call(t, c.name, c.args); o.IsError || !strings.HasSuffix(text(o), note) {
			t.Fatalf("%s = %q, want the note at the end (%q)", c.name, text(o), note)
		}
	}
	s.world, _, _ = freshCreatedCallWorld(t, s.e, "img:1")
	if o := s.call(t, domain.ToolMove, args("source", "a.txt", "dest", "b.txt")); o.IsError {
		t.Fatalf("Move = %q", text(o))
	} else {
		var mv app.MoveOutput
		if err := json.Unmarshal([]byte(text(o)), &mv); err != nil {
			t.Fatalf("Move JSON %q: %v", text(o), err)
		}
		if mv.CreatedEnvID != id || mv.CreatedEnvInfo != workDir+", image: img:1" {
			t.Fatalf("Move created_env = %+v, want id=%s workDir=%s", mv, id, workDir)
		}
	}
	s.world, _, _ = freshCreatedCallWorld(t, s.e, "img:1")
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
	cw, id, workDir := freshCreatedCallWorld(t, e.env, "")
	inv.World = cw
	inv.YieldNow = make(chan struct{})
	o := e.exec(t, inv)
	wantPrefix := fmt.Sprintf("Environment auto-created: %s (%s)\nWall time: ", id, workDir)
	if got := text(o); o.IsError || !strings.HasPrefix(got, wantPrefix) {
		t.Fatalf("output = %q, want prefix %q", got, wantPrefix)
	}
}
