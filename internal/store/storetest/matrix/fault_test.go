package matrix

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/query"
	"github.com/mochyai/mochy/internal/store/storetest"
)

var suite = []store.Migrations{storetest.Migrations()}

// putIn writes k=v into the suite's st_kv table in its own Tx under ctx and
// returns how many times InTx ran the closure with InTx's error.
func putIn(ctx context.Context, db store.DB, k, v string) (runs int, err error) {
	err = db.InTx(ctx, func(_ context.Context, tx store.Tx) error {
		runs++
		_, err := query.Of(tx).Exec("INSERT INTO st_kv (k, v, version) VALUES (?, ?, 1)", k, v)
		return err
	})
	return runs, err
}

// rowsOf counts the st_kv rows of k.
func rowsOf(t *testing.T, db store.DB, k string) int {
	t.Helper()
	var n int
	err := db.Read(t.Context(), func(_ context.Context, q store.Snapshot) error {
		return query.Of(q).QueryRow("SELECT COUNT(*) FROM st_kv WHERE k = ?", k).Scan(&n)
	})
	if err != nil {
		t.Fatalf("count %s: %v", k, err)
	}
	return n
}

// mustPut is putIn that fails t unless it succeeded after want runs.
func mustPut(t *testing.T, ctx context.Context, db store.DB, k string, want int) {
	t.Helper()
	if runs, err := putIn(ctx, db, k, "v"); err != nil || runs != want {
		t.Fatalf("put %s: err %v after %d runs, want nil after %d", k, err, runs, want)
	}
	if n := rowsOf(t, db, k); n != 1 {
		t.Fatalf("put %s left %d rows, want 1", k, n)
	}
}

var errBusy = fmt.Errorf("%w: injected", store.ErrRetryable)

// Once faults the first COMMIT of a Tx under its ctx and no other: a Tx
// under another ctx commits untouched while it is pending, the faulted
// Tx is redone and lands once, and the scope is spent afterwards. Fresh
// carries the option as Run does.
func TestCommitFaultOnce(t *testing.T) {
	t.Parallel()
	f := &storetest.CommitFault{}
	Fresh(t, suite, func(t *testing.T, fresh func(t *testing.T) store.DB) {
		db := fresh(t)
		before := f.Failed()
		scoped := f.Once(t.Context(), errBusy, false, nil)
		mustPut(t, t.Context(), db, "other", 1)
		if f.Failed() != before {
			t.Fatal("a Tx outside the scope took the fault")
		}
		mustPut(t, scoped, db, "faulted", 2)
		mustPut(t, scoped, db, "after", 1)
		if got := f.Failed() - before; got != 1 {
			t.Fatalf("Failed grew by %d, want 1", got)
		}
	}, Fault(f))
}

// Once with apply commits the writes and then reports the error: under an
// unfenced Tx InTx returns ErrCommitUnknown and the row is there.
func TestCommitFaultOnceApplied(t *testing.T) {
	t.Parallel()
	f := &storetest.CommitFault{}
	unknown := fmt.Errorf("%w: injected", store.ErrCommitUnknown)
	Run(t, suite, func(t *testing.T, db store.DB) {
		thens := 0
		ctx := f.Once(t.Context(), unknown, true, func() { thens++ })
		if runs, err := putIn(ctx, db, "k", "v"); !errors.Is(err, store.ErrCommitUnknown) || runs != 1 {
			t.Fatalf("err %v after %d runs, want ErrCommitUnknown after 1", err, runs)
		}
		if n := rowsOf(t, db, "k"); n != 1 || thens != 1 {
			t.Fatalf("%d rows, then ran %d times; want 1, 1", n, thens)
		}
	}, Fault(f))
}

// Every faults the first COMMIT of each Tx under its ctx and lets its redo
// pass, so each of several Txs in a row runs twice and lands once, while
// a Tx outside the scope in between commits at once.
func TestCommitFaultEvery(t *testing.T) {
	t.Parallel()
	f := &storetest.CommitFault{}
	Run(t, suite, func(t *testing.T, db store.DB) {
		before := f.Failed()
		ctx := f.Every(t.Context())
		for i := range 3 {
			mustPut(t, ctx, db, fmt.Sprint("every-", i), 2)
			mustPut(t, t.Context(), db, fmt.Sprint("outside-", i), 1)
		}
		if got := f.Failed() - before; got != 3 {
			t.Fatalf("Failed grew by %d, want 3", got)
		}
	}, Fault(f))
}

// Arm faults the next write COMMIT whoever makes it, and is taken before a
// scope's fault: the scoped Tx that takes it is redone and its own fault
// still waits for the next scoped Tx. An hour's liveness TTL keeps the
// renewal loop, whose COMMIT could take the Arm, quiet meanwhile.
func TestCommitFaultArmFirst(t *testing.T) {
	t.Parallel()
	f := &storetest.CommitFault{}
	Reopen(t, suite, "liveness_ttl=1h", func(t *testing.T, open func(t *testing.T) store.DB) {
		db := open(t)
		before := f.Failed()
		f.Arm(errBusy, false, nil)
		mustPut(t, t.Context(), db, "armed", 2)
		ctx := f.Once(t.Context(), errBusy, false, nil)
		f.Arm(errBusy, false, nil)
		mustPut(t, ctx, db, "both", 3)
		mustPut(t, ctx, db, "spent", 1)
		if got := f.Failed() - before; got != 3 {
			t.Fatalf("Failed grew by %d, want 3", got)
		}
	}, Fault(f))
}

// At faults the k-th write COMMIT of the Txs under its ctx and no other: a
// Tx outside the scope neither takes the fault nor moves the count, the
// COMMITs before k land, the k-th is rolled back, redone or lost after
// landing as err says, and the scope is spent afterwards.
func TestCommitFaultAt(t *testing.T) {
	t.Parallel()
	refused := errors.New("refused")
	unknown := fmt.Errorf("%w: injected", store.ErrCommitUnknown)
	for _, tt := range []struct {
		name    string
		err     error
		apply   bool
		wantErr error // InTx's, for the faulted put
		runs    int   // of the faulted put's closure
		rows    int   // the faulted put leaves
	}{
		{"rolled back", refused, false, refused, 1, 0},
		{"redone", errBusy, false, nil, 2, 1},
		{"lost after landing", unknown, true, store.ErrCommitUnknown, 1, 1},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			f := &storetest.CommitFault{}
			Run(t, suite, func(t *testing.T, db store.DB) {
				before := f.Failed()
				ctx := f.At(t.Context(), 3, tt.err, tt.apply, nil)
				mustPut(t, ctx, db, "first", 1)
				mustPut(t, t.Context(), db, "outside", 1)
				mustPut(t, ctx, db, "second", 1)
				runs, err := putIn(ctx, db, "third", "v")
				if !errors.Is(err, tt.wantErr) {
					t.Fatalf("faulted put: err %v, want %v", err, tt.wantErr)
				}
				if n := rowsOf(t, db, "third"); runs != tt.runs || n != tt.rows {
					t.Fatalf("faulted put ran %d times and left %d rows, want %d and %d", runs, n, tt.runs, tt.rows)
				}
				mustPut(t, ctx, db, "after", 1)
				if got := f.Failed() - before; got != 1 {
					t.Fatalf("Failed grew by %d, want 1", got)
				}
			}, Fault(f))
		})
	}
}

// A COMMIT an Arm takes is not one of the scope's: the Tx that meets the
// Arm is redone, and its redo is the scope's first.
func TestCommitFaultAtSkipsArmed(t *testing.T) {
	t.Parallel()
	f := &storetest.CommitFault{}
	Reopen(t, suite, "liveness_ttl=1h", func(t *testing.T, open func(t *testing.T) store.DB) {
		db := open(t)
		before := f.Failed()
		ctx := f.At(t.Context(), 2, errBusy, false, nil)
		f.Arm(errBusy, false, nil)
		mustPut(t, ctx, db, "armed", 2)
		mustPut(t, ctx, db, "faulted", 2)
		mustPut(t, ctx, db, "spent", 1)
		if got := f.Failed() - before; got != 2 {
			t.Fatalf("Failed grew by %d, want 2", got)
		}
	}, Fault(f))
}

// EachCommit runs a use case of three Txs once for each of its COMMITs and
// once more past them. The k-th run's k-th COMMIT is the one faulted, the
// run says so through its reached func, and the use case stops at its
// error, so the Txs after the faulted one never run. It reports three.
func TestCommitFaultEachCommit(t *testing.T) {
	t.Parallel()
	refused := errors.New("refused")
	unknown := fmt.Errorf("%w: injected", store.ErrCommitUnknown)
	for _, tt := range []struct {
		name    string
		err     error
		apply   bool
		wantErr error
	}{
		{"rolled back", refused, false, refused},
		{"lost after landing", unknown, true, store.ErrCommitUnknown},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			f := &storetest.CommitFault{}
			Run(t, suite, func(t *testing.T, db store.DB) {
				runs := 0
				n := f.EachCommit(t.Context(), tt.err, tt.apply, func(ctx context.Context, k int, reached func() bool) {
					runs++
					failedAt := 0
					for put := 1; put <= 3 && failedAt == 0; put++ {
						if _, err := putIn(ctx, db, fmt.Sprint("run-", k, "-put-", put), "v"); err != nil {
							if !errors.Is(err, tt.wantErr) {
								t.Fatalf("run %d put %d: err %v, want %v", k, put, err, tt.wantErr)
							}
							failedAt = put
						}
					}
					wantAt := k // the put whose COMMIT is the k-th; none past the third
					if k > 3 {
						wantAt = 0
					}
					if failedAt != wantAt || reached() != (wantAt != 0) {
						t.Fatalf("run %d failed at put %d (reached %v), want put %d", k, failedAt, reached(), wantAt)
					}
					for put := 1; put <= 3; put++ {
						want := 0
						if wantAt == 0 || put < wantAt || put == wantAt && tt.apply {
							want = 1
						}
						if got := rowsOf(t, db, fmt.Sprint("run-", k, "-put-", put)); got != want {
							t.Fatalf("run %d: put %d left %d rows, want %d", k, put, got, want)
						}
					}
				})
				if n != 3 || runs != 4 {
					t.Fatalf("EachCommit reported %d COMMITs over %d runs, want 3 over 4", n, runs)
				}
			}, Fault(f))
		})
	}
}

// A use case that commits nothing is one run, past its COMMITs, and zero:
// the caller sees that it never reached the COMMIT it meant to fail.
func TestCommitFaultEachCommitNone(t *testing.T) {
	t.Parallel()
	f := &storetest.CommitFault{}
	Run(t, suite, func(t *testing.T, db store.DB) {
		runs := 0
		n := f.EachCommit(t.Context(), errBusy, false, func(ctx context.Context, k int, reached func() bool) {
			runs++
			if err := db.Read(ctx, func(context.Context, store.Snapshot) error { return nil }); err != nil {
				t.Fatal(err)
			}
			if reached() {
				t.Fatalf("run %d reached a COMMIT through a read", k)
			}
		})
		if n != 0 || runs != 1 {
			t.Fatalf("EachCommit reported %d COMMITs over %d runs, want 0 over 1", n, runs)
		}
	}, Fault(f))
}
