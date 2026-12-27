package worker_test

import (
	"context"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/execution/job"
	"github.com/mochyai/mochy/internal/execution/worker"
	"github.com/mochyai/mochy/internal/kernel/wallclock"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/storetest/matrix"
	workapp "github.com/mochyai/mochy/internal/work/app"
	workdata "github.com/mochyai/mochy/internal/work/data"
	workdomain "github.com/mochyai/mochy/internal/work/domain"
)

var ctx = context.Background()

var spec = workdomain.KindSpec{MaxAttempts: 3, Timeout: time.Minute, Retention: time.Hour,
	Backoff: workdomain.BackoffPolicy{Base: time.Second, Cap: time.Minute}}

func kinds(workdomain.KindName) (workdomain.KindSpec, error) {
	s := spec
	s.FenceKey = func(id workdomain.ItemID, _ []byte) string { return "item:" + string(id) }
	return s, nil
}

// link reads the execution.purge link of window.
func link(t *testing.T, w *workdata.Store, window time.Time) (workdomain.Item, bool) {
	t.Helper()
	it, _, err := w.Get(ctx, workapp.RefKey(job.PurgeKind, workdomain.DedupeKey(job.PurgePayload(window))))
	if err != nil {
		return workdomain.Item{}, false
	}
	return it, true
}

func joinPurge(t *testing.T, db store.DB, w *workdata.Store, at time.Time) {
	t.Helper()
	q := workapp.NewQueue(w, wallclock.Clock{})
	if err := db.InTx(ctx, func(ctx context.Context, tx store.Tx) error { return worker.JoinPurge(ctx, tx, q, at) }); err != nil {
		t.Fatal(err)
	}
}

// runLink claims window's link and ends it with out until it ends, as many
// times as work lets it retry; it returns the ended item, read by id since
// the key names only a live one.
func runLink(t *testing.T, db store.DB, w *workdata.Store, window time.Time, out workdomain.Outcome) workdomain.Item {
	t.Helper()
	it, ok := link(t, w, window)
	if !ok {
		t.Fatalf("no link for %v", window)
	}
	s := spec
	now := it.Due()
	for range s.MaxAttempts + 2 {
		now = now.Add(time.Hour) // past any backoff
		held, done := db.Process().Hold(ctx, it.FenceKey())
		in, err := w.Acquire(held, it.ID(), now, s)
		done()
		if err != nil {
			t.Fatal(err)
		}
		st, err := w.End(ctx, in.No, in.Lease, out, now, s)
		if err != nil {
			t.Fatal(err)
		}
		if st.Terminal() {
			ended, _, err := w.Get(ctx, workapp.RefID(it.ID()))
			if err != nil {
				t.Fatal(err)
			}
			return ended
		}
	}
	t.Fatal("link never ended")
	return workdomain.Item{}
}

// The chain (old execution_commit.go commitPurge): a link that succeeds,
// and one that exhausts its retries, each queue the next minute's link in
// their end Tx; joining at boot keeps the one link already queued.
func TestPurgeChain(t *testing.T) {
	matrix.Run(t, []store.Migrations{workdata.Migrations()}, func(t *testing.T, db store.DB) {
		w := workdata.New(db, workdata.Options{Kinds: kinds})
		w.RegisterAttemptEnd(worker.PurgeChain(workapp.NewQueue(w, wallclock.Clock{})))
		boot := job.PurgeWindow(time.Now())
		joinPurge(t, db, w, boot)
		joinPurge(t, db, w, boot.Add(30*time.Second)) // a second process joining in the same minute
		first, _ := link(t, w, boot)
		if !first.Due().Equal(boot) {
			t.Fatalf("link due %v, want its minute %v", first.Due(), boot)
		}

		it := runLink(t, db, w, boot, workdomain.Outcome{Kind: workdomain.OutcomeSucceeded})
		if it.State() != workdomain.Succeeded {
			t.Fatalf("link ended %v", it.State())
		}
		next := job.PurgeWindow(it.EndedAt().Add(job.PurgeEvery))
		if nx, ok := link(t, w, next); !ok || nx.State() != workdomain.Scheduled || !nx.Due().Equal(next) {
			t.Fatalf("after a success, next link %v queued %v", next, ok)
		}

		dead := runLink(t, db, w, next, workdomain.Outcome{Kind: workdomain.OutcomeFailed, Retryable: true})
		if dead.State() != workdomain.Dead {
			t.Fatalf("failing link ended %v, want Dead", dead.State())
		}
		after := job.PurgeWindow(dead.EndedAt().Add(job.PurgeEvery))
		if nx, ok := link(t, w, after); !ok || nx.State() != workdomain.Scheduled {
			t.Fatalf("after exhausted retries, next link %v queued %v", after, ok)
		}
	})
}
