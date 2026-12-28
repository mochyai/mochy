//go:build darwin || linux

// Package toolrttest is the contract suite of toolrt: every guarantee in the
// toolrt package doc is a case here. A Subject is the composition under test,
// the base tools/app.Execute with AwaitCall.
// The suite brings its own sample tools and a fake execenv backend; the
// Subject registers the tools and opens worlds through Fixture.Worlds.
package toolrttest

import (
	"context"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/execenv"
	"github.com/mochyai/mochy/internal/execenv/fake"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/tool"
	"github.com/mochyai/mochy/internal/toolrt"
)

// Fixture is what one case shares between its Subjects.
type Fixture struct {
	// Owner owns World and every scope the suite builds.
	Owner kernel.OwnerID
	// Tools are the sample tools; register all of them.
	Tools []toolrt.Tool

	backend *fake.Backend
	ref     execenv.Ref
	world   execenv.World
	st      *state
}

// Worlds returns a provisioner over the fixture's backend with its own
// identity, like one more server process. AwaitCall opens worlds with it.
func (f *Fixture) Worlds() execenv.Provisioner { return f.backend.New() }

// Subject is one composition under test.
type Subject struct {
	Exec  toolrt.Exec
	Await toolrt.AwaitFunc
	// Selection admits every sample tool in Exec.
	Selection tool.Selection
}

type testCase struct {
	name string
	fn   func(t *testing.T, c *env)
}

// env is one running case: the fixture and two Subjects over it, standing
// for two server processes.
type env struct {
	f       *Fixture
	s, peer Subject
}

// Run runs every contract case. newSubject is called twice per case with the
// same Fixture.
func Run(t *testing.T, newSubject func(t *testing.T, f *Fixture) Subject) {
	t.Helper()
	for _, c := range allCases() {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			f := newFixture(t)
			c.fn(t, &env{f: f, s: newSubject(t, f), peer: newSubject(t, f)})
		})
	}
}

func allCases() []testCase {
	var all []testCase
	for _, g := range [][]testCase{plainCases, intentCases, resumableCases} {
		all = append(all, g...)
	}
	return all
}

func newFixture(t *testing.T) *Fixture {
	t.Helper()
	b := fake.NewBackend(t.TempDir())
	p := b.New()
	owner := kernel.OwnerID("rt-owner")
	ref, err := p.Ensure(testCtx(t), "rt-world", execenv.Spec{Owner: owner, Label: "rt"})
	if err != nil {
		t.Fatalf("Ensure: %v", err)
	}
	t.Cleanup(func() { _ = p.Destroy(context.Background(), ref) }) // best effort; Destroy is idempotent
	w, err := p.Open(testCtx(t), ref)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	st := &state{scopes: map[string]toolrt.Scope{}, runs: map[string]int{}, startRefs: map[string]string{}, noteGen: 1}
	return &Fixture{Owner: owner, Tools: sampleTools(st), backend: b, ref: ref, world: w, st: st}
}

func sampleTools(st *state) []toolrt.Tool {
	shell := tool.Traits{Idempotent: tool.No, Yieldable: tool.Yes, ConcurrentSafe: tool.No, Needs: tool.Needs{World: true}}
	return []toolrt.Tool{
		echoTool{base{Echo, plainTraits}, st},
		echoTool{base{Movable, tool.Traits{Idempotent: tool.Yes, Yieldable: tool.Yes, ConcurrentSafe: tool.Yes}}, st},
		worldTool{base{NeedsWorld, tool.Traits{Idempotent: tool.Yes, Yieldable: tool.No, ConcurrentSafe: tool.Yes, Needs: tool.Needs{World: true}}}, st},
		intentTool{base{Ask, tool.Traits{Idempotent: tool.Yes, Yieldable: tool.No, ConcurrentSafe: tool.No, Defers: tool.DeferQuestion}}, st, tool.DeferQuestion},
		intentTool{base{Delegate, tool.Traits{Idempotent: tool.Yes, Yieldable: tool.No, ConcurrentSafe: tool.Yes, Defers: tool.DeferDelegation}}, st, tool.DeferDelegation},
		shellTool{base{Shell, shell}, st},
		noteTool{base{Note, tool.Traits{Idempotent: tool.No, Yieldable: tool.No, ConcurrentSafe: tool.No}}, st},
	}
}

// timeout bounds every case.
const timeout = 30 * time.Second

func testCtx(t *testing.T) context.Context {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	t.Cleanup(cancel)
	return ctx
}
