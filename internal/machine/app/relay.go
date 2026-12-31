package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"iter"
	"log/slog"
	"net/http"
	"sync/atomic"
	"time"

	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/machine/domain"
	relayapp "github.com/mochyai/mochy/internal/relay/app"
	"github.com/mochyai/mochy/internal/store"
)

// RelayCall is one model HTTP request sent from Owner's Machine. Caller is
// the requester's lease: the call aborts once it is lost. Header carries
// the credential; it is sealed while the call is queued. TimeoutCause,
// when storing the same sentinel error that cancelled ctx, tells Relay that
// the caller's own attempt timer won the cancellation so Relay may attribute
// a machine path failure via a bounded snapshot (and confirm queued cancel in
// storage before reporting Sent=false). Wrote, when non-nil, receives one
// non-blocking boolean: true when a protocol 1.4+ daemon reports request
// write completion before RelayHead arrives, or false when the dispatching
// daemon below 1.4 cannot emit write progress and the caller should fall back
// to single-stage timing without fabricating a write timestamp.
type RelayCall struct {
	Owner        kernel.OwnerID
	Machine      kernel.MachineID
	RequestID    kernel.RequestID
	Caller       kernel.LeaseRef
	Request      domain.RelayRequest
	Header       http.Header
	Deadline     time.Time
	TimeoutCause *atomic.Pointer[error]
	Wrote        chan<- bool
}

// Relayed is a relayed response whose head arrived. Body yields the bytes
// in order, ends with a *domain.RelayError when the exchange broke off,
// and must be drained or broken out of; ctx ending stops it too.
type Relayed struct {
	Status int
	Header http.Header
	Body   iter.Seq2[[]byte, error]
	domain.RelayTiming
}

// Relay sends c from the machine and returns once the response head
// arrives. Before a call is made it fails with the machine's errors
// (domain.ErrNotOwner, ErrMachineRevoked, ErrMachineOffline,
// ErrCapabilityMissing); after it with a *domain.RelayError, or ctx's
// error. Each Relay is a new call: nothing is retried.
func (s *Service) Relay(ctx context.Context, c RelayCall) (*Relayed, error) {
	payload, err := domain.EncodeRelay(c.Request)
	if err != nil {
		return nil, err
	}
	releaseCaller := func() {}
	if c.Caller == (kernel.LeaseRef{}) && c.RequestID != "" {
		ref, rel, herr := relayapp.HoldPrivateCaller(ctx, s.db, s.clock, c.RequestID)
		if herr != nil {
			return nil, herr
		}
		c.Caller = ref
		releaseCaller = rel
	}
	callID := kernel.NewID[domain.CallID]("hr")
	rctx, stop := context.WithCancel(ctx)
	chunks := make(chan relayChunk)
	go s.pumpRelay(rctx, InvokeRequest{Owner: c.Owner, Machine: c.Machine, CallID: callID,
		Op: domain.Op{Kind: domain.OpHTTPRelay, Payload: payload}, Headers: c.Header, Caller: c.Caller,
		Deadline: c.Deadline}, chunks, c.Wrote)
	head, err := relayHead(rctx, chunks, c.Wrote)
	if err != nil {
		stop()
		releaseCaller()
		return nil, s.attributeRelayTimeout(ctx, callID, false, c.TimeoutCause, err)
	}
	stopAfter := context.AfterFunc(rctx, releaseCaller)
	releaseAll := func() {
		stop()
		stopAfter()
		releaseCaller()
	}
	return &Relayed{
		Status:      head.Status,
		Header:      head.Header,
		Body:        s.relayBody(ctx, rctx, releaseAll, callID, c.TimeoutCause, chunks),
		RelayTiming: head.RelayTiming,
	}, nil
}

type queuedCancelResult struct {
	dispatched bool
	wantSend   bool
	ended      bool
	outcome    domain.Outcome
	machineID  kernel.MachineID
	hv         domain.HolderView
}

// attributeRelayTimeout checks one bounded read-only snapshot when Relay
// exits on ctx cancellation whose winning cause matches the caller's own
// attempt timer. Ordinary cancellations skip this path completely so they
// never wait on storage or WS I/O. Before returning Sent=false for an
// unended queued call, it commits the cancel in storage so DispatchQueued
// cannot dispatch the call after the caller treats it as unsent.
func (s *Service) attributeRelayTimeout(ctx context.Context, callID domain.CallID, headReceived bool, timeoutCause *atomic.Pointer[error], err error) error {
	if err == nil || timeoutCause == nil {
		return err
	}
	tc := timeoutCause.Load()
	if tc == nil || *tc == nil || context.Cause(ctx) != *tc {
		return err
	}
	if err != *tc && !errors.Is(err, ctx.Err()) {
		return err
	}
	dctx, done := relayapp.DetachedContext(ctx, s.clock, cancelTimeout)
	defer done()
	var (
		call *domain.Call
		hv   domain.HolderView
	)
	serr := s.read.Snapshot(dctx, func(r Reader) error {
		call, hv = nil, domain.HolderView{}
		c, _, err := r.GetCall(dctx, callID)
		if err != nil {
			return err
		}
		m, _, err := r.GetMachine(dctx, c.MachineID())
		if err != nil {
			return err
		}
		_, v, err := s.view(dctx, r, m)
		if err != nil {
			return err
		}
		call, hv = c, v
		return nil
	})
	if serr != nil {
		if !errors.Is(serr, ErrNotFound) {
			slog.WarnContext(ctx, "machine: attribute relay timeout", "call_id", callID, "err", serr)
		}
		return err
	}
	if call.Ended() {
		o := call.Outcome()
		// An async cancelDetached racing ahead of this snapshot can end a
		// queued call with CancelRequested; fall through to inspect machine
		// connectivity and WasDispatched instead of misreporting it as sent.
		if !(o.Kind == domain.OutcomeCancelled && o.Cancel == domain.CancelRequested) {
			if re := domain.RelayFailure(o, headReceived); re != nil {
				return re
			}
			return err
		}
		if hv.State != domain.StateConnected {
			if !call.WasDispatched() {
				return &domain.RelayError{Path: true, Sent: false, InGrace: hv.State == domain.StateGrace, Detail: "machine did not reconnect before deadline"}
			}
			return &domain.RelayError{Path: true, Sent: true, Detail: "machine disconnected"}
		}
		return err
	}
	if hv.State == domain.StateConnected {
		return err
	}
	if call.WasDispatched() {
		return &domain.RelayError{Path: true, Sent: true, Detail: "machine disconnected"}
	}
	res, cerr := s.confirmQueuedCancel(dctx, callID)
	if cerr != nil {
		if !errors.Is(cerr, ErrNotFound) {
			slog.WarnContext(ctx, "machine: confirm queued relay cancel", "call_id", callID, "err", cerr)
		}
		return err
	}
	if res.ended && !(res.outcome.Kind == domain.OutcomeCancelled && res.outcome.Cancel == domain.CancelRequested) {
		if re := domain.RelayFailure(res.outcome, headReceived); re != nil {
			return re
		}
		return err
	}
	if res.dispatched {
		if res.wantSend {
			go s.sendCancelDetached(ctx, res.machineID, callID)
		}
		if res.hv.State != domain.StateConnected {
			return &domain.RelayError{Path: true, Sent: true, Detail: "machine disconnected"}
		}
		return err
	}
	return &domain.RelayError{
		Path:    true,
		Sent:    false,
		InGrace: res.hv.State == domain.StateGrace || res.hv.State == domain.StateConnected,
		Detail:  "machine did not reconnect before deadline",
	}
}

// confirmQueuedCancel commits cancellation of callID in storage without doing
// synchronous WS I/O, retrying optimistic version conflicts so a racing
// DispatchQueued or cancelDetached resolves cleanly.
func (s *Service) confirmQueuedCancel(ctx context.Context, id domain.CallID) (queuedCancelResult, error) {
	var res queuedCancelResult
	var err error
	for range 3 {
		err = s.doWithStore(ctx, func(tx Tx, stx store.Tx) error {
			c, ver, err := tx.GetCall(ctx, id)
			if err != nil {
				return err
			}
			before := c.State()
			_, wantSend := c.Cancel(s.clock.Now())
			changed := c.State() != before
			m, _, err := tx.GetMachine(ctx, c.MachineID())
			if err != nil {
				return err
			}
			_, hv, err := s.view(ctx, tx, m)
			if err != nil {
				return err
			}
			out := queuedCancelResult{
				dispatched: c.WasDispatched(),
				wantSend:   changed && wantSend,
				ended:      c.Ended(),
				outcome:    c.Outcome(),
				machineID:  c.MachineID(),
				hv:         hv,
			}
			stx.OnCommit(func() {
				res = out
			})
			if !changed {
				return nil
			}
			tx.Emit(CallTopic(id))
			if wantSend {
				tx.Emit(MachineTopic(c.MachineID()))
			}
			return tx.SaveCall(c, ver)
		})
		if !errors.Is(err, ErrConflict) {
			break
		}
	}
	return res, err
}

func (s *Service) sendCancelDetached(ctx context.Context, machine kernel.MachineID, id domain.CallID) {
	c, done := relayapp.DetachedContext(ctx, s.clock, cancelTimeout)
	defer done()
	if err := s.sendCancel(c, machine, id); err != nil {
		slog.WarnContext(c, "machine: send cancel after queued race", "call_id", id, "err", err)
	}
}

// relayChunk is one item of the call's stream; ok is false once it ended.
type relayChunk struct {
	ch  domain.BodyChunk
	err error
}

// pumpRelay runs the call on its own goroutine, so a reader that stops
// reading, or whose ctx ends, never strands it: ctx ending stops the
// pump, and invoke owns cancelling the call asynchronously if it leaves
// before End.
func (s *Service) pumpRelay(ctx context.Context, req InvokeRequest, out chan<- relayChunk, wrote chan<- bool) {
	defer close(out)
	for ch, err := range s.invoke(ctx, req, wrote) {
		select {
		case out <- relayChunk{ch, err}:
		case <-ctx.Done():
			return
		}
		if err != nil || ch.End != nil {
			return
		}
	}
}

// relayHead reads chunks until the head: the first one with data. Empty
// non-End chunks sent ahead of it (protocol 1.4+ write progress) signal wrote
// with true non-blockingly and keep waiting for the head.
func relayHead(ctx context.Context, chunks <-chan relayChunk, wrote chan<- bool) (domain.RelayHead, error) {
	for {
		var c relayChunk
		var ok bool
		select {
		case c, ok = <-chunks:
		case <-ctx.Done():
			return domain.RelayHead{}, context.Cause(ctx)
		}
		switch {
		case !ok:
			return domain.RelayHead{}, unfinished(ctx)
		case c.err != nil:
			if ctx.Err() != nil && errors.Is(c.err, ctx.Err()) {
				return domain.RelayHead{}, context.Cause(ctx)
			}
			return domain.RelayHead{}, c.err
		case len(c.ch.Data) > 0:
			return parseHead(c.ch.Data)
		case c.ch.End != nil:
			if c.ch.End.Kind == domain.OutcomeCancelled && c.ch.End.Cancel == domain.CancelRequested && ctx.Err() != nil {
				return domain.RelayHead{}, context.Cause(ctx)
			}
			return domain.RelayHead{}, domain.RelayFailure(*c.ch.End, false)
		default:
			if wrote != nil {
				select {
				case wrote <- true:
				default:
				}
			}
		}
	}
}

func parseHead(data []byte) (domain.RelayHead, error) {
	var h domain.RelayHead
	if err := json.Unmarshal(data, &h); err != nil {
		return h, &domain.RelayError{Sent: true, Detail: fmt.Sprintf("response head: %v", err)}
	}
	switch {
	case h.Busy:
		return h, &domain.RelayError{Path: true, Busy: true, Detail: h.Err, RelayTiming: h.RelayTiming}
	case h.Err != "":
		return h, &domain.RelayError{Sent: h.Sent, Detail: h.Err, RelayTiming: h.RelayTiming}
	case h.Status < 100 || h.Status > 999:
		return h, &domain.RelayError{Sent: true, Detail: fmt.Sprintf("response status %d", h.Status), RelayTiming: h.RelayTiming}
	}
	return h, nil
}

// relayBody yields the chunks after the head. It is one pass: leaving it,
// or ctx ending, stops the call.
func (s *Service) relayBody(ctx, rctx context.Context, stop context.CancelFunc, callID domain.CallID,
	timeoutCause *atomic.Pointer[error], chunks <-chan relayChunk) iter.Seq2[[]byte, error] {
	return func(yield func([]byte, error) bool) {
		defer stop()
		for {
			var c relayChunk
			var ok bool
			select {
			case c, ok = <-chunks:
			case <-rctx.Done():
				yield(nil, s.attributeRelayTimeout(ctx, callID, true, timeoutCause, context.Cause(rctx)))
				return
			}
			switch {
			case !ok:
				yield(nil, s.attributeRelayTimeout(ctx, callID, true, timeoutCause, unfinished(rctx)))
				return
			case c.err != nil:
				err := c.err
				if ctx.Err() != nil && errors.Is(err, ctx.Err()) {
					err = context.Cause(ctx)
				}
				yield(nil, s.attributeRelayTimeout(ctx, callID, true, timeoutCause, err))
				return
			}
			if len(c.ch.Data) > 0 && !yield(c.ch.Data, nil) {
				return
			}
			if c.ch.End != nil {
				if c.ch.End.Kind == domain.OutcomeCancelled && c.ch.End.Cancel == domain.CancelRequested && rctx.Err() != nil {
					yield(nil, s.attributeRelayTimeout(ctx, callID, true, timeoutCause, context.Cause(rctx)))
					return
				}
				if err := domain.RelayFailure(*c.ch.End, true); err != nil {
					yield(nil, err)
				}
				return
			}
		}
	}
}

// unfinished is why a stream closed before its End: ctx ended.
func unfinished(ctx context.Context) error {
	if err := context.Cause(ctx); err != nil {
		return err
	}
	return &domain.RelayError{Sent: true, Detail: "the call ended without an outcome"}
}
