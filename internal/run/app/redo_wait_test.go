package app_test

import (
	"context"
	"testing"

	execdomain "github.com/mochyai/mochy/internal/execution/domain"
	"github.com/mochyai/mochy/internal/kernel"
	runapp "github.com/mochyai/mochy/internal/run/app"
	loop "github.com/mochyai/mochy/internal/run/app/loop"
	rundomain "github.com/mochyai/mochy/internal/run/domain"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/storetest"
	"github.com/mochyai/mochy/internal/store/storetest/matrix"
)

func TestChildEndSurvivesCommitRedo(t *testing.T) {
	t.Parallel()
	for _, background := range []bool{false, true} {
		name := "foreground"
		if background {
			name = "background"
		}
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := &storetest.CommitFault{}
			matrix.Run(t, migrations, func(t *testing.T, db store.DB) {
				r := newRig(t, newDepsAs(t, db, nil))
				w := answered(t, r.fx, "1")
				park := delegationPark(t, w.Ref.Run, "c1")
				r.drive = func(loop.DriveInput) (loop.DriveResult, error) { return park, nil }
				r.attempt(t, runapp.Attempt{Run: w.Ref.Run, Lease: w.Ref.Lease})
				child := park.Outcome.Delegations[0].Exec
				if background {
					if err := r.sendNow().TakeOver(t.Context(), p1, w.Branch); err != nil {
						t.Fatal(err)
					}
				}
				run := kernel.RunOf(child)
				lease := r.lease(t, run)
				gen := attemptItem(t, r.fx, w.Ref.Run).WaitGen
				calls := 0
				r.Stores.RunEnded = []runapp.OnRunEnded{func(context.Context, store.Tx, rundomain.RunEnded) error { calls++; return nil }}
				before := f.Failed()
				p := endPlan(t, r.fx, run, lease, rundomain.Completed())
				if err := r.Stores.EndRun(f.Every(t.Context()), p); err != nil {
					t.Fatal(err)
				}
				if calls != 2 || f.Failed() != before+1 {
					t.Fatalf("reactions %d, redo %d", calls, f.Failed()-before)
				}
				ns := notices(t, r.fx, w.Branch)
				if background {
					if len(ns) != 1 || execution(t, r.fx, child).State() != execdomain.StateDelivered {
						t.Fatalf("notices %+v", ns)
					}
				} else if len(ns) != 0 || attemptItem(t, r.fx, w.Ref.Run).WaitGen != gen+1 {
					t.Fatal("foreground child did not wake parent exactly once")
				}
				if err := r.Stores.EndRun(t.Context(), p); err != nil {
					t.Fatal(err)
				}
				if calls != 2 || len(notices(t, r.fx, w.Branch)) != len(ns) {
					t.Fatal("replay repeated child end effects")
				}
			}, matrix.Fault(f))
		})
	}
}
