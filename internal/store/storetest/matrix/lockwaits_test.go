package matrix

import (
	"context"
	"sync"
	"testing"

	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/storetest"
)

// TestLockWaits: a watched Tx counts as waiting exactly while it is
// blocked on a lock another Tx holds. The holder itself, though watched,
// is not waiting; a blocked Tx watched by another LockWaits does not
// count for this one; once the holder commits both waiters go through and
// nothing is waiting.
func TestLockWaits(t *testing.T) {
	t.Parallel()
	var lw, others storetest.LockWaits
	Run(t, suite, func(t *testing.T, db store.DB) {
		mustPut(t, t.Context(), db, "k", 1)
		held, release := make(chan struct{}), make(chan struct{})
		// a failing assertion still frees the holder, so the DB can close
		free := sync.OnceFunc(func() { close(release) })
		defer free()
		ended := make(chan error, 3)
		go func() {
			ended <- db.InTx(lw.Watch(t.Context()), func(_ context.Context, tx store.Tx) error {
				if err := bump(tx, "k"); err != nil {
					return err
				}
				close(held)
				<-release
				return nil
			})
		}()
		<-held
		if n := lw.Waiting(t); n != 0 {
			t.Fatalf("%d waiting while only the holder runs, want 0", n)
		}
		bumpUnder := func(ctx context.Context) {
			ended <- db.InTx(ctx, func(_ context.Context, tx store.Tx) error { return bump(tx, "k") })
		}
		go bumpUnder(others.Watch(t.Context()))
		others.Await(t, 1)
		go bumpUnder(lw.Watch(t.Context()))
		lw.Await(t, 1)
		if n := lw.Waiting(t); n != 1 {
			t.Fatalf("%d waiting, want the one watched waiter", n)
		}
		free()
		for range 3 {
			if err := <-ended; err != nil {
				t.Fatalf("InTx: %v", err)
			}
		}
		if n, m := lw.Waiting(t), others.Waiting(t); n != 0 || m != 0 {
			t.Fatalf("%d and %d waiting after all committed, want 0", n, m)
		}
		wantVersion(t, db, "k", 4)
	}, Wrap(lw.Wrap), Wrap(others.Wrap))
}
