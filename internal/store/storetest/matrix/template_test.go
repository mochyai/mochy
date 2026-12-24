package matrix

import (
	"context"
	stdsql "database/sql"
	"errors"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/pg"
	"github.com/mochyai/mochy/internal/store/query"
	"github.com/mochyai/mochy/internal/store/sqlite"
	"github.com/mochyai/mochy/internal/store/storetest"
)

func TestMain(m *testing.M) { os.Exit(Main(m)) }

// TestTemplateCopy: a copy of a template opens as a never-opened instance
// migrated by the same set would: the same ledger in the parent and the
// isolated instance, no liveness row but the opener's own, and no data of
// another copy. The template is built once per set, and remove deletes it.
func TestTemplateCopy(t *testing.T) {
	t.Parallel()
	migs := []store.Migrations{storetest.Migrations()}
	for _, e := range []struct {
		engine store.Engine
		open   openFunc
	}{{store.EngineSQLite, sqlite.Open}, {store.EnginePG, pg.Open}} {
		t.Run(string(e.engine), func(t *testing.T) {
			t.Parallel()
			var admin string
			fresh := "sqlite:" + t.TempDir()
			if e.engine == store.EnginePG {
				admin = AdminDSN(t)
				fresh = PGDatabase(t)
			}
			set := &templateSet{byKey: map[templateKey]*template{}}
			tp, err := set.templateOf(e.engine, admin, migs)
			if err != nil {
				t.Fatalf("template: %v", errors.Join(err, set.remove()))
			}
			// As in Main, drop the copies before closing their template's admin pool.
			t.Cleanup(func() {
				if err := set.remove(); err != nil {
					t.Errorf("remove: %v", err)
				}
				if gone, err := templateGone(context.Background(), tp); err != nil || !gone {
					t.Errorf("template %s after remove: gone=%v, err=%v", tp.ref, gone, err)
				}
				if e.engine == store.EnginePG && tp.admin.pool.Stats().OpenConnections != 0 {
					t.Error("template removal left admin connections open")
				}
			})
			if again, err := set.templateOf(e.engine, admin, migs); err != nil || again != tp {
				t.Fatalf("second templateOf: %p, %v; want the first, %p", again, err, tp)
			}
			want := openPair(t, fresh, e.open, migs)
			first := openPair(t, tp.copyTo(t), e.open, migs)
			for _, side := range []struct {
				name      string
				got, want store.DB
			}{{"parent", first.parent, want.parent}, {"isolated", first.iso, want.iso}} {
				gotLedger, gotHolders := state(t, side.got)
				wantLedger, _ := state(t, side.want)
				if !slices.Equal(gotLedger, wantLedger) {
					t.Errorf("%s ledger %v, want %v", side.name, gotLedger, wantLedger)
				}
				if own := side.got.Process().Holder(); !slices.Equal(gotHolders, []string{own}) {
					t.Errorf("%s liveness rows %v, want only its own %q", side.name, gotHolders, own)
				}
			}
			put(t, first.iso, "k")
			second := openPair(t, tp.copyTo(t), e.open, migs)
			if n := kvRows(t, second.iso); n != 0 {
				t.Errorf("second copy holds %d rows of the first", n)
			}
		})
	}
}

type pair struct{ parent, iso store.DB }

// openPair opens dsn and the isolated instance Run gives fn, both closed
// when t ends.
func openPair(t *testing.T, dsn string, open openFunc, migs []store.Migrations) pair {
	t.Helper()
	parent := openFresh(t, dsn, open, migs)
	iso, cleanup, err := parent.Isolate(t.Context(), isolationID)
	if err != nil {
		t.Fatalf("isolate: %v", err)
	}
	t.Cleanup(cleanup)
	return pair{parent, iso}
}

// state reads db's migration ledger and every liveness row, dead or not.
func state(t *testing.T, db store.DB) (ledger, holders []string) {
	t.Helper()
	err := db.Read(t.Context(), func(_ context.Context, s store.Snapshot) (err error) {
		q := query.Of(s)
		ledger, err = rows(q, 3, `SELECT component, version, checksum FROM store_migrations ORDER BY component, version`)
		if err != nil {
			return err
		}
		holders, err = rows(q, 1, `SELECT holder FROM store_processes`)
		return err
	})
	if err != nil {
		t.Fatalf("read state: %v", err)
	}
	return ledger, holders
}

// rows returns each row of sql, its cols columns joined by "/".
func rows(q query.Q, cols int, sql string) ([]string, error) {
	rs, err := q.Query(sql)
	if err != nil {
		return nil, err
	}
	defer rs.Close()
	var out []string
	for rs.Next() {
		vals, dest := make([]string, cols), make([]any, cols)
		for i := range vals {
			dest[i] = &vals[i]
		}
		if err := rs.Scan(dest...); err != nil {
			return nil, err
		}
		out = append(out, strings.Join(vals, "/"))
	}
	return out, rs.Err()
}

func put(t *testing.T, db store.DB, k string) {
	t.Helper()
	err := db.InTx(t.Context(), func(_ context.Context, tx store.Tx) error {
		_, err := query.Of(tx).Exec("INSERT INTO st_kv (k, v, version) VALUES (?, ?, 1)", k, "v")
		return err
	})
	if err != nil {
		t.Fatalf("put %s: %v", k, err)
	}
}

func kvRows(t *testing.T, db store.DB) int {
	t.Helper()
	var n int
	err := db.Read(t.Context(), func(_ context.Context, s store.Snapshot) error {
		return query.Of(s).QueryRow("SELECT count(*) FROM st_kv").Scan(&n)
	})
	if err != nil {
		t.Fatalf("count st_kv: %v", err)
	}
	return n
}

// templateGone reports whether tp's directory or database no longer exists.
func templateGone(ctx context.Context, tp *template) (bool, error) {
	if tp.e == store.EngineSQLite {
		_, err := os.Stat(tp.ref)
		return os.IsNotExist(err), nil
	}
	db, err := stdsql.Open("pgx", tp.admin.dsn)
	if err != nil {
		return false, err
	}
	defer db.Close()
	var n int
	err = db.QueryRowContext(ctx, "SELECT count(*) FROM pg_database WHERE datname = $1", tp.ref).Scan(&n)
	return n == 0, err
}
