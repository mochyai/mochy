package app

import (
	"context"
	"errors"
	"sync"

	"github.com/mochyai/mochy/internal/clientexec/domain"
	"github.com/mochyai/mochy/internal/kernel"
	relayapp "github.com/mochyai/mochy/internal/relay/app"
	"github.com/mochyai/mochy/internal/store"
)

type headResult struct {
	head domain.ResponseHead
	err  error
}

type remoteItem struct {
	head    *domain.ResponseHead
	chunk   []byte
	end     bool
	outcome domain.CallOutcome
	errCode string
	errMsg  string
}

func sizeOfRemoteItem(it remoteItem) int64 {
	return int64(len(it.chunk))
}

type callSink struct {
	callID domain.CallID
	execID domain.ExecutorID
	caller kernel.LeaseRef

	// local fast path state (unused for store-backed remote calls)
	headOnce   sync.Once
	headCh     chan headResult
	queue      *byteQueue
	cancelConn func()

	// store-backed remote relay sink
	remote    bool
	svc       *Service
	ls        *localSession
	callCtx   context.Context
	cancel    context.CancelFunc
	coalescer *relayapp.Coalescer[remoteItem]
	remoteMu  sync.Mutex
	seenChunk bool
	nextSeq   kernel.Seq
	failed    bool
	aborted   bool
}

func newLocalSink(callID domain.CallID, execID domain.ExecutorID, caller kernel.LeaseRef, cancelConn func()) *callSink {
	return &callSink{
		callID:     callID,
		execID:     execID,
		caller:     caller,
		headCh:     make(chan headResult, 1),
		queue:      newByteQueue(maxLocalQueueBytes),
		cancelConn: cancelConn,
	}
}

func newRemoteSink(svc *Service, ls *localSession, callID domain.CallID, caller kernel.LeaseRef, callCtx context.Context, cancel context.CancelFunc) *callSink {
	s := &callSink{
		remote:  true,
		callID:  callID,
		execID:  ls.id,
		caller:  caller,
		svc:     svc,
		ls:      ls,
		callCtx: callCtx,
		cancel:  cancel,
	}
	s.coalescer = relayapp.NewCoalescer(
		svc.clock,
		coalescerWindow,
		coalescerMaxItems,
		coalescerMaxBytes,
		sizeOfRemoteItem,
		s.flushRemoteBatch,
	)
	return s
}

func (c *callSink) deliverHead(h domain.ResponseHead) {
	if c.remote {
		hc := domain.ResponseHead{Status: h.Status, Header: h.Header.Clone()}
		if err := c.coalescer.Submit(remoteItem{head: &hc}, true); err != nil {
			c.onCoalescerErr(err)
		}
		return
	}
	c.headOnce.Do(func() {
		c.headCh <- headResult{head: h}
	})
}

func (c *callSink) deliverChunk(data []byte) {
	if c.remote {
		cp := append([]byte(nil), data...)
		c.remoteMu.Lock()
		first := !c.seenChunk
		c.seenChunk = true
		c.remoteMu.Unlock()
		if err := c.coalescer.Submit(remoteItem{chunk: cp}, first); err != nil {
			c.onCoalescerErr(err)
		}
		return
	}
	overflow, accepted := c.queue.Push(data)
	if overflow {
		if c.cancelConn != nil {
			c.cancelConn()
		}
		return
	}
	_ = accepted // queue already closed when false
}

func (c *callSink) deliverEnd() {
	if c.remote {
		if err := c.coalescer.Submit(remoteItem{end: true, outcome: domain.OutcomeOK}, true); err != nil {
			c.onCoalescerErr(err)
		}
		if err := c.coalescer.Close(); err != nil {
			c.onCoalescerErr(err)
		}
		c.cancel()
		return
	}
	c.headOnce.Do(func() {
		c.headCh <- headResult{err: &domain.RelayError{
			Code:    "protocol_error",
			Message: "response ended before status head",
			Sent:    true,
		}}
	})
	c.queue.Close()
}

func (c *callSink) deliverBrowserError(code, message string) {
	if c.remote {
		if err := c.coalescer.Submit(remoteItem{
			end:     true,
			outcome: domain.OutcomeFailed,
			errCode: code,
			errMsg:  message,
		}, true); err != nil {
			c.onCoalescerErr(err)
		}
		if err := c.coalescer.Close(); err != nil {
			c.onCoalescerErr(err)
		}
		c.cancel()
		return
	}
	c.deliverLocalError(classifyBrowserError(code, message, true))
}

func (c *callSink) deliverLocalError(err error) {
	deliveredHead := false
	c.headOnce.Do(func() {
		c.headCh <- headResult{err: err}
		deliveredHead = true
	})
	if !deliveredHead {
		c.queue.Fail(err)
	} else {
		c.queue.Close()
	}
}

func (c *callSink) abortRemote() {
	c.remoteMu.Lock()
	c.aborted = true
	c.remoteMu.Unlock()
	c.cancel()
	if c.coalescer != nil {
		if err := c.coalescer.Close(); err != nil {
			c.svc.log.DebugContext(c.callCtx, "clientexec: coalescer close on abort", "call_id", c.callID, "err", err)
		}
	}
}

func (c *callSink) onCoalescerErr(err error) {
	c.remoteMu.Lock()
	if c.aborted || c.failed {
		c.remoteMu.Unlock()
		return
	}
	c.failed = true
	c.remoteMu.Unlock()
	c.svc.removeCall(c.ls, c.callID)
	c.ls.conn.CancelCall(c.callID)
	c.cancel()
	c.svc.log.WarnContext(c.callCtx, "clientexec: remote stream write failed", "call_id", c.callID, "err", err)
}

func (c *callSink) flushRemoteBatch(batch []remoteItem) error {
	c.remoteMu.Lock()
	aborted := c.aborted
	seq := c.nextSeq
	c.remoteMu.Unlock()
	if aborted {
		return context.Canceled
	}

	var (
		head   *domain.ResponseHead
		chunks [][]byte
		endIt  *remoteItem
	)
	for i := range batch {
		it := &batch[i]
		if it.head != nil {
			head = it.head
		}
		if len(it.chunk) > 0 {
			chunks = append(chunks, it.chunk)
		}
		if it.end {
			endIt = it
		}
	}

	ctx := c.callCtx
	if head != nil {
		callerLost, canceled, err := c.svc.store.WriteResponseHead(
			ctx, c.callID, c.ls.leaseRef(), c.caller, head.Status, head.Header, c.svc.clock.Now(),
		)
		if err != nil {
			return c.failClosed(err)
		}
		if callerLost || canceled {
			c.stopBrowserCall()
			return domain.ErrCallerLost
		}
	}

	if endIt != nil {
		callerLost, canceled, err := c.svc.store.FinishCall(
			ctx, c.callID, c.ls.leaseRef(), c.caller, seq, chunks,
			endIt.outcome, endIt.errCode, endIt.errMsg, c.svc.clock.Now(),
		)
		if err != nil {
			return c.failClosed(err)
		}
		if callerLost || canceled {
			c.stopBrowserCall()
			return domain.ErrCallerLost
		}
		c.remoteMu.Lock()
		c.nextSeq = seq + kernel.Seq(len(chunks))
		c.remoteMu.Unlock()
		return nil
	}

	if len(chunks) > 0 {
		nextSeq, callerLost, canceled, err := c.svc.store.AppendChunks(
			ctx, c.callID, c.ls.leaseRef(), c.caller, seq, chunks, c.svc.clock.Now(),
		)
		if err != nil {
			return c.failClosed(err)
		}
		if callerLost || canceled {
			c.stopBrowserCall()
			return domain.ErrCallerLost
		}
		c.remoteMu.Lock()
		c.nextSeq = nextSeq
		c.remoteMu.Unlock()
	}
	return nil
}

func (c *callSink) stopBrowserCall() {
	c.svc.removeCall(c.ls, c.callID)
	c.ls.conn.CancelCall(c.callID)
	c.cancel()
}

// failClosed cancels the browser fetch and attempts a terminal failure record
// in storage whenever a coalesced DB write fails, so chunks are never silently
// dropped. When the call was already aborted by Detach/Revoke/CallerLost/Cancel,
// skip FinishCall so we never overwrite the authoritative terminal outcome.
func (c *callSink) failClosed(writeErr error) error {
	c.remoteMu.Lock()
	if c.aborted {
		c.remoteMu.Unlock()
		return writeErr
	}
	c.failed = true
	c.remoteMu.Unlock()
	c.svc.removeCall(c.ls, c.callID)
	c.ls.conn.CancelCall(c.callID)
	if !errors.Is(writeErr, store.ErrLeaseLost) {
		cleanCtx, cleanCancel := relayapp.DetachedContext(c.callCtx, c.svc.clock, cleanupTimeout)
		defer cleanCancel()
		if _, _, ferr := c.svc.store.FinishCall(
			cleanCtx, c.callID, c.ls.leaseRef(), kernel.LeaseRef{}, 0, nil,
			domain.OutcomeFailed, "relay_write_failed", writeErr.Error(), c.svc.clock.Now(),
		); ferr != nil && !errors.Is(ferr, store.ErrLeaseLost) {
			c.svc.log.WarnContext(cleanCtx, "clientexec: record fail-closed error", "call_id", c.callID, "err", ferr)
		}
	}
	c.cancel()
	return writeErr
}
