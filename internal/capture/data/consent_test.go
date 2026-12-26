package data_test

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"reflect"
	"sync"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/capture/app"
	capturedata "github.com/mochyai/mochy/internal/capture/data"
	"github.com/mochyai/mochy/internal/capture/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/storetest/matrix"
	"github.com/mochyai/mochy/internal/testkit/logicalclock"
)

func TestMigrationParity(t *testing.T) {
	matrix.CheckMigrationParity(t, []store.Migrations{capturedata.Migrations()})
}

func TestConsent(t *testing.T) {
	matrix.Run(t, []store.Migrations{capturedata.Migrations()}, func(t *testing.T, db store.DB) {
		for _, c := range []struct {
			name string
			fn   func(*testing.T, store.DB)
		}{
			{"MissingIsOptedOut", testMissingIsOptedOut},
			{"PeriodsRoundTrip", testPeriodsRoundTrip},
			{"VersionCAS", testVersionCAS},
			{"ConcurrentSetsConverge", testConcurrentSetsConverge},
			{"FailedInsertPublishesNothing", testFailedInsertPublishesNothing},
			{"UnchangedSetWritesNothing", testUnchangedSetWritesNothing},
			{"PrefHintsYieldCaptureOwners", testPrefHintsYieldCaptureOwners},
		} {
			t.Run(c.name, func(t *testing.T) { c.fn(t, db) })
		}
	})
}

func uniq() string {
	var b [6]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

func newOwner() kernel.OwnerID { return kernel.OwnerID("o-" + uniq()) }

func must(t *testing.T, what string, err error) {
	t.Helper()
	if err != nil {
		t.Fatalf("%s: %v", what, err)
	}
}

// stepClock's Now moves one second per call: t0+1s, t0+2s, ...
type stepClock struct{ *logicalclock.Clock }

func (c stepClock) Now() time.Time {
	c.AdvanceTo(c.Clock.Now().Add(time.Second))
	return c.Clock.Now()
}

var t0 = time.Date(2026, 10, 30, 9, 0, 0, 123456000, time.UTC)

func newConsent(db store.DB) (*app.Consent, *capturedata.Consent) {
	repo := capturedata.NewConsent(db)
	return app.NewConsent(repo, stepClock{logicalclock.New(t0)}), repo
}

func set(t *testing.T, c *app.Consent, o kernel.OwnerID, on bool) {
	t.Helper()
	if _, err := c.Set(context.Background(), kernel.Principal{Owner: o}, on); err != nil {
		t.Fatalf("set %s %v: %v", o, on, err)
	}
}

func testMissingIsOptedOut(t *testing.T, db store.DB) {
	_, repo := newConsent(db)
	o := newOwner()
	l, v, err := repo.Get(context.Background(), o)
	must(t, "get", err)
	if on, _ := l.On(); v != 0 || on || l.Owner() != o || len(l.Snapshot().Periods) != 0 {
		t.Fatalf("missing ledger: %+v v%d; want opted out at v0", l.Snapshot(), v)
	}
}

// Old TestPreferencesPatchLogsConsentPeriods: an unchanged switch adds no
// period; off then on gives two ordered periods; owners do not share them.
func testPeriodsRoundTrip(t *testing.T, db store.DB) {
	c, repo := newConsent(db)
	alice, bob := newOwner(), newOwner()
	for _, on := range []bool{true, true, false, true} {
		set(t, c, alice, on)
	}
	l, v, err := repo.Get(context.Background(), alice)
	must(t, "get", err)
	end := t0.Add(3 * time.Second)
	want := []domain.ConsentPeriod{{From: t0.Add(time.Second), To: &end}, {From: t0.Add(4 * time.Second)}}
	if got := l.Snapshot().Periods; v != 3 || !reflect.DeepEqual(got, want) {
		t.Fatalf("periods %+v v%d; want %+v v3", got, v, want)
	}
	if !l.ConsentedAt(want[0].From) || l.ConsentedAt(end) || !l.ConsentedAt(end.Add(time.Hour)) {
		t.Fatalf("coverage mismatch: %+v", l.Snapshot())
	}
	if b, v, err := repo.Get(context.Background(), bob); err != nil || v != 0 || len(b.Snapshot().Periods) != 0 {
		t.Fatalf("periods leaked to another owner: %+v v%d %v", b.Snapshot(), v, err)
	}
}

func testVersionCAS(t *testing.T, db store.DB) {
	ctx := context.Background()
	_, repo := newConsent(db)
	o := newOwner()
	l := domain.NewConsentLedger(o)
	evs := l.OptIn(t0)
	must(t, "create", repo.Save(ctx, l, 0, evs))
	if err := repo.Save(ctx, l, 0, evs); !errors.Is(err, app.ErrVersionConflict) {
		t.Fatalf("second create: err = %v; want ErrVersionConflict", err)
	}
	evs = l.OptOut(t0.Add(time.Minute))
	if err := repo.Save(ctx, l, 7, evs); !errors.Is(err, app.ErrVersionConflict) {
		t.Fatalf("stale save: err = %v; want ErrVersionConflict", err)
	}
	if got, v, err := repo.Get(ctx, o); err != nil || v != 1 {
		t.Fatalf("after a lost CAS: %+v v%d %v; want v1 unchanged", got.Snapshot(), v, err)
	} else if on, _ := got.On(); !on {
		t.Fatal("a lost CAS closed the period")
	}
}

// Row 53, store half: concurrent sets of one owner never fail and leave
// one open period.
func testConcurrentSetsConverge(t *testing.T, db store.DB) {
	c, repo := newConsent(db)
	o := newOwner()
	var wg sync.WaitGroup
	for range 4 {
		wg.Go(func() {
			if _, err := c.Set(context.Background(), kernel.Principal{Owner: o}, true); err != nil {
				t.Errorf("concurrent set: %v", err)
			}
		})
	}
	wg.Wait()
	l, v, err := repo.Get(context.Background(), o)
	must(t, "get", err)
	if on, _ := l.On(); !on || v != 1 || len(l.Snapshot().Periods) != 1 {
		t.Fatalf("after concurrent opt-ins: %+v v%d; want one open period at v1", l.Snapshot(), v)
	}
}
