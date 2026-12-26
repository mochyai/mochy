package app_test

import (
	"slices"
	"testing"
	"time"

	execdomain "github.com/mochyai/mochy/internal/execution/domain"
	"github.com/mochyai/mochy/internal/kernel"
	runapp "github.com/mochyai/mochy/internal/run/app"
	loop "github.com/mochyai/mochy/internal/run/app/loop"
	"github.com/mochyai/mochy/internal/testkit/logicalclock"
)

// The foreground window counts from the child's start as the store stamped
// it, whatever the clock of the process that attempts the parent reads.
// Before the deadline, a clock an hour behind or a nanosecond short moves
// nothing and the park wakes the run again no later than the deadline, and
// after the store's now. From the deadline on, an attempt moves the child
// once with the auto-background receipt, and an attempt after it moves
// nothing.
func TestForegroundWindowIsCountedFromTheChildsStart(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name  string
		skew  time.Duration // the attempt clock, from the deadline
		moved bool
	}{
		{"an hour before", -time.Hour, false},
		{"a nanosecond before", -time.Nanosecond, false},
		{"at the deadline", 0, true},
		{"an hour after", time.Hour, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			oneRig(t, func(t *testing.T, r *rig) {
				w := answered(t, r.fx, "1")
				parent, lease := w.Ref.Run, w.Ref.Lease
				park := delegationPark(t, parent, "c1")
				childExec := park.Outcome.Delegations[0].Exec
				var seen []loop.DriveInput
				r.drive = func(in loop.DriveInput) (loop.DriveResult, error) { seen = append(seen, in); return park, nil }
				first := runapp.NewAttempts(withClock(r.attemptDeps(), logicalclock.New(time.Now())))
				if res, err := first.RunAttempt(ctx, runapp.Attempt{Run: parent, Lease: lease}); err != nil || res.Kind != runapp.ResultWait {
					t.Fatalf("park = %+v, %v", res, err)
				}
				deadline := execution(t, r.fx, childExec).StartedAt().Add(r.run(t, parent).Config.FgWindow)
				clk := logicalclock.New(deadline.Add(c.skew))
				a := runapp.NewAttempts(withClock(r.attemptDeps(), clk))
				attempt := func() runapp.AttemptResult {
					t.Helper()
					seen = nil
					res, err := a.RunAttempt(ctx, runapp.Attempt{Run: parent, Lease: lease})
					if err != nil {
						t.Fatal(err)
					}
					return res
				}
				res := attempt()
				if res.Kind != runapp.ResultWait || len(seen) != 1 {
					t.Fatalf("attempt at %v = %+v with %d drives, want a wait after one", clk.Now(), res, len(seen))
				}
				moved := execution(t, r.fx, childExec).Delivery() == execdomain.Background
				if !c.moved {
					if moved || len(seen[0].Spec.AutoBackground) != 0 || !res.Next.After(clk.Now()) || res.Next.After(deadline) {
						t.Fatalf("before the deadline: moved %v, auto-backgrounded %v, Next %v, want nothing moved and Next in (%v, %v]",
							moved, seen[0].Spec.AutoBackground, res.Next, clk.Now(), deadline)
					}
					return
				}
				if got := seen[0].Spec.AutoBackground; !moved || !slices.Equal(got, []kernel.ExecID{childExec}) {
					t.Fatalf("from the deadline: moved %v, auto-backgrounded %v, want [%s]", moved, got, childExec)
				}
				if attempt(); len(seen[0].Spec.AutoBackground) != 0 {
					t.Fatalf("a second attempt auto-backgrounded %v again", seen[0].Spec.AutoBackground)
				}
			})
		})
	}
}

// A park wakes the run at the earliest deadline among its foreground
// children: a child admitted by a later round, with a later deadline of its
// own, does not push the wake past the deadline of the one admitted first.
func TestParkWakesAtTheEarliestForegroundDeadline(t *testing.T) {
	t.Parallel()
	oneRig(t, func(t *testing.T, r *rig) {
		w := answered(t, r.fx, "1")
		parent, lease := w.Ref.Run, w.Ref.Lease
		first := delegationPark(t, parent, "c1")
		r.drive = func(loop.DriveInput) (loop.DriveResult, error) { return first, nil }
		if res, err := runapp.NewAttempts(withClock(r.attemptDeps(), logicalclock.New(time.Now()))).RunAttempt(ctx, runapp.Attempt{Run: parent, Lease: lease}); err != nil || res.Kind != runapp.ResultWait {
			t.Fatalf("park = %+v, %v", res, err)
		}
		window := r.run(t, parent).Config.FgWindow
		earliest := execution(t, r.fx, first.Outcome.Delegations[0].Exec).StartedAt().Add(window)
		clk := logicalclock.New(earliest.Add(-window / 2))
		second := delegationPark(t, parent, "c1", "c2")
		r.drive = func(loop.DriveInput) (loop.DriveResult, error) { return second, nil }
		res, err := runapp.NewAttempts(withClock(r.attemptDeps(), clk)).RunAttempt(ctx, runapp.Attempt{Run: parent, Lease: lease})
		if err != nil || res.Kind != runapp.ResultWait {
			t.Fatalf("second park = %+v, %v", res, err)
		}
		if c2 := execution(t, r.fx, second.Outcome.Delegations[1].Exec); c2 == nil || c2.Delivery() != execdomain.Foreground {
			t.Fatalf("the second round's child = %+v, want a foreground execution", c2)
		}
		if !res.Next.After(clk.Now()) || res.Next.After(earliest) {
			t.Fatalf("park Next = %v at %v, want in (now, %v]: the first child's deadline, not the later child's %v", res.Next, clk.Now(), earliest, clk.Now().Add(window))
		}
	})
}
