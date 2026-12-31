package app_test

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/clientexec/app"
	clientsql "github.com/mochyai/mochy/internal/clientexec/data/sql"
	"github.com/mochyai/mochy/internal/clientexec/domain"
	"github.com/mochyai/mochy/internal/egress"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/kernel/logicalclock"
	"github.com/mochyai/mochy/internal/kernel/sealbox"
	"github.com/mochyai/mochy/internal/kernel/wallclock"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/query"
	"github.com/mochyai/mochy/internal/store/storetest/matrix"
)

func testBox(t *testing.T) *sealbox.Box {
	t.Helper()
	box, err := sealbox.New(bytes.Repeat([]byte{0x33}, sealbox.KeySize))
	if err != nil {
		t.Fatal(err)
	}
	return box
}

// faultStore wraps app.Store to inject deterministic storage write errors for
// fail-closed coalescer tests (and serves as a second named Store type).
type faultStore struct {
	app.Store
	failAppendAfter atomic.Int64
	appendCalls     atomic.Int64
	appendErr       error
	appendFailed    chan struct{}
	failOnce        sync.Once
	blockAppend     chan struct{}
	appendEntered   chan struct{}
	enterOnce       sync.Once
}

var _ app.Store = (*faultStore)(nil)

func (f *faultStore) AppendChunks(ctx context.Context, id domain.CallID, holderRef kernel.LeaseRef, caller kernel.LeaseRef, expectedSeq kernel.Seq, chunks [][]byte, now time.Time) (kernel.Seq, bool, bool, error) {
	if f.blockAppend != nil {
		if f.appendEntered != nil {
			f.enterOnce.Do(func() { close(f.appendEntered) })
		}
		select {
		case <-f.blockAppend:
		case <-ctx.Done():
			return expectedSeq, false, false, ctx.Err()
		}
	}
	n := f.appendCalls.Add(1)
	if limit := f.failAppendAfter.Load(); limit > 0 && n >= limit {
		if f.appendFailed != nil {
			f.failOnce.Do(func() { close(f.appendFailed) })
		}
		return expectedSeq, false, false, f.appendErr
	}
	return f.Store.AppendChunks(ctx, id, holderRef, caller, expectedSeq, chunks, now)
}

type fakeConn struct {
	onSend   func(callID domain.CallID, spec domain.CallSpec) (bool, error)
	canceled chan domain.CallID
	closed   chan struct{}
	once     sync.Once
}

func newFakeConn(onSend func(callID domain.CallID, spec domain.CallSpec) (bool, error)) *fakeConn {
	return &fakeConn{
		onSend:   onSend,
		canceled: make(chan domain.CallID, 16),
		closed:   make(chan struct{}),
	}
}

func (c *fakeConn) SendCall(_ context.Context, callID domain.CallID, spec domain.CallSpec) (bool, error) {
	if c.onSend == nil {
		return true, nil
	}
	return c.onSend(callID, spec)
}

func (c *fakeConn) CancelCall(callID domain.CallID) {
	select {
	case c.canceled <- callID:
	default:
	}
}

func (c *fakeConn) Close() {
	c.once.Do(func() { close(c.closed) })
}

func countTableRows(t *testing.T, db store.DB, table string) int {
	t.Helper()
	var n int
	if err := db.Read(t.Context(), func(_ context.Context, snap store.Snapshot) error {
		return query.Of(snap).QueryRow("SELECT count(*) FROM " + table).Scan(&n)
	}); err != nil {
		t.Fatal(err)
	}
	return n
}

func holdCallerLease(t *testing.T, db store.DB, key string) (kernel.LeaseRef, func()) {
	t.Helper()
	ctx := t.Context()
	_, done := db.Process().Hold(ctx, key)
	var ref kernel.LeaseRef
	if err := db.InTx(ctx, func(_ context.Context, tx store.Tx) error {
		r, err := db.Leases().Acquire(tx, key)
		if err != nil {
			return err
		}
		tx.OnCommit(func() { ref = r })
		return nil
	}); err != nil {
		done()
		t.Fatalf("acquire caller lease %s: %v", key, err)
	}
	release := sync.OnceFunc(func() {
		_ = db.InTx(context.Background(), func(_ context.Context, tx store.Tx) error {
			if err := db.Leases().Release(tx, ref); err != nil && !errors.Is(err, store.ErrLeaseLost) {
				return err
			}
			return nil
		}) // test cleanup release
		done()
	})
	t.Cleanup(release)
	return ref, release
}

func TestLocalFastPathAndCrossReplicaRelay(t *testing.T) {
	matrix.Run(t, []store.Migrations{clientsql.Migrations()}, func(t *testing.T, db store.DB) {
		st := clientsql.New(db)
		clk := wallclock.Clock{}
		box := testBox(t)

		svcA, err := app.New(app.Config{DB: db, Store: st, Sealer: box, Clock: clk})
		if err != nil {
			t.Fatal(err)
		}
		svcB, err := app.New(app.Config{DB: db, Store: st, Sealer: box, Clock: clk})
		if err != nil {
			t.Fatal(err)
		}

		owner := kernel.OwnerID("owner-1")
		var execID domain.ExecutorID
		conn := newFakeConn(func(callID domain.CallID, spec domain.CallSpec) (bool, error) {
			go func() {
				svcA.OnResponseHead(execID, callID, domain.ResponseHead{
					Status: http.StatusOK,
					Header: http.Header{"X-Echo": {spec.Header.Get("Authorization")}},
				})
				svcA.OnResponseChunk(execID, callID, []byte("hello "))
				svcA.OnResponseChunk(execID, callID, []byte("browser"))
				svcA.OnResponseEnd(execID, callID)
			}()
			return true, nil
		})
		sess, err := svcA.Attach(t.Context(), owner, "tab-1", conn)
		if err != nil {
			t.Fatal(err)
		}
		execID = sess.ExecutorID
		defer svcA.Detach(t.Context(), owner, execID)

		// 1. Local fast path on svcA writes 0 Call/Body rows.
		relayed, err := svcA.Relay(t.Context(), owner, domain.CallSpec{
			Method:         http.MethodPost,
			URL:            "https://api.example.com/v1/chat",
			AllowedBaseURL: "https://api.example.com/v1",
			Header:         http.Header{"Authorization": {"Bearer local-key"}},
			Body:           []byte(`{"prompt":"hi"}`),
		})
		if err != nil {
			t.Fatal(err)
		}
		var got bytes.Buffer
		for chunk, cerr := range relayed.Body {
			if cerr != nil {
				t.Fatal(cerr)
			}
			got.Write(chunk)
		}
		if relayed.Status != http.StatusOK || relayed.Header.Get("X-Echo") != "Bearer local-key" || got.String() != "hello browser" {
			t.Fatalf("local relay = %d %v %q", relayed.Status, relayed.Header, got.String())
		}
		if n := countTableRows(t, db, "clientexec_calls"); n != 0 {
			t.Fatalf("local fast path wrote %d rows to clientexec_calls, want 0", n)
		}
		if n := countTableRows(t, db, "clientexec_bodies"); n != 0 {
			t.Fatalf("local fast path wrote %d rows to clientexec_bodies, want 0", n)
		}

		// 2. Cross-replica relay: caller hits svcB while WS is attached to svcA.
		pumpCtx, cancelPump := context.WithCancel(t.Context())
		defer cancelPump()
		go svcA.PumpRemote(pumpCtx, owner, execID)

		remoteRes, err := svcB.Relay(t.Context(), owner, domain.CallSpec{
			Method:         http.MethodPost,
			URL:            "https://api.example.com/v1/chat",
			AllowedBaseURL: "https://api.example.com/v1",
			Header:         http.Header{"Authorization": {"Bearer remote-key"}},
			Body:           []byte(`{"prompt":"cross"}`),
		})
		if err != nil {
			t.Fatal(err)
		}
		got.Reset()
		for chunk, cerr := range remoteRes.Body {
			if cerr != nil {
				t.Fatal(cerr)
			}
			got.Write(chunk)
		}
		if remoteRes.Status != http.StatusOK || remoteRes.Header.Get("X-Echo") != "Bearer remote-key" || got.String() != "hello browser" {
			t.Fatalf("remote relay = %d %v %q", remoteRes.Status, remoteRes.Header, got.String())
		}
		// Burn-on-dispatch check: no non-NULL sealed_headers or req_body left in clientexec_calls.
		var nonNull int
		if err := db.Read(t.Context(), func(_ context.Context, snap store.Snapshot) error {
			return query.Of(snap).QueryRow(`SELECT count(*) FROM clientexec_calls WHERE sealed_headers IS NOT NULL OR req_body IS NOT NULL`).Scan(&nonNull)
		}); err != nil {
			t.Fatal(err)
		}
		if nonNull != 0 {
			t.Fatalf("burn-on-dispatch left %d rows with sealed_headers or req_body", nonNull)
		}

		// 3. No active executor returns NoExecutor RelayError.
		_, err = svcB.Relay(t.Context(), "other-owner", domain.CallSpec{
			Method: http.MethodGet, URL: "https://api.example.com/v1/models", AllowedBaseURL: "https://api.example.com/v1",
		})
		var re *domain.RelayError
		if !errors.As(err, &re) || !re.NoExecutor {
			t.Fatalf("missing executor err = %v, want RelayError{NoExecutor: true}", err)
		}
	})
}

func TestMultiTabCoexistenceAndFallback(t *testing.T) {
	matrix.Run(t, []store.Migrations{clientsql.Migrations()}, func(t *testing.T, db store.DB) {
		st := clientsql.New(db)
		clk := wallclock.Clock{}
		box := testBox(t)

		svcA, err := app.New(app.Config{DB: db, Store: st, Sealer: box, Clock: clk, MaxConcurrency: 1})
		if err != nil {
			t.Fatal(err)
		}
		svcB, err := app.New(app.Config{DB: db, Store: st, Sealer: box, Clock: clk, MaxConcurrency: 1})
		if err != nil {
			t.Fatal(err)
		}

		owner := kernel.OwnerID("owner-tabs")
		blockTab1 := make(chan struct{})
		tab1Busy := make(chan struct{})
		var exec1, exec2 domain.ExecutorID

		conn1 := newFakeConn(func(callID domain.CallID, _ domain.CallSpec) (bool, error) {
			go func() {
				close(tab1Busy)
				<-blockTab1
				svcA.OnResponseHead(exec1, callID, domain.ResponseHead{Status: http.StatusOK})
				svcA.OnResponseChunk(exec1, callID, []byte("from-tab1"))
				svcA.OnResponseEnd(exec1, callID)
			}()
			return true, nil
		})
		conn2 := newFakeConn(func(callID domain.CallID, _ domain.CallSpec) (bool, error) {
			go func() {
				svcB.OnResponseHead(exec2, callID, domain.ResponseHead{Status: http.StatusOK})
				svcB.OnResponseChunk(exec2, callID, []byte("from-tab2"))
				svcB.OnResponseEnd(exec2, callID)
			}()
			return true, nil
		})

		s1, err := svcA.Attach(t.Context(), owner, "tab-1", conn1)
		if err != nil {
			t.Fatal(err)
		}
		exec1 = s1.ExecutorID
		defer svcA.Detach(t.Context(), owner, exec1)

		s2, err := svcB.Attach(t.Context(), owner, "tab-2", conn2)
		if err != nil {
			t.Fatal(err)
		}
		exec2 = s2.ExecutorID
		defer svcB.Detach(t.Context(), owner, exec2)

		pumpCtx, cancelPump := context.WithCancel(t.Context())
		defer cancelPump()
		go svcB.PumpRemote(pumpCtx, owner, exec2)

		// Occupy tab-1 (MaxConcurrency=1) on svcA.
		call1Done := make(chan error, 1)
		go func() {
			r, err := svcA.Relay(t.Context(), owner, domain.CallSpec{
				Method: http.MethodGet, URL: "https://api.example.com/v1/1", AllowedBaseURL: "https://api.example.com/v1",
			})
			if err != nil {
				call1Done <- err
				return
			}
			for _, cerr := range r.Body {
				if cerr != nil {
					call1Done <- cerr
					return
				}
			}
			call1Done <- nil
		}()
		<-tab1Busy

		// Second call on svcA sees tab-1 busy and falls over to tab-2 on svcB!
		r2, err := svcA.Relay(t.Context(), owner, domain.CallSpec{
			Method: http.MethodGet, URL: "https://api.example.com/v1/2", AllowedBaseURL: "https://api.example.com/v1",
		})
		if err != nil {
			t.Fatalf("fallback Relay to tab-2: %v", err)
		}
		var b2 bytes.Buffer
		for ch, cerr := range r2.Body {
			if cerr != nil {
				t.Fatal(cerr)
			}
			b2.Write(ch)
		}
		if b2.String() != "from-tab2" {
			t.Fatalf("fallback body = %q, want from-tab2", b2.String())
		}
		close(blockTab1)
		if err := <-call1Done; err != nil {
			t.Fatalf("call1 err: %v", err)
		}

		// Revoking tab-1 leaves tab-2 active.
		if err := svcA.Revoke(t.Context(), owner, exec1, "tab-1"); err != nil {
			t.Fatal(err)
		}
		has, err := svcB.HasActiveLease(t.Context(), owner)
		if err != nil || !has {
			t.Fatalf("HasActiveLease after revoking tab-1 = %v, %v; want true", has, err)
		}
	})
}

func TestLocalSendCallPreWriteVsPostWriteMaybeSent(t *testing.T) {
	matrix.Run(t, []store.Migrations{clientsql.Migrations()}, func(t *testing.T, db store.DB) {
		st := clientsql.New(db)
		svc, err := app.New(app.Config{DB: db, Store: st, Sealer: testBox(t), Clock: wallclock.Clock{}})
		if err != nil {
			t.Fatal(err)
		}
		for _, tc := range []struct {
			name      string
			attempted bool
			wantSent  bool
		}{
			{"pre_write_failure", false, false},
			{"post_write_failure", true, true},
		} {
			t.Run(tc.name, func(t *testing.T) {
				owner := kernel.OwnerID("owner-" + tc.name)
				conn := newFakeConn(func(domain.CallID, domain.CallSpec) (bool, error) {
					return tc.attempted, errors.New("broken pipe")
				})
				sess, err := svc.Attach(t.Context(), owner, "tab", conn)
				if err != nil {
					t.Fatal(err)
				}
				defer svc.Detach(t.Context(), owner, sess.ExecutorID)

				_, err = svc.Relay(t.Context(), owner, domain.CallSpec{
					Method: http.MethodPost, URL: "https://api.example.com/v1", AllowedBaseURL: "https://api.example.com/v1",
				})
				var re *domain.RelayError
				if !errors.As(err, &re) || !re.ExecutorLost || re.Sent != tc.wantSent {
					t.Fatalf("Relay err = %+v, want ExecutorLost=true Sent=%v", err, tc.wantSent)
				}
			})
		}

		t.Run("pre_write_attempt_timeout", func(t *testing.T) {
			owner := kernel.OwnerID("owner-pre-timeout")
			obs := new(egress.Observation)
			attemptTimeout := errors.New("attempt timer fired")
			obs.SetTimeoutCause(attemptTimeout)
			callCtx, cancel := context.WithCancelCause(t.Context())
			conn := newFakeConn(func(domain.CallID, domain.CallSpec) (bool, error) {
				cancel(attemptTimeout)
				return false, context.Canceled
			})
			sess, err := svc.Attach(t.Context(), owner, "tab-to", conn)
			if err != nil {
				t.Fatal(err)
			}
			defer svc.Detach(t.Context(), owner, sess.ExecutorID)

			_, err = svc.Relay(callCtx, owner, domain.CallSpec{
				Method: http.MethodPost, URL: "https://api.example.com/v1", AllowedBaseURL: "https://api.example.com/v1",
				TimeoutCause: obs.TimeoutCause(),
			})
			var re *domain.RelayError
			if !errors.As(err, &re) || !re.Timeout || re.Sent || re.ExecutorLost {
				t.Fatalf("pre-write attempt timeout err = %+v, want Timeout=true Sent=false ExecutorLost=false", err)
			}
		})

		t.Run("pre_write_user_cancel", func(t *testing.T) {
			owner := kernel.OwnerID("owner-pre-cancel")
			callCtx, cancel := context.WithCancel(t.Context())
			conn := newFakeConn(func(domain.CallID, domain.CallSpec) (bool, error) {
				cancel()
				return false, context.Canceled
			})
			sess, err := svc.Attach(t.Context(), owner, "tab-uc", conn)
			if err != nil {
				t.Fatal(err)
			}
			defer svc.Detach(t.Context(), owner, sess.ExecutorID)

			_, err = svc.Relay(callCtx, owner, domain.CallSpec{
				Method: http.MethodPost, URL: "https://api.example.com/v1", AllowedBaseURL: "https://api.example.com/v1",
			})
			var re *domain.RelayError
			if errors.As(err, &re) || !errors.Is(err, context.Canceled) {
				t.Fatalf("pre-write user cancel err = %v, want context.Canceled (not RelayError)", err)
			}
		})
	})
}

func TestDrainClosesWSAndSettlesQueuedAndDispatchedCalls(t *testing.T) {
	matrix.Run(t, []store.Migrations{clientsql.Migrations()}, func(t *testing.T, db store.DB) {
		st := clientsql.New(db)
		clk := wallclock.Clock{}
		box := testBox(t)

		svcA, err := app.New(app.Config{DB: db, Store: st, Sealer: box, Clock: clk})
		if err != nil {
			t.Fatal(err)
		}
		svcB, err := app.New(app.Config{DB: db, Store: st, Sealer: box, Clock: clk})
		if err != nil {
			t.Fatal(err)
		}

		owner := kernel.OwnerID("owner-drain")
		dispatchedCh := make(chan domain.CallID, 1)
		conn := newFakeConn(func(callID domain.CallID, _ domain.CallSpec) (bool, error) {
			dispatchedCh <- callID
			return true, nil
		})
		sess, err := svcA.Attach(t.Context(), owner, "tab-drain", conn)
		if err != nil {
			t.Fatal(err)
		}

		// Start PumpRemote to dispatch call #1, then cancel PumpRemote so call #2 stays Queued.
		pumpCtx, cancelPump := context.WithCancel(t.Context())
		pumpDone := make(chan struct{})
		go func() {
			defer close(pumpDone)
			svcA.PumpRemote(pumpCtx, owner, sess.ExecutorID)
		}()

		errDispatched := make(chan error, 1)
		go func() {
			_, err := svcB.Relay(t.Context(), owner, domain.CallSpec{
				Method: http.MethodPost, URL: "https://api.example.com/v1/1", AllowedBaseURL: "https://api.example.com/v1",
			})
			errDispatched <- err
		}()

		<-dispatchedCh
		cancelPump()
		<-pumpDone

		// Call #2 is queued via svcB while PumpRemote is stopped, so it stays Queued.
		errQueued := make(chan error, 1)
		go func() {
			_, err := svcB.Relay(t.Context(), owner, domain.CallSpec{
				Method: http.MethodPost, URL: "https://api.example.com/v1/2", AllowedBaseURL: "https://api.example.com/v1",
			})
			errQueued <- err
		}()

		// Wait until the 2nd call is committed as Queued in DB.
		deadline := time.Now().Add(3 * time.Second)
		for time.Now().Before(deadline) {
			var qCount int
			_ = db.Read(t.Context(), func(_ context.Context, snap store.Snapshot) error {
				return query.Of(snap).QueryRow(`SELECT count(*) FROM clientexec_calls WHERE state = ?`, int64(domain.CallQueued)).Scan(&qCount)
			}) // polling test DB
			if qCount == 1 {
				break
			}
			select {
			case <-t.Context().Done():
				t.Fatal(t.Context().Err())
			case <-time.After(10 * time.Millisecond):
			}
		}

		// Drain svcA: must close WS, settle dispatched call (Sent=true) and queued call (Sent=false), and reject new Attach.
		if err := svcA.Drain(t.Context()); err != nil {
			t.Fatalf("Drain: %v", err)
		}
		select {
		case <-conn.closed:
		case <-time.After(2 * time.Second):
			t.Fatal("Drain did not close WS connection")
		}
		if _, err := svcA.Attach(t.Context(), owner, "tab-new", newFakeConn(nil)); !errors.Is(err, domain.ErrDraining) {
			t.Fatalf("Attach after Drain = %v, want ErrDraining", err)
		}

		select {
		case err := <-errDispatched:
			var re *domain.RelayError
			if !errors.As(err, &re) || !re.ExecutorLost || !re.Sent {
				t.Fatalf("dispatched call after Drain = %+v, want ExecutorLost Sent=true", err)
			}
		case <-time.After(3 * time.Second):
			t.Fatal("dispatched call hung after Drain")
		}
		select {
		case err := <-errQueued:
			var re *domain.RelayError
			if !errors.As(err, &re) || !re.ExecutorLost || re.Sent {
				t.Fatalf("queued call after Drain = %+v, want ExecutorLost Sent=false", err)
			}
		case <-time.After(3 * time.Second):
			t.Fatal("queued call hung after Drain")
		}
	})
}

func TestCrashedHolderReplicaCutoffAnd404LeasePG(t *testing.T) {
	dsn := matrix.PGDatabase(t)
	open := matrix.OpenWith(store.EnginePG, nil)
	dbA, err := open(t.Context(), dsn, []store.Migrations{clientsql.Migrations()})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = dbA.Close() }) // closing test DB A
	dbB, err := open(t.Context(), dsn, []store.Migrations{clientsql.Migrations()})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = dbB.Close() }) // closing test DB B

	clk := wallclock.Clock{}
	box := testBox(t)

	svcA, err := app.New(app.Config{DB: dbA, Store: clientsql.New(dbA), Sealer: box, Clock: clk})
	if err != nil {
		t.Fatal(err)
	}
	svcB, err := app.New(app.Config{DB: dbB, Store: clientsql.New(dbB), Sealer: box, Clock: clk})
	if err != nil {
		t.Fatal(err)
	}

	owner := kernel.OwnerID("owner-crash")
	dispatched := make(chan domain.CallID, 1)
	conn := newFakeConn(func(callID domain.CallID, _ domain.CallSpec) (bool, error) {
		dispatched <- callID
		return true, nil
	})
	sess, err := svcA.Attach(t.Context(), owner, "tab-crash", conn)
	if err != nil {
		t.Fatal(err)
	}
	pumpCtx, cancelPump := context.WithCancel(t.Context())
	defer cancelPump()
	go svcA.PumpRemote(pumpCtx, owner, sess.ExecutorID)

	relayErr := make(chan error, 1)
	go func() {
		_, err := svcB.Relay(t.Context(), owner, domain.CallSpec{
			Method: http.MethodPost, URL: "https://api.example.com/v1/chat", AllowedBaseURL: "https://api.example.com/v1",
		})
		relayErr <- err
	}()
	<-dispatched

	// Replica A dies (Retire marks its process row dead without clean Detach).
	if err := dbA.Process().Retire(t.Context()); err != nil {
		t.Fatalf("Retire replica A: %v", err)
	}

	// Replica B must cut off the remote relay quickly.
	select {
	case err := <-relayErr:
		var re *domain.RelayError
		if !errors.As(err, &re) || !re.ExecutorLost || !re.Sent {
			t.Fatalf("Relay after holder crash = %+v, want ExecutorLost Sent=true", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("remote Relay hung after holder replica crashed")
	}

	// Authoritative online check on replica B reports offline.
	has, err := svcB.HasActiveLease(t.Context(), owner)
	if err != nil || has {
		t.Fatalf("HasActiveLease after crash = %v, %v; want false", has, err)
	}
	// Browser tab renewing lease against replica B gets ErrExecutorNotFound (404).
	if err := svcB.RenewLease(t.Context(), owner, sess.ExecutorID, "tab-crash"); !errors.Is(err, domain.ErrExecutorNotFound) {
		t.Fatalf("RenewLease after crash = %v, want ErrExecutorNotFound", err)
	}
}

func TestCallerTakeoverAndCrashAbortsSilentAndActiveStreams(t *testing.T) {
	matrix.Run(t, []store.Migrations{clientsql.Migrations()}, func(t *testing.T, db store.DB) {
		st := clientsql.New(db)
		box := testBox(t)

		t.Run("LocalSilentTTFT", func(t *testing.T) {
			clk := logicalclock.New(time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC))
			svc, err := app.New(app.Config{DB: db, Store: st, Sealer: box, Clock: clk})
			if err != nil {
				t.Fatal(err)
			}
			owner := kernel.OwnerID("owner-caller-local")
			sent := make(chan domain.CallID, 1)
			conn := newFakeConn(func(callID domain.CallID, _ domain.CallSpec) (bool, error) {
				sent <- callID
				return true, nil
			})
			sess, err := svc.Attach(t.Context(), owner, "tab-local", conn)
			if err != nil {
				t.Fatal(err)
			}
			defer svc.Detach(t.Context(), owner, sess.ExecutorID)

			pumpCtx, cancelPump := context.WithCancel(t.Context())
			defer cancelPump()
			go svc.PumpRemote(pumpCtx, owner, sess.ExecutorID)

			callerRef, releaseCaller := holdCallerLease(t, db, "run/local-silent")
			relayErr := make(chan error, 1)
			go func() {
				_, err := svc.Relay(t.Context(), owner, domain.CallSpec{
					Method: http.MethodPost, URL: "https://api.example.com/v1/chat", AllowedBaseURL: "https://api.example.com/v1",
					Caller: callerRef,
				})
				relayErr <- err
			}()

			gotCallID := <-sent
			// Caller loses its lease during silent TTFT wait.
			releaseCaller()

			// Advance logical clock to trigger RunHoldLoop DeadCallers check.
			deadline := time.Now().Add(3 * time.Second)
			for time.Now().Before(deadline) {
				clk.AdvanceTo(clk.Now().Add(3 * time.Second))
				select {
				case err := <-relayErr:
					var re *domain.RelayError
					if !errors.As(err, &re) || !re.CallerLost {
						t.Fatalf("LocalSilentTTFT err = %+v, want CallerLost", err)
					}
					select {
					case cid := <-conn.canceled:
						if cid != gotCallID {
							t.Fatalf("canceled = %s, want %s", cid, gotCallID)
						}
					case <-time.After(2 * time.Second):
						t.Fatal("browser CancelCall not sent on caller lost")
					}
					return
				case <-time.After(15 * time.Millisecond):
				}
			}
			t.Fatal("LocalSilentTTFT did not abort after caller lease lost")
		})

		t.Run("RemoteSilentTTFT", func(t *testing.T) {
			clk := logicalclock.New(time.Date(2026, 12, 1, 13, 0, 0, 0, time.UTC))
			svcA, err := app.New(app.Config{DB: db, Store: st, Sealer: box, Clock: clk})
			if err != nil {
				t.Fatal(err)
			}
			svcB, err := app.New(app.Config{DB: db, Store: st, Sealer: box, Clock: clk})
			if err != nil {
				t.Fatal(err)
			}
			owner := kernel.OwnerID("owner-caller-remote-silent")
			sent := make(chan domain.CallID, 1)
			conn := newFakeConn(func(callID domain.CallID, _ domain.CallSpec) (bool, error) {
				sent <- callID
				return true, nil
			})
			sess, err := svcA.Attach(t.Context(), owner, "tab-rs", conn)
			if err != nil {
				t.Fatal(err)
			}
			defer svcA.Detach(t.Context(), owner, sess.ExecutorID)

			pumpCtx, cancelPump := context.WithCancel(t.Context())
			defer cancelPump()
			go svcA.PumpRemote(pumpCtx, owner, sess.ExecutorID)

			callerRef, releaseCaller := holdCallerLease(t, db, "run/remote-silent")
			relayErr := make(chan error, 1)
			go func() {
				_, err := svcB.Relay(t.Context(), owner, domain.CallSpec{
					Method: http.MethodPost, URL: "https://api.example.com/v1/chat", AllowedBaseURL: "https://api.example.com/v1",
					Caller: callerRef,
				})
				relayErr <- err
			}()

			gotCallID := <-sent
			releaseCaller()

			deadline := time.Now().Add(3 * time.Second)
			for time.Now().Before(deadline) {
				clk.AdvanceTo(clk.Now().Add(3 * time.Second))
				select {
				case err := <-relayErr:
					var re *domain.RelayError
					if !errors.As(err, &re) || !re.CallerLost {
						t.Fatalf("RemoteSilentTTFT err = %+v, want CallerLost", err)
					}
					select {
					case cid := <-conn.canceled:
						if cid != gotCallID {
							t.Fatalf("canceled = %s, want %s", cid, gotCallID)
						}
					case <-time.After(2 * time.Second):
						t.Fatal("browser CancelCall not sent on remote caller lost")
					}
					return
				case <-time.After(15 * time.Millisecond):
				}
			}
			t.Fatal("RemoteSilentTTFT did not abort after caller lease lost")
		})

		t.Run("RemoteActiveStream", func(t *testing.T) {
			clk := wallclock.Clock{}
			svcA, err := app.New(app.Config{DB: db, Store: st, Sealer: box, Clock: clk})
			if err != nil {
				t.Fatal(err)
			}
			svcB, err := app.New(app.Config{DB: db, Store: st, Sealer: box, Clock: clk})
			if err != nil {
				t.Fatal(err)
			}
			owner := kernel.OwnerID("owner-caller-active")
			var execID domain.ExecutorID
			sendChunk2 := make(chan struct{})
			conn := newFakeConn(func(callID domain.CallID, _ domain.CallSpec) (bool, error) {
				go func() {
					svcA.OnResponseHead(execID, callID, domain.ResponseHead{Status: http.StatusOK})
					svcA.OnResponseChunk(execID, callID, []byte("chunk-1"))
					<-sendChunk2
					svcA.OnResponseChunk(execID, callID, []byte("chunk-2"))
				}()
				return true, nil
			})
			sess, err := svcA.Attach(t.Context(), owner, "tab-active", conn)
			if err != nil {
				t.Fatal(err)
			}
			execID = sess.ExecutorID
			defer svcA.Detach(t.Context(), owner, execID)

			pumpCtx, cancelPump := context.WithCancel(t.Context())
			defer cancelPump()
			go svcA.PumpRemote(pumpCtx, owner, execID)

			callerRef, releaseCaller := holdCallerLease(t, db, "run/remote-active")
			res, err := svcB.Relay(t.Context(), owner, domain.CallSpec{
				Method: http.MethodPost, URL: "https://api.example.com/v1/stream", AllowedBaseURL: "https://api.example.com/v1",
				Caller: callerRef,
			})
			if err != nil {
				t.Fatal(err)
			}

			var gotErr error
			sawChunk1 := false
			for ch, cerr := range res.Body {
				if cerr != nil {
					gotErr = cerr
					break
				}
				if string(ch) == "chunk-1" && !sawChunk1 {
					sawChunk1 = true
					releaseCaller()
					close(sendChunk2)
				}
			}
			var re *domain.RelayError
			if !sawChunk1 || !errors.As(gotErr, &re) || !re.CallerLost {
				t.Fatalf("RemoteActiveStream sawChunk1=%v err=%+v, want CallerLost", sawChunk1, gotErr)
			}
			select {
			case <-conn.canceled:
			case <-time.After(2 * time.Second):
				t.Fatal("browser CancelCall not sent when caller died mid-stream")
			}
		})
	})
}

func TestCoalescerFailClosedOnAppendError(t *testing.T) {
	matrix.Run(t, []store.Migrations{clientsql.Migrations()}, func(t *testing.T, db store.DB) {
		baseStore := clientsql.New(db)
		fStore := &faultStore{
			Store:        baseStore,
			appendErr:    errors.New("injected disk full"),
			appendFailed: make(chan struct{}),
		}
		fStore.failAppendAfter.Store(2)

		clk := wallclock.Clock{}
		box := testBox(t)
		svcA, err := app.New(app.Config{DB: db, Store: fStore, Sealer: box, Clock: clk})
		if err != nil {
			t.Fatal(err)
		}
		svcB, err := app.New(app.Config{DB: db, Store: baseStore, Sealer: box, Clock: clk})
		if err != nil {
			t.Fatal(err)
		}

		owner := kernel.OwnerID("owner-failclosed")
		var execID domain.ExecutorID
		sendMore := make(chan struct{})
		conn := newFakeConn(func(callID domain.CallID, _ domain.CallSpec) (bool, error) {
			go func() {
				svcA.OnResponseHead(execID, callID, domain.ResponseHead{Status: http.StatusOK})
				// 1st chunk flushes immediately (append #1 succeeds).
				svcA.OnResponseChunk(execID, callID, []byte("first"))
				<-sendMore
				// 2nd chunk flushes after the 15ms coalescer window (append #2 fails closed).
				svcA.OnResponseChunk(execID, callID, []byte("second"))
				select {
				case <-fStore.appendFailed:
				case <-time.After(2 * time.Second):
				}
				// Even if browser sends end afterwards, the latched failure must never become clean EOF.
				svcA.OnResponseEnd(execID, callID)
			}()
			return true, nil
		})
		sess, err := svcA.Attach(t.Context(), owner, "tab-fc", conn)
		if err != nil {
			t.Fatal(err)
		}
		execID = sess.ExecutorID
		defer svcA.Detach(t.Context(), owner, execID)

		pumpCtx, cancelPump := context.WithCancel(t.Context())
		defer cancelPump()
		go svcA.PumpRemote(pumpCtx, owner, execID)

		res, err := svcB.Relay(t.Context(), owner, domain.CallSpec{
			Method: http.MethodPost, URL: "https://api.example.com/v1/stream", AllowedBaseURL: "https://api.example.com/v1",
		})
		if err != nil {
			t.Fatal(err)
		}

		var gotErr error
		sawFirst := false
		for ch, cerr := range res.Body {
			if cerr != nil {
				gotErr = cerr
				break
			}
			if string(ch) == "first" && !sawFirst {
				sawFirst = true
				close(sendMore)
			}
		}
		var re *domain.RelayError
		if !sawFirst || !errors.As(gotErr, &re) || re.Code != "relay_write_failed" {
			t.Fatalf("fail-closed stream sawFirst=%v err=%+v, want relay_write_failed", sawFirst, gotErr)
		}
		select {
		case <-conn.canceled:
		case <-time.After(2 * time.Second):
			t.Fatal("fail-closed coalescer did not cancel browser fetch")
		}
	})
}

func TestAbortRemoteDoesNotOverwriteAuthoritativeOutcome(t *testing.T) {
	matrix.Run(t, []store.Migrations{clientsql.Migrations()}, func(t *testing.T, db store.DB) {
		baseStore := clientsql.New(db)
		fStore := &faultStore{
			Store:         baseStore,
			blockAppend:   make(chan struct{}),
			appendEntered: make(chan struct{}),
		}

		clk := wallclock.Clock{}
		box := testBox(t)
		svcA, err := app.New(app.Config{DB: db, Store: fStore, Sealer: box, Clock: clk})
		if err != nil {
			t.Fatal(err)
		}
		svcB, err := app.New(app.Config{DB: db, Store: baseStore, Sealer: box, Clock: clk})
		if err != nil {
			t.Fatal(err)
		}

		owner := kernel.OwnerID("owner-abort-outcome")
		var execID domain.ExecutorID
		gotCallID := make(chan domain.CallID, 1)
		conn := newFakeConn(func(callID domain.CallID, _ domain.CallSpec) (bool, error) {
			gotCallID <- callID
			go func() {
				svcA.OnResponseHead(execID, callID, domain.ResponseHead{Status: http.StatusOK})
				// Triggers immediate AppendChunks which blocks in faultStore until abortRemote cancels callCtx.
				svcA.OnResponseChunk(execID, callID, []byte("blocked"))
			}()
			return true, nil
		})
		sess, err := svcA.Attach(t.Context(), owner, "tab-abort", conn)
		if err != nil {
			t.Fatal(err)
		}
		execID = sess.ExecutorID

		pumpCtx, cancelPump := context.WithCancel(t.Context())
		defer cancelPump()
		go svcA.PumpRemote(pumpCtx, owner, execID)

		res, err := svcB.Relay(t.Context(), owner, domain.CallSpec{
			Method: http.MethodPost, URL: "https://api.example.com/v1/stream", AllowedBaseURL: "https://api.example.com/v1",
		})
		if err != nil {
			t.Fatal(err)
		}
		callID := <-gotCallID

		// Wait until flushRemoteBatch is blocked inside AppendChunks.
		select {
		case <-fStore.appendEntered:
		case <-time.After(3 * time.Second):
			t.Fatal("AppendChunks was not entered")
		}

		// Detach cancels callCtx via abortRemote and settles the call as OutcomeExecutorLost.
		// failClosed must NOT overwrite that with OutcomeFailed("relay_write_failed").
		svcA.Detach(t.Context(), owner, execID)

		var gotErr error
		for _, cerr := range res.Body {
			if cerr != nil {
				gotErr = cerr
				break
			}
		}
		var re *domain.RelayError
		if !errors.As(gotErr, &re) || !re.ExecutorLost || re.Code == "relay_write_failed" {
			t.Fatalf("body err after abortRemote = %+v, want ExecutorLost (not relay_write_failed)", gotErr)
		}
		stored, _, _, err := baseStore.ReadCallPage(t.Context(), callID, 0, 8)
		if err != nil {
			t.Fatal(err)
		}
		if stored.Outcome != domain.OutcomeExecutorLost {
			t.Fatalf("stored outcome = %v (code=%q), want OutcomeExecutorLost", stored.Outcome, stored.ErrCode)
		}
	})
}

func TestTimeoutAttributionConfirmCancel(t *testing.T) {
	matrix.Run(t, []store.Migrations{clientsql.Migrations()}, func(t *testing.T, db store.DB) {
		st := clientsql.New(db)
		clk := wallclock.Clock{}
		box := testBox(t)

		svcA, err := app.New(app.Config{DB: db, Store: st, Sealer: box, Clock: clk})
		if err != nil {
			t.Fatal(err)
		}
		svcB, err := app.New(app.Config{DB: db, Store: st, Sealer: box, Clock: clk})
		if err != nil {
			t.Fatal(err)
		}

		t.Run("QueuedTimeoutIsNotSent", func(t *testing.T) {
			owner := kernel.OwnerID("owner-to-q")
			sess, err := svcA.Attach(t.Context(), owner, "tab-to-q", newFakeConn(nil))
			if err != nil {
				t.Fatal(err)
			}
			defer svcA.Detach(t.Context(), owner, sess.ExecutorID)
			// Intentionally do NOT start PumpRemote so the call stays Queued.

			obs := new(egress.Observation)
			attemptTimeout := errors.New("attempt timer expired")
			obs.SetTimeoutCause(attemptTimeout)
			callCtx, cancelCall := context.WithCancelCause(t.Context())

			errCh := make(chan error, 1)
			go func() {
				_, err := svcB.Relay(callCtx, owner, domain.CallSpec{
					Method: http.MethodPost, URL: "https://api.example.com/v1/chat", AllowedBaseURL: "https://api.example.com/v1",
					TimeoutCause: obs.TimeoutCause(),
				})
				errCh <- err
			}()

			// Wait until call row is queued in DB.
			deadline := time.Now().Add(3 * time.Second)
			for time.Now().Before(deadline) {
				var cnt int
				_ = db.Read(t.Context(), func(_ context.Context, snap store.Snapshot) error {
					return query.Of(snap).QueryRow(`SELECT count(*) FROM clientexec_calls WHERE owner_id = ? AND state = ?`, string(owner), int64(domain.CallQueued)).Scan(&cnt)
				}) // polling test DB
				if cnt == 1 {
					break
				}
				select {
				case <-t.Context().Done():
					t.Fatal(t.Context().Err())
				case <-time.After(10 * time.Millisecond):
				}
			}

			cancelCall(attemptTimeout)
			err = <-errCh
			var re *domain.RelayError
			if !errors.As(err, &re) || !re.Timeout || re.Sent {
				t.Fatalf("queued timeout err = %+v, want Timeout=true Sent=false", err)
			}
		})

		t.Run("DispatchedTimeoutIsMaybeSent", func(t *testing.T) {
			owner := kernel.OwnerID("owner-to-d")
			dispatched := make(chan domain.CallID, 1)
			conn := newFakeConn(func(callID domain.CallID, _ domain.CallSpec) (bool, error) {
				dispatched <- callID
				return true, nil
			})
			sess, err := svcA.Attach(t.Context(), owner, "tab-to-d", conn)
			if err != nil {
				t.Fatal(err)
			}
			defer svcA.Detach(t.Context(), owner, sess.ExecutorID)

			pumpCtx, cancelPump := context.WithCancel(t.Context())
			defer cancelPump()
			go svcA.PumpRemote(pumpCtx, owner, sess.ExecutorID)

			obs := new(egress.Observation)
			attemptTimeout := errors.New("attempt timer expired")
			obs.SetTimeoutCause(attemptTimeout)
			callCtx, cancelCall := context.WithCancelCause(t.Context())

			errCh := make(chan error, 1)
			go func() {
				_, err := svcB.Relay(callCtx, owner, domain.CallSpec{
					Method: http.MethodPost, URL: "https://api.example.com/v1/chat", AllowedBaseURL: "https://api.example.com/v1",
					TimeoutCause: obs.TimeoutCause(),
				})
				errCh <- err
			}()

			<-dispatched
			cancelCall(attemptTimeout)
			err = <-errCh
			var re *domain.RelayError
			if !errors.As(err, &re) || !re.Timeout || !re.Sent {
				t.Fatalf("dispatched timeout err = %+v, want Timeout=true Sent=true", err)
			}
		})
	})
}

func TestRateLimitsAndMaxSessionsPerOwner(t *testing.T) {
	matrix.Run(t, []store.Migrations{clientsql.Migrations()}, func(t *testing.T, db store.DB) {
		clk := logicalclock.New(time.Date(2026, 12, 1, 14, 0, 0, 0, time.UTC))
		svc, err := app.New(app.Config{
			DB:     db,
			Store:  clientsql.New(db),
			Sealer: testBox(t),
			Clock:  clk,
			Limits: domain.RateLimits{
				ConnectsPerMinute:      3,
				LeasesPerMinute:        1,
				RequestsPerMinute:      1,
				MaxSessionsPerOwner:    2,
				TransferBytesPerMinute: 10,
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		owner := kernel.OwnerID("owner-limits")
		var exec1, exec2 domain.ExecutorID
		makeEchoConn := func(idPtr *domain.ExecutorID) *fakeConn {
			return newFakeConn(func(callID domain.CallID, _ domain.CallSpec) (bool, error) {
				go func() {
					svc.OnResponseHead(*idPtr, callID, domain.ResponseHead{Status: http.StatusOK})
					svc.OnResponseChunk(*idPtr, callID, []byte("ok"))
					svc.OnResponseEnd(*idPtr, callID)
				}()
				return true, nil
			})
		}
		s1, err := svc.Attach(t.Context(), owner, "tab-1", makeEchoConn(&exec1))
		if err != nil {
			t.Fatal(err)
		}
		exec1 = s1.ExecutorID
		defer svc.Detach(t.Context(), owner, exec1)

		s2, err := svc.Attach(t.Context(), owner, "tab-2", makeEchoConn(&exec2))
		if err != nil {
			t.Fatal(err)
		}
		exec2 = s2.ExecutorID
		defer svc.Detach(t.Context(), owner, exec2)

		// 3rd session hits MaxSessionsPerOwner (2).
		if _, err := svc.Attach(t.Context(), owner, "tab-3", newFakeConn(nil)); !errors.Is(err, domain.ErrTooManySessions) {
			t.Fatalf("3rd Attach err = %v, want ErrTooManySessions", err)
		}
		// 4th connect attempt hits ConnectsPerMinute (3).
		if _, err := svc.Attach(t.Context(), owner, "tab-4", newFakeConn(nil)); !errors.Is(err, domain.ErrRateLimited) {
			t.Fatalf("4th Attach err = %v, want ErrRateLimited", err)
		}

		// LeasesPerMinute = 1.
		if err := svc.RenewLease(t.Context(), owner, exec1, "tab-1"); err != nil {
			t.Fatalf("1st RenewLease: %v", err)
		}
		if err := svc.RenewLease(t.Context(), owner, exec1, "tab-1"); !errors.Is(err, domain.ErrRateLimited) {
			t.Fatalf("2nd RenewLease = %v, want ErrRateLimited", err)
		}

		// TransferBytesPerMinute = 10 rejects an 11-byte request body (Sent=false).
		// (Use a second owner so RequestsPerMinute stays fresh for the transfer check.)
		ownerT := kernel.OwnerID("owner-xfer")
		sT, err := svc.Attach(t.Context(), ownerT, "tab-t", newFakeConn(nil))
		if err != nil {
			t.Fatal(err)
		}
		defer svc.Detach(t.Context(), ownerT, sT.ExecutorID)
		_, err = svc.Relay(t.Context(), ownerT, domain.CallSpec{
			Method: http.MethodPost, URL: "https://api.example.com/v1", AllowedBaseURL: "https://api.example.com/v1",
			Body: []byte("01234567890"),
		})
		var re *domain.RelayError
		if !errors.As(err, &re) || !re.RateLimited || re.Sent {
			t.Fatalf("transfer limit err = %+v, want RateLimited Sent=false", err)
		}

		// RequestsPerMinute = 1: 1st succeeds, 2nd fails RateLimited.
		r1, err := svc.Relay(t.Context(), owner, domain.CallSpec{
			Method: http.MethodGet, URL: "https://api.example.com/v1", AllowedBaseURL: "https://api.example.com/v1",
		})
		if err != nil {
			t.Fatalf("1st Relay: %v", err)
		}
		for _, cerr := range r1.Body {
			if cerr != nil {
				t.Fatal(cerr)
			}
		}
		_, err = svc.Relay(t.Context(), owner, domain.CallSpec{
			Method: http.MethodGet, URL: "https://api.example.com/v1", AllowedBaseURL: "https://api.example.com/v1",
		})
		if !errors.As(err, &re) || !re.RateLimited || re.Sent {
			t.Fatalf("2nd Relay err = %+v, want RateLimited Sent=false", err)
		}

		// Advancing clock by 1 minute resets rate limit windows.
		clk.AdvanceTo(clk.Now().Add(time.Minute + time.Second))
		if err := svc.RenewLease(t.Context(), owner, exec1, "tab-1"); err != nil {
			t.Fatalf("RenewLease after 1m: %v", err)
		}
	})
}

func TestLocalSlowConsumerAndDetachOnCanceledContext(t *testing.T) {
	matrix.One(t, []store.Migrations{clientsql.Migrations()}, func(t *testing.T, db store.DB) {
		clk := wallclock.Clock{}
		svc, err := app.New(app.Config{DB: db, Store: clientsql.New(db), Sealer: testBox(t), Clock: clk})
		if err != nil {
			t.Fatal(err)
		}
		owner := kernel.OwnerID("owner-burst")
		var execID domain.ExecutorID
		deliveredAll := make(chan struct{})
		conn := newFakeConn(func(callID domain.CallID, _ domain.CallSpec) (bool, error) {
			go func() {
				svc.OnResponseHead(execID, callID, domain.ResponseHead{Status: http.StatusOK})
				for range 128 {
					svc.OnResponseChunk(execID, callID, []byte("x"))
				}
				svc.OnResponseEnd(execID, callID)
				close(deliveredAll)
			}()
			return true, nil
		})
		sess, err := svc.Attach(t.Context(), owner, "tab-burst", conn)
		if err != nil {
			t.Fatal(err)
		}
		execID = sess.ExecutorID

		relayed, err := svc.Relay(t.Context(), owner, domain.CallSpec{
			Method: http.MethodGet, URL: "https://api.example.com/v1/stream", AllowedBaseURL: "https://api.example.com/v1",
		})
		if err != nil {
			t.Fatal(err)
		}
		select {
		case <-deliveredAll:
		case <-time.After(2 * time.Second):
			t.Fatal("OnResponseChunk blocked on unread local stream")
		}
		var got bytes.Buffer
		for ch, cerr := range relayed.Body {
			if cerr != nil {
				t.Fatal(cerr)
			}
			got.Write(ch)
		}
		if got.Len() != 128 {
			t.Fatalf("read %d bytes, want 128", got.Len())
		}

		// Detach on an already-canceled context still revokes the session cleanly.
		canceledCtx, cancel := context.WithCancel(t.Context())
		cancel()
		svc.Detach(canceledCtx, owner, execID)

		has, err := svc.HasActiveLease(t.Context(), owner)
		if err != nil || has {
			t.Fatalf("HasActiveLease after Detach(canceledCtx) = %v, %v; want false", has, err)
		}
	})
}

func TestCrossReplicaCancelForwardsCancelToBrowser(t *testing.T) {
	matrix.Run(t, []store.Migrations{clientsql.Migrations()}, func(t *testing.T, db store.DB) {
		st := clientsql.New(db)
		clk := wallclock.Clock{}
		box := testBox(t)
		svcA, err := app.New(app.Config{DB: db, Store: st, Sealer: box, Clock: clk})
		if err != nil {
			t.Fatal(err)
		}
		svcB, err := app.New(app.Config{DB: db, Store: st, Sealer: box, Clock: clk})
		if err != nil {
			t.Fatal(err)
		}
		owner := kernel.OwnerID("owner-cancel")
		dispatched := make(chan domain.CallID, 1)
		conn := newFakeConn(func(callID domain.CallID, _ domain.CallSpec) (bool, error) {
			dispatched <- callID
			return true, nil
		})
		sess, err := svcA.Attach(t.Context(), owner, "tab-cancel", conn)
		if err != nil {
			t.Fatal(err)
		}
		defer svcA.Detach(t.Context(), owner, sess.ExecutorID)

		pumpCtx, cancelPump := context.WithCancel(t.Context())
		defer cancelPump()
		go svcA.PumpRemote(pumpCtx, owner, sess.ExecutorID)

		callCtx, cancelCall := context.WithCancel(t.Context())
		relayErr := make(chan error, 1)
		go func() {
			_, err := svcB.Relay(callCtx, owner, domain.CallSpec{
				Method: http.MethodPost, URL: "https://api.example.com/v1/chat", AllowedBaseURL: "https://api.example.com/v1",
			})
			relayErr <- err
		}()

		gotCallID := <-dispatched
		cancelCall()
		if err := <-relayErr; !errors.Is(err, context.Canceled) {
			t.Fatalf("Relay err = %v, want context.Canceled", err)
		}
		select {
		case canceledID := <-conn.canceled:
			if canceledID != gotCallID {
				t.Fatalf("canceled call = %s, want %s", canceledID, gotCallID)
			}
		case <-time.After(3 * time.Second):
			t.Fatal("timed out waiting for cross-replica CancelCall")
		}
	})
}
