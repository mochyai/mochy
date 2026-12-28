//go:build darwin || linux

package toolrttest

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/mochyai/mochy/internal/execenv"
	"github.com/mochyai/mochy/internal/llm"
	"github.com/mochyai/mochy/internal/tool"
	"github.com/mochyai/mochy/internal/toolrt"
)

var errInvokedIntent = errors.New("toolrttest: an Intent tool was run directly")

type intentTool struct {
	base
	st   *state
	kind tool.DeferKind
}

func (i intentTool) InvokableRun(context.Context, string, ...llm.ToolOption) (string, error) {
	i.st.countRun(i.name)
	return "", errInvokedIntent
}

func (i intentTool) Intent(_ context.Context, sc toolrt.Scope, raw string) (tool.Deferred, error) {
	i.st.mu.Lock()
	i.st.intents++
	i.st.mu.Unlock()
	return tool.Deferred{Kind: i.kind, Exec: sc.Exec, Pos: sc.Pos, Intent: []byte(raw)}, nil
}

type shellTool struct {
	base
	st *state
}

func (s shellTool) InvokableRun(context.Context, string, ...llm.ToolOption) (string, error) {
	s.st.countRun(s.name)
	return "", errors.New("toolrttest: a Resumable tool was run directly")
}

// Start derives the StartKey from Exec, so starting the same call twice
// starts one process.
func (s shellTool) Start(ctx context.Context, sc toolrt.Scope, raw string) (execenv.StartKey, error) {
	if sc.World == nil {
		return "", errors.New("toolrttest: no world")
	}
	a, err := parseArgs(raw)
	if err != nil {
		return "", err
	}
	key := execenv.StartKey("rt-" + string(sc.Exec))
	if err := sc.World.Process().Start(ctx, key, execenv.Cmd{Argv: []string{"sh", "-c", a.Script}}); err != nil {
		return "", err
	}
	s.st.mu.Lock()
	s.st.startRefs[string(key)] = fmt.Sprint(sc.World.Ref())
	s.st.mu.Unlock()
	return key, nil
}

// Await reads the whole output from offset 0, so every Await of one key
// gives the same result. Each chunk is reported as output and progress.
func (s shellTool) Await(ctx context.Context, sc toolrt.Scope, key execenv.StartKey, _ string) (toolrt.Outcome, error) {
	var out []byte
	var off int64
	for {
		c, err := sc.World.Process().Read(ctx, key, off, 1<<16)
		if err != nil {
			if ctx.Err() != nil {
				return toolrt.Outcome{}, context.Cause(ctx)
			}
			return toolrt.Outcome{}, err
		}
		out, off = append(out, c.Data...), c.Next
		if len(c.Data) > 0 && sc.Emit != nil {
			if err := sc.Emit.Output(sc.Exec, c.Data); err != nil {
				return toolrt.Outcome{}, err
			}
			if err := sc.Emit.Progress(sc.Exec, tool.Progress{Bytes: off}); err != nil {
				return toolrt.Outcome{}, err
			}
		}
		if c.Exit != nil {
			text := string(out)
			res := &llm.ToolResult{Parts: []llm.ToolOutputPart{{Type: llm.ToolPartTypeText, Text: text}}}
			return toolrt.Outcome{Result: res, IsError: c.Exit.Code != 0}, nil
		}
	}
}

func (s shellTool) Stop(ctx context.Context, sc toolrt.Scope, key execenv.StartKey) error {
	return sc.World.Process().Kill(ctx, key, time.Second)
}

type noteTool struct {
	base
	st *state
}

// InvokableRun stands for a tool writing its own state: the in-memory
// generation check plays Leases.Check inside the write's Tx.
func (n noteTool) InvokableRun(_ context.Context, raw string, opts ...llm.ToolOption) (string, error) {
	n.st.countRun(n.name)
	sc, ok := toolrt.ScopeOf(opts...)
	if !ok {
		return "", errNoScope
	}
	a, err := parseArgs(raw)
	if err != nil {
		return "", err
	}
	n.st.mu.Lock()
	defer n.st.mu.Unlock()
	if sc.Lease == nil || sc.Lease.Gen != n.st.noteGen {
		return "", errors.New("toolrttest: lease lost")
	}
	n.st.notes = append(n.st.notes, a.Text)
	return "noted", nil
}
