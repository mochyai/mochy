package fstool

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/mochyai/mochy/internal/llm"
	"github.com/mochyai/mochy/internal/tool"
	"github.com/mochyai/mochy/internal/toolrt"
	"github.com/mochyai/mochy/internal/tools/app/toolbase"
	"github.com/mochyai/mochy/internal/tools/domain"
)

// fileTool is a file tool: run also returns the file state the call
// observed or wrote, which the result carries as Outcome.File. A state
// that comes with an error (an unconfirmed write) is kept too.
type fileTool struct {
	info   *llm.ToolInfo
	traits tool.Traits
	run    func(ctx context.Context, sc toolrt.Scope, args string) (fileOutput, *tool.FileState, error)
}

// fileOutput is a file tool's text, optional image (for Read of an image),
// and optional display-only metadata.
type fileOutput struct {
	text    string
	image   *llm.ToolOutputPart
	display json.RawMessage
}

// textOnly adapts a file tool whose result is text.
func textOnly(run func(ctx context.Context, sc toolrt.Scope, args string) (string, *tool.FileState, error)) func(
	context.Context, toolrt.Scope, string) (fileOutput, *tool.FileState, error) {
	return func(ctx context.Context, sc toolrt.Scope, args string) (fileOutput, *tool.FileState, error) {
		s, st, err := run(ctx, sc, args)
		return fileOutput{text: s}, st, err
	}
}

func (f fileTool) Info(context.Context) (*llm.ToolInfo, error) { return f.info, nil }

func (f fileTool) Traits() tool.Traits { return f.traits }

// InvokableRun runs only with a Scope; without one it does nothing.
func (f fileTool) InvokableRun(ctx context.Context, args string, opts ...llm.ToolOption) (string, error) {
	sc, ok := toolrt.ScopeOf(opts...)
	if !ok {
		return "", toolbase.ErrNoScope
	}
	out, _, err := f.run(ctx, sc, args)
	return out.text, err
}

// RunSettled is Catalog.run for a fileTool. An unconfirmed write is a result
// whatever error caused it, so it is not retried as an offline world.
func (f fileTool) RunSettled(ctx context.Context, sc toolrt.Scope, args string) (toolrt.Outcome, error) {
	out, state, err := f.run(ctx, sc, args)
	var nc *domain.NotConfirmedError
	switch {
	case err != nil && ctx.Err() == nil && errors.As(err, &nc):
		o := toolbase.ErrorOutcome(err)
		o.File = state
		return o, nil
	case err != nil:
		return toolbase.Settle(ctx, err)
	}
	if err := context.Cause(ctx); err != nil && !toolbase.Stopped(ctx) {
		return toolrt.Outcome{}, err
	}
	o := toolbase.TextOutcome(out.text)
	if out.image != nil {
		o.Result.Parts = append(o.Result.Parts, *out.image)
	}
	o.File = state
	o.Display = out.display
	return o, nil
}

var (
	_ llm.InvokableTool      = fileTool{}
	_ toolbase.SettledRunner = fileTool{}
)
