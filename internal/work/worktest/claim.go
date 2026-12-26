package worktest

import (
	"errors"
	"sync"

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
	page, err := f.items.Orphans(f.Context(), []domain.KindName{k}, nil, app.OrphanCursor{}, 256)
	if err != nil || !has(page.Views, id) || !has(page.Views, other) {
		f.Fatalf("Orphans = %+v, %v; want both Running items", page, err)
	}
	for _, v := range page.Views {
		if v.State != domain.Running {
			f.Fatalf("orphan %+v not Running", v)
		}
	}
}
