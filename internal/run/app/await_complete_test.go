package app_test

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	execapp "github.com/mochyai/mochy/internal/execution/app"
	execdomain "github.com/mochyai/mochy/internal/execution/domain"
	"github.com/mochyai/mochy/internal/kernel"
	runapp "github.com/mochyai/mochy/internal/run/app"
	loopapp "github.com/mochyai/mochy/internal/run/app/loop"
	"github.com/mochyai/mochy/internal/runevent"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/storetest"
	"github.com/mochyai/mochy/internal/store/storetest/matrix"
	"github.com/mochyai/mochy/internal/tool"
	"github.com/mochyai/mochy/internal/toolrt"
	toolsapp "github.com/mochyai/mochy/internal/tools/app"
	workapp "github.com/mochyai/mochy/internal/work/app"
	workdomain "github.com/mochyai/mochy/internal/work/domain"
)

// endAwait ends in's tools.await attempt succeeded, as its handler's
// outcome makes work do.
func endAwait(t *testing.T, d fx, in workapp.AttemptInput) workdomain.ItemState {
	t.Helper()
	s, _ := kinds(toolsapp.KindAwait)
	st, err := d.Work.End(ctx, in.No, in.Lease, workdomain.Outcome{Kind: workdomain.OutcomeSucceeded}, time.Now(), s)
	if err != nil {
		t.Fatal(err)
	}
	return st
}

// reclaimAwait claims exec's tools.await item again, as its next attempt.
func reclaimAwait(t *testing.T, d fx, exec kernel.ExecID) workapp.AttemptInput {
	t.Helper()
	it, _, err := d.Work.Get(ctx, workapp.RefKey(toolsapp.KindAwait, workdomain.DedupeKey(exec)))
	if err != nil {
		t.Fatal(err)
	}
	s, _ := kinds(toolsapp.KindAwait)
	in, err := acquireItem(t, d.DB, d.Work, it, time.Now(), s)
	if err != nil {
		t.Fatal(err)
	}
	return in
}

// branchWake is the run.wake job of w's branch.
func branchWake(w loopapp.Write) runapp.WakeJob {
	return runapp.WakeJob{Kind: runapp.WakeBranch, Owner: owner, Branch: w.Branch}
}

// A completed background call writes one TaskNotice keyed by its exec,
// wakes its branch and is Delivered ToInbox; a second completion writes
// nothing; work.End then moves the tools.await item to Succeeded.
func TestAwaitComplete(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name  string
		isErr bool
		want  execdomain.Status
	}{
		{"completed", false, execdomain.Completed},
		{"error result", true, execdomain.Failed},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			both(t, func(t *testing.T, d fx) {
				w, exec, in := awaiting(t, d)
				clearWake(t, d, branchWake(w))
				if err := complete(d, w, exec, in, "exit 0", tc.isErr); err != nil {
					t.Fatalf("completion: %v", err)
				}
				if !wakeQueued(t, d, branchWake(w)) {
					t.Fatal("the new notice woke no run.wake")
				}
				clearWake(t, d, branchWake(w))
				if err := complete(d, w, exec, in, "exit 0", tc.isErr); err != nil {
					t.Fatalf("second completion: %v", err)
				}
				if wakeQueued(t, d, branchWake(w)) {
					t.Fatal("the second completion woke the branch again")
				}
				ns := notices(t, d, w.Branch)
				if len(ns) != 1 || string(ns[0].Key()) != string(exec) || ns[0].Content().Text != "exit 0" {
					t.Fatalf("notices %+v, want one keyed %s with the result", ns, exec)
				}
				e := execution(t, d, exec)
				if e.State() != execdomain.StateDelivered || e.Route() != execdomain.ToInbox {
					t.Fatalf("exec %s via %s, want delivered to inbox", e.State(), e.Route())
				}
				if e.Outcome().Status != tc.want || string(e.Result().Inline) != "exit 0" {
					t.Fatalf("exec outcome %+v result %q", e.Outcome(), e.Result().Inline)
				}
				if st := endAwait(t, d, in); st != workdomain.Succeeded {
					t.Fatalf("End = %v, want Succeeded", st)
				}
			})
		})
	}
}

// A call that printed nothing still notifies, with the old placeholder
// text; its result slot keeps what the call returned.
func TestAwaitEmptyOutputNotice(t *testing.T) {
	t.Parallel()
	both(t, func(t *testing.T, d fx) {
		w, exec, in := awaiting(t, d)
		if err := complete(d, w, exec, in, " \n", false); err != nil {
			t.Fatal(err)
		}
		if ns := notices(t, d, w.Branch); len(ns) != 1 || ns[0].Content().Text != "(no output)" {
			t.Fatalf("notices %+v, want one saying (no output)", ns)
		}
		if got := string(execution(t, d, exec).Result().Inline); got != " \n" {
			t.Fatalf("result %q, want the call's own", got)
		}
	})
}

// A background call whose stop is recorded ends Cancelled though its
// result arrives as a success: a stop beats a success that comes after it.
// The stop woke the running tools.await item, so it runs once more, finds
// the call ended and writes nothing (work keeps no cancel of its own).
func TestAwaitCancelBeatsSuccess(t *testing.T) {
	t.Parallel()
	both(t, func(t *testing.T, d fx) {
		w, exec, in := awaiting(t, d)
		if _, err := d.Exec.Cancel(ctx, execapp.CancelCmd{Owner: owner, ID: exec, Reason: execdomain.UserStop}); err != nil {
			t.Fatal(err)
		}
		if err := complete(d, w, exec, in, "exit 0", false); err != nil {
			t.Fatal(err)
		}
		e := execution(t, d, exec)
		if e.Outcome().Status != execdomain.Cancelled || e.Outcome().Reason != string(execdomain.UserStop) {
			t.Fatalf("exec outcome %+v, want cancelled by the user", e.Outcome())
		}
		ns := notices(t, d, w.Branch)
		if len(ns) != 1 || ns[0].Content().Notice.Status != string(execdomain.Cancelled) {
			t.Fatalf("notices %+v, want one cancelled notice", ns)
		}
		if st := endAwait(t, d, in); st != workdomain.Scheduled {
			t.Fatalf("End = %v, want Scheduled for the rerun the stop woke", st)
		}
		again := reclaimAwait(t, d, exec)
		if err := awaitJob(d.Stores, execapp.NewToolExecs(d.Exec), nil, d.Exec).Run(ctx, awaitPayloadOf(w, exec), again.Lease, nil); err != nil {
			t.Fatalf("rerun on the ended call: %v", err)
		}
		if ns := notices(t, d, w.Branch); len(ns) != 1 {
			t.Fatalf("rerun wrote notices: %+v", ns)
		}
		if st := endAwait(t, d, again); st != workdomain.Succeeded {
			t.Fatalf("rerun End = %v, want Succeeded", st)
		}
	})
}

// A completion under a lease another holder took writes nothing.
func TestAwaitLostLease(t *testing.T) {
	t.Parallel()
	both(t, func(t *testing.T, d fx) {
		w, exec, in := awaiting(t, d)
		clearWake(t, d, branchWake(w))
		storetest.TakeOver(t, d.DB, in.Lease.Key, false)
		if err := complete(d, w, exec, in, "exit 0", false); !errors.Is(err, store.ErrLeaseLost) {
			t.Fatalf("completion = %v, want ErrLeaseLost", err)
		}
		if ns := notices(t, d, w.Branch); len(ns) != 0 || wakeQueued(t, d, branchWake(w)) {
			t.Fatalf("lost lease wrote notices %+v or woke the branch", ns)
		}
		if e := execution(t, d, exec); e.IsEnded() {
			t.Fatalf("lost lease ended the exec: %s", e.State())
		}
	})
}

var errAfterFn = errors.New("the Tx failed after its writes")

// failAfter fails every Tx after fn's writes while fail is set, so they
// roll back.
type failAfter struct {
	store.DB
	fail *bool
}

func (f failAfter) InTx(ctx context.Context, fn func(context.Context, store.Tx) error, opts ...store.TxOption) error {
	return f.DB.InTx(ctx, func(ctx context.Context, tx store.Tx) error {
		if err := fn(ctx, tx); err != nil || !*f.fail {
			return err
		}
		return errAfterFn
	}, opts...)
}

// seqOnce fails the first Tx after fn's writes as a stream CAS lost to
// this process's own flush, as a cut racing a flush in flight does.
type seqOnce struct {
	store.DB
	tries *int
}

func (f seqOnce) InTx(ctx context.Context, fn func(context.Context, store.Tx) error, opts ...store.TxOption) error {
	return f.DB.InTx(ctx, func(ctx context.Context, tx store.Tx) error {
		*f.tries++
		if err := fn(ctx, tx); err != nil || *f.tries > 1 {
			return err
		}
		return store.ErrSeqConflict
	}, opts...)
}

// A completion whose cut lost the stream CAS to this process's flush runs
// again once it settled and commits, as every Tx that cuts a stream does.
func TestAwaitCompleteRerunsAfterLostStreamCAS(t *testing.T) {
	t.Parallel()
	both(t, func(t *testing.T, d fx) {
		w, exec, in := awaiting(t, d)
		tries := 0
		s := d.Stores
		s.Tx = seqOnce{d.DB, &tries}
		if err := awaitJob(s, execapp.NewToolExecs(d.Exec), returns("exit 0", false), d.Exec).Run(ctx, awaitPayloadOf(w, exec), in.Lease, nil); err != nil {
			t.Fatalf("completion = %v, want it rerun and committed", err)
		}
		if tries != 2 {
			t.Fatalf("completion ran %d times, want 2", tries)
		}
		if e := execution(t, d, exec); e.State() != execdomain.StateDelivered {
			t.Fatalf("exec %s, want delivered", e.State())
		}
		if ns := notices(t, d, w.Branch); len(ns) != 1 {
			t.Fatalf("notices %+v, want one", ns)
		}
	})
}

// When the completion's Tx fails after the notice is queued, the call's
// end, its notice, the wake and the delivery claim all roll back; the
// redo then writes one notice.
func TestAwaitCompleteIsAtomic(t *testing.T) {
	t.Parallel()
	both(t, func(t *testing.T, d fx) {
		w, exec, in := awaiting(t, d)
		clearWake(t, d, branchWake(w))
		fail := true
		s := d.Stores
		s.Tx = failAfter{d.DB, &fail}
		job := awaitJob(s, execapp.NewToolExecs(d.Exec), returns("exit 0", false), d.Exec)
		if err := job.Run(ctx, awaitPayloadOf(w, exec), in.Lease, nil); !errors.Is(err, errAfterFn) {
			t.Fatalf("completion = %v, want the Tx's failure", err)
		}
		if e := execution(t, d, exec); e.IsEnded() || e.State() == execdomain.StateDelivered {
			t.Fatalf("exec %s after the failed Tx, want it still running", e.State())
		}
		if ns := notices(t, d, w.Branch); len(ns) != 0 || wakeQueued(t, d, branchWake(w)) {
			t.Fatalf("notices %+v or a wake after the failed Tx", ns)
		}
		fail = false
		if err := job.Run(ctx, awaitPayloadOf(w, exec), in.Lease, nil); err != nil {
			t.Fatal(err)
		}
		if ns := notices(t, d, w.Branch); len(ns) != 1 || !wakeQueued(t, d, branchWake(w)) {
			t.Fatalf("notices %+v after the redo, want one and a wake", ns)
		}
		if e := execution(t, d, exec); e.State() != execdomain.StateDelivered || e.Outcome().Status != execdomain.Completed {
			t.Fatalf("exec %s %+v after the redo", e.State(), e.Outcome())
		}
	})
}

// A completion Tx run again (a redo) cuts the call's queued output again:
// the output still queued when the result arrived commits with the end,
// and the completion reports success.
func TestAwaitCompleteRedoKeepsQueuedOutput(t *testing.T) {
	t.Parallel()
	f := &storetest.CommitFault{}
	matrix.Run(t, migrations, func(t *testing.T, db store.DB) {
		d := newDepsWiredBatch(t, db, quiet, nil)
		w, exec, in := awaiting(t, d)
		faulted := false
		await := func(_ context.Context, _ toolrt.AwaitScope, _ tool.Deferred, emit toolrt.Emitter) (toolrt.Outcome, error) {
			if err := emit.Output(exec, []byte("partial\n")); err != nil {
				return toolrt.Outcome{}, err
			}
			f.Arm(errBusy, false, func() { faulted = true })
			return returns("exit 0", false)(ctx, toolrt.AwaitScope{}, tool.Deferred{}, nil)
		}
		if err := awaitJob(d.Stores, execapp.NewToolExecs(d.Exec), await, d.Exec).Run(ctx, awaitPayloadOf(w, exec), in.Lease, nil); err != nil {
			t.Fatalf("completion after a redo = %v, want nil", err)
		}
		if !faulted {
			t.Fatal("the completion's COMMIT was not failed")
		}
		e := execution(t, d, exec)
		if e.State() != execdomain.StateDelivered || e.Outcome().Status != execdomain.Completed {
			t.Fatalf("exec %s %+v, want delivered completed", e.State(), e.Outcome())
		}
		var outputs int
		for _, c := range chunksOf(t, d, exec) {
			if b, ok := decodeOutput(c.Payload); ok && string(b) == "partial\n" {
				outputs++
			}
		}
		if outputs != 1 {
			t.Fatalf("the queued output is in the stream %d times, want once", outputs)
		}
	}, matrix.Fault(f))
}

// The commit is detached from the job's ctx: a stop cancels ctx before the
// killed call's result arrives, and the result still commits under the
// lease, cancelled, since a stop reached the call.
func TestAwaitCommitsAfterCtxEnds(t *testing.T) {
	t.Parallel()
	both(t, func(t *testing.T, d fx) {
		w, exec, in := awaiting(t, d)
		jctx, cancel := context.WithCancelCause(ctx)
		await := func(context.Context, toolrt.AwaitScope, tool.Deferred, toolrt.Emitter) (toolrt.Outcome, error) {
			cancel(execdomain.Stopped(execdomain.StopUser))
			return returns("Stopped by the user.", true)(ctx, toolrt.AwaitScope{}, tool.Deferred{}, nil)
		}
		if err := awaitJob(d.Stores, execapp.NewToolExecs(d.Exec), await, d.Exec).Run(jctx, awaitPayloadOf(w, exec), in.Lease, nil); err != nil {
			t.Fatalf("completion after the ctx ended: %v", err)
		}
		if e := execution(t, d, exec); e.State() != execdomain.StateDelivered || e.Outcome().Status != execdomain.Cancelled {
			t.Fatalf("exec %s %+v, want the killed call's end delivered cancelled", e.State(), e.Outcome())
		}
	})
}

// chunksOf reads exec's durable stream.
func chunksOf(t *testing.T, d fx, exec kernel.ExecID) []execdomain.Chunk {
	t.Helper()
	var cs []execdomain.Chunk
	err := d.DB.InTx(ctx, func(ctx context.Context, tx store.Tx) error {
		var err error
		cs, err = d.ExecStore.Bind(tx).Stream().ReadRange(ctx, exec, 1, 1000)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return cs
}

// decodeOutput is the output a chunk payload holds, if it is an output
// event.
func decodeOutput(payload []byte) ([]byte, bool) {
	var ev runevent.Event
	var s string
	if json.Unmarshal(payload, &ev) != nil || ev.Type != runevent.Custom || ev.Name != execapp.OutputEvent ||
		json.Unmarshal(ev.Value, &s) != nil {
		return nil, false
	}
	return []byte(s), true
}
