package sql_test

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	clientexecsql "github.com/mochyai/mochy/internal/clientexec/data/sql"
	"github.com/mochyai/mochy/internal/clientexec/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/query"
	"github.com/mochyai/mochy/internal/store/storetest"
	"github.com/mochyai/mochy/internal/store/storetest/matrix"
)

func TestMigrationParity(t *testing.T) {
	matrix.CheckMigrationParity(t, []store.Migrations{clientexecsql.Migrations()})
}

func TestStoreMatrix(t *testing.T) {
	matrix.Run(t, []store.Migrations{clientexecsql.Migrations()}, func(t *testing.T, db store.DB) {
		storetest.CheckLogShape(t, db, "clientexec_bodies")

		st := clientexecsql.New(db)
		ctx := t.Context()
		now := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
		owner := kernel.OwnerID("owner-1")

		execID := domain.ExecutorID("11111111-1111-4111-8111-111111111111")
		_, doneHold := db.Process().Hold(ctx, domain.LeaseKey(execID))
		defer doneHold()

		sess, err := st.AttachSession(ctx, owner, execID, "inst-1", now, now.Add(domain.LeaseTTL), 2)
		if err != nil {
			t.Fatalf("AttachSession: %v", err)
		}
		if sess.Epoch != 1 {
			t.Fatalf("Epoch = %d, want 1", sess.Epoch)
		}

		// MaxSessionsPerOwner cap: 2nd succeeds, 3rd returns ErrTooManySessions.
		exec2 := domain.ExecutorID("22222222-2222-4222-8222-222222222222")
		_, doneHold2 := db.Process().Hold(ctx, domain.LeaseKey(exec2))
		defer doneHold2()
		sess2, err := st.AttachSession(ctx, owner, exec2, "inst-2", now, now.Add(domain.LeaseTTL), 2)
		if err != nil {
			t.Fatalf("AttachSession #2: %v", err)
		}
		exec3 := domain.ExecutorID("33333333-3333-4333-8333-333333333333")
		_, doneHold3 := db.Process().Hold(ctx, domain.LeaseKey(exec3))
		defer doneHold3()
		if _, err := st.AttachSession(ctx, owner, exec3, "inst-3", now, now.Add(domain.LeaseTTL), 2); !errors.Is(err, domain.ErrTooManySessions) {
			t.Fatalf("AttachSession #3 err = %v, want ErrTooManySessions", err)
		}

		// ActiveSessions returns both live sessions.
		active, err := st.ActiveSessions(ctx, owner, now)
		if err != nil || len(active) != 2 {
			t.Fatalf("ActiveSessions = %v, %v", active, err)
		}

		// VerifyLocalAdmit checks session + caller liveness in one snapshot.
		sLive, cLive, err := st.VerifyLocalAdmit(ctx, owner, execID, sess.Epoch, kernel.LeaseRef{}, now)
		if err != nil || !sLive || !cLive {
			t.Fatalf("VerifyLocalAdmit live = %v, %v, %v", sLive, cLive, err)
		}
		sLive, cLive, err = st.VerifyLocalAdmit(ctx, owner, execID, sess.Epoch, kernel.LeaseRef{Key: "missing/caller", Gen: 1}, now)
		if err != nil || !sLive || cLive {
			t.Fatalf("VerifyLocalAdmit dead caller = %v, %v, %v", sLive, cLive, err)
		}

		// Wrong instance cannot renew; matching instance renews.
		ok, err := st.RenewSession(ctx, owner, execID, "wrong-inst", now, now.Add(2*domain.LeaseTTL))
		if err != nil || ok {
			t.Fatalf("RenewSession wrong instance = %v, %v", ok, err)
		}
		ok, err = st.RenewSession(ctx, owner, execID, "inst-1", now, now.Add(2*domain.LeaseTTL))
		if err != nil || !ok {
			t.Fatalf("RenewSession matching = %v, %v", ok, err)
		}

		// Enqueue, burn-on-dispatch claim, stream head + chunks + finalChunks, read.
		call := domain.StoredCall{
			ID:            "11111111-2222-4333-8444-555555555555",
			ExecutorID:    execID,
			Owner:         owner,
			Epoch:         sess.Epoch,
			Method:        http.MethodPost,
			URL:           "https://api.example.com/v1/chat",
			BoundURL:      "https://api.example.com/v1",
			SealedHeaders: domain.SealedHeaders("ciphertext"),
			ReqBody:       []byte(`{"hello":"world"}`),
			Deadline:      now.Add(5 * time.Second),
			State:         domain.CallQueued,
			CreatedAt:     now,
		}
		if err := st.EnqueueCall(ctx, call, sess.LeaseRef(), now); err != nil {
			t.Fatalf("EnqueueCall: %v", err)
		}
		claimed, err := st.ClaimPendingCalls(ctx, execID, sess.LeaseRef(), 4, now)
		if err != nil || len(claimed) != 1 || claimed[0].ID != call.ID {
			t.Fatalf("ClaimPendingCalls = %v, %v", claimed, err)
		}
		if string(claimed[0].SealedHeaders) != "ciphertext" || string(claimed[0].ReqBody) != `{"hello":"world"}` {
			t.Fatalf("claimed payload missing: sealed=%q body=%q", claimed[0].SealedHeaders, claimed[0].ReqBody)
		}
		// Burn-on-dispatch: DB row must now have NULL sealed_headers and req_body.
		storedAfterClaim, _, _, err := st.ReadCallPage(ctx, call.ID, 0, 16)
		if err != nil {
			t.Fatalf("ReadCallPage after claim: %v", err)
		}
		if len(storedAfterClaim.SealedHeaders) != 0 || len(storedAfterClaim.ReqBody) != 0 || !storedAfterClaim.Dispatched {
			t.Fatalf("burn-on-dispatch violated: sealed=%d body=%d dispatched=%v",
				len(storedAfterClaim.SealedHeaders), len(storedAfterClaim.ReqBody), storedAfterClaim.Dispatched)
		}
		// Second claim returns nothing.
		again, err := st.ClaimPendingCalls(ctx, execID, sess.LeaseRef(), 4, now)
		if err != nil || len(again) != 0 {
			t.Fatalf("second ClaimPendingCalls = %v, %v", again, err)
		}

		callerLost, canceled, err := st.WriteResponseHead(ctx, call.ID, sess.LeaseRef(), kernel.LeaseRef{}, http.StatusOK, http.Header{"Content-Type": {"text/event-stream"}}, now)
		if err != nil || callerLost || canceled {
			t.Fatalf("WriteResponseHead = %v, %v, %v", callerLost, canceled, err)
		}
		seq, callerLost, canceled, err := st.AppendChunks(ctx, call.ID, sess.LeaseRef(), kernel.LeaseRef{}, 0, [][]byte{[]byte("part-1"), []byte("part-2")}, now)
		if err != nil || callerLost || canceled || seq != 2 {
			t.Fatalf("AppendChunks = seq=%d lost=%v canceled=%v err=%v", seq, callerLost, canceled, err)
		}
		callerLost, canceled, err = st.FinishCall(ctx, call.ID, sess.LeaseRef(), kernel.LeaseRef{}, seq, [][]byte{[]byte("part-3")}, domain.OutcomeOK, "", "", now)
		if err != nil || callerLost || canceled {
			t.Fatalf("FinishCall: lost=%v canceled=%v err=%v", callerLost, canceled, err)
		}
		got, chunks, holderLive, err := st.ReadCallPage(ctx, call.ID, 0, 16)
		if err != nil {
			t.Fatalf("ReadCallPage: %v", err)
		}
		if got.StatusCode != http.StatusOK || got.State != domain.CallEnded || got.Outcome != domain.OutcomeOK || !holderLive || len(chunks) != 3 {
			t.Fatalf("ReadCallPage = %+v chunks=%d holderLive=%v", got, len(chunks), holderLive)
		}
		if !bytes.Equal(chunks[0].Data, []byte("part-1")) || !bytes.Equal(chunks[1].Data, []byte("part-2")) || !bytes.Equal(chunks[2].Data, []byte("part-3")) {
			t.Fatalf("chunks = %+v", chunks)
		}

		// Legacy 0001 tables coexist cleanly and are purged by PurgeExpired.
		if err := db.InTx(ctx, func(_ context.Context, tx store.Tx) error {
			q := query.Of(tx)
			if _, err := q.Exec(`INSERT INTO client_executor_leases (executor_id, owner_id, instance_id, holder_id, expires_at_ms, created_at_ms) VALUES ('old-1', 'owner-1', 'inst-old', 'h', ?, ?)`,
				now.Add(-time.Minute).UnixMilli(), now.Add(-2*time.Minute).UnixMilli()); err != nil {
				return err
			}
			if _, err := q.Exec(`INSERT INTO client_executor_calls (call_id, executor_id, owner_id, method, url, allowed_base_url, sealed_headers, body, timeout_ms, state, status_code, resp_headers_json, err_code, err_message, created_at_ms, updated_at_ms) VALUES ('old-c1', 'old-1', 'owner-1', 'POST', 'https://a', 'https://a', ?, ?, 1000, 'done', 200, '{}', '', '', ?, ?)`,
				[]byte("x"), []byte("y"), now.Add(-time.Hour).UnixMilli(), now.Add(-time.Hour).UnixMilli()); err != nil {
				return err
			}
			_, err := q.Exec(`INSERT INTO client_executor_chunks (call_id, seq, data) VALUES ('old-c1', 1, ?)`, []byte("z"))
			return err
		}); err != nil {
			t.Fatalf("seed legacy 0001 rows: %v", err)
		}

		// Enqueue an active call on exec2 that must NOT be deleted by PurgeExpired while open.
		openCall := domain.StoredCall{
			ID:         "44444444-5555-4666-8777-888888888888",
			ExecutorID: exec2,
			Owner:      owner,
			Epoch:      sess2.Epoch,
			Method:     http.MethodGet,
			URL:        "https://api.example.com/v1/models",
			BoundURL:   "https://api.example.com/v1",
			Deadline:   now.Add(2 * time.Hour),
			State:      domain.CallQueued,
			CreatedAt:  now,
		}
		if err := st.EnqueueCall(ctx, openCall, sess2.LeaseRef(), now); err != nil {
			t.Fatalf("EnqueueCall open: %v", err)
		}

		// Revoke exec1 removes session, releases lease, and immediately forgets the one-shot lease key.
		revoked, err := st.RevokeSession(ctx, owner, execID, "inst-1", now)
		if err != nil || !revoked {
			t.Fatalf("RevokeSession = %v, %v", revoked, err)
		}
		if revInfos, rerr := readLeases(ctx, db, domain.LeaseKey(execID)); rerr != nil || len(revInfos) != 0 {
			t.Fatalf("RevokeSession did not forget lease key: %+v, err=%v", revInfos, rerr)
		}

		// PurgeExpired at now+20m deletes terminal call.ID + its body rows while
		// leaving legacy 0001 tables untouched for rollback safety. Exec2's
		// session expires and settles openCall to Ended (not deleted yet since
		// ended_at_ms == now+20m > cutoff).
		purgeAt := now.Add(20 * time.Minute)
		if err := st.PurgeExpired(ctx, purgeAt, purgeAt.Add(-domain.CallRetention)); err != nil {
			t.Fatalf("PurgeExpired: %v", err)
		}
		if _, _, _, err := st.ReadCallPage(ctx, call.ID, 0, 16); !errors.Is(err, domain.ErrInvalidRequest) {
			t.Fatalf("purged terminal call still readable: %v", err)
		}
		if n := countSQL(t, db, `SELECT count(*) FROM clientexec_bodies WHERE key = ?`, string(call.ID)); n != 0 {
			t.Fatalf("purged call left %d body rows", n)
		}
		if n := countSQL(t, db, `SELECT count(*) FROM clientexec_bodies_heads WHERE key = ?`, string(call.ID)); n != 0 {
			t.Fatalf("purged call left %d body head rows", n)
		}
		if n := countSQL(t, db, `SELECT count(*) FROM client_executor_leases`); n != 1 {
			t.Fatalf("legacy leases remaining = %d, want 1 (untouched)", n)
		}
		if n := countSQL(t, db, `SELECT count(*) FROM client_executor_calls`); n != 1 {
			t.Fatalf("legacy calls remaining = %d, want 1 (untouched)", n)
		}
		if n := countSQL(t, db, `SELECT count(*) FROM client_executor_chunks`); n != 1 {
			t.Fatalf("legacy chunks remaining = %d, want 1 (untouched)", n)
		}
		// Expired exec2's open call was settled to Ended (not deleted prematurely).
		settledOpen, _, _, err := st.ReadCallPage(ctx, openCall.ID, 0, 16)
		if err != nil || settledOpen.State != domain.CallEnded || settledOpen.Outcome != domain.OutcomeAbandoned || settledOpen.Dispatched {
			t.Fatalf("settled open call = %+v, err=%v", settledOpen, err)
		}
		// Expired exec2 lease key was forgotten.
		infos, err := readLeases(ctx, db, domain.LeaseKey(exec2))
		if err != nil || len(infos) != 0 {
			t.Fatalf("expired exec2 lease not forgotten: %+v, err=%v", infos, err)
		}
	})
}

func TestRenewSessionDeadHolderSettlesCallsAndReturnsFalse(t *testing.T) {
	matrix.Run(t, []store.Migrations{clientexecsql.Migrations()}, func(t *testing.T, db store.DB) {
		st := clientexecsql.New(db)
		ctx := t.Context()
		now := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
		owner := kernel.OwnerID("owner-dead")
		execID := domain.ExecutorID("aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa")
		_, done := db.Process().Hold(ctx, domain.LeaseKey(execID))
		defer done()

		sess, err := st.AttachSession(ctx, owner, execID, "inst-dead", now, now.Add(domain.LeaseTTL), 16)
		if err != nil {
			t.Fatal(err)
		}
		queuedID := domain.CallID("bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbb1")
		dispID := domain.CallID("bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbb2")
		for _, id := range []domain.CallID{queuedID, dispID} {
			if err := st.EnqueueCall(ctx, domain.StoredCall{
				ID: id, ExecutorID: execID, Owner: owner, Epoch: sess.Epoch,
				Method: http.MethodPost, URL: "https://api.example.com/v1", BoundURL: "https://api.example.com/v1",
				Deadline: now.Add(time.Minute), State: domain.CallQueued, CreatedAt: now,
			}, sess.LeaseRef(), now); err != nil {
				t.Fatal(err)
			}
		}
		// Claim only dispID (by claiming 1 after updating created_at_ms or claiming both? Claim 1 claims earliest).
		// Enqueue created both with same created_at_ms; claim 1 and inspect which one was claimed.
		claimed, err := st.ClaimPendingCalls(ctx, execID, sess.LeaseRef(), 1, now)
		if err != nil || len(claimed) != 1 {
			t.Fatalf("ClaimPendingCalls = %v, %v", claimed, err)
		}
		claimedID := claimed[0].ID
		unclaimedID := queuedID
		if claimedID == queuedID {
			unclaimedID = dispID
		}

		// Simulate crashed holder process by pointing store_leases.holder to an expired process row.
		if err := db.InTx(ctx, func(_ context.Context, tx store.Tx) error {
			ghost := "dead-holder-proc"
			if _, err := query.Of(tx).Exec(`INSERT INTO store_processes (holder, expires_at) VALUES (?, ?)`, ghost, time.Now().Add(-time.Hour)); err != nil {
				return err
			}
			_, err := query.Of(tx).Exec(`UPDATE store_leases SET holder = ? WHERE key = ?`, ghost, domain.LeaseKey(execID))
			return err
		}); err != nil {
			t.Fatal(err)
		}

		// RenewSession must return false (404), delete dead session, and settle both calls accurately.
		ok, err := st.RenewSession(ctx, owner, execID, "inst-dead", now, now.Add(2*domain.LeaseTTL))
		if err != nil || ok {
			t.Fatalf("RenewSession on dead holder = %v, %v; want false, nil", ok, err)
		}
		if n := countSQL(t, db, `SELECT count(*) FROM clientexec_sessions WHERE executor_id = ?`, string(execID)); n != 0 {
			t.Fatalf("dead session still exists (%d rows)", n)
		}
		cClaimed, _, _, err := st.ReadCallPage(ctx, claimedID, 0, 8)
		if err != nil || cClaimed.State != domain.CallEnded || cClaimed.Outcome != domain.OutcomeExecutorLost || !cClaimed.Dispatched {
			t.Fatalf("claimed call after dead renew = %+v, err=%v", cClaimed, err)
		}
		cQueued, _, _, err := st.ReadCallPage(ctx, unclaimedID, 0, 8)
		if err != nil || cQueued.State != domain.CallEnded || cQueued.Outcome != domain.OutcomeAbandoned || cQueued.Dispatched {
			t.Fatalf("queued call after dead renew = %+v, err=%v", cQueued, err)
		}
	})
}

func TestConcurrentClaimVsCancelRace(t *testing.T) {
	matrix.Run(t, []store.Migrations{clientexecsql.Migrations()}, func(t *testing.T, db store.DB) {
		st := clientexecsql.New(db)
		ctx := t.Context()
		now := time.Now().UTC()
		owner := kernel.OwnerID("owner-race")
		execID := domain.ExecutorID("cccccccc-cccc-4ccc-8ccc-cccccccccccc")
		_, done := db.Process().Hold(ctx, domain.LeaseKey(execID))
		defer done()
		sess, err := st.AttachSession(ctx, owner, execID, "inst-race", now, now.Add(domain.LeaseTTL), 16)
		if err != nil {
			t.Fatal(err)
		}

		for range 12 {
			rawID, err := domain.NewUUID()
			if err != nil {
				t.Fatal(err)
			}
			callID := domain.CallID(rawID)
			if err := st.EnqueueCall(ctx, domain.StoredCall{
				ID: callID, ExecutorID: execID, Owner: owner, Epoch: sess.Epoch,
				Method: http.MethodPost, URL: "https://api.example.com/v1/chat", BoundURL: "https://api.example.com/v1",
				SealedHeaders: domain.SealedHeaders("cipher"), ReqBody: []byte("{}"),
				Deadline: now.Add(time.Minute), State: domain.CallQueued, CreatedAt: now,
			}, sess.LeaseRef(), now); err != nil {
				t.Fatal(err)
			}

			var (
				wg        sync.WaitGroup
				claimed   int
				cancelRes struct {
					beforeDispatch bool
					dispatched     bool
					err            error
				}
			)
			start := make(chan struct{})
			wg.Add(2)
			go func() {
				defer wg.Done()
				<-start
				cs, err := st.ClaimPendingCalls(ctx, execID, sess.LeaseRef(), 4, now)
				if err == nil {
					claimed = len(cs)
				}
			}()
			go func() {
				defer wg.Done()
				<-start
				res, err := st.ConfirmCancel(ctx, callID, now)
				cancelRes.beforeDispatch = res.CanceledBeforeDispatch
				cancelRes.dispatched = res.Dispatched
				cancelRes.err = err
			}()
			close(start)
			wg.Wait()
			if cancelRes.err != nil {
				t.Fatalf("ConfirmCancel err: %v", cancelRes.err)
			}
			if claimed == 1 && cancelRes.beforeDispatch {
				t.Fatalf("both Claim and CanceledBeforeDispatch succeeded for %s", callID)
			}
			if claimed == 0 && !cancelRes.beforeDispatch {
				t.Fatalf("neither Claim nor CanceledBeforeDispatch won for %s (dispatched=%v)", callID, cancelRes.dispatched)
			}
		}
	})
}

func TestConcurrentEnqueueVsDetachAndRevokePG(t *testing.T) {
	dsn := matrix.PGDatabase(t)
	open := matrix.OpenWith(store.EnginePG, nil)
	db, err := open(t.Context(), dsn, []store.Migrations{clientexecsql.Migrations()})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() }) // closing test DB

	st := clientexecsql.New(db)
	ctx := t.Context()
	now := time.Now().UTC()
	owner := kernel.OwnerID("owner-pg-race")

	for _, mode := range []string{"detach", "revoke"} {
		t.Run(mode, func(t *testing.T) {
			for iter := range 15 {
				rawExec, err := domain.NewUUID()
				if err != nil {
					t.Fatal(err)
				}
				execID := domain.ExecutorID(rawExec)
				_, done := db.Process().Hold(ctx, domain.LeaseKey(execID))
				sess, err := st.AttachSession(ctx, owner, execID, domain.InstanceID("inst-"+mode), now, now.Add(domain.LeaseTTL), 32)
				if err != nil {
					done()
					t.Fatalf("iter %d AttachSession: %v", iter, err)
				}

				const callers = 6
				callIDs := make([]domain.CallID, callers)
				for i := range callers {
					cid, err := domain.NewUUID()
					if err != nil {
						t.Fatal(err)
					}
					callIDs[i] = domain.CallID(cid)
				}

				var (
					wg          sync.WaitGroup
					enqueuedCnt atomic.Int64
					rejectedCnt atomic.Int64
				)
				start := make(chan struct{})
				for i := range callers {
					wg.Add(1)
					go func(cid domain.CallID) {
						defer wg.Done()
						<-start
						eerr := st.EnqueueCall(ctx, domain.StoredCall{
							ID: cid, ExecutorID: execID, Owner: owner, Epoch: sess.Epoch,
							Method: http.MethodPost, URL: "https://api.example.com/v1/chat", BoundURL: "https://api.example.com/v1",
							SealedHeaders: domain.SealedHeaders("cipher"), ReqBody: []byte("{}"),
							Deadline: now.Add(time.Minute), State: domain.CallQueued, CreatedAt: now,
						}, sess.LeaseRef(), now)
						if eerr == nil {
							enqueuedCnt.Add(1)
						} else if errors.Is(eerr, domain.ErrNoExecutor) {
							rejectedCnt.Add(1)
						} else {
							t.Errorf("iter %d EnqueueCall unexpected err: %v", iter, eerr)
						}
					}(callIDs[i])
				}

				wg.Add(1)
				go func() {
					defer wg.Done()
					<-start
					if mode == "detach" {
						if derr := st.DetachSession(ctx, owner, execID, sess.LeaseRef(), now); derr != nil {
							t.Errorf("iter %d DetachSession: %v", iter, derr)
						}
					} else {
						if _, rerr := st.RevokeSession(ctx, owner, execID, domain.InstanceID("inst-"+mode), now); rerr != nil {
							t.Errorf("iter %d RevokeSession: %v", iter, rerr)
						}
					}
				}()

				close(start)
				wg.Wait()
				done()

				// Invariant: ZERO orphaned Queued/open calls remain for execID!
				if n := countSQL(t, db, `SELECT count(*) FROM clientexec_calls WHERE executor_id = ? AND state <> ?`, string(execID), int64(domain.CallEnded)); n != 0 {
					t.Fatalf("iter %d (%s): %d orphaned open calls remain! (enqueued=%d rejected=%d)", iter, mode, n, enqueuedCnt.Load(), rejectedCnt.Load())
				}
				// Every call that did commit must be settled OutcomeAbandoned with dispatched=0.
				if n := countSQL(t, db, `SELECT count(*) FROM clientexec_calls WHERE executor_id = ? AND (outcome <> ? OR dispatched <> 0)`,
					string(execID), int64(domain.OutcomeAbandoned)); n != 0 {
					t.Fatalf("iter %d (%s): %d calls not settled as OutcomeAbandoned(dispatched=0)", iter, mode, n)
				}
			}
		})
	}
}

func TestWriteHeadAndFinishCallConcurrentCancelPG(t *testing.T) {
	dsn := matrix.PGDatabase(t)
	open := matrix.OpenWith(store.EnginePG, nil)
	db, err := open(t.Context(), dsn, []store.Migrations{clientexecsql.Migrations()})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() }) // closing test DB

	st := clientexecsql.New(db)
	ctx := t.Context()
	now := time.Now().UTC()
	owner := kernel.OwnerID("owner-pg-head-finish")
	execID := domain.ExecutorID("dddddddd-dddd-4ddd-8ddd-dddddddddddd")
	_, done := db.Process().Hold(ctx, domain.LeaseKey(execID))
	defer done()
	sess, err := st.AttachSession(ctx, owner, execID, "inst-hf", now, now.Add(domain.LeaseTTL), 16)
	if err != nil {
		t.Fatal(err)
	}

	for iter := range 15 {
		cidRaw, err := domain.NewUUID()
		if err != nil {
			t.Fatal(err)
		}
		callID := domain.CallID(cidRaw)
		if err := st.EnqueueCall(ctx, domain.StoredCall{
			ID: callID, ExecutorID: execID, Owner: owner, Epoch: sess.Epoch,
			Method: http.MethodPost, URL: "https://api.example.com/v1/chat", BoundURL: "https://api.example.com/v1",
			SealedHeaders: domain.SealedHeaders("cipher"), ReqBody: []byte("{}"),
			Deadline: now.Add(time.Minute), State: domain.CallQueued, CreatedAt: now,
		}, sess.LeaseRef(), now); err != nil {
			t.Fatal(err)
		}
		claimed, err := st.ClaimPendingCalls(ctx, execID, sess.LeaseRef(), 4, now)
		if err != nil || len(claimed) != 1 {
			t.Fatalf("iter %d claim = %v, %v", iter, claimed, err)
		}

		// Race WriteResponseHead vs ConfirmCancel.
		var (
			wg       sync.WaitGroup
			headErr  error
			headCanc bool
		)
		start := make(chan struct{})
		wg.Add(2)
		go func() {
			defer wg.Done()
			<-start
			_, headCanc, headErr = st.WriteResponseHead(ctx, callID, sess.LeaseRef(), kernel.LeaseRef{}, http.StatusOK, http.Header{"X-Test": {"1"}}, now)
		}()
		go func() {
			defer wg.Done()
			<-start
			if _, cerr := st.ConfirmCancel(ctx, callID, now); cerr != nil {
				t.Errorf("iter %d ConfirmCancel: %v", iter, cerr)
			}
		}()
		close(start)
		wg.Wait()
		if headErr != nil {
			t.Fatalf("iter %d WriteResponseHead err: %v", iter, headErr)
		}
		got, _, _, err := st.ReadCallPage(ctx, callID, 0, 8)
		if err != nil {
			t.Fatal(err)
		}
		if headCanc {
			if got.State != domain.CallEnded || got.Outcome != domain.OutcomeCancelled {
				t.Fatalf("iter %d canceled head state = %+v, want Ended(Cancelled)", iter, got)
			}
			continue
		}
		// Head won first: call must be in CallStreaming with StatusCode=200 (never stuck in CallDispatched).
		if got.State != domain.CallStreaming || got.StatusCode != http.StatusOK {
			t.Fatalf("iter %d head won but state = %v status = %d", iter, got.State, got.StatusCode)
		}

		// Now race FinishCall (with final chunk) vs a second ConfirmCancel: call
		// must always reach CallEnded; OutcomeOK commits the tail chunk while
		// OutcomeCancelled rejects it cleanly without appending.
		var finCanc bool
		start2 := make(chan struct{})
		wg.Add(2)
		go func() {
			defer wg.Done()
			<-start2
			var ferr error
			_, finCanc, ferr = st.FinishCall(ctx, callID, sess.LeaseRef(), kernel.LeaseRef{}, 0, [][]byte{[]byte("tail")}, domain.OutcomeOK, "", "", now)
			if ferr != nil {
				t.Errorf("iter %d FinishCall: %v", iter, ferr)
			}
		}()
		go func() {
			defer wg.Done()
			<-start2
			if _, cerr := st.ConfirmCancel(ctx, callID, now); cerr != nil {
				t.Errorf("iter %d ConfirmCancel #2: %v", iter, cerr)
			}
		}()
		close(start2)
		wg.Wait()

		finalCall, chunks, _, err := st.ReadCallPage(ctx, callID, 0, 8)
		if err != nil {
			t.Fatal(err)
		}
		if finalCall.State != domain.CallEnded {
			t.Fatalf("iter %d after FinishCall race: state=%v, want CallEnded", iter, finalCall.State)
		}
		switch finalCall.Outcome {
		case domain.OutcomeOK:
			if finCanc || len(chunks) != 1 || string(chunks[0].Data) != "tail" {
				t.Fatalf("iter %d OutcomeOK invariant violated: finCanc=%v chunks=%+v", iter, finCanc, chunks)
			}
		case domain.OutcomeCancelled:
			if len(chunks) != 0 {
				t.Fatalf("iter %d OutcomeCancelled appended tail chunks: %+v", iter, chunks)
			}
		default:
			t.Fatalf("iter %d unexpected final outcome %v", iter, finalCall.Outcome)
		}
	}
}

func TestFinishCallCallerLostAndDetachForgetsLease(t *testing.T) {
	matrix.Run(t, []store.Migrations{clientexecsql.Migrations()}, func(t *testing.T, db store.DB) {
		st := clientexecsql.New(db)
		ctx := t.Context()
		now := time.Date(2026, 12, 1, 11, 0, 0, 0, time.UTC)
		owner := kernel.OwnerID("owner-finish-guard")

		// 1. Idle DetachSession immediately forgets its one-shot lease key.
		idleID := domain.ExecutorID("eeeeeeee-1111-4111-8111-111111111111")
		_, doneIdle := db.Process().Hold(ctx, domain.LeaseKey(idleID))
		idleSess, err := st.AttachSession(ctx, owner, idleID, "inst-idle", now, now.Add(domain.LeaseTTL), 16)
		if err != nil {
			doneIdle()
			t.Fatal(err)
		}
		if err := st.DetachSession(ctx, owner, idleID, idleSess.LeaseRef(), now); err != nil {
			doneIdle()
			t.Fatal(err)
		}
		doneIdle()
		if infos, rerr := readLeases(ctx, db, domain.LeaseKey(idleID)); rerr != nil || len(infos) != 0 {
			t.Fatalf("DetachSession did not forget lease key: %+v, err=%v", infos, rerr)
		}

		// 2. FinishCall with OutcomeOK + finalChunks must reject a dead caller lease
		// and settle as OutcomeCallerLost without appending chunks.
		execID := domain.ExecutorID("eeeeeeee-2222-4222-8222-222222222222")
		_, doneExec := db.Process().Hold(ctx, domain.LeaseKey(execID))
		defer doneExec()
		sess, err := st.AttachSession(ctx, owner, execID, "inst-fin", now, now.Add(domain.LeaseTTL), 16)
		if err != nil {
			t.Fatal(err)
		}

		callerKey := "run/caller-finish-lost"
		_, doneCaller := db.Process().Hold(ctx, callerKey)
		defer doneCaller()
		var callerRef kernel.LeaseRef
		if err := db.InTx(ctx, func(_ context.Context, tx store.Tx) error {
			var aerr error
			callerRef, aerr = db.Leases().Acquire(tx, callerKey)
			return aerr
		}); err != nil {
			t.Fatal(err)
		}

		callID := domain.CallID("eeeeeeee-3333-4333-8333-333333333333")
		if err := st.EnqueueCall(ctx, domain.StoredCall{
			ID: callID, ExecutorID: execID, Owner: owner, Epoch: sess.Epoch, Caller: callerRef,
			Method: http.MethodPost, URL: "https://api.example.com/v1/chat", BoundURL: "https://api.example.com/v1",
			Deadline: now.Add(time.Minute), State: domain.CallQueued, CreatedAt: now,
		}, sess.LeaseRef(), now); err != nil {
			t.Fatal(err)
		}
		if claimed, cerr := st.ClaimPendingCalls(ctx, execID, sess.LeaseRef(), 4, now); cerr != nil || len(claimed) != 1 {
			t.Fatalf("ClaimPendingCalls = %v, %v", claimed, cerr)
		}

		// Release the caller lease before FinishCall.
		if err := db.InTx(ctx, func(_ context.Context, tx store.Tx) error {
			return db.Leases().Release(tx, callerRef)
		}); err != nil {
			t.Fatal(err)
		}

		callerLost, canceled, err := st.FinishCall(ctx, callID, sess.LeaseRef(), callerRef, 0, [][]byte{[]byte("tail")}, domain.OutcomeOK, "", "", now)
		if err != nil || !callerLost || canceled {
			t.Fatalf("FinishCall on dead caller = lost=%v canceled=%v err=%v, want lost=true canceled=false err=nil", callerLost, canceled, err)
		}
		got, chunks, _, err := st.ReadCallPage(ctx, callID, 0, 8)
		if err != nil {
			t.Fatal(err)
		}
		if got.State != domain.CallEnded || got.Outcome != domain.OutcomeCallerLost || len(chunks) != 0 {
			t.Fatalf("after caller-lost FinishCall: call=%+v chunks=%d, want Ended/OutcomeCallerLost/0 chunks", got, len(chunks))
		}
	})
}

func TestAttachSessionConcurrentCapPG(t *testing.T) {
	dsn := matrix.PGDatabase(t)
	open := matrix.OpenWith(store.EnginePG, nil)
	db, err := open(t.Context(), dsn, []store.Migrations{clientexecsql.Migrations()})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() }) // closing test DB

	st := clientexecsql.New(db)
	ctx := t.Context()
	now := time.Now().UTC()
	owner := kernel.OwnerID("owner-pg-cap")
	const (
		totalGoroutines = 10
		maxPerOwner     = 4
	)

	execIDs := make([]domain.ExecutorID, totalGoroutines)
	for i := range totalGoroutines {
		raw, err := domain.NewUUID()
		if err != nil {
			t.Fatal(err)
		}
		execIDs[i] = domain.ExecutorID(raw)
		_, done := db.Process().Hold(ctx, domain.LeaseKey(execIDs[i]))
		t.Cleanup(done)
	}

	var (
		wg        sync.WaitGroup
		succeeded atomic.Int32
		tooMany   atomic.Int32
		start     = make(chan struct{})
	)
	for i := range totalGoroutines {
		wg.Add(1)
		go func(id domain.ExecutorID) {
			defer wg.Done()
			<-start
			_, aerr := st.AttachSession(ctx, owner, id, "inst-cap", now, now.Add(domain.LeaseTTL), maxPerOwner)
			switch {
			case aerr == nil:
				succeeded.Add(1)
			case errors.Is(aerr, domain.ErrTooManySessions):
				tooMany.Add(1)
			default:
				t.Errorf("AttachSession(%s) unexpected err: %v", id, aerr)
			}
		}(execIDs[i])
	}
	close(start)
	wg.Wait()

	if succeeded.Load() != maxPerOwner || tooMany.Load() != totalGoroutines-maxPerOwner {
		t.Fatalf("AttachSession cap race: succeeded=%d tooMany=%d, want %d and %d",
			succeeded.Load(), tooMany.Load(), maxPerOwner, totalGoroutines-maxPerOwner)
	}
	active, err := st.ActiveSessions(ctx, owner, now)
	if err != nil || len(active) != maxPerOwner {
		t.Fatalf("ActiveSessions = %d, %v; want %d", len(active), err, maxPerOwner)
	}
}

func TestClaimPendingCallsConcurrentSingleWinner(t *testing.T) {
	matrix.Run(t, []store.Migrations{clientexecsql.Migrations()}, func(t *testing.T, db store.DB) {
		st := clientexecsql.New(db)
		ctx := t.Context()
		now := time.Now().UTC()
		owner := kernel.OwnerID("owner-claim-8")
		execID := domain.ExecutorID("ffffffff-1111-4111-8111-111111111111")
		_, done := db.Process().Hold(ctx, domain.LeaseKey(execID))
		defer done()
		sess, err := st.AttachSession(ctx, owner, execID, "inst-c8", now, now.Add(domain.LeaseTTL), 16)
		if err != nil {
			t.Fatal(err)
		}

		callID := domain.CallID("ffffffff-2222-4222-8222-222222222222")
		if err := st.EnqueueCall(ctx, domain.StoredCall{
			ID: callID, ExecutorID: execID, Owner: owner, Epoch: sess.Epoch,
			Method: http.MethodPost, URL: "https://api.example.com/v1/chat", BoundURL: "https://api.example.com/v1",
			SealedHeaders: domain.SealedHeaders("cipher"), ReqBody: []byte("{}"),
			Deadline: now.Add(time.Minute), State: domain.CallQueued, CreatedAt: now,
		}, sess.LeaseRef(), now); err != nil {
			t.Fatal(err)
		}

		const claimers = 8
		var (
			wg      sync.WaitGroup
			winners atomic.Int32
			start   = make(chan struct{})
		)
		for range claimers {
			wg.Add(1)
			go func() {
				defer wg.Done()
				<-start
				claimed, cerr := st.ClaimPendingCalls(ctx, execID, sess.LeaseRef(), 4, now)
				if cerr != nil {
					t.Errorf("ClaimPendingCalls err: %v", cerr)
					return
				}
				winners.Add(int32(len(claimed)))
			}()
		}
		close(start)
		wg.Wait()

		if winners.Load() != 1 {
			t.Fatalf("total claimed across %d concurrent claimers = %d, want 1", claimers, winners.Load())
		}
	})
}

func countSQL(t *testing.T, db store.DB, sqlText string, args ...any) int {
	t.Helper()
	var n int
	if err := db.Read(t.Context(), func(_ context.Context, snap store.Snapshot) error {
		return query.Of(snap).QueryRow(sqlText, args...).Scan(&n)
	}); err != nil {
		t.Fatal(err)
	}
	return n
}

func readLeases(ctx context.Context, db store.DB, keys ...string) ([]store.LeaseInfo, error) {
	var out []store.LeaseInfo
	err := db.Read(ctx, func(_ context.Context, snap store.Snapshot) error {
		var rerr error
		out, rerr = db.Leases().Get(snap, keys...)
		return rerr
	})
	return out, err
}
