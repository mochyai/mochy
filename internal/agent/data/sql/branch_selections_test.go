package sql_test

import (
	"context"
	"errors"
	"reflect"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/agent/app"
	agentsql "github.com/mochyai/mochy/internal/agent/data/sql"
	"github.com/mochyai/mochy/internal/agent/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/kernel/wallclock"
	modeldomain "github.com/mochyai/mochy/internal/model/domain"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/storetest"
	"github.com/mochyai/mochy/internal/store/storetest/matrix"
)

func TestBranchSelectionsCRUDDeleteAndHint(t *testing.T) {
	matrix.Run(t, []store.Migrations{agentsql.Migrations()}, func(t *testing.T, db store.DB) {
		ctx := context.Background()
		hints := storetest.Subscribe(t, ctx, db, kernel.PrefTopic)
		st := agentsql.New(db, wallclock.Clock{})
		const o1 kernel.OwnerID = "alice"
		const o2 kernel.OwnerID = "bob"
		const b1 kernel.BranchID = "br-1"
		const b2 kernel.BranchID = "br-2"

		// Missing row returns nil.
		var got *app.BranchSelection
		if err := db.InTx(ctx, func(_ context.Context, tx store.Tx) error {
			var err error
			got, err = st.Bind(tx).BranchSelections.Get(o1, b1)
			return err
		}); err != nil || got != nil {
			t.Fatalf("Get(missing) = %+v, %v; want nil, nil", got, err)
		}

		tools := []string{"image"}
		skills := []string{"sk1"}
		img := "mdl_img"
		thinking := kernel.ThinkingHigh
		t1 := time.Date(2026, 12, 10, 12, 0, 0, 123456000, time.UTC)
		want := app.BranchSelection{
			Owner:  o1,
			Branch: b1,
			Selection: app.RunSelection{
				PresetID:    "p1",
				Model:       "mdl_main",
				Thinking:    &thinking,
				Tools:       &tools,
				Skills:      &skills,
				ImageModel:  &img,
				ImageParams: &modeldomain.ImageParams{AspectRatio: "3:4", Resolution: "2K"},
			},
			Version:   1,
			UpdatedAt: t1,
		}
		if err := db.InTx(ctx, func(_ context.Context, tx store.Tx) error {
			return st.Bind(tx).BranchSelections.Save(want, 0)
		}); err != nil {
			t.Fatalf("Save v0: %v", err)
		}

		// Verify round-trip and PrefHint emission.
		if err := db.InTx(ctx, func(_ context.Context, tx store.Tx) error {
			var err error
			got, err = st.Bind(tx).BranchSelections.Get(o1, b1)
			return err
		}); err != nil {
			t.Fatal(err)
		}
		if got == nil || !reflect.DeepEqual(*got, want) {
			t.Fatalf("Get = %+v, want %+v", got, want)
		}
		waitBranchHint(t, hints, o1, "agent.branch_selection:"+string(b1))

		// Duplicate insert (expectedVersion 0) conflicts and emits no hint.
		if err := db.InTx(ctx, func(_ context.Context, tx store.Tx) error {
			return st.Bind(tx).BranchSelections.Save(want, 0)
		}); !errors.Is(err, domain.ErrConflict) {
			t.Fatalf("duplicate v0: err = %v, want ErrConflict", err)
		}

		// Update with wrong version conflicts; update with version 1 succeeds.
		want2 := want
		want2.Version = 2
		want2.Selection.Chat = true
		want2.UpdatedAt = t1.Add(time.Minute)
		if err := db.InTx(ctx, func(_ context.Context, tx store.Tx) error {
			return st.Bind(tx).BranchSelections.Save(want2, 99)
		}); !errors.Is(err, domain.ErrConflict) {
			t.Fatalf("wrong version: err = %v, want ErrConflict", err)
		}
		if err := db.InTx(ctx, func(_ context.Context, tx store.Tx) error {
			return st.Bind(tx).BranchSelections.Save(want2, 1)
		}); err != nil {
			t.Fatalf("Save v1: %v", err)
		}
		waitBranchHint(t, hints, o1, "agent.branch_selection:"+string(b1))

		// Insert another owner/branch to verify owner-scoped vs global delete.
		other := app.BranchSelection{
			Owner: o2, Branch: b2, Selection: app.RunSelection{PresetID: "p2"}, Version: 1, UpdatedAt: t1,
		}
		if err := db.InTx(ctx, func(_ context.Context, tx store.Tx) error {
			return st.Bind(tx).BranchSelections.Save(other, 0)
		}); err != nil {
			t.Fatal(err)
		}

		// Owner-scoped delete removes (o1, b1) without touching (o2, b2).
		if err := db.InTx(ctx, func(_ context.Context, tx store.Tx) error {
			return st.Bind(tx).BranchSelections.DeleteBranches(o1, []kernel.BranchID{b1, b2})
		}); err != nil {
			t.Fatal(err)
		}
		if err := db.InTx(ctx, func(_ context.Context, tx store.Tx) error {
			g1, err := st.Bind(tx).BranchSelections.Get(o1, b1)
			if err != nil {
				return err
			}
			if g1 != nil {
				t.Fatalf("(o1, b1) still exists after delete")
			}
			g2, err := st.Bind(tx).BranchSelections.Get(o2, b2)
			if err != nil {
				return err
			}
			if g2 == nil {
				t.Fatalf("(o2, b2) was wrongly deleted by o1 delete")
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
	})
}

// Concurrent CAS writes on the same (owner, branch) must allow exactly one
// winner per version on both SQLite and PostgreSQL.
func TestBranchSelectionCASRace(t *testing.T) {
	matrix.Run(t, []store.Migrations{agentsql.Migrations()}, func(t *testing.T, db store.DB) {
		ctx := context.Background()
		st := agentsql.New(db, wallclock.Clock{})
		const owner kernel.OwnerID = "alice"
		const branch kernel.BranchID = "br-race"
		const n = 12
		t0 := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)

		raceVersion := func(expected int64) {
			t.Helper()
			start := make(chan struct{})
			var wins atomic.Int32
			var conflicts atomic.Int32
			var wg sync.WaitGroup
			errs := make([]error, n)
			for i := range n {
				wg.Add(1)
				go func() {
					defer wg.Done()
					<-start
					s := app.BranchSelection{
						Owner:     owner,
						Branch:    branch,
						Selection: app.RunSelection{PresetID: "p1", Model: "m1"},
						Version:   expected + 1,
						UpdatedAt: t0.Add(time.Duration(i) * time.Millisecond),
					}
					err := db.InTx(ctx, func(_ context.Context, tx store.Tx) error {
						return st.Bind(tx).BranchSelections.Save(s, expected)
					})
					if err == nil {
						wins.Add(1)
					} else if errors.Is(err, domain.ErrConflict) {
						conflicts.Add(1)
					} else {
						errs[i] = err
					}
				}()
			}
			close(start)
			wg.Wait()
			for i, err := range errs {
				if err != nil {
					t.Fatalf("expected=%d worker %d unexpected err: %v", expected, i, err)
				}
			}
			if wins.Load() != 1 || conflicts.Load() != n-1 {
				t.Fatalf("expected=%d: wins=%d conflicts=%d, want 1 and %d", expected, wins.Load(), conflicts.Load(), n-1)
			}
		}

		raceVersion(0)
		raceVersion(1)
		raceVersion(2)

		var got *app.BranchSelection
		if err := db.InTx(ctx, func(_ context.Context, tx store.Tx) error {
			var err error
			got, err = st.Bind(tx).BranchSelections.Get(owner, branch)
			return err
		}); err != nil {
			t.Fatal(err)
		}
		if got == nil || got.Version != 3 {
			t.Fatalf("final row = %+v, want version 3", got)
		}
	})
}

func waitBranchHint(t *testing.T, ch <-chan store.Hint, wantOwner kernel.OwnerID, wantTopic string) {
	t.Helper()
	timer := time.NewTimer(5 * time.Second)
	defer timer.Stop()
	for {
		select {
		case h, ok := <-ch:
			if !ok {
				t.Fatal("hint channel closed before branch selection hint arrived")
			}
			if h.Topic != kernel.PrefTopic {
				continue
			}
			ph, err := kernel.DecodePrefHint(h.Payload)
			if err != nil {
				t.Fatalf("decode PrefHint: %v", err)
			}
			if ph.Owner == wantOwner && ph.Topic == wantTopic {
				return
			}
		case <-timer.C:
			t.Fatalf("no %s hint for owner %q arrived", wantTopic, wantOwner)
		}
	}
}
