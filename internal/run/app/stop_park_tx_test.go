package app_test

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	execapp "github.com/mochyai/mochy/internal/execution/app"
	execdomain "github.com/mochyai/mochy/internal/execution/domain"
	inboxdomain "github.com/mochyai/mochy/internal/inbox/domain"
	"github.com/mochyai/mochy/internal/kernel"
	runapp "github.com/mochyai/mochy/internal/run/app"
	loop "github.com/mochyai/mochy/internal/run/app/loop"
	loopdomain "github.com/mochyai/mochy/internal/run/domain/loop"
	runworker "github.com/mochyai/mochy/internal/run/worker"
	"github.com/mochyai/mochy/internal/store"
	storeapp "github.com/mochyai/mochy/internal/store/app"
	"github.com/mochyai/mochy/internal/store/query"
	"github.com/mochyai/mochy/internal/store/storetest/matrix"
	workapp "github.com/mochyai/mochy/internal/work/app"
	workdomain "github.com/mochyai/mochy/internal/work/domain"
)

// parkStage is where, in the Txs a parked parent's attempt opens to admit
// its children, the user's stop reaches the attempt.
type parkStage int

const (
	// stopWhileDriving is the control: the stop reaches the loop, which
	// ends the run stopped by its own rule, with no park involved.
	stopWhileDriving parkStage = iota
	// stopBeforeTx: as the first Tx of the park begins.
	stopBeforeTx
	// stopInTx: as the fenced admit Tx runs its first statement.
	stopInTx
	// stopAtCommit: as the fenced admit Tx commits.
	stopAtCommit
)

// leaseShareSQL opens every fenced Tx: of the park's Txs only the admit Tx
// is fenced by the attempt's lease.
const leaseShareSQL = "SELECT key, holder, gen FROM store_leases"

// parkStop delivers one stop at its stage, in the goroutine that runs the
// attempt. Armed once the loop has parked, it fires on the first Tx
// boundary at its stage.
type parkStop struct {
	stage parkStage
	fire  func()
	armed atomic.Bool
}

func (s *parkStop) reach(at parkStage) {
	if s != nil && s.stage == at && s.armed.CompareAndSwap(true, false) {
		s.fire()
	}
}

type parkStopKey struct{}

// stopOf is the stop the ctx carries, nil for any Tx not under it: a
// batcher, a lease renewal or the stop's own Tx.
func stopOf(ctx context.Context) *parkStop {
	s, _ := ctx.Value(parkStopKey{}).(*parkStop)
	return s
}

// parkEngine hands the Txs begun under a ctx that carries a parkStop to
// parkTx.
type parkEngine struct{ inner storeapp.Engine }

func wrapPark(e storeapp.Engine) storeapp.Engine { return parkEngine{e} }

func (e parkEngine) Begin(ctx context.Context) (storeapp.EngineTx, error) {
	s := stopOf(ctx)
	s.reach(stopBeforeTx)
	tx, err := e.inner.Begin(ctx)
	if err != nil {
		return nil, err
	}
	return &parkTx{EngineTx: tx, stop: s}, nil
}

func (e parkEngine) BeginRead(ctx context.Context) (storeapp.EngineTx, error) {
	return e.inner.BeginRead(ctx)
}
func (e parkEngine) Engine() store.Engine { return e.inner.Engine() }
func (e parkEngine) Close() error         { return e.inner.Close() }

type parkTx struct {
	storeapp.EngineTx
	stop   *parkStop
	fenced bool
}

func (t *parkTx) Query(sql string, args ...any) (query.Rows, error) {
	if strings.HasPrefix(sql, leaseShareSQL) {
		t.fenced = true
		t.stop.reach(stopInTx)
	}
	return t.EngineTx.Query(sql, args...)
}

func (t *parkTx) Commit() error {
	if t.fenced {
		t.stop.reach(stopAtCommit)
	}
	return t.EngineTx.Commit()
}

// claimedAnswered admits run id, claims its attempt item and commits one
// assistant round: a parent the loop can park.
func claimedAnswered(t *testing.T, d fx, id string) (loop.Write, workapp.AttemptInput) {
	t.Helper()
	w, in := claimed(t, d, id, time.Minute)
	open(t, d, w)
	c := writes(d)
	if _, err := c.ClaimInputs(ctx, w, loopdomain.ClaimPlan{Items: pending(t, d, w.Branch, inboxdomain.RoundBoundary)}, nil, nil); err != nil {
		t.Fatal(err)
	}
	res, err := c.CommitRound(ctx, w, assistant(w, "a"+id))
	if err != nil {
		t.Fatal(err)
	}
	w.Expected = res.Head
	return w, in
}

// attemptHandler is run.attempt's registered handler over a.
func attemptHandler(t *testing.T, d fx, a *runapp.Attempts) workapp.Handler {
	t.Helper()
	for _, reg := range runworker.Kinds(a, runapp.NewWakes(nil, nil), nil, d.Clock) {
		if reg.Name == runapp.KindAttempt {
			return reg.Handler
		}
	}
	t.Fatal("run.attempt is not registered")
	return nil
}

// A user stop reaches a parked parent's attempt in memory before its
// record commits: the stop's own Tx waits behind a lock or is redone after
// a deadlock, as it does on PG when the work item and the root execution
// are locked in opposite order. Wherever in the Txs that admit the
// children the stop lands, the run ends stopped, exactly as when the loop
// is stopped at any other moment: cancelled for the user's stop, its
// attempt item succeeded, no child left running. Without a record of the
// stop (unrecorded) the attempt alone knows it was stopped.
func TestUserStopAtParkTxEndsRunStopped(t *testing.T) {
	t.Parallel()
	const rounds = 10
	for _, c := range []struct {
		name     string
		stage    parkStage
		recorded bool
	}{
		{"recorded while the loop drives", stopWhileDriving, true},
		{"unrecorded while the loop drives", stopWhileDriving, false},
		{"recorded before the first Tx", stopBeforeTx, true},
		{"unrecorded before the first Tx", stopBeforeTx, false},
		{"unrecorded in the admit Tx", stopInTx, false},
		{"unrecorded at the admit commit", stopAtCommit, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			matrix.Run(t, migrations, func(t *testing.T, db store.DB) {
				r := newRig(t, newDepsWired(t, db))
				for i := range rounds {
					stopsAtPark(t, r, c.stage, c.recorded, fmt.Sprintf("%d", i))
				}
			}, matrix.Wrap(wrapPark))
		})
	}
}

// stopsAtPark runs one parent through the real handler and work end, and
// stops it at stage of its park.
func stopsAtPark(t *testing.T, r *rig, stage parkStage, recorded bool, id string) {
	t.Helper()
	w, in := claimedAnswered(t, r.fx, id)
	park := delegationPark(t, w.Ref.Run, "a", "b")
	root := kernel.ExecOf(w.Ref.Run)
	var stopErr error
	fired := false
	stop := &parkStop{stage: stage}
	stop.fire = func() {
		fired = true
		c := context.Background()
		if !recorded {
			var cancel context.CancelFunc
			c, cancel = context.WithCancel(c)
			cancel()
		}
		_, stopErr = r.Exec.Cancel(c, execapp.CancelCmd{Owner: owner, ID: root, Reason: execdomain.UserStop})
	}
	deps := r.attemptDeps()
	deps.Drive = func(context.Context, loop.DriveInput) (loop.DriveResult, error) {
		if stage == stopWhileDriving {
			stop.fire()
			return loop.DriveResult{Kind: loop.Stopped}, nil
		}
		stop.armed.Store(true)
		return park, nil
	}
	out := attemptHandler(t, r.fx, runapp.NewAttempts(deps)).Handle(context.WithValue(ctx, parkStopKey{}, stop), in)
	s, err := kinds(runapp.KindAttempt)
	if err != nil {
		t.Fatal(err)
	}
	// The run end already ended an attempt that stopped the run; its item
	// then has no attempt left for work's End to close.
	if _, err := r.Work.End(ctx, in.No, in.Lease, out, time.Now(), s); err != nil &&
		!errors.Is(err, workdomain.ErrStaleAttempt) && !errors.Is(err, store.ErrLeaseLost) {
		t.Fatalf("round %s: work End: %v", id, err)
	}
	if !fired {
		t.Fatalf("round %s: the stop never reached its stage", id)
	}
	if recorded && stopErr != nil || !recorded && !errors.Is(stopErr, context.Canceled) {
		t.Fatalf("round %s: stop recorded=%v returned %v", id, recorded, stopErr)
	}
	status, o := runStatus(t, r.fx, w.Ref.Run)
	if status != runapp.StatusEnded || o.Status != execdomain.Cancelled || o.Reason != string(execdomain.UserStop) {
		t.Fatalf("round %s: run %s %+v, want ended cancelled by the user's stop", id, status, o)
	}
	// A recorded stop wakes the running item, so work reruns it and the
	// rerun finds the run ended; with no record nothing woke it.
	wantItem := workdomain.Succeeded
	if recorded {
		wantItem = workdomain.Scheduled
	}
	if st := itemOf(t, r.fx, in).State; st != wantItem {
		t.Fatalf("round %s: attempt item %v, want %v", id, st, wantItem)
	}
	wantChildrenCascaded(t, r, park, "round "+id)
}
