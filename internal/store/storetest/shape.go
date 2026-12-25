package storetest

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/domain"
	"github.com/mochyai/mochy/internal/store/query"
)

// CheckLogShape is the LogShape case for an owner's Log table: <table> has
// (key, seq, type, ver, data, at) with (key, seq) unique and <table>_heads
// has (key, head, fence_key) with key unique. Owners call it from their
// repository tests; nothing it writes is committed.
func CheckLogShape(t *testing.T, db store.DB, table string) {
	t.Helper()
	if err := domain.ValidTable(table); err != nil {
		t.Fatal(err)
	}
	heads := table + "_heads"
	err := db.InTx(testCtx(t), func(_ context.Context, tx store.Tx) error {
		for _, q := range []string{
			"SELECT key, seq, type, ver, data, at FROM " + table + " LIMIT 0",
			"SELECT key, head, fence_key FROM " + heads + " LIMIT 0",
		} {
			rows, err := query.Of(tx).Query(q)
			if err != nil {
				return fmt.Errorf("columns: %w", err)
			}
			if err := rows.Close(); err != nil {
				return err
			}
		}
		key := uniq("shape")
		ins := "INSERT INTO " + table + " (key, seq, type, ver, data, at) VALUES (?, 1, 't', 1, NULL, ?)"
		if _, err := query.Of(tx).Exec(ins, key, time.Now()); err != nil {
			return fmt.Errorf("insert: %w", err)
		}
		if _, err := query.Of(tx).Exec(ins, key, time.Now()); err == nil {
			return fmt.Errorf("%s: (key, seq) is not unique", table)
		}
		return errShapeDone
	})
	if !errors.Is(err, errShapeDone) {
		t.Fatalf("%s: %v", table, err)
	}
	err = db.InTx(testCtx(t), func(_ context.Context, tx store.Tx) error {
		ins := "INSERT INTO " + heads + " (key, head, fence_key) VALUES (?, 0, '')"
		key := uniq("shape")
		if _, err := query.Of(tx).Exec(ins, key); err != nil {
			return fmt.Errorf("insert: %w", err)
		}
		if _, err := query.Of(tx).Exec(ins, key); err == nil {
			return fmt.Errorf("%s: key is not unique", heads)
		}
		return errShapeDone
	})
	if !errors.Is(err, errShapeDone) {
		t.Fatalf("%s: %v", heads, err)
	}
}

// errShapeDone rolls back the probe writes of CheckLogShape.
var errShapeDone = errors.New("storetest: shape probe done")

// CheckMigrationParity checks that each component's PG and SQLite
// migration directories parse, hold the same version set, and—when the matrix
// schema parity runner is linked—produce equivalent applied table, column,
// primary key, index, and foreign key schemas on SQLite and PostgreSQL.
func CheckMigrationParity(t *testing.T, migs []store.Migrations) {
	t.Helper()
	ok := true
	for _, m := range migs {
		versions := map[store.Engine][]int{}
		for _, e := range []store.Engine{store.EnginePG, store.EngineSQLite} {
			fsys := m.FS(e)
			if fsys == nil {
				t.Errorf("%s: no %s migrations", m.Component, e)
				ok = false
				continue
			}
			ms, err := domain.ParseMigrations(e, fsys)
			if err != nil {
				t.Errorf("%s/%s: %v", m.Component, e, err)
				ok = false
				continue
			}
			for _, x := range ms {
				versions[e] = append(versions[e], x.Version)
			}
		}
		if pg, sq := versions[store.EnginePG], versions[store.EngineSQLite]; !slices.Equal(pg, sq) {
			t.Errorf("%s: pg versions %v, sqlite versions %v", m.Component, pg, sq)
			ok = false
		}
	}
	if ok && len(migs) > 0 {
		runSchemaParity(t, migs)
	}
}
