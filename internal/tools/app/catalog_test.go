//go:build darwin || linux

package app_test

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/cloudwego/eino/schema"

	"github.com/mochyai/mochy/internal/execenv"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/msg/wire"
	"github.com/mochyai/mochy/internal/tool"
	"github.com/mochyai/mochy/internal/toolrt"
	"github.com/mochyai/mochy/internal/tools/app"
	"github.com/mochyai/mochy/internal/tools/app/apptest"
	"github.com/mochyai/mochy/internal/tools/domain"
	"github.com/mochyai/mochy/internal/tools/web"
)

func snapNames(snaps []wire.ToolSnapshot) []string {
	out := make([]string, 0, len(snaps))
	for _, s := range snaps {
		out = append(out, s.Name)
	}
	return out
}

func allTools(s web.Searcher) []toolrt.Tool {
	g := generalTools(app.GeneralDeps{})
	return append(g, apptest.WebTools(s, fakeFetcher{})...)
}

// Select depends only on the registered catalog, selection, and optional
// AllowTool predicate, never on execenv.World. Snapshots are precomputed once
// at registration and preserve modelOrder.
func TestCatalogSelect(t *testing.T) {
	e := newEnv(t, allTools(fakeSearcher{}))
	wantAll := []string{"exec_command", "Read", "Edit", "Write", "Delete", "Glob", "Tree", "Grep",
		"update_plan", "Copy", "Move", "WebSearch", "WebFetch", "TaskStop", "write_stdin"}
	snaps, traits := e.cat.Select(owner, allGroups)
	if got := snapNames(snaps); !slices.Equal(got, wantAll) {
		t.Fatalf("Select(allGroups) = %v, want %v", got, wantAll)
	}
	for _, s := range snaps {
		if s.Hash == "" || s.CompatVersion != 1 {
			t.Fatalf("snapshot %s = %+v", s.Name, s)
		}
		if _, ok := traits[s.Name]; !ok {
			t.Fatalf("missing traits for %s", s.Name)
		}
		if byName, ok := e.cat.Snapshot(s.Name); !ok || byName.Hash != s.Hash {
			t.Fatalf("Snapshot(%s) = %+v, %v; want hash %s", s.Name, byName, ok, s.Hash)
		}
	}
	if _, ok := e.cat.Snapshot("Nope"); ok {
		t.Fatal("Snapshot returned true for unregistered tool")
	}
	onlyWeb := tool.Selection{Groups: []string{app.GroupWeb}}
	if got := snapNames(first(e.cat.Select(owner, onlyWeb))); !slices.Equal(got, []string{"WebSearch", "WebFetch", "Read", "Grep", "TaskStop", "write_stdin"}) {
		t.Fatalf("web group: %v", got)
	}
	noSearch := newEnv(t, allTools(nil))
	if got := snapNames(first(noSearch.cat.Select(owner, allGroups))); !slices.Equal(got, wantAll) {
		t.Fatalf("without a deployment search backend: %v, want %v", got, wantAll)
	}

	// AllowTool filters per owner in both Select and Execute, and custom
	// CompatVersion is reflected in the precomputed snapshot.
	other := kernel.OwnerID("owner-2")
	v2 := named{name: "CustomV2", traits: tool.Traits{Idempotent: tool.Yes, Yieldable: tool.No, ConcurrentSafe: tool.Yes, Group: app.GroupFS, CompatVersion: 2}}
	gated := newEnvWith(t, app.Deps{
		Clock: wallClock{},
		AllowTool: func(o kernel.OwnerID, name tool.ToolName) bool {
			return !(o == other && name == app.ToolExecCommand)
		},
	}, append(generalTools(app.GeneralDeps{}), v2))

	snaps1, traits1 := gated.cat.Select(owner, allGroups)
	if !slices.Contains(snapNames(snaps1), app.ToolExecCommand) {
		t.Fatalf("owner-1 missing exec_command: %v", snapNames(snaps1))
	}
	if _, ok := traits1[app.ToolExecCommand]; !ok {
		t.Fatal("owner-1 missing exec_command traits")
	}
	if s, ok := gated.cat.Snapshot("CustomV2"); !ok || s.CompatVersion != 2 {
		t.Fatalf("CustomV2 snapshot = %+v, %v", s, ok)
	}

	snaps2, traits2 := gated.cat.Select(other, allGroups)
	if slices.Contains(snapNames(snaps2), app.ToolExecCommand) {
		t.Fatalf("owner-2 should not see exec_command: %v", snapNames(snaps2))
	}
	if _, ok := traits2[app.ToolExecCommand]; ok {
		t.Fatal("owner-2 should not have exec_command traits")
	}
	// Gate 1 rejects a disallowed tool with ErrToolNotInSet even on bad args.
	inv := gated.inv(app.ToolExecCommand, `"not-an-object"`)
	inv.Owner = other
	wantText(t, gated.exec(t, inv), true, domain.ErrToolNotInSet.Error())
}

func TestListTools(t *testing.T) {
	e := newEnv(t, allTools(fakeSearcher{}))
	list := e.cat.ListTools()
	if len(list) != 15 || list[0].Name != "Copy" {
		t.Fatalf("ListTools = %+v", list)
	}
	for _, l := range list {
		if l.Desc == "" || l.Group == "" {
			t.Errorf("tool %s lacks a description or group", l.Name)
		}
		if l.Name == app.ToolExecCommand && !l.Needs.World {
			t.Error("exec_command does not declare its world")
		}
	}
}

func TestExecuteAdmission(t *testing.T) {
	e := generalEnv(t)
	for _, tc := range []struct {
		name     string
		inv      func() toolrt.Invocation
		contains string
	}{
		{"not selected", func() toolrt.Invocation {
			inv := e.inv(app.ToolExecCommand, execArgs("true"))
			inv.Selection = tool.Selection{Groups: []string{app.GroupFS}}
			return inv
		}, domain.ErrToolNotInSet.Error()},
		{"unknown", func() toolrt.Invocation { return e.inv("Nope", `{}`) }, domain.ErrToolNotInSet.Error()},
		{"args not an object", func() toolrt.Invocation { return e.inv(app.ToolExecCommand, `"ls"`) }, domain.ErrInvalidArgs.Error()},
		{"no world", func() toolrt.Invocation {
			inv := e.inv(app.ToolWriteFile, `{"file_path":"a","content":"b"}`)
			inv.World = nil
			return inv
		}, domain.ErrNeedsWorld.Error()},
		{"empty-capability world", func() toolrt.Invocation {
			inv := e.inv(app.ToolWriteFile, `{"file_path":"a","content":"b"}`)
			inv.World = partialWorld{}
			return inv
		}, domain.ErrNeedsWorld.Error()},
		{"fs-only world lets exec_command reach ErrUnsupported", func() toolrt.Invocation {
			inv := e.inv(app.ToolExecCommand, execArgs("true"))
			inv.World = partialWorld{caps: execenv.Capabilities{FS: true}, fs: e.world.FS()}
			return inv
		}, execenv.ErrUnsupported.Error()},
		{"process-only world lets Write reach ErrUnsupported", func() toolrt.Invocation {
			inv := e.inv(app.ToolWriteFile, `{"file_path":"a","content":"b"}`)
			inv.World = partialWorld{caps: execenv.Capabilities{Process: true}, proc: e.world.Process()}
			return inv
		}, execenv.ErrUnsupported.Error()},
	} {
		t.Run(tc.name, func(t *testing.T) { wantText(t, e.exec(t, tc.inv()), true, tc.contains) })
	}
}

type partialWorld struct {
	caps execenv.Capabilities
	fs   execenv.FS
	proc execenv.Process
}

func (w partialWorld) Capabilities() execenv.Capabilities { return w.caps }
func (w partialWorld) Ref() execenv.Ref                   { return execenv.Ref{Provider: "partial", Handle: "w"} }
func (w partialWorld) FS() execenv.FS {
	if w.fs != nil {
		return w.fs
	}
	return unsupportedFS{}
}
func (w partialWorld) Process() execenv.Process {
	if w.proc != nil {
		return w.proc
	}
	return unsupportedProcess{}
}
func (w partialWorld) Browser(context.Context) (execenv.Browser, error) { return nil, nil }

type unsupportedFS struct{ execenv.FS }

func (unsupportedFS) Resolve(context.Context, string) (execenv.Target, error) {
	return execenv.Target{}, execenv.ErrUnsupported
}

type unsupportedProcess struct{ execenv.Process }

func (unsupportedProcess) Start(context.Context, execenv.StartKey, execenv.Cmd) error {
	return execenv.ErrUnsupported
}

type named struct {
	toolrt.Tool
	name   string
	traits tool.Traits
}

func (n named) Info(context.Context) (*schema.ToolInfo, error) {
	return &schema.ToolInfo{Name: n.name}, nil
}
func (n named) Traits() tool.Traits { return n.traits }

// namedIntent only encodes an intent: none of its calls can go to the
// background.
type namedIntent struct{ named }

func (namedIntent) Intent(context.Context, toolrt.Scope, string) (tool.Deferred, error) {
	return tool.Deferred{}, nil
}

func TestRegisterToolsErrors(t *testing.T) {
	ok := tool.Traits{Idempotent: tool.Yes, Yieldable: tool.No, ConcurrentSafe: tool.Yes, Group: "g"}
	yieldable := tool.Traits{Idempotent: tool.Yes, Yieldable: tool.Yes, ConcurrentSafe: tool.Yes, Group: "g"}
	for _, tc := range []struct {
		name  string
		tools []toolrt.Tool
		want  error
	}{
		{"duplicate", []toolrt.Tool{named{name: "A", traits: ok}, named{name: "A", traits: ok}}, domain.ErrDuplicateTool},
		{"bad name", []toolrt.Tool{named{name: "a-b", traits: ok}}, domain.ErrInvalidToolName},
		{"traits undeclared", []toolrt.Tool{named{name: "A"}}, domain.ErrTraitsUndeclared},
		{"yieldable intent", []toolrt.Tool{namedIntent{named{name: "A", traits: yieldable}}}, domain.ErrToolShape},
		{"general twice", append(generalTools(app.GeneralDeps{}), generalTools(app.GeneralDeps{})...), domain.ErrDuplicateTool},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := app.RegisterTools(context.Background(), app.Deps{Clock: wallClock{}}, tc.tools)
			if !errors.Is(err, tc.want) {
				t.Fatalf("RegisterTools = %v, want %v", err, tc.want)
			}
		})
	}
}
