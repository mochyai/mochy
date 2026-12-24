package app_test

import (
	"errors"
	"testing"
	"time"

	inboxdomain "github.com/mochyai/mochy/internal/inbox/domain"
	runapp "github.com/mochyai/mochy/internal/run/app"
	"github.com/mochyai/mochy/internal/run/domain"
	loopdomain "github.com/mochyai/mochy/internal/run/domain/loop"
	"github.com/mochyai/mochy/internal/store"
	workapp "github.com/mochyai/mochy/internal/work/app"
	workdomain "github.com/mochyai/mochy/internal/work/domain"
)

// TestSendAfterRunEndAdmits: a run's end commits and its attempt's own
// work End has not run yet (the attempt is still returning). A turn sent
// now, after the list already shows the run ended, starts a run at once:
// the run end's Tx ended the work item and let the writer key go, as the
// old system's single commit of a run's Task end and its run end did. The
// late work End finds its attempt superseded and changes nothing.
func TestSendAfterRunEndAdmits(t *testing.T) {
	t.Parallel()
	rigs(t, func(t *testing.T, r *rig) {
		w, in := claimed(t, r.fx, "1", time.Minute)
		open(t, r.fx, w)
		c := writes(r.fx)
		got, err := c.ClaimInputs(ctx, w, loopdomain.ClaimPlan{Items: pending(t, r.fx, w.Branch, inboxdomain.RoundBoundary)}, nil, nil)
		if err != nil {
			t.Fatal(err)
		}
		w.Expected = got.Head
		res, err := c.CommitRound(ctx, w, assistant(w, "a1"))
		if err != nil {
			t.Fatal(err)
		}
		w.Expected = res.Head
		if err := r.EndRun(ctx, endPlan(t, r.fx, w.Ref.Run, in.Lease, domain.Completed())); err != nil {
			t.Fatal(err)
		}
		before := r.runCount(t)
		out := r.send(t, w.Branch, "k2")
		if out.Queued || r.runCount(t) != before+1 {
			t.Fatalf("send after the run end = %+v, %d new runs; want a run admitted", out, r.runCount(t)-before)
		}
		s, _ := kinds(runapp.KindAttempt)
		_, err = r.Work.End(ctx, in.No, in.Lease, workdomain.Outcome{Kind: workdomain.OutcomeSucceeded}, time.Now(), s)
		if !errors.Is(err, workdomain.ErrStaleAttempt) && !errors.Is(err, store.ErrLeaseLost) {
			t.Fatalf("late work End = %v; want superseded (the attempt work logs as already ended)", err)
		}
		it, _, err := r.Work.Get(ctx, workapp.RefID(in.ItemID))
		if err != nil || it.State() != workdomain.Succeeded {
			t.Fatalf("item %v, %v; want Succeeded", it.State(), err)
		}
	})
}
