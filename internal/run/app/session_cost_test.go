package app_test

import (
	"testing"
	"time"

	activitydata "github.com/mochyai/mochy/internal/activity/data"
	runapp "github.com/mochyai/mochy/internal/run/app"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/storetest"
	"github.com/mochyai/mochy/internal/store/storetest/matrix"
)

func TestSessionReadCostIsBoundedByPage(t *testing.T) {
	t.Parallel()
	var m storetest.Meter
	matrix.Run(t, migrations, func(t *testing.T, db store.DB) {
		d := newDepsTTL(t, db, time.Minute)
		w := answered(t, d, "selected")
		reads := sessionReads(d)
		n := 1
		measure := func(label string, fn func() error) storetest.MeterCounts {
			t.Helper()
			before := m.Counts()
			if err := fn(); err != nil {
				t.Fatal(err)
			}
			c := m.Counts().Sub(before)
			t.Logf("%s: %+v", label, c)
			return c
		}
		watched := m.Watch(ctx)
		read := func() error {
			_, err := reads.Read(watched, owner, runapp.ReadSessionOptions{Session: w.Branch})
			return err
		}
		first := measure("selected", read)
		for _, id := range []string{"two", "three", "four", "five"} {
			answered(t, d, id)
		}
		after := measure("selected with four unrelated runs", read)
		if after != first || after.Txs != 1 {
			t.Fatalf("unrelated runs changed read cost: %+v -> %+v", first, after)
		}
		measure("sidebar snapshot", func() error { _, err := activitydata.New(db).All(watched, owner); return err })
		history := measure("history, one entry", func() error {
			_, err := reads.List(watched, owner, runapp.ListSessionOptions{Mode: "history", Limit: &n})
			return err
		})
		if history.Txs != 1 {
			t.Fatal(history)
		}
	}, matrix.Wrap(m.Wrap))
}
