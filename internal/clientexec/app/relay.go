package app

import (
	"context"
	"errors"
	"fmt"
	"sync"

	"github.com/mochyai/mochy/internal/clientexec/domain"
	"github.com/mochyai/mochy/internal/kernel"
)

type chunkEvent struct {
	data []byte
	err  error
	eof  bool
}

type callSink struct {
	// local fast path state (unused for store-backed remote calls)
	headOnce    sync.Once
	headCh      chan headResult
	qMu         sync.Mutex
	queue       []chunkEvent
	queuedBytes int
	qClosed     bool
	wake        chan struct{}
	done        chan struct{}
	doneOnce    sync.Once
	cancelConn  func()

	// store-backed remote relay sink
	remote   bool
	remoteMu sync.Mutex
	nextSeq  int64
	callID   domain.CallID
	execID   domain.ExecutorID
	svc      *Service
	callCtx  context.Context
	cancel   context.CancelFunc
}

type headResult struct {
	head domain.ResponseHead
	err  error
}

func (c *callSink) signalWake() {
	select {
	case c.wake <- struct{}{}:
	default:
	}
}

func (c *callSink) pushLocal(ev chunkEvent) {
	var cancelFn func()
	c.qMu.Lock()
	if c.qClosed {
		c.qMu.Unlock()
		return
	}
	if len(ev.data) > 0 {
		if c.queuedBytes+len(ev.data) > maxLocalQueueBytes {
			c.queue = append(c.queue, chunkEvent{err: &domain.RelayError{
				Code:    "buffer_overflow",
				Message: "local response stream buffer exceeded",
				Sent:    true,
			}})
			c.qClosed = true
			cancelFn = c.cancelConn
			c.qMu.Unlock()
			c.signalWake()
			if cancelFn != nil {
				cancelFn()
			}
			return
		}
		c.queuedBytes += len(ev.data)
	}
	c.queue = append(c.queue, ev)
	if ev.eof || ev.err != nil {
		c.qClosed = true
	}
	c.qMu.Unlock()
	c.signalWake()
}

func (c *callSink) popLocal() (chunkEvent, bool) {
	c.qMu.Lock()
	defer c.qMu.Unlock()
	if len(c.queue) == 0 {
		return chunkEvent{}, false
	}
	ev := c.queue[0]
	c.queue[0] = chunkEvent{}
	c.queue = c.queue[1:]
	if len(c.queue) == 0 {
		c.queue = nil
	}
	c.queuedBytes -= len(ev.data)
	return ev, true
}

func (c *callSink) finishDone() {
	c.doneOnce.Do(func() {
		c.qMu.Lock()
		c.qClosed = true
		c.qMu.Unlock()
		if c.done != nil {
			close(c.done)
		}
		if c.cancel != nil {
			c.cancel()
		}
	})
}

func (c *callSink) deliverHead(h domain.ResponseHead) {
	if c.remote {
		c.remoteMu.Lock()
		defer c.remoteMu.Unlock()
		if err := c.svc.store.WriteResponseHead(c.callCtx, c.callID, h.Status, h.Header, c.svc.clock.Now()); err != nil {
			c.svc.log.WarnContext(c.callCtx, "clientexec: write remote response head", "call_id", c.callID, "err", err)
		}
		return
	}
	c.headOnce.Do(func() {
		c.headCh <- headResult{head: h}
	})
}

func (c *callSink) deliverChunk(data []byte) {
	cp := append([]byte(nil), data...)
	if c.remote {
		c.remoteMu.Lock()
		defer c.remoteMu.Unlock()
		c.nextSeq++
		seq := c.nextSeq
		if err := c.svc.store.AppendChunk(c.callCtx, c.callID, seq, cp); err != nil {
			c.svc.log.WarnContext(c.callCtx, "clientexec: append remote chunk", "call_id", c.callID, "err", err)
		}
		return
	}
	c.pushLocal(chunkEvent{data: cp})
}

func (c *callSink) deliverEnd() {
	if c.remote {
		c.remoteMu.Lock()
		defer c.remoteMu.Unlock()
		if err := c.svc.store.FinishCall(c.callCtx, c.callID, c.execID, domain.CallDone, "", "", c.svc.clock.Now()); err != nil {
			c.svc.log.WarnContext(c.callCtx, "clientexec: finish remote call", "call_id", c.callID, "err", err)
		}
		c.finishDone()
		return
	}
	c.headOnce.Do(func() {
		c.headCh <- headResult{err: &domain.RelayError{
			Code:    "protocol_error",
			Message: "response ended before status head",
			Sent:    true,
		}}
	})
	c.pushLocal(chunkEvent{eof: true})
	c.finishDone()
}

func (c *callSink) deliverError(ctx context.Context, err error) {
	if c.remote {
		c.remoteMu.Lock()
		defer c.remoteMu.Unlock()
		code, msg := "CLIENT_FETCH_FAILED", err.Error()
		var re *domain.RelayError
		if errors.As(err, &re) {
			code, msg = re.Code, re.Message
		}
		if ferr := c.svc.store.FinishCall(ctx, c.callID, c.execID, domain.CallFailed, code, msg, c.svc.clock.Now()); ferr != nil {
			c.svc.log.WarnContext(ctx, "clientexec: record remote call error", "call_id", c.callID, "err", ferr)
		}
		c.finishDone()
		return
	}
	deliveredHead := false
	c.headOnce.Do(func() {
		c.headCh <- headResult{err: err}
		deliveredHead = true
	})
	if !deliveredHead {
		c.pushLocal(chunkEvent{err: err})
	}
	c.finishDone()
}

// Relay executes spec through one of owner's active browser executors, using
// the local in-process WebSocket fast path when connected to this replica and
// falling back to the AEAD-sealed store relay otherwise.
func (s *Service) Relay(ctx context.Context, owner kernel.OwnerID, spec domain.CallSpec) (*Relayed, error) {
	if owner == "" {
		return nil, &domain.RelayError{Code: "no_executor", Message: "missing owner", NoExecutor: true}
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

	if sess, busy := s.pickLocalSession(owner); sess != nil {
		return s.relayLocal(ctx, sess, callID, spec)
	} else if busy {
		return nil, &domain.RelayError{Code: "executor_busy", Message: "browser executor busy", Busy: true}
	}

	return s.relayRemote(ctx, owner, callID, spec)
}

func (s *Service) pickLocalSession(owner kernel.OwnerID) (picked *localSession, sawBusy bool) {
	s.mu.Lock()
	ids := append([]domain.ExecutorID(nil), s.byOwner[owner]...)
	sessions := make([]*localSession, 0, len(ids))
	for i := len(ids) - 1; i >= 0; i-- {
		if sess := s.sessions[ids[i]]; sess != nil {
			sessions = append(sessions, sess)
		}
	}
	s.mu.Unlock()

	for _, sess := range sessions {
		sess.mu.Lock()
		closed := sess.closed
		count := len(sess.active)
		maxConc := sess.maxConc
		sess.mu.Unlock()
		if closed {
			continue
		}
		if count < maxConc {
			return sess, false
		}
		sawBusy = true
	}
	return nil, sawBusy
}

func (s *Service) relayLocal(ctx context.Context, sess *localSession, callID domain.CallID, spec domain.CallSpec) (*Relayed, error) {
	sink := &callSink{
		headCh:     make(chan headResult, 1),
		wake:       make(chan struct{}, 1),
		done:       make(chan struct{}),
		cancelConn: func() { sess.conn.CancelCall(callID) },
	}
	sess.mu.Lock()
	if sess.closed {
		sess.mu.Unlock()
		return nil, &domain.RelayError{Code: "no_executor", Message: "browser executor closed", NoExecutor: true}
	}
	if len(sess.active) >= sess.maxConc {
		sess.mu.Unlock()
		return nil, &domain.RelayError{Code: "executor_busy", Message: "browser executor busy", Busy: true}
	}
	sess.active[callID] = sink
	sess.mu.Unlock()

	if err := sess.conn.SendCall(ctx, callID, spec); err != nil {
		s.removeCall(sess, callID)
		sink.finishDone()
		return nil, &domain.RelayError{Code: "executor_disconnected", Message: err.Error(), Sent: false, ExecutorLost: true}
	}

	var head domain.ResponseHead
	select {
	case res := <-sink.headCh:
		if res.err != nil {
			s.removeCall(sess, callID)
			sink.finishDone()
			return nil, res.err
		}
		head = res.head
	case <-ctx.Done():
		s.removeCall(sess, callID)
		sink.finishDone()
		sess.conn.CancelCall(callID)
		return nil, ctx.Err()
	}

	body := func(yield func([]byte, error) bool) {
		defer func() {
			s.removeCall(sess, callID)
			sink.finishDone()
		}()
		for {
			if ev, ok := sink.popLocal(); ok {
				if ev.eof {
					return
				}
				if ev.err != nil {
					yield(nil, ev.err)
					return
				}
				if !yield(ev.data, nil) {
					sess.conn.CancelCall(callID)
					return
				}
				continue
			}
			select {
			case <-sink.wake:
			case <-sink.done:
				// Drain all remaining queued chunks and any terminal error/EOF
				// pushed before finishDone closed done.
				for {
					ev, ok := sink.popLocal()
					if !ok || ev.eof {
						return
					}
					if ev.err != nil {
						yield(nil, ev.err)
						return
					}
					if !yield(ev.data, nil) {
						return
					}
				}
			case <-ctx.Done():
				sess.conn.CancelCall(callID)
				yield(nil, ctx.Err())
				return
			}
		}
	}
	return &Relayed{Status: head.Status, Header: head.Header, Body: body}, nil
}

func (s *Service) relayRemote(ctx context.Context, owner kernel.OwnerID, callID domain.CallID, spec domain.CallSpec) (*Relayed, error) {
	now := s.clock.Now()
	leases, err := s.store.ActiveLeases(ctx, owner, now)
	if err != nil {
		return nil, err
	}
	if len(leases) == 0 {
		return nil, &domain.RelayError{Code: "no_executor", Message: "no active browser executor", NoExecutor: true}
	}
	execID := leases[0].ExecutorID
	sealed, err := s.sealer.Seal(string(callID), spec.Header)
	if err != nil {
		return nil, fmt.Errorf("clientexec/app: seal headers: %w", err)
	}
	stored := domain.StoredCall{
		ID:             callID,
		ExecutorID:     execID,
		Owner:          owner,
		Method:         spec.Method,
		URL:            spec.URL,
		AllowedBaseURL: spec.AllowedBaseURL,
		SealedHeaders:  domain.SealedHeaders(sealed),
		Body:           spec.Body,
		TimeoutMs:      spec.Timeout.Milliseconds(),
		State:          domain.CallPending,
		CreatedAt:      now,
		UpdatedAt:      now,
	}
	if err := s.store.EnqueueCall(ctx, stored); err != nil {
		return nil, err
	}

	wake, unsub := s.store.WatchCall(ctx, callID)
	var (
		head      domain.ResponseHead
		preChunks []domain.ResponseChunk
		terminal  domain.CallState
		termErr   error
	)
	for {
		call, chunks, rerr := s.store.ReadCall(ctx, callID, 0)
		if rerr != nil {
			unsub()
			return nil, rerr
		}
		if call.StatusCode > 0 {
			head = domain.ResponseHead{Status: call.StatusCode, Header: call.RespHeader}
			preChunks = chunks
			if call.State.Terminal() {
				terminal = call.State
				if call.State == domain.CallFailed {
					termErr = classifyBrowserError(call.ErrCode, call.ErrMessage)
				} else if call.State == domain.CallCanceled {
					termErr = &domain.RelayError{Code: "canceled", Message: "call canceled", Sent: true}
				}
			}
			break
		}
		if call.State.Terminal() {
			unsub()
			if call.State == domain.CallFailed {
				return nil, classifyBrowserError(call.ErrCode, call.ErrMessage)
			}
			return nil, &domain.RelayError{Code: "canceled", Message: "call canceled before response", Sent: call.State != domain.CallPending}
		}
		timer := s.clock.NewTimer(remotePollInterval)
		select {
		case <-ctx.Done():
			timer.Stop()
			unsub()
			if ferr := s.store.FinishCall(ctx, callID, execID, domain.CallCanceled, "canceled", "", s.clock.Now()); ferr != nil {
				s.log.WarnContext(ctx, "clientexec: cancel remote call", "call_id", callID, "err", ferr)
			}
			return nil, ctx.Err()
		case <-wake:
			timer.Stop()
		case <-timer.C():
		}
	}

	body := func(yield func([]byte, error) bool) {
		defer unsub()
		cancelRemote := func() {
			if err := s.store.FinishCall(ctx, callID, execID, domain.CallCanceled, "canceled", "", s.clock.Now()); err != nil {
				s.log.WarnContext(ctx, "clientexec: cancel remote call", "call_id", callID, "err", err)
			}
		}
		var lastSeq int64
		for _, ch := range preChunks {
			lastSeq = ch.Seq
			if !yield(ch.Data, nil) {
				cancelRemote()
				return
			}
		}
		if terminal != "" {
			if termErr != nil {
				yield(nil, termErr)
			}
			return
		}
		for {
			call, chunks, rerr := s.store.ReadCall(ctx, callID, lastSeq)
			if rerr != nil {
				yield(nil, rerr)
				return
			}
			for _, ch := range chunks {
				lastSeq = ch.Seq
				if !yield(ch.Data, nil) {
					cancelRemote()
					return
				}
			}
			if call.State.Terminal() {
				if call.State == domain.CallFailed {
					yield(nil, classifyBrowserError(call.ErrCode, call.ErrMessage))
				} else if call.State == domain.CallCanceled {
					yield(nil, &domain.RelayError{Code: "canceled", Message: "call canceled", Sent: true})
				}
				return
			}
			timer := s.clock.NewTimer(remotePollInterval)
			select {
			case <-ctx.Done():
				timer.Stop()
				cancelRemote()
				yield(nil, ctx.Err())
				return
			case <-wake:
				timer.Stop()
			case <-timer.C():
			}
		}
	}
	return &Relayed{Status: head.Status, Header: head.Header, Body: body}, nil
}
