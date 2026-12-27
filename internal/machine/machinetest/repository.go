package machinetest

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/machine/app"
	"github.com/mochyai/mochy/internal/store"
)

// Subject is a repository under test: the reads, the wake-ups and the
// transactions that write.
type Subject struct {
	app.Reader
	app.Wakeups
	Tx    store.Transactor
	Bind  app.Binder
	Holds app.Holds
	// Expire makes the process holding ref no longer live.
	Expire func(kernel.LeaseRef) error
}

// Run is the repository contract; the SQL store and the app fake both pass it.
func Run(t *testing.T, s Subject) {
	t.Helper()
	for _, c := range []struct {
		name string
		run  func(*testing.T, Subject)
	}{
		{"Machines", testMachines}, {"Holding", testHolding}, {"CallsAndBody", testCallsAndBody},
		{"ListDue", testListDue}, {"PurgeCalls", testPurgeCalls}, {"WakeupsAfterCommit", testWakeups}, {"CommitCallbacks", testCommitCallbacks},
	} {
		t.Run(c.name, func(t *testing.T) { c.run(t, s) })
	}
}

var now = time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)

func do(t *testing.T, s Subject, fn func(app.Tx) error) error {
	t.Helper()
	return s.Tx.InTx(t.Context(), func(_ context.Context, tx store.Tx) error {
		bound := s.Bind(tx)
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
		t.Fatalf("%s: %v, want %v", what, err, want)
	}
}

func testCommitCallbacks(t *testing.T, s Subject) {
	failed := errors.New("rollback")
	called := false
	var done <-chan struct{}
	err := s.Tx.InTx(t.Context(), func(_ context.Context, tx store.Tx) error {
		done = tx.Done()
		tx.OnCommit(func() { called = true })
		if called {
			t.Fatal("callback ran before commit")
		}
		return failed
	})
	wantErr(t, "rollback", err, failed)
	if called {
		t.Fatal("callback ran after rollback")
	}
	select {
	case <-done:
	default:
		t.Fatal("rolled-back transaction not done")
	}
	must(t, "commit", s.Tx.InTx(t.Context(), func(_ context.Context, tx store.Tx) error {
		tx.OnCommit(func() { called = true })
		return nil
	}))
	if !called {
		t.Fatal("commit callback never ran")
	}
}
