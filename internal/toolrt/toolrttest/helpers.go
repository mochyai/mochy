//go:build darwin || linux

package toolrttest

import (
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"testing"

	"github.com/mochyai/mochy/internal/execenv"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/llm"
	"github.com/mochyai/mochy/internal/tool"
	"github.com/mochyai/mochy/internal/toolrt"
)

const (
	runID   kernel.RunID    = "rt-run"
	runExec kernel.ExecID   = "rt-run-exec"
	branch  kernel.BranchID = "rt-branch"
)

// recorder is an Emitter that keeps every progress report.
type recorder struct {
	mu    sync.Mutex
	execs []kernel.ExecID
}

func (r *recorder) Progress(exec kernel.ExecID, _ tool.Progress) error {
	r.mu.Lock()
	r.execs = append(r.execs, exec)
	r.mu.Unlock()
	return nil
}

func (r *recorder) Output(exec kernel.ExecID, _ []byte) error {
	r.mu.Lock()
	r.execs = append(r.execs, exec)
	r.mu.Unlock()
	return nil
}

func (r *recorder) seen() []kernel.ExecID {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]kernel.ExecID(nil), r.execs...)
}

// wantOnly fails unless every report was for exec.
func (r *recorder) wantOnly(t *testing.T, exec kernel.ExecID) {
	t.Helper()
	for _, e := range r.seen() {
		if e != exec {
			t.Fatalf("progress reported for %q, want only %q", e, exec)
		}
	}
}

// inv builds a fresh call of name at round, with a valid lease and the
// fixture's world.
func (c *env) inv(name string, round int, a args) (toolrt.Invocation, *recorder) {
	pos := tool.Pos{Path: "rt", Round: round}
	exec := kernel.DeriveExecID(string(runExec), pos)
	raw, _ := json.Marshal(a) // args has only plain fields
	rec := &recorder{}
	sc := toolrt.Scope{
		Owner:     c.f.Owner,
		Run:       runID,
		RunExec:   runExec,
		Branch:    branch,
		Exec:      exec,
		Pos:       pos,
		Lease:     &kernel.LeaseRef{Key: kernel.ExecFenceKey(exec), Gen: c.f.st.gen()},
		Selection: c.s.Selection,
		World:     c.f.world,
		Emit:      rec,
	}
	return toolrt.Invocation{Scope: sc, Name: name, Args: string(raw)}, rec
}

func awaitScope(sc toolrt.Scope) toolrt.AwaitScope {
	return toolrt.AwaitScope{Owner: sc.Owner, Run: sc.Run, RunExec: sc.RunExec, Exec: sc.Exec}
}

func (s *state) gen() int64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.noteGen
}

func (s *state) runsOf(name string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.runs[name]
}

// zeroRefWorld is a world that reports a zero Ref, like a scratch world.
type zeroRefWorld struct{ execenv.World }

func (zeroRefWorld) Ref() execenv.Ref { return execenv.Ref{} }

// text joins the text parts of an Outcome's result.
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

// wantResult fails unless o is a final result with the given error flag and,
// when body is non-empty, that text.
func wantResult(t *testing.T, o toolrt.Outcome, isError bool, body string) {
	t.Helper()
	if o.Deferred != nil {
		t.Fatalf("Outcome deferred %+v, want a result", *o.Deferred)
	}
	if o.IsError != isError {
		t.Fatalf("IsError = %v (%q), want %v", o.IsError, text(o), isError)
	}
	if body != "" && text(o) != body {
		t.Fatalf("result = %q, want %q", text(o), body)
	}
}

func must(t *testing.T, what string, err error) {
	t.Helper()
	if err != nil {
		t.Fatalf("%s: %v", what, err)
	}
}

func refString(r execenv.Ref) string { return fmt.Sprint(r) }
