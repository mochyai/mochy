package data_test

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	actapp "github.com/mochyai/mochy/internal/activity/app"
	activitydata "github.com/mochyai/mochy/internal/activity/data"
	"github.com/mochyai/mochy/internal/conversation/app"
	"github.com/mochyai/mochy/internal/conversation/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/msg/wire"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/query"
	"github.com/mochyai/mochy/internal/store/storetest"
	"github.com/mochyai/mochy/internal/store/storetest/matrix"
	"github.com/mochyai/mochy/internal/testkit"
)

// afterWriteView is r with a hook that runs once the branch has been read
// for writing, before anything is appended.
type afterWriteView struct {
	app.Repos
	hook func()
}

func (r afterWriteView) Branches() app.BranchRepo { return viewHook{r.Repos.Branches(), r.hook} }

type viewHook struct {
	app.BranchRepo
	hook func()
}

func (b viewHook) WriteView(ctx context.Context, id kernel.BranchID) (domain.WriteView, error) {
	v, err := b.BranchRepo.WriteView(ctx, id)
	b.hook()
	return v, err
}

// sentinelTreeHints publishes a sentinel Hint and returns the tree Hints
// that came before it on ch: a subscription hears one publisher's Hints in
// commit order.
func sentinelTreeHints(t *testing.T, db store.DB, ch <-chan store.Hint, sentinel string) int {
	t.Helper()
	if err := db.InTx(t.Context(), func(_ context.Context, tx store.Tx) error {
		return db.Hints().Publish(tx, sentinel, nil)
	}); err != nil {
		t.Fatal(err)
	}
	n := 0
	deadline := time.After(testkit.Patience)
	for {
		select {
		case h := <-ch:
			switch h.Topic {
			case sentinel:
				return n
			case activitydata.TreeTopic:
				n++
			}
		case <-deadline:
			t.Fatal("the sentinel Hint never arrived")
		}
	}
}

// A writer that lost its lease between reading the branch and appending
// gets ErrLeaseLost, and the Tx leaves nothing: not the log entry, not the
// node index, not the title the first user turn would have given, not the
// list entry or the tree's version, not the Hint. The same lease, kept,
// appends once afterwards, so the refusal was the lease's and not the
// state's. Both engines: the takeover is made in the Tx itself, since
// SQLite's one writer cannot have another Tx take it over meanwhile.
func TestAppendLeaseLostMidTxLeavesNothing(t *testing.T) {
	t.Parallel()
	matrix.Run(t, withActivity(), func(t *testing.T, db store.DB) {
		g := newListedRig(db, "lost")
		tree, b := g.tree("t"), g.branch("b")
		g.open(t, tree, b)
		lease := g.acquire(t, b)
		before := g.state(t, tree, b)
		hints := storetest.Subscribe(t, t.Context(), db, activitydata.TreeTopic, "lease.lost.sentinel")

		var once sync.Once
		err := db.InTx(t.Context(), func(ctx context.Context, tx store.Tx) error {
			l := actapp.Binder(g.act.Bind).Begin(tx)
			r := afterWriteView{g.st.Bind(tx, app.Listed{List: l, Clock: g.clock}), func() {
				once.Do(func() {
					// another process takes the key over: the next generation
					if _, err := query.Of(tx).Exec(`UPDATE store_leases SET gen = gen + 1 WHERE key = ?`, lease.Key); err != nil {
						t.Error(err)
					}
				})
			}}
			if _, _, err := app.NewAppendEntries().Do(ctx, r, b, before.head, &lease, []wire.Entry{user(g.node("lost1"), "hello there")}); err != nil {
				return err
			}
			return l.Flush(ctx)
		})
		if !errors.Is(err, store.ErrLeaseLost) {
			t.Fatalf("append after the takeover: err = %v, want ErrLeaseLost", err)
		}
		if after := g.state(t, tree, b); after != before {
			t.Fatalf("the refused append left state\n got %+v\nwant %+v", after, before)
		}
		if n := sentinelTreeHints(t, db, hints, "lease.lost.sentinel"); n != 0 {
			t.Fatalf("the refused append published %d tree Hints", n)
		}

		// The refusal rolled the takeover back with everything else, so the
		// lease is the writer's again and the same append lands once.
		if err := g.inTx(t.Context(), func(r app.Repos) error {
			_, _, err := app.NewAppendEntries().Do(t.Context(), r, b, before.head, &lease, []wire.Entry{user(g.node("lost1"), "hello there")})
			return err
		}); err != nil {
			t.Fatalf("append with the lease kept: %v", err)
		}
		after := g.state(t, tree, b)
		if !after.appendedOnce(before, "hello there") {
			t.Fatalf("after the append that landed: %+v (before %+v)", after, before)
		}
	})
}
