//go:build darwin || linux || windows

package app_test

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/machine/app"
	"github.com/mochyai/mochy/internal/machine/domain"
	"github.com/mochyai/mochy/internal/machine/hostexec"
	"github.com/mochyai/mochy/internal/machine/proto"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/testkit"
)

// daemonConn is a connection of epoch to a real hostexec Executor, as
// cmd/mochy is: calls run on it, its chunks reach ReceiveFrame in order
// on one goroutine, and acks go back. Hold delays the chunks; dropAcks
// loses the acks, as a connection that broke would.
type daemonConn struct {
	svc   *app.Service
	x     *hostexec.Executor
	id    kernel.MachineID
	epoch domain.Epoch

	mu       sync.Mutex
	queue    []proto.Chunk
	held     bool
	closed   bool
	dropAcks bool
	more     chan struct{}
	done     chan struct{}
}

func dialDaemon(t *testing.T, w *world, s *app.Service, x *hostexec.Executor, id kernel.MachineID, caps domain.Capabilities) *daemonConn {
	return dialDaemonVersion(t, w, s, x, id, caps, proto.Version{Major: v1.Major, Minor: v1.Minor})
}

func dialDaemonVersion(t *testing.T, w *world, s *app.Service, x *hostexec.Executor, id kernel.MachineID, caps domain.Capabilities, ver proto.Version) *daemonConn {
	t.Helper()
	c := &daemonConn{svc: s, x: x, id: id, more: make(chan struct{}, 1), done: make(chan struct{})}
	ctx := context.Background()
	helloVer := domain.ProtocolVersion{Major: ver.Major, Minor: ver.Minor}
	e, err := s.Connect(ctx, c, domain.TransportInproc, domain.Nonce{},
		domain.HelloFrame{Machine: id, Version: helloVer, Capabilities: caps, Open: callIDsOf(x.Open())}, nil)
	if err != nil {
		t.Fatal(err)
	}
	c.epoch = e
	x.Attach(int64(e), ver, c.enqueue)
	go c.pump()
	w.hold(s, id, e)
	if err := s.Reconcile(ctx, id, e, callIDsOf(x.Open())); err != nil {
		t.Fatal(err)
	}
	if err := s.DispatchQueued(ctx, id); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(c.stop)
	return c
}

func callIDsOf(ids []string) []domain.CallID {
	out := make([]domain.CallID, len(ids))
	for i, id := range ids {
		out[i] = domain.CallID(id)
	}
	return out
}

func (c *daemonConn) enqueue(ch proto.Chunk) {
	c.mu.Lock()
	c.queue = append(c.queue, ch)
	c.mu.Unlock()
	select {
	case c.more <- struct{}{}:
	default:
	}
}

func (c *daemonConn) pump() {
	for {
		c.mu.Lock()
		var ch *proto.Chunk
		if len(c.queue) > 0 && !c.held && !c.closed {
			head := c.queue[0]
			c.queue, ch = c.queue[1:], &head
		}
		c.mu.Unlock()
		if ch == nil {
			select {
			case <-c.more:
				continue
			case <-c.done:
				return
			}
		}
		f := domain.Frame{From: c.id, Epoch: domain.Epoch(ch.Epoch), CallID: domain.CallID(ch.ID), Seq: kernel.Seq(ch.Seq),
			Data: ch.Data, End: daemonEnd(ch.End)}
		_ = c.svc.ReceiveFrame(context.Background(), c, f)
	}
}

func daemonEnd(e *proto.End) *domain.Outcome {
	if e == nil {
		return nil
	}
	var o domain.Outcome
	switch e.Outcome {
	case proto.OutcomeCompleted:
		o = domain.Completed()
	case proto.OutcomeCancelled:
		o = domain.Cancelled(domain.CancelRequested)
	case proto.OutcomeTimedOut:
		o = domain.TimedOut()
	default:
		o = domain.OpFailed(e.Detail)
	}
	return &o
}

func (c *daemonConn) hold(on bool) {
	c.mu.Lock()
	c.held = on
	c.mu.Unlock()
	select {
	case c.more <- struct{}{}:
	default:
	}
}

func (c *daemonConn) stop() {
	c.mu.Lock()
	if !c.closed {
		c.closed = true
		close(c.done)
	}
	c.mu.Unlock()
	c.x.Detach(int64(c.epoch))
}

func (c *daemonConn) SendCall(_ context.Context, id domain.CallID, op domain.Op, h http.Header, e domain.Epoch, timeout time.Duration) error {
	c.x.Call(proto.Call{ID: string(id), Kind: string(op.Kind), Payload: op.Payload, Headers: h, Epoch: int64(e),
		TimeoutMS: max(timeout.Milliseconds(), 1)})
	return nil
}

func (c *daemonConn) SendCancel(_ context.Context, id domain.CallID) error {
	c.x.Cancel(string(id))
	return nil
}

func (c *daemonConn) Ack(_ context.Context, id domain.CallID, seq kernel.Seq, drop bool) error {
	c.mu.Lock()
	lost := c.dropAcks
	c.mu.Unlock()
	if !lost {
		c.x.Ack(int64(c.epoch), proto.Ack{ID: string(id), Seq: int64(seq), Drop: drop})
	}
	return nil
}

func (c *daemonConn) Close(app.CloseReason) error { c.stop(); return nil }

func newExecutor(t *testing.T) *hostexec.Executor {
	t.Helper()
	x, err := hostexec.New(hostexec.Config{Dir: t.TempDir(), BootID: "boot", Shell: "/bin/sh"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(x.Close)
	return x
}

func relayTo(id kernel.MachineID, method, url, body string) app.RelayCall {
	return app.RelayCall{Owner: "alice", Machine: id, Caller: relayCaller,
		Request: domain.RelayRequest{Method: method, URL: url, Body: []byte(body)},
		Header:  http.Header{"Authorization": {"Bearer sk-relay"}}, Deadline: t0.Add(time.Hour)}
}

func readRelayed(r *app.Relayed) (string, error) {
	var b strings.Builder
	for chunk, err := range r.Body {
		if err != nil {
			return b.String(), err
		}
		b.Write(chunk)
	}
	return b.String(), nil
}

// Old TestModelTransport_StreamsResponseBody: the request leaves the
// machine with its method, body, credential and the client's own
// User-Agent, once; the status, headers and body come back as the
// upstream sent them.
func TestRelayStreamsTheResponse(t *testing.T) {
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		if r.Header.Get("Authorization") != "Bearer sk-relay" || string(b) != `{"stream":true}` ||
			!slices.Equal(r.Header.Values("User-Agent"), []string{"Mochy"}) {
			http.Error(w, "unexpected request", http.StatusTeapot)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		io.WriteString(w, "data: a\n\n")
		w.(http.Flusher).Flush()
		io.WriteString(w, "data: b\n\n")
	}))
	t.Cleanup(up.Close) // after the executor stops its requests
	w := newWorld(t)
	a := w.process("pa")
	id := w.local(a)
	dialDaemon(t, w, a, newExecutor(t), id, allCaps)
	holdRelayCaller(w)

	call := relayTo(id, http.MethodPost, up.URL+"/v1/chat", `{"stream":true}`)
	call.Header.Set("User-Agent", "Mochy")
	r, err := a.Relay(context.Background(), call)
	if err != nil {
		t.Fatal(err)
	}
	body, err := readRelayed(r)
	if err != nil || r.Status != 200 || r.Header.Get("Content-Type") != "text/event-stream" || body != "data: a\n\ndata: b\n\n" {
		t.Fatalf("status %d header %v body %q err %v", r.Status, r.Header, body, err)
	}
}

// Old TestModelTransport_RequiresOwnedOnlineCapableMachine: another
// owner, no owner, an unknown machine, one without the relay and one
// offline are refused before anything is sent.
func TestRelayRequiresAnOwnedOnlineCapableMachine(t *testing.T) {
	w := newWorld(t)
	a := w.process("pa")
	id := w.local(a)
	holdRelayCaller(w)
	ctx := context.Background()
	call := relayTo(id, http.MethodGet, "http://127.0.0.1:1/v1", "")
	if _, err := a.Relay(ctx, call); !errors.Is(err, domain.ErrMachineOffline) {
		t.Fatalf("offline: %v", err)
	}
	noRelay := allCaps
	noRelay.HTTPRelay = false
	c := dialDaemon(t, w, a, newExecutor(t), id, noRelay)
	if _, err := a.Relay(ctx, call); !errors.Is(err, domain.ErrCapabilityMissing) {
		t.Fatalf("no relay: %v", err)
	}
	c.stop()
	if err := a.Disconnect(ctx, id, c.epoch); err != nil {
		t.Fatal(err)
	}
	dialDaemon(t, w, a, newExecutor(t), id, allCaps)
	for _, owner := range []kernel.OwnerID{"bob", ""} {
		bad := call
		bad.Owner = owner
		if _, err := a.Relay(ctx, bad); !errors.Is(err, domain.ErrNotOwner) {
			t.Fatalf("owner %q: %v", owner, err)
		}
	}
	unknown := call
	unknown.Machine = "m404"
	if _, err := a.Relay(ctx, unknown); !errors.Is(err, domain.ErrNotOwner) {
		t.Fatalf("unknown machine: %v", err)
	}
}

// Old TestModelTransport_StartFailureForgetsStream: an upstream the
// machine cannot reach fails as the upstream's failure, not sent.
func TestRelayFailureBeforeTheHead(t *testing.T) {
	closed := httptest.NewServer(http.NotFoundHandler())
	closed.Close()
	w := newWorld(t)
	a := w.process("pa")
	id := w.local(a)
	dialDaemon(t, w, a, newExecutor(t), id, allCaps)
	holdRelayCaller(w)
	_, err := a.Relay(context.Background(), relayTo(id, http.MethodGet, closed.URL+"/v1", ""))
	var re *domain.RelayError
	if !errors.As(err, &re) || re.Sent || re.Path || !strings.Contains(re.Detail, "refused") {
		t.Fatalf("err = %v (%+v)", err, re)
	}
}

// Old TestModelTransport_ResumesBodyAfterReconnect: the connection drops
// mid-body with chunks unacked; the daemon reconnects and resends them,
// and the body goes on with nothing lost or doubled.
func TestRelayBodyResumesAfterReconnect(t *testing.T) {
	more := make(chan struct{})
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, "before ")
		w.(http.Flusher).Flush()
		select {
		case <-more:
		case <-r.Context().Done():
			return
		}
		io.WriteString(w, "after")
	}))
	t.Cleanup(up.Close) // after the executor stops its requests
	w := newWorld(t)
	a := w.process("pa")
	id := w.local(a)
	x := newExecutor(t)
	c := dialDaemon(t, w, a, x, id, allCaps)
	holdRelayCaller(w)
	r, err := a.Relay(context.Background(), relayTo(id, http.MethodGet, up.URL+"/v1", ""))
	if err != nil {
		t.Fatal(err)
	}
	next, stop := iterPull(r)
	defer stop()
	if chunk, err := next(); err != nil || chunk != "before " {
		t.Fatalf("first chunk %q %v", chunk, err)
	}
	// Delivered, but its ack is lost with the connection.
	c.mu.Lock()
	c.dropAcks = true
	c.mu.Unlock()
	c.hold(true)
	close(more)
	waitOpen(t, x, 1)
	c.stop()
	if err := a.Disconnect(context.Background(), id, c.epoch); err != nil {
		t.Fatal(err)
	}
	dialDaemon(t, w, a, x, id, allCaps)
	var rest strings.Builder
	for {
		chunk, err := next()
		if err != nil {
			t.Fatalf("after reconnect: %v", err)
		}
		if chunk == "" {
			break
		}
		rest.WriteString(chunk)
	}
	if rest.String() != "after" {
		t.Fatalf("body after reconnect %q, want %q", rest.String(), "after")
	}
}

// waitOpen waits until x has n calls open: running or with chunks unacked.
func waitOpen(t *testing.T, x *hostexec.Executor, n int) {
	t.Helper()
	testkit.Eventually(t, fmt.Sprintf("%d open calls", n), testkit.Patience, func() bool { return len(x.Open()) == n })
}

// iterPull reads r's body chunk by chunk; "" is its end.
func iterPull(r *app.Relayed) (func() (string, error), func()) {
	ch := make(chan struct {
		s   string
		err error
	})
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		defer close(ch)
		for chunk, err := range r.Body {
			select {
			case ch <- struct {
				s   string
				err error
			}{string(chunk), err}:
			case <-ctx.Done():
				return
			}
			if err != nil {
				return
			}
		}
	}()
	return func() (string, error) {
		select {
		case v, ok := <-ch:
			if !ok {
				return "", nil
			}
			return v.s, v.err
		case <-time.After(testkit.Patience):
			return "", errors.New("no chunk and no end of the body")
		}
	}, cancel
}

// Old TestModelTransport_LostAfterGrace: a machine that stays away past
// Grace loses the exchange mid-body; the failure is the path's.
func TestRelayLostAfterGrace(t *testing.T) {
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, "already streamed")
		w.(http.Flusher).Flush()
		<-r.Context().Done()
	}))
	t.Cleanup(up.Close) // after the executor stops its requests
	w := newWorld(t)
	a := w.process("pa")
	id := w.local(a)
	c := dialDaemon(t, w, a, newExecutor(t), id, allCaps)
	holdRelayCaller(w)
	r, err := a.Relay(context.Background(), relayTo(id, http.MethodGet, up.URL+"/v1", ""))
	if err != nil {
		t.Fatal(err)
	}
	next, stop := iterPull(r)
	defer stop()
	if chunk, err := next(); err != nil || chunk != "already streamed" {
		t.Fatalf("first chunk %q %v", chunk, err)
	}
	c.stop()
	if err := a.Disconnect(context.Background(), id, c.epoch); err != nil {
		t.Fatal(err)
	}
	w.clock.Set(t0.Add(2 * grace))
	if err := a.Sweep(context.Background()); err != nil {
		t.Fatal(err)
	}
	_, err = next()
	var re *domain.RelayError
	if !errors.As(err, &re) || !re.Path || !re.Sent {
		t.Fatalf("err = %v (%+v), want the path lost", err, re)
	}
}

// Old TestModelTransport_CancelMidBodyStopsStream: the caller giving up
// stops the request on the machine.
func TestRelayCancelMidBodyStopsTheRequest(t *testing.T) {
	stopped := make(chan struct{})
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, "data: a\n\n")
		w.(http.Flusher).Flush()
		<-r.Context().Done()
		close(stopped)
	}))
	t.Cleanup(up.Close) // after the executor stops its requests
	w := newWorld(t)
	a := w.process("pa")
	id := w.local(a)
	dialDaemon(t, w, a, newExecutor(t), id, allCaps)
	holdRelayCaller(w)
	ctx, cancel := context.WithCancel(context.Background())
	r, err := a.Relay(ctx, relayTo(id, http.MethodGet, up.URL+"/v1", ""))
	if err != nil {
		t.Fatal(err)
	}
	got := make(chan error, 1)
	go func() { _, err := readRelayed(r); got <- err }()
	cancel()
	if err := <-got; !errors.Is(err, context.Canceled) {
		t.Fatalf("read err = %v", err)
	}
	select {
	case <-stopped:
	case <-time.After(10 * time.Second):
		t.Fatal("the request kept running on the machine")
	}
}

// A takeover of the caller's lease stops a relayed exchange held by
// another process at its next chunk: the old attempt's request stops
// being billed. The failure is the path's, not the channel's.
func TestRelayStopsWhenTheCallerLeaseIsLost(t *testing.T) {
	t.Run("next_chunk", func(t *testing.T) {
		onEngines(t, func(t *testing.T, w *world) {
			testRelayStopsWhenTheCallerLeaseIsLost(t, w, false)
		})
	})
	t.Run("hint_sweep_before_next_chunk", func(t *testing.T) {
		onEngines(t, func(t *testing.T, w *world) {
			testRelayStopsWhenTheCallerLeaseIsLost(t, w, true)
		})
	})
}

func testRelayStopsWhenTheCallerLeaseIsLost(t *testing.T, w *world, sweepBeforeNextChunk bool) {
	more := make(chan struct{})
	stopped := make(chan struct{})
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, "first")
		w.(http.Flusher).Flush()
		select {
		case <-more:
		case <-r.Context().Done():
			close(stopped)
			return
		}
		io.WriteString(w, "second")
		w.(http.Flusher).Flush()
		<-r.Context().Done()
		close(stopped)
	}))
	t.Cleanup(up.Close) // after the executor stops its requests
	a, b := w.process("pa"), w.process("pb")
	id := w.local(a)
	dc := dialDaemon(t, w, a, newExecutor(t), id, allCaps)
	holdRelayCaller(w)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	r, err := b.Relay(ctx, relayTo(id, http.MethodGet, up.URL+"/v1", ""))
	if err != nil {
		t.Fatal(err)
	}
	next, stop := iterPull(r)
	defer stop()
	if chunk, err := next(); err != nil || chunk != "first" {
		t.Fatalf("first chunk %q %v", chunk, err)
	}
	w.fenceCaller()
	if sweepBeforeNextChunk {
		if err := a.OnMachineHint(ctx, id, dc.epoch); err != nil {
			t.Fatal(err)
		}
	}
	close(more)
	var (
		target  time.Time
		advance bool
	)
	testkit.Eventually(t, "coalescer window armed or call ended", testkit.Patience, func() bool {
		w.clock.mu.Lock()
		cutoff := w.clock.now.Add(50 * time.Millisecond)
		for _, tm := range w.clock.timers {
			if !tm.done && !tm.at.After(cutoff) {
				target = tm.at
				advance = true
				w.clock.mu.Unlock()
				return true
			}
		}
		w.clock.mu.Unlock()
		open, err := w.reader().ListCalls(ctx, app.CallFilter{
			Machine: id,
			States:  []domain.CallState{domain.CallQueuedState, domain.CallDispatchedState, domain.CallCancelRequestedState},
		})
		return err == nil && len(open) == 0
	})
	if advance {
		w.clock.Set(target)
	}
	chunk, err := next()
	var re *domain.RelayError
	if chunk != "" || !errors.As(err, &re) || !re.CallerLost || !re.Path {
		t.Fatalf("chunk = %q, err = %v (%+v), want empty chunk and caller lost", chunk, err, re)
	}
	select {
	case <-stopped:
	case <-time.After(10 * time.Second):
		t.Fatal("the request kept running on the machine")
	}
}

// Old TestModelTransport_CancelBeforeHeadersCancelsOnClient: the caller
// giving up before the head arrives stops the request on the machine.
func TestRelayCancelBeforeTheHeadStopsTheRequest(t *testing.T) {
	reached, stopped := make(chan struct{}), make(chan struct{})
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		close(reached)
		<-r.Context().Done()
		close(stopped)
	}))
	t.Cleanup(up.Close) // after the executor stops its requests
	w := newWorld(t)
	a := w.process("pa")
	id := w.local(a)
	dialDaemon(t, w, a, newExecutor(t), id, allCaps)
	holdRelayCaller(w)
	ctx, cancel := context.WithCancel(context.Background())
	got := make(chan error, 1)
	go func() {
		_, err := a.Relay(ctx, relayTo(id, http.MethodGet, up.URL+"/v1", ""))
		got <- err
	}()
	<-reached
	cancel()
	if err := <-got; !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v", err)
	}
	select {
	case <-stopped:
	case <-time.After(10 * time.Second):
		t.Fatal("the request kept running on the machine")
	}
}

type hookTx struct {
	procAtomic
	count atomic.Int32
	once  atomic.Bool
	hook  func()
}

func (h *hookTx) InTx(ctx context.Context, fn func(context.Context, store.Tx) error, opts ...store.TxOption) error {
	h.count.Add(1)
	if h.once.CompareAndSwap(true, false) {
		h.hook()
	}
	return h.procAtomic.InTx(ctx, fn, opts...)
}

type snapshotHookReader struct {
	app.Reader
	once atomic.Bool
	hook func()
}

func (h *snapshotHookReader) Snapshot(ctx context.Context, fn func(app.Reader) error) error {
	if h.once.CompareAndSwap(true, false) {
		h.hook()
	}
	return h.Reader.Snapshot(ctx, fn)
}

// Cancelling a relay before response headers attributes reconnect-grace calls
// that were never dispatched as a non-sent path RelayError when TimeoutCause
// matches context.Cause(ctx) (committing the cancel in storage first so a
// racing reconnect cannot dispatch the call), while ordinary cancels never
// block on CancelCall and online or pre-creation cancels preserve the caller's
// cause.
func TestRelayCancelQueuedVsDispatchedClassification(t *testing.T) {
	t.Parallel()
	t.Run("queued in reconnect grace commits cancel before returning InGrace and blocks double dispatch", func(t *testing.T) {
		t.Parallel()
		onEngines(t, func(t *testing.T, w *world) {
			var upstreamHits atomic.Int32
			up := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, _ *http.Request) {
				upstreamHits.Add(1)
				rw.WriteHeader(http.StatusOK)
			}))
			t.Cleanup(up.Close)

			a := w.process("pa")
			id := w.local(a)
			c := dialDaemon(t, w, a, newExecutor(t), id, allCaps)
			holdRelayCaller(w)
			c.stop()
			if err := a.Disconnect(context.Background(), id, c.epoch); err != nil {
				t.Fatal(err)
			}

			var timeoutCause atomic.Pointer[error]
			sentinel := errors.New("first-frame timeout")
			ctx, cancel := context.WithCancelCause(context.Background())
			got := make(chan error, 1)
			go func() {
				req := relayTo(id, http.MethodGet, up.URL+"/v1", "")
				req.TimeoutCause = &timeoutCause
				_, err := a.Relay(ctx, req)
				got <- err
			}()

			var queuedID domain.CallID
			testkit.Eventually(t, "queued relay call", testkit.Patience, func() bool {
				calls, err := w.reader().ListCalls(t.Context(), app.CallFilter{Machine: id, States: []domain.CallState{domain.CallQueuedState}})
				if err != nil || len(calls) != 1 {
					return false
				}
				queuedID = calls[0].ID()
				return true
			})

			timeoutCause.Store(&sentinel)
			cancel(sentinel)
			err := <-got
			var re *domain.RelayError
			if !errors.As(err, &re) || !re.Path || re.Sent || !re.InGrace {
				t.Fatalf("err = %v (%+v), want *RelayError{Path:true, Sent:false, InGrace:true}", err, re)
			}
			// CallEndedState must already be committed before Relay returned Sent=false.
			if call := w.call(queuedID); call.State() != domain.CallEndedState || call.WasDispatched() {
				t.Fatalf("call state=%v dispatched=%v immediately after Relay returned, want CallEndedState && !dispatched", call.State(), call.WasDispatched())
			}
			// Reconnecting immediately and running DispatchQueued must never dispatch the canceled call.
			c2 := dialDaemon(t, w, a, newExecutor(t), id, allCaps)
			t.Cleanup(c2.stop)
			if err := a.DispatchQueued(context.Background(), id); err != nil {
				t.Fatalf("DispatchQueued: %v", err)
			}
			if hits := upstreamHits.Load(); hits != 0 {
				t.Fatalf("upstream received %d requests after confirmed queued cancel, want 0", hits)
			}
		})
	})

	t.Run("queued call after grace expires returns InGrace false", func(t *testing.T) {
		t.Parallel()
		onEngines(t, func(t *testing.T, w *world) {
			a := w.process("pa")
			id := w.local(a)
			c := dialDaemon(t, w, a, newExecutor(t), id, allCaps)
			holdRelayCaller(w)
			c.stop()
			if err := a.Disconnect(context.Background(), id, c.epoch); err != nil {
				t.Fatal(err)
			}

			var timeoutCause atomic.Pointer[error]
			sentinel := errors.New("first-frame timeout")
			ctx, cancel := context.WithCancelCause(context.Background())
			got := make(chan error, 1)
			go func() {
				req := relayTo(id, http.MethodGet, "http://127.0.0.1:1/v1", "")
				req.TimeoutCause = &timeoutCause
				_, err := a.Relay(ctx, req)
				got <- err
			}()

			var queuedID domain.CallID
			testkit.Eventually(t, "queued relay call", testkit.Patience, func() bool {
				calls, err := w.reader().ListCalls(t.Context(), app.CallFilter{Machine: id, States: []domain.CallState{domain.CallQueuedState}})
				if err != nil || len(calls) != 1 {
					return false
				}
				queuedID = calls[0].ID()
				return true
			})

			// Advance past GraceUntil without Sweep: View reports StateOffline.
			w.clock.Set(w.clock.Now().Add(app.DefaultGrace + time.Second))
			timeoutCause.Store(&sentinel)
			cancel(sentinel)
			err := <-got
			var re *domain.RelayError
			if !errors.As(err, &re) || !re.Path || re.Sent || re.InGrace {
				t.Fatalf("err = %v (%+v), want *RelayError{Path:true, Sent:false, InGrace:false}", err, re)
			}
			if call := w.call(queuedID); call.State() != domain.CallEndedState || call.WasDispatched() {
				t.Fatalf("call state=%v dispatched=%v", call.State(), call.WasDispatched())
			}
		})
	})

	t.Run("queued call already ended before timeout snapshot still reports path not sent", func(t *testing.T) {
		t.Parallel()
		w := newWorld(t)
		var queuedID atomic.Pointer[domain.CallID]
		var svc *app.Service
		reader := &snapshotHookReader{Reader: lockedReader{w.store}}
		reader.hook = func() {
			if err := svc.CancelCall(context.Background(), *queuedID.Load()); err != nil {
				t.Errorf("preemptive CancelCall: %v", err)
			}
		}
		svc = w.service("pa", func(cfg *app.Config) { cfg.Reader = reader })
		id := w.local(svc)
		c := dialDaemon(t, w, svc, newExecutor(t), id, allCaps)
		holdRelayCaller(w)
		c.stop()
		if err := svc.Disconnect(context.Background(), id, c.epoch); err != nil {
			t.Fatal(err)
		}

		var timeoutCause atomic.Pointer[error]
		sentinel := errors.New("first-frame timeout")
		ctx, cancel := context.WithCancelCause(context.Background())
		got := make(chan error, 1)
		go func() {
			req := relayTo(id, http.MethodGet, "http://127.0.0.1:1/v1", "")
			req.TimeoutCause = &timeoutCause
			_, err := svc.Relay(ctx, req)
			got <- err
		}()

		testkit.Eventually(t, "queued relay call", testkit.Patience, func() bool {
			calls, err := w.reader().ListCalls(t.Context(), app.CallFilter{Machine: id, States: []domain.CallState{domain.CallQueuedState}})
			if err != nil || len(calls) != 1 {
				return false
			}
			cid := calls[0].ID()
			queuedID.Store(&cid)
			return true
		})

		// End the queued call with CancelRequested right before attributeRelayTimeout
		// reads its snapshot, modeling an async cancelDetached racing ahead of it.
		reader.once.Store(true)
		timeoutCause.Store(&sentinel)
		cancel(sentinel)
		err := <-got
		var re *domain.RelayError
		if !errors.As(err, &re) || !re.Path || re.Sent || !re.InGrace {
			t.Fatalf("err = %v (%+v), want *RelayError{Path:true, Sent:false, InGrace:true}", err, re)
		}
		if st := w.call(*queuedID.Load()); st.State() != domain.CallEndedState || st.WasDispatched() {
			t.Fatalf("call state=%v dispatched=%v", st.State(), st.WasDispatched())
		}
	})

	t.Run("reconnecting machine dispatched before cancel preserves caller cause", func(t *testing.T) {
		t.Parallel()
		reached, stopped := make(chan struct{}), make(chan struct{})
		up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			close(reached)
			<-r.Context().Done()
			close(stopped)
		}))
		t.Cleanup(up.Close)
		w := newWorld(t)
		a := w.process("pa")
		id := w.local(a)
		c := dialDaemon(t, w, a, newExecutor(t), id, allCaps)
		holdRelayCaller(w)
		c.stop()
		if err := a.Disconnect(context.Background(), id, c.epoch); err != nil {
			t.Fatal(err)
		}

		ctx, cancel := context.WithCancel(context.Background())
		got := make(chan error, 1)
		go func() {
			_, err := a.Relay(ctx, relayTo(id, http.MethodGet, up.URL+"/v1", ""))
			got <- err
		}()

		testkit.Eventually(t, "queued relay call", testkit.Patience, func() bool {
			calls, err := w.reader().ListCalls(t.Context(), app.CallFilter{Machine: id, States: []domain.CallState{domain.CallQueuedState}})
			return err == nil && len(calls) == 1
		})

		// Reconnect the daemon so the queued grace call is dispatched before cancel.
		dialDaemon(t, w, a, newExecutor(t), id, allCaps)
		<-reached
		cancel()
		err := <-got
		var re *domain.RelayError
		if errors.As(err, &re) || !errors.Is(err, context.Canceled) {
			t.Fatalf("err = %v (%+v), want context.Canceled without RelayError", err, re)
		}
		select {
		case <-stopped:
		case <-time.After(10 * time.Second):
			t.Fatal("the request kept running on the machine")
		}
	})

	t.Run("online local machine canceled before head preserves caller cause", func(t *testing.T) {
		t.Parallel()
		reached, stopped := make(chan struct{}), make(chan struct{})
		up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			close(reached)
			<-r.Context().Done()
			close(stopped)
		}))
		t.Cleanup(up.Close)
		w := newWorld(t)
		a := w.process("pa")
		id := w.local(a)
		dialDaemon(t, w, a, newExecutor(t), id, allCaps)
		holdRelayCaller(w)
		sentinel := errors.New("first-frame timeout")
		ctx, cancel := context.WithCancelCause(context.Background())
		got := make(chan error, 1)
		go func() {
			_, err := a.Relay(ctx, relayTo(id, http.MethodGet, up.URL+"/v1", ""))
			got <- err
		}()
		<-reached
		cancel(sentinel)
		err := <-got
		var re *domain.RelayError
		if errors.As(err, &re) || !errors.Is(err, sentinel) {
			t.Fatalf("err = %v (%+v), want sentinel without RelayError", err, re)
		}
		select {
		case <-stopped:
		case <-time.After(10 * time.Second):
			t.Fatal("the request kept running on the machine")
		}
	})

	t.Run("remote-held online machine canceled before dispatch returns context.Canceled", func(t *testing.T) {
		t.Parallel()
		onEngines(t, func(t *testing.T, w *world) {
			a, b := w.process("pa"), w.process("pb")
			id := w.local(a)
			// Connect on pa without running OnMachineHint so the machine is online
			// remotely and pb's relay call stays queued until canceled.
			w.connect(a, id, &conn{})
			holdRelayCaller(w)

			ctx, cancel := context.WithCancel(context.Background())
			got := make(chan error, 1)
			go func() {
				_, err := b.Relay(ctx, relayTo(id, http.MethodGet, "http://127.0.0.1:1/v1", ""))
				got <- err
			}()

			var queuedID domain.CallID
			testkit.Eventually(t, "queued remote online call", testkit.Patience, func() bool {
				calls, err := w.reader().ListCalls(t.Context(), app.CallFilter{Machine: id, States: []domain.CallState{domain.CallQueuedState}})
				if err != nil || len(calls) != 1 {
					return false
				}
				queuedID = calls[0].ID()
				return true
			})

			cancel()
			err := <-got
			var re *domain.RelayError
			if errors.As(err, &re) || !errors.Is(err, context.Canceled) {
				t.Fatalf("err = %v (%+v), want context.Canceled without RelayError", err, re)
			}
			testkit.Eventually(t, "remote online call canceled asynchronously", testkit.Patience, func() bool {
				call := w.call(queuedID)
				return call.State() == domain.CallEndedState && !call.WasDispatched()
			})
		})
	})

	t.Run("online local machine cancel before head does not block on CancelCall", func(t *testing.T) {
		t.Parallel()
		reached, stopped := make(chan struct{}), make(chan struct{})
		cancelEntered, releaseCancel := make(chan struct{}), make(chan struct{})
		var releaseOnce sync.Once
		release := func() { releaseOnce.Do(func() { close(releaseCancel) }) }
		up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			close(reached)
			<-r.Context().Done()
			close(stopped)
		}))
		t.Cleanup(up.Close)
		t.Cleanup(release)

		w := newWorld(t)
		tx := &hookTx{procAtomic: procAtomic{s: w.store, proc: "pa"}}
		tx.hook = func() {
			close(cancelEntered)
			<-releaseCancel
		}
		svc := w.service("pa", func(cfg *app.Config) { cfg.Tx, cfg.Bind = tx, tx.bind })
		id := w.local(svc)
		dialDaemon(t, w, svc, newExecutor(t), id, allCaps)
		holdRelayCaller(w)

		ctx, cancel := context.WithCancel(context.Background())
		got := make(chan error, 1)
		go func() {
			_, err := svc.Relay(ctx, relayTo(id, http.MethodGet, up.URL+"/v1", ""))
			got <- err
		}()
		<-reached

		// Block the next InTx (CancelCall) until after Relay has returned.
		tx.once.Store(true)
		cancel()

		select {
		case err := <-got:
			var re *domain.RelayError
			if errors.As(err, &re) || !errors.Is(err, context.Canceled) {
				t.Fatalf("err = %v (%+v), want context.Canceled without RelayError", err, re)
			}
		case <-time.After(testkit.Patience):
			t.Fatal("Relay blocked synchronously on CancelCall for an online machine")
		}

		// Detached cancel must still run and stop the request on the daemon once unblocked.
		select {
		case <-cancelEntered:
		case <-time.After(testkit.Patience):
			t.Fatal("detached cancel never ran")
		}
		release()
		select {
		case <-stopped:
		case <-time.After(10 * time.Second):
			t.Fatal("the request kept running on the machine")
		}
	})

	t.Run("canceled before call row creation returns context.Canceled", func(t *testing.T) {
		t.Parallel()
		onEngines(t, func(t *testing.T, w *world) {
			a := w.process("pa")
			id := w.local(a)
			c := dialDaemon(t, w, a, newExecutor(t), id, allCaps)
			holdRelayCaller(w)
			c.stop()
			if err := a.Disconnect(context.Background(), id, c.epoch); err != nil {
				t.Fatal(err)
			}

			ctx, cancel := context.WithCancel(context.Background())
			cancel()
			_, err := a.Relay(ctx, relayTo(id, http.MethodGet, "http://127.0.0.1:1/v1", ""))
			var re *domain.RelayError
			if errors.As(err, &re) || !errors.Is(err, context.Canceled) {
				t.Fatalf("err = %v (%+v), want context.Canceled without RelayError", err, re)
			}
			calls, listErr := w.reader().ListCalls(t.Context(), app.CallFilter{Machine: id})
			if listErr != nil || len(calls) != 0 {
				t.Fatalf("calls = %d, err = %v; want 0 created call rows", len(calls), listErr)
			}
		})
	})

	t.Run("missing call row on cancelCall returns context.Canceled", func(t *testing.T) {
		t.Parallel()
		w := newWorld(t)
		var queuedID domain.CallID
		tx := &hookTx{procAtomic: procAtomic{s: w.store, proc: "pa"}}
		tx.hook = func() {
			w.store.mu.Lock()
			delete(w.store.st.calls, queuedID)
			w.store.mu.Unlock()
		}
		svc := w.service("pa", func(cfg *app.Config) { cfg.Tx, cfg.Bind = tx, tx.bind })
		id := w.local(svc)
		c := dialDaemon(t, w, svc, newExecutor(t), id, allCaps)
		holdRelayCaller(w)
		c.stop()
		if err := svc.Disconnect(context.Background(), id, c.epoch); err != nil {
			t.Fatal(err)
		}

		ctx, cancel := context.WithCancel(context.Background())
		got := make(chan error, 1)
		go func() {
			_, err := svc.Relay(ctx, relayTo(id, http.MethodGet, "http://127.0.0.1:1/v1", ""))
			got <- err
		}()

		testkit.Eventually(t, "queued relay call", testkit.Patience, func() bool {
			calls, err := w.reader().ListCalls(t.Context(), app.CallFilter{Machine: id, States: []domain.CallState{domain.CallQueuedState}})
			if err != nil || len(calls) != 1 {
				return false
			}
			queuedID = calls[0].ID()
			return true
		})

		tx.once.Store(true)
		cancel()
		err := <-got
		var re *domain.RelayError
		if errors.As(err, &re) || !errors.Is(err, context.Canceled) {
			t.Fatalf("err = %v (%+v), want context.Canceled without RelayError", err, re)
		}
	})

	t.Run("reconnecting machine dispatched before cancel does not block on SendCancel", func(t *testing.T) {
		t.Parallel()
		w := newWorld(t)
		a := w.process("pa")
		id := w.local(a)
		ep := w.connect(a, id, &conn{})
		holdRelayCaller(w)
		if err := a.Disconnect(context.Background(), id, ep); err != nil {
			t.Fatal(err)
		}

		ctx, cancel := context.WithCancel(context.Background())
		got := make(chan error, 1)
		go func() {
			_, err := a.Relay(ctx, relayTo(id, http.MethodGet, "http://127.0.0.1:1/v1", ""))
			got <- err
		}()

		var queuedID domain.CallID
		testkit.Eventually(t, "queued grace call", testkit.Patience, func() bool {
			calls, err := w.reader().ListCalls(t.Context(), app.CallFilter{Machine: id, States: []domain.CallState{domain.CallQueuedState}})
			if err != nil || len(calls) != 1 {
				return false
			}
			queuedID = calls[0].ID()
			return true
		})

		// Reconnect with a connection whose SendCancel blocks indefinitely.
		reconn := &conn{cancelGate: make(chan struct{}), cancelled: make(chan domain.CallID, 1)}
		var releaseOnce sync.Once
		release := func() { releaseOnce.Do(func() { close(reconn.cancelGate) }) }
		t.Cleanup(release)
		w.connect(a, id, reconn)
		testkit.Eventually(t, "grace call dispatched after reconnect", testkit.Patience, func() bool {
			return w.call(queuedID).WasDispatched()
		})

		cancel()
		select {
		case err := <-got:
			var re *domain.RelayError
			if errors.As(err, &re) || !errors.Is(err, context.Canceled) {
				t.Fatalf("err = %v (%+v), want context.Canceled without RelayError", err, re)
			}
		case <-time.After(testkit.Patience):
			t.Fatal("Relay blocked synchronously on SendCancel after reconnect dispatch")
		}

		select {
		case gotID := <-reconn.cancelled:
			if gotID != queuedID {
				t.Fatalf("SendCancel call_id = %q, want %q", gotID, queuedID)
			}
		case <-time.After(testkit.Patience):
			t.Fatal("detached SendCancel never fired")
		}
		release()
	})

	t.Run("online machine cancel before head does not block when SendCall blocks", func(t *testing.T) {
		t.Parallel()
		w := newWorld(t)
		a := w.process("pa")
		id := w.local(a)
		c := &conn{
			sendGate:  make(chan struct{}),
			sent:      make(chan domain.CallID, 1),
			cancelled: make(chan domain.CallID, 1),
		}
		var releaseOnce sync.Once
		release := func() { releaseOnce.Do(func() { close(c.sendGate) }) }
		t.Cleanup(release)
		w.connect(a, id, c)
		holdRelayCaller(w)

		ctx, cancel := context.WithCancel(context.Background())
		got := make(chan error, 1)
		go func() {
			_, err := a.Relay(ctx, relayTo(id, http.MethodGet, "http://127.0.0.1:1/v1", ""))
			got <- err
		}()

		var callID domain.CallID
		select {
		case callID = <-c.sent:
		case <-time.After(testkit.Patience):
			t.Fatal("startLocal never entered SendCall")
		}

		// Cancel while startLocal is blocked in SendCall; Relay must return
		// immediately without waiting for pumpDone.
		cancel()
		select {
		case err := <-got:
			var re *domain.RelayError
			if errors.As(err, &re) || !errors.Is(err, context.Canceled) {
				t.Fatalf("err = %v (%+v), want context.Canceled without RelayError", err, re)
			}
		case <-time.After(testkit.Patience):
			t.Fatal("Relay blocked on pumpDone while SendCall was blocked")
		}

		// Once SendCall unblocks, pumpRelay unwinds and cancels asynchronously.
		release()
		select {
		case gotID := <-c.cancelled:
			if gotID != callID {
				t.Fatalf("SendCancel call_id = %q, want %q", gotID, callID)
			}
		case <-time.After(testkit.Patience):
			t.Fatal("detached cancel never fired after SendCall unblocked")
		}
	})
}
