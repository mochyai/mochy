package httpkit

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"sync"
	"time"

	"github.com/mochyai/mochy/internal/kernel"
)

// Keepalive is the comment-frame interval of the streams the client
// watches: some client network paths hold the tail of a response until more
// bytes follow, so send a heartbeat even when no events arrive.
const Keepalive = 2 * time.Second

// WriteTimeout bounds each frame, so a stalled client ends its stream.
const WriteTimeout = 10 * time.Second

// ErrWrite wraps a failed frame write: the client is gone or stalled, and
// nothing is lost by stopping.
var ErrWrite = errors.New("sse: write failed")

const keepaliveFrame = ": keepalive\n\n"

// SSE writes the frames of one server-sent events stream, whole and in
// order, from the stream's loop and its keepalive alike. The first failed
// write ends the stream: its Context ends and every later frame returns the
// same error.
type SSE struct {
	mu     sync.Mutex
	w      io.Writer
	rc     *http.ResponseController
	clk    kernel.Clock
	err    error
	ctx    context.Context
	cancel context.CancelCauseFunc
}

// StartSSE sends the event-stream headers and a 200 and flushes them, so the
// client sees the stream open before the first frame. The flush is an empty
// first frame, under the same deadline: a client that stalls from the start
// ends the stream too. The stream lives in ctx, the request's.
func StartSSE(ctx context.Context, w http.ResponseWriter, clk kernel.Clock) *SSE {
	h := w.Header()
	h.Set("Content-Type", "text/event-stream")
	h.Set("Cache-Control", "no-cache")
	h.Set("Connection", "keep-alive")
	h.Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)
	s := &SSE{w: w, rc: http.NewResponseController(w), clk: clk}
	s.ctx, s.cancel = context.WithCancelCause(ctx)
	s.Frame(nil) // a failure ends Context and every later frame returns it
	return s
}

// Frame writes b, one or more whole SSE frames, within WriteTimeout and
// flushes it; an empty b only flushes. A failure wraps ErrWrite.
func (s *SSE) Frame(b []byte) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.err != nil {
		return s.err
	}
	if err := s.rc.SetWriteDeadline(s.clk.Now().Add(WriteTimeout)); err != nil && !errors.Is(err, http.ErrNotSupported) {
		return s.fail(err)
	}
	if len(b) > 0 {
		if _, err := s.w.Write(b); err != nil {
			return s.fail(err)
		}
	}
	if err := s.rc.Flush(); err != nil && !errors.Is(err, http.ErrNotSupported) {
		return s.fail(err)
	}
	return nil
}

// Event writes one named event carrying data, which holds no newline.
func (s *SSE) Event(name string, data []byte) error {
	b := make([]byte, 0, len("event: \ndata: \n\n")+len(name)+len(data))
	b = append(b, "event: "...)
	b = append(b, name...)
	b = append(b, "\ndata: "...)
	b = append(b, data...)
	b = append(b, "\n\n"...)
	return s.Frame(b)
}

// Context ends with the request or at the first failed write, whose error
// is its cause. A stream's loop waits on it whatever else it blocks on, so
// a failed keepalive ends an idle stream too. Frames written after the
// request ends still go out, until one fails.
func (s *SSE) Context() context.Context { return s.ctx }

// Keepalive writes a comment frame every interval until the stream's
// Context ends or stop is called; stop waits for the loop to end. A
// non-positive interval disables keepalives and returns a no-op stop.
func (s *SSE) Keepalive(every time.Duration) (stop func()) {
	if every <= 0 {
		return func() {}
	}
	ctx, cancel := context.WithCancel(s.ctx)
	ended := make(chan struct{})
	go func() {
		defer close(ended)
		t := time.NewTicker(every)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				if s.Frame([]byte(keepaliveFrame)) != nil {
					return
				}
			}
		}
	}()
	return func() { cancel(); <-ended }
}

// fail records the stream's end; s.mu is held.
func (s *SSE) fail(err error) error {
	s.err = fmt.Errorf("%w: %w", ErrWrite, err)
	s.cancel(s.err)
	return s.err
}
