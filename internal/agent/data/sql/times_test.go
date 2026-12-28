package sql_test

import (
	"context"
	"testing"
	"time"

	agentsql "github.com/mochyai/mochy/internal/agent/data/sql"
	"github.com/mochyai/mochy/internal/agent/domain"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/query"
	"github.com/mochyai/mochy/internal/store/storetest/matrix"
	"github.com/mochyai/mochy/internal/testkit/logicalclock"
)

// A preset row keeps when it was first and last written, as the old agents
// table did (agent_repo Create, Update, Reorder): create stamps both and a
// retried create keeps them, a save or a reorder stamps only the last; a
// row written before the stamps were kept reads as the zero time.
func TestPresetTimes(t *testing.T) {
	matrix.Run(t, []store.Migrations{agentsql.Migrations()}, func(t *testing.T, db store.DB) {
		ctx := context.Background()
		t0 := time.Date(2026, 3, 1, 8, 0, 0, 123456789, time.UTC)
		clock := logicalclock.New(t0)
		s := agentsql.New(db, clock)
		at := func(step int) time.Time { return t0.Add(time.Duration(step) * time.Hour).Truncate(time.Millisecond) }
		get := func(id domain.PresetID) domain.PresetView {
			t.Helper()
			p, err := s.Get(ctx, "alice", id)
			if err != nil {
				t.Fatal(err)
			}
			return p.View()
		}
		want := func(what string, v domain.PresetView, created, updated time.Time) {
			t.Helper()
			if !v.CreatedAt.Equal(created) || !v.UpdatedAt.Equal(updated) {
				t.Fatalf("%s: created %v updated %v, want %v %v", what, v.CreatedAt, v.UpdatedAt, created, updated)
			}
		}
		chat := func(name string) domain.Spec { return domain.Spec{Name: name, Mode: domain.ModeChat} }

		p, _, _ := domain.NewPreset("alice", "p1", chat("A"))
		stored, err := s.Create(ctx, p)
		if err != nil {
			t.Fatal(err)
		}
		want("create returns", stored.View(), at(0), at(0))
		want("create", get("p1"), at(0), at(0))
		clock.AdvanceTo(t0.Add(time.Hour))
		if again, err := s.Create(ctx, p); err != nil {
			t.Fatal(err)
		} else {
			want("create retry", again.View(), at(0), at(0))
		}

		clock.AdvanceTo(t0.Add(2 * time.Hour))
		cur, _ := s.Get(ctx, "alice", "p1")
		saved, err := s.Save(ctx, "alice", "p1", cur.Version(), chat("A2"))
		if err != nil {
			t.Fatal(err)
		}
		want("save returns", saved.View(), at(0), at(2))
		want("save", get("p1"), at(0), at(2))

		q, _, _ := domain.NewPreset("alice", "p2", chat("B"))
		if _, err := s.Create(ctx, q); err != nil {
			t.Fatal(err)
		}
		clock.AdvanceTo(t0.Add(3 * time.Hour))
		if err := s.Reorder(ctx, "alice", []domain.PresetID{"p2", "p1"}); err != nil {
			t.Fatal(err)
		}
		want("reorder", get("p1"), at(0), at(3))
		want("reorder other", get("p2"), at(2), at(3))

		if err := db.InTx(ctx, func(_ context.Context, tx store.Tx) error {
			_, err := query.Of(tx).Exec(`UPDATE agent_presets SET created_at = 0, updated_at = 0 WHERE owner = ? AND id = ?`, "alice", "p2")
			return err
		}); err != nil {
			t.Fatal(err)
		}
		if v := get("p2"); !v.CreatedAt.IsZero() || !v.UpdatedAt.IsZero() {
			t.Fatalf("unstamped row = %v %v", v.CreatedAt, v.UpdatedAt)
		}
	})
}
