package data_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/storetest"
	"github.com/mochyai/mochy/internal/testkit/logicalclock"
	"github.com/mochyai/mochy/internal/usage/app"
	usagedata "github.com/mochyai/mochy/internal/usage/data"
	"github.com/mochyai/mochy/internal/usage/domain"
)

// useCases wires the app use cases to the SQL store, as host does.
type useCases struct {
	st     *usagedata.Store
	begin  *app.Begin
	finish *app.Finish
	clock  *logicalclock.Clock
}

func wire(db store.DB) useCases {
	st := usagedata.New(db)
	c := logicalclock.New(t0)
	return useCases{st: st, begin: app.NewBegin(db, usagedata.Bind, c), finish: app.NewFinish(db, usagedata.Bind, c), clock: c}
}

func acquire(t *testing.T, db store.DB, key string) kernel.LeaseRef {
	t.Helper()
	var ref kernel.LeaseRef
	must(t, "acquire "+key, db.InTx(t.Context(), func(_ context.Context, tx store.Tx) error {
		var err error
		ref, err = storetest.Take(t, db, tx, key)
		return err
	}))
	return ref
}

// steal is a takeover by another process.
func steal(t *testing.T, db store.DB, key string) kernel.LeaseRef {
	t.Helper()
	return storetest.TakeOver(t, db, key, false)
}

func known(in, out int64) domain.TokenUsage {
	return domain.TokenUsage{Known: true, Input: in, Output: out}
}

func hourly(t *testing.T, st *usagedata.Store, owner string) []app.HourRow {
	t.Helper()
	rows, err := st.OwnerHourly(t.Context(), kernel.OwnerID(owner), t0.Add(-24*time.Hour), t0.Add(24*time.Hour))
	must(t, "hourly", err)
	return rows
}

func testRollupsMerge(t *testing.T, db store.DB) {
	st := usagedata.New(db)
	k := domain.RollupKey{View: domain.ViewOwnerHourly, Owner: "o-merge", Hour: domain.HourBucket(t0),
		CatalogModelID: "m", ChannelID: "c"}
	zero := k
	zero.ChannelID = "c-zero"
	must(t, "apply", inTx(t, db, func(ctx context.Context, r app.Repos) error {
		return r.Rollups().Apply(ctx, []domain.RollupDelta{
			{Key: k, Counts: domain.Counts{Open: 1}, Tokens: domain.Tokens{Input: 5}},
			{Key: zero, Counts: domain.Counts{Open: 1}},
			{Key: k, Counts: domain.Counts{Open: -1, Completed: 1}, Tokens: domain.Tokens{Input: 2, Output: 3}},
			{Key: zero, Counts: domain.Counts{Open: -1}},
		})
	}))
	must(t, "apply again", inTx(t, db, func(ctx context.Context, r app.Repos) error {
		return r.Rollups().Apply(ctx, []domain.RollupDelta{{Key: k, Counts: domain.Counts{Completed: 1}}})
	}))
	rows := hourly(t, st, "o-merge")
	want := app.HourRow{Hour: domain.HourBucket(t0), CatalogModelID: "m", ChannelID: "c",
		Counts: domain.Counts{Completed: 2}, Tokens: domain.Tokens{Input: 7, Output: 3}}
	if len(rows) != 1 || rows[0] != want {
		t.Fatalf("hourly = %+v, want only %+v (zero-net key not written)", rows, want)
	}
}

func testBeginFinishFlow(t *testing.T, db store.DB) {
	u := wire(db)
	ctx := t.Context()
	ref := acquire(t, db, "flow/lease")
	a := attr("o-flow", ref)
	in := app.BeginInput{RequestID: "flow-1", Lease: ref, Attribution: a}
	must(t, "begin", u.begin.Do(ctx, in))
	must(t, "begin replay", u.begin.Do(ctx, in))
	other := in
	other.Attribution.ChannelID = "ch-2"
	wantErr(t, "conflicting begin", u.begin.Do(ctx, other), domain.ErrBeginConflict)

	u.clock.AdvanceTo(t0.Add(2 * time.Second))
	fin := app.FinishInput{RequestID: "flow-1", Usage: known(100, 20)}
	must(t, "finish", u.finish.Do(ctx, fin))
	must(t, "finish replay", u.finish.Do(ctx, fin))
	wantErr(t, "conflicting finish", u.finish.Do(ctx, app.FinishInput{RequestID: "flow-1", Failure: &app.Failure{}}),
		domain.ErrFinishConflict)
	wantErr(t, "finish unknown", u.finish.Do(ctx, app.FinishInput{RequestID: "flow-absent"}), domain.ErrNotBegun)

	rec, ver := get(t, db, "flow-1")
	if s := rec.Snapshot(); s.Status != domain.StatusCompleted || ver != 2 || !s.EndedAt.Equal(t0.Add(2*time.Second)) {
		t.Fatalf("record = %+v v%d, want completed v2", s, ver)
	}
	wantTotals := app.RunTotals{Counts: domain.Counts{Completed: 1}, Tokens: domain.Tokens{Input: 100, Output: 20}}
	rows := hourly(t, u.st, "o-flow")
	if len(rows) != 1 || rows[0].Counts != wantTotals.Counts || rows[0].Tokens != wantTotals.Tokens {
		t.Fatalf("hourly = %+v, want one row of %+v", rows, wantTotals)
	}
	tree, err := u.st.Tree(ctx, "o-flow", "tree-1")
	must(t, "tree", err)
	if len(tree) != 1 || tree[0].CatalogModelID != "gpt" || tree[0].Counts != wantTotals.Counts {
		t.Fatalf("tree = %+v", tree)
	}
	for _, s := range []domain.Scope{domain.ScopeSelf, domain.ScopeLineage} {
		got, err := u.st.Run(ctx, "o-flow", "run-1", s)
		must(t, "run "+string(s), err)
		if got != wantTotals {
			t.Fatalf("run %s = %+v, want %+v", s, got, wantTotals)
		}
	}
}

func testFenceRejectsStaleBegin(t *testing.T, db store.DB) {
	u := wire(db)
	old := acquire(t, db, "fence/lease")
	steal(t, db, "fence/lease")
	err := u.begin.Do(t.Context(), app.BeginInput{RequestID: "fence-1", Lease: old, Attribution: attr("o-fence", old)})
	wantErr(t, "stale begin", err, store.ErrLeaseLost)
	if rec, _ := get(t, db, "fence-1"); rec != nil {
		t.Fatalf("stale begin left a record: %+v", rec.Snapshot())
	}
	if rows := hourly(t, u.st, "o-fence"); len(rows) != 0 {
		t.Fatalf("stale begin touched views: %+v", rows)
	}
}

// testInterruptAndLateUpgrade runs MarkInterrupted in the takeover Tx, as
// the attempt-end hook does, then lets a late Finish upgrade the record.
func testInterruptAndLateUpgrade(t *testing.T, db store.DB) {
	u := wire(db)
	ctx := t.Context()
	ref := acquire(t, db, "intr/lease")
	for _, id := range []domain.RequestID{"intr-1", "intr-2"} {
		must(t, "begin", u.begin.Do(ctx, app.BeginInput{RequestID: id, Lease: ref, Attribution: attr("o-intr", ref)}))
	}
	must(t, "finish intr-2", u.finish.Do(ctx, app.FinishInput{RequestID: "intr-2", Usage: known(5, 1)}))
	mark := app.NewMarkInterrupted()
	steal(t, db, "intr/lease")
	must(t, "attempt end", db.InTx(ctx, func(ctx context.Context, tx store.Tx) error {
		return mark.Do(ctx, usagedata.Bind(tx), ref, t0.Add(time.Minute))
	}))
	rec, _ := get(t, db, "intr-1")
	if rec.Status() != domain.StatusInterrupted {
		t.Fatalf("intr-1 = %s, want interrupted", rec.Status())
	}
	rows := hourly(t, u.st, "o-intr")
	if len(rows) != 1 || rows[0].Counts != (domain.Counts{Interrupted: 1, Completed: 1}) {
		t.Fatalf("hourly after interrupt = %+v", rows)
	}
	must(t, "late finish", u.finish.Do(ctx, app.FinishInput{RequestID: "intr-1", Usage: known(30, 4)}))
	rec, _ = get(t, db, "intr-1")
	if s := rec.Snapshot(); s.Status != domain.StatusCompleted || !s.Late {
		t.Fatalf("intr-1 after late finish = %+v, want completed and late", s)
	}
	rows = hourly(t, u.st, "o-intr")
	want := app.HourRow{Hour: domain.HourBucket(t0), CatalogModelID: "gpt", ChannelID: "ch-1",
		Counts: domain.Counts{Completed: 2}, Tokens: domain.Tokens{Input: 35, Output: 5}}
	if len(rows) != 1 || rows[0] != want {
		t.Fatalf("hourly after upgrade = %+v, want %+v", rows, want)
	}
}

// runAttr places a record of owner on run in the lineage rooted at root.
func runAttr(owner string, ref kernel.LeaseRef, run, root, parent kernel.RunID) domain.Attribution {
	a := attr(owner, ref)
	a.Lineage = domain.Lineage{RunID: run, RootRunID: root, ParentRunID: parent}
	return a
}

func testRunScopes(t *testing.T, db store.DB) {
	u := wire(db)
	ctx := t.Context()
	ref := acquire(t, db, "scope/lease")
	for i, r := range []struct {
		run, root, parent kernel.RunID
		in                int64
	}{
		{"s-root", "s-root", "", 1},
		{"s-child", "s-root", "s-root", 10},
		{"s-grand", "s-root", "s-child", 100},
		{"s-other", "s-other", "", 1000},
	} {
		id := domain.RequestID("scope-" + string(r.run))
		must(t, "begin", u.begin.Do(ctx, app.BeginInput{RequestID: id, Lease: ref,
			Attribution: runAttr("o-scope", ref, r.run, r.root, r.parent)}))
		if i < 3 {
			must(t, "finish", u.finish.Do(ctx, app.FinishInput{RequestID: id, Usage: known(r.in, 0)}))
		}
	}
	run := app.NewRunUsage(u.st)
	for _, tc := range []struct {
		run    kernel.RunID
		scope  domain.Scope
		input  int64
		counts domain.Counts
	}{
		{"s-root", domain.ScopeSelf, 1, domain.Counts{Completed: 1}},
		{"s-root", domain.ScopeLineage, 111, domain.Counts{Completed: 3}},
		{"s-root", domain.ScopeSubtree, 111, domain.Counts{Completed: 3}},
		{"s-child", domain.ScopeSelf, 10, domain.Counts{Completed: 1}},
		{"s-child", domain.ScopeLineage, 0, domain.Counts{}}, // lineage rows exist only for roots
		{"s-child", domain.ScopeSubtree, 110, domain.Counts{Completed: 2}},
		{"s-grand", domain.ScopeSubtree, 100, domain.Counts{Completed: 1}},
		{"s-other", domain.ScopeSubtree, 0, domain.Counts{Open: 1}},
	} {
		got, err := run.Do(ctx, "o-scope", tc.run, tc.scope)
		must(t, "run usage", err)
		if got.Tokens.Input != tc.input || got.Counts != tc.counts {
			t.Errorf("%s %s = %+v, want input %d counts %+v", tc.run, tc.scope, got, tc.input, tc.counts)
		}
	}
	// A run is known from its first request's Begin; one with none, or
	// another owner's, is not found.
	for _, c := range []struct {
		owner kernel.OwnerID
		run   kernel.RunID
	}{{"o-scope", "s-absent"}, {"o-elsewhere", "s-root"}} {
		if _, err := run.Do(ctx, c.owner, c.run, domain.ScopeSubtree); !errors.Is(err, app.ErrNotFound) {
			t.Errorf("%s %s: %v; want ErrNotFound", c.owner, c.run, err)
		}
	}
}

func testConcurrentRollups(t *testing.T, db store.DB) {
	u := wire(db)
	ctx := t.Context()
	ref := acquire(t, db, "conc/lease")
	const n = 8
	errs := make(chan error, n)
	for i := range n {
		go func() {
			id := domain.RequestID("conc-" + string(rune('a'+i)))
			err := u.begin.Do(ctx, app.BeginInput{RequestID: id, Lease: ref, Attribution: attr("o-conc", ref)})
			if err == nil {
				err = u.finish.Do(ctx, app.FinishInput{RequestID: id, Usage: known(1, 2)})
			}
			errs <- err
		}()
	}
	for range n {
		must(t, "concurrent begin/finish", <-errs)
	}
	rows := hourly(t, u.st, "o-conc")
	if len(rows) != 1 || rows[0].Counts != (domain.Counts{Completed: n}) || rows[0].Tokens.Output != 2*n {
		t.Fatalf("hourly = %+v, want %d completed", rows, n)
	}
}
