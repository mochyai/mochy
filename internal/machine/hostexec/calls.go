//go:build darwin || linux || windows

package hostexec

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/mochyai/mochy/internal/machine/proto"
)

// chunkBytes bounds one body chunk, under the server's chunk limit. Default
// reads are capped (maxRead) so their replies fit in one chunk; opt-in large
// fs.read replies span multiple chunks.
const chunkBytes = 192 << 10

// keepDone is how long an acked, finished call is remembered for dedup.
const keepDone = 10 * time.Minute

// Call runs c unless its ID is known: a repeated ID starts nothing, and
// its body is resent on the next Attach until acked.
func (e *Executor) Call(c proto.Call) {
	var l callLog
	if e.logCalls { // decoded before the lock: a write's payload can be large
		l = newCallLog(c)
		l.start = time.Now()
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.closed {
		return
	}
	e.gc()
	if _, ok := e.calls[c.ID]; ok {
		return
	}
	ctx, cancel := context.WithTimeout(e.ctx, time.Duration(c.TimeoutMS)*time.Millisecond)
	cl := &call{id: c.ID, cancel: cancel, log: l}
	e.calls[c.ID] = cl
	if c.Kind == OpHTTPRelay {
		e.startRelay(ctx, cl, c)
		return
	}
	go e.run(ctx, c)
}

// Cancel stops a running call; it then ends Cancelled.
func (e *Executor) Cancel(id string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if cl, ok := e.calls[id]; ok && cl.doneAt.IsZero() {
		cl.cancelled = true
		cl.cancel()
	}
}

// Ack forgets the chunks of a.ID up to a.Seq; Drop forgets all of them and
// cancels the call. An ack arriving on a superseded connection (epoch) is
// ignored: the attached one still has to deliver what it resent.
func (e *Executor) Ack(epoch int64, a proto.Ack) {
	e.mu.Lock()
	defer e.mu.Unlock()
	cl, ok := e.calls[a.ID]
	if !ok || epoch != e.epoch {
		return
	}
	if a.Drop {
		cl.dropped, cl.unacked = true, nil
		cl.cancel()
		return
	}
	n := 0
	for n < len(cl.unacked) && cl.unacked[n].Seq <= a.Seq {
		n++
	}
	clear(cl.unacked[:n])
	cl.unacked = cl.unacked[n:]
	if len(cl.unacked) == 0 {
		cl.unacked = nil
	}
	cl.freed()
}

func (e *Executor) run(ctx context.Context, c proto.Call) {
	defer func() {
		if rec := recover(); rec != nil {
			e.finishCall(c.ID, nil, proto.End{
				Outcome: proto.OutcomeFailed,
				Detail:  fmt.Sprintf("hostexec panic: %v", rec),
			}, nil)
		}
	}()
	if c.Kind == OpFSWalk {
		if timeout := time.Duration(c.TimeoutMS) * time.Millisecond; timeout > 2*walkDeadlineMargin {
			softCtx, softCancel := context.WithTimeout(ctx, timeout-walkDeadlineMargin)
			defer softCancel()
			ctx = withWalkSoftCtx(ctx, softCtx)
		}
	}
	ctx = withCallID(ctx, c.ID)
	res, isRaw, err := e.dispatch(ctx, c.Kind, c.Payload)
	var body []byte
	end := proto.End{Outcome: proto.OutcomeCompleted}
	var re *Error
	switch {
	case err == nil && isRaw:
		body = res
	case err == nil:
		body, err = json.Marshal(Reply{Result: json.RawMessage(res)})
	case errors.As(err, &re):
		body, err = json.Marshal(Reply{Err: re})
	}
	switch {
	case err == nil:
	case errors.Is(err, context.DeadlineExceeded):
		end = proto.End{Outcome: proto.OutcomeTimedOut}
	case errors.Is(err, context.Canceled):
		end = proto.End{Outcome: proto.OutcomeCancelled}
	default:
		end, body = proto.End{Outcome: proto.OutcomeFailed, Detail: err.Error()}, nil
	}
	e.finishCall(c.ID, body, end, re)
}

// finish ends a call that the host did not refuse.
func (e *Executor) finish(id string, body []byte, end proto.End) {
	e.finishCall(id, body, end, nil)
}

// finishCall ends the call, then logs it outside the lock: a stalled log
// stream must not hold up the other calls.
func (e *Executor) finishCall(id string, body []byte, end proto.End, refused *Error) {
	if l := e.endCall(id, body, end); l.op != "" {
		e.logCall(l, time.Since(l.start), end, refused)
	}
}

// endCall queues the body and its End for the connection and hands back the
// call's log entry. A relay's slot is freed in the same critical section,
// so a call started once the End is seen finds the slot free.
func (e *Executor) endCall(id string, body []byte, end proto.End) callLog {
	e.mu.Lock()
	defer e.mu.Unlock()
	cl, ok := e.calls[id]
	if !ok {
		return callLog{}
	}
	l := cl.log
	cl.cancel()
	cl.doneAt = time.Now()
	if cl.relay {
		cl.relay = false
		e.relays--
	}
	if cl.dropped || e.closed {
		return l
	}
	for {
		n := min(len(body), chunkBytes)
		cl.next++
		ch := proto.Chunk{ID: id, Epoch: e.epoch, Seq: cl.next, Data: body[:n]}
		body = body[n:]
		if len(body) == 0 {
			ch.End = &end
		}
		cl.unacked = append(cl.unacked, ch)
		if e.send != nil {
			e.send(ch)
		}
		if ch.End != nil {
			return l
		}
	}
}

// gc forgets finished, fully acked calls past keepDone; e.mu must be held.
func (e *Executor) gc() {
	for id, cl := range e.calls {
		if !cl.doneAt.IsZero() && len(cl.unacked) == 0 && time.Since(cl.doneAt) > keepDone {
			delete(e.calls, id)
		}
	}
}
