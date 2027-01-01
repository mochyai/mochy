package worker

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/mochyai/mochy/internal/kernel"
	machinedomain "github.com/mochyai/mochy/internal/machine/domain"
	"github.com/mochyai/mochy/internal/obs"
	"github.com/mochyai/mochy/internal/store"
	toolsapp "github.com/mochyai/mochy/internal/tools/app"
	toolsdomain "github.com/mochyai/mochy/internal/tools/domain"
	workapp "github.com/mochyai/mochy/internal/work/app"
	workdomain "github.com/mochyai/mochy/internal/work/domain"
)

// Awaits is what the tools.await handler and its Terminal hook call;
// *app.Awaits has it. A nil error from Run means the call's end, its
// notice and its delivery claim are committed.
type Awaits interface {
	Run(ctx context.Context, p toolsapp.AwaitPayload, lease kernel.LeaseRef, yield <-chan struct{}) error
	GivenUpIn(ctx context.Context, tx store.Tx, item workdomain.ItemID) error
}

// AwaitGivenUpTerminal is the tools.await Terminal hook: in the Tx where
// work gives an item up, after execution's attempt-end hook ended its
// call, it delivers the call's notice (Awaits.GivenUpIn).
func AwaitGivenUpTerminal(g Awaits, release func(ctx context.Context, payload []byte) error) func(ctx context.Context, tx store.Tx, it workdomain.Item, ev workdomain.ItemTerminated, lease kernel.LeaseRef) error {
	return func(ctx context.Context, tx store.Tx, it workdomain.Item, ev workdomain.ItemTerminated, _ kernel.LeaseRef) error {
		if ev.State == workdomain.Cancelled && release != nil {
			// A stop voided the item before an attempt ran it: nothing killed
			// the call's process. Release it asynchronously once the commit is
			// in so tx.OnCommit never blocks up to releaseTimeout on I/O.
			payload := it.Payload()
			itemID := it.ID()
			bg := context.WithoutCancel(ctx)
			tx.OnCommit(func() {
				go func() {
					rctx, cancel := context.WithTimeout(bg, releaseTimeout)
					defer cancel()
					defer func() {
						if r := recover(); r != nil {
							slog.ErrorContext(rctx, "run: panic releasing stopped background call's process", "item", itemID, "panic", r)
						}
					}()
					if err := release(rctx, payload); err != nil {
						slog.WarnContext(rctx, "run: release a stopped background call's process", "item", itemID, "err", err)
					}
				}()
			})
		}
		return g.GivenUpIn(ctx, tx, it.ID())
	}
}

// releaseTimeout bounds keeping a stopped call's release.
const releaseTimeout = 10 * time.Second

// awaitSpec is the old agentRunPolicy: no overall timeout and three lease
// expiries, fenced on the call's execution.
var awaitSpec = workdomain.KindSpec{MaxAttempts: 3,
	Backoff:  workdomain.BackoffPolicy{Base: time.Second, Cap: 10 * time.Second},
	FenceKey: func(_ workdomain.ItemID, p []byte) string { return toolsapp.AwaitFenceKey(p) }}

// awaitLocalSpec is tools.await_local's: no retry. Its call runs in the
// memory of the process that claimed it, so a lost holder lost the call:
// the first takeover gives the item up, and the call ends with the old
// interrupted notice (AwaitGivenUpTerminal), as the old lease expiry did
// (InterruptedExecutionNotice).
var awaitLocalSpec = workdomain.KindSpec{MaxAttempts: 0,
	Backoff:  awaitSpec.Backoff,
	FenceKey: awaitSpec.FenceKey}

// AwaitHandler runs one tools.await item: it decodes the payload and
// continues the call with a, passing the attempt's yield signal on.
func AwaitHandler(a Awaits) func(ctx context.Context, payload []byte, lease kernel.LeaseRef, yield <-chan struct{}) error {
	return func(ctx context.Context, payload []byte, lease kernel.LeaseRef, yield <-chan struct{}) error {
		p, err := toolsapp.DecodeAwait(payload)
		if err != nil {
			return err
		}
		ctx = obs.WithRun(obs.WithTree(obs.WithOwner(ctx, string(p.Scope.Owner)), string(p.Tree)), string(p.Scope.Run))
		return a.Run(ctx, p, lease, yield)
	}
}

// awaitKind is the tools.await registration on a; clock dates the rerun of
// a call whose world is offline.
func awaitKind(a Awaits, clock kernel.Clock) workapp.KindReg {
	return awaitReg(toolsapp.KindAwait, awaitSpec, a, clock, false)
}

// awaitLocalKind is the tools.await_local registration on a. A drain does
// not yield its attempt: the call cannot move to another process, so it
// may finish within the drain's grace, and past it ends as a crash does.
func awaitLocalKind(a Awaits, clock kernel.Clock) workapp.KindReg {
	return awaitReg(toolsapp.KindAwaitLocal, awaitLocalSpec, a, clock, true)
}

// awaitReg registers name continuing calls with a; pinned attempts ignore
// the drain's yield. Both tools.await and tools.await_local stay unbounded
// (only capped by workapp.Unbounded against runaway): each attempt holds a
// lightweight waiting goroutine for the lifetime of a background process, so a
// small cap would starve completed remote commands behind long-running ones
// and cause local handoffs (ClaimLocal.In) to roll back RecordResults with
// ErrYield on ErrNoLocalSlot.
func awaitReg(name string, spec workdomain.KindSpec, a Awaits, clock kernel.Clock, pinned bool) workapp.KindReg {
	await := AwaitHandler(a)
	return workapp.KindReg{Name: workdomain.KindName(name), Spec: spec, MaxConcurrent: workapp.Unbounded,
		TraceParent: toolsapp.AwaitTraceParent,
		Handler: workapp.HandlerFunc(func(ctx context.Context, in workapp.AttemptInput) workdomain.Outcome {
			yield := in.Yield
			if pinned {
				yield = nil
			}
			// A stop (execdomain.ErrStopped) kills the running process; any other
			// end detaches.
			err := await(ctx, in.Payload, in.Lease, yield)
			switch {
			case err == nil:
				return workdomain.Outcome{Kind: workdomain.OutcomeSucceeded}
			case errors.Is(err, toolsapp.ErrYielded):
				return workdomain.Outcome{Kind: workdomain.OutcomeYielded}
			case errors.Is(err, toolsdomain.ErrWorldOffline):
				// A machine may stay offline long: the rerun does not
				// spend the retry budget.
				next := clock.Now().Add(machinedomain.OfflineRetry)
				return workdomain.Outcome{Kind: workdomain.OutcomeSucceeded, Next: &next}
			}
			// Every error is final: only a lease expiry spends a retry.
			return failLogged(ctx, in, err, func(error) bool { return true })
		})}
}
