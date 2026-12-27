package app

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/mochyai/mochy/internal/egress"
	"github.com/mochyai/mochy/internal/model/app/media"
	"github.com/mochyai/mochy/internal/model/domain"
	"github.com/mochyai/mochy/internal/obs"
	"github.com/mochyai/mochy/internal/runevent"
	usagedomain "github.com/mochyai/mochy/internal/usage/domain"
)

func (a *attempt) beginInflight(mode string) {
	a.mode = mode
	format, loc := string(a.cand.Format), string(a.cand.Location.Kind)
	a.c.r.opts.Metrics.ModelInflightInc(format, loc)
	a.inflightDone = sync.OnceFunc(func() {
		a.c.r.opts.Metrics.ModelInflightDec(format, loc)
	})
}

func (a *attempt) endInflight() {
	if a.inflightDone != nil {
		a.inflightDone()
	}
}

func (a *attempt) traceCtx(ctx context.Context) context.Context {
	if a.spanCtx != nil {
		return a.spanCtx
	}
	return ctx
}

func (a *attempt) endSpan(outcome, failureClass string, status int, u usagedomain.TokenUsage, err error) {
	if a.span == nil {
		return
	}
	attrs := make([]obs.Attr, 0, 5)
	attrs = append(attrs, obs.String("mochy.model.outcome", outcome))
	if failureClass != "" {
		attrs = append(attrs, obs.String("mochy.model.failure_class", failureClass))
	}
	if status > 0 {
		attrs = append(attrs, obs.Int("http.response.status_code", int64(status)))
	}
	if u.Input > 0 {
		attrs = append(attrs, obs.Int("gen_ai.usage.input_tokens", u.Input))
	}
	if u.Output > 0 {
		attrs = append(attrs, obs.Int("gen_ai.usage.output_tokens", u.Output))
	}
	a.span.SetAttrs(attrs...)
	var spanErr error
	if outcome == "failed" {
		if err != nil {
			spanErr = a.redact(err)
		} else {
			a.span.Fail(outcome)
		}
	}
	a.span.End(spanErr)
}

func (a *attempt) attemptDuration() time.Duration {
	if a.startedAt.IsZero() {
		return 0
	}
	return max(a.c.r.opts.Clock.Now().Sub(a.startedAt), 0)
}

// ended stops the watch and reports whether the user switched.
func (a *attempt) ended() bool {
	if a.end == nil {
		return false
	}
	end := a.end
	a.end = nil
	return end()
}

// fail classifies err, finishes the usage row and judges the failure
// (call.failed). A stop is returned as is: it is not a model failure. A
// dial the deployment refuses for the channel's address refuses every
// retry the same way, so the channel is given up at once. A user's computer
// that cannot send, or lost the exchange, is retried, then given up with
// every channel sent from it; it is not the channel's failure.
func (a *attempt) fail(ctx context.Context, err error, midStream bool) error {
	return a.failWithUsage(ctx, err, midStream, usagedomain.TokenUsage{})
}

func (a *attempt) failWithUsage(ctx context.Context, err error, midStream bool, u usagedomain.TokenUsage) error {
	return a.failWithUsageSplit(ctx, err, midStream, u, nil)
}

func (a *attempt) failWithUsageSplit(ctx context.Context, err error, midStream bool, u usagedomain.TokenUsage, split *StreamSplit) error {
	err = a.redact(err)
	f := a.failure(ctx, err)
	var df domain.Failure
	if f.Class != domain.FailCanceled {
		df.SlowTTFT = errors.Is(err, errSlowTTFT)
		df.SendTimeout = errors.Is(err, errSendTimeout)
		df.HardTimeout = errors.Is(err, errFirstFrameTimeout)
		if errors.Is(err, media.ErrFileUnsupported) {
			df.Setup = domain.ReasonFileUnsupported
		}
		if privateNetwork(err) {
			f.Class, df.Setup = domain.FailUnavailable, domain.ReasonPrivateNetwork
		}
		if e := pathFailure(err, a.obs.Err()); e != nil {
			switch {
			case e.Reason == egress.ReasonCallerLost:
				df.CallerLost = true
			case e.Kind == egress.KindNotReady:
				f.Class, df.Path = domain.FailUnavailable, domain.ReasonMachineUnavailable
				df.InGrace = e.Reason == egress.ReasonDispatchTimeout && a.c.isAwaitingReconnect()
				df.GraceExpired = e.Reason == egress.ReasonMachineOffline
			default:
				df.Path = domain.ReasonRetriesExhausted
				df.ExecutorLost = e.Reason == egress.ReasonExecutorLost
			}
		}
	}
	return a.failAsSplit(ctx, err, f, df, midStream, u, split)
}

// pathFailure is the send failure among errs that was the location's, not
// the upstream's (egress.Reason.Path); nil for none. The body's error is
// looked at too: an SDK may not wrap it into the error it returns.
func pathFailure(errs ...error) *egress.Error {
	for _, err := range errs {
		var e *egress.Error
		if errors.As(err, &e) && e.Reason.Path() {
			return e
		}
	}
	return nil
}

// privateNetwork reports a send the egress policy refused because the
// address is on a private network.
func privateNetwork(err error) bool {
	var e *egress.Error
	return errors.As(err, &e) && e.Kind == egress.KindBlocked && e.Reason == egress.ReasonPrivateNetwork
}

// failClient fails an attempt whose client cannot be built: the channel's
// own config is at fault, which no retry changes, so the next channel is
// tried at once.
func (a *attempt) failClient(ctx context.Context, err error) error {
	err = a.redact(err)
	f := a.failure(ctx, err)
	if f.Class == domain.FailBadRequest {
		f.Class = domain.FailUnavailable
	}
	return a.failAs(ctx, err, f, domain.Failure{Setup: domain.ReasonModelCreateFailed}, false, usagedomain.TokenUsage{})
}

// failAs judges failure f of the attempt, with what df says beyond its
// class: a failure before any round trip is the request's own, which no
// channel changes; a call the user ended is a skip.
func (a *attempt) failAs(ctx context.Context, err error, f Failure, df domain.Failure, midStream bool,
	u usagedomain.TokenUsage) error {
	return a.failAsSplit(ctx, err, f, df, midStream, u, nil)
}

func (a *attempt) failAsSplit(ctx context.Context, err error, f Failure, df domain.Failure, midStream bool,
	u usagedomain.TokenUsage, split *StreamSplit) error {
	ended := a.ended()
	df.Skipped = df.Skipped || ended
	if df.Skipped {
		// Cancellation may cut off the body after an upstream rejection.
		// An ordinary 2xx response waiting for output is not an error.
		_, protocolErr := errors.AsType[*ProtocolError](err)
		df.FaultBeforeSkip = (f.Status >= 400 || protocolErr) && f.Class != domain.FailContextOverflow && f.Class != domain.FailCanceled
		f.Class = domain.FailInterrupted
	}
	if !df.Skipped && f.Class != domain.FailCanceled && media.LinkRefused(a.linked, err, a.obs.ErrBody) {
		// A mixed request gives no evidence which link failed. Try images
		// inline first. Once only file links remain, the next attempt must
		// inline them or fail locally instead of resending the same link.
		if a.linked&media.ImageLinks != 0 {
			if a.linked&media.FileLinks != 0 {
				a.c.media.RefuseLinks(a.cand.Channel, media.MixedRefusal)
			}
			df.LinkRefused = true
		} else {
			a.c.media.RefuseLinks(a.cand.Channel, media.FileLinks)
			err = fmt.Errorf("%w，上游无法读取附件链接", ErrFileUndeliverable)
			f.Message = err.Error()
		}
	}
	a.endInflight()
	outcome := "failed"
	switch {
	case f.Class == domain.FailCanceled:
		outcome = "canceled"
	case df.Skipped:
		outcome = "skipped"
	}
	a.c.r.opts.Metrics.ObserveModelAttempt(string(a.cand.Format), string(a.cand.Location.Kind), a.mode, outcome, string(f.Class), a.attemptDuration())
	a.finishUsage(a.traceCtx(ctx), u, &f)
	a.endSpan(outcome, string(f.Class), f.Status, u, err)
	if f.Class == domain.FailCanceled {
		return err
	}
	df.Class = f.Class
	df.NonIdempotent = a.c.caps.OutputsImage()
	df.Sent = a.obs.Sent
	df.Local = df.Local || !isAttemptTimeout(err) && df.Setup == "" && !df.Skipped && !a.obs.Sent && a.obs.Err() == nil && a.obs.Status == 0
	return a.c.failedSplit(ctx, a.cand, df, &CallError{Class: f.Class, Kind: failureKind(df, err), Status: f.Status, MidStream: midStream, Err: err}, split, a.timingLogAttrs(a.c.r.opts.Clock.Now()))
}

// timingLogAttrs formats per-stage transport timing fields for structured
// failure and slow-TTFT logs.
func (a *attempt) timingLogAttrs(now time.Time) []any {
	t := a.obs.Timing()
	start := t.StartAt
	if start.IsZero() {
		start = a.startedAt
	}
	elapsedMs := int64(-1)
	if !start.IsZero() {
		elapsedMs = max(now.Sub(start).Milliseconds(), 0)
	}
	connMs, wroteMs, headMs := int64(-1), int64(-1), int64(-1)
	switch {
	case t.RelayConnMs != nil:
		connMs = *t.RelayConnMs
	case !t.ConnAt.IsZero() && !start.IsZero():
		connMs = max(t.ConnAt.Sub(start).Milliseconds(), 0)
	}
	switch {
	case t.RelayWroteMs != nil:
		wroteMs = *t.RelayWroteMs
	case !t.WroteAt.IsZero() && !start.IsZero():
		wroteMs = max(t.WroteAt.Sub(start).Milliseconds(), 0)
	}
	switch {
	case t.RelayHeadMs != nil:
		headMs = *t.RelayHeadMs
	case !t.HeadAt.IsZero() && !start.IsZero():
		headMs = max(t.HeadAt.Sub(start).Milliseconds(), 0)
	}
	headSeen := t.HeadSeen || !t.HeadAt.IsZero() || t.RelayHeadMs != nil
	wroteSeen := !t.WroteAt.IsZero() || t.RelayWroteMs != nil
	phase := "setup"
	switch {
	case headSeen:
		phase = "head"
	case wroteSeen:
		phase = "wrote"
	case !t.ConnAt.IsZero() || t.RelayConnMs != nil:
		phase = "sending"
	case !start.IsZero():
		phase = "connecting"
	}
	attrs := []any{
		"req_bytes", t.ReqBytes,
		"phase", phase,
		"conn_ms", connMs,
		"wrote_ms", wroteMs,
		"head_ms", headMs,
		"elapsed_ms", elapsedMs,
		"conn_reused", t.ConnReused,
	}
	if t.WroteUnobserved && t.WroteAt.IsZero() && t.RelayWroteMs == nil {
		attrs = append(attrs, "wrote_unobserved", true)
	}
	return attrs
}

// failureKind picks the CallError Kind for a failed attempt: an undeliverable
// input image carries FailureImageUndeliverable, otherwise any path failure
// kind applies.
func failureKind(f domain.Failure, err error) runevent.FailureKind {
	var imgErr *ImageUndeliverable
	if errors.As(err, &imgErr) {
		return runevent.FailureImageUndeliverable
	}
	return pathKind(f)
}

// sendable asks a machine target's computer whether it can send now; the
// server always can. A stop during the question is the stop.
func sendable(ctx context.Context, s egress.Sender, t egress.Target) error {
	if t.Location != egress.LocationMachine {
		return nil
	}
	if err := s.Ready(ctx, t).Err(); err != nil {
		return cmp.Or(context.Cause(ctx), err)
	}
	return nil
}

// pathKind names a failed path the way a run's error does: the computer
// could not send, or lost the exchange.
func pathKind(f domain.Failure) runevent.FailureKind {
	switch f.Path {
	case "":
		return ""
	case domain.ReasonMachineUnavailable:
		return runevent.FailureMachineUnavailable
	}
	return runevent.FailureMachineDisconnected
}

func (a *attempt) failure(ctx context.Context, err error) Failure {
	class := domain.FailCanceled
	if ctx.Err() == nil {
		var pe *ProtocolError
		if errors.As(err, &pe) && pe.Class != "" {
			class = pe.Class
		} else {
			body := a.obs.ErrBody
			if a.obs.Status/100 == 2 {
				// A stream that broke after a 2xx head carries the upstream's
				// error event in err, not in a body (a Responses stream reports
				// context_length_exceeded so).
				body = []byte(err.Error())
			}
			class = domain.ClassifyHTTPFor(a.obs.Status, a.obs.RetryAfter, body, !a.obs.Sent, a.c.caps.OutputsImage())
			if isAttemptTimeout(err) {
				class = domain.FailUnavailable
			} else if !a.obs.Sent && a.obs.Err() == nil && a.obs.Status == 0 {
				// Failed before any round trip (media, SDK request building):
				// switching to another channel does not help.
				class = domain.FailBadRequest
			}
		}
	}
	msg := err.Error()
	if len(msg) > maxFailureMessage {
		msg = msg[:maxFailureMessage]
	}
	return Failure{Class: class, Status: a.obs.Status, Message: msg}
}

func (a *attempt) finish(ctx context.Context, u usagedomain.TokenUsage) {
	a.endInflight()
	dur := a.attemptDuration()
	a.c.r.opts.Metrics.ObserveModelAttempt(string(a.cand.Format), string(a.cand.Location.Kind), a.mode, "succeeded", "", dur)
	a.finishUsage(a.traceCtx(ctx), u, nil)
	a.endSpan("succeeded", "", a.obs.Status, u, nil)
	ttftMs := a.ttftMs
	if a.mode != "stream" {
		d := max(dur.Milliseconds(), 0)
		ttftMs = &d
	}
	pub := a.public
	if pub.Channel == "" {
		pub = a.cand
	}
	modelKey := pub.ModelKey
	if modelKey == "" {
		modelKey = a.c.modelKey
	}
	a.c.r.opts.System.RecordSuccess(pub.Channel, modelKey, a.c.r.opts.Clock.Now(), ttftMs)
}
