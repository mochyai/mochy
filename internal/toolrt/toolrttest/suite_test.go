//go:build darwin || linux

package toolrttest

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/execenv"
	"github.com/mochyai/mochy/internal/llm"
	"github.com/mochyai/mochy/internal/tool"
	"github.com/mochyai/mochy/internal/toolrt"
)

// ref is a minimal Execute and AwaitCall, so the suite itself is checked
// before tools/app runs it.
type ref struct {
	tools  map[string]toolrt.Tool
	worlds execenv.Provisioner
}

type handle struct {
	Tool string
	Ref  execenv.Ref
	Key  execenv.StartKey
}

var errYield = errors.New("ref: yield")

func errorOutcome(err error) toolrt.Outcome {
	res := &llm.ToolResult{Parts: []llm.ToolOutputPart{{Type: llm.ToolPartTypeText, Text: err.Error()}}}
	return toolrt.Outcome{Result: res, IsError: true}
}

func textOutcome(s string) toolrt.Outcome {
	return toolrt.Outcome{Result: &llm.ToolResult{Parts: []llm.ToolOutputPart{{Type: llm.ToolPartTypeText, Text: s}}}}
}

func (r *ref) exec(ctx context.Context, inv toolrt.Invocation) (out toolrt.Outcome, err error) {
	defer func() {
		if p := recover(); p != nil {
			out, err = errorOutcome(fmt.Errorf("tool panicked: %v", p)), nil
		}
	}()
	if err := context.Cause(ctx); err != nil {
		return toolrt.Outcome{}, err
	}
	tl, ok := r.tools[inv.Name]
	if !ok {
		return errorOutcome(errors.New("unknown tool")), nil
	}
	if tl.Traits().Needs.World && inv.World == nil {
		return errorOutcome(errors.New("needs a world")), nil
	}
	switch tl := tl.(type) {
	case toolrt.Intent:
		d, err := tl.Intent(ctx, inv.Scope, inv.Args)
		if err != nil {
			return errorOutcome(err), nil
		}
		return toolrt.Outcome{Deferred: &d}, nil
	case toolrt.Resumable:
		return r.resume(ctx, tl, inv)
	case llm.InvokableTool:
		out, err := tl.InvokableRun(ctx, inv.Args, toolrt.WithScope(inv.Scope))
		if err != nil {
			return errorOutcome(err), nil
		}
		return textOutcome(out), nil
	}
	return errorOutcome(errors.New("not invokable")), nil
}

func (r *ref) resume(ctx context.Context, tl toolrt.Resumable, inv toolrt.Invocation) (toolrt.Outcome, error) {
	key, err := tl.Start(ctx, inv.Scope, inv.Args)
	if err != nil {
		return errorOutcome(err), nil
	}
	actx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	if inv.YieldAfter > 0 {
		stop := time.AfterFunc(inv.YieldAfter, func() { cancel(errYield) })
		defer stop.Stop()
	}
	if inv.YieldNow != nil {
		go func() {
			select {
			case <-inv.YieldNow:
				cancel(errYield)
			case <-actx.Done():
			}
		}()
	}
	o, err := tl.Await(actx, inv.Scope, key, inv.Args)
	if !errors.Is(context.Cause(actx), errYield) {
		return o, err
	}
	wref := inv.World.Ref()
	if wref == (execenv.Ref{}) {
		_ = tl.Stop(context.WithoutCancel(ctx), inv.Scope, key)
		return errorOutcome(errors.New("world cannot be reopened")), nil
	}
	h, _ := json.Marshal(handle{Tool: inv.Name, Ref: wref, Key: key})
	return toolrt.Outcome{Deferred: &tool.Deferred{Kind: tool.DeferBackground, Exec: inv.Exec, Pos: inv.Pos, Handle: h}}, nil
}

func (r *ref) await(ctx context.Context, sc toolrt.AwaitScope, d tool.Deferred, emit toolrt.Emitter) (toolrt.Outcome, error) {
	if d.Kind != tool.DeferBackground {
		return toolrt.Outcome{}, toolrt.ErrNotAwaitable
	}
	var h handle
	if err := json.Unmarshal(d.Handle, &h); err != nil {
		return errorOutcome(err), nil
	}
	tl, ok := r.tools[h.Tool].(toolrt.Resumable)
	if !ok {
		return errorOutcome(errors.New("not resumable")), nil
	}
	w, err := r.worlds.Open(ctx, h.Ref)
	if err != nil {
		return errorOutcome(err), nil
	}
	full := toolrt.Scope{Owner: sc.Owner, Run: sc.Run, RunExec: sc.RunExec, Exec: d.Exec, Pos: d.Pos, World: w, Emit: emit}
	return tl.Await(ctx, full, h.Key, "")
}

func newRef(t *testing.T, f *Fixture) Subject {
	r := &ref{tools: map[string]toolrt.Tool{}, worlds: f.Worlds()}
	for _, tl := range f.Tools {
		info, err := tl.Info(testCtx(t))
		must(t, "Info", err)
		r.tools[info.Name] = tl
	}
	return Subject{Exec: r.exec, Await: r.await}
}

func TestReference(t *testing.T) {
	Run(t, newRef)
}

func TestCheckNeedsScope(t *testing.T) {
	f := newFixture(t)
	for _, tl := range f.Tools {
		info, err := tl.Info(testCtx(t))
		must(t, "Info", err)
		if info.Name != Echo && info.Name != NeedsWorld && info.Name != Note {
			continue
		}
		t.Run(info.Name, func(t *testing.T) {
			effects := func() int { return f.st.noteCount() + len(f.st.scopes) }
			CheckNeedsScope(t, tl.(llm.InvokableTool), `{"text":"x"}`, effects)
		})
	}
}
