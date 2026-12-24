package main

import (
	"context"
	stdsql "database/sql"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/host/app"
	hostdata "github.com/mochyai/mochy/internal/host/data"
	"github.com/mochyai/mochy/internal/host/domain"
	"github.com/mochyai/mochy/internal/host/wire"
	"github.com/mochyai/mochy/internal/identity/local"
	"github.com/mochyai/mochy/internal/kernel/wallclock"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/hintbus"
	"github.com/mochyai/mochy/internal/store/query"
	"github.com/mochyai/mochy/internal/store/storetest/matrix"
	"github.com/mochyai/mochy/internal/testkit"
)

// idleEnv sets the idle window of TestIdleQueries (a Go duration, default
// 3s); the measurement of record uses 60s.
const idleEnv = "MOCHY_IDLE_WINDOW"

// wakeGrace is how long before the window an attempt's ready Hint may
// still reach the claim loop: the store's Hint bus delivers far under a
// second (hintbus.Bus).
const wakeGrace = time.Second

// counting counts the transactions and reads the composed stack opens on
// the store. The store's own liveness renewal runs beneath it and is not
// counted.
type counting struct {
	store.DB
	tx, reads atomic.Int64
}

func (c *counting) InTx(ctx context.Context, fn func(context.Context, store.Tx) error, opts ...store.TxOption) error {
	c.tx.Add(1)
	return c.DB.InTx(ctx, fn, opts...)
}

func (c *counting) Read(ctx context.Context, fn func(context.Context, store.Snapshot) error) error {
	c.reads.Add(1)
	return c.DB.Read(ctx, fn)
}

// TestIdleQueries: a booted server with nothing sent opens no transaction
// and no read: nothing polls (D-r2-8), only the store renews its liveness
// row. On PG it also logs the database's commits per second over the
// window, the renewal included.
func TestIdleQueries(t *testing.T) {
	t.Parallel()
	window := 3 * time.Second
	if v := os.Getenv(idleEnv); v != "" {
		var err error
		if window, err = time.ParseDuration(v); err != nil {
			t.Fatalf("%s: %v", idleEnv, err)
		}
	}
	t.Run("sqlite", func(t *testing.T) {
		t.Parallel()
		idle(t, "sqlite:"+filepath.Join(t.TempDir(), "db"), window)
	})
	t.Run("pg", func(t *testing.T) {
		t.Parallel()
		idle(t, matrix.PGDatabase(t), window)
	})
}

func idle(t *testing.T, dsn string, window time.Duration) {
	dir := t.TempDir()
	sd, err := hostdata.Open(filepath.Join(dir, "state"))
	if err != nil {
		t.Fatal(err)
	}
	cat := catalog(app.IdentityProvider{Provider: local.New()}, nil, nil)
	engine, err := domain.ParseEngine(dsn)
	if err != nil {
		t.Fatal(err)
	}
	var db *counting
	open := cat.Store[engine]
	cat.Store[engine] = func(newBus hintbus.New) func(context.Context, string, []store.Migrations) (store.DB, error) {
		return func(ctx context.Context, dsn string, migs []store.Migrations) (store.DB, error) {
			inner, err := open(newBus)(ctx, dsn, migs)
			if err != nil {
				return nil, err
			}
			db = &counting{DB: inner}
			return db, nil
		}
	}
	clk := wallclock.Clock{}
	boot := app.NewBoot(cat, wire.New(cat, sd, sd, wire.Options{Version: "idle"}), clk)
	drain := app.NewDrain(boot.Process(), clk)
	cfg, err := parseConfig([]string{"--dsn", dsn, "--state-dir", filepath.Join(dir, "state"), "--listen", "127.0.0.1:0"},
		func(string) string { return "" }, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = boot.Run(t.Context(), app.BootInput{Bin: domain.BinaryServer, Cfg: cfg.Raw}); err != nil {
		t.Fatal(err)
	}
	defer func() {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		_, _ = drain.Run(ctx)
	}()
	// Observe startup work finishing before measuring an idle interval.
	var lastTx, lastRead int64 = -1, -1
	testkit.Eventually(t, "startup work and reads settle", 10*time.Second, func() bool {
		var running int
		err := db.DB.Read(t.Context(), func(_ context.Context, snap store.Snapshot) error {
			return query.Of(snap).QueryRow(`SELECT count(*) FROM work_items WHERE state = 2`).Scan(&running)
		})
		if err != nil {
			t.Fatal(err)
		}
		tx, read := db.tx.Load(), db.reads.Load()
		stable := running == 0 && tx == lastTx && read == lastRead
		lastTx, lastRead = tx, read
		return stable
	})
	commits0 := pgCommits(t, dsn)
	tx0, rd0 := db.tx.Load(), db.reads.Load()
	from := time.Now()
	time.Sleep(window)
	until := time.Now()
	tx, rd := db.tx.Load()-tx0, db.reads.Load()-rd0
	if c := pgCommits(t, dsn); c >= 0 {
		t.Logf("pg: %.2f commits/s over %v (renewals and scheduled purges included)", float64(c-commits0)/window.Seconds(), window)
	}
	// The attempts recorded in the window are the work it did; the ones
	// recorded just before it ended inside it, but their ready Hint went out
	// after their record, so the claim loop still answers them with a round
	// in the window.
	nIn := attemptsBetween(t, db, from, until)
	nBefore := attemptsBetween(t, db, from.Add(-wakeGrace), from)
	t.Logf("%s: %d transactions, %d reads, %d scheduled attempts (purges) in the window and %d just before over %v",
		db.Engine(), tx, rd, nIn, nBefore, window)
	// Scheduled work is the only thing an idle process does: work.purge and
	// execution.purge, the old worker's sweep. A round with nothing due is
	// one read; each attempt recorded in the window brings at most three
	// rounds of two reads (its claim, its freed slot, its next run's ready
	// Hint), plus one round for an attempt the window cuts. An attempt
	// recorded just before it brings its ready Hint round, and the freed
	// slot those attempts share brings one more. With none, nothing may
	// happen at all; more reads are a poll.
	allow := 6 * nIn
	if nIn > 0 {
		allow += 2
	}
	if nBefore > 0 {
		allow += nBefore + 1
	}
	if (nIn == 0 && tx != 0) || rd > allow {
		t.Fatalf("idle for %v: %d transactions, %d reads beyond %d attempts in the window and %d just before",
			window, tx, rd, nIn, nBefore)
	}
}

// attemptsBetween counts the work attempts recorded in [from, to): the
// store's scheduled purges, the only work an idle process does.
func attemptsBetween(t *testing.T, db *counting, from, to time.Time) int64 {
	t.Helper()
	var n int64
	err := db.DB.Read(t.Context(), func(_ context.Context, rh store.Snapshot) error {
		q := query.Of(rh)

		return q.QueryRow(`SELECT COUNT(*) FROM work_attempts WHERE at >= ? AND at < ?`, from.UTC(), to.UTC()).Scan(&n)
	})
	if err != nil {
		t.Fatal(err)
	}
	return n
}

// pgCommits is the xact_commit of dsn's database on the PG test server,
// or -1 when dsn is not PG. PG publishes a backend's counters when it goes
// idle, at most once a second, so a sample lags by up to a second.
func pgCommits(t *testing.T, dsn string) int64 {
	t.Helper()
	if !strings.HasPrefix(dsn, "postgres") {
		return -1
	}
	u, err := url.Parse(dsn)
	if err != nil {
		t.Fatal(err)
	}
	admin, err := stdsql.Open("pgx", os.Getenv(matrix.DSNEnv))
	if err != nil {
		t.Fatal(err)
	}
	defer admin.Close()
	var n int64
	if err := admin.QueryRowContext(t.Context(), `SELECT xact_commit FROM pg_stat_database WHERE datname = $1`,
		strings.TrimPrefix(u.Path, "/")).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}
