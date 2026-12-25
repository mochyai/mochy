package data_test

import (
	"fmt"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/storetest/matrix"
	"github.com/mochyai/mochy/internal/usage/app"
	usagedata "github.com/mochyai/mochy/internal/usage/data"
	"github.com/mochyai/mochy/internal/usage/domain"
)

// Restoring usage preserves the imported balance; historical records are
// counted in views but must not charge that balance a second time.
func TestRestoreKeepsBalancesAndIsNotRegranted(t *testing.T) {
	t.Parallel()
	matrix.Run(t, []store.Migrations{usagedata.Migrations()}, func(t *testing.T, db store.DB) {
		ctx := t.Context()
		ref := acquire(t, db, "restore/lease")
		a := attr("restored", ref)
		a.Price = tenPerToken
		snap := domain.Snapshot{ID: "restored-request", Attribution: a, StartedAt: t0,
			Status: domain.StatusCompleted, Usage: known(30, 4), EndedAt: t0.Add(time.Second)}
		balances := []app.RestoredBalance{{Owner: a.Owner, Channel: a.ChannelID, Micro: 7}}
		restore := app.NewRestore(db, usagedata.Bind)
		must(t, "restore", restore.Do(ctx, []domain.Snapshot{snap}, balances))
		if got := balance(t, db, "restored", a.ChannelID, 1_000); got != 7 {
			t.Fatalf("first balance after restore = %d, want 7", got)
		}
		rec, version := get(t, db, string(snap.ID))
		if rec == nil {
			t.Fatal("restored record missing")
		}
		wantSnap := snap
		wantSnap.CostMicro = a.Price.Cost(snap.Usage)
		sameSnap(t, "restored record", rec.Snapshot(), wantSnap)
		st := usagedata.New(db)
		before := hourly(t, st, "restored")
		want := app.HourRow{Hour: domain.HourBucket(t0), CatalogModelID: a.CatalogModelID,
			ChannelID: a.ChannelID, Counts: domain.Counts{Completed: 1}, Tokens: domain.Tokens{Input: 30, Output: 4}}
		if !slices.Equal(before, []app.HourRow{want}) {
			t.Fatalf("restored rollup = %+v, want %+v", before, want)
		}

		// Insert a new record before the duplicate: the rejected batch must
		// roll it back along with any view or balance changes.
		first := snap
		first.ID = "rolled-back-request"
		balances[0].Micro = 9_999
		wantErr(t, "duplicate restore", restore.Do(ctx, []domain.Snapshot{first, snap}, balances), app.ErrExists)
		if rec, _ := get(t, db, string(first.ID)); rec != nil {
			t.Fatal("failed restore left the earlier record")
		}
		rec, afterVersion := get(t, db, string(snap.ID))
		sameSnap(t, "record after duplicate restore", rec.Snapshot(), wantSnap)
		if afterVersion != version {
			t.Fatalf("duplicate restore changed version: %d -> %d", version, afterVersion)
		}
		if after := hourly(t, st, "restored"); !slices.Equal(after, before) {
			t.Fatalf("duplicate restore changed rollup: %+v -> %+v", before, after)
		}
		if got := balance(t, db, "restored", a.ChannelID, 1_000); got != 7 {
			t.Fatalf("duplicate restore changed balance to %d", got)
		}
	})
}

// A restore racing the owner's first balance read leaves one balance, the
// restored one or the grant, whichever row was written first: never a sum
// or a third value, the read agrees with every later read, and the restore
// succeeds either way with its record and rollup counted once. Many owners
// race at one release so the two orders both happen on PG, where the
// transactions truly overlap.
func TestRestoreRacesFirstBalanceRead(t *testing.T) {
	t.Parallel()
	matrix.Run(t, []store.Migrations{usagedata.Migrations()}, func(t *testing.T, db store.DB) {
		const owners, grant, restored = 32, 1_000, 7
		ctx := t.Context()
		restore := app.NewRestore(db, usagedata.Bind)
		ref := acquire(t, db, "restore-race/lease")
		snap := func(o int) domain.Snapshot {
			a := attr(fmt.Sprintf("race-%d", o), ref)
			a.ChannelID = "managed:ds"
			return domain.Snapshot{ID: domain.RequestID(fmt.Sprintf("race-req-%d", o)), Attribution: a, StartedAt: t0,
				Status: domain.StatusCompleted, Usage: known(3, 1), EndedAt: t0.Add(time.Second)}
		}
		start := make(chan struct{})
		var wg sync.WaitGroup
		errs := make(chan error, 2*owners)
		first := make([]int64, owners)
		for o := range owners {
			s := snap(o)
			wg.Go(func() {
				<-start
				errs <- restore.Do(ctx, []domain.Snapshot{s}, []app.RestoredBalance{{Owner: s.Attribution.Owner, Channel: "managed:ds", Micro: restored}})
			})
			wg.Go(func() {
				<-start
				var err error
				first[o], err = app.NewBalance(db, usagedata.Bind).Do(ctx, s.Attribution.Owner, "managed:ds", grant)
				errs <- err
			})
		}
		close(start)
		wg.Wait()
		close(errs)
		for err := range errs {
			must(t, "restore or first read", err)
		}
		st := usagedata.New(db)
		for o := range owners {
			s := snap(o)
			if first[o] != restored && first[o] != grant {
				t.Fatalf("owner %d first read %d, want %d or %d", o, first[o], restored, grant)
			}
			if got := balance(t, db, string(s.Attribution.Owner), "managed:ds", 99_999); got != first[o] {
				t.Fatalf("owner %d balance %d later, %d on the first read", o, got, first[o])
			}
			if rec, _ := get(t, db, string(s.ID)); rec == nil {
				t.Fatalf("owner %d: restored record missing", o)
			}
			rows, err := st.OwnerHourly(ctx, s.Attribution.Owner, t0.Add(-time.Hour), t0.Add(time.Hour))
			must(t, "hourly", err)
			if len(rows) != 1 || rows[0].Counts != (domain.Counts{Completed: 1}) || rows[0].Tokens != (domain.Tokens{Input: 3, Output: 1}) {
				t.Fatalf("owner %d rollup %+v, want one completed request of 3 in and 1 out", o, rows)
			}
		}
	})
}

// A restore into an owner who already has a balance on the channel keeps
// that balance and still writes the records: the restored value is dropped
// without an error. The import runs on an empty target, so nothing reaches
// this today.
// 钉待定行为：RESTORE-EXISTING-BALANCE（先到先得；是否应改为拒绝或覆盖，待负责人定）。
func TestRestoreKeepsABalanceAlreadyGranted(t *testing.T) {
	t.Parallel()
	matrix.Run(t, []store.Migrations{usagedata.Migrations()}, func(t *testing.T, db store.DB) {
		ctx := t.Context()
		ref := acquire(t, db, "restore-late/lease")
		a := attr("o-late", ref)
		a.ChannelID = "managed:ds"
		if got := balance(t, db, "o-late", "managed:ds", 1_000); got != 1_000 {
			t.Fatalf("first read %d", got)
		}
		snap := domain.Snapshot{ID: "late-req", Attribution: a, StartedAt: t0, Status: domain.StatusCompleted,
			Usage: known(3, 1), EndedAt: t0.Add(time.Second)}
		must(t, "restore", app.NewRestore(db, usagedata.Bind).Do(ctx, []domain.Snapshot{snap},
			[]app.RestoredBalance{{Owner: a.Owner, Channel: "managed:ds", Micro: 7}}))
		if got := balance(t, db, "o-late", "managed:ds", 99_999); got != 1_000 {
			t.Fatalf("balance after the restore = %d, want the earlier grant 1000", got)
		}
		if rec, _ := get(t, db, "late-req"); rec == nil {
			t.Fatal("record not restored")
		}
	})
}
