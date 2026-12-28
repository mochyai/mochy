package app_test

import (
	"testing"
	"time"

	executiondata "github.com/mochyai/mochy/internal/execution/data"
	execdomain "github.com/mochyai/mochy/internal/execution/domain"
	execworker "github.com/mochyai/mochy/internal/execution/worker"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/kernel/wallclock"
	runapp "github.com/mochyai/mochy/internal/run/app"
	rundomain "github.com/mochyai/mochy/internal/run/domain"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/storetest/matrix"
	usageworker "github.com/mochyai/mochy/internal/usage/worker"
	workapp "github.com/mochyai/mochy/internal/work/app"
	workdata "github.com/mochyai/mochy/internal/work/data"
	workdomain "github.com/mochyai/mochy/internal/work/domain"
)

// newDepsWired is one process whose work store runs the AttemptEnd hooks
// and the run.attempt give-up hook, as host wires them.
func newDepsWired(t *testing.T, db store.DB) fx {
	return newDepsWiredBatch(t, db, executiondata.BatchOptions{}, nil)
}

// newDepsWiredBatch is newDepsWired with its batcher on bo and, when wrap
// is set, the give-up hook wrapped by it.
func newDepsWiredBatch(t *testing.T, db store.DB, bo executiondata.BatchOptions, wrap func(workapp.TerminalHook) workapp.TerminalHook) fx {
	t.Helper()
	clk := wallclock.Clock{}
	ws := workdata.New(db, workdata.Options{Kinds: kinds})
	d := newFx(t, db, clk, ws, bo)
	// host's chain: execution/worker's and usage/worker's exported hooks.
	ends := []workapp.AttemptEndHook{
		execworker.AttemptEnd(d.Exec, d.ExecStore),
		usageworker.AttemptEnd,
	}
	ws.RegisterAttemptEnd(ends...)
	ws.RegisterOwnAttemptEnd(runapp.KindAttempt, workapp.Chain(ends...))
	term := giveUpHook(d)
	if wrap != nil {
		term = wrap(term)
	}
	ws.RegisterTerminal(runapp.KindAttempt, term)
	return d
}

// An attempt that ran out of time on its last retry ends its run's root
// timed_out (feature 执行记录与终态状态映射, old biz/execution.go:233)
// through the run's give-up, which writes the failure entry; the run's
// outcome is its root's, a failure to run's rules, as the old RunStatusOf
// mapped timed_out.
func TestTimedOutAttemptEndsExecutionTimedOut(t *testing.T) {
	t.Parallel()
	matrix.Run(t, migrations, func(t *testing.T, db store.DB) {
		d := newDepsWired(t, db)
		w, in := claimed(t, d, "1", time.Minute)
		round(t, d, &w)
		s, _ := kinds(runapp.KindAttempt)
		state := workdomain.Scheduled
		for n := 0; state != workdomain.Dead; n++ {
			if n > s.MaxAttempts {
				t.Fatalf("still %v after %d timeouts", state, n)
			}
			if n > 0 {
				in = claimAt(t, d, w.Ref.Run, time.Now().Add(time.Hour))
			}
			var err error
			if state, err = d.Work.End(ctx, in.No, in.Lease, workdomain.Outcome{Kind: workdomain.OutcomeTimedOut}, time.Now(), s); err != nil {
				t.Fatal(err)
			}
		}
		if e := execution(t, d, rootExec(t, d, w)); e.Outcome().Status != execdomain.TimedOut {
			t.Fatalf("root %+v, want timed_out", e.Outcome())
		}
		if status, o := runStatus(t, d, w.Ref.Run); status != runapp.StatusEnded || o.Status != execdomain.TimedOut || !rundomain.IsFailure(*o) {
			t.Fatalf("run %s %+v, want ended failed", status, o)
		}
		if n := len(entries(t, d, w.Branch, w.Expected)); n != 3 {
			t.Fatalf("%d closing entries, want two interrupted results and failure", n)
		}
	})
}

// claimAt claims run's run.attempt item as of now, past its backoff.
func claimAt(t *testing.T, d fx, run kernel.RunID, now time.Time) workapp.AttemptInput {
	t.Helper()
	it, _, err := d.Work.Get(ctx, workapp.RefKey(runapp.KindAttempt, workdomain.DedupeKey(run)))
	if err != nil {
		t.Fatal(err)
	}
	s, _ := kinds(runapp.KindAttempt)
	in, err := acquireItem(t, d.DB, d.Work, it, now, s)
	if err != nil {
		t.Fatal(err)
	}
	return in
}
