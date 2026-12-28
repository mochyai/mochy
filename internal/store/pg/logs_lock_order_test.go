package pg_test

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/pg"
	"github.com/mochyai/mochy/internal/store/storetest"
	"github.com/mochyai/mochy/internal/store/storetest/matrix"
)

// TestMultiStreamAppendLockOrder verifies concurrent multi-stream Logs.Append
// calls with opposite key orders never deadlock on PostgreSQL.
func TestMultiStreamAppendLockOrder(t *testing.T) {
	t.Parallel()
	dsn := matrix.PGDatabase(t)
	db, err := pg.Open(t.Context(), dsn, []store.Migrations{storetest.Migrations()})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	const table = "st_log"
	const keyA, keyB = "stream-a", "stream-b"
	mustTx(t, db, func(tx store.Tx) error {
		if _, err := db.Logs().Create(tx, table, keyA, "", nil); err != nil {
			return err
		}
		_, err := db.Logs().Create(tx, table, keyB, "", nil)
		return err
	})

	var redos atomic.Int32
	for range 20 {
		var headA, headB kernel.Seq
		if err := db.Read(t.Context(), func(_ context.Context, s store.Snapshot) error {
			var err error
			if headA, _, err = db.Logs().Head(s, table, keyA); err != nil {
				return err
			}
			headB, _, err = db.Logs().Head(s, table, keyB)
			return err
		}); err != nil {
			t.Fatal(err)
		}

		start := make(chan struct{})
		var wg sync.WaitGroup
		run := func(first, second string, seqFirst, seqSecond kernel.Seq) {
			defer wg.Done()
			<-start
			var attempts atomic.Int32
			err := db.InTx(t.Context(), func(_ context.Context, tx store.Tx) error {
				attempts.Add(1)
				res := db.Logs().Append(tx, table, []store.AppendItem{
					{Key: first, ExpectedSeq: seqFirst, Events: []store.Event{{Type: "e", Ver: 1}}},
					{Key: second, ExpectedSeq: seqSecond, Events: []store.Event{{Type: "e", Ver: 1}}},
				})
				for _, r := range res {
					if r.Err != nil && !errors.Is(r.Err, store.ErrSeqConflict) {
						return r.Err
					}
				}
				return nil
			})
			if err != nil {
				t.Errorf("InTx(%s,%s): %v", first, second, err)
			}
			if n := attempts.Load(); n > 1 {
				redos.Add(n - 1)
			}
		}
		wg.Add(2)
		go run(keyA, keyB, headA, headB)
		go run(keyB, keyA, headB, headA)
		close(start)
		wg.Wait()
	}
	if n := redos.Load(); n != 0 {
		t.Fatalf("multi-stream Append deadlocked and required %d redos", n)
	}
}
