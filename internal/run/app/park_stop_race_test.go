package app_test

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"

	execapp "github.com/mochyai/mochy/internal/execution/app"
	execdomain "github.com/mochyai/mochy/internal/execution/domain"
	"github.com/mochyai/mochy/internal/kernel"
	runapp "github.com/mochyai/mochy/internal/run/app"
	loop "github.com/mochyai/mochy/internal/run/app/loop"
	rundomain "github.com/mochyai/mochy/internal/run/domain"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/storetest"
	"github.com/mochyai/mochy/internal/store/storetest/matrix"
)

// A parent's park admits its children while a user stop cancels the
// parent on another pool. Whichever commits first, no child outlives the
// ended parent: each is either never admitted or ended cancelled by the
// parent's cascade.
func TestParkAdmitRacesParentStop(t *testing.T) {
	t.Parallel()
	var redos storetest.Redos
	procs := pgProcesses(t, 2, &redos)
	r, peer := procs[0], procs[1]
	for i := range 50 {
		w := answered(t, r.fx, fmt.Sprintf("ps%d", i))
		park := delegationPark(t, w.Ref.Run, "a", "b", "c")
		r.drive = func(loop.DriveInput) (loop.DriveResult, error) { return park, nil }
		var attemptErr, stopErr error
		var wg sync.WaitGroup
		wg.Go(func() {
			_, attemptErr = r.attempts().RunAttempt(t.Context(), runapp.Attempt{Run: w.Ref.Run, Owner: owner, Lease: w.Ref.Lease})
		})
		wg.Go(func() {
			_, stopErr = peer.Exec.Cancel(t.Context(), execapp.CancelCmd{Owner: owner, ID: w.Exec, Reason: execdomain.UserStop})
		})
		wg.Wait()
		if attemptErr != nil || stopErr != nil {
			t.Fatalf("round %d: park %v, stop %v", i, attemptErr, stopErr)
		}
		if !r.run(t, w.Ref.Run).Ended() {
			if err := r.EndRun(t.Context(), endPlan(t, r.fx, w.Ref.Run, w.Ref.Lease, rundomain.Stopped())); err != nil {
				t.Fatal(err)
			}
		}
		wantChildrenCascaded(t, r, park, fmt.Sprintf("round %d", i))
	}
	if redos.Counts().Deadlock != 0 {
		t.Fatalf("deadlocks %+v", redos.Counts())
	}
}

// wantChildrenCascaded fails unless each child the park named is either
// never admitted or ended cancelled by its parent's end.
func wantChildrenCascaded(t *testing.T, r *rig, park loop.DriveResult, at string) {
	t.Helper()
	for _, d := range park.Outcome.Delegations {
		child, err := r.Runs.Get(t.Context(), kernel.RunOf(d.Exec))
		if errors.Is(err, rundomain.ErrRunNotFound) {
			continue
		}
		if err != nil || !child.Ended() || child.Outcome.Status != execdomain.Cancelled {
			t.Fatalf("%s: child %+v, %v", at, child, err)
		}
		if reason := execution(t, r.fx, d.Exec).CancelReason(); reason != execdomain.ParentCascade {
			t.Fatalf("%s: child cancel reason %s", at, reason)
		}
	}
}

// Both orders of the race above, one after the other: a park that commits
// before the stop leaves live children for the parent's end to cancel; a
// park after it admits none.
func TestParentEndCancelsItsChildrenInEveryOrder(t *testing.T) {
	t.Parallel()
	for _, order := range []string{"park then stop", "stop then park"} {
		t.Run(order, func(t *testing.T) {
			t.Parallel()
			matrix.Run(t, migrations, func(t *testing.T, db store.DB) {
				// The work hooks end the children a stopped parent voids.
				r := newRig(t, newDepsWired(t, db))
				w := answered(t, r.fx, "ordered")
				park := delegationPark(t, w.Ref.Run, "a", "b", "c")
				r.drive = func(loop.DriveInput) (loop.DriveResult, error) { return park, nil }
				attempt := func() {
					if _, err := r.attempts().RunAttempt(t.Context(), runapp.Attempt{Run: w.Ref.Run, Owner: owner, Lease: w.Ref.Lease}); err != nil {
						t.Fatalf("park: %v", err)
					}
				}
				stop := func() {
					if _, err := r.Exec.Cancel(t.Context(), execapp.CancelCmd{Owner: owner, ID: w.Exec, Reason: execdomain.UserStop}); err != nil {
						t.Fatalf("stop: %v", err)
					}
				}
				if order == "park then stop" {
					attempt()
					stop()
				} else {
					stop()
					attempt()
				}
				if !r.run(t, w.Ref.Run).Ended() {
					if err := r.EndRun(t.Context(), endPlan(t, r.fx, w.Ref.Run, w.Ref.Lease, rundomain.Stopped())); err != nil {
						t.Fatal(err)
					}
				}
				wantChildrenCascaded(t, r, park, order)
			})
		})
	}
}

// unwatched runs an attempt no stop reaches through its ctx, as when the
// stop commits on another process before its hint arrives.
type unwatched struct{}

func (unwatched) Watch(ctx context.Context, _ kernel.ExecID, _ kernel.OwnerID) (context.Context, func()) {
	return ctx, func() {}
}

// A parent stopped between its drive and its park, its ctx still live,
// admits no child, foreground or background, and waits: the stop woke its
// item, whose next attempt ends the run stopped.
func TestStoppingParentParkAdmitsNoChild(t *testing.T) {
	t.Parallel()
	matrix.Run(t, migrations, func(t *testing.T, db store.DB) {
		r := newRig(t, newDepsWired(t, db))
		w := answered(t, r.fx, "stopping")
		park := delegationPark(t, w.Ref.Run, "fg", "bg")
		bg, err := runapp.EncodeIntent(runapp.DelegationIntent{Task: "watch", Title: "Watch", Background: true})
		if err != nil {
			t.Fatal(err)
		}
		park.Outcome.Delegations[1].Intent = bg
		r.drive = func(loop.DriveInput) (loop.DriveResult, error) {
			_, err := r.Exec.Cancel(t.Context(), execapp.CancelCmd{Owner: owner, ID: w.Exec, Reason: execdomain.UserStop})
			return park, err
		}
		deps := r.attemptDeps()
		deps.Stops = unwatched{}
		before := attemptItem(t, r.fx, w.Ref.Run).WaitGen
		res, err := runapp.NewAttempts(deps).RunAttempt(t.Context(), runapp.Attempt{Run: w.Ref.Run, Owner: owner, Lease: w.Ref.Lease, WaitGen: int64(before)})
		if err != nil || res.Kind != runapp.ResultWait {
			t.Fatalf("stopping park = %+v, %v; want a wait", res, err)
		}
		for _, d := range park.Outcome.Delegations {
			if e := execution(t, r.fx, d.Exec); e != nil {
				t.Fatalf("stopping parent admitted child %s (%s)", d.Exec, e.Kind())
			}
			if _, err := r.Runs.Get(t.Context(), kernel.RunOf(d.Exec)); !errors.Is(err, rundomain.ErrRunNotFound) {
				t.Fatalf("child run %s: %v, want none", d.Exec, err)
			}
		}
		if after := attemptItem(t, r.fx, w.Ref.Run).WaitGen; after <= before {
			t.Fatalf("parent WaitGen = %d, want woken past %d", after, before)
		}
		res, err = runapp.NewAttempts(deps).RunAttempt(t.Context(), runapp.Attempt{Run: w.Ref.Run, Owner: owner, Lease: w.Ref.Lease})
		if err != nil || res.Kind != runapp.ResultDone {
			t.Fatalf("next attempt = %+v, %v; want the run ended", res, err)
		}
		if status, o := runStatus(t, r.fx, w.Ref.Run); status != runapp.StatusEnded || o.Status != execdomain.Cancelled {
			t.Fatalf("run %s %+v, want ended cancelled", status, o)
		}
	})
}

// A foreground child of a stopped run, before the stop reaches it, admits
// no child of its own: no background sub-agent starts under a stopped
// tree. The stopped run's end then ends the child cancelled.
func TestChildOfStoppingRunAdmitsNoChild(t *testing.T) {
	t.Parallel()
	matrix.Run(t, migrations, func(t *testing.T, db store.DB) {
		r := newRig(t, newDepsWired(t, db))
		w := answered(t, r.fx, "stopped-tree")
		park := delegationPark(t, w.Ref.Run, "fg")
		r.drive = func(loop.DriveInput) (loop.DriveResult, error) { return park, nil }
		if res := r.attempt(t, runapp.Attempt{Run: w.Ref.Run, Owner: owner, Lease: w.Ref.Lease}); res.Kind != runapp.ResultWait {
			t.Fatalf("parent park = %+v", res)
		}
		if _, err := r.Exec.Cancel(t.Context(), execapp.CancelCmd{Owner: owner, ID: w.Exec, Reason: execdomain.UserStop}); err != nil {
			t.Fatal(err)
		}
		child := kernel.RunOf(park.Outcome.Delegations[0].Exec)
		nested := delegationPark(t, child, "bg")
		bg, err := runapp.EncodeIntent(runapp.DelegationIntent{Task: "watch", Title: "Watch", Background: true})
		if err != nil {
			t.Fatal(err)
		}
		nested.Outcome.Delegations[0].Intent = bg
		r.drive = func(loop.DriveInput) (loop.DriveResult, error) { return nested, nil }
		childLease := r.lease(t, child)
		if res := r.attempt(t, runapp.Attempt{Run: child, Owner: owner, Lease: childLease}); res.Kind != runapp.ResultWait {
			t.Fatalf("child park = %+v", res)
		}
		grandchild := nested.Outcome.Delegations[0].Exec
		if e := execution(t, r.fx, grandchild); e != nil {
			t.Fatalf("child under a stopped run admitted %s (%s, %s)", grandchild, e.Kind(), e.Delivery())
		}
		r.drive = drivesDone
		if res := r.attempt(t, runapp.Attempt{Run: w.Ref.Run, Owner: owner, Lease: w.Ref.Lease}); res.Kind != runapp.ResultDone {
			t.Fatalf("stopped parent = %+v, want ended", res)
		}
		if res := r.attempt(t, runapp.Attempt{Run: child, Owner: owner, Lease: childLease}); res.Kind != runapp.ResultDone {
			t.Fatalf("cascaded child = %+v, want ended", res)
		}
		wantChildrenCascaded(t, r, park, "child")
		if e := execution(t, r.fx, grandchild); e != nil {
			t.Fatalf("grandchild %s admitted after the cascade", grandchild)
		}
	})
}
