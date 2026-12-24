//go:build darwin || linux || windows

package app_test

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/machine/app"
	"github.com/mochyai/mochy/internal/machine/domain"
	"github.com/mochyai/mochy/internal/testkit"
)

// Internal attempt timeouts attribute mid-flight machine disconnects (both
// before response headers and during body streaming), Reconcile-settled lost
// calls, and genuine online upstream hangs via one read-only snapshot, while
// keeping CancelCall asynchronous and leaving ordinary cancels untouched.
func TestRelayInternalTimeoutAttribution(t *testing.T) {
	t.Run("mid-flight disconnect before head reports executor lost", func(t *testing.T) {
		onEngines(t, func(t *testing.T, w *world) {
			reached := make(chan struct{})
			up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				close(reached)
				<-r.Context().Done()
			}))
			t.Cleanup(up.Close)

			a := w.process("pa")
			id := w.local(a)
			c := dialDaemon(t, w, a, newExecutor(t), id, allCaps)
			holdRelayCaller(w)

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

			<-reached
			c.stop()
			if err := a.Disconnect(context.Background(), id, c.epoch); err != nil {
				t.Fatal(err)
			}

			timeoutCause.Store(&sentinel)
			cancel(sentinel)
			err := <-got
			var re *domain.RelayError
			if !errors.As(err, &re) || !re.Path || !re.Sent || re.Busy || re.CallerLost {
				t.Fatalf("err = %v (%+v), want *RelayError{Path:true, Sent:true}", err, re)
			}
		})
	})

	t.Run("mid-flight disconnect during body stream reports executor lost", func(t *testing.T) {
		onEngines(t, func(t *testing.T, w *world) {
			up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "text/event-stream")
				io.WriteString(w, "first")
				w.(http.Flusher).Flush()
				<-r.Context().Done()
			}))
			t.Cleanup(up.Close)

			a := w.process("pa")
			id := w.local(a)
			c := dialDaemon(t, w, a, newExecutor(t), id, allCaps)
			holdRelayCaller(w)

			var timeoutCause atomic.Pointer[error]
			sentinel := errors.New("first-frame timeout")
			ctx, cancel := context.WithCancelCause(context.Background())
			req := relayTo(id, http.MethodGet, up.URL+"/v1", "")
			req.TimeoutCause = &timeoutCause
			relayed, err := a.Relay(ctx, req)
			if err != nil {
				t.Fatal(err)
			}

			gotFirst := make(chan struct{})
			bodyErr := make(chan error, 1)
			go func() {
				for chunk, err := range relayed.Body {
					if err != nil {
						bodyErr <- err
						return
					}
					if string(chunk) == "first" {
						close(gotFirst)
					}
				}
				bodyErr <- nil
			}()

			<-gotFirst
			c.stop()
			if err := a.Disconnect(context.Background(), id, c.epoch); err != nil {
				t.Fatal(err)
			}

			timeoutCause.Store(&sentinel)
			cancel(sentinel)
			err = <-bodyErr
			var re *domain.RelayError
			if !errors.As(err, &re) || !re.Path || !re.Sent || re.Busy || re.CallerLost {
				t.Fatalf("body err = %v (%+v), want *RelayError{Path:true, Sent:true}", err, re)
			}
		})
	})

	t.Run("reconcile outcome lost wins over reconnected state when end is dropped", func(t *testing.T) {
		onEngines(t, func(t *testing.T, w *world) {
			up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "text/event-stream")
				io.WriteString(w, "first")
				w.(http.Flusher).Flush()
				<-r.Context().Done()
			}))
			t.Cleanup(up.Close)

			a := w.process("pa")
			id := w.local(a)
			c := dialDaemon(t, w, a, newExecutor(t), id, allCaps)
			holdRelayCaller(w)

			var timeoutCause atomic.Pointer[error]
			sentinel := errors.New("first-frame timeout")
			ctx, cancel := context.WithCancelCause(context.Background())
			req := relayTo(id, http.MethodGet, up.URL+"/v1", "")
			req.TimeoutCause = &timeoutCause
			relayed, err := a.Relay(ctx, req)
			if err != nil {
				t.Fatal(err)
			}

			// Do not consume relayed.Body yet so pumpRelay blocks while delivering
			// the Reconcile-synthesized OutcomeLost end frame; cancel then drops it
			// and forces attributeRelayTimeout to read the committed OutcomeLost
			// even though the machine is now StateConnected again.
			c.stop()
			if err := a.Disconnect(context.Background(), id, c.epoch); err != nil {
				t.Fatal(err)
			}
			dialDaemon(t, w, a, newExecutor(t), id, allCaps)
			testkit.Eventually(t, "reconcile marks forgotten call lost", testkit.Patience, func() bool {
				calls, err := w.reader().ListCalls(t.Context(), app.CallFilter{Machine: id, States: []domain.CallState{domain.CallEndedState}})
				return err == nil && len(calls) == 1 && calls[0].Outcome().Kind == domain.OutcomeLost
			})

			timeoutCause.Store(&sentinel)
			cancel(sentinel)
			_, err = readRelayed(relayed)
			var re *domain.RelayError
			if !errors.As(err, &re) || !re.Path || !re.Sent || re.Busy || re.CallerLost {
				t.Fatalf("body err = %v (%+v), want *RelayError{Path:true, Sent:true}", err, re)
			}
		})
	})

	t.Run("online dispatched internal timeout preserves caller sentinel", func(t *testing.T) {
		onEngines(t, func(t *testing.T, w *world) {
			reached, stopped := make(chan struct{}), make(chan struct{})
			up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				close(reached)
				<-r.Context().Done()
				close(stopped)
			}))
			t.Cleanup(up.Close)

			a := w.process("pa")
			id := w.local(a)
			dialDaemon(t, w, a, newExecutor(t), id, allCaps)
			holdRelayCaller(w)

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
			<-reached
			timeoutCause.Store(&sentinel)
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
	})

	t.Run("remote-held online queued internal timeout preserves caller sentinel", func(t *testing.T) {
		onEngines(t, func(t *testing.T, w *world) {
			a, b := w.process("pa"), w.process("pb")
			id := w.local(a)
			w.connect(a, id, &conn{})
			holdRelayCaller(w)

			var timeoutCause atomic.Pointer[error]
			sentinel := errors.New("first-frame timeout")
			ctx, cancel := context.WithCancelCause(context.Background())
			got := make(chan error, 1)
			go func() {
				req := relayTo(id, http.MethodGet, "http://127.0.0.1:1/v1", "")
				req.TimeoutCause = &timeoutCause
				_, err := b.Relay(ctx, req)
				got <- err
			}()

			testkit.Eventually(t, "queued remote online call", testkit.Patience, func() bool {
				calls, err := w.reader().ListCalls(t.Context(), app.CallFilter{Machine: id, States: []domain.CallState{domain.CallQueuedState}})
				return err == nil && len(calls) == 1
			})

			timeoutCause.Store(&sentinel)
			cancel(sentinel)
			err := <-got
			var re *domain.RelayError
			if errors.As(err, &re) || !errors.Is(err, sentinel) {
				t.Fatalf("err = %v (%+v), want sentinel without RelayError", err, re)
			}
		})
	})

	t.Run("ordinary cancel of queued grace call does not block on CancelCall", func(t *testing.T) {
		cancelEntered, releaseCancel := make(chan struct{}), make(chan struct{})
		var releaseOnce sync.Once
		release := func() { releaseOnce.Do(func() { close(releaseCancel) }) }
		t.Cleanup(release)

		w := newWorld(t)
		tx := &hookTx{procAtomic: procAtomic{s: w.store, proc: "pa"}}
		tx.hook = func() {
			close(cancelEntered)
			<-releaseCancel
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

		var queuedID domain.CallID
		testkit.Eventually(t, "queued grace call", testkit.Patience, func() bool {
			calls, err := w.reader().ListCalls(t.Context(), app.CallFilter{Machine: id, States: []domain.CallState{domain.CallQueuedState}})
			if err != nil || len(calls) != 1 {
				return false
			}
			queuedID = calls[0].ID()
			return true
		})

		tx.once.Store(true)
		cancel()
		select {
		case err := <-got:
			var re *domain.RelayError
			if errors.As(err, &re) || !errors.Is(err, context.Canceled) {
				t.Fatalf("err = %v (%+v), want context.Canceled without RelayError", err, re)
			}
		case <-time.After(testkit.Patience):
			t.Fatal("ordinary cancel blocked synchronously on CancelCall")
		}
		select {
		case <-cancelEntered:
		case <-time.After(testkit.Patience):
			t.Fatal("detached cancel never ran")
		}
		release()
		testkit.Eventually(t, "queued grace call canceled asynchronously", testkit.Patience, func() bool {
			return w.call(queuedID).State() == domain.CallEndedState
		})
	})

	t.Run("mid-flight disconnect internal timeout does not block on CancelCall", func(t *testing.T) {
		reached := make(chan struct{})
		cancelEntered, releaseCancel := make(chan struct{}), make(chan struct{})
		var releaseOnce sync.Once
		release := func() { releaseOnce.Do(func() { close(releaseCancel) }) }
		up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			close(reached)
			<-r.Context().Done()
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
		c := dialDaemon(t, w, svc, newExecutor(t), id, allCaps)
		holdRelayCaller(w)

		var timeoutCause atomic.Pointer[error]
		sentinel := errors.New("first-frame timeout")
		ctx, cancel := context.WithCancelCause(context.Background())
		got := make(chan error, 1)
		go func() {
			req := relayTo(id, http.MethodGet, up.URL+"/v1", "")
			req.TimeoutCause = &timeoutCause
			_, err := svc.Relay(ctx, req)
			got <- err
		}()

		<-reached
		c.stop()
		if err := svc.Disconnect(context.Background(), id, c.epoch); err != nil {
			t.Fatal(err)
		}

		tx.once.Store(true)
		timeoutCause.Store(&sentinel)
		cancel(sentinel)
		select {
		case err := <-got:
			var re *domain.RelayError
			if !errors.As(err, &re) || !re.Path || !re.Sent {
				t.Fatalf("err = %v (%+v), want *RelayError{Path:true, Sent:true}", err, re)
			}
		case <-time.After(testkit.Patience):
			t.Fatal("internal timeout attribution blocked on CancelCall")
		}
		select {
		case <-cancelEntered:
		case <-time.After(testkit.Patience):
			t.Fatal("detached cancel never ran")
		}
		release()
	})

	t.Run("user cancel winning race against SetTimeoutCause skips DB snapshot and never blocks", func(t *testing.T) {
		cancelEntered, releaseCancel := make(chan struct{}), make(chan struct{})
		var releaseOnce sync.Once
		release := func() { releaseOnce.Do(func() { close(releaseCancel) }) }
		t.Cleanup(release)

		w := newWorld(t)
		tx := &hookTx{procAtomic: procAtomic{s: w.store, proc: "pa"}}
		tx.hook = func() {
			close(cancelEntered)
			<-releaseCancel
		}
		svc := w.service("pa", func(cfg *app.Config) { cfg.Tx, cfg.Bind = tx, tx.bind })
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

		testkit.Eventually(t, "queued grace call", testkit.Patience, func() bool {
			calls, err := w.reader().ListCalls(t.Context(), app.CallFilter{Machine: id, States: []domain.CallState{domain.CallQueuedState}})
			return err == nil && len(calls) == 1
		})

		tx.once.Store(true)
		// User cancel wins first; internal timer races immediately after storing its cause.
		cancel(context.Canceled)
		timeoutCause.Store(&sentinel)
		select {
		case err := <-got:
			var re *domain.RelayError
			if errors.As(err, &re) || !errors.Is(err, context.Canceled) {
				t.Fatalf("err = %v (%+v), want context.Canceled without RelayError", err, re)
			}
		case <-time.After(testkit.Patience):
			t.Fatal("user cancel blocked on timeout attribution")
		}
		select {
		case <-cancelEntered:
		case <-time.After(testkit.Patience):
			t.Fatal("detached cancel never ran")
		}
		release()
	})
}
