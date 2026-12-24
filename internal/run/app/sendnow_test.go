package app_test

import (
	"testing"

	execdomain "github.com/mochyai/mochy/internal/execution/domain"
	inboxdomain "github.com/mochyai/mochy/internal/inbox/domain"
	"github.com/mochyai/mochy/internal/kernel"
	runapp "github.com/mochyai/mochy/internal/run/app"
	loop "github.com/mochyai/mochy/internal/run/app/loop"
	workdomain "github.com/mochyai/mochy/internal/work/domain"
)

// sendNowCase is the branch a send-now case sends on: its run (empty on an
// idle branch), the run's question when it waits on one, its delegated
// child when it waits on one, and the attempt item's wait generation
// before the send.
type sendNowCase struct {
	branch kernel.BranchID
	run    kernel.RunID
	q      func() inboxdomain.Question
	child  kernel.ExecID
	gen    workdomain.WaitGen
}

// Send-now never changes the run's state: it queues the message, moves
// the foreground delegations to the background and supersedes the
// questions, and wakes the run's item only when it did either.
func TestSendNow(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name      string
		setup     func(t *testing.T, r *rig) sendNowCase
		woken     bool
		supersede bool
	}{
		{"idle branch sends", func(t *testing.T, r *rig) sendNowCase {
			return sendNowCase{branch: r.idle(t, "1").Branch}
		}, false, false},
		{"fresh run only queues", func(t *testing.T, r *rig) sendNowCase {
			out, _ := r.admitOn(t, "k1")
			return sendNowCase{branch: out.Branch, run: out.Run}
		}, false, false},
		{"waiting on a question supersedes and wakes", func(t *testing.T, r *rig) sendNowCase {
			w, _, res := parked(t, r.fx)
			return sendNowCase{branch: w.Branch, run: w.Ref.Run,
				q: func() inboxdomain.Question { q, _ := question(t, r.fx, w, res); return q }}
		}, true, true},
		{"waiting on a delegation backgrounds and wakes", func(t *testing.T, r *rig) sendNowCase {
			w := answered(t, r.fx, "1")
			park := delegationPark(t, w.Ref.Run, "c1")
			r.drive = func(loop.DriveInput) (loop.DriveResult, error) { return park, nil }
			r.attempt(t, runapp.Attempt{Run: w.Ref.Run, Lease: w.Ref.Lease})
			return sendNowCase{branch: w.Branch, run: w.Ref.Run, child: park.Outcome.Delegations[0].Exec}
		}, true, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			oneRig(t, func(t *testing.T, r *rig) {
				c := tt.setup(t, r)
				if c.run != "" {
					c.gen = attemptItem(t, r.fx, c.run).WaitGen
				}
				before := r.runCount(t)
				out, err := r.sendNow().Do(ctx, p1, runapp.SendInput{Branch: c.branch, Key: "now", Message: text("stop, do this")})
				if err != nil {
					t.Fatal(err)
				}
				if c.run == "" {
					if out.Queued || r.runCount(t) != before+1 || r.run(t, out.Run).State != execdomain.StateLive {
						t.Fatalf("idle send-now must admit: %+v", out)
					}
					return
				}
				s := r.run(t, c.run)
				if out.Run != c.run || s.State != execdomain.StateLive || !out.Queued || r.pendingTurns(t, c.branch) == 0 {
					t.Fatalf("out = %+v, run = %+v, pending %d", out, s, r.pendingTurns(t, c.branch))
				}
				if tt.supersede && concluded(t, r.fx, c.q()).Kind != inboxdomain.OutcomeSuperseded {
					t.Fatal("question not superseded")
				}
				if woken := attemptItem(t, r.fx, c.run).WaitGen > c.gen; woken != tt.woken {
					t.Fatalf("parent attempt woken %t, want %t", woken, tt.woken)
				}
				if c.child != "" && execution(t, r.fx, c.child).Delivery() != execdomain.Background {
					t.Fatal("delegation still in the foreground")
				}
			})
		})
	}
}

// TakeOver (PATCH deliver=now on a busy branch): a run waiting on a
// question has it superseded and no message queued; an idle branch is
// left to its wake.
func TestSendNowTakeOver(t *testing.T) {
	t.Parallel()
	oneRig(t, func(t *testing.T, r *rig) {
		u := r.sendNow()
		idle := r.idle(t, "0")
		if err := u.TakeOver(ctx, p1, idle.Branch); err != nil {
			t.Fatalf("idle branch: %v", err)
		}
		w, _, res := parked(t, r.fx)
		pending := r.pendingTurns(t, w.Branch)
		if err := u.TakeOver(ctx, p1, w.Branch); err != nil {
			t.Fatal(err)
		}
		q, _ := question(t, r.fx, w, res)
		if o := concluded(t, r.fx, q); o.Kind != inboxdomain.OutcomeSuperseded || r.pendingTurns(t, w.Branch) != pending {
			t.Fatalf("question %+v, %d pending", o, r.pendingTurns(t, w.Branch))
		}
		if s := r.run(t, w.Ref.Run); s.State != execdomain.StateLive {
			t.Fatalf("run %s, want live", s.State)
		}
		if err := u.TakeOver(ctx, kernel.Principal{Owner: "o2"}, w.Branch); err == nil {
			t.Fatal("someone else took over the run")
		}
	})
}
