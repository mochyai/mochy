package wiretest

import (
	"context"
	"errors"
	"fmt"
	execapp "github.com/mochyai/mochy/internal/execution/app"
	execjob "github.com/mochyai/mochy/internal/execution/job"
	"github.com/mochyai/mochy/internal/host/wire"
	"github.com/mochyai/mochy/internal/kernel"
	runapp "github.com/mochyai/mochy/internal/run/app"
	runworker "github.com/mochyai/mochy/internal/run/worker"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/query"
	"github.com/mochyai/mochy/internal/store/storetest"
	"github.com/mochyai/mochy/internal/store/storetest/matrix"
	"github.com/mochyai/mochy/internal/testkit/logicalclock"
	workapp "github.com/mochyai/mochy/internal/work/app"
	workdata "github.com/mochyai/mochy/internal/work/data"
	workdomain "github.com/mochyai/mochy/internal/work/domain"
	"testing"
	"time"
)

// blockingJobs holds run.attempt and execution.purge open until release closes or
// their ctx ends, recording the ctx's cause.
type blockingJobs struct {
	jobsFake
	started chan struct{}
	release chan runapp.AttemptResult
	cause   chan error
}

func newBlockingJobs() *blockingJobs {
	return &blockingJobs{started: make(chan struct{}, 1), release: make(chan runapp.AttemptResult, 1), cause: make(chan error, 1)}
}

func (j *blockingJobs) hold(ctx context.Context) (runapp.AttemptResult, error) {
	j.started <- struct{}{}
	select {
	case r := <-j.release:
		j.cause <- nil
		return r, nil
	case <-ctx.Done():
		j.cause <- context.Cause(ctx)
		return runapp.AttemptResult{}, ctx.Err()
	}
}

func (j *blockingJobs) RunAttempt(ctx context.Context, _ runapp.Attempt) (runapp.AttemptResult, error) {
	return j.hold(ctx)
}

func (j *blockingJobs) PurgeEnded(ctx context.Context, _ time.Time, _ int) (execapp.Purged, error) {
	_, err := j.hold(ctx)
	return execapp.Purged{}, err
}

func (j *blockingJobs) jobs() wire.Jobs {
	js := j.jobsFake.jobs()
	js.Attempts, js.Purger, js.Clock = j, j, logicalclock.New(time.Now())
	return js
}

// rig is a work store whose kinds are the wire table over jobs, with
// run.attempt's give-up recorded in giveUps.
type rig struct {
	db      store.DB
	reg     *workapp.Registry
	w       *workdata.Store
	clock   *logicalclock.Clock
	giveUps *jobsFake
}

func newRig(t *testing.T, db store.DB, j wire.Jobs) *rig {
	t.Helper()
	r := &rig{db: db, reg: registry(t, j), clock: logicalclock.New(time.Now()), giveUps: &jobsFake{}}
	giveUp := runworker.GiveUpHandler(r.giveUps)
	r.w = workdata.New(db, workdata.Options{Kinds: r.reg.Spec,
		Terminal: map[workdomain.KindName]workapp.TerminalHook{
			runapp.KindAttempt: func(ctx context.Context, _ store.Tx, it workdomain.Item, _ workdomain.ItemTerminated, l kernel.LeaseRef) error {
				return giveUp(ctx, it.Payload(), l, runapp.EndScope{})
			},
		}})
	return r
}

func (r *rig) enqueue(t *testing.T, kind workdomain.KindName, payload []byte) workdomain.ItemID {
	t.Helper()
	var id workdomain.ItemID
	err := r.db.InTx(t.Context(), func(ctx context.Context, tx store.Tx) (err error) {
		id, _, err = workapp.NewQueue(r.w, r.clock).EnqueueTx(ctx, tx,
			workapp.EnqueueReq{Kind: kind, Key: workdomain.DedupeKey(payload), Payload: payload})
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return id
}

// acquire claims id as this process, as work's claim loop does: the item's
// FenceKey is Held until the test ends; held is the Hold's ctx.
func (r *rig) acquire(t *testing.T, id workdomain.ItemID) (in workapp.AttemptInput, held context.Context) {
	t.Helper()
	it := r.item(t, id)
	s, _ := r.reg.Spec(it.Kind())
	held, done := r.db.Process().Hold(context.WithoutCancel(t.Context()), it.FenceKey())
	t.Cleanup(done)
	in, err := r.w.Acquire(held, id, r.clock.Now(), s)
	if err != nil {
		t.Fatalf("acquire %s: %v", id, err)
	}
	return in, held
}

// crash leaves in's attempt to a process that died, as when its holder
// crashed: the next claim takes the item over.
func (r *rig) crash(t *testing.T, in workapp.AttemptInput) {
	t.Helper()
	gone := storetest.Crash(t, r.db, in.Lease.Key)
	err := r.db.InTx(t.Context(), func(_ context.Context, tx store.Tx) error {
		_, err := query.Of(tx).Exec(`UPDATE work_items SET holder = ? WHERE id = ?`, gone, string(in.ItemID))
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
}

func (r *rig) item(t *testing.T, id workdomain.ItemID) *workdomain.Item {
	t.Helper()
	it, _, err := r.w.Get(t.Context(), workapp.RefID(id))
	if err != nil {
		t.Fatal(err)
	}
	return &it
}

// run runs one attempt of id through work's RunAttempt in the background.
func (r *rig) run(t *testing.T, p *workapp.Process, id workdomain.ItemID) <-chan struct{} {
	t.Helper()
	in, held := r.acquire(t, id)
	reg, err := r.reg.Lookup(in.Kind)
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		workapp.RunAttempt{Items: r.w, Clock: r.clock, Process: p}.Do(held, in, reg)
	}()
	return done
}

func attemptPayload(t *testing.T) []byte {
	t.Helper()
	b, err := runapp.EncodeAttempt(runapp.AttemptPayload{Run: "r1", Exec: "x1", Branch: "b1"})
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func waitDone(t *testing.T, done <-chan struct{}) {
	t.Helper()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("attempt did not end")
	}
}

// TestAttemptHasNoOverallTimeout: with a fake clock, a run.attempt that
// runs past 2h is not cancelled (the old agentRunPolicy has no Timeout),
// while a deadline-shaped kind still times out at 30s.
func TestAttemptHasNoOverallTimeout(t *testing.T) {
	t.Parallel()
	matrix.Run(t, wire.Migrations(), func(t *testing.T, db store.DB) {
		for _, c := range []struct {
			kind    workdomain.KindName
			payload []byte
			advance time.Duration
			cause   error
		}{
			{runapp.KindAttempt, attemptPayload(t), 3 * time.Hour, nil},
			{execjob.PurgeKind, execjob.PurgePayload(time.Now()), 31 * time.Second, workapp.ErrTimedOut},
		} {
			t.Run(string(c.kind), func(t *testing.T) {
				j := newBlockingJobs()
				r := newRig(t, db, j.jobs())
				id := r.enqueue(t, c.kind, c.payload)
				done := r.run(t, workapp.NewProcess(db.Process(), workapp.Options{}), id)
				<-j.started
				r.clock.AdvanceTo(r.clock.Now().Add(c.advance))
				if c.cause == nil {
					select {
					case err := <-j.cause:
						t.Fatalf("attempt cancelled past %v: %v", c.advance, err)
					case <-time.After(200 * time.Millisecond):
					}
					j.release <- runapp.AttemptResult{Kind: runapp.ResultDone}
				}
				waitDone(t, done)
				if got := <-j.cause; !errors.Is(got, c.cause) {
					t.Errorf("cause = %v, want %v", got, c.cause)
				}
				if c.cause == nil && r.item(t, id).State() != workdomain.Succeeded {
					t.Errorf("state %v, want Succeeded", r.item(t, id).State())
				}
			})
		}
	})
}

// TestBusinessErrorEndsRunWithoutRetry: a run.attempt handler error ends
// the item Dead after one attempt, which gives the run up (Failed).
func TestBusinessErrorEndsRunWithoutRetry(t *testing.T) {
	t.Parallel()
	matrix.Run(t, wire.Migrations(), func(t *testing.T, db store.DB) {
		r := newRig(t, db, (&jobsFake{err: errBoom}).jobs())
		id := r.enqueue(t, runapp.KindAttempt, attemptPayload(t))
		waitDone(t, r.run(t, workapp.NewProcess(db.Process(), workapp.Options{}), id))
		item, recs, err := r.w.Get(t.Context(), workapp.RefID(id))
		if err != nil {
			t.Fatal(err)
		}
		if it := &item; it.State() != workdomain.Dead || len(recs) != 1 || it.Snapshot().Failures != 0 {
			t.Fatalf("state %v after %d attempts, failures %d; want Dead after 1 without a retry",
				it.State(), len(recs), it.Snapshot().Failures)
		}
		if len(r.giveUps.calls) != 1 || r.giveUps.calls[0] != "giveup r1" {
			t.Errorf("give-ups = %q, want the run given up once", r.giveUps.calls)
		}
	})
}

// TestStoreFaultRetriesTheAttempt: a run.attempt whose database writes
// failed past InTx's redo budget spends one retry instead of giving the
// run up; the next attempt finishes it.
func TestStoreFaultRetriesTheAttempt(t *testing.T) {
	t.Parallel()
	matrix.Run(t, wire.Migrations(), func(t *testing.T, db store.DB) {
		j := &jobsFake{err: fmt.Errorf("end run: %w", store.ErrRetryable), result: runapp.AttemptResult{Kind: runapp.ResultDone}}
		r := newRig(t, db, j.jobs())
		id := r.enqueue(t, runapp.KindAttempt, attemptPayload(t))
		p := workapp.NewProcess(db.Process(), workapp.Options{})
		waitDone(t, r.run(t, p, id))
		it := r.item(t, id)
		if it.State() != workdomain.Scheduled || it.Snapshot().Failures != 1 || len(r.giveUps.calls) != 0 {
			t.Fatalf("state %v failures %d give-ups %q, want Scheduled with one retry spent and the run kept",
				it.State(), it.Snapshot().Failures, r.giveUps.calls)
		}
		j.err = nil
		r.clock.AdvanceTo(it.Due())
		waitDone(t, r.run(t, p, id))
		if st := r.item(t, id).State(); st != workdomain.Succeeded || len(r.giveUps.calls) != 0 {
			t.Fatalf("state %v give-ups %q, want Succeeded", st, r.giveUps.calls)
		}
	})
}

// TestHolderDeathRetriedThenInterrupted (03-business-tests-execution rows
// 21, 89): each dead holder is one retry; the first takeover holds retry
// 1, and the death past MaxAttempts 3 ends the item Dead, which gives the
// run up instead of claiming it a fifth time.
func TestHolderDeathRetriedThenInterrupted(t *testing.T) {
	t.Parallel()
	matrix.Run(t, wire.Migrations(), func(t *testing.T, db store.DB) {
		r := newRig(t, db, (&jobsFake{}).jobs())
		id := r.enqueue(t, runapp.KindAttempt, attemptPayload(t))
		in, _ := r.acquire(t, id)
		for n := 1; n <= 3; n++ {
			r.crash(t, in)
			in, _ = r.acquire(t, id)
			if got := r.item(t, id).Snapshot().Failures; got != n {
				t.Fatalf("after %d deaths the item holds retry %d", n, got)
			}
		}
		r.crash(t, in)
		s, _ := r.reg.Spec(runapp.KindAttempt)
		held, done := db.Process().Hold(t.Context(), in.Lease.Key)
		defer done()
		if _, err := r.w.Acquire(held, id, r.clock.Now(), s); !errors.Is(err, workdomain.ErrTerminal) {
			t.Fatalf("claim after the 4th death: err = %v, want ErrTerminal", err)
		}
		if st := r.item(t, id).State(); st != workdomain.Dead {
			t.Fatalf("state %v, want Dead", st)
		}
		if len(r.giveUps.calls) != 1 {
			t.Errorf("give-ups = %q, want one", r.giveUps.calls)
		}
	})
}

// TestDrainYieldKeepsRetryZero: when the drain stays in budget, an
// attempt that yields at a committed boundary within SIGTERM's grace is
// Yielded and queued again with retry 0.
func TestDrainYieldKeepsRetryZero(t *testing.T) {
	t.Parallel()
	matrix.Run(t, wire.Migrations(), func(t *testing.T, db store.DB) {
		j := newBlockingJobs()
		r := newRig(t, db, j.jobs())
		id := r.enqueue(t, runapp.KindAttempt, attemptPayload(t))
		p := workapp.NewProcess(db.Process(), workapp.Options{})
		done := r.run(t, p, id)
		<-j.started
		forced := make(chan int, 1)
		go func() { forced <- workapp.Drain{Process: p}.Do(t.Context(), 10*time.Second) }()
		j.release <- runapp.AttemptResult{Kind: runapp.ResultRetry} // the run yields on the drain
		waitDone(t, done)
		if n := <-forced; n != 0 {
			t.Fatalf("drain forced %d attempts, want 0", n)
		}
		it := r.item(t, id)
		if it.State() != workdomain.Scheduled || it.Snapshot().Failures != 0 {
			t.Fatalf("state %v retry %d, want Scheduled with retry 0", it.State(), it.Snapshot().Failures)
		}
	})
}
