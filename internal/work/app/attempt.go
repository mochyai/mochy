package app

import (
	"context"
	"errors"
	"runtime/debug"
	"time"

	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/obs"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/work/domain"
)

// RunAttempt runs one claimed attempt on the held ctx its claim's Hold
// returned. There is no heartbeat (D-r2-1): the store's liveness row says
// this process is alive. It cancels the handler's ctx with a typed cause:
// ErrTimedOut past Deadline (none when it is zero), ErrDraining
// when Drain's grace runs out, store.ErrProcessStopped when the process
// stops itself. Past Deadline+TimeoutGrace it ends the attempt itself. On
// a self-stop or a forced drain it never calls End: the attempt is over for
// this process as after a crash and the next holder takes it over. It
// returns only after the handler returns; a forced attempt hands its slot
// back to Drain at once.
type RunAttempt struct {
	Items   Items
	Clock   kernel.Clock
	Process *Process
}

func (u RunAttempt) Do(held context.Context, in AttemptInput, reg KindReg) {
	start := u.Clock.Now()
	m := u.Process.opts.Metrics
	kind := string(in.Kind)
	m.WorkInflightInc(kind)
	defer m.WorkInflightDec(kind)

	actx, cancel := context.WithCancelCause(held)
	defer cancel(context.Canceled)
	actx = obs.WithWorkItem(actx, string(in.ItemID))

	if reg.TraceParent != nil {
		if tp := reg.TraceParent(in.Payload); tp != "" {
			actx = obs.WithRemoteTraceParent(actx, tp)
		}
	}
	actx, span := u.Process.opts.Tracer.Start(actx, "work.attempt "+kind, obs.SpanKindConsumer,
		obs.String("mochy.work.kind", kind),
		obs.String("mochy.work.item", string(in.ItemID)),
		obs.Int("mochy.work.attempt_no", int64(in.No)),
	)
	defer span.End(nil)

	s, ok := u.Process.register(in.ItemID, in.Kind, in.Lease, cancel)
	if !ok {
		out, commitStatus := u.end(actx, in, reg.Spec, domain.Outcome{Kind: domain.OutcomeYielded})
		outcome := attemptOutcome(out, commitStatus)
		finishAttemptSpan(span, outcome)
		m.ObserveWorkAttempt(kind, outcome, u.Clock.Now().Sub(start))
		return
	}
	defer u.Process.unregister(in.ItemID, s)
	defer s.end()
	in.Yield = u.Process.yield
	// The deadline is armed before the handler starts. Now() and NewTimer
	// read the clock twice, and the timer fires late by however far the
	// clock moved between them: a clock moved past Deadline in that gap
	// would leave the attempt running a whole timeout more. Armed first, it
	// is already pending when anything the handler does moves the clock.
	var deadline <-chan time.Time
	if !in.Deadline.IsZero() {
		t := u.Clock.NewTimer(in.Deadline.Sub(u.Clock.Now()))
		defer t.Stop()
		deadline = t.C()
	}
	result := make(chan domain.Outcome, 1)
	go func() { result <- u.handle(actx, reg.Handler, in) }()
	outcome := u.supervise(held, actx, cancel, in, reg.Spec, s, deadline, result)
	finishAttemptSpan(span, outcome)
	m.ObserveWorkAttempt(kind, outcome, u.Clock.Now().Sub(start))
}

func finishAttemptSpan(span *obs.Span, outcome string) {
	if span == nil {
		return
	}
	span.SetAttrs(obs.String("mochy.work.outcome", outcome))
	if outcome == "failed" || outcome == "panic" || outcome == "timed_out" || outcome == "end_failed" {
		span.Fail(outcome)
	}
	span.End(nil)
}

func (u RunAttempt) supervise(held, actx context.Context, cancel context.CancelCauseFunc, in AttemptInput, spec domain.KindSpec, s *slot,
	deadline <-chan time.Time, result <-chan domain.Outcome) string {
	o := u.Process.opts
	var grace <-chan time.Time
	timeout := func() {
		if grace == nil {
			cancel(ErrTimedOut)
			grace = time.After(o.TimeoutGrace)
		}
	}
	// closeOut ends the attempt early (or not at all), then waits for the
	// handler before the slot is returned.
	closeOut := func(out *domain.Outcome) string {
		var commitStatus string
		if out != nil {
			_, commitStatus = u.end(actx, in, spec, *out)
		}
		s.end()
		<-result
		return commitStatus
	}
	stopped := held.Done()
	for {
		select {
		case out := <-result:
			if errors.Is(context.Cause(held), store.ErrProcessStopped) {
				return "aborted"
			}
			if out.Recorded {
				u.Process.opts.Metrics.IncWorkEndCommit(string(in.Kind), "committed")
				return outcomeLabel(out)
			}
			out, commitStatus := u.end(actx, in, spec, out)
			return attemptOutcome(out, commitStatus)
		case <-stopped:
			if errors.Is(context.Cause(held), store.ErrProcessStopped) {
				cancel(store.ErrProcessStopped)
				closeOut(nil)
				return "aborted"
			}
			stopped = nil
		case <-deadline:
			timeout()
		case <-grace:
			out := domain.Outcome{Kind: domain.OutcomeTimedOut}
			commitStatus := closeOut(&out)
			return attemptOutcome(out, commitStatus)
		case <-s.force:
			cancel(ErrDraining)
			closeOut(nil)
			return "aborted"
		}
	}
}

func attemptOutcome(out domain.Outcome, commitStatus string) string {
	switch commitStatus {
	case "superseded":
		return "superseded"
	case "failed":
		return "end_failed"
	default:
		return outcomeLabel(out)
	}
}

func outcomeLabel(out domain.Outcome) string {
	if out.Kind == domain.OutcomeFailed && out.Class == "panic" {
		return "panic"
	}
	return out.Kind.String()
}

// end records out once, on a ctx detached from shutdown and bounded by
// EndTimeout. An outcome the domain rejects is a handler bug: it ends the
// attempt as a non-retryable failure instead of leaving it to a takeover.
func (u RunAttempt) end(ctx context.Context, in AttemptInput, spec domain.KindSpec, out domain.Outcome) (domain.Outcome, string) {
	log := u.Process.opts.Logger
	if err := domain.ValidateOutcome(out); err != nil {
		log.ErrorContext(ctx, "work: handler returned an invalid outcome", "item", in.ItemID, "kind", in.Kind, "err", err)
		out = domain.Outcome{Kind: domain.OutcomeFailed, Class: "invalid_outcome"}
	}
	ectx, cancel := context.WithTimeout(context.WithoutCancel(ctx), u.Process.opts.EndTimeout)
	defer cancel()
	_, err := u.Items.End(ectx, in.No, in.Lease, out, u.Clock.Now(), spec)
	commitStatus := "committed"
	switch {
	case err == nil:
	case errors.Is(err, domain.ErrStaleAttempt), errors.Is(err, ErrLeaseLost),
		errors.Is(err, domain.ErrTerminal), errors.Is(err, store.ErrLeaseHeld):
		commitStatus = "superseded"
		log.InfoContext(ctx, "work: attempt already superseded", "item", in.ItemID, "no", in.No, "err", err)
	default:
		commitStatus = "failed"
		log.WarnContext(ctx, "work: end failed; the key is let go at the next renewal", "item", in.ItemID, "no", in.No, "err", err)
	}
	u.Process.opts.Metrics.IncWorkEndCommit(string(in.Kind), commitStatus)
	return out, commitStatus
}

// handle runs the handler; a panic is a non-retryable failure, class panic.
func (u RunAttempt) handle(ctx context.Context, h Handler, in AttemptInput) (out domain.Outcome) {
	defer func() {
		if r := recover(); r != nil {
			u.Process.opts.Logger.ErrorContext(ctx, "work: handler panic", "item", in.ItemID, "kind", in.Kind, "panic", r, "stack", string(debug.Stack()))
			out = domain.Outcome{Kind: domain.OutcomeFailed, Class: "panic"}
		}
	}()
	return h.Handle(ctx, in)
}
