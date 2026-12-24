package matrix

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/app"
	"github.com/mochyai/mochy/internal/store/pg"
	"github.com/mochyai/mochy/internal/store/query"
	"github.com/mochyai/mochy/internal/store/storetest"
)

// TestPGContract runs the store contract on PG; the SQLite provider runs
// it in its own package. Each case gets a database of its own, reopened by
// later calls of the same case.
func TestPGContract(t *testing.T) {
	t.Parallel()
	var mu sync.Mutex
	dsns := map[*testing.T]string{}
	migs := []store.Migrations{storetest.Migrations()}
	storetest.Run(t, func(t *testing.T, ttl time.Duration) store.DB {
		mu.Lock()
		dsn, ok := dsns[t]
		mu.Unlock()
		if !ok {
			dsn = Storage(t, store.EnginePG, migs)
			mu.Lock()
			dsns[t] = dsn
			mu.Unlock()
		}
		if ttl != 0 {
			dsn += "&liveness_ttl=" + ttl.String()
		}
		db, err := pg.Open(t.Context(), dsn, migs)
		if err != nil {
			t.Fatalf("pg.Open: %v", err)
		}
		t.Cleanup(func() { _ = db.Close() })
		return db
	})
}

// TestRun: each engine gets a migrated isolated instance, and a second
// Isolate of it is refused.
func TestRun(t *testing.T) {
	t.Parallel()
	var mu sync.Mutex
	ran := map[store.Engine]bool{}
	Run(t, []store.Migrations{storetest.Migrations()}, func(t *testing.T, db store.DB) {
		// Runtime cleanup may still use its store after the fixture returns.
		t.Cleanup(func() {
			err := db.InTx(context.WithoutCancel(t.Context()), func(_ context.Context, tx store.Tx) error {
				_, err := query.Of(tx).Exec("DELETE FROM st_kv WHERE k = ?", "k")
				return err
			})
			if err != nil {
				t.Errorf("store closed before fixture cleanup: %v", err)
			}
		})
		err := db.InTx(t.Context(), func(_ context.Context, tx store.Tx) error {
			_, err := query.Of(tx).Exec("INSERT INTO st_kv (k, v, version) VALUES (?, ?, 1)", "k", "v")
			return err
		})
		if err != nil {
			t.Fatalf("write to the suite's table: %v", err)
		}
		if _, _, err := db.Isolate(t.Context(), "nested"); !errors.Is(err, store.ErrNestedIsolation) {
			t.Fatalf("Isolate of the instance: err = %v, want ErrNestedIsolation", err)
		}
		mu.Lock()
		ran[db.Engine()] = true
		mu.Unlock()
	})
	if !ran[store.EngineSQLite] {
		t.Error("sqlite side did not run")
	}
	if os.Getenv(DSNEnv) != "" && !ran[store.EnginePG] {
		t.Errorf("pg side did not run with %s set", DSNEnv)
	}
}

const oneChildEnv = "MATRIX_ONE_CHILD"

// TestOne verifies the single-engine selector: PG when TEST_DATABASE_DSN is
// set, SQLite when unset, options applied to the opened store, and a hard
// failure (never a fallback to SQLite) when MOCHY_REQUIRE_PG=1 without a DSN.
func TestOne(t *testing.T) {
	migs := []store.Migrations{storetest.Migrations()}
	if os.Getenv(oneChildEnv) == "1" {
		One(t, migs, func(t *testing.T, _ store.DB) {
			t.Log("One fn ran")
		})
		return
	}

	assertIsolated := func(t *testing.T, want store.Engine) {
		t.Helper()
		var (
			runs    int
			wrapped bool
		)
		One(t, migs, func(t *testing.T, db store.DB) {
			runs++
			if db.Engine() != want {
				t.Fatalf("engine = %s, want %s", db.Engine(), want)
			}
			// Runtime cleanup may still use its store after the fixture returns.
			t.Cleanup(func() {
				err := db.InTx(context.WithoutCancel(t.Context()), func(_ context.Context, tx store.Tx) error {
					_, err := query.Of(tx).Exec("DELETE FROM st_kv WHERE k = ?", "k")
					return err
				})
				if err != nil {
					t.Errorf("store closed before fixture cleanup: %v", err)
				}
			})
			err := db.InTx(t.Context(), func(_ context.Context, tx store.Tx) error {
				_, err := query.Of(tx).Exec("INSERT INTO st_kv (k, v, version) VALUES (?, ?, 1)", "k", "v")
				return err
			})
			if err != nil {
				t.Fatalf("write to the suite's table: %v", err)
			}
			if _, _, err := db.Isolate(t.Context(), "nested"); !errors.Is(err, store.ErrNestedIsolation) {
				t.Fatalf("Isolate of the instance: err = %v, want ErrNestedIsolation", err)
			}
		}, Wrap(func(eng app.Engine) app.Engine {
			wrapped = true
			return eng
		}))
		if runs != 1 {
			t.Fatalf("fn ran %d times, want 1", runs)
		}
		if !wrapped {
			t.Fatal("Wrap option was not applied")
		}
	}

	t.Run("selected engine", func(t *testing.T) {
		want := store.EngineSQLite
		if os.Getenv(DSNEnv) != "" {
			want = store.EnginePG
		}
		assertIsolated(t, want)
	})

	t.Run("sqlite without dsn", func(t *testing.T) {
		t.Setenv(DSNEnv, "")
		t.Setenv(RequirePGEnv, "")
		assertIsolated(t, store.EngineSQLite)
	})

	t.Run("require pg without dsn fails", func(t *testing.T) {
		cmd := exec.Command(os.Args[0], "-test.run=^TestOne$", "-test.v")
		cmd.Env = append(withoutEnv(os.Environ(), DSNEnv, RequirePGEnv), oneChildEnv+"=1", RequirePGEnv+"=1")
		out, err := cmd.CombinedOutput()
		if err == nil {
			t.Fatalf("child exited 0, want failure when %s=1 without %s\n%s", RequirePGEnv, DSNEnv, out)
		}
		if want := "TEST_DATABASE_DSN is not set and MOCHY_REQUIRE_PG=1"; !strings.Contains(string(out), want) {
			t.Fatalf("child output lacks %q\n%s", want, out)
		}
		if strings.Contains(string(out), "One fn ran") {
			t.Fatalf("One fell back to running fn without a DSN\n%s", out)
		}
	})
}

func TestOneEngine(t *testing.T) {
	t.Run("sqlite when unset", func(t *testing.T) {
		t.Setenv(DSNEnv, "")
		t.Setenv(RequirePGEnv, "")
		if got := OneEngine(); got != store.EngineSQLite {
			t.Fatalf("OneEngine() = %s, want sqlite", got)
		}
	})
	t.Run("pg when dsn set", func(t *testing.T) {
		t.Setenv(DSNEnv, "postgres://example/db")
		t.Setenv(RequirePGEnv, "")
		if got := OneEngine(); got != store.EnginePG {
			t.Fatalf("OneEngine() = %s, want pg", got)
		}
	})
	t.Run("pg when require pg set without dsn", func(t *testing.T) {
		t.Setenv(DSNEnv, "")
		t.Setenv(RequirePGEnv, "1")
		if got := OneEngine(); got != store.EnginePG {
			t.Fatalf("OneEngine() = %s, want pg", got)
		}
	})
}

const freshOneChildEnv = "MATRIX_FRESH_ONE_CHILD"

func TestFreshOne(t *testing.T) {
	migs := []store.Migrations{storetest.Migrations()}
	if mode := os.Getenv(freshOneChildEnv); mode != "" {
		FreshOne(t, migs, func(t *testing.T, fresh func(*testing.T) store.DB) {
			if mode == "1" {
				_ = fresh(t)
			}
			t.Log("FreshOne fn ran")
		})
		return
	}

	assertFresh := func(t *testing.T, want store.Engine) {
		t.Helper()
		var (
			runs    int
			wrapped bool
		)
		FreshOne(t, migs, func(t *testing.T, fresh func(*testing.T) store.DB) {
			runs++
			first := fresh(t)
			if first.Engine() != want {
				t.Fatalf("first engine = %s, want %s", first.Engine(), want)
			}
			if err := first.InTx(t.Context(), func(_ context.Context, tx store.Tx) error {
				_, err := query.Of(tx).Exec("INSERT INTO st_kv (k, v, version) VALUES (?, ?, 1)", "k", "v")
				return err
			}); err != nil {
				t.Fatalf("write first fresh store: %v", err)
			}
			second := fresh(t)
			if second.Engine() != want {
				t.Fatalf("second engine = %s, want %s", second.Engine(), want)
			}
			var count int
			if err := second.Read(t.Context(), func(_ context.Context, snap store.Snapshot) error {
				return query.Of(snap).QueryRow("SELECT COUNT(*) FROM st_kv WHERE k = ?", "k").Scan(&count)
			}); err != nil {
				t.Fatalf("read second fresh store: %v", err)
			}
			if count != 0 {
				t.Fatalf("second fresh store saw %d rows from first, want 0", count)
			}
		}, Wrap(func(eng app.Engine) app.Engine {
			wrapped = true
			return eng
		}))
		if runs != 1 {
			t.Fatalf("fn ran %d times, want 1", runs)
		}
		if !wrapped {
			t.Fatal("Wrap option was not applied")
		}
	}

	t.Run("selected engine", func(t *testing.T) {
		assertFresh(t, OneEngine())
	})

	t.Run("sqlite without dsn", func(t *testing.T) {
		t.Setenv(DSNEnv, "")
		t.Setenv(RequirePGEnv, "")
		assertFresh(t, store.EngineSQLite)
	})

	for _, tc := range []struct {
		name string
		mode string
	}{
		{"require pg without dsn fails", "1"},
		{"require pg without dsn fails even when callback skips factory", "no-fresh"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cmd := exec.Command(os.Args[0], "-test.run=^TestFreshOne$", "-test.v")
			cmd.Env = append(withoutEnv(os.Environ(), DSNEnv, RequirePGEnv), freshOneChildEnv+"="+tc.mode, RequirePGEnv+"=1")
			out, err := cmd.CombinedOutput()
			if err == nil {
				t.Fatalf("child exited 0, want failure when %s=1 without %s\n%s", RequirePGEnv, DSNEnv, out)
			}
			if want := "TEST_DATABASE_DSN is not set and MOCHY_REQUIRE_PG=1"; !strings.Contains(string(out), want) {
				t.Fatalf("child output lacks %q\n%s", want, out)
			}
			if strings.Contains(string(out), "FreshOne fn ran") {
				t.Fatalf("FreshOne fell back to running fn without a DSN\n%s", out)
			}
		})
	}
}
