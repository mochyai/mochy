package sql_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/machine/app"
	machinesql "github.com/mochyai/mochy/internal/machine/data/sql"
	"github.com/mochyai/mochy/internal/machine/domain"
	"github.com/mochyai/mochy/internal/machine/machinetest"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/query"
	"github.com/mochyai/mochy/internal/store/storetest/matrix"
)

func TestMigrationParity(t *testing.T) {
	matrix.CheckMigrationParity(t, []store.Migrations{machinesql.Migrations()})
}

func TestRepository(t *testing.T) {
	matrix.Run(t, []store.Migrations{machinesql.Migrations()}, func(t *testing.T, db store.DB) {
		st := machinesql.New(db)
		machinetest.Run(t, machinetest.Subject{Reader: st, Wakeups: st, Tx: db, Bind: st.Bind, Holds: db.Process(), Expire: func(ref kernel.LeaseRef) error {
			return db.InTx(t.Context(), func(_ context.Context, tx store.Tx) error {
				ghost := "dead-" + ref.Key
				if _, err := query.Of(tx).Exec("INSERT INTO store_processes (holder, expires_at) VALUES (?, ?)", ghost, time.Now().Add(-time.Hour)); err != nil {
					return err
				}
				_, err := query.Of(tx).Exec("UPDATE store_leases SET holder = ? WHERE key = ?", ghost, ref.Key)
				return err
			})
		}})
		t.Run("Snapshot", func(t *testing.T) { testSnapshot(t, st, db) })
		// The calls PurgeCalls removed in the contract leave no body rows; one
		// it kept still has its row, so a renamed fixture cannot pass vacuously.
		for _, id := range []string{"c-old-1", "c-old-2"} {
			for _, table := range []string{"machine_bodies", "machine_bodies_heads"} {
				if n := countRows(t, db, "SELECT count(*) FROM "+table+" WHERE key = ?", id); n != 0 {
					t.Fatalf("purged %s left %d rows in %s", id, n, table)
				}
			}
		}
		if n := countRows(t, db, "SELECT count(*) FROM machine_bodies WHERE key = ?", "c-recent"); n != 1 {
			t.Fatalf("kept call has %d body rows", n)
		}
		if n := countRows(t, db, "SELECT count(*) FROM machine_holders WHERE machine_id = ? AND state = ?", "m-1", int64(domain.StateOffline)); n != 1 {
			t.Fatalf("%d legacy holder rows", n)
		}
	})
}

func do(t *testing.T, db store.DB, st *machinesql.Store, fn func(app.Tx) error) error {
	t.Helper()
	return db.InTx(context.Background(), func(_ context.Context, tx store.Tx) error {
		bound := st.Bind(tx)
		if err := fn(bound); err != nil {
			return err
		}
		return bound.Err()
	})
}

func must(t *testing.T, what string, err error) {
	t.Helper()
	if err != nil {
		t.Fatalf("%s: %v", what, err)
	}
}

func wantErr(t *testing.T, what string, err, want error) {
	t.Helper()
	if !errors.Is(err, want) {
		t.Fatalf("%s: err = %v, want %v", what, err, want)
	}
}

// A connect commits the machine row and its holder key together; the
// reads of one Snapshot see neither half of one that commits between them,
// as a connect landing in the middle of a listing does.
func testSnapshot(t *testing.T, st *machinesql.Store, db store.DB) {
	ctx := context.Background()
	m := machinetest.PairedMachine("m-snap", "owner-snap", "fp-snap")
	must(t, "create", do(t, db, st, func(tx app.Tx) error { return tx.CreateMachine(m) }))
	key := domain.LeaseKey(m.ID())
	_, done := db.Process().Hold(ctx, key)
	defer done()
	connect := func() error {
		return do(t, db, st, func(tx app.Tx) error {
			cur, ver, err := tx.GetMachine(ctx, m.ID())
			if err != nil {
				return err
			}
			if _, err := cur.Rename("connected"); err != nil {
				return err
			}
			if err := tx.SaveMachine(cur, ver); err != nil {
				return err
			}
			_, err = tx.AcquireLease(key)
			return err
		})
	}
	must(t, "snapshot", st.Snapshot(ctx, func(r app.Reader) error {
		ms, err := r.ListMachines(ctx, "owner-snap")
		if err != nil || len(ms) != 1 || ms[0].Name() != "laptop" {
			t.Fatalf("listed %v %v, want laptop", ms, err)
		}
		must(t, "connect meanwhile", connect())
		if h, err := r.Holding(ctx, m.ID()); err != nil || h != (domain.Holding{}) {
			t.Fatalf("holding in the snapshot = %+v %v, want the key as before the connect", h, err)
		}
		if got, _, err := r.GetMachine(ctx, m.ID()); err != nil || got.Name() != "laptop" {
			t.Fatalf("machine in the snapshot = %v %v, want laptop", got, err)
		}
		return nil
	}))
	got, _, err := st.GetMachine(ctx, m.ID())
	must(t, "get after", err)
	h, err := st.Holding(ctx, m.ID())
	must(t, "holding after", err)
	if got.Name() != "connected" || !h.Connected() {
		t.Fatalf("after the snapshot: %q %+v, want connected and held", got.Name(), h)
	}
	// Inside a Tx, Snapshot reads the Tx's own writes.
	must(t, "in a tx", do(t, db, st, func(tx app.Tx) error {
		cur, ver, err := tx.GetMachine(ctx, m.ID())
		if err != nil {
			return err
		}
		if _, err := cur.Rename("in-tx"); err != nil {
			return err
		}
		if err := tx.SaveMachine(cur, ver); err != nil {
			return err
		}
		return tx.Snapshot(ctx, func(r app.Reader) error {
			if got, _, err := r.GetMachine(ctx, m.ID()); err != nil || got.Name() != "in-tx" {
				t.Fatalf("Tx snapshot = %v %v, want its own write", got, err)
			}
			return nil
		})
	}))
}
