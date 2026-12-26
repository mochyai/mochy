package app

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"testing/synctest"
	"time"

	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/domain"
)

var errUnknown = fmt.Errorf("%w: connection lost", store.ErrCommitUnknown)

// fencedAppend is an attempt-end Tx: one OnCommit, then an append of one
// event to s at expected seq 1 under ref.
func fencedAppend(f *fixture, ref *kernel.LeaseRef, runs, commits *int) error {
	return f.db.InTx(context.Background(), func(_ context.Context, tx store.Tx) error {
		*runs++
		if err := appendAt(f, tx, "s", 1, 1); err != nil {
			return err
		}
		tx.OnCommit(func() { *commits++ })
		return nil
	}, store.Fenced(*ref))
}

// TestRedo follows the D-r2-6 rule case by case. A commit that may have
// landed unseen sends every process a Resync for its lost Hints.
func TestRedo(t *testing.T) {
	tests := []struct {
		name    string
		fenced  bool
		fault   func(f *fixture, ref kernel.LeaseRef) commitFault
		wantErr error
		runs    int
		commits int
		rows    int
		resyncs int
	}{
		{name: "not committed", fenced: true, fault: func(*fixture, kernel.LeaseRef) commitFault {
			return commitFault{err: fmt.Errorf("%w: deadlock", store.ErrRetryable)}
		}, runs: 2, commits: 1, rows: 1},
		{name: "unknown, written", fenced: true, fault: func(*fixture, kernel.LeaseRef) commitFault {
			return commitFault{err: errUnknown, apply: true}
		}, runs: 1, commits: 1, rows: 1, resyncs: 1},
		{name: "unknown, not written", fenced: true, fault: func(*fixture, kernel.LeaseRef) commitFault {
			return commitFault{err: errUnknown}
		}, runs: 2, commits: 1, rows: 1, resyncs: 1},
		{name: "unknown, taken over", fenced: true, fault: func(f *fixture, ref kernel.LeaseRef) commitFault {
			return commitFault{err: errUnknown, then: func() {
				f.leases.set(domain.LeaseState{Key: ref.Key, Holder: "other", Gen: ref.Gen + 1})
			}}
		}, wantErr: store.ErrLeaseLost, runs: 1, commits: 0, rows: 0, resyncs: 1},
		{name: "unknown, unfenced", fault: func(*fixture, kernel.LeaseRef) commitFault {
			return commitFault{err: errUnknown}
		}, wantErr: store.ErrCommitUnknown, runs: 1, commits: 0, rows: 0, resyncs: 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newFixture(t, store.EngineSQLite)
			ref := fencedT(f)
			f.engine.faults = []commitFault{tt.fault(f, *ref)}
			var runs, commits int
			var err error
			if tt.fenced {
				err = fencedAppend(f, ref, &runs, &commits)
			} else {
				err = f.db.InTx(context.Background(), func(_ context.Context, tx store.Tx) error {
					runs++
					tx.OnCommit(func() { commits++ })
					if err := f.db.Leases().Check(tx, *ref); err != nil {
						return err
					}
					return appendAt(f, tx, "s", 1, 1)
				})
			}
			if !errors.Is(err, tt.wantErr) || runs != tt.runs || commits != tt.commits || len(f.logs.rows) != tt.rows {
				t.Fatalf("err %v, runs %d, commits %d, rows %d; want %v, %d, %d, %d",
					err, runs, commits, len(f.logs.rows), tt.wantErr, tt.runs, tt.commits, tt.rows)
			}
			if got := f.bus.sentResyncs(); got != tt.resyncs {
				t.Fatalf("Resyncs published %d, want %d", got, tt.resyncs)
			}
		})
	}
}

// TestRedoNotForFnErrors: an error fn makes up itself is returned at once,
// even one wrapping ErrRetryable.
func TestRedoNotForFnErrors(t *testing.T) {
	f := newFixture(t, store.EngineSQLite)
	runs := 0
	own := fmt.Errorf("%w: from fn", store.ErrRetryable)
	err := f.db.InTx(context.Background(), func(context.Context, store.Tx) error { runs++; return own })
	if !errors.Is(err, own) || runs != 1 {
		t.Fatalf("err %v, runs %d; want fn's error once", err, runs)
	}
}

// TestRedoBudget: a failure that keeps coming stops after 2/3 of the TTL.
func TestRedoBudget(t *testing.T) {
	f := newFixtureConfig(t, store.EngineSQLite, Config{MaxTxDuration: 150 * time.Millisecond, LivenessTTL: 600 * time.Millisecond})
	retry := fmt.Errorf("%w: busy", store.ErrRetryable)
	f.engine.commitErr = retry
	start, runs := time.Now(), 0
	err := f.db.InTx(context.Background(), func(context.Context, store.Tx) error { runs++; return nil })
	if d := time.Since(start); !errors.Is(err, store.ErrRetryable) || runs < 3 || d > 500*time.Millisecond {
		t.Fatalf("err %v after %d runs in %v; want ErrRetryable within 2/3 TTL", err, runs, d)
	}
}

// TestNoRedoWhileStopped: an InTx that starts after a self-stop, while the
// old identity still has a Hold open and no new one is registered, is not
// redone.
func TestNoRedoWhileStopped(t *testing.T) {
	f := newFixtureConfig(t, store.EngineSQLite, shortConfig)
	held, done := f.db.Process().Hold(context.Background(), "k")
	defer done()
	f.procs.kill(f.db.Process().Holder())
	select {
	case <-held.Done():
	case <-time.After(2 * time.Second):
		t.Fatal("no self-stop")
	}
	f.engine.commitErr = fmt.Errorf("%w: busy", store.ErrRetryable)
	runs := 0
	err := f.db.InTx(context.Background(), func(context.Context, store.Tx) error { runs++; return nil })
	if !errors.Is(err, store.ErrRetryable) || runs != 1 {
		t.Fatalf("err %v after %d runs; want ErrRetryable after one run", err, runs)
	}
}

// appendAt appends n events to key at expected and returns the item's error.
func appendAt(f *fixture, tx store.Tx, key string, expected kernel.Seq, n int) error {
	return f.db.Logs().Append(tx, table, []store.AppendItem{{Key: key, ExpectedSeq: expected, Events: evs(n)}})[0].Err
}

func TestUnknownCommitCanceledStillResyncs(t *testing.T) {
	f := newFixture(t, store.EngineSQLite)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	f.engine.faults = []commitFault{{err: errUnknown, apply: true, then: cancel}}
	err := f.db.InTx(ctx, func(_ context.Context, tx store.Tx) error {
		if err := put(tx, "k", "committed"); err != nil {
			return err
		}
		return f.db.Hints().Publish(tx, "t", nil)
	})
	if !errors.Is(err, store.ErrCommitUnknown) {
		t.Fatalf("err = %v, want ErrCommitUnknown", err)
	}
	if _, ok := f.engine.get("k"); !ok {
		t.Fatal("fault did not commit")
	}
	if n := f.bus.sentResyncs(); n != 1 {
		t.Fatalf("Resyncs = %d, want 1", n)
	}
}

// A stop racing a rejected COMMIT must not start a new transaction.
func TestConfirmCommitStopsBeforeRetry(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newFixture(t, store.EnginePG)
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		f.engine.faults = []commitFault{{err: store.ErrRetryable, then: func() {
			cancel()
			synctest.Wait()
			if err := f.engine.lastBegin.Err(); err != nil {
				t.Errorf("stop interrupted COMMIT: %v", err)
			}
		}}}
		err := f.db.InTx(ctx, func(_ context.Context, tx store.Tx) error {
			return put(tx, "k", "v")
		}, store.ConfirmCommit())
		if !errors.Is(err, store.ErrRetryable) {
			t.Fatalf("commit after stop = %v, want retryable rollback", err)
		}
		if _, ok := f.engine.get("k"); ok {
			t.Fatal("retried a cancelled transaction")
		}
	})
}

// TestRedoReleasingFencedTx verifies that an ErrCommitUnknown redo of a fenced
// Tx that released its declared lease recognizes its own commit without
// re-running fn when the commit landed, and re-runs fn cleanly when rolled back.
func TestRedoReleasingFencedTx(t *testing.T) {
	for _, tt := range []struct {
		name        string
		apply       bool
		wantRuns    int
		wantCommits int
	}{
		{name: "unknown, committed", apply: true, wantRuns: 1, wantCommits: 1},
		{name: "unknown, rolled back", apply: false, wantRuns: 2, wantCommits: 1},
	} {
		t.Run(tt.name, func(t *testing.T) {
			f := newFixture(t, store.EngineSQLite)
			ref := *fencedT(f)
			f.engine.faults = []commitFault{{err: errUnknown, apply: tt.apply}}
			var runs, commits int
			err := f.db.InTx(context.Background(), func(_ context.Context, tx store.Tx) error {
				runs++
				tx.OnCommit(func() { commits++ })
				if err := put(tx, "released", "yes"); err != nil {
					return err
				}
				return f.db.Leases().Release(tx, ref)
			}, store.FencedRelease(ref))
			if err != nil {
				t.Fatalf("InTx = %v, want nil", err)
			}
			if runs != tt.wantRuns || commits != tt.wantCommits {
				t.Fatalf("runs %d, commits %d; want %d, %d", runs, commits, tt.wantRuns, tt.wantCommits)
			}
			if v, ok := f.engine.get("released"); !ok || v != "yes" {
				t.Fatalf("kv released = %q (%v), want committed", v, ok)
			}
			f.leases.mu.Lock()
			row := f.leases.rows[ref.Key]
			f.leases.mu.Unlock()
			if row.Holder != "" || row.Gen != ref.Gen {
				t.Fatalf("lease row = %+v, want released at gen %d", row, ref.Gen)
			}
			if got := f.bus.sentResyncs(); got != 1 {
				t.Fatalf("Resyncs = %d, want 1", got)
			}
		})
	}
}
