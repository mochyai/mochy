package data_test

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"
	"testing"

	"github.com/mochyai/mochy/internal/inbox/app"
	inboxdata "github.com/mochyai/mochy/internal/inbox/data"
	"github.com/mochyai/mochy/internal/inbox/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/storetest"
	"github.com/mochyai/mochy/internal/store/storetest/matrix"
)

// A branch that already holds MaxPending admits no new Turn however many
// writers race it: the retries of the stored keys come back as the stored
// item, the new keys all get ErrInboxFull, and the branch still holds
// exactly MaxPending. Then the stored items are claimed and withdrawn while
// the same keys are retried: each item is claimed by exactly one run once
// or withdrawn once, never both, and a claim takes at most ClaimBatch in
// Seq order.
//
// The cap's cross-writer serialization is the branch row's lock on the run
// admission path, which takes it before EnqueueIn; EnqueueIn alone has no
// lock. This case therefore keeps the branch full and never frees a place
// while enqueues race, and shows the cap holds there. PG only: SQLite's one
// writer already orders these writers.
func TestConcurrentEnqueueAtBoundAndClaimEachItemOncePG(t *testing.T) {
	t.Parallel()
	var redos storetest.Redos
	matrix.Run(t, []store.Migrations{inboxdata.Migrations()}, func(t *testing.T, db store.DB) {
		if db.Engine() != store.EnginePG {
			t.Skip("needs concurrent writers")
		}
		h := newHarness(t, db)
		const keys = domain.MaxPending
		fill := make([]domain.Item, keys)
		for i := range keys {
			fill[i], _ = h.enqueue(turn("o1", "b1", fmt.Sprintf("f%02d", i)))
		}
		h.facts()

		// Sixty-four enqueues at once: the first half retry the stored
		// keys with another request hash, the second half are new keys.
		type result struct {
			item     domain.Item
			inserted bool
			err      error
		}
		const racers = 64
		res := make([]result, racers)
		var wg sync.WaitGroup
		for r := range racers {
			wg.Go(func() {
				key := fmt.Sprintf("n%02d", r-keys)
				if r < keys {
					key = fmt.Sprintf("f%02d", r)
				}
				in := turn("o1", "b1", key)
				in.RequestHash = []byte(fmt.Sprintf("request-%d", r))
				err := h.write(func(rp app.Repos) error {
					item, inserted, err := app.EnqueueIn(context.Background(), rp, h.clock.now, in)
					res[r] = result{item, inserted, err}
					if errors.Is(err, domain.ErrInboxFull) {
						return nil // the refusal is the expected outcome; nothing was written
					}
					return err
				})
				if err != nil {
					t.Errorf("enqueue %d: %v", r, err)
				}
			})
		}
		wg.Wait()

		if pending := h.pending("b1"); len(pending) != keys {
			t.Fatalf("branch holds %d pending after 64 concurrent enqueues, want %d", len(pending), keys)
		}
		for r := range racers {
			if r < keys {
				stored := fill[r]
				got := res[r]
				if got.err != nil || got.inserted || got.item.ID() != stored.ID() ||
					string(got.item.RequestHash()) != string(stored.RequestHash()) {
					t.Errorf("retry %d: err=%v inserted=%v item %s hash %q, want the stored %s hash %q",
						r, got.err, got.inserted, got.item.ID(), got.item.RequestHash(), stored.ID(), stored.RequestHash())
				}
				continue
			}
			if !errors.Is(res[r].err, domain.ErrInboxFull) || res[r].inserted {
				t.Errorf("new key %d: err=%v inserted=%v, want ErrInboxFull", r-keys, res[r].err, res[r].inserted)
			}
			id := domain.ItemIDFor("o1", domain.IdempotencyKey(fmt.Sprintf("n%02d", r-keys)))
			err := h.tx(func(rp app.Repos) error {
				_, _, err := rp.Items.Get(context.Background(), id)
				return err
			})
			if !errors.Is(err, app.ErrNotFound) {
				t.Errorf("refused key %d left a row: %v", r-keys, err)
			}
		}
		if fs := h.facts(); len(fs) != 0 {
			t.Errorf("the retries and refusals published %v", types(fs))
		}

		// The stored items get their one fate while the same keys are
		// retried: four claimers and two withdrawers meet at the rows.
		ids := make([]domain.ItemID, keys)
		for i := range fill {
			ids[i] = fill[i].ID()
		}
		type claimed struct {
			run   kernel.RunID
			items []domain.Item
		}
		var mu sync.Mutex
		var got []claimed
		start := make(chan struct{})
		var writers sync.WaitGroup
		for r := range racers {
			writers.Go(func() {
				<-start
				in := turn("o1", "b1", fmt.Sprintf("f%02d", r%keys))
				in.RequestHash = []byte(fmt.Sprintf("later-%d", r))
				var item domain.Item
				var inserted bool
				err := h.write(func(rp app.Repos) (err error) {
					item, inserted, err = app.EnqueueIn(context.Background(), rp, h.clock.now, in)
					return err
				})
				if err != nil {
					t.Errorf("later retry %d: %v", r, err)
					return
				}
				if inserted || item.ID() != fill[r%keys].ID() {
					t.Errorf("later retry %d: inserted=%v item %s, want the stored %s", r, inserted, item.ID(), fill[r%keys].ID())
				}
			})
		}
		for _, run := range []kernel.RunID{"run-a", "run-b", "run-c", "run-d"} {
			writers.Go(func() {
				<-start
				for {
					batch, err := h.claim("b1", run)
					switch {
					case errors.Is(err, store.ErrVersionConflict):
					case err != nil:
						t.Errorf("%s claim: %v", run, err)
						return
					case len(batch) == 0:
						return
					default:
						mu.Lock()
						got = append(got, claimed{run, batch})
						mu.Unlock()
					}
				}
			})
		}
		withdraw := app.NewWithdrawItem(h.atomic())
		for w := range 2 {
			writers.Go(func() {
				<-start
				for i := range keys {
					n := i
					if w == 1 {
						n = keys - 1 - i
					}
					err := withdraw.Do(context.Background(), principal("o1"), fill[n].ID())
					if err != nil && !errors.Is(err, domain.ErrItemClaimed) && !errors.Is(err, store.ErrVersionConflict) {
						t.Errorf("withdraw %s: %v", fill[n].ID(), err)
					}
				}
			})
		}
		close(start)
		writers.Wait()

		if left := h.pending("b1"); len(left) != 0 {
			t.Errorf("%d items still pending after every writer finished", len(left))
		}
		byRun := map[domain.ItemID]kernel.RunID{}
		for _, batch := range got {
			if len(batch.items) > domain.ClaimBatch {
				t.Errorf("%s claimed %d at once, batch is %d", batch.run, len(batch.items), domain.ClaimBatch)
			}
			if !slices.IsSortedFunc(batch.items, func(x, y domain.Item) int { return int(x.Seq() - y.Seq()) }) {
				t.Errorf("%s's batch is not in Seq order", batch.run)
			}
			for _, it := range batch.items {
				if prev, dup := byRun[it.ID()]; dup {
					t.Errorf("item %s claimed by %s and by %s", it.ID(), prev, batch.run)
				}
				byRun[it.ID()] = batch.run
			}
		}
		claimedFact, withdrawnFact := map[domain.ItemID]kernel.RunID{}, map[domain.ItemID]int{}
		for _, f := range h.facts() {
			switch f := f.(type) {
			case app.ItemsClaimedV1:
				for _, id := range f.Items {
					if prev, dup := claimedFact[id]; dup {
						t.Errorf("item %s in two ItemsClaimed facts (%s, %s)", id, prev, f.Run)
					}
					claimedFact[id] = f.Run
				}
			case app.ItemWithdrawnV1:
				withdrawnFact[f.Item]++
			default:
				t.Errorf("unexpected fact %s", f.FactType())
			}
		}
		claimedN, withdrawnN := 0, 0
		for _, id := range ids {
			it := h.item(id)
			switch it.State() {
			case domain.StateClaimed:
				claimedN++
				if run := byRun[id]; it.ClaimedBy() != run || claimedFact[id] != run {
					t.Errorf("item %s is claimed by %q; the claim that returned it was %q, the fact says %q",
						id, it.ClaimedBy(), run, claimedFact[id])
				}
				if withdrawnFact[id] != 0 {
					t.Errorf("claimed item %s was also published withdrawn", id)
				}
			case domain.StateWithdrawn:
				withdrawnN++
				if withdrawnFact[id] != 1 {
					t.Errorf("withdrawn item %s has %d ItemWithdrawn facts, want 1", id, withdrawnFact[id])
				}
				if _, ok := byRun[id]; ok || claimedFact[id] != "" {
					t.Errorf("withdrawn item %s was also claimed", id)
				}
			default:
				t.Errorf("item %s ended %s, want claimed or withdrawn", id, it.State())
			}
		}
		if claimedN+withdrawnN != keys {
			t.Errorf("%d claimed and %d withdrawn, want %d in all", claimedN, withdrawnN, keys)
		}
		if len(byRun) != len(claimedFact) {
			t.Errorf("%d items came back from claims, %d are in ItemsClaimed facts", len(byRun), len(claimedFact))
		}
		if c := redos.Counts(); c.Total() != 0 {
			t.Errorf("a Tx was redone: %+v", c)
		}
	}, matrix.Wrap(redos.Wrap))
}
