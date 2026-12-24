package data_test

import (
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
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

// write runs fn in one Tx whose facts are kept once that Tx commits. A Tx the
// engine redoes starts with a fresh sink, so a redo publishes nothing twice.
func (h *harness) write(fn func(r app.Repos) error) error {
	return h.db.InTx(context.Background(), func(_ context.Context, tx store.Tx) error {
		return fn(h.atomic().Bind(tx, nil))
	})
}

// claim is one claim of branch b's batch in its own Tx. A claimer that loses
// the CAS gets store.ErrVersionConflict with nothing of the Tx left, and asks
// again.
func (h *harness) claim(b kernel.BranchID, run kernel.RunID) ([]domain.Item, error) {
	var got []domain.Item
	err := h.write(func(r app.Repos) (err error) {
		got, err = app.ClaimIn(context.Background(), r, b, run, domain.Admission)
		return err
	})
	return got, err
}

func (h *harness) pending(b kernel.BranchID) []domain.Item {
	h.t.Helper()
	var out []domain.Item
	must(h.t, "pending", h.write(func(r app.Repos) error {
		vs, err := r.Items.Pending(context.Background(), b)
		out = nil
		for _, v := range vs {
			out = append(out, v.Item)
		}
		return err
	}))
	return out
}

func (h *harness) item(id domain.ItemID) domain.Item {
	h.t.Helper()
	var it domain.Item
	must(h.t, "get item", h.write(func(r app.Repos) (err error) {
		it, _, err = r.Items.Get(context.Background(), id)
		return err
	}))
	return it
}

// Several writers enqueue the same thirty keys at once, each with a request
// hash of its own, the way a client retries a request while the first copy is
// still in flight. Per key exactly one of them inserts; every other one is
// handed the stored item, with the winner's hash and Seq, not its own; the
// branch ends with one row per key and one ItemQueued per row. (The cap of
// MaxPending a branch holds is the branch row's lock in run's queueInput:
// run/app TestConcurrentQueueKeepsInboxBound.) PG only.
func TestSameKeyEnqueueRacePG(t *testing.T) {
	t.Parallel()
	var redos storetest.Redos
	matrix.Run(t, []store.Migrations{inboxdata.Migrations()}, func(t *testing.T, db store.DB) {
		if db.Engine() != store.EnginePG {
			t.Skip("needs concurrent writers")
		}
		h := newHarness(t, db)
		const racers, keys = 8, 30
		type outcome struct {
			item     domain.Item
			inserted bool
		}
		seen := make([]map[string]outcome, racers)
		var wg sync.WaitGroup
		for r := range racers {
			seen[r] = map[string]outcome{}
			wg.Go(func() {
				order := rand.New(rand.NewPCG(uint64(r), 1)).Perm(keys)
				for _, i := range order {
					key := fmt.Sprintf("k%02d", i)
					in := turn("o1", "b1", key)
					in.RequestHash = []byte(fmt.Sprintf("request-%d", r))
					var out outcome
					err := h.write(func(rp app.Repos) (err error) {
						out.item, out.inserted, err = app.EnqueueIn(context.Background(), rp, h.clock.now, in)
						return err
					})
					if err != nil {
						t.Errorf("racer %d enqueue %s: %v", r, key, err)
						return
					}
					seen[r][key] = out
				}
			})
		}
		wg.Wait()

		stored := map[domain.ItemID]domain.Item{}
		for _, it := range h.pending("b1") {
			stored[it.ID()] = it
		}
		if len(stored) != keys {
			t.Fatalf("branch holds %d items, want %d: one per key", len(stored), keys)
		}
		for i := range keys {
			key := fmt.Sprintf("k%02d", i)
			id := domain.ItemIDFor("o1", domain.IdempotencyKey(key))
			row, ok := stored[id]
			if !ok {
				t.Errorf("key %s has no row", key)
				continue
			}
			winners := 0
			for r := range racers {
				out, ok := seen[r][key]
				if !ok {
					t.Errorf("racer %d never finished key %s", r, key)
					continue
				}
				if out.inserted {
					winners++
					if want := fmt.Sprintf("request-%d", r); string(row.RequestHash()) != want {
						t.Errorf("key %s: stored hash %q, but racer %d inserted it with %q", key, row.RequestHash(), r, want)
					}
				}
				if out.item.ID() != id || out.item.Seq() != row.Seq() || string(out.item.RequestHash()) != string(row.RequestHash()) {
					t.Errorf("key %s: racer %d (inserted=%v) got item %s seq %d hash %q, stored is seq %d hash %q",
						key, r, out.inserted, out.item.ID(), out.item.Seq(), out.item.RequestHash(), row.Seq(), row.RequestHash())
				}
			}
			if winners != 1 {
				t.Errorf("key %s inserted by %d racers, want 1", key, winners)
			}
		}
		published := map[domain.ItemID]int{}
		for _, f := range h.facts() {
			q, ok := f.(app.ItemQueuedV1)
			if !ok {
				t.Errorf("fact %s, want only ItemQueued", f.FactType())
				continue
			}
			published[q.Item]++
		}
		for id := range stored {
			if published[id] != 1 {
				t.Errorf("item %s has %d ItemQueued facts, want 1", id, published[id])
			}
		}
		if len(published) != keys {
			t.Errorf("ItemQueued facts for %d items, want %d", len(published), keys)
		}
		if c := redos.Counts(); c.Total() != 0 {
			t.Errorf("a plain enqueue was redone: %+v", c)
		}
	}, matrix.Wrap(redos.Wrap))
}

// raceRound is what one round of TestClaimWithdrawDeleteRacePG saw commit.
type raceRound struct {
	mu      sync.Mutex
	batches []claimed
}

// claimed is one claim that returned items.
type claimed struct {
	run   kernel.RunID
	items []domain.Item
}

func (rr *raceRound) add(run kernel.RunID, items []domain.Item) {
	rr.mu.Lock()
	defer rr.mu.Unlock()
	rr.batches = append(rr.batches, claimed{run, items})
}

// A branch's pending items are claimed, withdrawn one by one, and (every
// other round) withdrawn as a whole because the branch is deleted, all at
// the same moment. Each item has exactly one fate: claimed by one run, in a
// batch of at most ClaimBatch taken in Seq order, with one ItemsClaimed fact
// that names it; or withdrawn, with one ItemWithdrawn. Nothing stays pending
// and nothing is both. The three writers take their row locks in Seq order,
// so no Tx is ever redone. PG only.
func TestClaimWithdrawDeleteRacePG(t *testing.T) {
	t.Parallel()
	var redos storetest.Redos
	matrix.Run(t, []store.Migrations{inboxdata.Migrations()}, func(t *testing.T, db store.DB) {
		if db.Engine() != store.EnginePG {
			t.Skip("needs concurrent writers")
		}
		h := newHarness(t, db)
		var claimedN, withdrawnN int
		for round := range 12 {
			b := kernel.BranchID(fmt.Sprintf("b%02d", round))
			var ids []domain.ItemID
			for i := range 20 {
				it, _ := h.enqueue(turn("o1", string(b), fmt.Sprintf("%s-k%02d", b, i)))
				ids = append(ids, it.ID())
			}
			for i := range 4 {
				it, _ := h.enqueue(taskNotice("o1", string(b), fmt.Sprintf("%s-x%d", b, i)))
				ids = append(ids, it.ID())
			}
			h.facts()
			rr := &raceRound{}
			c, w := h.raceRound(t, rr, b, ids, round%2 == 1)
			claimedN, withdrawnN = claimedN+c, withdrawnN+w
		}
		t.Logf("%d items claimed, %d withdrawn over the rounds; redos %+v", claimedN, withdrawnN, redos.Counts())
		if c := redos.Counts(); c.Total() != 0 {
			t.Errorf("a Tx was redone: %+v", c)
		}
	}, matrix.Wrap(redos.Wrap))
}

// raceRound runs the writers against branch b, whose items are ids, and checks
// every item's fate; it returns how many items were claimed and withdrawn.
func (h *harness) raceRound(t *testing.T, rr *raceRound, b kernel.BranchID, ids []domain.ItemID, deleteBranch bool) (claimedN, withdrawnN int) {
	t.Helper()
	ctx := context.Background()
	start := make(chan struct{})
	var wg sync.WaitGroup
	for _, run := range []kernel.RunID{"run-a", "run-b"} {
		wg.Go(func() {
			<-start
			for {
				got, err := h.claim(b, run)
				switch {
				case errors.Is(err, store.ErrVersionConflict):
				case err != nil:
					t.Errorf("%s claim: %v", run, err)
					return
				case len(got) == 0:
					return
				default:
					rr.add(run, got)
				}
			}
		})
	}
	wg.Go(func() {
		<-start
		withdraw := app.NewWithdrawItem(h.atomic())
		for _, id := range slices.Backward(ids) {
			err := withdraw.Do(ctx, principal("o1"), id)
			if err != nil && !errors.Is(err, domain.ErrItemClaimed) && !errors.Is(err, store.ErrVersionConflict) {
				t.Errorf("withdraw %s: %v", id, err)
			}
		}
	})
	if deleteBranch {
		wg.Go(func() {
			<-start
			for {
				err := h.write(func(r app.Repos) error {
					_, err := app.WithdrawBranchIn(ctx, r, b)
					return err
				})
				if !errors.Is(err, store.ErrVersionConflict) {
					if err != nil {
						t.Errorf("delete branch: %v", err)
					}
					return
				}
			}
		})
	}
	close(start)
	wg.Wait()

	if left := h.pending(b); len(left) != 0 {
		t.Errorf("%s: %d items still pending after every writer finished", b, len(left))
	}
	byRun := map[domain.ItemID]kernel.RunID{}
	for _, batch := range rr.batches {
		if len(batch.items) > domain.ClaimBatch {
			t.Errorf("%s: %s claimed %d at once, batch is %d", b, batch.run, len(batch.items), domain.ClaimBatch)
		}
		if !slices.IsSortedFunc(batch.items, func(x, y domain.Item) int { return int(x.Seq() - y.Seq()) }) {
			t.Errorf("%s: %s's batch is not in Seq order", b, batch.run)
		}
		for _, it := range batch.items {
			if prev, dup := byRun[it.ID()]; dup {
				t.Errorf("%s: item %s claimed by %s and by %s", b, it.ID(), prev, batch.run)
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
					t.Errorf("%s: item %s in two ItemsClaimed facts (%s, %s)", b, id, prev, f.Run)
				}
				claimedFact[id] = f.Run
			}
		case app.ItemWithdrawnV1:
			withdrawnFact[f.Item]++
		default:
			t.Errorf("%s: unexpected fact %s", b, f.FactType())
		}
	}
	for _, id := range ids {
		it := h.item(id)
		switch it.State() {
		case domain.StateClaimed:
			claimedN++
			if run := byRun[id]; it.ClaimedBy() != run || claimedFact[id] != run {
				t.Errorf("%s: item %s is claimed by %q; the claim that returned it was %q, the fact says %q",
					b, id, it.ClaimedBy(), run, claimedFact[id])
			}
			if withdrawnFact[id] != 0 {
				t.Errorf("%s: claimed item %s was also published withdrawn", b, id)
			}
		case domain.StateWithdrawn:
			withdrawnN++
			if withdrawnFact[id] != 1 {
				t.Errorf("%s: withdrawn item %s has %d ItemWithdrawn facts, want 1", b, id, withdrawnFact[id])
			}
			if _, ok := byRun[id]; ok || claimedFact[id] != "" {
				t.Errorf("%s: withdrawn item %s was also claimed", b, id)
			}
		default:
			t.Errorf("%s: item %s ended %s, want claimed or withdrawn", b, id, it.State())
		}
	}
	if len(byRun) != len(claimedFact) {
		t.Errorf("%s: %d items came back from claims, %d are in ItemsClaimed facts", b, len(byRun), len(claimedFact))
	}
	return claimedN, withdrawnN
}

// Concurrent ClaimIn and WithdrawNoticeIn on the same TaskNotices: each notice
// ends either claimed by one run (with 1 ItemsClaimed fact and 0 withdrawals
// reporting true) or withdrawn (with 1 ItemWithdrawn fact and exactly 1
// WithdrawNoticeIn returning true), with zero errors and zero Tx redos. PG only.
func TestNoticeClaimWithdrawRacePG(t *testing.T) {
	t.Parallel()
	var redos storetest.Redos
	matrix.Run(t, []store.Migrations{inboxdata.Migrations()}, func(t *testing.T, db store.DB) {
		if db.Engine() != store.EnginePG {
			t.Skip("needs concurrent writers")
		}
		h := newHarness(t, db)
		var claimedN, withdrawnN int
		for round := range 12 {
			b := kernel.BranchID(fmt.Sprintf("nb%02d", round))
			var ids []domain.ItemID
			for i := range 20 {
				it, _ := h.enqueue(taskNotice("o1", string(b), fmt.Sprintf("%s-x%02d", b, i)))
				ids = append(ids, it.ID())
			}
			h.facts()
			c, w := h.noticeRaceRound(t, b, ids)
			claimedN, withdrawnN = claimedN+c, withdrawnN+w
		}
		t.Logf("%d notices claimed, %d withdrawn over the rounds; redos %+v", claimedN, withdrawnN, redos.Counts())
		if c := redos.Counts(); c.Total() != 0 {
			t.Errorf("a Tx was redone: %+v", c)
		}
	}, matrix.Wrap(redos.Wrap))
}

func (h *harness) noticeRaceRound(t *testing.T, b kernel.BranchID, ids []domain.ItemID) (claimedN, withdrawnN int) {
	t.Helper()
	ctx := context.Background()
	start := make(chan struct{})
	rr := &raceRound{}
	var (
		mu       sync.Mutex
		withdrew = map[domain.ItemID]int{}
		wg       sync.WaitGroup
	)
	for _, run := range []kernel.RunID{"run-a", "run-b"} {
		wg.Go(func() {
			<-start
			for {
				got, err := h.claim(b, run)
				switch {
				case errors.Is(err, store.ErrVersionConflict):
				case err != nil:
					t.Errorf("%s claim: %v", run, err)
					return
				case len(got) == 0:
					return
				default:
					rr.add(run, got)
				}
			}
		})
	}
	rev := slices.Clone(ids)
	slices.Reverse(rev)
	for _, order := range [][]domain.ItemID{ids, rev} {
		wg.Go(func() {
			<-start
			for _, id := range order {
				var ok bool
				err := h.write(func(r app.Repos) (err error) {
					ok, err = app.WithdrawNoticeIn(ctx, r, "o1", b, id)
					return err
				})
				if err != nil {
					t.Errorf("withdraw notice %s: %v", id, err)
					return
				}
				if ok {
					mu.Lock()
					withdrew[id]++
					mu.Unlock()
				}
			}
		})
	}
	close(start)
	wg.Wait()

	if left := h.pending(b); len(left) != 0 {
		t.Errorf("%s: %d notices still pending", b, len(left))
	}
	byRun := map[domain.ItemID]kernel.RunID{}
	for _, batch := range rr.batches {
		for _, it := range batch.items {
			if prev, dup := byRun[it.ID()]; dup {
				t.Errorf("%s: notice %s claimed by %s and %s", b, it.ID(), prev, batch.run)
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
					t.Errorf("%s: notice %s in two ItemsClaimed facts (%s, %s)", b, id, prev, f.Run)
				}
				claimedFact[id] = f.Run
			}
		case app.ItemWithdrawnV1:
			withdrawnFact[f.Item]++
		default:
			t.Errorf("%s: unexpected fact %s", b, f.FactType())
		}
	}
	for _, id := range ids {
		it := h.item(id)
		switch it.State() {
		case domain.StateClaimed:
			claimedN++
			if run := byRun[id]; it.ClaimedBy() != run || claimedFact[id] != run {
				t.Errorf("%s: notice %s claimed by %q, batch=%q, fact=%q", b, id, it.ClaimedBy(), run, claimedFact[id])
			}
			if withdrawnFact[id] != 0 || withdrew[id] != 0 {
				t.Errorf("%s: claimed notice %s also withdrawn (facts=%d, ok=%d)", b, id, withdrawnFact[id], withdrew[id])
			}
		case domain.StateWithdrawn:
			withdrawnN++
			if withdrawnFact[id] != 1 || withdrew[id] != 1 {
				t.Errorf("%s: withdrawn notice %s has facts=%d ok=%d, want 1/1", b, id, withdrawnFact[id], withdrew[id])
			}
			if _, ok := byRun[id]; ok || claimedFact[id] != "" {
				t.Errorf("%s: withdrawn notice %s was also claimed", b, id)
			}
		default:
			t.Errorf("%s: notice %s ended %s, want claimed or withdrawn", b, id, it.State())
		}
	}
	return claimedN, withdrawnN
}
