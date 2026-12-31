package app_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/clientexec/app"
	clientsql "github.com/mochyai/mochy/internal/clientexec/data/sql"
	"github.com/mochyai/mochy/internal/clientexec/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/kernel/logicalclock"
	"github.com/mochyai/mochy/internal/kernel/wallclock"
	relayapp "github.com/mochyai/mochy/internal/relay/app"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/storetest/matrix"
)

// dropHintsStore wraps a real SQL Store and drops all WatchExec/WatchCall/
// WatchLiveness hints so resync timers must drive cross-replica relay progress.
type dropHintsStore struct {
	app.Store
	firstHoldOnce sync.Once
	firstHoldDone chan struct{}
}

func (d *dropHintsStore) CheckHold(ctx context.Context, owner kernel.OwnerID, id domain.ExecutorID, epoch int64, now time.Time) (bool, bool, error) {
	live, pending, err := d.Store.CheckHold(ctx, owner, id, epoch, now)
	if d.firstHoldDone != nil {
		d.firstHoldOnce.Do(func() { close(d.firstHoldDone) })
	}
	return live, pending, err
}

func (d *dropHintsStore) WatchExec(context.Context, domain.ExecutorID) (<-chan struct{}, func()) {
	return make(chan struct{}), func() {}
}

func (d *dropHintsStore) WatchCall(context.Context, domain.CallID) (<-chan struct{}, func()) {
	return make(chan struct{}), func() {}
}

func (d *dropHintsStore) WatchLiveness(context.Context) (<-chan struct{}, func()) {
	return make(chan struct{}), func() {}
}

func TestRemoteRelayDroppedHintsResyncRecovery(t *testing.T) {
	matrix.Reopen(t, []store.Migrations{clientsql.Migrations()}, "", func(t *testing.T, open func(*testing.T) store.DB) {
		dbA := open(t)
		// PG allows distinct replica DB handles (distinct Process identities)
		// against one database; SQLite holds an exclusive single-process lock.
		dbB := dbA
		if dbA.Engine() == store.EnginePG {
			dbB = open(t)
		}
		clk := logicalclock.New(time.Unix(1_700_000_000, 0))
		firstHoldDone := make(chan struct{})
		stA := &dropHintsStore{Store: clientsql.New(dbA), firstHoldDone: firstHoldDone}
		stB := &dropHintsStore{Store: clientsql.New(dbB)}
		box := testBox(t)

		svcA, err := app.New(app.Config{DB: dbA, Store: stA, Sealer: box, Clock: clk})
		if err != nil {
			t.Fatal(err)
		}
		svcB, err := app.New(app.Config{DB: dbB, Store: stB, Sealer: box, Clock: clk})
		if err != nil {
			t.Fatal(err)
		}
		owner := kernel.OwnerID("owner-dropped-hints")
		var execID domain.ExecutorID
		browserEnded := make(chan struct{})
		conn := newFakeConn(func(callID domain.CallID, _ domain.CallSpec) (bool, error) {
			go func() {
				svcA.OnResponseHead(execID, callID, domain.ResponseHead{Status: http.StatusOK})
				svcA.OnResponseChunk(execID, callID, []byte("resync-"))
				svcA.OnResponseChunk(execID, callID, []byte("ok"))
				svcA.OnResponseEnd(execID, callID)
				close(browserEnded)
			}()
			return true, nil
		})
		sess, err := svcA.Attach(t.Context(), owner, "tab-nohints", conn)
		if err != nil {
			t.Fatal(err)
		}
		execID = sess.ExecutorID
		defer svcA.Detach(t.Context(), owner, execID)

		pumpCtx, cancelPump := context.WithCancel(t.Context())
		defer cancelPump()
		go svcA.PumpRemote(pumpCtx, owner, execID)

		// Ensure the initial PumpRemote tick has finished before svcB enqueues,
		// so claiming is guaranteed to be driven by the 5s holdResyncInterval.
		select {
		case <-firstHoldDone:
		case <-time.After(5 * time.Second):
			t.Fatal("timed out waiting for initial PumpRemote hold tick")
		}

		type relayResult struct {
			body string
			err  error
		}
		done := make(chan relayResult, 1)
		go func() {
			rel, rerr := svcB.Relay(t.Context(), owner, domain.CallSpec{
				Method:         http.MethodPost,
				URL:            "https://api.example.com/v1/chat",
				AllowedBaseURL: "https://api.example.com/v1",
				Timeout:        10 * time.Minute,
			})
			if rerr != nil {
				done <- relayResult{err: rerr}
				return
			}
			var buf bytes.Buffer
			for ch, cerr := range rel.Body {
				if cerr != nil {
					done <- relayResult{err: cerr}
					return
				}
				buf.Write(ch)
			}
			done <- relayResult{body: buf.String()}
		}()

		// Wait until svcB has actually enqueued the remote call before advancing
		// the logical clock so we never advance past LeaseTTL (90s) under load.
		waitPending := time.NewTimer(10 * time.Second)
		defer waitPending.Stop()
		poll := time.NewTicker(25 * time.Millisecond)
		defer poll.Stop()
		for {
			_, hasPending, perr := stA.Store.CheckHold(t.Context(), owner, execID, sess.Epoch, clk.Now())
			if perr != nil {
				t.Fatal(perr)
			}
			if hasPending {
				break
			}
			select {
			case res := <-done:
				t.Fatalf("remote relay returned early before enqueue: %+v", res)
			case <-poll.C:
			case <-waitPending.C:
				t.Fatal("timed out waiting for svcB to enqueue remote call")
			}
		}

		// Step 1: advance past holdResyncInterval (5s) until PumpRemote claims,
		// executes, and commits the full response despite dropped WatchExec hints.
		endedTimer := time.NewTimer(10 * time.Second)
		defer endedTimer.Stop()
	waitEnded:
		for {
			clk.AdvanceTo(clk.Now().Add(5 * time.Second))
			select {
			case <-browserEnded:
				break waitEnded
			case res := <-done:
				if res.err != nil {
					t.Fatalf("remote relay with dropped hints failed: %v", res.err)
				}
				if res.body != "resync-ok" {
					t.Fatalf("body = %q, want resync-ok", res.body)
				}
				return
			case <-poll.C:
			case <-endedTimer.C:
				t.Fatal("timed out waiting for PumpRemote to finish call via resync")
			}
		}

		// Step 2: advance past remoteStreamResync (5s) so svcB reads the
		// committed head and body despite dropped WatchCall hints.
		deadline := time.NewTimer(10 * time.Second)
		defer deadline.Stop()
		for {
			clk.AdvanceTo(clk.Now().Add(5 * time.Second))
			select {
			case res := <-done:
				if res.err != nil {
					t.Fatalf("remote relay with dropped hints failed: %v", res.err)
				}
				if res.body != "resync-ok" {
					t.Fatalf("body = %q, want resync-ok", res.body)
				}
				return
			case <-poll.C:
			case <-deadline.C:
				t.Fatal("timed out waiting for dropped-hints resync recovery")
			}
		}
	})
}

func TestLocalBusySessionExcludedFromRemoteLoopback(t *testing.T) {
	matrix.Run(t, []store.Migrations{clientsql.Migrations()}, func(t *testing.T, db store.DB) {
		clk := wallclock.Clock{}
		st := clientsql.New(db)
		box := testBox(t)

		// Replica A has MaxConcurrency=1 so a single in-flight call makes tabA busy.
		svcA, err := app.New(app.Config{DB: db, Store: st, Sealer: box, Clock: clk, MaxConcurrency: 1})
		if err != nil {
			t.Fatal(err)
		}
		svcB, err := app.New(app.Config{DB: db, Store: st, Sealer: box, Clock: clk, MaxConcurrency: 4})
		if err != nil {
			t.Fatal(err)
		}
		owner := kernel.OwnerID("owner-busy-exclude")

		releaseFirst := make(chan struct{})
		firstInFlight := make(chan struct{}, 1)
		var execA domain.ExecutorID
		connA := newFakeConn(func(callID domain.CallID, _ domain.CallSpec) (bool, error) {
			select {
			case firstInFlight <- struct{}{}:
			default:
			}
			go func() {
				svcA.OnResponseHead(execA, callID, domain.ResponseHead{Status: http.StatusOK})
				<-releaseFirst
				svcA.OnResponseChunk(execA, callID, []byte("from-A"))
				svcA.OnResponseEnd(execA, callID)
			}()
			return true, nil
		})
		sessA, err := svcA.Attach(t.Context(), owner, "tab-a", connA)
		if err != nil {
			t.Fatal(err)
		}
		execA = sessA.ExecutorID
		defer svcA.Detach(t.Context(), owner, execA)

		// Start first call on A to saturate its 1 slot.
		rel1, err := svcA.Relay(t.Context(), owner, domain.CallSpec{
			Method: http.MethodPost, URL: "https://api.example.com/v1/one", AllowedBaseURL: "https://api.example.com/v1",
		})
		if err != nil {
			t.Fatalf("first Relay on A: %v", err)
		}
		<-firstInFlight

		// With NO remote tab, second Relay on A must NOT loop back to tabA via PG:
		// it must return executor_busy immediately (Sent=false).
		_, err = svcA.Relay(t.Context(), owner, domain.CallSpec{
			Method: http.MethodPost, URL: "https://api.example.com/v1/two", AllowedBaseURL: "https://api.example.com/v1",
		})
		var re *domain.RelayError
		if !errors.As(err, &re) || !re.Busy || re.Sent {
			t.Fatalf("second Relay with only busy local tab = %v, want Busy=true Sent=false", err)
		}

		// Attach a free remote tab on replica B: second Relay on A must route to B!
		var execB domain.ExecutorID
		connB := newFakeConn(func(callID domain.CallID, _ domain.CallSpec) (bool, error) {
			go func() {
				svcB.OnResponseHead(execB, callID, domain.ResponseHead{Status: http.StatusOK})
				svcB.OnResponseChunk(execB, callID, []byte("from-B"))
				svcB.OnResponseEnd(execB, callID)
			}()
			return true, nil
		})
		sessB, err := svcB.Attach(t.Context(), owner, "tab-b", connB)
		if err != nil {
			t.Fatal(err)
		}
		execB = sessB.ExecutorID
		defer svcB.Detach(t.Context(), owner, execB)

		pumpCtx, cancelPump := context.WithCancel(t.Context())
		defer cancelPump()
		go svcB.PumpRemote(pumpCtx, owner, execB)

		rel2, err := svcA.Relay(t.Context(), owner, domain.CallSpec{
			Method: http.MethodPost, URL: "https://api.example.com/v1/three", AllowedBaseURL: "https://api.example.com/v1",
		})
		if err != nil {
			t.Fatalf("Relay routing to remote free tab B: %v", err)
		}
		var got2 bytes.Buffer
		for ch, cerr := range rel2.Body {
			if cerr != nil {
				t.Fatal(cerr)
			}
			got2.Write(ch)
		}
		if got2.String() != "from-B" {
			t.Fatalf("remote tab B body = %q, want from-B", got2.String())
		}

		close(releaseFirst)
		for _, cerr := range rel1.Body {
			if cerr != nil {
				t.Fatal(cerr)
			}
		}
	})
}

func TestPrivateCallerLeaseReleasedOnCtxCancelWithoutIteratingBody(t *testing.T) {
	matrix.Run(t, []store.Migrations{clientsql.Migrations()}, func(t *testing.T, db store.DB) {
		clk := wallclock.Clock{}
		svc, err := app.New(app.Config{DB: db, Store: clientsql.New(db), Sealer: testBox(t), Clock: clk})
		if err != nil {
			t.Fatal(err)
		}
		owner := kernel.OwnerID("owner-priv-cancel")
		var execID domain.ExecutorID
		conn := newFakeConn(func(callID domain.CallID, _ domain.CallSpec) (bool, error) {
			go func() {
				svc.OnResponseHead(execID, callID, domain.ResponseHead{Status: http.StatusOK})
				svc.OnResponseChunk(execID, callID, []byte("chunk"))
			}()
			return true, nil
		})
		sess, err := svc.Attach(t.Context(), owner, "tab-priv-cancel", conn)
		if err != nil {
			t.Fatal(err)
		}
		execID = sess.ExecutorID
		defer svc.Detach(t.Context(), owner, execID)

		reqID := kernel.RequestID("req-uniterated-body")
		callCtx, cancel := context.WithCancel(t.Context())
		_, err = svc.Relay(callCtx, owner, domain.CallSpec{
			RequestID:      reqID,
			Method:         http.MethodPost,
			URL:            "https://api.example.com/v1/messages",
			AllowedBaseURL: "https://api.example.com/v1",
		})
		if err != nil {
			t.Fatalf("Relay: %v", err)
		}
		// Never iterate res.Body; cancel callCtx instead.
		cancel()

		key := relayapp.PrivateCallerKey(reqID)
		deadline := time.NewTimer(5 * time.Second)
		defer deadline.Stop()
		tick := time.NewTicker(20 * time.Millisecond)
		defer tick.Stop()
		for {
			var count int
			if err := db.Read(t.Context(), func(_ context.Context, snap store.Snapshot) error {
				infos, rerr := db.Leases().Get(snap, key)
				if rerr != nil {
					return rerr
				}
				count = len(infos)
				return nil
			}); err != nil {
				t.Fatal(err)
			}
			if count == 0 {
				return
			}
			select {
			case <-tick.C:
			case <-deadline.C:
				t.Fatalf("private caller lease %q was not released after ctx cancel without iterating Body", key)
			}
		}
	})
}

func TestLocalPostSendBrowserErrorKeepsSentAndSkipsSecondTab(t *testing.T) {
	matrix.Run(t, []store.Migrations{clientsql.Migrations()}, func(t *testing.T, db store.DB) {
		for _, code := range []string{"executor_busy", "invalid_request"} {
			t.Run(code, func(t *testing.T) {
				clk := logicalclock.New(time.Date(2026, 12, 1, 14, 0, 0, 0, time.UTC))
				svc, err := app.New(app.Config{DB: db, Store: clientsql.New(db), Sealer: testBox(t), Clock: clk})
				if err != nil {
					t.Fatal(err)
				}
				owner := kernel.OwnerID("owner-postsend-" + code)
				var tab1Calls, tab2Calls atomic.Int32
				var exec2 domain.ExecutorID

				conn1 := newFakeConn(func(domain.CallID, domain.CallSpec) (bool, error) {
					tab1Calls.Add(1)
					return true, nil
				})
				conn2 := newFakeConn(func(callID domain.CallID, _ domain.CallSpec) (bool, error) {
					tab2Calls.Add(1)
					go svc.OnCallError(exec2, callID, code, "browser reported "+code)
					return true, nil
				})

				s1, err := svc.Attach(t.Context(), owner, "tab-older", conn1)
				if err != nil {
					t.Fatal(err)
				}
				defer svc.Detach(t.Context(), owner, s1.ExecutorID)

				clk.AdvanceTo(clk.Now().Add(time.Second))
				s2, err := svc.Attach(t.Context(), owner, "tab-newer", conn2)
				if err != nil {
					t.Fatal(err)
				}
				exec2 = s2.ExecutorID
				defer svc.Detach(t.Context(), owner, exec2)

				_, err = svc.Relay(t.Context(), owner, domain.CallSpec{
					Method:         http.MethodPost,
					URL:            "https://api.example.com/v1/chat",
					AllowedBaseURL: "https://api.example.com/v1",
					Timeout:        time.Minute,
				})
				var re *domain.RelayError
				if !errors.As(err, &re) || !re.Sent || re.Code != code {
					t.Fatalf("Relay err = %+v, want RelayError{Code:%q, Sent:true}", err, code)
				}
				if tab2Calls.Load() != 1 || tab1Calls.Load() != 0 {
					t.Fatalf("tab calls = (tab2=%d, tab1=%d), want (1, 0) (no retry on second tab after write)", tab2Calls.Load(), tab1Calls.Load())
				}
			})
		}
	})
}

func TestRemotePrefixChunksPreservedBeforeBrowserError(t *testing.T) {
	matrix.Run(t, []store.Migrations{clientsql.Migrations()}, func(t *testing.T, db store.DB) {
		clk := wallclock.Clock{}
		st := clientsql.New(db)
		box := testBox(t)

		svcA, err := app.New(app.Config{DB: db, Store: st, Sealer: box, Clock: clk})
		if err != nil {
			t.Fatal(err)
		}
		svcB, err := app.New(app.Config{DB: db, Store: st, Sealer: box, Clock: clk})
		if err != nil {
			t.Fatal(err)
		}
		owner := kernel.OwnerID("owner-prefix-err")
		var execID domain.ExecutorID
		conn := newFakeConn(func(callID domain.CallID, _ domain.CallSpec) (bool, error) {
			go func() {
				svcA.OnResponseHead(execID, callID, domain.ResponseHead{Status: http.StatusOK})
				svcA.OnResponseChunk(execID, callID, []byte("chunk-1-"))
				svcA.OnResponseChunk(execID, callID, []byte("chunk-2-"))
				svcA.OnCallError(execID, callID, "CLIENT_FETCH_FAILED", "mid-stream boom")
			}()
			return true, nil
		})
		sess, err := svcA.Attach(t.Context(), owner, "tab-prefix", conn)
		if err != nil {
			t.Fatal(err)
		}
		execID = sess.ExecutorID
		defer svcA.Detach(t.Context(), owner, execID)

		pumpCtx, cancelPump := context.WithCancel(t.Context())
		defer cancelPump()
		go svcA.PumpRemote(pumpCtx, owner, execID)

		rel, err := svcB.Relay(t.Context(), owner, domain.CallSpec{
			Method:         http.MethodPost,
			URL:            "https://api.example.com/v1/chat",
			AllowedBaseURL: "https://api.example.com/v1",
		})
		if err != nil {
			t.Fatalf("Relay head: %v", err)
		}
		var (
			buf     bytes.Buffer
			lastErr error
		)
		for ch, cerr := range rel.Body {
			if cerr != nil {
				lastErr = cerr
				break
			}
			buf.Write(ch)
		}
		if buf.String() != "chunk-1-chunk-2-" {
			t.Fatalf("prefix bytes = %q, want %q", buf.String(), "chunk-1-chunk-2-")
		}
		var re *domain.RelayError
		if !errors.As(lastErr, &re) || !re.Sent || re.Code != "CLIENT_FETCH_FAILED" {
			t.Fatalf("stream error = %+v, want CLIENT_FETCH_FAILED Sent=true", lastErr)
		}
	})
}

func TestLocalRelayDrainsAllChunksWhenDoneRacesWake(t *testing.T) {
	matrix.Run(t, []store.Migrations{clientsql.Migrations()}, func(t *testing.T, db store.DB) {
		clk := wallclock.Clock{}
		svc, err := app.New(app.Config{DB: db, Store: clientsql.New(db), Sealer: testBox(t), Clock: clk})
		if err != nil {
			t.Fatal(err)
		}
		owner := kernel.OwnerID("owner-drain-chunks")
		const totalChunks = 32
		var want bytes.Buffer
		for i := range totalChunks {
			fmt.Fprintf(&want, "[%02d]", i)
		}

		var execID domain.ExecutorID
		conn := newFakeConn(func(callID domain.CallID, _ domain.CallSpec) (bool, error) {
			go func() {
				svc.OnResponseHead(execID, callID, domain.ResponseHead{Status: http.StatusOK})
				for i := range totalChunks {
					svc.OnResponseChunk(execID, callID, fmt.Appendf(nil, "[%02d]", i))
				}
				svc.OnResponseEnd(execID, callID)
			}()
			return true, nil
		})
		sess, err := svc.Attach(t.Context(), owner, "tab-drain-race", conn)
		if err != nil {
			t.Fatal(err)
		}
		execID = sess.ExecutorID
		defer svc.Detach(t.Context(), owner, execID)

		for iter := range 10 {
			rel, err := svc.Relay(t.Context(), owner, domain.CallSpec{
				Method:         http.MethodPost,
				URL:            "https://api.example.com/v1/stream",
				AllowedBaseURL: "https://api.example.com/v1",
			})
			if err != nil {
				t.Fatalf("iter %d Relay: %v", iter, err)
			}
			var got bytes.Buffer
			for ch, cerr := range rel.Body {
				if cerr != nil {
					t.Fatalf("iter %d Body err: %v", iter, cerr)
				}
				got.Write(ch)
			}
			if got.String() != want.String() {
				t.Fatalf("iter %d drained = %q, want %q", iter, got.String(), want.String())
			}
		}
	})
}
