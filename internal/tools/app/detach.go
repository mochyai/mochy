package app

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"runtime/debug"
	"sync"

	envapp "github.com/mochyai/mochy/internal/environment/app"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/tool"
	"github.com/mochyai/mochy/internal/toolrt"
	"github.com/mochyai/mochy/internal/tools/app/toolbase"
	"github.com/mochyai/mochy/internal/tools/domain"
)

// KindAwaitLocal is the work kind that continues one background call
// running in the memory of the process that moved it. Its item is claimed
// in the Tx that moves the call (work/app.ClaimLocal.In), so only that
// process awaits it; a takeover means that process died with the call.
const KindAwaitLocal = "tools.await_local"

// AwaitKind is the work kind that continues background Deferred d.
func AwaitKind(d tool.Deferred) string {
	if h, err := domain.DecodeHandle(d.Handle); err == nil && h.Local {
		return KindAwaitLocal
	}
	return KindAwait
}

// errNotHere: a tools.await_local attempt found no call of its exec in
// this process. Its claim is taken where the call runs, so this is a
// broken invariant, not a race; the item fails and is given up.
var errNotHere = errors.New("tools: the background call does not run in this process")

// switchEmitter forwards a detachable call's progress and output to whichever
// stream currently owns the call: the foreground round's Emitter until the
// call moves to the background, nil while handed off between attempts, and
// the background attempt's Emitter while awaited.
type switchEmitter struct {
	mu  sync.Mutex
	cur toolrt.Emitter
}

func (s *switchEmitter) set(e toolrt.Emitter) {
	s.mu.Lock()
	s.cur = e
	s.mu.Unlock()
}

func (s *switchEmitter) Progress(exec kernel.ExecID, p tool.Progress) error {
	s.mu.Lock()
	e := s.cur
	s.mu.Unlock()
	if e == nil {
		return nil
	}
	return e.Progress(exec, p)
}

func (s *switchEmitter) Output(exec kernel.ExecID, data []byte) error {
	s.mu.Lock()
	e := s.cur
	s.mu.Unlock()
	if e == nil {
		return nil
	}
	return e.Output(exec, data)
}

var _ toolrt.Emitter = (*switchEmitter)(nil)

// leaseCell holds a detachable call's current lease: the foreground round's
// lease until the call moves to the background, pending while handed off
// between attempts, and the background attempt's lease once awaited. Only
// its read-only kernel.LeaseSource view leaves detach.
type leaseCell struct {
	mu      sync.Mutex
	cur     kernel.LeaseRef
	pending chan struct{}
}

func (c *leaseCell) handoff() {
	c.mu.Lock()
	if c.pending == nil {
		c.pending = make(chan struct{})
	}
	c.mu.Unlock()
}

func (c *leaseCell) set(next kernel.LeaseRef) {
	c.mu.Lock()
	if next != (kernel.LeaseRef{}) {
		c.cur = next
	}
	if c.pending != nil {
		close(c.pending)
		c.pending = nil
	}
	c.mu.Unlock()
}

func (c *leaseCell) CurrentLease(ctx context.Context) (kernel.LeaseRef, error) {
	for {
		c.mu.Lock()
		ch := c.pending
		cur := c.cur
		c.mu.Unlock()
		if ch == nil {
			return cur, nil
		}
		select {
		case <-ch:
		case <-ctx.Done():
			return kernel.LeaseRef{}, context.Cause(ctx)
		}
	}
}

var _ kernel.LeaseSource = (*leaseCell)(nil)

// detached is one in-process call. done closes once o and err are set.
type detached struct {
	done   chan struct{}
	o      toolrt.Outcome
	err    error
	cancel context.CancelCauseFunc
	emit   *switchEmitter
	lease  *leaseCell
}

func (d *detached) setEmitter(e toolrt.Emitter) { d.emit.set(e) }

// localCalls are the in-process calls that went to the background and
// their awaiting attempt has not taken yet. A move whose handoff never
// commits or whose await item is cancelled before running is aborted through
// AbortDetached; a redispatch here also cancels any prior entry.
type localCalls struct {
	mu    sync.Mutex
	calls map[kernel.ExecID]*detached
}

func (l *localCalls) put(exec kernel.ExecID, d *detached) {
	l.mu.Lock()
	old := l.calls[exec]
	l.calls[exec] = d
	l.mu.Unlock()
	if old != nil {
		old.cancel(context.Canceled)
	}
}

func (l *localCalls) take(exec kernel.ExecID) *detached {
	l.mu.Lock()
	defer l.mu.Unlock()
	d := l.calls[exec]
	delete(l.calls, exec)
	return d
}

// AbortDetached cancels and waits for an in-process background call whose
// handoff never committed or whose await item was cancelled before running.
func (c *Catalog) AbortDetached(exec kernel.ExecID) {
	if d := c.local.take(exec); d != nil {
		d.cancel(context.Canceled)
		<-d.done
	}
}

// detachable reports whether a call of tr runs in this process and may go
// to the background: a yieldable tool that is not a World process, in a
// round that can move it (YieldNow is set while the call holds its exec).
func detachable(t toolrt.Tool, tr tool.Traits, inv toolrt.Invocation) bool {
	_, resumable := t.(toolrt.Resumable)
	return tr.Yieldable == tool.Yes && !resumable && inv.YieldNow != nil
}

// detach runs run, the whole in-process call, on its own ctx so it can
// outlive the round, and waits for it as the round's foreground call. On
// YieldNow, or once it has run for AutoBackgroundAfter (inv.YieldAfter
// when set), it leaves the call running and returns its background
// Deferred, keeping the call for its tools.await_local attempt (old
// biz/tool_detach.go WrapInvokableToolCall). The call never runs twice: a
// call that ends while it is moved hands its end to the attempt. The
// round's ctx ending first ends the call, as in the foreground. A tool
// that honours run_in_background, asked to, goes there at once.
func (c *Catalog) detach(ctx context.Context, inv toolrt.Invocation, needsWorld bool, run func(context.Context, toolrt.Invocation) (toolrt.Outcome, error)) (toolrt.Outcome, error) {
	if needsWorld && inv.World != nil {
		if err := envapp.PinWorld(ctx, inv.World); err != nil {
			if ctx.Err() != nil {
				return toolrt.Outcome{}, context.Cause(ctx)
			}
			return toolbase.Settle(ctx, err)
		}
	}
	bg := toolbase.StartsInBackground(tool.ToolName(inv.Name)) && domain.AsksBackground(inv.Args)
	sw := &switchEmitter{cur: inv.Emit}
	var lc *leaseCell
	if inv.Lease != nil {
		lc = &leaseCell{cur: *inv.Lease}
	}
	if bg {
		sw.set(nil)
		if lc != nil {
			lc.handoff()
		}
	}
	cctx, cancel := context.WithCancelCause(context.WithoutCancel(ctx))
	d := &detached{done: make(chan struct{}), cancel: cancel, emit: sw, lease: lc}
	callInv := inv
	callInv.Emit = sw
	if lc != nil {
		callInv.LeaseSource = lc
	}
	go func() {
		defer close(d.done)
		defer func() {
			if r := recover(); r != nil {
				slog.ErrorContext(cctx, "tool panic", "tool", inv.Name, "exec", inv.Exec, "panic", r, "stack", string(debug.Stack()))
				d.o, d.err = toolrt.ErrorOutcome(fmt.Errorf("tool %s panicked: %v", inv.Name, r)), nil
			}
		}()
		d.o, d.err = run(cctx, callInv)
	}()
	if bg {
		return c.moved(inv, d, domain.Started)
	}
	after := inv.YieldAfter
	if after <= 0 {
		after = domain.AutoBackgroundAfter
	}
	timer := c.clock.NewTimer(after)
	defer timer.Stop()
	select {
	case <-d.done:
		cancel(nil)
		return d.o, d.err
	case <-ctx.Done():
		cancel(context.Cause(ctx))
		<-d.done
		return d.o, d.err
	case <-inv.YieldNow:
		return c.moved(inv, d, domain.Moved)
	case <-timer.C():
		return c.moved(inv, d, autoEntry(after))
	}
}

// moved detaches the foreground emitter, pauses lease reads across the
// handoff, keeps d for its attempt and returns its receipt.
func (c *Catalog) moved(inv toolrt.Invocation, d *detached, how domain.BgEntry) (toolrt.Outcome, error) {
	d.setEmitter(nil)
	if d.lease != nil {
		d.lease.handoff()
	}
	c.local.put(inv.Exec, d)
	h := domain.AwaitHandle{Tool: inv.Name, Local: true}
	def, receipt := domain.BackgroundDeferred(inv.Exec, inv.Pos, h, how)
	return toolrt.Outcome{Result: toolbase.TextResult(receipt), Deferred: &def}, nil
}

// awaitLocal waits for the in-process call of sc.Exec. A stop
// (execdomain.ErrStopped) ends the call and returns how it ended; any other
// end of ctx (this process stopping) ends it too, and its result goes
// with the process: the next holder finds the item's holder lost.
func (c *Catalog) awaitLocal(ctx context.Context, sc toolrt.AwaitScope, emit toolrt.Emitter) (toolrt.Outcome, error) {
	d := c.local.take(sc.Exec)
	if d == nil {
		return toolrt.Outcome{}, errNotHere
	}
	d.setEmitter(emit)
	defer d.setEmitter(nil)
	if d.lease != nil {
		var next kernel.LeaseRef
		if sc.Lease != nil {
			next = *sc.Lease
		}
		d.lease.set(next)
	}
	select {
	case <-d.done:
	case <-ctx.Done():
		d.cancel(context.Cause(ctx))
		if !toolbase.Stopped(ctx) {
			return toolrt.Outcome{}, context.Cause(ctx)
		}
		<-d.done
	}
	if d.err != nil {
		return toolbase.ErrorOutcome(d.err), nil
	}
	return d.o, nil
}
