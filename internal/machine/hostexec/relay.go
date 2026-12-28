//go:build darwin || linux || windows

package hostexec

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptrace"
	"sync/atomic"

	"github.com/mochyai/mochy/internal/machine/proto"
)

// The relay is restated from machine/domain (RelayRequest, RelayHead),
// which this package may not import; the relay tests in machine/app run
// it against hostexec and keep the two in step.
const (
	// maxRelays bounds the model requests in flight on this host.
	maxRelays = 128
	// maxRelayBuffer bounds the response bytes the server has not acked.
	// Reading the upstream pauses beyond it rather than dropping bytes,
	// which would corrupt the stream; the upstream then waits on TCP flow
	// control.
	maxRelayBuffer = 8 << 20
	// relayHeadBytes bounds the response headers, so the head fits in one
	// chunk.
	relayHeadBytes = 64 << 10
	relayRead      = 32 << 10
)

type relayRequest struct {
	Method string `json:"method"`
	URL    string `json:"url"`
}

// protoRelayWrote is the minimum negotiated protocol version under which the
// daemon emits an empty progress chunk before RelayHead once WroteRequest
// succeeds.
var protoRelayWrote = proto.Version{Major: 1, Minor: 4}

type relayHead struct {
	Status     int         `json:"status,omitempty"`
	Header     http.Header `json:"header,omitempty"`
	Err        string      `json:"err,omitempty"`
	Sent       bool        `json:"sent,omitempty"`
	Busy       bool        `json:"busy,omitempty"`
	ConnReused bool        `json:"conn_reused,omitempty"`
	ConnMs     *int64      `json:"conn_ms,omitempty"`
	WroteMs    *int64      `json:"wrote_ms,omitempty"`
	HeadMs     *int64      `json:"head_ms,omitempty"`
}

// relayTransport sends model requests through the environment's proxy
// settings (HTTPS_PROXY and friends). RoundTrip follows no redirect: the
// server bounded the request to its channel, and a redirect would leave
// it.
func relayTransport() http.RoundTripper {
	t := http.DefaultTransport.(*http.Transport).Clone()
	t.MaxResponseHeaderBytes = relayHeadBytes
	return t
}

// startRelay runs c as a relay unless maxRelays are in flight; e.mu is
// held.
func (e *Executor) startRelay(ctx context.Context, cl *call, c proto.Call) {
	if e.relays >= maxRelays {
		head, _ := json.Marshal(relayHead{Busy: true, Err: "too many model requests in flight on this computer"}) // fixed struct always marshals
		go e.finish(c.ID, head, proto.End{Outcome: proto.OutcomeFailed, Detail: "busy"})
		return
	}
	e.relays++
	cl.relay = true
	emitWrote := e.version.AtLeast(protoRelayWrote)
	go e.relay(ctx, c, emitWrote)
}

// relay sends the request once and streams the head, then the body as it
// is read, within maxRelayBuffer unacked bytes. Its slot is freed by
// finish, with the End.
func (e *Executor) relay(ctx context.Context, c proto.Call, emitWrote bool) {
	defer func() {
		if rec := recover(); rec != nil {
			e.finish(c.ID, nil, proto.End{
				Outcome: proto.OutcomeFailed,
				Detail:  fmt.Sprintf("hostexec relay panic: %v", rec),
			})
		}
	}()
	line, body, ok := bytes.Cut(c.Payload, []byte{'\n'})
	var r relayRequest
	if !ok || json.Unmarshal(line, &r) != nil {
		e.finish(c.ID, nil, proto.End{Outcome: proto.OutcomeFailed, Detail: "hostexec: relay payload"})
		return
	}
	startAt := e.clock.Now()
	msSince := func() int64 { return max(int64(0), e.clock.Now().Sub(startAt).Milliseconds()) }
	var (
		sent       atomic.Bool
		connReused atomic.Bool
		connMs     atomic.Int64
		wroteMs    atomic.Int64
		headMs     atomic.Int64
	)
	connMs.Store(-1)
	wroteMs.Store(-1)
	headMs.Store(-1)
	wroteCh := make(chan struct{}, 1)
	trace := &httptrace.ClientTrace{
		GotConn: func(info httptrace.GotConnInfo) {
			sent.Store(true)
			if connMs.CompareAndSwap(-1, msSince()) {
				connReused.Store(info.Reused)
			}
		},
		WroteRequest: func(info httptrace.WroteRequestInfo) {
			if info.Err != nil {
				return
			}
			wroteMs.CompareAndSwap(-1, msSince())
			// Never call blocking e.emit inside an httptrace callback; signal
			// the relay emitter without blocking.
			select {
			case wroteCh <- struct{}{}:
			default:
			}
		},
		GotFirstResponseByte: func() {
			headMs.CompareAndSwap(-1, msSince())
		},
	}
	req, err := http.NewRequestWithContext(httptrace.WithClientTrace(ctx, trace), r.Method, r.URL, bytes.NewReader(body))
	if err != nil {
		e.failRelay(ctx, c.ID, relayHead{Err: err.Error()})
		return
	}
	// Without GetBody the transport cannot resend the request on another
	// connection, which would be a second attempt.
	req.GetBody = nil
	req.Header = http.Header(c.Headers).Clone()
	if req.Header == nil {
		req.Header = http.Header{}
	}
	resp, err, stopped := e.roundTripRelay(ctx, c.ID, req, emitWrote, wroteCh)
	if stopped {
		e.finish(c.ID, nil, endOf(ctx, nil))
		return
	}
	diag := func(h relayHead) relayHead {
		h.ConnReused = connReused.Load()
		h.ConnMs = optMs(connMs.Load())
		h.WroteMs = optMs(wroteMs.Load())
		h.HeadMs = optMs(headMs.Load())
		return h
	}
	if err != nil {
		e.failRelay(ctx, c.ID, diag(relayHead{Err: err.Error(), Sent: sent.Load()}))
		return
	}
	defer resp.Body.Close()
	headMs.CompareAndSwap(-1, msSince())
	head, err := json.Marshal(diag(relayHead{Status: resp.StatusCode, Header: resp.Header}))
	if err != nil || len(head) > chunkBytes {
		e.failRelay(ctx, c.ID, diag(relayHead{Err: "response headers too large", Sent: true}))
		return
	}
	if !e.emit(ctx, c.ID, head) {
		e.finish(c.ID, nil, endOf(ctx, nil))
		return
	}
	buf := make([]byte, relayRead)
	for {
		n, err := resp.Body.Read(buf)
		if n > 0 && !e.emit(ctx, c.ID, bytes.Clone(buf[:n])) {
			e.finish(c.ID, nil, endOf(ctx, nil))
			return
		}
		if errors.Is(err, io.EOF) {
			e.finish(c.ID, nil, proto.End{Outcome: proto.OutcomeCompleted})
			return
		}
		if err != nil {
			e.finish(c.ID, nil, endOf(ctx, err))
			return
		}
	}
}

type rtResult struct {
	resp *http.Response
	err  error
}

// safeRoundTrip isolates panics from an injected or faulty RoundTripper so
// relay goroutines never crash the daemon and always release their slot.
func (e *Executor) safeRoundTrip(req *http.Request) (resp *http.Response, err error) {
	defer func() {
		if r := recover(); r != nil {
			resp = nil
			err = fmt.Errorf("hostexec: round trip panic: %v", r)
		}
	}()
	return e.http.RoundTrip(req)
}

// roundTripRelay executes RoundTrip and, when emitWrote is enabled, emits at
// most one empty progress chunk once WroteRequest(nil) signals — strictly
// before the caller emits RelayHead. If RoundTrip returns before any write
// completion signal (for example an early HTTP 413 response), no late empty
// chunk is ever emitted.
func (e *Executor) roundTripRelay(ctx context.Context, id string, req *http.Request, emitWrote bool, wroteCh <-chan struct{}) (*http.Response, error, bool) {
	if !emitWrote {
		resp, err := e.safeRoundTrip(req)
		return resp, err, false
	}
	rtCh := make(chan rtResult, 1)
	go func() {
		resp, err := e.safeRoundTrip(req)
		rtCh <- rtResult{resp: resp, err: err}
	}()
	var res rtResult
	select {
	case <-wroteCh:
		if !e.emit(ctx, id, nil) {
			res = <-rtCh
			if res.resp != nil {
				_ = res.resp.Body.Close()
			}
			return nil, nil, true
		}
		res = <-rtCh
	case res = <-rtCh:
		// If WroteRequest(nil) already fired before RoundTrip returned on a
		// fast connection, emit the progress chunk first so ordering stays
		// deterministic; on an early response (e.g. 413 before body finishes
		// writing), wroteCh is empty and skipped.
		select {
		case <-wroteCh:
			if !e.emit(ctx, id, nil) {
				if res.resp != nil {
					_ = res.resp.Body.Close()
				}
				return nil, nil, true
			}
		default:
		}
	}
	return res.resp, res.err, false
}

func optMs(v int64) *int64 {
	if v < 0 {
		return nil
	}
	return &v
}

// failRelay ends a relay that got no response: the head says why.
func (e *Executor) failRelay(ctx context.Context, id string, h relayHead) {
	if ctx.Err() != nil {
		e.finish(id, nil, endOf(ctx, nil))
		return
	}
	head, _ := json.Marshal(h) // fixed struct always marshals
	e.finish(id, head, proto.End{Outcome: proto.OutcomeFailed, Detail: h.Err})
}

// endOf is the End of a relay stopped by ctx, emit refusal, or broken off by err.
func endOf(ctx context.Context, err error) proto.End {
	switch {
	case errors.Is(ctx.Err(), context.DeadlineExceeded):
		return proto.End{Outcome: proto.OutcomeTimedOut}
	case ctx.Err() != nil || err == nil:
		return proto.End{Outcome: proto.OutcomeCancelled}
	}
	return proto.End{Outcome: proto.OutcomeFailed, Detail: "response broke off: " + err.Error()}
}

// emit queues data as the call's next chunk once the unacked bytes leave
// room for it; false when ctx ended or the call was dropped first.
func (e *Executor) emit(ctx context.Context, id string, data []byte) bool {
	for {
		e.mu.Lock()
		cl, ok := e.calls[id]
		if !ok || cl.dropped || e.closed {
			e.mu.Unlock()
			return false
		}
		if unacked(cl) == 0 || unacked(cl)+len(data) <= maxRelayBuffer {
			cl.next++
			ch := proto.Chunk{ID: id, Epoch: e.epoch, Seq: cl.next, Data: data}
			cl.unacked = append(cl.unacked, ch)
			if e.send != nil {
				e.send(ch)
			}
			e.mu.Unlock()
			return true
		}
		room := cl.roomCh()
		e.mu.Unlock()
		select {
		case <-room:
		case <-ctx.Done():
			return false
		}
	}
}

func unacked(cl *call) int {
	n := 0
	for _, ch := range cl.unacked {
		n += len(ch.Data)
	}
	return n
}

// roomCh is closed when acked bytes free room; e.mu is held.
func (cl *call) roomCh() <-chan struct{} {
	if cl.room == nil {
		cl.room = make(chan struct{})
	}
	return cl.room
}

// freed wakes a relay waiting for room; e.mu is held.
func (cl *call) freed() {
	if cl.room != nil {
		close(cl.room)
		cl.room = nil
	}
}
