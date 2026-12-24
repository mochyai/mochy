package app_test

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"testing"
	"time"

	executiondata "github.com/mochyai/mochy/internal/execution/data"
	execdomain "github.com/mochyai/mochy/internal/execution/domain"
	"github.com/mochyai/mochy/internal/kernel"
	runapp "github.com/mochyai/mochy/internal/run/app"
	rundomain "github.com/mochyai/mochy/internal/run/domain"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/storetest"
	"github.com/mochyai/mochy/internal/store/storetest/matrix"
	workapp "github.com/mochyai/mochy/internal/work/app"
	workdomain "github.com/mochyai/mochy/internal/work/domain"
)

// quiet leaves every queued chunk to its cut: the period never comes.
var quiet = executiondata.BatchOptions{Period: time.Hour}

// busy is a COMMIT that rolled back and is redone (ErrRetryable).
var errBusy = fmt.Errorf("%w: busy at COMMIT", store.ErrRetryable)

// emitTail queues one Data chunk on the run's root attempt, which only a
// cut writes.
func emitTail(t *testing.T, d fx, lease kernel.LeaseRef) {
	t.Helper()
	a, ok := d.Exec.Live(lease)
	if !ok {
		t.Fatal("no root attempt under the lease")
	}
	if err := d.Exec.Emit(a, 1, [][]byte{[]byte("tail")}); err != nil {
		t.Fatal(err)
	}
}

// wantEndedWithTail: the run ended with o's status, and its stream holds
// the queued chunk once, right before its one Seal.
func wantEndedWithTail(t *testing.T, d fx, run kernel.RunID, status execdomain.Status) {
	t.Helper()
	if st, o := runStatus(t, d, run); st != runapp.StatusEnded || o.Status != status {
		t.Fatalf("run %s %+v, want ended %s", st, o, status)
	}
	var cs []execdomain.Chunk
	err := d.DB.InTx(ctx, func(ctx context.Context, tx store.Tx) error {
		var err error
		cs, err = d.ExecStore.Bind(tx).Stream().ReadRange(ctx, kernel.ExecOf(run), 1, 100)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	var data []string
	for _, c := range cs {
		if c.Kind == execdomain.ChunkData {
			data = append(data, string(c.Payload))
		}
	}
	if !slices.Contains(data, "tail") || count(cs, execdomain.ChunkSeal) != 1 || cs[len(cs)-1].Kind != execdomain.ChunkSeal {
		t.Fatalf("stream data %v, %d seals", data, count(cs, execdomain.ChunkSeal))
	}
	if n := len(slices.DeleteFunc(data, func(s string) bool { return s != "tail" })); n != 1 {
		t.Fatalf("queued chunk written %d times", n)
	}
}

// EndRunIn cuts the root stream in the caller's Tx. When that Tx rolls
// back, or InTx redoes it, the cut settles with it: the next run of the
// same end cuts the queued chunks again and commits them before the Seal.
func TestEndRunInCutSettlesWithCallerTx(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name string
		redo bool // the COMMIT fails retryable and InTx redoes fn
	}{{"outer error, then a new Tx", false}, {"redone by InTx", true}} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			f := &storetest.CommitFault{}
			matrix.Run(t, migrations, func(t *testing.T, db store.DB) {
				d := newDepsWiredBatch(t, db, quiet, nil)
				w, in := claimed(t, d, "1", time.Minute)
				open(t, d, w)
				emitTail(t, d, in.Lease)
				plan := endPlan(t, d, w.Ref.Run, in.Lease, rundomain.Failed("internal"))
				errOuter := errors.New("outer step failed")
				runs := 0
				err := d.DB.InTx(ctx, func(ctx context.Context, tx store.Tx) error {
					runs++
					if err := d.EndRunIn(ctx, tx, plan); err != nil {
						return err
					}
					if runs > 1 {
						return nil
					}
					if tt.redo {
						f.Arm(errBusy, false, nil)
						return nil
					}
					return errOuter
				}, store.Fenced(in.Lease))
				switch {
				case tt.redo && (err != nil || runs != 2):
					t.Fatalf("redo: err %v after %d runs, want nil after 2", err, runs)
				case !tt.redo && !errors.Is(err, errOuter):
					t.Fatalf("err %v, want the outer error", err)
				}
				if !tt.redo {
					err = d.DB.InTx(ctx, func(ctx context.Context, tx store.Tx) error {
						return d.EndRunIn(ctx, tx, plan)
					}, store.Fenced(in.Lease))
					if err != nil {
						t.Fatalf("end after the rolled-back one: %v", err)
					}
				}
				wantEndedWithTail(t, d, w.Ref.Run, execdomain.Failed)
			}, matrix.Fault(f))
		})
	}
}

// The production give-up path: work.End of the last attempt runs the
// run's give-up hook (EndRunIn) in work's own Tx; when InTx redoes that
// Tx, the redo cuts the root stream again and the run ends with it.
func TestGiveUpRedoneEndsRun(t *testing.T) {
	t.Parallel()
	f := &storetest.CommitFault{}
	matrix.Run(t, migrations, func(t *testing.T, db store.DB) {
		hooks := 0
		d := newDepsWiredBatch(t, db, quiet, func(giveUp workapp.TerminalHook) workapp.TerminalHook {
			return func(ctx context.Context, tx store.Tx, it workdomain.Item, ev workdomain.ItemTerminated, lease kernel.LeaseRef) error {
				if hooks++; hooks == 1 {
					f.Arm(errBusy, false, nil)
				}
				return giveUp(ctx, tx, it, ev, lease)
			}
		})
		w, in := claimed(t, d, "1", time.Minute)
		s, _ := kinds(runapp.KindAttempt)
		// Every attempt opens the stream and leaves a chunk queued; the last
		// one's End finds the item out of retries and gives the run up.
		for n, state := 0, workdomain.Scheduled; state != workdomain.Dead; n++ {
			if n > s.MaxAttempts {
				t.Fatalf("still %v after %d timeouts", state, n)
			}
			if n > 0 {
				in = claimAt(t, d, w.Ref.Run, time.Now().Add(time.Duration(n)*time.Hour))
			}
			open(t, d, runWrite(t, d, w.Ref.Run, in.Lease))
			emitTail(t, d, in.Lease)
			var err error
			if state, err = d.Work.End(ctx, in.No, in.Lease, workdomain.Outcome{Kind: workdomain.OutcomeTimedOut}, time.Now(), s); err != nil {
				t.Fatalf("End of attempt %d: %v", n, err)
			}
		}
		if hooks != 2 {
			t.Fatalf("give-up hook ran %d times, want 2 (the redo)", hooks)
		}
		wantEndedWithTail(t, d, w.Ref.Run, execdomain.TimedOut)
	}, matrix.Fault(f))
}
