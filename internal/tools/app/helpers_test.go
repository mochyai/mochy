//go:build darwin || linux

package app_test

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/execenv"
	"github.com/mochyai/mochy/internal/execenv/fake"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/llm"
	"github.com/mochyai/mochy/internal/tool"
	"github.com/mochyai/mochy/internal/toolrt"
	"github.com/mochyai/mochy/internal/tools/app"
)

// wallClock is the real clock; production wires kernel/wallclock.
type wallClock struct{}

func (wallClock) Now() time.Time { return time.Now() }

func (wallClock) NewTimer(d time.Duration) kernel.Timer { return wallTimer{time.NewTimer(d)} }

type wallTimer struct{ t *time.Timer }

func (w wallTimer) C() <-chan time.Time { return w.t.C }
func (w wallTimer) Stop() bool          { return w.t.Stop() }

func testCtx(t *testing.T) context.Context {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	t.Cleanup(cancel)
	return ctx
}

const owner kernel.OwnerID = "owner-1"

// allGroups selects every general and web tool.
var allGroups = tool.Selection{Mode: "agent", Groups: []string{app.GroupFS, app.GroupShell, app.GroupTodo, app.GroupWeb}}

// env is a fake backend with one world and a catalog over it.
type env struct {
	back  *fake.Backend
	prov  *fake.Provisioner
	ref   execenv.Ref
	world execenv.World
	cat   *app.Catalog
	round int
	// runExec is unique per env: saved results go to the shared /tmp.
	runExec string
	execs   []kernel.ExecID
}

func newEnv(t *testing.T, tools []toolrt.Tool) *env {
	t.Helper()
	return newEnvWith(t, app.Deps{Clock: wallClock{}, Images: newFakeImageBlobs()}, tools)
}

// newEnvWith is newEnv with d's clock and yield; Worlds is the env's backend.
func newEnvWith(t *testing.T, d app.Deps, tools []toolrt.Tool) *env {
	t.Helper()
	b := fake.NewBackend(t.TempDir())
	p := b.New()
	ref, err := p.Ensure(testCtx(t), execenv.WorldKey("w-"+rand.Text()), execenv.Spec{Owner: owner, Label: "t"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = p.Destroy(context.Background(), ref) })
	w, err := p.Open(testCtx(t), ref)
	if err != nil {
		t.Fatal(err)
	}
	d.Worlds = b.New()
	cat, err := app.RegisterTools(testCtx(t), d, tools)
	if err != nil {
		t.Fatal(err)
	}
	e := &env{back: b, prov: p, ref: ref, world: w, cat: cat, runExec: "run-exec-" + rand.Text()}
	return e
}

// inv builds a fresh call of name in the env's world.
func (e *env) inv(name, args string) toolrt.Invocation {
	e.round++
	pos := tool.Pos{Path: "t", Round: e.round}
	exec := kernel.DeriveExecID(e.runExec, pos)
	e.execs = append(e.execs, exec)
	return toolrt.Invocation{
		Scope: toolrt.Scope{
			Owner: owner, Run: "run", RunExec: kernel.ExecID(e.runExec), Branch: "b", Exec: exec, Pos: pos,
			Lease:     &kernel.LeaseRef{Key: kernel.ExecFenceKey(exec), Gen: 1},
			Selection: allGroups, World: e.world, Emit: &recorder{},
		},
		Name: name, Args: args,
	}
}

func (e *env) exec(t *testing.T, inv toolrt.Invocation) toolrt.Outcome {
	t.Helper()
	o, err := e.cat.Execute(testCtx(t), inv)
	if err != nil {
		t.Fatalf("Execute(%s): %v", inv.Name, err)
	}
	return o
}

func awaitScope(sc toolrt.Scope) toolrt.AwaitScope {
	return toolrt.AwaitScope{Owner: sc.Owner, Run: sc.Run, RunExec: sc.RunExec, Exec: sc.Exec}
}

type recorder struct {
	mu  sync.Mutex
	n   int
	out []byte
}

func (r *recorder) Progress(kernel.ExecID, tool.Progress) error {
	r.mu.Lock()
	r.n++
	r.mu.Unlock()
	return nil
}

func (r *recorder) Output(_ kernel.ExecID, data []byte) error {
	r.mu.Lock()
	r.out = append(r.out, data...)
	r.mu.Unlock()
	return nil
}

func text(o toolrt.Outcome) string {
	if o.Result == nil {
		return ""
	}
	var b strings.Builder
	for _, p := range o.Result.Parts {
		if p.Type == llm.ToolPartTypeText {
			b.WriteString(p.Text)
		}
	}
	return b.String()
}

// errText is the old client's failure envelope around msg, the text of
// every error result.
func errText(msg string) string {
	b, err := json.Marshal(map[string]string{"error": msg})
	if err != nil {
		panic(err)
	}
	return string(b)
}

func wantText(t *testing.T, o toolrt.Outcome, isError bool, contains string) {
	t.Helper()
	if o.Deferred != nil {
		t.Fatalf("got Deferred %+v, want a result", *o.Deferred)
	}
	if o.IsError != isError || !strings.Contains(text(o), contains) {
		t.Fatalf("result %q (IsError %v), want IsError %v containing %q", text(o), o.IsError, isError, contains)
	}
}
