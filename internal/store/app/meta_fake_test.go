package app

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/domain"
	"github.com/mochyai/mochy/internal/store/query"
)

type fakeLock struct{ held, locks int }

func (l *fakeLock) Lock(context.Context) (func(), error) {
	l.held++
	l.locks++
	return func() { l.held-- }, nil
}

// fakeLedger stores applied rows per component; Record checks the lock.
type fakeLedger struct {
	lock    *fakeLock
	applied map[string][]domain.AppliedMigration
	ensured int
}

func (l *fakeLedger) Ensure(query.Q) error { l.ensured++; return nil }

func (l *fakeLedger) Applied(_ query.Q, _ store.Engine, component string) ([]domain.AppliedMigration, error) {
	return l.applied[component], nil
}

func (l *fakeLedger) Record(_ query.Q, component string, m domain.Migration) error {
	if l.lock.held == 0 {
		panic("Record outside the migration lock")
	}
	l.applied[component] = append(l.applied[component], domain.AppliedMigration{Version: m.Version, Checksum: m.Checksum})
	return nil
}

// fixture is one DB over fresh fakes.
type fixture struct {
	db     *DB
	engine *fakeEngine
	procs  *fakeProcesses
	leases *fakeLeases
	logs   *fakeLogs
	bus    *fakeBus
	lock   *fakeLock
	ledger *fakeLedger
}

// testConfig's TTL keeps the renewal timer quiet for a case's length.
var testConfig = Config{MaxTxDuration: time.Minute, LivenessTTL: time.Hour}

func newFixture(t *testing.T, kind store.Engine, migs ...store.Migrations) *fixture {
	return newFixtureConfig(t, kind, testConfig, migs...)
}

func newFixtureConfig(t *testing.T, kind store.Engine, cfg Config, migs ...store.Migrations) *fixture {
	t.Helper()
	lock := &fakeLock{}
	procs := newFakeProcesses()
	f := &fixture{
		engine: newFakeEngine(kind), procs: procs, leases: newFakeLeases(procs), logs: newFakeLogs(),
		bus: &fakeBus{}, lock: lock,
		ledger: &fakeLedger{lock: lock, applied: map[string][]domain.AppliedMigration{}},
	}
	procs.leases = f.leases
	// The timer's Begins run on its goroutine too, so restore is guarded.
	var mu sync.Mutex
	var restoreLogs, restoreLeases func()
	f.engine.mark = func() {
		mu.Lock()
		restoreLogs = f.logs.snapshot()
		restoreLeases = f.leases.snapshot()
		mu.Unlock()
	}
	f.engine.discard = func() {
		mu.Lock()
		restoreLogs()
		restoreLeases()
		mu.Unlock()
	}
	db, err := Bootstrap(context.Background(), f.ports(), migs, cfg)
	if err != nil {
		t.Fatalf("Bootstrap: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	f.db = db
	return f
}

func (f *fixture) ports() Ports {
	return Ports{Engine: f.engine, Hints: f.bus, Lock: f.lock, Ledger: f.ledger, Leases: f.leases, Processes: f.procs, Logs: f.logs}
}

func put(tx store.Tx, k, v string) error {
	_, err := query.Of(tx).Exec("PUT", k, v)
	return err
}
