package app

import (
	"context"
	"errors"
	"fmt"

	einotool "github.com/cloudwego/eino/components/tool"

	"github.com/mochyai/mochy/internal/execenv"
	"github.com/mochyai/mochy/internal/tool"
	"github.com/mochyai/mochy/internal/toolrt"
	"github.com/mochyai/mochy/internal/tools/domain"
)

var errNotInvokable = errors.New("tools: tool has no way to run")

// hasWorld reports whether w is present and advertises at least one capability
// (FS or Process). A world that supports only one half lets the tool call pass
// this gate and returns execenv.ErrUnsupported if the missing half is invoked.
func hasWorld(w execenv.World) bool {
	if w == nil {
		return false
	}
	k := w.Capabilities()
	return k.FS || k.Process
}

// Execute is the base toolrt.Exec. It enforces two gates:
//  1. Selection & allowlist admission against c.reg, inv.Selection, AllowTool,
//     and JSON object arguments.
//  2. Runtime world availability when the tool declares Needs.World.
//
// It then runs the tool by shape and fits the result for the model. A
// yieldable call that runs in this process may go to the background (detach).
func (c *Catalog) Execute(ctx context.Context, inv toolrt.Invocation) (toolrt.Outcome, error) {
	if err := context.Cause(ctx); err != nil {
		return toolrt.Outcome{}, err
	}
	inv.Args = domain.CallArgs(inv.Args)
	set := domain.Select(c.reg, inv.Selection)
	if e, ok := set.Lookup(inv.Name); !ok || !c.allowed(inv.Owner, e.Name) {
		return errorOutcome(fmt.Errorf("%w: %q", domain.ErrToolNotInSet, inv.Name)), nil
	}
	e, err := domain.Admit(set, inv.Name, inv.Args)
	if err != nil {
		return callError(e.Traits, err), nil
	}
	if e.Traits.Needs.World && !hasWorld(inv.World) {
		return errorOutcome(domain.ErrNeedsWorld), nil
	}
	t := c.tools[e.Name]
	run := func(ctx context.Context, inv toolrt.Invocation) (toolrt.Outcome, error) {
		o, err := c.run(ctx, t, e.Traits, inv)
		if err != nil {
			return o, err
		}
		if !e.Traits.NoSpill {
			o = shape(ctx, e.Name, c.images, inv.Owner, inv.Exec, o)
		}
		return noteCreated(e.Name, inv.World, o), nil
	}
	var o toolrt.Outcome
	if detachable(t, e.Traits, inv) {
		pinWorld := e.Traits.Needs.World || domain.CallNeedsWorld(inv.Name, inv.Args)
		if pinWorld && e.Traits.Group == domain.GroupFS && !domain.FSPermissions(inv.Selection, true).AllowNativeFS {
			pinWorld = false
		}
		o, err = c.detach(ctx, inv, pinWorld, run)
	} else {
		o, err = run(ctx, inv)
	}
	// Foreground calls turn an unreachable world into an error result so the
	// run continues; background AwaitCall keeps ErrWorldOffline for work to
	// reschedule.
	if err != nil && ctx.Err() == nil && errors.Is(err, domain.ErrWorldOffline) {
		return errorOutcome(err), nil
	}
	return o, err
}

func (c *Catalog) run(ctx context.Context, t toolrt.Tool, tr tool.Traits, inv toolrt.Invocation) (toolrt.Outcome, error) {
	switch t := t.(type) {
	case toolrt.Intent:
		return intent(ctx, t, inv)
	case toolrt.Resumable:
		return c.resume(ctx, t, tr, inv)
	case fileTool:
		return t.execute(ctx, inv.Scope, inv.Args)
	case envTool:
		return t.execute(ctx, inv.Scope, inv.Args)
	case webTool:
		return t.execute(ctx, inv.Scope, inv.Args)
	case toolrt.OutcomeRunner:
		o, err := t.Run(ctx, inv.Scope, inv.Args)
		if err != nil {
			return o, err
		}
		if err := context.Cause(ctx); err != nil && !stopped(ctx) {
			return toolrt.Outcome{}, err
		}
		return o, nil
	case einotool.InvokableTool:
		out, err := t.InvokableRun(ctx, inv.Args, toolrt.WithScope(inv.Scope))
		if err != nil {
			return settle(ctx, err)
		}
		if err := context.Cause(ctx); err != nil && !stopped(ctx) {
			return toolrt.Outcome{}, err
		}
		return textOutcome(out), nil
	}
	return errorOutcome(errNotInvokable), nil
}

func callError(tr tool.Traits, err error) toolrt.Outcome {
	o := errorOutcome(err)
	if tr.Defers == tool.DeferSessionMessage {
		o.Result.Parts[0].Text = toolrt.MessageFailure(err)
	}
	return o
}

// intent only encodes; it accepts nothing but a question or a delegation.
func intent(ctx context.Context, t toolrt.Intent, inv toolrt.Invocation) (toolrt.Outcome, error) {
	d, err := t.Intent(ctx, inv.Scope, inv.Args)
	if err != nil {
		if ctx.Err() == nil && t.Traits().Defers == tool.DeferSessionMessage {
			return callError(t.Traits(), err), nil
		}
		return settle(ctx, err)
	}
	if d.Kind != tool.DeferQuestion && d.Kind != tool.DeferDelegation && d.Kind != tool.DeferSessionMessage {
		return errorOutcome(fmt.Errorf("tools: intent returned a %q deferral", d.Kind)), nil
	}
	return toolrt.Outcome{Deferred: &d}, nil
}
