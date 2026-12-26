package app

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	envapp "github.com/mochyai/mochy/internal/environment/app"
	"github.com/mochyai/mochy/internal/execenv"
	"github.com/mochyai/mochy/internal/tool"
	"github.com/mochyai/mochy/internal/toolrt"
	"github.com/mochyai/mochy/internal/tools/app/toolbase"
	"github.com/mochyai/mochy/internal/tools/domain"
)

// errForegroundLimit ends the wait of a call that cannot go to the background
// once it has run for foregroundLimit; its process is killed.
var errForegroundLimit = errors.New("tools: foreground limit reached")

// yielded is the toolbase.ErrYield cause that says how the call went, which its
// receipt names.
type yielded struct{ how domain.BgEntry }

func (yielded) Error() string        { return toolbase.ErrYield.Error() }
func (yielded) Is(target error) bool { return target == toolbase.ErrYield }

// entryOf is how the call whose wait ended with cause went to the
// background.
func entryOf(cause error) domain.BgEntry {
	var y yielded
	if errors.As(cause, &y) {
		return y.how
	}
	return domain.Moved
}

// foregroundLimit caps a command that cannot move to the background.
const foregroundLimit = domain.ForegroundLimit

// Yielder is a Resumable tool whose call says how long it waits before it
// goes to the background (exec_command's yield_time_ms).
type Yielder interface {
	YieldAfter(args string) time.Duration
}

// stopGrace bounds the partial-output read after a stopped call is killed.
const stopGrace = execenv.SealGrace + 3*time.Second

func (c *Catalog) resume(ctx context.Context, t toolrt.Resumable, tr tool.Traits, inv toolrt.Invocation) (toolrt.Outcome, error) {
	if inv.World == nil {
		return toolbase.ErrorOutcome(domain.ErrNeedsWorld), nil
	}
	key, err := t.Start(ctx, inv.Scope, inv.Args)
	if err != nil && key != "" && ctx.Err() == nil && errors.Is(err, execenv.ErrUnavailable) && !errors.Is(err, execenv.ErrOffline) {
		var key2 execenv.StartKey
		key2, err = t.Start(ctx, inv.Scope, inv.Args)
		if key2 != "" {
			key = key2
		}
		if err != nil && ctx.Err() == nil && errors.Is(err, execenv.ErrUnavailable) && inv.World.Ref() != (execenv.Ref{}) {
			return abandonUnconfirmedStart(ctx, t, inv, key, err), nil
		}
	}
	if err != nil {
		// A start cut off by a stop may still have reached the process's
		// host: the stop leaves no redispatch to find it, so its key is
		// killed here. The host fences a key it never started.
		if key != "" && toolbase.Stopped(ctx) {
			return releasing(inv.World, key)(stop(ctx, t, inv.Scope, key, inv.Args))
		}
		return toolbase.Settle(ctx, err)
	}
	actx, cancel := c.yieldCtx(ctx, t, tr, inv)
	defer cancel(nil)
	o, err := t.Await(actx, inv.Scope, key, inv.Args)
	yield := errors.Is(context.Cause(actx), toolbase.ErrYield)
	switch {
	case o.Running && yield:
		return c.background(ctx, t, inv, key, entryOf(context.Cause(actx)), o)
	case err == nil:
		return releasing(inv.World, key)(o, nil)
	case errors.Is(context.Cause(actx), errForegroundLimit):
		return releasing(inv.World, key)(kill(ctx, t, inv.Scope, key, inv.Args, func(out string) string {
			return fmt.Sprintf("Killed after running for %g minutes.\n%s", foregroundLimit.Minutes(), out)
		}))
	case toolbase.Stopped(ctx):
		return releasing(inv.World, key)(stop(ctx, t, inv.Scope, key, inv.Args))
	case yield:
		return c.background(ctx, t, inv, key, entryOf(context.Cause(actx)), toolrt.Outcome{})
	}
	return toolbase.Settle(actx, err)
}

func abandonUnconfirmedStart(ctx context.Context, t toolrt.Resumable, inv toolrt.Invocation, key execenv.StartKey, err error) toolrt.Outcome {
	dctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), stopGrace)
	defer cancel()
	stopErr := t.Stop(dctx, inv.Scope, key)
	var msg string
	switch {
	case stopErr == nil:
		msg = "the environment did not respond in time to start the command; the command was cancelled, but its side effects are uncertain — check before retrying"
	case errors.Is(stopErr, execenv.ErrDeferred):
		msg = "the environment did not respond in time to start the command; if it started, it will be terminated when the environment reconnects — check its effects before retrying"
	default:
		slog.WarnContext(ctx, "tools: cancel unconfirmed start failed", "tool", inv.Name, "exec", inv.Exec, "key", key, "err", stopErr)
		msg = "the environment did not respond in time to start the command and cancellation could not be confirmed; its state is unknown — check before retrying"
	}
	o := toolbase.ErrorOutcome(toolbase.NewAgentError(msg, err))
	if stopErr == nil {
		o.Release = func(ctx context.Context) { toolbase.Release(ctx, inv.World.Process(), key) }
	}
	return o
}

// yieldCtx derives the attempt's wait. It ends with errYield once YieldDue
// holds: after YieldAfter (the call's own for a Yielder, else the
// catalog's default when a call that can yield sets none) on the catalog's
// clock, or when YieldNow fires; or when the process begins to drain. A
// call that sets no YieldAfter and has no YieldNow also ends with
// errForegroundLimit, as one that can never yield does.
func (c *Catalog) yieldCtx(ctx context.Context, t toolrt.Resumable, tr tool.Traits, inv toolrt.Invocation) (context.Context, context.CancelCauseFunc) {
	actx, cancel := context.WithCancelCause(ctx)
	if inv.YieldAfter <= 0 && inv.YieldNow != nil {
		inv.YieldAfter = c.yield
		if y, ok := t.(Yielder); ok {
			inv.YieldAfter = y.YieldAfter(inv.Args)
		}
	}
	if tr.Yieldable != tool.Yes || inv.YieldAfter <= 0 && inv.YieldNow == nil {
		c.limit(actx, cancel)
		if tr.Yieldable != tool.Yes || inv.Drain == nil {
			return actx, cancel
		}
	}
	// start precedes the timer so elapsed is never short of YieldAfter when it fires.
	start := c.clock.Now()
	var timer <-chan time.Time
	stopTimer := func() bool { return false }
	if inv.YieldAfter > 0 {
		tm := c.clock.NewTimer(inv.YieldAfter)
		timer, stopTimer = tm.C(), tm.Stop
	}
	go func() {
		defer stopTimer()
		for {
			select {
			case <-actx.Done():
				return
			case <-inv.YieldNow:
				cancel(yielded{domain.Moved})
				return
			case <-inv.Drain:
				cancel(yielded{domain.Moved})
				return
			case <-timer:
				if domain.YieldDue(tr, c.clock.Now().Sub(start), inv.YieldAfter, false) {
					cancel(yielded{autoEntry(inv.YieldAfter)})
					return
				}
				timer = nil
			}
		}
	}()
	return actx, cancel
}

// autoEntry is the receipt of a call that waited after: the automatic one
// says it ran over AutoBackgroundAfter, which a shorter wait has not.
func autoEntry(after time.Duration) domain.BgEntry {
	if after >= domain.AutoBackgroundAfter {
		return domain.AutoMoved
	}
	return domain.Moved
}

// limit ends actx with errForegroundLimit after foregroundLimit on the
// catalog's clock.
func (c *Catalog) limit(actx context.Context, cancel context.CancelCauseFunc) {
	tm := c.clock.NewTimer(foregroundLimit)
	go func() {
		defer tm.Stop()
		select {
		case <-actx.Done():
		case <-tm.C():
			cancel(errForegroundLimit)
		}
	}()
}

// background hands the running process to a background Deferred; o is
// the tool's own result for it, which becomes the receipt (and keeps the
// read it made), or the default receipt when the tool gave none. The
// handle keeps the call's arguments. A world that cannot be reopened
// cannot carry one, so the call is stopped instead.
func (c *Catalog) background(ctx context.Context, t toolrt.Resumable, inv toolrt.Invocation, key execenv.StartKey,
	how domain.BgEntry, o toolrt.Outcome) (toolrt.Outcome, error) {
	ref := inv.World.Ref()
	if ref == (execenv.Ref{}) {
		_ = t.Stop(context.WithoutCancel(ctx), inv.Scope, key) // best-effort stop; world cannot be reopened
		return toolbase.ErrorOutcome(errors.New("tools: this environment cannot be reopened, so the call cannot go to the background")), nil
	}
	h := domain.AwaitHandle{
		Tool:      inv.Name,
		Provider:  ref.Provider,
		RefHandle: ref.Handle,
		StartKey:  string(key),
		Branch:    inv.Branch,
		Args:      inv.Args,
	}
	if ct, err := envapp.ResolveCallTarget(ctx, inv.World); err == nil {
		h.WorldID = ct.WorldID
		h.Machine = string(ct.Machine)
		h.WorldKey = string(ct.WorldKey)
	}
	d, receipt := domain.BackgroundDeferred(inv.Exec, inv.Pos, h, how)
	if o.Result != nil {
		receipt = toolbase.ResultText(o.Result)
	}
	return toolrt.Outcome{Result: toolbase.TextResult(receipt), Display: o.Display, Deferred: &d, Read: o.Read}, nil
}

// releasing gives a final result of the process key in w its Release
// (Outcome.Release): the old release of a command after its terminal
// result committed (9fe5a2d service/local_executions.go endExecution). A
// result the process did not give (the call failed first) has none.
func releasing(w execenv.World, key execenv.StartKey) func(toolrt.Outcome, error) (toolrt.Outcome, error) {
	return func(o toolrt.Outcome, err error) (toolrt.Outcome, error) {
		if err == nil && o.Deferred == nil && o.Result != nil {
			o.Release = func(ctx context.Context) { toolbase.Release(ctx, w.Process(), key) }
		}
		return o, err
	}
}

// stop kills a stopped call's process and returns its output so far as an
// error result.
func stop(ctx context.Context, t toolrt.Resumable, sc toolrt.Scope, key execenv.StartKey, args string) (toolrt.Outcome, error) {
	return kill(ctx, t, sc, key, args, func(out string) string {
		if out == "" {
			return "Stopped by the user."
		}
		return "Stopped by the user. Output so far:\n" + out
	})
}

// stopBackground kills a stopped background call's process and returns
// how it ended in the tool's own words: the result a model's stop shows.
func stopBackground(ctx context.Context, t toolrt.Resumable, sc toolrt.Scope, key execenv.StartKey, args string) (toolrt.Outcome, error) {
	return kill(ctx, t, sc, key, args, nil)
}

// kill stops the process of key and returns say(its output) as an error
// result, or the tool's own result when say is nil; the output is empty
// when it cannot be read.
func kill(ctx context.Context, t toolrt.Resumable, sc toolrt.Scope, key execenv.StartKey, args string, say func(out string) string) (toolrt.Outcome, error) {
	dctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), stopGrace)
	defer cancel()
	if err := t.Stop(dctx, sc, key); errors.Is(err, execenv.ErrDeferred) {
		return deferredStop(), nil
	} else if err != nil {
		return toolbase.Settle(dctx, err)
	}
	o, err := t.Await(dctx, sc, key, args)
	if say == nil {
		if err != nil {
			return toolbase.Settle(dctx, err)
		}
		o.IsError = true
		return o, nil
	}
	out := ""
	if err == nil {
		out = toolbase.ResultText(o.Result)
	}
	return toolrt.Outcome{Result: toolbase.TextResult(say(out)), IsError: true}, nil
}
