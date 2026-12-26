package data_test

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/query"
	"github.com/mochyai/mochy/internal/testkit"
	"github.com/mochyai/mochy/internal/work/app"
	workdata "github.com/mochyai/mochy/internal/work/data"
	"github.com/mochyai/mochy/internal/work/domain"
)

// claimCases are what only the store shows of a claim: its hooks, its
// lease table and its reads; the claim rules run in worktest.
var claimCases = []testCase{
	{"TakeoverHooksGetBothLeases", testTakeoverHooks},
	{"ForeignLeasesDoNotStarve", testNoStarvation},
	{"BudgetSpentGoesDeadFenced", testDeadFenced},
	{"TakeoverSpendsBudgetReleases", testTakeoverDead},
	{"OwnAttemptEnd", testOwnEnd},
	{"EndTxInOwnersTx", testEndTx},
	{"ProgressTxResetsFailures", testProgressTx},
	{"CandidatesOneRead", testCandidatesOneRead},
	{"CandidatesPastKeyHeldItems", testCandidatesPastKeyHeldItems},
	{"ReleaseHintsReadyAtOnce", testReleaseHintsReadyAtOnce},
	{"OrphansOrderAndUnbounded", testOrphansOrderAndUnbounded},
	{"OrphansEqualStartedAtTieBoundary", testOrphansEqualStartedAtTieBoundary},
}

func succeeded() domain.Outcome { return domain.Outcome{Kind: domain.OutcomeSucceeded} }

// testTakeoverHooks: a takeover runs the AttemptEnd hooks once, Abandoned:
// the event names the old lease (usage finds the attempt's rows by it),
// the hook's lease is the taker's, valid in the Tx (execution seals the
// abandoned execution under it).
func testTakeoverHooks(t *testing.T, f *fx) {
	id := f.enqueue(t, "job", "p")
	a := f.acquire(t, id, "A")
	f.kill(t, "A")
	b := f.acquire(t, id, "")
	if ended := f.endedFor(id); len(ended) != 1 || ended[0].Lease != a.Lease || ended[0].Outcome.Kind != domain.OutcomeAbandoned {
		t.Fatalf("AttemptEnd hooks = %+v, want one Abandoned of the old lease %+v", ended, a.Lease)
	}
	f.mu.Lock()
	got := f.hookLeases[len(f.hookLeases)-1]
	f.mu.Unlock()
	if got.lease != b.Lease || got.check != nil {
		t.Fatalf("hook lease %+v (check %v); want the taker's %+v, valid in the Tx", got.lease, got.check, b.Lease)
	}
}

// claimable is one Candidates call's two halves, takeovers first.
func (f *fx) claimable(t *testing.T, kinds []domain.KindName, limit int) ([]domain.ClaimableView, error) {
	t.Helper()
	r, err := f.st.Candidates(t.Context(), kinds, f.clock.Now(), limit)
	return append(r.Takeovers, r.Due...), err
}

func hasView(vs []domain.ClaimableView, id domain.ItemID, st domain.ItemState) bool {
	for _, v := range vs {
		if v.ID == id && v.State == st {
			return true
		}
	}
	return false
}

func testNoStarvation(t *testing.T, f *fx) {
	// Many expired exec leases with no work item behind them.
	err := f.db.InTx(t.Context(), func(_ context.Context, tx store.Tx) error {
		for i := range 50 {
			_, err := query.Of(tx).Exec(`INSERT INTO store_leases (key, holder, gen) VALUES (?, ?, 1)`,
				fmt.Sprintf("exec:%s-%d", key("stale"), i), "dead-"+string(key("x")))
			if err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		t.Fatalf("seed exec leases: %v", err)
	}
	id := f.enqueue(t, "once", "p")
	f.acquire(t, id, "S")
	f.kill(t, "S")
	views, err := f.claimable(t, []domain.KindName{"once"}, 1)
	if err != nil || len(views) != 1 || views[0].ID != id {
		t.Fatalf("Candidates(limit 1) = %v, %v; want the expired item %s", views, err, id)
	}
}

func testDeadFenced(t *testing.T, f *fx) {
	id := f.enqueue(t, "once", "p")
	a := f.acquire(t, id, "")
	st, err := f.st.End(t.Context(), a.No, a.Lease, domain.Outcome{Kind: domain.OutcomeFailed}, f.clock.Now(), specs["once"])
	if err != nil || st != domain.Dead {
		t.Fatalf("End(non-retryable Failed) = %v, %v; want Dead", st, err)
	}
	terms := f.termsFor(id)
	if len(terms) != 1 || terms[0].lease != a.Lease || terms[0].check != nil || terms[0].ev.State != domain.Dead {
		t.Fatalf("Terminal hooks = %+v; want one Dead call under the live lease %+v", terms, a.Lease)
	}
	if _, err := f.try(t, id); !errors.Is(err, domain.ErrTerminal) {
		t.Fatalf("Acquire of a Dead item err = %v, want ErrTerminal", err)
	}
}

// MaxAttempts 1: the first death spends the one retry, the second is Dead.
func testTakeoverDead(t *testing.T, f *fx) {
	id := f.enqueue(t, "once", "p")
	first := f.acquire(t, id, "A")
	f.kill(t, "A")
	a := f.acquire(t, id, "B")
	f.kill(t, "B")
	_, err := f.try(t, id)
	if !errors.Is(err, domain.ErrTerminal) {
		t.Fatalf("takeover spending the budget err = %v, want ErrTerminal", err)
	}
	if st := f.state(t, id); st != domain.Dead {
		t.Fatalf("state %v, want Dead committed", st)
	}
	terms := f.termsFor(id)
	if len(terms) != 1 || terms[0].check != nil || terms[0].lease.Gen != a.Lease.Gen+1 {
		t.Fatalf("Terminal hooks = %+v; want one call under the takeover lease (gen %d)", terms, a.Lease.Gen+1)
	}
	if ended := f.endedFor(id); len(ended) != 2 || ended[0].Lease != first.Lease || ended[1].Lease != a.Lease {
		t.Fatalf("AttemptEnd hooks = %+v; want Abandoned under each old lease", ended)
	}
	var got []store.LeaseInfo
	err = f.db.Read(t.Context(), func(_ context.Context, rh store.Snapshot) (err error) {
		got, err = f.db.Leases().Get(rh, a.Lease.Key)
		return err
	})
	if err != nil || len(got) != 1 || got[0].Holder != "" {
		t.Fatalf("the takeover lease was not released: %+v, %v", got, err)
	}
}

// readsDB counts read Txs.
type readsDB struct {
	store.DB
	reads *int
}

func (d readsDB) Read(ctx context.Context, fn func(context.Context, store.Snapshot) error) error {
	*d.reads++
	return d.DB.Read(ctx, fn)
}

// testCandidatesPastKeyHeldItems: due items queued behind a key a live
// holder keeps are not read as Due. A round reads the oldest due items up
// to its limit, and these cannot be claimed whatever the round does, so
// once they are the oldest they would fill every read and hide the items
// behind them that can. They come back as soon as the key's holder is
// gone: the commit that frees it hints ready, a holder that dies brings a
// Resync.
func testCandidatesPastKeyHeldItems(t *testing.T, f *fx) {
	holder := f.enqueue(t, "branch", "x")
	f.acquire(t, holder, "A")
	var blocked []domain.ItemID
	for range 3 {
		f.clock.AdvanceTo(f.clock.Now().Add(time.Millisecond))
		blocked = append(blocked, f.enqueue(t, "branch", "x"))
	}
	f.clock.AdvanceTo(f.clock.Now().Add(time.Millisecond))
	free := f.enqueue(t, "branch", "y")
	kinds := []domain.KindName{"branch"}

	views, err := f.claimable(t, kinds, 2)
	if err != nil || !hasView(views, free, domain.Scheduled) {
		t.Fatalf("Candidates(limit 2) = %v, %v; want the item on a free key, which is the newest", views, err)
	}
	for _, id := range blocked {
		if hasView(views, id, domain.Scheduled) {
			t.Fatalf("Candidates(limit 2) = %v holds %s, which waits for a key a live holder keeps", views, id)
		}
	}

	f.kill(t, "A")
	views, err = f.claimable(t, kinds, 100)
	if err != nil || !hasView(views, holder, domain.Running) {
		t.Fatalf("Candidates after the holder died = %v, %v; want its item as a takeover", views, err)
	}
	for _, id := range append(blocked, free) {
		if !hasView(views, id, domain.Scheduled) {
			t.Fatalf("Candidates after the holder died = %v lacks %s: its key is free to claim", views, id)
		}
	}
}

// testCandidatesOneRead: one claim round's takeovers, due items and next
// Due come from one read Tx.
func testCandidatesOneRead(t *testing.T, f *fx) {
	dead := f.enqueue(t, "job", "p")
	f.acquire(t, dead, "A")
	f.kill(t, "A")
	due := f.enqueue(t, "job", "p")
	later := f.clock.Now().Add(time.Minute).UTC().Truncate(time.Microsecond)
	if _, _, err := submit(t, f.db, f.st, f.clock, app.EnqueueReq{Kind: "job", Key: key("one-read"), Payload: []byte("p"), Due: later}); err != nil {
		t.Fatal(err)
	}
	var reads int
	st := workdata.New(readsDB{DB: f.db, reads: &reads}, f.opts)
	r, err := st.Candidates(t.Context(), []domain.KindName{"job"}, f.clock.Now(), 1000)
	if err != nil || !hasView(r.Takeovers, dead, domain.Running) || !hasView(r.Due, due, domain.Scheduled) ||
		!r.HasNext || r.NextDue.After(later) {
		t.Fatalf("Candidates = %+v, %v; want the takeover, the due item and a next Due by %v", r, err, later)
	}
	if reads != 1 {
		t.Fatalf("Candidates used %d read Txs, want 1", reads)
	}
}

// testReleaseHintsReadyAtOnce (code:memory#13): an end releases its
// FenceKey and hints ready at once, so an item queued behind the key is
// claimable while the old holder is still alive, not after its liveness
// row expires.
func testReleaseHintsReadyAtOnce(t *testing.T, f *fx) {
	holder := f.enqueue(t, "branch", "x")
	a := f.acquire(t, holder, "A")
	blocked := f.enqueue(t, "branch", "x")
	kinds := []domain.KindName{"branch"}
	if views, err := f.claimable(t, kinds, 100); err != nil || hasView(views, blocked, domain.Scheduled) {
		t.Fatalf("Candidates while the key is held = %v, %v; want %s blocked", views, err, blocked)
	}

	ready := f.db.Hints().Subscribe(t.Context(), app.TopicReady)
	at := f.clock.Now().Add(time.Millisecond)
	f.clock.AdvanceTo(at)
	if _, err := f.st.End(t.Context(), a.No, a.Lease, succeeded(), at, specs["branch"]); err != nil {
		t.Fatalf("End: %v", err)
	}
	due := make(chan time.Time, 1)
	go func() {
		for h := range ready {
			if d, err := app.DecodeReady(h.Payload); err == nil {
				due <- d
				return
			}
		}
	}()
	testkit.Eventually(t, "a ready Hint for the release", testkit.Patience, func() bool { return len(due) > 0 })
	if d := <-due; !d.Equal(at) {
		t.Fatalf("the release hinted due %v, want %v", d, at)
	}
	views, err := f.claimable(t, kinds, 100)
	if err != nil || !hasView(views, blocked, domain.Scheduled) {
		t.Fatalf("Candidates after the release = %v, %v; want %s due at once", views, err, blocked)
	}
	f.acquire(t, blocked, "")
}

// testOrphansOrderAndUnbounded verifies Orphans paginates across more than
// 256 Running items in deterministic (started_at, id) order with bounded pages
// and SQL exclusion of healthy in-process items.
func testOrphansOrderAndUnbounded(t *testing.T, f *fx) {
	const total = 260
	want := make([]domain.ItemID, 0, total)
	for i := range total {
		f.clock.AdvanceTo(f.clock.Now().Add(time.Microsecond))
		id := f.enqueue(t, "job", fmt.Sprintf("orphan-%d", i))
		f.acquire(t, id, "")
		want = append(want, id)
	}
	const pageLimit = 100
	var views []domain.ClaimableView
	var cursor app.OrphanCursor
	pages := 0
	for {
		page, err := f.st.Orphans(t.Context(), []domain.KindName{"job"}, nil, cursor, pageLimit)
		if err != nil {
			t.Fatalf("Orphans page %d: %v", pages, err)
		}
		if len(page.Views) > pageLimit {
			t.Fatalf("Orphans page %d returned %d items, want <= %d", pages, len(page.Views), pageLimit)
		}
		views = append(views, page.Views...)
		pages++
		if !page.More {
			break
		}
		cursor = page.Next
	}
	if pages < 3 || len(views) < total {
		t.Fatalf("Orphans returned %d items across %d pages, want at least %d items across >=3 pages", len(views), pages, total)
	}
	pos := make(map[domain.ItemID]int, len(views))
	for i, v := range views {
		pos[v.ID] = i
	}
	prev := -1
	for _, id := range want {
		p, ok := pos[id]
		if !ok {
			t.Fatalf("Orphans missed item %s (got %d items)", id, len(views))
		}
		if p <= prev {
			t.Fatalf("Orphans order violated at %s: pos %d after %d", id, p, prev)
		}
		prev = p
	}

	// Excluding the first 258 healthy items in SQL must return the last 2
	// orphans in a single bounded page.
	excluded := want[:total-2]
	page, err := f.st.Orphans(t.Context(), []domain.KindName{"job"}, excluded, app.OrphanCursor{}, 10)
	if err != nil {
		t.Fatalf("Orphans with exclude: %v", err)
	}
	gotExcluded := make(map[domain.ItemID]bool, len(page.Views))
	for _, v := range page.Views {
		gotExcluded[v.ID] = true
	}
	for _, id := range excluded {
		if gotExcluded[id] {
			t.Fatalf("Orphans returned excluded healthy item %s", id)
		}
	}
	for _, id := range want[total-2:] {
		if !gotExcluded[id] {
			t.Fatalf("Orphans with exclude missed trailing orphan %s (got %v)", id, page.Views)
		}
	}
}

// testOrphansEqualStartedAtTieBoundary verifies that an equal-started_at tie
// group spanning a keyset page boundary paginates deterministically by id
// with zero duplicates and zero skips on both SQLite and PostgreSQL.
func testOrphansEqualStartedAtTieBoundary(t *testing.T, f *fx) {
	const tieCount = 5
	tied := make([]domain.ItemID, 0, tieCount)
	// Acquire all items at the exact same clock timestamp so their started_at
	// values are identical and tie-breaking relies purely on id.
	for i := range tieCount {
		id := f.enqueue(t, "job", fmt.Sprintf("tie-%d", i))
		f.acquire(t, id, "")
		tied = append(tied, id)
	}
	slices.Sort(tied)
	tieSet := make(map[domain.ItemID]bool, tieCount)
	for _, id := range tied {
		tieSet[id] = true
	}

	var got []domain.ItemID
	seen := make(map[domain.ItemID]bool, tieCount)
	var cursor app.OrphanCursor
	pages := 0
	for {
		page, err := f.st.Orphans(t.Context(), []domain.KindName{"job"}, nil, cursor, 2)
		if err != nil {
			t.Fatalf("Orphans tie page %d: %v", pages, err)
		}
		if len(page.Views) > 2 {
			t.Fatalf("Orphans tie page %d returned %d items, want <= 2", pages, len(page.Views))
		}
		pages++
		for _, v := range page.Views {
			if !tieSet[v.ID] {
				continue
			}
			if seen[v.ID] {
				t.Fatalf("Orphans tie pagination duplicated item %s", v.ID)
			}
			seen[v.ID] = true
			got = append(got, v.ID)
		}
		if !page.More {
			break
		}
		cursor = page.Next
	}
	if pages < 3 {
		t.Fatalf("Orphans tie pagination took %d pages, want >= 3 for %d items at limit 2", pages, tieCount)
	}
	if !slices.Equal(got, tied) {
		t.Fatalf("Orphans tie pagination got %v, want strictly ascending %v", got, tied)
	}
}
