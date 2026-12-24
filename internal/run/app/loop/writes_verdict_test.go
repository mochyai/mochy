package loop_test

import (
	"errors"
	"fmt"
	"testing"

	execdomain "github.com/mochyai/mochy/internal/execution/domain"
	loopapp "github.com/mochyai/mochy/internal/run/app/loop"
	loopdomain "github.com/mochyai/mochy/internal/run/domain/loop"
)

// stopFrom records a user stop of w's run through process b's store.
// A stop written through the other process's store before the first tool
// result: RecordResults on the holder writes nothing and returns ErrStop;
// the stop's own cancelled close is accepted (code:execution#40).
func TestResultsAfterStopRecordedElsewhereAreNotCommitted(t *testing.T) {
	t.Parallel()
	twoProcs(t, func(t *testing.T, a, b fx) {
		w, _ := claimed(t, a, "1")
		rs := adopted(t, a, &w, 1)
		stopFrom(t, b, w, execdomain.UserStop)

		rs[0].Effect, rs[0].Node = loopapp.EffectEnd, result(w, rs[0], "deployed", false)
		h, err := writes(a).RecordResults(ctx, w, rs)
		if !errors.Is(err, execdomain.ErrStopped) {
			t.Fatalf("RecordResults after a stop elsewhere = %+v, %v; want ErrStop", h, err)
		}
		if got := entries(t, a, w.Branch, w.Expected); len(got) != 0 {
			t.Fatalf("refused results wrote %d entries", len(got))
		}
		if e := execution(t, a, rs[0].Exec); e.IsEnded() {
			t.Fatalf("refused result ended the exec: %+v", e.Outcome())
		}

		rs[0].Cancelled, rs[0].Node = true, result(w, rs[0], loopdomain.TextCancelled, true)
		if h, err = writes(a).RecordResults(ctx, w, rs); err != nil || h.Head == w.Expected {
			t.Fatalf("cancelled close = %+v, %v", h, err)
		}
		if got := entries(t, a, w.Branch, w.Expected); len(got) != 1 {
			t.Fatalf("cancelled close wrote %d entries, want 1", len(got))
		}
	})
}

// Under a recorded stop CommitRound commits the round and returns its head
// with ErrStop; without one it returns no error.
func TestCommitRoundUnderStop(t *testing.T) {
	t.Parallel()
	for _, stopped := range []bool{false, true} {
		twoProcs(t, func(t *testing.T, a, b fx) {
			w, _ := claimed(t, a, "1")
			open(t, a, w)
			if stopped {
				stopFrom(t, b, w, execdomain.UserStop)
			}
			res, err := writes(a).CommitRound(ctx, w, assistant(w, "a1"))
			h := res.Head
			if stopped != errors.Is(err, execdomain.ErrStopped) || (!stopped && err != nil) {
				t.Fatalf("stopped=%v: CommitRound = %v", stopped, err)
			}
			if h == w.Expected || head(t, a, w.Branch) != h {
				t.Fatalf("stopped=%v: head %d, branch %d, was %d; the round must commit", stopped, h, head(t, a, w.Branch), w.Expected)
			}
		})
	}
}

// A parent cascade is a recorded stop as well: the run's results are
// refused all the same.
func TestCascadeStopRefusesResults(t *testing.T) {
	t.Parallel()
	twoProcs(t, func(t *testing.T, a, b fx) {
		w, _ := claimed(t, a, "1")
		rs := adopted(t, a, &w, 1)
		stopFrom(t, b, w, execdomain.ParentCascade)
		rs[0].Effect, rs[0].Node = loopapp.EffectEnd, result(w, rs[0], "deployed", false)
		if _, err := writes(a).RecordResults(ctx, w, rs); !errors.Is(err, execdomain.ErrStopped) {
			t.Fatalf("RecordResults = %v, want ErrStop", err)
		}
	})
}

// The StopWatch's re-read and the round committer of one attempt touch
// the same execution row; running them together must never fail either
// (on PG a lock-order mismatch shows up as 40P01).
func TestStopReadAlongsideCommits(t *testing.T) {
	t.Parallel()
	both(t, func(t *testing.T, d fx) {
		w, _ := claimed(t, d, "1")
		open(t, d, w)
		root := rootExec(t, d, w)
		c := writes(d)
		done := make(chan error, 1)
		stop := make(chan struct{})
		go func() {
			for {
				select {
				case <-stop:
					done <- nil
					return
				default:
				}
				if _, err := d.Exec.Stopping(ctx, root); err != nil {
					done <- err
					return
				}
			}
		}()
		for i := range 40 {
			res, err := c.CommitRound(ctx, w, assistant(w, fmt.Sprintf("a%d", i)))
			h := res.Head
			if err != nil {
				close(stop)
				t.Fatalf("CommitRound %d: %v", i, err)
			}
			w.Expected = h
		}
		close(stop)
		if err := <-done; err != nil {
			t.Fatalf("Stopping: %v", err)
		}
	})
}
