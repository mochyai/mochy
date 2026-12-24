package data_test

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/kernel/logicalclock"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/storetest/matrix"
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
