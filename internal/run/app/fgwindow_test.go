package app_test

import (
	"sync"
	"testing"
	"time"

	execdomain "github.com/mochyai/mochy/internal/execution/domain"
	"github.com/mochyai/mochy/internal/kernel"
	runapp "github.com/mochyai/mochy/internal/run/app"
	loop "github.com/mochyai/mochy/internal/run/app/loop"
	"github.com/mochyai/mochy/internal/testkit/logicalclock"
)

// TestForegroundDeadlineMovesChildToBackground (the old 2-minute
// auto-background restored): a parked parent waits until its foreground
// child's started_at + fg_window; the attempt at that time moves the child
// to the background and drives on with the auto-background receipt, and
// the child's own end then reaches the parent's branch as one TaskNotice.
func TestForegroundDeadlineMovesChildToBackground(t *testing.T) {
	t.Parallel()
	oneRig(t, func(t *testing.T, r *rig) {
		clk := logicalclock.New(time.Now())
		w := answered(t, r.fx, "1")
		parent, lease := w.Ref.Run, w.Ref.Lease
		park := delegationPark(t, parent, "c1")
		childExec := park.Outcome.Delegations[0].Exec
		var seen []loop.DriveInput
		r.drive = func(in loop.DriveInput) (loop.DriveResult, error) {
			seen = append(seen, in)
			return park, nil
		}
		a := runapp.NewAttempts(withClock(r.attemptDeps(), clk))
		res, err := a.RunAttempt(ctx, runapp.Attempt{Run: parent, Lease: lease})
		if err != nil || res.Kind != runapp.ResultWait {
			t.Fatalf("park = %+v, %v", res, err)
		}
		if res.Next.IsZero() || res.Next.Before(clk.Now().Add(time.Minute-time.Second)) {
			t.Fatalf("park Next = %v, want about now + the 1m window", res.Next)
		}

		// Before the window the attempt changes nothing.
		clk.AdvanceTo(clk.Now().Add(30 * time.Second))
		if _, err := a.RunAttempt(ctx, runapp.Attempt{Run: parent, Lease: lease}); err != nil {
			t.Fatal(err)
		}
		if execution(t, r.fx, childExec).Delivery() != execdomain.Foreground {
			t.Fatal("moved before the window")
		}

		clk.AdvanceTo(clk.Now().Add(time.Minute))
		r.drive = func(in loop.DriveInput) (loop.DriveResult, error) { seen = append(seen, in); return drivesDone(in) }
		if res, err := a.RunAttempt(ctx, runapp.Attempt{Run: parent, Lease: lease}); err != nil || res.Kind != runapp.ResultDone {
			t.Fatalf("attempt past the window = %+v, %v", res, err)
		}
		if execution(t, r.fx, childExec).Delivery() != execdomain.Background {
			t.Fatal("child still in the foreground past its window")
		}
		last := seen[len(seen)-1].Spec
		if len(last.AutoBackground) != 1 || last.AutoBackground[0] != childExec {
			t.Fatalf("drive saw auto-backgrounded %v, want [%s]", last.AutoBackground, childExec)
		}

		// The child goes on alone; its end is one notice on the parent's branch.
		child := r.run(t, kernel.RunOf(childExec))
		r.drive = drivesDone
		if res := r.attempt(t, runapp.Attempt{Run: child.ID, Lease: r.lease(t, child.ID)}); res.Kind != runapp.ResultDone {
			t.Fatalf("child = %+v", res)
		}
		if ns := notices(t, r.fx, w.Branch); len(ns) != 1 {
			t.Fatalf("parent branch notices %d, want 1", len(ns))
		}
	})
}

// Ports the deadline half of TestWaitDeadlineAndSendNowRaceChildEnd (the
// send-now half is TestSendNowBackgroundRacesChildEnd): the parent's
// attempt past its child's window races the child's own end. The child's
// result is delivered once: as one notice when the move won, to the parent
// with no notice when the end won.
func TestForegroundDeadlineRacesChildEnd(t *testing.T) {
	t.Parallel()
	for i := range 10 {
		rigs(t, func(t *testing.T, r *rig) {
			clk := logicalclock.New(time.Now())
			w := answered(t, r.fx, "1")
			parent, lease := w.Ref.Run, w.Ref.Lease
			park := delegationPark(t, parent, "c1")
			childExec := park.Outcome.Delegations[0].Exec
			r.drive = func(loop.DriveInput) (loop.DriveResult, error) { return park, nil }
			a := runapp.NewAttempts(withClock(r.attemptDeps(), clk))
			if res, err := a.RunAttempt(ctx, runapp.Attempt{Run: parent, Lease: lease}); err != nil || res.Kind != runapp.ResultWait {
				t.Fatalf("round %d: park = %+v, %v", i, res, err)
			}
			child := r.run(t, kernel.RunOf(childExec))
			childLease := r.lease(t, child.ID)
			clk.AdvanceTo(clk.Now().Add(2 * time.Minute))
			r.drive = drivesDone
			var parentErr, childErr error
			var wg sync.WaitGroup
			wg.Go(func() { _, parentErr = a.RunAttempt(ctx, runapp.Attempt{Run: parent, Lease: lease}) })
			wg.Go(func() { _, childErr = r.attempts().RunAttempt(ctx, runapp.Attempt{Run: child.ID, Lease: childLease}) })
			wg.Wait()
			if parentErr != nil || childErr != nil {
				t.Fatalf("round %d: parent %v, child %v", i, parentErr, childErr)
			}
			e := execution(t, r.fx, childExec)
			if !e.IsEnded() {
				t.Fatalf("round %d: child %s, want ended", i, e.State())
			}
			// The rig's drive is a stub, so a foreground child's result is
			// left for the parent's loop to claim; a moved one is the inbox's.
			ns := notices(t, r.fx, w.Branch)
			switch e.Delivery() {
			case execdomain.Background:
				if len(ns) != 1 || e.State() != execdomain.StateDelivered || e.Route() != execdomain.ToInbox {
					t.Fatalf("round %d: moved child %s via %s with %d notices, want one", i, e.State(), e.Route(), len(ns))
				}
			default:
				if len(ns) != 0 || e.State() == execdomain.StateDelivered {
					t.Fatalf("round %d: foreground child %s with %d notices, want its result left for the parent", i, e.State(), len(ns))
				}
			}
		})
	}
}

func withClock(d runapp.AttemptsDeps, c kernel.Clock) runapp.AttemptsDeps {
	d.Clock = c
	return d
}
