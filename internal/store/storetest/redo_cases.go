package storetest

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/mochyai/mochy/internal/store"
)

// OpenFaulty is Open over a provider Engine wrapped by f.Wrap.
type OpenFaulty func(t *testing.T, f *CommitFault) store.DB

// RunRedo runs the InTx redo rule (D-r2-6) against a real engine with the
// COMMIT fault injected: the provider's own Tx, append and fence code
// decides, not a fake.
func RunRedo(t *testing.T, open OpenFaulty) {
	unknown := fmt.Errorf("%w: connection lost at COMMIT", store.ErrCommitUnknown)
	busy := fmt.Errorf("%w: busy at COMMIT", store.ErrRetryable)
	for _, c := range []struct {
		name    string
		fenced  bool
		err     error
		apply   bool
		takeOff bool // another process takes the key over after the fault
		wantErr error
		runs    int
		commits int
		rows    int
		resync  bool
	}{
		{name: "RedoNotCommitted", fenced: true, err: busy, runs: 2, commits: 1, rows: 1},
		{name: "RedoCommitUnknownWritten", fenced: true, err: unknown, apply: true, runs: 1, commits: 1, rows: 1, resync: true},
		{name: "RedoCommitUnknownNotWritten", fenced: true, err: unknown, runs: 2, commits: 1, rows: 1, resync: true},
		{name: "RedoCommitUnknownTakenOver", fenced: true, err: unknown, takeOff: true, wantErr: store.ErrLeaseLost, runs: 1, rows: 0, resync: true},
		{name: "CommitUnknownUnfenced", err: unknown, apply: true, wantErr: store.ErrCommitUnknown, runs: 1, rows: 1, resync: true},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			f := &CommitFault{}
			db := open(t, f)
			stream := uniq("redo")
			ref := acquire(t, db, uniq("fence"))
			create(t, db, stream, ref.Key, 0)
			resyncs := subscribe(t, db, "none")
			var then func()
			if c.takeOff {
				then = func() { TakeOver(t, db, ref.Key, false) }
			}
			f.Arm(c.err, c.apply, then)
			var opts []store.TxOption
			if c.fenced {
				opts = append(opts, store.Fenced(ref))
			}
			runs, preCommits, postCommits := 0, 0, 0
			var last store.Tx
			err := db.InTx(testCtx(t), func(_ context.Context, tx store.Tx) error {
				runs++
				last = tx
				tx.OnCommit(func() {
					select {
					case <-tx.Done():
						t.Error("Done closed before OnCommit")
					default:
					}
					preCommits++
				})
				if !c.fenced {
					if err := db.Leases().Check(tx, ref); err != nil {
						return err
					}
				}
				if err := appendIn(db, tx, stream, 0, events(1)); err != nil {
					return err
				}
				tx.OnCommit(func() {
					select {
					case <-tx.Done():
						t.Error("Done closed before post-append OnCommit")
					default:
					}
					postCommits++
				})
				return nil
			}, opts...)
			if !errors.Is(err, c.wantErr) || runs != c.runs || preCommits != c.commits || postCommits != c.commits {
				t.Fatalf("err %v, runs %d, commits (%d,%d); want %v, %d, %d", err, runs, preCommits, postCommits, c.wantErr, c.runs, c.commits)
			}
			select {
			case <-last.Done():
			default:
				t.Fatal("Done still open after InTx returned")
			}
			if n := len(readRange(t, db, stream, 0, 0)); n != c.rows {
				t.Fatalf("%d records, want %d", n, c.rows)
			}
			if _, got := recvHint(resyncs, store.ResyncTopic, "", wait/10); got != c.resync {
				t.Fatalf("Resync received %v, want %v", got, c.resync)
			}
		})
	}
	t.Run("CommitUnknownCanceled", func(t *testing.T) {
		t.Parallel()
		f := &CommitFault{}
		db := open(t, f)
		resyncs := subscribe(t, db, "none")
		ctx, cancel := context.WithCancel(testCtx(t))
		defer cancel()
		f.Arm(unknown, true, cancel)
		k := uniq("kv")
		err := db.InTx(ctx, func(_ context.Context, tx store.Tx) error {
			return putKV(tx, k, "committed")
		})
		if !errors.Is(err, store.ErrCommitUnknown) {
			t.Fatalf("err = %v, want ErrCommitUnknown", err)
		}
		kvIs(t, db, k, "committed")
		if _, got := recvHint(resyncs, store.ResyncTopic, "", wait/10); !got {
			t.Fatal("Resync not published when caller canceled during unknown commit")
		}
	})
}
