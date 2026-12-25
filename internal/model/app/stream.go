package app

import (
	"context"
	"errors"
	"io"
	"maps"

	einomodel "github.com/cloudwego/eino/components/model"
	"github.com/cloudwego/eino/schema"

	"github.com/mochyai/mochy/internal/model/domain"
	"github.com/mochyai/mochy/internal/obs"
	usagedomain "github.com/mochyai/mochy/internal/usage/domain"
)

// maxLeadFrames bounds buffered non-output leading frames (carrying Extra or
// FinishReason) collected before the first output token arrives.
const maxLeadFrames = 16

func (m *candidateModel) Stream(ctx context.Context, input []*schema.Message, opts ...einomodel.Option) (
	*schema.StreamReader[*schema.Message], error) {
	a, err := m.open(ctx, input, true)
	if err != nil {
		return nil, err
	}
	handedOff := false
	defer func() {
		if !handedOff && a != nil {
			a.endSpan("canceled", string(domain.FailCanceled), a.obs.Status, usagedomain.TokenUsage{}, nil)
		}
	}()
	in, h, err := a.begin(ctx, opts)
	if fit := fitOutput(a, err); fit > 0 {
		if a, err = m.reopenFitted(ctx, a, err, partialUsage(h.usage), input, fit); err != nil {
			return nil, err
		}
		in, h, err = a.begin(ctx, opts)
	}
	if err != nil {
		return nil, a.failWithUsage(ctx, err, false, partialUsage(h.usage))
	}
	out, w := schema.Pipe[*schema.Message](1)
	handedOff = true
	go a.pump(ctx, in, h, w)
	return out, nil
}

// head is the leading state collected by begin: any merged usage through msg,
// bounded non-empty metadata frames to replay, and the first output chunk (or
// io.EOF).
type head struct {
	lead     []*schema.Message
	usage    schema.TokenUsage
	reported bool
	msg      *schema.Message
	split    *StreamSplit
	err      error
}

func extractStreamSplit(m *schema.Message) (*schema.Message, *StreamSplit) {
	if m == nil || len(m.Extra) == 0 {
		return m, nil
	}
	raw, ok := m.Extra[StreamSplitKey]
	if !ok {
		return m, nil
	}
	sp, _ := raw.(*StreamSplit)
	cp := *m
	cp.Extra = maps.Clone(m.Extra)
	delete(cp.Extra, StreamSplitKey)
	if len(cp.Extra) == 0 {
		cp.Extra = nil
	}
	return &cp, sp
}

func attachKeepUsage(split *StreamSplit, u schema.TokenUsage) *StreamSplit {
	if split == nil || split.Keep == nil {
		return split
	}
	if split.Keep.ResponseMeta != nil && split.Keep.ResponseMeta.Usage != nil {
		return split
	}
	cp := *split
	keep := *split.Keep
	var rm schema.ResponseMeta
	if keep.ResponseMeta != nil {
		rm = *keep.ResponseMeta
	}
	uc := u
	rm.Usage = &uc
	keep.ResponseMeta = &rm
	cp.Keep = &keep
	return &cp
}

func hasLeadMeta(m *schema.Message) bool {
	if m == nil {
		return false
	}
	return len(m.Extra) > 0 || (m.ResponseMeta != nil && m.ResponseMeta.FinishReason != "")
}

// begin opens the upstream stream and waits for its first substantial output
// token (or io.EOF). The routing policy's slow-TTFT and first-frame timeout
// timers stay active across empty heartbeats and leading usage/metadata
// frames; the deployment's per-request limits bound opening the stream and
// its first frame of any kind, then each later receive. An image-output
// client may read its whole reply and download the image URLs before its
// first frame, so both first-frame timers also stop once the result is in
// hand (untilResult). Only a failure is returned as err; an empty stream is a
// head of io.EOF. A stream ends at io.EOF itself: an error that wraps one is
// a failure (a dropped connection).
func (a *attempt) begin(ctx context.Context, opts []einomodel.Option) (*schema.StreamReader[*schema.Message], head, error) {
	a.beginInflight("stream")
	handedOff := false
	defer func() {
		if !handedOff {
			a.endInflight()
		}
	}()
	a.startedAt = a.c.r.opts.clock.Now()
	stopFirstRecv, stop := a.startWaitTimers(true)
	a.untilResult(stop)
	in, err := a.client.Stream(a.watched, a.input, opts...)
	var h head
	if err != nil {
		stop()
		// A stream that failed before it opened may still have billed (a
		// row that streams by generating first): that usage settles too.
		var billedErr *UsageError
		if errors.As(err, &billedErr) {
			h.usage, h.reported = billedErr.Usage, true
		}
		return nil, h, a.beginTimeoutError(a.responseError(ctx, err))
	}
	stopRecv := stopFirstRecv
	for {
		msg, err := in.Recv()
		stopRecv()
		if err == nil && msg != nil {
			if msg.ResponseMeta != nil && msg.ResponseMeta.Usage != nil {
				MergeUsage(&h.usage, msg.ResponseMeta.Usage)
				h.reported = true
			}
			var sp *StreamSplit
			msg, sp = extractStreamSplit(msg)
			if sp != nil {
				h.split = sp
			}
		}
		if err != nil {
			stop()
			if err == io.EOF {
				if rerr := a.responseError(ctx, nil); rerr != nil {
					in.Close()
					return nil, h, a.beginTimeoutError(rerr)
				}
				h.err = io.EOF
				handedOff = true
				return in, h, nil
			}
			in.Close()
			return nil, h, a.beginTimeoutError(a.responseError(ctx, err))
		}
		if hasOutput(msg) {
			stop()
			if rerr := a.responseError(ctx, nil); rerr != nil {
				in.Close()
				return nil, h, a.beginTimeoutError(rerr)
			}
			ttft := a.attemptDuration()
			ttftMs := max(ttft.Milliseconds(), 0)
			a.ttftMs = &ttftMs
			a.c.r.opts.metrics.ObserveModelTTFT(string(a.cand.Format), string(a.cand.Location.Kind), ttft)
			a.span.SetAttrs(obs.Int("mochy.model.ttft_ms", ttft.Milliseconds()))
			h.msg = msg
			handedOff = true
			return in, h, nil
		}
		if rerr := a.responseError(ctx, nil); rerr != nil {
			stop()
			in.Close()
			return nil, h, a.beginTimeoutError(rerr)
		}
		if hasLeadMeta(msg) && len(h.lead) < maxLeadFrames {
			h.lead = append(h.lead, msg)
		}
		stopRecv = a.idleTimer()
	}
}

// pump forwards the upstream stream, h.lead and h first. The end serves the
// call and settles usage: the frames' reports merge into one (MergeUsage),
// made billable once merged (billable), which is recorded and sent as the last
// frame. Bookkeeping happens before the end or the error is forwarded, so
// ShouldFailover sees this attempt's decision. A consumer that closes early
// ends the attempt as Canceled. ctx is the call's, not the attempt's watched
// one: a switch the user makes mid-stream fails the attempt as a skip.
func (a *attempt) pump(ctx context.Context, in *schema.StreamReader[*schema.Message], h head,
	w *schema.StreamWriter[*schema.Message]) {
	defer in.Close()
	defer w.Close()
	defer func() {
		a.endInflight()
		a.endSpan("canceled", string(domain.FailCanceled), a.obs.Status, usagedomain.TokenUsage{}, nil)
	}()
	u, reported, output := h.usage, h.reported, false
	split := h.split
	for _, lead := range h.lead {
		if err := a.responseError(ctx, nil); err != nil {
			w.Send(nil, a.failWithUsage(ctx, err, output, partialUsage(u)))
			return
		}
		if w.Send(withoutUsage(lead), nil) {
			a.cancelStream(ctx, u)
			return
		}
	}
	for first := true; ; first = false {
		msg, err := h.msg, h.err
		if !first {
			stop := a.idleTimer()
			msg, err = in.Recv()
			stop()
			if err == nil && msg != nil && msg.ResponseMeta != nil && msg.ResponseMeta.Usage != nil {
				MergeUsage(&u, msg.ResponseMeta.Usage)
				reported = true
			}
		}
		var stripped bool
		if err == nil && msg != nil {
			var sp *StreamSplit
			orig := msg
			msg, sp = extractStreamSplit(msg)
			stripped = msg != orig
			if sp != nil {
				split = sp
			}
		}
		// A timer may have fired while the SDK was delivering an already received frame.
		rerr := a.responseError(ctx, err)
		if err == nil && rerr != nil && !hasOutput(msg) && a.c.spec.AllowSalvage && isAttemptTimeout(rerr) && ctx.Err() == nil {
			// a.watched was cancelled by the timeout on a non-output frame;
			// drain to stream end so trailing usage and any abort split are
			// collected, while vetoing salvage if any unbroadcast output arrives
			// (so an unannounced tool call never executes).
			unbroadcast := false
			for {
				next, nerr := in.Recv()
				if nerr != nil {
					break
				}
				if next != nil {
					if next.ResponseMeta != nil && next.ResponseMeta.Usage != nil {
						MergeUsage(&u, next.ResponseMeta.Usage)
						reported = true
					}
					cleanNext, sp := extractStreamSplit(next)
					if sp != nil {
						split = sp
					}
					if hasOutput(cleanNext) {
						unbroadcast = true
					}
				}
			}
			if unbroadcast {
				split = nil
			}
		} else if err == nil && rerr != nil && hasOutput(msg) {
			// The current frame held unbroadcast output when the timeout fired;
			// never salvage or execute a tool call the client never saw.
			split = nil
		}
		err = rerr
		if err == io.EOF {
			ended := a.ended()
			u = billable(u)
			var keepUsage *schema.TokenUsage
			if reported {
				keepUsage = &u
			}
			if a.c.servedOrSkipped(ctx, a.cand, a.public, a.startedAt, split, keepUsage, ended) {
				w.Send(nil, a.failAs(ctx, errSkipped, Failure{Class: domain.FailInterrupted, Message: errSkipped.Error()},
					domain.Failure{Skipped: true}, true, usageFrom(&u)))
				return
			}
			a.finish(ctx, usageFrom(&u))
			if reported {
				w.Send(usageFrame(u), nil)
			}
			return
		}
		if err != nil {
			if split != nil && reported {
				split = attachKeepUsage(split, billable(u))
			}
			w.Send(nil, a.failWithUsageSplit(ctx, err, output, partialUsage(u), split))
			return
		}
		if stripped && !hasOutput(msg) && !hasLeadMeta(msg) && (msg.ResponseMeta == nil || msg.ResponseMeta.Usage == nil) {
			continue
		}
		output = output || hasOutput(msg)
		if w.Send(withoutUsage(msg), nil) {
			a.cancelStream(ctx, u)
			return
		}
	}
}

func (a *attempt) cancelStream(ctx context.Context, u schema.TokenUsage) {
	a.ended()
	a.endInflight()
	f := Failure{Class: domain.FailCanceled, Message: "consumer closed the stream"}
	a.c.r.opts.metrics.ObserveModelAttempt(string(a.cand.Format), string(a.cand.Location.Kind), a.mode, "canceled", string(f.Class), a.attemptDuration())
	pu := partialUsage(u)
	a.finishUsage(a.traceCtx(ctx), pu, &f)
	a.endSpan("canceled", string(f.Class), a.obs.Status, pu, nil)
}
