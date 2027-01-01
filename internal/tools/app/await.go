package app

import (
	"context"
	"errors"
	"fmt"

	envapp "github.com/mochyai/mochy/internal/environment/app"
	envdomain "github.com/mochyai/mochy/internal/environment/domain"
	"github.com/mochyai/mochy/internal/execenv"
	execdomain "github.com/mochyai/mochy/internal/execution/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/llm"
	"github.com/mochyai/mochy/internal/msg"
	"github.com/mochyai/mochy/internal/msg/wire"
	"github.com/mochyai/mochy/internal/tool"
	"github.com/mochyai/mochy/internal/toolrt"
	"github.com/mochyai/mochy/internal/tools/app/toolbase"
	"github.com/mochyai/mochy/internal/tools/domain"
)

// AwaitCall is the base toolrt.AwaitFunc. It works from the Handle alone:
// it reopens the World the handle names and awaits the same process, so the
// same handle gives the same result in any process; a Local handle's call
// runs in this process's memory (awaitLocal). A gone world is a final
// error result; an offline one is returned for work to back off. A ctx ended
// by execdomain.ErrStopped kills the process; any other end only detaches.
func (c *Catalog) AwaitCall(ctx context.Context, sc toolrt.AwaitScope, d tool.Deferred, emit toolrt.Emitter) (toolrt.Outcome, error) {
	if d.Kind != tool.DeferBackground {
		return toolrt.Outcome{}, toolrt.ErrNotAwaitable
	}
	h, err := domain.DecodeHandle(d.Handle)
	if err != nil {
		return toolbase.ErrorOutcome(err), nil
	}
	if h.Local {
		return c.awaitLocal(ctx, sc, emit)
	}
	t, ok := c.tools[tool.ToolName(h.Tool)].(toolrt.Resumable)
	if !ok {
		return toolbase.ErrorOutcome(fmt.Errorf("%w: %q is not resumable", domain.ErrBadHandle, h.Tool)), nil
	}
	ref, key := execenv.Ref{Provider: h.Provider, Handle: h.RefHandle}, execenv.StartKey(h.StartKey)
	if toolbase.Stopped(ctx) {
		// A stop that came before this attempt must still reach the process.
		return c.stopUnopened(ctx, t, sc, d, emit, h, ref, key, h.Args)
	}
	w, err := c.openAwaitWorld(ctx, sc.Owner, h, ref, false)
	if err != nil && toolbase.Stopped(ctx) {
		return c.stopUnopened(ctx, t, sc, d, emit, h, ref, key, h.Args) // a stop during the open
	}
	if err != nil {
		return toolbase.Settle(ctx, err)
	}
	full := toolrt.Scope{
		Owner: sc.Owner, Run: sc.Run, RunExec: sc.RunExec, Exec: sc.Exec, Pos: d.Pos,
		Branch: h.Branch, World: w, Emit: emit, Hint: sc.Hint,
	}
	o, err := t.Await(ctx, full, key, h.Args)
	switch {
	case err == nil && t.Traits().NoSpill:
		return releasing(w, key)(o, nil)
	case err == nil:
		return releasing(w, key)(shape(ctx, tool.ToolName(h.Tool), c.images, sc.Owner, sc.Exec, o), nil)
	case toolbase.Stopped(ctx):
		return releasing(w, key)(stopBackground(ctx, t, full, key, h.Args))
	}
	return toolbase.Settle(ctx, err)
}

func (c *Catalog) openAwaitWorld(ctx context.Context, owner kernel.OwnerID, h domain.AwaitHandle, ref execenv.Ref, noWake bool) (execenv.World, error) {
	if c.resolve != nil && h.Branch != "" {
		return c.resolve.OpenTarget(ctx, h.Branch, envapp.CallTarget{
			Ref:      ref,
			Machine:  kernel.MachineID(h.Machine),
			WorldKey: execenv.WorldKey(h.WorldKey),
			WorldID:  h.WorldID,
			NoWake:   noWake,
		})
	}
	if c.resolve != nil {
		if noWake {
			return c.resolve.OpenForStop(ctx, ref)
		}
		return c.resolve.OpenForOwner(ctx, owner, ref)
	}
	return c.worlds.Open(ctx, ref)
}

// stopUnopened kills the process of a call stopped before its world was
// opened: it opens the world on a live, bounded ctx and kills there. A
// world that cannot be reached keeps the release for when it can (a
// machine that is offline or a sleeping sandbox): the stop then ends the
// call, as it would had it reached the process.
func (c *Catalog) stopUnopened(ctx context.Context, t toolrt.Resumable, sc toolrt.AwaitScope, d tool.Deferred,
	emit toolrt.Emitter, h domain.AwaitHandle, ref execenv.Ref, key execenv.StartKey, args string) (toolrt.Outcome, error) {
	octx, cancel := context.WithTimeout(context.WithoutCancel(ctx), stopGrace)
	defer cancel()
	w, err := c.openAwaitWorld(octx, sc.Owner, h, ref, true)
	// Unreachable within the bound (offline, sleeping, or reconnecting) is the same.
	unreachable := errors.Is(err, execenv.ErrUnavailable) || errors.Is(err, envdomain.ErrWorldSleeping) || err != nil && octx.Err() != nil
	if c.deferrer != nil && unreachable {
		dctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), stopGrace)
		defer cancel()
		if derr := c.deferrer.DeferRelease(dctx, ref, key); derr != nil {
			return toolbase.Settle(ctx, errors.Join(err, derr))
		}
		return deferredStop(), nil
	}
	if err != nil {
		return toolbase.Settle(ctx, err)
	}
	full := toolrt.Scope{
		Owner: sc.Owner, Run: sc.Run, RunExec: sc.RunExec, Exec: sc.Exec, Pos: d.Pos,
		World: w, Emit: emit, Hint: sc.Hint,
	}
	return releasing(w, key)(stopBackground(ctx, t, full, key, args))
}

// deferredStop is how a stopped call ends when its world could not be
// reached: the release is kept, nothing more of its output is known. The
// text is the old one word for word: Payload's empty output, a newline and
// the stop's error, its timeout joined with the hub's offline error
// (9fe5a2d biz/call_execution.go, tools/exec_command.go stopSession).
func deferredStop() toolrt.Outcome {
	return toolrt.Outcome{Result: toolbase.TextResult("\ncould not confirm the process stopped\nuser machine is offline"), IsError: true}
}

// AwaitPayload is the work payload of one tools.await item.
type AwaitPayload struct {
	Scope       toolrt.AwaitScope `json:"scope"`
	Deferred    tool.Deferred     `json:"deferred"`
	Tree        kernel.TreeID     `json:"tree,omitempty"`
	TraceParent string            `json:"traceparent,omitempty"`
}

// AwaitBackground continues one background call under the tools.await
// item's lease and says how it ended; run's tools.await job commits that.
type AwaitBackground struct {
	streams ExecStreams
	await   toolrt.AwaitFunc
	stops   ExecStops
}

// NewAwaitBackground continues background calls with await; a stop reaches
// them through stops.
func NewAwaitBackground(streams ExecStreams, await toolrt.AwaitFunc, stops ExecStops) *AwaitBackground {
	return &AwaitBackground{streams: streams, await: await, stops: stops}
}

// Completion is how a background call ended: its result text, any stored
// file attachments (such as a spilled large result), and the outcome its
// result maps to, cancelled when a stop reached it. Release, when set, is
// the result's Outcome.Release, for after its commit.
type Completion struct {
	Text    string
	Files   []wire.File
	Outcome execdomain.Outcome
	Release func(ctx context.Context)
}

var errNoResult = errors.New("tools: await gave no result")

// ErrYielded: the process began draining while the call ran. Await
// detached from the call without killing it, so the item runs again in the
// next process and awaits the same handle.
var ErrYielded = errors.New("tools: await yielded to another process")

// Await opens a new stream generation and awaits the call. ok is false
// when the call already ended (a redo after the commit, or the rerun a
// stop woke): nothing is left to commit. When yield closes first, Await
// detaches and returns ErrYielded; a result that arrived anyway is still
// returned. A stop reaches the call through execution's StopWatch, watched
// before the exec row is read, so the process is killed whether the stop
// came before the attempt or during it. A call a stop reached ends
// cancelled whatever its result says: the stop's record, when the end reads
// one, only says why, and a stop whose record was redone or never written
// still stopped it.
//
// hint, when set, reports that the call's command may be waiting for
// input (Scope.Hint).
func (b *AwaitBackground) Await(ctx context.Context, p AwaitPayload, lease kernel.LeaseRef, yield <-chan struct{},
	hint func(tail string)) (c Completion, ok bool, err error) {
	p.Scope.Hint = hint
	l := lease
	p.Scope.Lease = &l
	// The reads run on ctx: the watched one is already cancelled when the
	// stop came before this attempt, and the stop must still reach the call.
	wctx, release := b.stops.Watch(ctx, p.Scope.Exec, p.Scope.Owner)
	defer release()
	cause, err := b.stops.Stopping(ctx, p.Scope.Exec)
	if err != nil {
		return Completion{}, false, err
	}
	emit, err := b.streams.OpenAttempt(ctx, p.Scope.Exec, lease)
	if errors.Is(err, execdomain.ErrAlreadyEnded) {
		return Completion{}, false, nil
	}
	if err != nil {
		return Completion{}, false, err
	}
	actx, cancel := context.WithCancelCause(wctx)
	defer cancel(nil)
	if cause != nil {
		cancel(cause)
	}
	// ErrYielded is not execdomain.ErrStopped, so the world process is
	// detached, not killed.
	stop := kernel.CancelOnClose(actx, cancel, yield, ErrYielded)
	defer stop()
	o, err := b.await(actx, p.Scope, p.Deferred, emit)
	if err != nil {
		if errors.Is(context.Cause(actx), ErrYielded) {
			return Completion{}, false, ErrYielded
		}
		return Completion{}, false, err
	}
	if o.Deferred != nil || o.Result == nil {
		return Completion{}, false, errNoResult
	}
	c = Completion{Text: toolbase.ResultText(o.Result), Files: resultFiles(o.Result), Outcome: CallOutcome(o), Release: o.Release}
	if toolbase.Stopped(actx) {
		c.Outcome = execdomain.Outcome{Status: execdomain.Cancelled}
	}
	return c, true, nil
}

func resultFiles(r *llm.ToolResult) []wire.File {
	if r == nil {
		return nil
	}
	var out []wire.File
	for _, p := range r.Parts {
		if p.Type != llm.ToolPartTypeFile || p.File == nil {
			continue
		}
		f, ok := msg.ToolFileMeta(p)
		if !ok {
			continue
		}
		out = append(out, f)
	}
	return out
}

// ReleaseCancelled releases the background call whose await item a stop
// cancelled before any attempt ran it: an in-process call still held here is
// aborted at once, and a world process has its release kept by its provider
// once the world is reachable. A provider that keeps no release or a payload
// without a valid handle does nothing.
func (c *Catalog) ReleaseCancelled(ctx context.Context, payload []byte) error {
	p, err := DecodeAwait(payload)
	if err != nil {
		return err
	}
	h, err := domain.DecodeHandle(p.Deferred.Handle)
	if err != nil {
		return nil
	}
	if h.Local {
		c.AbortDetached(p.Scope.Exec)
		return nil
	}
	if c.deferrer == nil {
		return nil
	}
	err = c.deferrer.DeferRelease(ctx, execenv.Ref{Provider: h.Provider, Handle: h.RefHandle}, execenv.StartKey(h.StartKey))
	if errors.Is(err, execenv.ErrUnsupported) || errors.Is(err, execenv.ErrNotFound) {
		return nil
	}
	return err
}
