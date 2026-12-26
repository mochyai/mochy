package matrix

import (
	"context"
	"os"
	"sync"
	"testing"

	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/pg"
	"github.com/mochyai/mochy/internal/store/sqlite"
	"github.com/mochyai/mochy/internal/store/storetest"
)

var (
	baseTablesOnce sync.Once
	baseTables     map[string]bool
	baseTablesErr  error
)

func baselineStoreTables(t *testing.T) map[string]bool {
	t.Helper()
	baseTablesOnce.Do(func() {
		dir, err := os.MkdirTemp("", "mochy-parity-base-*")
		if err != nil {
			baseTablesErr = err
			return
		}
		defer os.RemoveAll(dir)
		db, err := sqlite.Open(context.Background(), "sqlite:"+dir, nil)
		if err != nil {
			baseTablesErr = err
			return
		}
		defer db.Close()
		s, err := storetest.IntrospectSchema(context.Background(), db, nil)
		if err != nil {
			baseTablesErr = err
			return
		}
		baseTables = make(map[string]bool, len(s.Tables))
		for name := range s.Tables {
			baseTables[name] = true
		}
	})
	if baseTablesErr != nil {
		t.Fatalf("baseline store tables: %v", baseTablesErr)
	}
	return baseTables
}

// CheckMigrationParity checks static PG/SQLite migration version parity and
// applies migs to a fresh SQLite database and (when TEST_DATABASE_DSN is set)
// a fresh PostgreSQL database, then compares their applied tables, columns,
// primary keys, indexes, and foreign keys.
func CheckMigrationParity(t *testing.T, migs []store.Migrations) {
	t.Helper()
	storetest.CheckMigrationParity(t, migs)
	if t.Failed() || len(migs) == 0 {
		return
	}
	ctx := t.Context()
	skip := baselineStoreTables(t)

	sqDB, err := sqlite.Open(ctx, "sqlite:"+t.TempDir(), migs)
	if err != nil {
		t.Fatalf("sqlite apply migrations: %v", err)
	}
	defer sqDB.Close()

	sqSchema, err := storetest.IntrospectSchema(ctx, sqDB, skip)
	if err != nil {
		t.Fatalf("introspect sqlite schema: %v", err)
	}

	if os.Getenv(DSNEnv) == "" {
		if os.Getenv(RequirePGEnv) == "1" {
			t.Fatalf("%s is not set and %s=1", DSNEnv, RequirePGEnv)
		}
		return
	}

	dsn := PGDatabase(t)
	pgDB, err := pg.Open(ctx, dsn, migs)
	if err != nil {
		t.Fatalf("pg apply migrations: %v", err)
	}
	defer pgDB.Close()

	pgSchema, err := storetest.IntrospectSchema(ctx, pgDB, skip)
	if err != nil {
		t.Fatalf("introspect pg schema: %v", err)
	}

	if diffs := storetest.CompareAppliedSchemas(pgSchema, sqSchema); len(diffs) > 0 {
		for _, d := range diffs {
			t.Errorf("migration schema parity: %s", d)
		}
	}
}
