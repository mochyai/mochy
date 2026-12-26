package worktest

import (
	"errors"
	"sync"
	"time"

	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/work/app"
	"github.com/mochyai/mochy/internal/work/domain"
)

var claimCases = []testCase{
	{"ConcurrentClaimOneWins", testConcurrentClaim},
	{"TakeoverAfterHolderDied", testTakeover},
	{"LiveHolderNotFenced", testLiveHolder},
	{"ProcessDeathFreesAll", testProcessDeath},
	{"SharedFenceKeyGenMonotonic", testSharedFence},
	{"BudgetSpentGoesDead", testDeadBudget},
	{"TakeoverSpendsBudget", testTakeoverDead},
	{"Orphans", testOrphans},
	{"OrphansScope", testOrphansScope},
	{"OrphansBatches", testOrphansBatches},
}

func testConcurrentClaim(f *fixture) {
	id := f.enqueue("job", "p")
	const n = 8
	var wg sync.WaitGroup
	errs := make([]error, n)
	for i := range n {
		wg.Go(func() { _, errs[i] = f.try(id, "") })
	}
	wg.Wait()
	won := 0
	for i, err := range errs {
		switch {
		case err == nil:
			won++
		case errors.Is(err, store.ErrLeaseHeld), errors.Is(err, domain.ErrNotClaimable):
		default:
			f.Errorf("claimer %d: unexpected error %v", i, err)
		}
	}
	if won != 1 {
		f.Fatalf("%d claimers won, want exactly 1", won)
	}
}

// testTakeover: the item of a dead holder is a takeover candidate; the
// takeover keeps the key, moves gen and No by one, records the old attempt
// Abandoned, and the old holder's End is refused.
func testTakeover(f *fixture) {
	k := f.kind("job")
	id := f.enqueue(k, "p")
	a := f.acquire(id, "A")
	f.kill("A")
	if r := f.cands([]domain.KindName{k}, 100); !has(r.Takeovers, id) {
		f.Fatalf("Takeovers %v; want the Running item of the dead holder", ids(r.Takeovers))
	}
	b := f.acquire(id, "")
	if b.Lease.Key != a.Lease.Key || b.Lease.Gen != a.Lease.Gen+1 || b.No != a.No+1 {
		f.Fatalf("takeover lease %+v no %d, after %+v no %d: want same key, gen+1, no+1", b.Lease, b.No, a.Lease, a.No)
	}
	if _, err := f.end(a, succeeded()); !errors.Is(err, store.ErrLeaseLost) {
		f.Errorf("old End err = %v, want ErrLeaseLost", err)
	}
	if st, err := f.end(b, succeeded()); err != nil || st != domain.Succeeded {
		f.Fatalf("new End = %v, %v; want Succeeded", st, err)
	}
	_, recs := f.get(id)
	if len(recs) != 2 || recs[0].Outcome.Kind != domain.OutcomeAbandoned || recs[0].LeaseGen != a.Lease.Gen ||
		recs[1].Outcome.Kind != domain.OutcomeSucceeded || recs[1].Holder != f.s.Self() {
		f.Fatalf("attempt log = %+v; want Abandoned(A) then Succeeded(this process)", recs)
	}
}

func testLiveHolder(f *fixture) {
	k := f.kind("job")
	for _, who := range []string{"", "A"} {
		id := f.enqueue(k, "p")
		a := f.acquire(id, who)
		if r := f.cands([]domain.KindName{k}, 1000); has(r.Takeovers, id) || has(r.Due, id) {
			f.Fatalf("Candidates %+v; a live attempt (%q) must not be a candidate", r, who)
		}
		if _, err := f.try(id, ""); !errors.Is(err, store.ErrLeaseHeld) {
			f.Fatalf("Acquire of a live item (%q) err = %v, want ErrLeaseHeld", who, err)
		}
		if _, err := f.end(a, succeeded()); err != nil {
			f.Fatalf("holder End after the failed Acquire (%q): %v", who, err)
		}
	}
}

// testProcessDeath: when a process dies all its Running items are
// candidates in the same round; before that none is.
func testProcessDeath(f *fixture) {
	k := f.kind("job")
	ids := []domain.ItemID{f.enqueue(k, "p"), f.enqueue(k, "p"), f.enqueue(k, "p")}
	for _, id := range ids {
		f.acquire(id, "A")
	}
	count := func() (n int) {
		r := f.cands([]domain.KindName{k}, 1000)
		for _, id := range ids {
			if has(r.Takeovers, id) {
				n++
			}
		}
		return n
	}
	if n := count(); n != 0 {
		f.Fatalf("%d candidates while A lives, want 0", n)
	}
	f.kill("A")
	if n := count(); n != len(ids) {
		f.Fatalf("%d candidates after A died, want %d", n, len(ids))
	}
}

func testSharedFence(f *fixture) {
	br := string(key("br"))
	first := f.enqueue("branch", br)
	second := f.enqueue("branch", br)
	a := f.acquire(first, "")
	if a.Lease.Key != "branch:"+br {
		f.Fatalf("lease key %q, want the declared fence key", a.Lease.Key)
	}
	if _, err := f.try(second, ""); !errors.Is(err, store.ErrLeaseHeld) {
		f.Fatalf("second item while the first runs: err = %v, want ErrLeaseHeld", err)
	}
	if _, err := f.end(a, succeeded()); err != nil {
		f.Fatalf("End first: %v", err)
	}
	b := f.acquire(second, "")
	if b.Lease.Gen <= a.Lease.Gen || b.No != 1 {
		f.Fatalf("second lease %+v no %d after %+v: gen must grow across items, no restart at 1", b.Lease, b.No, a.Lease)
	}
	if _, err := f.end(a, succeeded()); !errors.Is(err, store.ErrLeaseLost) {
		f.Fatalf("zombie End of the first run err = %v, want ErrLeaseLost", err)
	}
	if f.state(second) != domain.Running {
		f.Fatal("the zombie End touched the second item")
	}
}

func testDeadBudget(f *fixture) {
	id := f.enqueue("once", "p")
	a := f.acquire(id, "")
	if st, err := f.end(a, domain.Outcome{Kind: domain.OutcomeFailed}); err != nil || st != domain.Dead {
		f.Fatalf("End(non-retryable Failed) = %v, %v; want Dead", st, err)
	}
	if _, err := f.try(id, ""); !errors.Is(err, domain.ErrTerminal) {
		f.Fatalf("Acquire of a Dead item err = %v, want ErrTerminal", err)
	}
}

// MaxAttempts 1: the first death spends the one retry, the second is
// Dead, and the takeover that finds it so says ErrTerminal.
func testTakeoverDead(f *fixture) {
	id := f.enqueue("once", "p")
	f.acquire(id, "A")
	f.kill("A")
	f.acquire(id, "B")
	f.kill("B")
	if _, err := f.try(id, ""); !errors.Is(err, domain.ErrTerminal) {
		f.Fatalf("takeover spending the budget err = %v, want ErrTerminal", err)
	}
	if st := f.state(id); st != domain.Dead {
		f.Fatalf("state %v, want Dead committed", st)
	}
	_, recs := f.get(id)
	if len(recs) != 2 || recs[0].Outcome.Kind != domain.OutcomeAbandoned || recs[1].Outcome.Kind != domain.OutcomeAbandoned {
		f.Fatalf("attempt log %+v; want both dead attempts Abandoned", recs)
	}
}

// testOrphans: the Running items this identity holds are its orphans.
func testOrphans(f *fixture) {
	k := f.kind("job")
	id, other := f.enqueue(k, "p"), f.enqueue(k, "p")
	f.acquire(id, "")
	f.acquire(other, "")
	batch, err := f.items.Orphans(f.Context(), []domain.KindName{k}, nil)
	if err != nil || !has(batch.Items, id) || !has(batch.Items, other) || batch.More {
		f.Fatalf("Orphans = %+v, %v; want both Running items without More", batch, err)
	}
	for _, v := range batch.Items {
		if v.State != domain.Running {
			f.Fatalf("orphan %+v not Running", v)
		}
	}
}

func testOrphansScope(f *fixture) {
	k, otherKind := f.kind("job"), f.kind("job")
	own, ownOther := f.enqueue(k, "p"), f.enqueue(k, "p")
	wrongKind, foreign := f.enqueue(otherKind, "p"), f.enqueue(k, "p")
	f.acquire(own, "")
	f.acquire(ownOther, "")
	f.acquire(wrongKind, "")
	f.acquire(foreign, "A")

	batch, err := f.items.Orphans(f.Context(), []domain.KindName{k}, nil)
	if err != nil || batch.More || len(batch.Items) != 2 || !has(batch.Items, own) || !has(batch.Items, ownOther) ||
		has(batch.Items, wrongKind) || has(batch.Items, foreign) {
		f.Fatalf("Orphans for %s = %+v, %v; want only this holder's items of requested kind", k, batch, err)
	}
	batch, err = f.items.Orphans(f.Context(), nil, nil)
	if err != nil || batch.More || len(batch.Items) != 0 {
		f.Fatalf("Orphans with empty kinds = %+v, %v; want empty batch", batch, err)
	}
	batch, err = f.items.Orphans(f.Context(), []domain.KindName{k}, []domain.ItemID{own, ownOther})
	if err != nil || batch.More || len(batch.Items) != 0 {
		f.Fatalf("Orphans with all active = %+v, %v; want empty batch", batch, err)
	}
}

// testOrphansBatches checks the exact boundary and that repeated active-ID
// exclusions drain a larger set without duplicates or omissions.
func testOrphansBatches(f *fixture) {
	k := f.kind("job")
	all := make([]domain.ItemID, 0, app.OrphanBatchSize+1)
	for i := range app.OrphanBatchSize + 1 {
		if i > 0 {
			f.clock.AdvanceTo(f.clock.Now().Add(time.Second))
		}
		id := f.enqueue(k, "p")
		f.acquire(id, "")
		all = append(all, id)
	}
	kinds := []domain.KindName{k}

	boundary, err := f.items.Orphans(f.Context(), kinds, []domain.ItemID{all[0]})
	if err != nil || boundary.More || len(boundary.Items) != app.OrphanBatchSize || has(boundary.Items, all[0]) {
		f.Fatalf("Orphans with one active of %d = %d items, More %v, err %v; want the exact %d-item boundary without the active item",
			len(all), len(boundary.Items), boundary.More, err, app.OrphanBatchSize)
	}

	first, err := f.items.Orphans(f.Context(), kinds, nil)
	if err != nil || len(first.Items) != app.OrphanBatchSize || !first.More {
		f.Fatalf("first Orphans batch = %d items, More %v, err %v; want %d and More", len(first.Items), first.More, err, app.OrphanBatchSize)
	}
	want := make(map[domain.ItemID]struct{}, len(all))
	for _, id := range all {
		want[id] = struct{}{}
	}
	seen := make(map[domain.ItemID]struct{}, len(all))
	active := make([]domain.ItemID, 0, len(all))
	for _, v := range first.Items {
		if _, ok := want[v.ID]; !ok || v.Kind != k || v.State != domain.Running {
			f.Fatalf("first Orphans batch contains unexpected view %+v", v)
		}
		if _, duplicate := seen[v.ID]; duplicate {
			f.Fatalf("first Orphans batch repeats %s", v.ID)
		}
		seen[v.ID] = struct{}{}
		active = append(active, v.ID)
	}
	second, err := f.items.Orphans(f.Context(), kinds, active)
	if err != nil || second.More || len(second.Items) != 1 {
		f.Fatalf("second Orphans batch = %d items, More %v, err %v; want one item and no More", len(second.Items), second.More, err)
	}
	for _, v := range second.Items {
		if _, ok := want[v.ID]; !ok || v.Kind != k || v.State != domain.Running {
			f.Fatalf("second Orphans batch contains unexpected view %+v", v)
		}
		if _, duplicate := seen[v.ID]; duplicate {
			f.Fatalf("Orphans batches repeat %s", v.ID)
		}
		seen[v.ID] = struct{}{}
		active = append(active, v.ID)
	}
	if len(seen) != len(all) {
		f.Fatalf("Orphans batches returned %d distinct items, want all %d", len(seen), len(all))
	}
	last, err := f.items.Orphans(f.Context(), kinds, active)
	if err != nil || last.More || len(last.Items) != 0 {
		f.Fatalf("Orphans after all IDs are active = %+v, %v; want empty batch", last, err)
	}
}
