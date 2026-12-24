package data_test

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/execution/app"
	executiondata "github.com/mochyai/mochy/internal/execution/data"
	"github.com/mochyai/mochy/internal/execution/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/query"
	"github.com/mochyai/mochy/internal/store/storetest/matrix"
	"github.com/mochyai/mochy/internal/testkit"
)

// TestFollowResyncAfterLostHint (old
// TestReaderElsewhereHearsWhatItsSubscriptionGapMissed): two processes on
// one PG database. A reader in the second whose listening connection is
// killed misses the Hints of what the writer commits meanwhile; the Resync
// after the reconnect wakes it and it reads to the seal.
func TestFollowResyncAfterLostHint(t *testing.T) {
	t.Parallel()
	matrix.Reopen(t, []store.Migrations{executiondata.Migrations()}, "", func(t *testing.T, open func(t *testing.T) store.DB) {
		db := open(t)
		if db.Engine() != store.EnginePG {
			t.Skip("PG only: SQLite takes one process per state directory")
		}
		followAcrossLostHint(t, newEnv(t, db), newEnv(t, open(t)))
	})
}

func followAcrossLostHint(t *testing.T, e, elsewhere *env) {
	id, lease := startRoot(t, e, domain.KindTool, "")
	a, err := e.svc.OpenAttempt(bg, id, *lease, 0, false, nil)
	must(t, "open", err)
	must(t, "emit", e.svc.Emit(a, 1, payloads("a")))
	must(t, "flush", e.st.Batcher().Flush(bg))

	ctx, cancel := context.WithTimeout(bg, 10*time.Second)
	defer cancel()
	got := make(chan app.FollowItem, 16)
	done := make(chan error, 1)
	go func() {
		defer close(got)
		for it, err := range elsewhere.svc.Follow(ctx, owner, id, kernel.Cursor{}) {
			if err != nil {
				done <- err
				return
			}
			got <- it
		}
		done <- nil
	}()
	for range 2 { // GenStart, a
		if _, ok := <-got; !ok {
			t.Fatalf("reader ended early: %v", <-done)
		}
	}
	// The listeners are killed again and again while the writer commits,
	// so the Hints of those commits find no one listening. kills counts the
	// listener connections terminated, so the writes wait for kills seen,
	// not for time to pass.
	var kills atomic.Int64
	kill := func() {
		var n int64
		_ = e.db.InTx(bg, func(_ context.Context, tx store.Tx) error {
			n = 0 // the Tx may be redone
			rows, err := query.Of(tx).Query(`SELECT pg_terminate_backend(pid) FROM pg_stat_activity
				WHERE datname = current_database() AND pid <> pg_backend_pid() AND query ILIKE 'LISTEN%'`)
			if err != nil {
				return err
			}
			defer rows.Close()
			for rows.Next() {
				n++
			}
			return rows.Err()
		})
		kills.Add(n)
	}
	stop := make(chan struct{})
	killed := make(chan struct{})
	go func() {
		defer close(killed)
		for {
			select {
			case <-stop:
				return
			default:
				kill()
			}
		}
	}()
	killsAtLeast := func(what string, n int64) {
		testkit.Eventually(t, what, testkit.Patience, func() bool { return kills.Load() >= n })
	}
	killsAtLeast("a listener to be killed before the writes", 1)
	must(t, "emit b", e.svc.Emit(a, 1, payloads("b")))
	must(t, "end", e.svc.End(bg, a, domain.Outcome{Status: domain.Completed}, domain.ResultRef{}))
	killsAtLeast("a listener to be killed after the Seal committed", kills.Load()+1) // its Hint has been sent and lost
	close(stop)
	<-killed
	var last app.FollowItem
	for it := range got {
		last = it
	}
	must(t, "follow", <-done)
	if last.Chunk == nil || last.Chunk.Kind != domain.ChunkSeal {
		t.Fatalf("reader ended at %+v, want the seal", last)
	}
}
