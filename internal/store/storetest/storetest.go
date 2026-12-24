// Package storetest is the store contract suite. Every provider runs Run;
// each case states one seam guarantee and holds on both engines unless it
// says it is engine-specific.
package storetest

import (
	"context"
	"crypto/rand"
	"embed"
	"encoding/hex"
	"io/fs"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/store"
)

//go:embed migrations
var migrationFiles embed.FS

// Migrations returns the suite's own tables (st_kv, st_log, st_log_heads,
// st_types). open must pass them to the provider's Open.
func Migrations() store.Migrations {
	return store.Migrations{Component: "storetest", PG: sub("migrations/pg"), SQLite: sub("migrations/sqlite")}
}

func sub(dir string) fs.FS {
	f, err := fs.Sub(migrationFiles, dir)
	if err != nil {
		panic(err)
	}
	return f
}

// logTable is the suite's Log table.
const logTable = "st_log"

// Open returns a DB opened with Migrations() on fresh, empty storage owned
// by the test and closed at the end of the test (a DB the case closed
// itself may be closed again). Calling it again in the same test, after
// closing the previous DB, reopens the same storage. A zero TTL uses the provider defaults.
type Open func(t *testing.T, ttl time.Duration) store.DB

// Run runs every contract case against the provider. Lease latency cases
// (200ms blocked ceiling) and stress cases run serially so concurrent
// subtests do not starve their timing assertions or SQLite write storm.
func Run(t *testing.T, open Open) {
	for _, group := range [][]testCase{leaseCases, stressCases} {
		for _, c := range group {
			t.Run(c.name, func(t *testing.T) { c.run(t, open) })
		}
	}
	for _, c := range parallelCases() {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			c.run(t, open)
		})
	}
}

type testCase struct {
	name string
	run  func(t *testing.T, open Open)
}

func parallelCases() []testCase {
	var all []testCase
	for _, group := range [][]testCase{txCases, hintCases, logCases, fenceCases, livenessCases, wakeCases, miscCases} {
		all = append(all, group...)
	}
	return all
}

func allCases() []testCase {
	all := parallelCases()
	all = append(all, leaseCases...)
	return append(all, stressCases...)
}

// withDB adapts a case that needs one fresh DB.
func withDB(f func(t *testing.T, db store.DB)) func(*testing.T, Open) {
	return func(t *testing.T, open Open) { f(t, open(t, 0)) }
}

// Only contracts that wait for the renewal or transaction deadline shorten it.
func withTimedDB(f func(*testing.T, store.DB)) func(*testing.T, Open) {
	return func(t *testing.T, open Open) { f(t, open(t, LivenessTTL)) }
}

// wait bounds every blocking step; a correct provider is far quicker.
const wait = 10 * time.Second

func testCtx(t *testing.T) context.Context {
	ctx, cancel := context.WithTimeout(t.Context(), 2*wait)
	t.Cleanup(cancel)
	return ctx
}

func uniq(prefix string) string {
	var b [6]byte
	_, _ = rand.Read(b[:])
	return prefix + "-" + hex.EncodeToString(b[:])
}

func mustTx(t *testing.T, db store.DB, fn func(ctx context.Context, tx store.Tx) error) {
	t.Helper()
	if err := db.InTx(testCtx(t), fn); err != nil {
		t.Fatalf("InTx: %v", err)
	}
}

func mustTxOpts(t *testing.T, db store.DB, opts []store.TxOption, fn func(ctx context.Context, tx store.Tx) error) {
	t.Helper()
	if err := db.InTx(testCtx(t), fn, opts...); err != nil {
		t.Fatalf("InTx: %v", err)
	}
}

func mustRead(t *testing.T, db store.DB, fn func(q store.Snapshot) error) {
	t.Helper()
	if err := db.Read(testCtx(t), func(_ context.Context, q store.Snapshot) error { return fn(q) }); err != nil {
		t.Fatalf("Read: %v", err)
	}
}

func skipUnless(t *testing.T, db store.DB, e store.Engine, why string) {
	t.Helper()
	if db.Engine() != e {
		t.Skipf("%s only: %s", e, why)
	}
}
