package httpkit_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/mochyai/mochy/internal/httpkit"
	"github.com/mochyai/mochy/internal/kernel/wallclock"
	"github.com/mochyai/mochy/internal/testkit/logicalclock"
)

// conn is a ResponseWriter whose deadline, write and flush can fail; it
// records every deadline set, the one in force at each flush and every byte
// written.
type conn struct {
	mu        sync.Mutex
	header    http.Header
	code      int
	body      strings.Builder
	flushes   int
	deadlines []time.Time
	// flushDeadlines is the deadline in force at each flush, zero for none.
	flushDeadlines []time.Time

	deadlineErr, writeErr, flushErr error
	// failWrite, when set, decides per write whether it fails.
	failWrite func(b []byte) bool
}

func newConn() *conn { return &conn{header: http.Header{}} }

func (c *conn) Header() http.Header { return c.header }
func (c *conn) WriteHeader(code int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.code = code
}

func (c *conn) Write(b []byte) (int, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.writeErr != nil || c.failWrite != nil && c.failWrite(b) {
		return 0, errors.New("broken pipe")
	}
	return c.body.Write(b)
}

func (c *conn) FlushError() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.flushes++
	var d time.Time
	if n := len(c.deadlines); n > 0 {
		d = c.deadlines[n-1]
	}
	c.flushDeadlines = append(c.flushDeadlines, d)
	return c.flushErr
}

func (c *conn) SetWriteDeadline(t time.Time) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.deadlines = append(c.deadlines, t)
	return c.deadlineErr
}

func (c *conn) written() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.body.String()
}

var t0 = time.Date(2026, 12, 10, 8, 0, 0, 0, time.UTC)

// StartSSE sends the event-stream headers and a 200 and flushes them before
// any frame.
func TestStartSSEHeaders(t *testing.T) {
	c := newConn()
	httpkit.StartSSE(t.Context(), c, logicalclock.New(t0))
	for k, v := range map[string]string{"Content-Type": "text/event-stream", "Cache-Control": "no-cache",
		"Connection": "keep-alive", "X-Accel-Buffering": "no"} {
		if got := c.header.Get(k); got != v {
			t.Fatalf("%s = %q, want %q", k, got, v)
		}
	}
	if c.code != http.StatusOK || c.flushes != 1 || c.written() != "" {
		t.Fatalf("code %d flushes %d body %q, want 200, 1 flush, nothing written", c.code, c.flushes, c.written())
	}
	if len(c.flushDeadlines) != 1 || !c.flushDeadlines[0].Equal(t0.Add(httpkit.WriteTimeout)) {
		t.Fatalf("deadline at the header flush %v, want %v", c.flushDeadlines, t0.Add(httpkit.WriteTimeout))
	}
}

// The header flush and every frame are written under a deadline
// WriteTimeout past the clock's now, then flushed.
func TestFrameDeadlineFromClock(t *testing.T) {
	c := newConn()
	clk := logicalclock.New(t0)
	s := httpkit.StartSSE(t.Context(), c, clk)
	if err := s.Frame([]byte("data: 1\n\n")); err != nil {
		t.Fatal(err)
	}
	clk.AdvanceTo(t0.Add(time.Minute))
	if err := s.Event("tick", []byte(`{"n":2}`)); err != nil {
		t.Fatal(err)
	}
	want := []time.Time{t0.Add(httpkit.WriteTimeout), t0.Add(httpkit.WriteTimeout), t0.Add(time.Minute + httpkit.WriteTimeout)}
	if len(c.deadlines) != 3 || !c.deadlines[0].Equal(want[0]) || !c.deadlines[1].Equal(want[1]) || !c.deadlines[2].Equal(want[2]) {
		t.Fatalf("deadlines %v, want %v", c.deadlines, want)
	}
	if got := c.written(); got != "data: 1\n\nevent: tick\ndata: {\"n\":2}\n\n" {
		t.Fatalf("written %q", got)
	}
	if c.flushes != 3 {
		t.Fatalf("flushes %d, want the start and one per frame", c.flushes)
	}
}

// A deadline that cannot be set ends the stream before anything is written:
// the frame fails with ErrWrite, the stream's context ends with it as the
// cause, and a later frame fails the same way.
func TestFrameDeadlineErrorEndsStream(t *testing.T) {
	c := newConn()
	c.deadlineErr = errors.New("conn closed")
	s := httpkit.StartSSE(t.Context(), c, logicalclock.New(t0))
	err := s.Frame([]byte("data: 1\n\n"))
	if !errors.Is(err, httpkit.ErrWrite) {
		t.Fatalf("Frame = %v, want ErrWrite", err)
	}
	if !errors.Is(context.Cause(s.Context()), httpkit.ErrWrite) {
		t.Fatalf("stream context cause %v after a failed deadline, want ErrWrite", context.Cause(s.Context()))
	}
	c.deadlineErr = nil
	if err := s.Frame([]byte("data: 2\n\n")); !errors.Is(err, httpkit.ErrWrite) {
		t.Fatalf("frame after the failure = %v, want ErrWrite", err)
	}
	if got := c.written(); got != "" {
		t.Fatalf("written %q, want nothing", got)
	}
}

// The stream's context ends with the request's, but that is no write
// failure: a frame written after it still goes out.
func TestRequestEndKeepsFramesWritable(t *testing.T) {
	c := newConn()
	ctx, cancel := context.WithCancel(t.Context())
	s := httpkit.StartSSE(ctx, c, logicalclock.New(t0))
	cancel()
	if s.Context().Err() == nil {
		t.Fatal("stream context open after the request ended")
	}
	if err := s.Frame([]byte("data: last\n\n")); err != nil {
		t.Fatalf("Frame after the request ended = %v", err)
	}
	if got := c.written(); got != "data: last\n\n" {
		t.Fatalf("written %q", got)
	}
}

// A writer with no deadline or flush support (ErrNotSupported) streams.
func TestFrameNotSupportedIsTolerated(t *testing.T) {
	type plain struct{ http.ResponseWriter }
	rec := httptest.NewRecorder()
	s := httpkit.StartSSE(t.Context(), plain{rec}, logicalclock.New(t0))
	if err := s.Event("a", []byte("1")); err != nil {
		t.Fatalf("Event = %v", err)
	}
	if rec.Body.String() != "event: a\ndata: 1\n\n" {
		t.Fatalf("body %q", rec.Body.String())
	}
}

// A failed write or flush wraps ErrWrite and ends the stream's context.
func TestFrameWriteAndFlushErrors(t *testing.T) {
	for name, set := range map[string]func(*conn){
		"write": func(c *conn) { c.writeErr = errors.New("broken pipe") },
		"flush": func(c *conn) { c.flushErr = errors.New("reset") },
	} {
		c := newConn()
		s := httpkit.StartSSE(t.Context(), c, logicalclock.New(t0))
		set(c)
		if err := s.Frame([]byte("data: 1\n\n")); !errors.Is(err, httpkit.ErrWrite) {
			t.Fatalf("%s: Frame = %v, want ErrWrite", name, err)
		}
		if !errors.Is(context.Cause(s.Context()), httpkit.ErrWrite) {
			t.Fatalf("%s: stream context cause %v, want ErrWrite", name, context.Cause(s.Context()))
		}
	}
	c := newConn()
	c.flushErr = errors.New("reset")
	s := httpkit.StartSSE(t.Context(), c, logicalclock.New(t0))
	if s.Context().Err() == nil {
		t.Fatal("a failed first flush left the stream open")
	}
	if err := s.Frame([]byte("x")); !errors.Is(err, httpkit.ErrWrite) {
		t.Fatalf("Frame after a failed start = %v", err)
	}
}

// Keepalive writes a comment frame every interval until stop, which waits
// for the loop; frames from the stream and the keepalive never interleave.
func TestKeepalive(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := newConn()
		s := httpkit.StartSSE(t.Context(), c, wallclock.Clock{})
		stop := s.Keepalive(httpkit.Keepalive)
		<-time.After(3*httpkit.Keepalive + time.Millisecond)
		synctest.Wait()
		if err := s.Event("e", []byte("1")); err != nil {
			t.Fatal(err)
		}
		stop()
		<-time.After(3 * httpkit.Keepalive)
		want := strings.Repeat(": keepalive\n\n", 3) + "event: e\ndata: 1\n\n"
		if got := c.written(); got != want {
			t.Fatalf("written %q, want %q", got, want)
		}
	})
}

// A non-positive interval disables keepalives without panicking and returns a
// reusable no-op stop function.
func TestKeepaliveNonPositive(t *testing.T) {
	for _, every := range []time.Duration{0, -time.Second, -time.Nanosecond} {
		c := newConn()
		s := httpkit.StartSSE(t.Context(), c, logicalclock.New(t0))
		stop := s.Keepalive(every)
		stop()
		stop()
		if err := s.Event("ok", []byte("1")); err != nil {
			t.Fatalf("every=%v: Event = %v", every, err)
		}
		if got := c.written(); got != "event: ok\ndata: 1\n\n" {
			t.Fatalf("every=%v: written %q", every, got)
		}
	}
}

// A failed keepalive ends the stream's context, so a stream idle on its
// feed ends with it.
func TestKeepaliveFailureEndsContext(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := newConn()
		c.failWrite = func(b []byte) bool { return strings.HasPrefix(string(b), ":") }
		s := httpkit.StartSSE(t.Context(), c, wallclock.Clock{})
		stop := s.Keepalive(httpkit.Keepalive)
		defer stop()
		select {
		case <-s.Context().Done():
		case <-time.After(10 * httpkit.Keepalive):
			t.Fatal("stream context open after the keepalive failed")
		}
	})
}

// Frames written from many goroutines stay whole.
func TestConcurrentFramesStayWhole(t *testing.T) {
	c := newConn()
	s := httpkit.StartSSE(t.Context(), c, logicalclock.New(t0))
	stop := s.Keepalive(time.Microsecond)
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			for range 50 {
				if err := s.Event("e", []byte("0123456789")); err != nil {
					t.Error(err)
					return
				}
			}
		})
	}
	wg.Wait()
	stop()
	for f := range strings.SplitSeq(strings.TrimSuffix(c.written(), "\n\n"), "\n\n") {
		if f != ": keepalive" && f != "event: e\ndata: 0123456789" {
			t.Fatalf("torn frame %q", f)
		}
	}
}
