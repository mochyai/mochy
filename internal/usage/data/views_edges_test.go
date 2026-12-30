package data_test

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/storetest/matrix"
	"github.com/mochyai/mochy/internal/testkit/logicalclock"
	"github.com/mochyai/mochy/internal/usage/app"
	usagedata "github.com/mochyai/mochy/internal/usage/data"
	"github.com/mochyai/mochy/internal/usage/domain"
)

// A request lands in the hour of its start in UTC, in exactly one bucket,
// whatever zone the clock speaks and however close to the edge it began:
// the last microsecond of an hour stays in it, the first instant of the
// next opens the next, and a zone offset moves nothing.
// A range query takes whole hours: the hour at its end is out.
func TestHourBucketsHoldTheEdges(t *testing.T) {
	t.Parallel()
	matrix.Run(t, []store.Migrations{usagedata.Migrations()}, func(t *testing.T, db store.DB) {
		ctx := t.Context()
		ref := acquire(t, db, "hour-edges/lease")
		shanghai := time.FixedZone("CST", 8*3600)
		hour := time.Date(2026, 10, 30, 0, 0, 0, 0, time.UTC)
		// The shared clock starts at t0, past these edges, and only moves forward.
		clock := logicalclock.New(hour.Add(-time.Hour))
		begin, finish, st := app.NewBegin(db, usagedata.Bind, clock), app.NewFinish(db, usagedata.Bind, clock), usagedata.New(db)
		// The clock only moves forward, so the edges come in order, some spelled
		// in the zone of a client: 08:00 in UTC+8 is 00:00 UTC.
		starts := []struct {
			id   string
			at   time.Time
			hour time.Time
		}{
			{"edge-a", hour.Add(-time.Microsecond), hour.Add(-time.Hour)},
			{"edge-b", time.Date(2026, 10, 30, 8, 0, 0, 0, shanghai), hour},
			{"edge-c", time.Date(2026, 10, 30, 8, 59, 59, 999999000, shanghai), hour},
			{"edge-d", hour.Add(time.Hour), hour.Add(time.Hour)},
		}
		for _, s := range starts {
			clock.AdvanceTo(s.at)
			must(t, "begin "+s.id, begin.Do(ctx, app.BeginInput{RequestID: domain.RequestID(s.id), Lease: ref, Attribution: attr("o-edge", ref)}))
			must(t, "finish "+s.id, finish.Do(ctx, app.FinishInput{RequestID: domain.RequestID(s.id), Usage: known(1, 1)}))
		}
		want := map[time.Time]int64{}
		for _, s := range starts {
			want[s.hour]++
		}
		rows, err := st.OwnerHourly(ctx, "o-edge", hour.Add(-2*time.Hour), hour.Add(3*time.Hour))
		must(t, "hourly", err)
		got := map[time.Time]int64{}
		for _, r := range rows {
			if !r.Hour.Equal(r.Hour.Truncate(time.Hour)) {
				t.Fatalf("bucket %v is not on the hour", r.Hour)
			}
			got[r.Hour.UTC()] += r.Counts.Completed
		}
		if fmt.Sprint(got) != fmt.Sprint(want) {
			t.Fatalf("buckets %v, want %v", got, want)
		}
		var total int64
		for _, n := range got {
			total += n
		}
		if total != int64(len(starts)) {
			t.Fatalf("%d requests counted in %d buckets, want each in exactly one", total, len(starts))
		}
		// The end of a range is out: hour 00:00 holds two requests, 01:00 one.
		rows, err = st.OwnerHourly(ctx, "o-edge", hour, hour.Add(time.Hour))
		must(t, "one hour", err)
		if len(rows) != 1 || rows[0].Counts.Completed != 2 {
			t.Fatalf("[00:00, 01:00) = %+v, want one bucket of 2", rows)
		}
	})
}

// A cursor is a position in the caller's own rows, nothing more: another
// owner's cursor, one past the last row, one before the first and one that
// carries SQL in its id each give the caller only their own rows, an empty
// page at the end, and never another owner's request.
func TestRequestCursorsNeverCrossOwners(t *testing.T) {
	t.Parallel()
	matrix.Run(t, []store.Migrations{usagedata.Migrations()}, func(t *testing.T, db store.DB) {
		ctx := t.Context()
		u := wire(db)
		ref := acquire(t, db, "cursor-forgery/lease")
		for _, o := range []string{"o-cur-a", "o-cur-b"} {
			for j := range 3 {
				u.clock.AdvanceTo(t0.Add(time.Duration(j) * time.Minute))
				id := domain.RequestID(fmt.Sprintf("cur-%s-%d", o, j))
				must(t, "begin", u.begin.Do(ctx, app.BeginInput{RequestID: id, Lease: ref, Attribution: attr(o, ref)}))
			}
		}
		f := app.Filter{From: t0.Add(-time.Hour), To: t0.Add(time.Hour)}
		list := app.NewListRequests(u.st)
		ids := func(c app.Cursor, owner string) []domain.RequestID {
			t.Helper()
			rows, _, err := list.Do(ctx, kernel.OwnerID("o-cur-"+owner), f, c, 10)
			must(t, "list", err)
			var out []domain.RequestID
			for _, r := range rows {
				if string(r.Attribution.Owner) != "o-cur-"+owner {
					t.Fatalf("cursor %+v leaked %s's row %s to %s", c, r.Attribution.Owner, r.ID, owner)
				}
				out = append(out, r.ID)
			}
			return out
		}
		// b's last row as a cursor, read as a: a still gets only a's rows after that time.
		bLast := app.Cursor{StartedAt: t0.Add(time.Minute), RequestID: "cur-o-cur-b-1"}
		if got := ids(bLast, "a"); fmt.Sprint(got) != "[cur-o-cur-a-2]" {
			t.Fatalf("a with b's cursor = %v, want only a's row after it", got)
		}
		for _, c := range []struct {
			name string
			at   app.Cursor
			want string
		}{
			{"past the last row", app.Cursor{StartedAt: t0.Add(24 * time.Hour), RequestID: "zzz"}, "[]"},
			// "c" sorts before "x", so a's row at t0 is not after this cursor.
			{"sql in the id", app.Cursor{StartedAt: t0, RequestID: "x' OR '1'='1"}, "[cur-o-cur-a-1 cur-o-cur-a-2]"},
			{"before the first", app.Cursor{StartedAt: t0.Add(-24 * time.Hour)}, "[cur-o-cur-a-0 cur-o-cur-a-1 cur-o-cur-a-2]"},
		} {
			if got := fmt.Sprint(ids(c.at, "a")); got != c.want {
				t.Fatalf("%s: %s, want %s", c.name, got, c.want)
			}
		}
	})
}

func TestRequestPagesGroupAttemptsAcrossLateSettlement(t *testing.T) {
	t.Parallel()
	matrix.Run(t, []store.Migrations{usagedata.Migrations()}, func(t *testing.T, db store.DB) {
		ctx := t.Context()
		u := wire(db)
		ref := acquire(t, db, "group/lease")
		for i, id := range []domain.RequestID{"a", "b", "c"} {
			u.clock.AdvanceTo(t0.Truncate(time.Hour).Add(time.Duration(59+i) * time.Minute))
			a := attr("o-group", ref)
			if i != 1 {
				a.LogicalID, a.SourceAttempt, a.SourceID = "one", i+1, string(id)
			}
			must(t, "begin", u.begin.Do(ctx, app.BeginInput{RequestID: id, Lease: ref, Attribution: a}))
		}
		must(t, "finish last", u.finish.Do(ctx, app.FinishInput{RequestID: "c", Usage: known(5, 7)}))
		steal(t, db, "group/lease")
		must(t, "interrupt", db.InTx(ctx, func(ctx context.Context, tx store.Tx) error {
			return app.NewMarkInterrupted().Do(ctx, usagedata.Bind(tx), ref, u.clock.Now())
		}))
		late := app.FinishInput{RequestID: "a", Usage: known(2, 1), Failure: &app.Failure{}}
		must(t, "late finish", u.finish.Do(ctx, late))
		must(t, "repeat late finish", u.finish.Do(ctx, late))
		f := app.Filter{From: t0.Add(-time.Hour), To: t0.Add(2 * time.Hour)}
		totals := hourly(t, u.st, "o-group")
		if len(totals) != 2 || totals[0].Counts.Completed != 1 || totals[0].Counts.Failed != 0 || totals[0].Counts.Interrupted != 0 || totals[0].Tokens.Input != 2 || totals[1].Counts != (domain.Counts{Interrupted: 1}) || totals[1].Tokens.Input != 5 {
			t.Fatalf("public totals = %+v", totals)
		}
		rows, next, err := u.st.Requests(ctx, "o-group", f, app.Cursor{}, 1)
		must(t, "first page", err)
		if len(rows) != 1 || rows[0].ID != "a" || rows[0].Status != domain.StatusCompleted || rows[0].Usage != known(7, 8) || !rows[0].Late || rows[0].Attribution.SourceID != "" {
			t.Fatalf("first page = %+v", rows)
		}
		rows, next, err = u.st.Requests(ctx, "o-group", f, next, 1)
		must(t, "second page", err)
		if len(rows) != 1 || rows[0].ID != "b" || next != (app.Cursor{}) {
			t.Fatalf("second page = %+v, %+v", rows, next)
		}
	})
}

// Listed CostMicro equals the exact micro-credits charged to usage_balances for
// both single requests and multi-attempt logical requests, regardless of
// ascending or descending listing order.
func TestRequestsCostMicroAndMultiAttemptFolding(t *testing.T) {
	t.Parallel()
	matrix.Run(t, []store.Migrations{usagedata.Migrations()}, func(t *testing.T, db store.DB) {
		ctx := t.Context()
		u := wire(db)
		ref := acquire(t, db, "cost/lease")
		const grant int64 = 10_000
		if got := balance(t, db, "o-cost", "managed:a", grant); got != grant {
			t.Fatalf("initial balance = %d, want %d", got, grant)
		}

		// 1. Single priced request: 10 input * 10 + 5 output * 20 = 200 micro-credits.
		u.clock.AdvanceTo(t0)
		a1 := attr("o-cost", ref)
		a1.ChannelID = "managed:a"
		a1.Price = domain.Price{Input: 10 * domain.MicroCredits, Output: 20 * domain.MicroCredits}
		must(t, "begin single-priced", u.begin.Do(ctx, app.BeginInput{RequestID: "single-priced", Lease: ref, Attribution: a1}))
		must(t, "finish single-priced", u.finish.Do(ctx, app.FinishInput{RequestID: "single-priced", Usage: known(10, 5)}))

		// 2. Single unpriced request: CostMicro = 0.
		u.clock.AdvanceTo(t0.Add(time.Minute))
		a2 := attr("o-cost", ref)
		a2.ChannelID = "managed:a"
		must(t, "begin single-free", u.begin.Do(ctx, app.BeginInput{RequestID: "single-free", Lease: ref, Attribution: a2}))
		must(t, "finish single-free", u.finish.Do(ctx, app.FinishInput{RequestID: "single-free", Usage: known(50, 50)}))

		// 3. Single priced request with unknown usage: CostMicro = 0.
		u.clock.AdvanceTo(t0.Add(2 * time.Minute))
		a3 := attr("o-cost", ref)
		a3.ChannelID = "managed:a"
		a3.Price = a1.Price
		must(t, "begin single-unknown", u.begin.Do(ctx, app.BeginInput{RequestID: "single-unknown", Lease: ref, Attribution: a3}))
		must(t, "finish single-unknown", u.finish.Do(ctx, app.FinishInput{RequestID: "single-unknown", Failure: &app.Failure{}}))

		// 4. Multi-attempt logical request: attempt 1 charges 1 micro-credit (rounded up
		// from fractional) + 1 search at 10 micro-credits = 11; attempt 2 charges 7
		// micro-credits + 2 searches at 10 micro-credits = 27; folded total must be 38
		// with Searches == 3, matching usage_balances exactly.
		u.clock.AdvanceTo(t0.Add(3 * time.Minute))
		f1 := attr("o-cost", ref)
		f1.ChannelID = "managed:a"
		f1.LogicalID, f1.SourceAttempt, f1.SourceID = "lg-cost", 1, "src-1"
		f1.Price = domain.Price{Input: 1, Search: 10}
		must(t, "begin fold-1", u.begin.Do(ctx, app.BeginInput{RequestID: "fold-1", Lease: ref, Attribution: f1}))
		u.clock.AdvanceTo(t0.Add(3*time.Minute + 10*time.Second))
		u1 := known(1, 0)
		u1.Searches = 1
		must(t, "finish fold-1", u.finish.Do(ctx, app.FinishInput{RequestID: "fold-1", Usage: u1, Failure: &app.Failure{}}))

		u.clock.AdvanceTo(t0.Add(4 * time.Minute))
		f2 := attr("o-cost", ref)
		f2.ChannelID = "managed:a"
		f2.LogicalID, f2.SourceAttempt, f2.SourceID = "lg-cost", 2, "src-2"
		f2.Price = domain.Price{Input: 1, Output: 3 * domain.MicroCredits, Search: 10}
		must(t, "begin fold-2", u.begin.Do(ctx, app.BeginInput{RequestID: "fold-2", Lease: ref, Attribution: f2}))
		end2 := t0.Add(4*time.Minute + 15*time.Second)
		u.clock.AdvanceTo(end2)
		u2 := known(1, 2)
		u2.Searches = 2
		must(t, "finish fold-2", u.finish.Do(ctx, app.FinishInput{RequestID: "fold-2", Usage: u2}))

		// Total balance deduction must equal sum of listed CostMicro (200 + 0 + 0 + 38 = 238).
		charged := grant - balance(t, db, "o-cost", "managed:a", 0)
		if charged != 238 {
			t.Fatalf("balance charged = %d, want 238", charged)
		}

		for _, desc := range []bool{false, true} {
			f := app.Filter{From: t0.Add(-time.Hour), To: t0.Add(time.Hour), ChannelID: "managed:a", Desc: desc}
			rows, next, err := u.st.Requests(ctx, "o-cost", f, app.Cursor{}, 10)
			must(t, fmt.Sprintf("list desc=%v", desc), err)
			if next != (app.Cursor{}) || len(rows) != 4 {
				t.Fatalf("desc=%v: got %d rows next=%+v, want 4", desc, len(rows), next)
			}
			var listedSum int64
			byID := map[domain.RequestID]app.RequestRow{}
			for _, r := range rows {
				listedSum += r.CostMicro
				byID[r.ID] = r
			}
			if listedSum != charged {
				t.Fatalf("desc=%v: sum(CostMicro)=%d, want balance charged=%d", desc, listedSum, charged)
			}
			if byID["single-priced"].CostMicro != 200 || byID["single-free"].CostMicro != 0 || byID["single-unknown"].CostMicro != 0 {
				t.Fatalf("desc=%v: single costs = %d, %d, %d", desc,
					byID["single-priced"].CostMicro, byID["single-free"].CostMicro, byID["single-unknown"].CostMicro)
			}
			folded := byID["fold-1"]
			wantFoldedUsage := known(2, 2)
			wantFoldedUsage.Searches = 3
			if folded.Status != domain.StatusCompleted || !folded.EndedAt.Equal(end2) || folded.Usage != wantFoldedUsage || folded.CostMicro != 38 {
				t.Fatalf("desc=%v: folded = %+v, want completed at %v usage (2,2,searches=3) cost 38", desc, folded, end2)
			}
			wantFirst := domain.RequestID("single-priced")
			if desc {
				wantFirst = "fold-1"
			}
			if rows[0].ID != wantFirst {
				t.Fatalf("desc=%v: first row = %s, want %s", desc, rows[0].ID, wantFirst)
			}
		}
	})
}

func TestRequestDescCursorsNeverCrossOwners(t *testing.T) {
	t.Parallel()
	matrix.Run(t, []store.Migrations{usagedata.Migrations()}, func(t *testing.T, db store.DB) {
		ctx := t.Context()
		u := wire(db)
		ref := acquire(t, db, "desc-cursor/lease")
		for _, o := range []string{"o-dc-a", "o-dc-b"} {
			for j := range 3 {
				u.clock.AdvanceTo(t0.Add(time.Duration(j) * time.Minute))
				a := attr(o, ref)
				a.ChannelID = "managed:a"
				id := domain.RequestID(fmt.Sprintf("dc-%s-%d", o, j))
				must(t, "begin", u.begin.Do(ctx, app.BeginInput{RequestID: id, Lease: ref, Attribution: a}))
			}
		}
		f := app.Filter{From: t0.Add(-time.Hour), To: t0.Add(time.Hour), ChannelID: "managed:a", Desc: true}
		list := app.NewListRequests(u.st)
		ids := func(c app.Cursor) []domain.RequestID {
			t.Helper()
			rows, _, err := list.Do(ctx, "o-dc-a", f, c, 10)
			must(t, "list desc", err)
			var out []domain.RequestID
			for _, r := range rows {
				if r.Attribution.Owner != "o-dc-a" {
					t.Fatalf("desc cursor %+v leaked %s's row %s", c, r.Attribution.Owner, r.ID)
				}
				out = append(out, r.ID)
			}
			return out
		}
		// Another owner's cursor at minute 1: owner a sees only its rows before that point.
		bMid := app.Cursor{StartedAt: t0.Add(time.Minute), RequestID: "dc-o-dc-b-1"}
		if got := fmt.Sprint(ids(bMid)); got != "[dc-o-dc-a-1 dc-o-dc-a-0]" {
			t.Fatalf("a with b's cursor desc = %s, want [dc-o-dc-a-1 dc-o-dc-a-0]", got)
		}
		if got := fmt.Sprint(ids(app.Cursor{StartedAt: t0.Add(-time.Minute), RequestID: "aaa"})); got != "[]" {
			t.Fatalf("past oldest row desc = %s, want []", got)
		}
		if got := fmt.Sprint(ids(app.Cursor{StartedAt: t0.Add(time.Hour), RequestID: "zzz"})); got != "[dc-o-dc-a-2 dc-o-dc-a-1 dc-o-dc-a-0]" {
			t.Fatalf("before newest row desc = %s", got)
		}
	})
}
