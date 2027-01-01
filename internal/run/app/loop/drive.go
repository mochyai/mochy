package loop

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"

	execdomain "github.com/mochyai/mochy/internal/execution/domain"
	"github.com/mochyai/mochy/internal/llm"
	modelapp "github.com/mochyai/mochy/internal/model/app"
	"github.com/mochyai/mochy/internal/msg/wire"
	"github.com/mochyai/mochy/internal/obs"
	domain "github.com/mochyai/mochy/internal/run/domain/loop"
	"github.com/mochyai/mochy/internal/runevent"
	"github.com/mochyai/mochy/internal/tool"
)

// Drive runs one attempt (D-int-65): read history once, open the stream,
// settle the calls an earlier gen left open, then run fresh agents over
// the committed history until the attempt parks, ends or is stopped. The
// ctx is cancelled with cause execdomain.ErrStopped or ErrYield, or with a cause of its
// own that Drive returns without writing.
func (d *Driver) Drive(ctx context.Context, in DriveInput) (res DriveResult, err error) {
	spanAttrs := []obs.Attr{
		obs.String("mochy.run.id", string(in.Spec.Run)),
		obs.String("mochy.branch.id", string(in.Spec.Branch)),
		obs.Bool("mochy.run.compact_only", in.Spec.CompactOnly),
	}
	if in.Spec.Owner != "" {
		spanAttrs = append(spanAttrs, obs.String("mochy.owner.id", string(in.Spec.Owner)))
	}
	if in.Spec.Tree != "" {
		spanAttrs = append(spanAttrs, obs.String("mochy.tree.id", string(in.Spec.Tree)))
	}
	ctx, span := d.tracer.Start(ctx, "run.drive", obs.SpanKindInternal, spanAttrs...)
	defer func() {
		span.SetAttrs(obs.String("mochy.run.result_kind", string(res.Kind)))
		if err == nil && res.Outcome.Kind == domain.OutcomeFailed {
			msg := string(res.Outcome.Failure)
			if msg == "" {
				msg = res.Outcome.Reason
			}
			span.Fail(msg)
		}
		span.End(err)
	}()
	a := d.newAttempt(in)
	defer a.endBatch()
	if err := a.load(ctx); err != nil {
		return DriveResult{}, err
	}
	if a.view.Committed > 0 {
		stopErr, err := d.w.PendingStop(ctx, a.spec.Owner, a.spec.Branch, a.spec.Run)
		if err != nil {
			return DriveResult{}, fmt.Errorf("pending route stop: %w", err)
		}
		if stopErr != nil {
			a.deferredFail = stopErr
		}
	}
	w := a.write()
	w.Ref = domain.AttemptRef{Run: in.Spec.Run, Lease: in.Spec.Lease}
	ref, err := d.w.OpenStream(ctx, w, a.view.Committed+1, Resume{After: a.lastRound, By: a.origin()})
	if errors.Is(err, ErrFenced) {
		return a.result(LeaseLost, domain.AttemptOutcome{}), nil
	}
	if errors.Is(err, ErrBranchDeleted) {
		return a.deleted(), nil
	}
	if err != nil {
		return DriveResult{}, fmt.Errorf("open stream: %w", err)
	}
	a.ref, a.head = ref.Ref, ref.Head
	if ref.Recovered != nil {
		if err := a.apply(ref.RecoveredAt, ref.RecoveredNo, *ref.Recovered, nil); err != nil {
			return DriveResult{}, err
		}
	}
	if err := a.announceAdmitted(ctx); err != nil {
		return DriveResult{}, err
	}
	if err := a.resolveRunScope(ctx); err != nil {
		return a.end(ctx, err)
	}
	if a.spec.Hidden {
		if !a.runScope.TrustedHidden || len(a.runScope.AllowedTools) == 0 || a.runScope.PathPolicy == nil {
			return a.finish(domain.AttemptOutcome{Kind: domain.OutcomeFailed, Failure: runevent.FailureUnavailable, Reason: "hidden run refused: untrusted or missing run scope policy"}), nil
		}
		if len(tool.ExpandGroups(a.spec.Config.Selection.Groups)) == 0 {
			return a.finish(domain.AttemptOutcome{Kind: domain.OutcomeFailed, Failure: runevent.FailureUnavailable, Reason: "hidden run refused: no active tool groups selected"}), nil
		}
	}
	_, a.activeTraits = a.selectTools()
	if in.Spec.Canceled {
		return a.stop(ctx)
	}
	if in.Spec.CompactOnly {
		if ctx.Err() != nil {
			return a.end(ctx, context.Cause(ctx))
		}
		if draining(a.in.Drain) {
			return a.end(ctx, ErrYield)
		}
		path := a.path(len(a.entries))
		if keep := domain.PrevCut(path, domain.SegmentAt(path, a.segment), len(path)); keep > 0 {
			if err := a.compact(ctx, keep); err != nil {
				return a.end(ctx, err)
			}
		}
		return a.finish(domain.AttemptOutcome{Kind: domain.OutcomeDone}), nil
	}
	if err := a.takeover(ctx); err != nil {
		return a.end(ctx, err)
	}
	if err := a.checkImageTakeover(ctx); err != nil {
		return a.end(ctx, err)
	}
	var sess *roundSession
	defer func() {
		sess = sess.close()
	}()
	for {
		s, plan, err := a.boundary(ctx)
		if err != nil {
			return a.end(ctx, err)
		}
		switch s.Kind {
		case domain.StepPark:
			sess = sess.close()
			return a.handOff(ctx, Parked, s.Outcome)
		case domain.StepFinish:
			sess = sess.close()
			return a.finish(s.Outcome), nil
		case domain.StepCompact:
			sess = sess.close()
			if err := a.compact(ctx, s.Keep); err != nil {
				return a.end(ctx, err)
			}
			continue
		}
		if sess != nil && sess.toolsHash != plan.ToolsHash {
			sess = sess.close()
		}
		if sess == nil {
			toolInfos, err := compiledToolInfos(plan.Tools)
			if err != nil {
				return a.end(ctx, fmt.Errorf("compile tools: %w", err))
			}
			b, err := a.d.p.Models.Bind(ctx, a.callSpec(PurposeRun))
			if err != nil {
				return a.end(ctx, fmt.Errorf("bind model: %w", err))
			}
			var cur llm.BaseChatModel = b.Model
			if len(toolInfos) > 0 {
				boundCur, werr := b.Model.WithTools(toolInfos)
				if werr != nil {
					if b.Release != nil {
						b.Release()
					}
					return a.end(ctx, fmt.Errorf("bind tools: %w", werr))
				}
				cur = boundCur
			}
			sess = &roundSession{bound: b, cur: cur, toolsHash: plan.ToolsHash}
		}
		rebind, err := a.runRound(ctx, sess, plan)
		if rebind {
			sess = sess.close()
		}
		if err != nil {
			if a.overflowed(err) {
				sess = sess.close()
				continue
			}
			return a.end(ctx, err)
		}
	}
}

// end maps what stopped the agent (D-alapp-12): a lost fence stops at
// once, a final model failure ends the run, infrastructure errors return.
// A deleted branch ends it cancelled with no writes, which the branch no
// longer takes, and no retry. Only a user stop (execdomain.ErrStopped) closes the
// attempt with writes. Any other end
// of ctx (drain past its budget, a lost lease, a timeout) returns its cause
// and writes nothing: the process has given the attempt up, and the next
// one rebuilds it from what was committed.
func (a *attempt) end(ctx context.Context, err error) (DriveResult, error) {
	cause := context.Cause(ctx)
	switch {
	case errors.Is(err, ErrFenced):
		return a.result(LeaseLost, domain.AttemptOutcome{}), nil
	case errors.Is(err, ErrBranchDeleted):
		return a.deleted(), nil
	case errors.Is(err, ErrYield) || errors.Is(cause, ErrYield):
		return a.handOff(ctx, Yielded, domain.AttemptOutcome{})
	case errors.Is(err, execdomain.ErrStopped) || errors.Is(cause, execdomain.ErrStopped):
		return a.stop(ctx)
	case ctx.Err() != nil:
		return DriveResult{}, fmt.Errorf("loop: attempt given up: %w", cause)
	case errors.Is(err, errBadOutput), errors.Is(err, errImageAlreadyBilled), errors.Is(err, domain.ErrMissingPureImageTurn):
		return a.failRound(ctx, runevent.FailureInternal, "", err)
	}
	var deliveryErr *imageDeliveryError
	if errors.As(err, &deliveryErr) {
		return a.failRound(ctx, runevent.FailureInternal, "", deliveryErr)
	}
	var cf *compactionFailure
	if errors.As(err, &cf) {
		return a.failRound(ctx, cf.Kind, cf.Finish, err)
	}
	if mf, ok := isModelFailure(err); ok {
		return a.failRound(ctx, mf.FailureKind(), "", err)
	}
	return DriveResult{}, err
}

// failRound ends the run with failure f, caused by err (finish the
// provider's finish reason when a reply was cut short), after committing
// what the open round showed, incomplete. A run that stopped on its
// channels says how with run_stopped once the round's streams are closed,
// just before its RUN_ERROR, which shows the same text.
func (a *attempt) failRound(ctx context.Context, f runevent.FailureKind, finish string, err error) (DriveResult, error) {
	cause, stop := causeText(err), channelStop(err)
	a.mu.Lock()
	cerr := a.commitPartial(ctx, domain.StopFailed)
	if cerr == nil && stop != nil {
		stop.FailureKind = f
		stop.Error = domain.FailureText(f, "", cause)
		a.emitStop(*stop)
	}
	a.mu.Unlock()
	err = cerr
	switch {
	case errors.Is(err, ErrFenced):
		return a.result(LeaseLost, domain.AttemptOutcome{}), nil
	case errors.Is(err, ErrBranchDeleted):
		return a.deleted(), nil
	case errors.Is(err, execdomain.ErrStopped):
		return a.stop(ctx)
	case err != nil:
		return DriveResult{}, err
	}
	o := domain.Failed(a.view, f, cause)
	if finish != "" {
		o.Finish, o.Reason = finish, domain.FailureText(f, finish, cause)
	}
	o.ChannelStop = stop
	return a.finish(o), nil
}

// channelStop is how a model failure stopped the run on its channels, the
// error text left for the caller; nil for any other failure.
func channelStop(err error) *wire.RunStop {
	var ce *modelapp.CallError
	if !errors.As(err, &ce) || ce.Stop == nil {
		return nil
	}
	s := ce.Stop
	return &wire.RunStop{Kind: string(s.Kind), Channel: s.Channel.Name, ProviderID: s.Channel.Key, At: s.At}
}

// emitStop sends run_stopped. Caller holds mu.
func (a *attempt) emitStop(s wire.RunStop) {
	ev, err := runevent.NewCustom(RunStoppedName, s)
	if err != nil {
		a.d.log.Warn("run_stopped not encodable; not sent", "run", a.spec.Run, "err", err)
		return
	}
	a.emit(ev)
}

func (a *attempt) finish(o domain.AttemptOutcome) DriveResult { return a.result(Ended, o) }

// deleted is the cancelled end of an attempt whose branch was deleted.
func (a *attempt) deleted() DriveResult {
	return a.result(Stopped, domain.AttemptOutcome{Kind: domain.OutcomeCancelled, Stop: domain.StopCancelled})
}

// handOff returns k with the run unfinished. No run end Tx follows to
// flush the stream (D-alapp-18), and what a commit shows after it (a
// reply's image_content, its message_usage) may still be queued; the next
// gen would write over it unseen, so it is made durable here, while the
// attempt still holds the fence.
func (a *attempt) handOff(ctx context.Context, k DriveKind, o domain.AttemptOutcome) (DriveResult, error) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), stopTimeout)
	defer cancel()
	a.mu.Lock()
	w := a.write()
	a.mu.Unlock()
	err := a.d.w.FlushStream(ctx, w)
	switch {
	case errors.Is(err, ErrFenced):
		return a.result(LeaseLost, domain.AttemptOutcome{}), nil
	case err != nil:
		return DriveResult{}, fmt.Errorf("flush stream: %w", err)
	}
	return a.result(k, o), nil
}

func (a *attempt) result(k DriveKind, o domain.AttemptOutcome) DriveResult {
	a.mu.Lock()
	defer a.mu.Unlock()
	o.HeadSeq = a.head
	if k == Parked {
		delegs := slices.Clone(a.delegs)
		slices.SortStableFunc(delegs, func(x, y tool.Deferred) int {
			if c := cmp.Compare(x.Pos.Round, y.Pos.Round); c != 0 {
				return c
			}
			return cmp.Compare(x.Pos.Index, y.Pos.Index)
		})
		o.Delegations = delegs
	}
	return DriveResult{Kind: k, Outcome: o, Head: a.head, StreamUpTo: a.cursor}
}
