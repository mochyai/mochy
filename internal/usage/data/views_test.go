package data_test

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/kernel/wallclock"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/usage/app"
	usagedata "github.com/mochyai/mochy/internal/usage/data"
	"github.com/mochyai/mochy/internal/usage/domain"
)

// testOwnerIsolation gives two owners the same tree and run ids; every view
// returns only the asking owner's data.
func testOwnerIsolation(t *testing.T, db store.DB) {
	u := wire(db)
	ctx := t.Context()
	ref := acquire(t, db, "iso/lease")
	for owner, in := range map[string]int64{"o-iso-a": 1, "o-iso-b": 50} {
		id := domain.RequestID("iso-" + owner)
		a := runAttr(owner, ref, "iso-run", "iso-run", "")
		a.TreeID = "iso-tree"
		must(t, "begin", u.begin.Do(ctx, app.BeginInput{RequestID: id, Lease: ref, Attribution: a}))
		must(t, "finish", u.finish.Do(ctx, app.FinishInput{RequestID: id, Usage: known(in, 0)}))
	}
	tree, err := u.st.Tree(ctx, "o-iso-a", "iso-tree")
	must(t, "tree", err)
	if len(tree) != 1 || tree[0].Tokens.Input != 1 {
		t.Fatalf("tree of a = %+v", tree)
	}
	for _, s := range []domain.Scope{domain.ScopeSelf, domain.ScopeLineage, domain.ScopeSubtree} {
		got, err := app.NewRunUsage(u.st).Do(ctx, "o-iso-a", "iso-run", s)
		must(t, "run", err)
		if got.Tokens.Input != 1 {
			t.Errorf("run %s of a = %+v, want input 1", s, got)
		}
	}
	if rows := hourly(t, u.st, "o-iso-a"); len(rows) != 1 || rows[0].Tokens.Input != 1 {
		t.Fatalf("hourly of a = %+v", rows)
	}
	reqs, _, err := u.st.Requests(ctx, "o-iso-a", app.Filter{From: t0.Add(-time.Hour), To: t0.Add(time.Hour)}, app.Cursor{}, 10)
	must(t, "requests", err)
	if len(reqs) != 1 || reqs[0].Attribution.Owner != "o-iso-a" {
		t.Fatalf("requests of a = %+v", reqs)
	}
}

// testRunRequests counts one run's requests of one purpose by status, each
// physical record on its own; other runs, purposes and owners stay out.
func testRunRequests(t *testing.T, db store.DB) {
	u := wire(db)
	ctx := t.Context()
	ref := acquire(t, db, "rr/lease")
	for _, r := range []struct {
		id, owner, purpose string
		run                kernel.RunID
		end                *app.FinishInput
	}{
		{"rr-done", "o-rr", "run", "rr-run", &app.FinishInput{Usage: known(1, 1)}},
		{"rr-failed", "o-rr", "run", "rr-run", &app.FinishInput{Failure: &app.Failure{}}},
		{"rr-cancelled", "o-rr", "run", "rr-run", &app.FinishInput{Failure: &app.Failure{Cancelled: true}}},
		{"rr-open", "o-rr", "run", "rr-run", nil},
		{"rr-summary", "o-rr", "compaction", "rr-run", &app.FinishInput{Usage: known(1, 1)}},
		{"rr-other-run", "o-rr", "run", "rr-other", &app.FinishInput{Usage: known(1, 1)}},
		{"rr-other-owner", "o-rr-b", "run", "rr-run", &app.FinishInput{Usage: known(1, 1)}},
	} {
		a := runAttr(r.owner, ref, r.run, r.run, "")
		a.Purpose = r.purpose
		id := domain.RequestID(r.id)
		must(t, "begin "+r.id, u.begin.Do(ctx, app.BeginInput{RequestID: id, Lease: ref, Attribution: a}))
		if r.end != nil {
			r.end.RequestID = id
			must(t, "finish "+r.id, u.finish.Do(ctx, *r.end))
		}
	}
	runs := app.NewRunUsage(u.st)
	got, err := runs.Requests(ctx, "o-rr", "rr-run", "run")
	must(t, "requests", err)
	if want := (domain.Counts{Open: 1, Completed: 1, Failed: 1, Cancelled: 1}); got != want {
		t.Fatalf("run requests = %+v, want %+v", got, want)
	}
	got, err = runs.Requests(ctx, "o-rr", "rr-none", "run")
	must(t, "requests of a run with none", err)
	if got != (domain.Counts{}) {
		t.Fatalf("run with no requests = %+v, want zero", got)
	}
}

func testRequestsPaging(t *testing.T, db store.DB) {
	u := wire(db)
	ctx := t.Context()
	ref := acquire(t, db, "page/lease")
	// Two records share each start time, so the cursor must break ties by id.
	for i := range 6 {
		u.clock.AdvanceTo(t0.Add(time.Duration(i/2) * time.Minute))
		id := domain.RequestID(fmt.Sprintf("page-%d", 5-i))
		a := attr("o-page", ref)
		if i%3 == 0 {
			a.Purpose = "compaction"
		}
		if i%2 == 1 {
			a.ChannelID = "ch-2"
		}
		must(t, "begin", u.begin.Do(ctx, app.BeginInput{RequestID: id, Lease: ref, Attribution: a}))
	}
	// Order is (started_at, request_id): page-4 before page-5 at minute 0.
	want := []domain.RequestID{"page-4", "page-5", "page-2", "page-3", "page-0", "page-1"}
	wantDesc := []domain.RequestID{"page-1", "page-0", "page-3", "page-2", "page-5", "page-4"}
	f := app.Filter{From: t0, To: t0.Add(time.Hour)}
	list := app.NewListRequests(u.st)
	var got []domain.RequestID
	var c app.Cursor
	for pages := 0; ; pages++ {
		rows, next, err := list.Do(ctx, "o-page", f, c, 4)
		must(t, "list", err)
		for _, r := range rows {
			got = append(got, r.ID)
		}
		if next == (app.Cursor{}) {
			if pages != 1 {
				t.Fatalf("pages = %d, want 2", pages+1)
			}
			break
		}
		c = next
	}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("paged ids = %v, want %v", got, want)
	}
	// Descending pagination reverses both started_at and request_id tie-breaks.
	var gotDesc []domain.RequestID
	c = app.Cursor{}
	descFilter := app.Filter{From: t0, To: t0.Add(time.Hour), Desc: true}
	for pages := 0; ; pages++ {
		rows, next, err := list.Do(ctx, "o-page", descFilter, c, 2)
		must(t, "list desc", err)
		for _, r := range rows {
			gotDesc = append(gotDesc, r.ID)
		}
		if next == (app.Cursor{}) {
			if pages != 2 {
				t.Fatalf("desc pages = %d, want 3", pages+1)
			}
			break
		}
		c = next
	}
	if fmt.Sprint(gotDesc) != fmt.Sprint(wantDesc) {
		t.Fatalf("desc paged ids = %v, want %v", gotDesc, wantDesc)
	}
	for _, tc := range []struct {
		name string
		f    app.Filter
		want []domain.RequestID
	}{
		{"purpose", app.Filter{From: t0, To: t0.Add(time.Hour), Purpose: "compaction"}, []domain.RequestID{"page-5", "page-2"}},
		{"range", app.Filter{From: t0.Add(time.Minute), To: t0.Add(2 * time.Minute)}, []domain.RequestID{"page-2", "page-3"}},
		{"tree", app.Filter{From: t0, To: t0.Add(time.Hour), TreeID: "tree-none"}, nil},
		{"run", app.Filter{From: t0, To: t0.Add(time.Hour), RunID: kernel.RunID("run-1")}, want},
		{"channel ch-2", app.Filter{From: t0, To: t0.Add(time.Hour), ChannelID: "ch-2"}, []domain.RequestID{"page-4", "page-2", "page-0"}},
		{"channel ch-2 desc", app.Filter{From: t0, To: t0.Add(time.Hour), ChannelID: "ch-2", Desc: true}, []domain.RequestID{"page-0", "page-2", "page-4"}},
		{"channel ch-1", app.Filter{From: t0, To: t0.Add(time.Hour), ChannelID: "ch-1"}, []domain.RequestID{"page-5", "page-3", "page-1"}},
		{"channel none", app.Filter{From: t0, To: t0.Add(time.Hour), ChannelID: "ch-none"}, nil},
	} {
		rows, next, err := list.Do(ctx, "o-page", tc.f, app.Cursor{}, 200)
		must(t, tc.name, err)
		var ids []domain.RequestID
		for _, r := range rows {
			ids = append(ids, r.ID)
		}
		if fmt.Sprint(ids) != fmt.Sprint(tc.want) || next != (app.Cursor{}) {
			t.Errorf("%s = %v next %+v, want %v", tc.name, ids, next, tc.want)
		}
	}
}

// testSiteHourly: the site summary sums each owner's hours per catalog
// model inside the range, across owners.
func testSiteHourly(t *testing.T, db store.DB) {
	u := wire(db)
	ctx := t.Context()
	ref := acquire(t, db, "site/lease")
	for owner, in := range map[string]int64{"o-site-a": 3, "o-site-b": 40} {
		for i := range 2 {
			id := domain.RequestID(fmt.Sprintf("site-%s-%d", owner, i))
			must(t, "begin", u.begin.Do(ctx, app.BeginInput{RequestID: id, Lease: ref, Attribution: attr(owner, ref)}))
			must(t, "finish", u.finish.Do(ctx, app.FinishInput{RequestID: id, Usage: known(in, 1)}))
		}
	}
	hour := hourly(t, u.st, "o-site-a")[0].Hour
	rows, err := u.st.SiteHourly(ctx, hour, hour.Add(time.Hour))
	must(t, "site", err)
	got := map[kernel.OwnerID]app.SiteRow{}
	for _, r := range rows {
		got[r.Owner] = r
	}
	for owner, in := range map[kernel.OwnerID]int64{"o-site-a": 6, "o-site-b": 80} {
		if r := got[owner]; r.Tokens.Input != in || r.Counts.Completed != 2 || r.CatalogModelID == "" {
			t.Errorf("%s = %+v, want input %d over 2 requests", owner, r, in)
		}
	}
	rows, err = u.st.SiteHourly(ctx, hour.Add(time.Hour), hour.Add(2*time.Hour))
	must(t, "site next hour", err)
	for _, r := range rows {
		if r.Owner == "o-site-a" || r.Owner == "o-site-b" {
			t.Fatalf("next hour has %+v; want none of these owners", r)
		}
	}
}

type retryTwiceReadDB struct {
	store.DB
}

func (d retryTwiceReadDB) Read(ctx context.Context, fn func(context.Context, store.Snapshot) error) error {
	return d.DB.Read(ctx, func(ctx context.Context, sn store.Snapshot) error {
		if err := fn(ctx, sn); err != nil {
			return err
		}
		return fn(ctx, sn)
	})
}

// Views closures must reset outer slices/structs at the start of every
// store.DB.Read attempt so a retried read never duplicates rows.
func testViewsResetOnReadRetry(t *testing.T, db store.DB) {
	u := wire(db)
	ctx := t.Context()
	ref := acquire(t, db, "retry-read/lease")
	a := runAttr("o-retry-read", ref, "rr-retry-run", "rr-retry-run", "")
	a.TreeID = "rr-retry-tree"
	must(t, "begin", u.begin.Do(ctx, app.BeginInput{RequestID: "rr-retry-1", Lease: ref, Attribution: a}))
	must(t, "finish", u.finish.Do(ctx, app.FinishInput{RequestID: "rr-retry-1", Usage: known(7, 3)}))

	retrying := usagedata.New(retryTwiceReadDB{DB: db})
	hour := hourly(t, u.st, "o-retry-read")[0].Hour

	hRows, err := retrying.OwnerHourly(ctx, "o-retry-read", hour, hour.Add(time.Hour))
	must(t, "OwnerHourly", err)
	if len(hRows) != 1 || hRows[0].Tokens.Input != 7 {
		t.Fatalf("OwnerHourly on retried read = %+v, want 1 non-duplicated row", hRows)
	}
	tRows, err := retrying.Tree(ctx, "o-retry-read", "rr-retry-tree")
	must(t, "Tree", err)
	if len(tRows) != 1 || tRows[0].Tokens.Input != 7 {
		t.Fatalf("Tree on retried read = %+v, want 1 non-duplicated row", tRows)
	}
	sRows, err := retrying.SiteHourly(ctx, hour, hour.Add(time.Hour))
	must(t, "SiteHourly", err)
	matched := 0
	for _, r := range sRows {
		if r.Owner == "o-retry-read" {
			matched++
		}
	}
	if matched != 1 {
		t.Fatalf("SiteHourly matched %d rows for o-retry-read, want 1", matched)
	}
	reqs, _, err := retrying.Requests(ctx, "o-retry-read", app.Filter{From: t0.Add(-time.Hour), To: t0.Add(time.Hour)}, app.Cursor{}, 10)
	must(t, "Requests", err)
	if len(reqs) != 1 || reqs[0].ID != "rr-retry-1" {
		t.Fatalf("Requests on retried read = %+v, want 1 non-duplicated row", reqs)
	}
}

func testPositiveCreditedChannels(t *testing.T, db store.DB) {
	ctx := t.Context()
	u := usagedata.New(db)
	q := app.NewPositiveCreditedChannels(u)
	credit := app.NewCredit(usagedata.Bind, wallclock.Clock{})
	debit := app.NewDebit(usagedata.Bind)
	owner := kernel.OwnerID("o-pos")

	// Admit-only free grant is excluded.
	_, err := app.NewBalance(db, usagedata.Bind).Do(ctx, owner, "managed:grant", 1000)
	must(t, "admit free", err)
	// Credited with positive balance is included.
	must(t, "credit pos", db.InTx(ctx, func(ctx context.Context, tx store.Tx) error {
		_, err := credit.In(ctx, tx, domain.CreditSpec{ID: "c-pos", Owner: owner, ChannelID: "managed:pos", Amount: 500, Grant: 0, Reason: "topup"})
		return err
	}))
	// Credited then drained to zero is excluded.
	must(t, "credit zero", db.InTx(ctx, func(ctx context.Context, tx store.Tx) error {
		if _, err := credit.In(ctx, tx, domain.CreditSpec{ID: "c-zero", Owner: owner, ChannelID: "managed:zero", Amount: 200, Grant: 0, Reason: "topup"}); err != nil {
			return err
		}
		_, err := debit.In(ctx, tx, owner, "managed:zero", 200)
		return err
	}))

	got, err := q.Do(ctx, nil, owner)
	must(t, "query nil snap", err)
	if len(got) != 1 || got[0] != "managed:pos" {
		t.Fatalf("got %v, want [managed:pos]", got)
	}

	// Calling inside a write Tx with sn=tx sees uncommitted credits without ErrNestedTx.
	errRollback := errors.New("rollback")
	txErr := db.InTx(ctx, func(ctx context.Context, tx store.Tx) error {
		if _, err := credit.In(ctx, tx, domain.CreditSpec{ID: "c-tx", Owner: owner, ChannelID: "managed:tx", Amount: 100, Grant: 0, Reason: "topup"}); err != nil {
			return err
		}
		inTxGot, err := q.Do(ctx, tx, owner)
		if err != nil {
			return err
		}
		if len(inTxGot) != 2 || inTxGot[0] != "managed:pos" || inTxGot[1] != "managed:tx" {
			t.Fatalf("in-tx got %v, want [managed:pos managed:tx]", inTxGot)
		}
		return errRollback
	})
	if !errors.Is(txErr, errRollback) {
		t.Fatalf("expected rollback sentinel, got %v", txErr)
	}
	gotAfter, err := q.Do(ctx, nil, owner)
	must(t, "query after rollback", err)
	if len(gotAfter) != 1 || gotAfter[0] != "managed:pos" {
		t.Fatalf("after rollback got %v, want [managed:pos]", gotAfter)
	}
}
