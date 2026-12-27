package sql_test

import (
	"bytes"
	"net/http"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	clientexecsql "github.com/mochyai/mochy/internal/clientexec/data/sql"
	"github.com/mochyai/mochy/internal/clientexec/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/storetest/matrix"
)

func TestStoreMatrix(t *testing.T) {
	matrix.Run(t, []store.Migrations{clientexecsql.Migrations()}, func(t *testing.T, db store.DB) {
		st := clientexecsql.New(db)
		ctx := t.Context()
		now := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
		owner := kernel.OwnerID("owner-1")
		lease := domain.Lease{
			ExecutorID: "exec-1",
			Owner:      owner,
			InstanceID: "inst-1",
			Holder:     "holder-a",
			ExpiresAt:  now.Add(domain.LeaseTTL),
			CreatedAt:  now,
		}
		if err := st.RegisterLease(ctx, lease); err != nil {
			t.Fatal(err)
		}
		active, err := st.ActiveLeases(ctx, owner, now)
		if err != nil || len(active) != 1 || active[0].ExecutorID != "exec-1" {
			t.Fatalf("ActiveLeases = %v, %v", active, err)
		}
		// Wrong instance cannot renew.
		ok, err := st.RenewLease(ctx, owner, "exec-1", "wrong-inst", now, now.Add(2*domain.LeaseTTL))
		if err != nil || ok {
			t.Fatalf("RenewLease wrong instance = %v, %v", ok, err)
		}
		// Matching instance renews.
		ok, err = st.RenewLease(ctx, owner, "exec-1", "inst-1", now, now.Add(2*domain.LeaseTTL))
		if err != nil || !ok {
			t.Fatalf("RenewLease matching = %v, %v", ok, err)
		}
		// Enqueue, claim, stream head + chunks, finish, read.
		call := domain.StoredCall{
			ID:             "11111111-2222-4333-8444-555555555555",
			ExecutorID:     "exec-1",
			Owner:          owner,
			Method:         http.MethodPost,
			URL:            "https://api.example.com/v1/chat",
			AllowedBaseURL: "https://api.example.com/v1",
			SealedHeaders:  domain.SealedHeaders("ciphertext"),
			Body:           []byte(`{"hello":"world"}`),
			TimeoutMs:      5000,
			State:          domain.CallPending,
			CreatedAt:      now,
			UpdatedAt:      now,
		}
		if err := st.EnqueueCall(ctx, call); err != nil {
			t.Fatal(err)
		}
		claimed, err := st.ClaimPendingCalls(ctx, "exec-1", 4, now)
		if err != nil || len(claimed) != 1 || claimed[0].ID != call.ID {
			t.Fatalf("ClaimPendingCalls = %v, %v", claimed, err)
		}
		// Second claim returns nothing (CAS prevented double dispatch).
		again, err := st.ClaimPendingCalls(ctx, "exec-1", 4, now)
		if err != nil || len(again) != 0 {
			t.Fatalf("second ClaimPendingCalls = %v, %v", again, err)
		}
		if err := st.WriteResponseHead(ctx, call.ID, http.StatusOK, http.Header{"Content-Type": {"text/event-stream"}}, now); err != nil {
			t.Fatal(err)
		}
		if err := st.AppendChunk(ctx, call.ID, 1, []byte("part-1")); err != nil {
			t.Fatal(err)
		}
		// Duplicate seq is idempotent.
		if err := st.AppendChunk(ctx, call.ID, 1, []byte("part-1")); err != nil {
			t.Fatal(err)
		}
		if err := st.AppendChunk(ctx, call.ID, 2, []byte("part-2")); err != nil {
			t.Fatal(err)
		}
		if err := st.FinishCall(ctx, call.ID, "exec-1", domain.CallDone, "", "", now); err != nil {
			t.Fatal(err)
		}
		got, chunks, err := st.ReadCall(ctx, call.ID, 0)
		if err != nil {
			t.Fatal(err)
		}
		if got.StatusCode != http.StatusOK || got.State != domain.CallDone || len(chunks) != 2 {
			t.Fatalf("ReadCall = %+v, chunks=%d", got, len(chunks))
		}
		if !bytes.Equal(chunks[0].Data, []byte("part-1")) || !bytes.Equal(chunks[1].Data, []byte("part-2")) {
			t.Fatalf("chunks = %+v", chunks)
		}
		// Revoke removes lease.
		revoked, err := st.RevokeLease(ctx, owner, "exec-1", "inst-1")
		if err != nil || !revoked {
			t.Fatalf("RevokeLease = %v, %v", revoked, err)
		}
		active, err = st.ActiveLeases(ctx, owner, now)
		if err != nil || len(active) != 0 {
			t.Fatalf("ActiveLeases after revoke = %v, %v", active, err)
		}
		// PurgeExpired removes aged calls and expired leases.
		if err := st.PurgeExpired(ctx, now.Add(time.Hour), now.Add(time.Minute)); err != nil {
			t.Fatal(err)
		}
	})
}

func TestConcurrentClaimRace(t *testing.T) {
	matrix.Run(t, []store.Migrations{clientexecsql.Migrations()}, func(t *testing.T, db store.DB) {
		st := clientexecsql.New(db)
		ctx := t.Context()
		now := time.Now().UTC()
		owner := kernel.OwnerID("owner-race")
		call := domain.StoredCall{
			ID:             "22222222-3333-4444-8555-666666666666",
			ExecutorID:     "exec-race",
			Owner:          owner,
			Method:         http.MethodPost,
			URL:            "https://api.example.com/v1/chat",
			AllowedBaseURL: "https://api.example.com/v1",
			SealedHeaders:  domain.SealedHeaders("cipher"),
			Body:           []byte("{}"),
			TimeoutMs:      5000,
			State:          domain.CallPending,
			CreatedAt:      now,
			UpdatedAt:      now,
		}
		if err := st.EnqueueCall(ctx, call); err != nil {
			t.Fatal(err)
		}
		const workers = 8
		var (
			wg      sync.WaitGroup
			claimed atomic.Int64
		)
		start := make(chan struct{})
		for range workers {
			wg.Add(1)
			go func() {
				defer wg.Done()
				<-start
				cs, err := st.ClaimPendingCalls(ctx, "exec-race", 4, now)
				if err == nil {
					claimed.Add(int64(len(cs)))
				}
			}()
		}
		close(start)
		wg.Wait()
		if claimed.Load() != 1 {
			t.Fatalf("claimed = %d, want exactly 1", claimed.Load())
		}
	})
}
