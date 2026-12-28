//go:build e2e

package e2e

import (
	"context"
	"testing"

	identitydata "github.com/mochyai/mochy/internal/identity/data"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/pg"
	"github.com/mochyai/mochy/internal/store/query"
	workdata "github.com/mochyai/mochy/internal/work/data"
)

// This file centralizes the legitimate DB-level fault-injection and data-seeding
// fixtures for e2e tests so regular e2e test files do not import store/query.

// corruptChannelKey overwrites a channel's stored key_payload with unreadable
// bytes so the server gives the channel up without an upstream round trip. The
// returned restore function puts the original payload back (and is also
// registered with t.Cleanup).
func corruptChannelKey(t *testing.T, dsn, channelID string) (restore func()) {
	t.Helper()
	db, err := pg.Open(t.Context(), dsn, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := db.Close(); err != nil {
			t.Error(err)
		}
	})
	var original []byte
	if err := db.Read(t.Context(), func(_ context.Context, snap store.Snapshot) error {
		return query.Of(snap).QueryRow(`SELECT key_payload FROM model_channels WHERE id = ?`, channelID).Scan(&original)
	}); err != nil {
		t.Fatal(err)
	}
	setKey := func(ctx context.Context, payload []byte) error {
		return db.InTx(ctx, func(_ context.Context, tx store.Tx) error {
			_, err := query.Of(tx).Exec(`UPDATE model_channels SET key_payload = ? WHERE id = ?`, payload, channelID)
			return err
		})
	}
	t.Cleanup(func() {
		if err := setKey(context.Background(), original); err != nil {
			t.Error(err)
		}
	})
	if err := setKey(t.Context(), []byte("broken")); err != nil {
		t.Fatal(err)
	}
	return func() {
		t.Helper()
		if err := setKey(t.Context(), original); err != nil {
			t.Fatal(err)
		}
	}
}

// deleteIdentitySession simulates an operator deleting a user's session row
// directly in PostgreSQL.
func deleteIdentitySession(t *testing.T, dsn, subject string) {
	t.Helper()
	db, err := pg.Open(t.Context(), dsn, []store.Migrations{identitydata.Migrations()})
	if err != nil {
		t.Fatal(err)
	}
	err = db.InTx(t.Context(), func(_ context.Context, tx store.Tx) error {
		_, err := query.Of(tx).Exec(`DELETE FROM identity_sessions WHERE subject = ?`, subject)
		return err
	})
	if cerr := db.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		t.Fatal(err)
	}
}

// expireMemoryWindow advances the only conversation's pending work
// without changing worker timers or waiting for the hour-long window.
func expireMemoryWindow(t *testing.T, dsn string) {
	t.Helper()
	seedPG(t, dsn, "UPDATE memory_cursors SET due_at = now() WHERE due_at IS NOT NULL")
}

// assertMemoryDrainConverged checks the 5 pre-rollback drain-freeze SQL
// convergence predicates on PostgreSQL (all must equal 0 before stopping N).
func assertMemoryDrainConverged(t *testing.T, dsn string) {
	t.Helper()
	db, err := pg.Open(t.Context(), dsn, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := db.Close(); err != nil {
			t.Error(err)
		}
	}()
	checks := []struct {
		name string
		sql  string
	}{
		{"active_reset_sweeps", `SELECT COUNT(*) FROM memory_reset_sweeps WHERE active = true`},
		{"non_terminal_reset_work", `SELECT COUNT(*) FROM work_items WHERE kind IN ('memory.reset', 'memory.reset_sweep') AND state IN (1, 2, 3)`},
		{"state_active_or_pending_publish", `SELECT COUNT(*) FROM memory_state WHERE active_run_id <> '' OR pending_publish_json NOT IN ('', '{}')`},
		{"garden_active_run", `SELECT COUNT(*) FROM memory_garden_state WHERE active_run_id <> ''`},
		{"pending_memory_entry_uploads", `SELECT COUNT(*) FROM files_objects WHERE use = 'entry' AND state = 'pending' AND (target = '.agents/memories' OR target LIKE '.agents/memories/%' OR '.agents/memories' LIKE target || '/%')`},
	}
	err = db.Read(t.Context(), func(_ context.Context, snap store.Snapshot) error {
		q := query.Of(snap)
		for _, c := range checks {
			var n int64
			if err := q.QueryRow(c.sql).Scan(&n); err != nil {
				return err
			}
			if n != 0 {
				t.Errorf("drain-freeze predicate %s = %d, want 0", c.name, n)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

// seedPG applies the fixture's statements in a single transaction.
func seedPG(t *testing.T, dsn string, stmts ...string) {
	t.Helper()
	db, err := pg.Open(t.Context(), dsn, nil)
	if err != nil {
		t.Fatal(err)
	}
	err = db.InTx(t.Context(), func(_ context.Context, tx store.Tx) error {
		for _, s := range stmts {
			if _, err := query.Of(tx).Exec(s); err != nil {
				return err
			}
		}
		return nil
	})
	if cerr := db.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		t.Fatal(err)
	}
}

// injectSchemaAhead appends one synthetic future migration version for
// component into store_migrations and returns the previous top known version.
func injectSchemaAhead(t *testing.T, dsn, component string) int {
	t.Helper()
	db, err := pg.Open(t.Context(), dsn, []store.Migrations{workdata.Migrations()})
	if err != nil {
		t.Fatal(err)
	}
	var top int
	err = db.Read(t.Context(), func(_ context.Context, snap store.Snapshot) error {
		return query.Of(snap).QueryRow(`SELECT max(version) FROM store_migrations WHERE engine = 'pg' AND component = ?`, component).Scan(&top)
	})
	if err == nil {
		err = db.InTx(t.Context(), func(_ context.Context, tx store.Tx) error {
			_, err := query.Of(tx).Exec(`INSERT INTO store_migrations (engine, component, version, name, checksum) VALUES ('pg', ?, ?, 'newer', 'x')`, component, top+1)
			return err
		})
	}
	if cerr := db.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		t.Fatal(err)
	}
	return top
}
