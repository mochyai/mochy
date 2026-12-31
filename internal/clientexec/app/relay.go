package app

import (
	"context"
	"errors"
	"fmt"
	"iter"
	"sync/atomic"

	"github.com/mochyai/mochy/internal/clientexec/domain"
	"github.com/mochyai/mochy/internal/kernel"
	relayapp "github.com/mochyai/mochy/internal/relay/app"
	"github.com/mochyai/mochy/internal/store"
)

const bodyPageLimit = 128

// Relay executes spec through one of owner's active browser executors, using
// the zero-write local in-process WebSocket fast path when connected to this
// replica and falling back to the AEAD-sealed store relay otherwise. When
// spec.Caller is zero and spec.RequestID is set, Relay holds a private caller
// lease for the lifetime of the request and response body (also released on
// ctx cancellation if the caller never iterates Body).
func (s *Service) Relay(ctx context.Context, owner kernel.OwnerID, spec domain.CallSpec) (*Relayed, error) {
	if owner == "" {
		return nil, &domain.RelayError{Code: "no_executor", Message: "missing owner", NoExecutor: true}
	}
	if !s.limits.allowRequest(owner) {
		return nil, &domain.RelayError{Code: "rate_limited", Message: "request rate limit exceeded", Sent: false, RateLimited: true}
	}
	if !s.limits.allowTransfer(owner, int64(len(spec.Body))) {
		return nil, &domain.RelayError{Code: "rate_limited", Message: "transfer rate limit exceeded", Sent: false, RateLimited: true}
	}
	if spec.Timeout <= 0 {
		if d, ok := ctx.Deadline(); ok {
			spec.Timeout = d.Sub(s.clock.Now())
		}
		if spec.Timeout <= 0 {
			spec.Timeout = domain.RelayMaxDuration
		}
	}
	rawID, err := domain.NewUUID()
	if err != nil {
		return nil, err
	}
	callID := domain.CallID(rawID)

	var releaseCaller func()
	if spec.Caller == (kernel.LeaseRef{}) && spec.RequestID != "" {
		ref, rel, herr := relayapp.HoldPrivateCaller(ctx, s.db, s.clock, spec.RequestID)
		if herr != nil {
			return nil, herr
		}
		spec.Caller = ref
		stopAfter := context.AfterFunc(ctx, rel)
		releaseCaller = func() {
			stopAfter()
			rel()
		}
	}

	res, rerr := s.relayOnce(ctx, owner, callID, spec)
	if rerr != nil {
		if releaseCaller != nil {
			releaseCaller()
		}
		return nil, rerr
	}
	if releaseCaller != nil {
		origBody := res.Body
		res.Body = func(yield func([]byte, error) bool) {
			defer releaseCaller()
			for chunk, err := range origBody {
				if !yield(chunk, err) {
					return
				}
			}
		}
	}
	return res, nil
}

func (s *Service) relayOnce(ctx context.Context, owner kernel.OwnerID, callID domain.CallID, spec domain.CallSpec) (*Relayed, error) {
	res, triedLocal, sawBusy, excluded, err := s.tryLocalRelay(ctx, owner, callID, spec)
	if triedLocal || err != nil {
		return res, err
	}

	remoteRes, rerr := s.relayRemote(ctx, owner, callID, spec, excluded)
	if rerr != nil && sawBusy {
		var re *domain.RelayError
		if errors.As(rerr, &re) && re.NoExecutor {
			return nil, &domain.RelayError{Code: "executor_busy", Message: "browser executor busy", Busy: true}
		}
	}
	return remoteRes, rerr
}

func (s *Service) tryLocalRelay(ctx context.Context, owner kernel.OwnerID, callID domain.CallID, spec domain.CallSpec) (res *Relayed, handled bool, sawBusy bool, excluded map[domain.ExecutorID]bool, err error) {
	locals := s.localSessionsFor(owner)
	exclude := func(id domain.ExecutorID) {
		if excluded == nil {
			excluded = map[domain.ExecutorID]bool{}
		}
		excluded[id] = true
	}
	for _, ls := range locals {
		ls.mu.Lock()
		closed := ls.closed
		busy := len(ls.active) >= ls.maxConc
		ls.mu.Unlock()
		if closed {
			exclude(ls.id)
			continue
		}
		if busy {
			sawBusy = true
			exclude(ls.id)
			continue
		}

		// Authoritative single read-only snapshot (0 SQL writes, 0 Call/Body rows).
		sessionLive, callerLive, verr := s.store.VerifyLocalAdmit(ctx, owner, ls.id, ls.epoch, spec.Caller, s.clock.Now())
		if verr != nil {
			return nil, true, sawBusy, excluded, verr
		}
		if !callerLive {
			return nil, true, sawBusy, excluded, &domain.RelayError{
				Code:       "caller_lost",
				Message:    "caller lease lost",
				Sent:       false,
				CallerLost: true,
			}
		}
		if !sessionLive {
			ls.conn.Close()
			exclude(ls.id)
			continue
		}
		r, lerr := s.relayLocal(ctx, ls, callID, spec)
		if lerr != nil {
			var re *domain.RelayError
			if errors.As(lerr, &re) && !re.Sent && (re.Busy || re.NoExecutor) {
				if re.Busy {
					sawBusy = true
				}
				exclude(ls.id)
				continue
			}
		}
		return r, true, sawBusy, excluded, lerr
	}
	return nil, false, sawBusy, excluded, nil
}

func (s *Service) relayLocal(ctx context.Context, ls *localSession, callID domain.CallID, spec domain.CallSpec) (*Relayed, error) {
	sink := newLocalSink(callID, ls.id, spec.Caller, func() { ls.conn.CancelCall(callID) })

	ls.mu.Lock()
	if ls.closed {
		ls.mu.Unlock()
		return nil, &domain.RelayError{Code: "no_executor", Message: "browser executor closed", NoExecutor: true}
	}
	if len(ls.active) >= ls.maxConc {
		ls.mu.Unlock()
		return nil, &domain.RelayError{Code: "executor_busy", Message: "browser executor busy", Busy: true}
	}
	ls.active[callID] = sink
	ls.mu.Unlock()

	attempted, sendErr := ls.conn.SendCall(ctx, callID, spec)
	if sendErr != nil {
		s.removeCall(ls, callID)
		sink.queue.Close()
		if !attempted && ctx.Err() != nil {
			if spec.TimeoutCause != nil {
				if tc := spec.TimeoutCause.Load(); tc != nil && *tc != nil && context.Cause(ctx) == *tc {
					return nil, &domain.RelayError{
						Code:    "dispatch_timeout",
						Message: sendErr.Error(),
						Sent:    false,
						Timeout: true,
					}
				}
			}
			return nil, ctx.Err()
		}
		return nil, &domain.RelayError{
			Code:         "executor_disconnected",
			Message:      sendErr.Error(),
			Sent:         attempted,
			ExecutorLost: true,
		}
	}

	deadline := s.clock.Now().Add(spec.Timeout)
	headTimer := s.clock.NewTimer(spec.Timeout)
	var head domain.ResponseHead
	select {
	case res := <-sink.headCh:
		headTimer.Stop()
		if res.err != nil {
			s.removeCall(ls, callID)
			sink.queue.Close()
			return nil, res.err
		}
		head = res.head
	case <-headTimer.C():
		s.removeCall(ls, callID)
		sink.queue.Close()
		ls.conn.CancelCall(callID)
		return nil, &domain.RelayError{Code: "request_timeout", Message: "browser relay timed out waiting for head", Sent: true, Timeout: true}
	case <-ctx.Done():
		headTimer.Stop()
		s.removeCall(ls, callID)
		sink.queue.Close()
		ls.conn.CancelCall(callID)
		return nil, ctx.Err()
	}

	owner := ls.owner
	body := func(yield func([]byte, error) bool) {
		sw := relayapp.NewStreamWaiter(s.clock, deadline, 0)
		defer func() {
			sw.Stop()
			s.removeCall(ls, callID)
			sink.queue.Close()
		}()
		for {
			data, done, qerr, ok := sink.queue.Pop()
			if ok {
				if len(data) > 0 {
					if !s.limits.allowTransfer(owner, int64(len(data))) {
						ls.conn.CancelCall(callID)
						yield(nil, &domain.RelayError{
							Code:        "rate_limited",
							Message:     "transfer rate limit exceeded",
							Sent:        true,
							RateLimited: true,
						})
						return
					}
					if !yield(data, nil) {
						ls.conn.CancelCall(callID)
						return
					}
				}
				if qerr != nil {
					if errors.Is(qerr, errByteQueueOverflow) {
						qerr = &domain.RelayError{
							Code:    "buffer_overflow",
							Message: "local response stream buffer exceeded",
							Sent:    true,
						}
					}
					yield(nil, qerr)
					return
				}
				if done {
					return
				}
				continue
			}
			switch sw.Wait(ctx, sink.queue.Notify(), nil) {
			case relayapp.WaitWoken:
				continue
			case relayapp.WaitDeadline:
				ls.conn.CancelCall(callID)
				yield(nil, &domain.RelayError{Code: "request_timeout", Message: "browser relay deadline exceeded", Sent: true, Timeout: true})
				return
			case relayapp.WaitCtxDone:
				ls.conn.CancelCall(callID)
				yield(nil, ctx.Err())
				return
			}
		}
	}
	return &Relayed{Status: head.Status, Header: head.Header, Body: body}, nil
}

func (s *Service) relayRemote(ctx context.Context, owner kernel.OwnerID, callID domain.CallID, spec domain.CallSpec, excluded map[domain.ExecutorID]bool) (*Relayed, error) {
	now := s.clock.Now()
	sessions, err := s.store.ActiveSessions(ctx, owner, now)
	if err != nil {
		return nil, err
	}
	var candidates []domain.Session
	for _, cand := range sessions {
		if !excluded[cand.ExecutorID] {
			candidates = append(candidates, cand)
		}
	}
	if len(candidates) == 0 {
		return nil, &domain.RelayError{Code: "no_executor", Message: "no active browser executor", NoExecutor: true}
	}
	sealed, err := s.sealer.Seal(string(callID), spec.Header)
	if err != nil {
		return nil, fmt.Errorf("clientexec/app: seal headers: %w", err)
	}
	deadline := now.Add(spec.Timeout)

	// Subscribe to callTopic and liveness hints BEFORE EnqueueCall so no
	// immediate completion or holder crash notification is missed.
	wake, unsubCall := s.store.WatchCall(ctx, callID)
	livenessWake, unsubLive := s.store.WatchLiveness(ctx)
	unsub := func() {
		unsubCall()
		unsubLive()
	}

	var chosen domain.Session
	enqueued := false
	for _, cand := range candidates {
		stored := domain.StoredCall{
			ID:            callID,
			ExecutorID:    cand.ExecutorID,
			Owner:         owner,
			Epoch:         cand.Epoch,
			Caller:        spec.Caller,
			Method:        spec.Method,
			URL:           spec.URL,
			BoundURL:      spec.AllowedBaseURL,
			SealedHeaders: domain.SealedHeaders(sealed),
			ReqBody:       spec.Body,
			Deadline:      deadline,
			State:         domain.CallQueued,
			CreatedAt:     now,
		}
		err = s.store.EnqueueCall(ctx, stored, cand.LeaseRef(), s.clock.Now())
		if err == nil {
			chosen = cand
			enqueued = true
			break
		}
		if errors.Is(err, domain.ErrCallerLost) {
			unsub()
			return nil, &domain.RelayError{Code: "caller_lost", Message: "caller lease lost", Sent: false, CallerLost: true}
		}
		if errors.Is(err, domain.ErrNoExecutor) {
			continue
		}
		unsub()
		return nil, err
	}
	if !enqueued {
		unsub()
		return nil, &domain.RelayError{Code: "no_executor", Message: "no active browser executor", NoExecutor: true}
	}

	sw := relayapp.NewStreamWaiter(s.clock, deadline, remoteStreamResync)
	var (
		head      domain.ResponseHead
		preChunks []domain.ResponseChunk
		terminal  bool
		termErr   error
	)
	for {
		call, chunks, rerr := s.readRemotePage(ctx, callID, 0)
		if rerr != nil {
			sw.Stop()
			unsub()
			if ctx.Err() != nil {
				return nil, s.attributeRelayTimeout(ctx, callID, false, spec.TimeoutCause, context.Cause(ctx))
			}
			return nil, rerr
		}
		if call.StatusCode > 0 {
			head = domain.ResponseHead{Status: call.StatusCode, Header: call.RespHeader}
			preChunks = chunks
			if call.State.Terminal() && len(chunks) < bodyPageLimit {
				terminal = true
				termErr = classifyStoredOutcome(call.Outcome, call.Dispatched, call.ErrCode, call.ErrMessage)
			}
			break
		}
		if call.State.Terminal() {
			sw.Stop()
			unsub()
			if cerr := classifyStoredOutcome(call.Outcome, call.Dispatched, call.ErrCode, call.ErrMessage); cerr != nil {
				return nil, cerr
			}
			return nil, &domain.RelayError{Code: "protocol_error", Message: "response ended before status head", Sent: call.Dispatched}
		}

		if !s.waitRemoteStep(ctx, sw, wake, livenessWake, callID, chosen.ExecutorID) {
			sw.Stop()
			unsub()
			return nil, s.attributeRelayTimeout(ctx, callID, false, spec.TimeoutCause, context.Cause(ctx))
		}
	}

	execID := chosen.ExecutorID
	body := iter.Seq2[[]byte, error](func(yield func([]byte, error) bool) {
		defer func() {
			sw.Stop()
			unsub()
		}()
		var lastSeq kernel.Seq
		for _, ch := range preChunks {
			lastSeq = ch.Seq
			if !s.limits.allowTransfer(owner, int64(len(ch.Data))) {
				go s.cancelRemoteDetached(ctx, callID)
				yield(nil, &domain.RelayError{Code: "rate_limited", Message: "transfer rate limit exceeded", Sent: true, RateLimited: true})
				return
			}
			if !yield(ch.Data, nil) {
				go s.cancelRemoteDetached(ctx, callID)
				return
			}
		}
		if terminal {
			if termErr != nil {
				yield(nil, termErr)
			}
			return
		}
		for {
			call, chunks, rerr := s.readRemotePage(ctx, callID, lastSeq)
			if rerr != nil {
				if ctx.Err() != nil {
					yield(nil, s.attributeRelayTimeout(ctx, callID, true, spec.TimeoutCause, context.Cause(ctx)))
					return
				}
				yield(nil, rerr)
				return
			}
			for _, ch := range chunks {
				lastSeq = ch.Seq
				if !s.limits.allowTransfer(owner, int64(len(ch.Data))) {
					go s.cancelRemoteDetached(ctx, callID)
					yield(nil, &domain.RelayError{Code: "rate_limited", Message: "transfer rate limit exceeded", Sent: true, RateLimited: true})
					return
				}
				if !yield(ch.Data, nil) {
					go s.cancelRemoteDetached(ctx, callID)
					return
				}
			}
			if len(chunks) == bodyPageLimit {
				continue
			}
			if call.State.Terminal() {
				if cerr := classifyStoredOutcome(call.Outcome, call.Dispatched, call.ErrCode, call.ErrMessage); cerr != nil {
					yield(nil, cerr)
				}
				return
			}
			if !s.waitRemoteStep(ctx, sw, wake, livenessWake, callID, execID) {
				yield(nil, s.attributeRelayTimeout(ctx, callID, true, spec.TimeoutCause, context.Cause(ctx)))
				return
			}
		}
	})
	return &Relayed{Status: head.Status, Header: head.Header, Body: body}, nil
}

// readRemotePage reads one page of body chunks plus the call row and, when the
// holder replica is no longer live, settles the open call and re-reads in one
// consistent snapshot so any final chunks flushed before holder exit are never
// dropped.
func (s *Service) readRemotePage(ctx context.Context, callID domain.CallID, afterSeq kernel.Seq) (domain.StoredCall, []domain.ResponseChunk, error) {
	call, chunks, holderLive, err := s.store.ReadCallPage(ctx, callID, afterSeq, bodyPageLimit)
	if err != nil {
		return domain.StoredCall{}, nil, err
	}
	if !call.State.Terminal() && !holderLive {
		if _, serr := s.store.SettleDeadHolderCall(ctx, callID, s.clock.Now()); serr != nil {
			if ctx.Err() != nil {
				return domain.StoredCall{}, nil, ctx.Err()
			}
			s.log.WarnContext(ctx, "clientexec: settle dead holder call", "call_id", callID, "err", serr)
			return call, chunks, nil
		}
		call, chunks, _, err = s.store.ReadCallPage(ctx, callID, afterSeq, bodyPageLimit)
		if err != nil {
			return domain.StoredCall{}, nil, err
		}
	}
	return call, chunks, nil
}

// waitRemoteStep waits for the next hint/resync/deadline tick, settling an
// overdue call on WaitDeadline. It returns false only when ctx is done.
func (s *Service) waitRemoteStep(ctx context.Context, sw *relayapp.StreamWaiter, wake, livenessWake <-chan struct{}, callID domain.CallID, execID domain.ExecutorID) bool {
	switch sw.Wait(ctx, wake, livenessWake) {
	case relayapp.WaitCtxDone:
		return false
	case relayapp.WaitDeadline:
		if _, serr := s.store.SettleOverdueCall(ctx, callID, s.clock.Now()); serr != nil && ctx.Err() == nil {
			s.log.WarnContext(ctx, "clientexec: settle overdue call", "call_id", callID, "executor_id", execID, "err", serr)
		}
	case relayapp.WaitWoken, relayapp.WaitExtra, relayapp.WaitResync:
	}
	return true
}

func (s *Service) cancelRemoteDetached(ctx context.Context, callID domain.CallID) {
	dctx, done := relayapp.DetachedContext(ctx, s.clock, cleanupTimeout)
	defer done()
	if _, err := s.store.ConfirmCancel(dctx, callID, s.clock.Now()); err != nil && !errors.Is(err, store.ErrNotFound) {
		s.log.WarnContext(dctx, "clientexec: cancel remote call", "call_id", callID, "err", err)
	}
}

// attributeRelayTimeout resolves timeout attribution for a remote call when
// ctx was canceled by the caller's own attempt timer (Observation.TimeoutCause).
// Sent=false (MaybeSent=false) is returned ONLY when ConfirmCancel proves the
// call was canceled or settled before dispatch (dispatched=0).
func (s *Service) attributeRelayTimeout(ctx context.Context, callID domain.CallID, headReceived bool, timeoutCause *atomic.Pointer[error], err error) error {
	isAttemptTimer := false
	if timeoutCause != nil {
		if tc := timeoutCause.Load(); tc != nil && *tc != nil && context.Cause(ctx) == *tc {
			isAttemptTimer = true
		}
	}
	if !isAttemptTimer {
		go s.cancelRemoteDetached(ctx, callID)
		if err != nil {
			return err
		}
		return ctx.Err()
	}

	dctx, done := relayapp.DetachedContext(ctx, s.clock, cleanupTimeout)
	defer done()
	res, cerr := s.store.ConfirmCancel(dctx, callID, s.clock.Now())
	if cerr != nil {
		if !errors.Is(cerr, store.ErrNotFound) {
			s.log.WarnContext(dctx, "clientexec: confirm cancel on timeout", "call_id", callID, "err", cerr)
		}
		if err != nil {
			return err
		}
		return ctx.Err()
	}
	if !headReceived && res.CanceledBeforeDispatch {
		return &domain.RelayError{
			Code:    "dispatch_timeout",
			Message: "call canceled before dispatch",
			Sent:    false,
			Timeout: true,
		}
	}
	if res.Ended {
		if classified := classifyStoredOutcome(res.Outcome, res.Dispatched || headReceived, res.ErrCode, res.ErrMessage); classified != nil {
			return classified
		}
	}
	return &domain.RelayError{
		Code:    "request_timeout",
		Message: "browser relay timed out after dispatch",
		Sent:    true,
		Timeout: true,
	}
}

func classifyStoredOutcome(outcome domain.CallOutcome, dispatched bool, errCode, errMsg string) error {
	switch outcome {
	case domain.OutcomeNone, domain.OutcomeOK:
		return nil
	case domain.OutcomeCallerLost:
		return &domain.RelayError{Code: "caller_lost", Message: errMsg, Sent: dispatched, CallerLost: true}
	case domain.OutcomeAbandoned:
		return &domain.RelayError{Code: "executor_disconnected", Message: errMsg, Sent: false, ExecutorLost: true}
	case domain.OutcomeExecutorLost:
		return &domain.RelayError{Code: "executor_disconnected", Message: errMsg, Sent: true, ExecutorLost: true}
	case domain.OutcomeTimedOut:
		return &domain.RelayError{Code: "request_timeout", Message: errMsg, Sent: dispatched, Timeout: true}
	case domain.OutcomeCancelled:
		return &domain.RelayError{Code: "canceled", Message: errMsg, Sent: dispatched}
	case domain.OutcomeFailed:
		re := classifyBrowserError(errCode, errMsg, dispatched)
		if !dispatched && re.Code == "decrypt_failed" {
			re.Sent = false
		}
		return re
	default:
		return &domain.RelayError{Code: "CLIENT_FETCH_FAILED", Message: errMsg, Sent: true}
	}
}
