package app_test

import (
	"bytes"
	"context"
	"errors"
	"testing"
	"time"

	agentdomain "github.com/mochyai/mochy/internal/agent/domain"
	"github.com/mochyai/mochy/internal/kernel"
	runapp "github.com/mochyai/mochy/internal/run/app"
	loop "github.com/mochyai/mochy/internal/run/app/loop"
	"github.com/mochyai/mochy/internal/run/domain"
	ldomain "github.com/mochyai/mochy/internal/run/domain/loop"
)

// queued queues key's text on b as a pending turn, as the old inbox route
// does, and returns the branch's wake job.
func (r *rig) queued(t *testing.T, b kernel.BranchID, key string) runapp.WakeJob {
	t.Helper()
	_, err := r.admission().Send(ctx, p1, runapp.SendInput{Branch: b, Key: domain.AdmitKey(key), Message: text(key), Queue: true})
	if err != nil {
		t.Fatal(err)
	}
	return runapp.WakeJob{Kind: runapp.WakeBranch, Owner: owner, Branch: b}
}

func TestWakeOnFacts(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name    string
		active  bool
		pending bool
		deleted bool
		want    int // new runs after the wake
	}{
		{"idle with items admits", false, true, false, 1},
		{"busy absorbs", true, true, false, 0},
		{"nothing waiting", false, false, false, 0},
		{"deleted branch", false, true, true, 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			oneRig(t, func(t *testing.T, r *rig) {
				b := r.idle(t, "1").Branch
				if tt.active {
					r.send(t, b, "busy")
				}
				job := runapp.WakeJob{Kind: runapp.WakeBranch, Owner: owner, Branch: b}
				if tt.pending {
					job = r.queued(t, b, "q1")
				}
				if tt.deleted {
					r.deleteBranch(t, b)
				}
				before := r.runCount(t)
				u := r.wakes()
				for range 2 { // a retried item replays instead of admitting twice
					if err := u.WakeOnFacts(ctx, job, "item1"); err != nil {
						t.Fatal(err)
					}
				}
				if got := r.runCount(t) - before; got != tt.want {
					t.Fatalf("new runs = %d, want %d", got, tt.want)
				}
				if last, err := r.Runs.Last(ctx, b); tt.want == 1 && (err != nil || last.Kind != domain.KindWake) {
					t.Fatalf("wake run = %+v, %v", last, err)
				}
			})
		})
	}
}

// Port of TestInboxFailedWakeRunDoesNotRewake (the cases where the wake run
// claimed nothing): a wake run that fails before claiming does not wake the
// branch again; an item queued after its admission does.
func TestWakeFailedRunDoesNotRewake(t *testing.T) {
	t.Parallel()
	for _, newer := range []bool{false, true} {
		oneRig(t, func(t *testing.T, r *rig) {
			b := r.idle(t, "1").Branch
			job := r.queued(t, b, "q1")
			before := r.runCount(t)
			if err := r.wakes().WakeOnFacts(ctx, job, "item1"); err != nil || r.runCount(t) != before+1 {
				t.Fatalf("first wake: %d runs, %v", r.runCount(t)-before, err)
			}
			last, err := r.Runs.Last(ctx, b)
			if err != nil {
				t.Fatal(err)
			}
			r.drive = func(loop.DriveInput) (loop.DriveResult, error) { return ended(ldomain.OutcomeFailed), nil }
			// The wake run's attempt takes the writer key; its end lets the
			// key go, as work.End does.
			lease := steal(t, r.fx, kernel.WriterKey(b), "")
			r.attempt(t, runapp.Attempt{Run: last.ID, Lease: lease})
			release(t, r.fx, lease)
			want := 1
			if newer {
				r.queued(t, b, "q2")
				want = 2
			}
			if err := r.wakes().WakeOnFacts(ctx, job, "item2"); err != nil || r.runCount(t)-before != want {
				t.Fatalf("newer %t: %d runs after the failed wake run, %v; want %d", newer, r.runCount(t)-before, err, want)
			}
		})
	}
}

// Port of TestInboxRunConfigSnapshot (wake half): a pending receipt's
// config wins over an earlier run's.
func TestWakeConfig(t *testing.T) {
	t.Parallel()
	oneRig(t, func(t *testing.T, r *rig) {
		b := r.idle(t, "1").Branch
		r.config = domain.ConfigSnapshot{Body: snapshot("receipt"), Mode: agentdomain.ModeChat, FgWindow: time.Second}
		job := r.queued(t, b, "q1")
		if err := r.wakes().WakeOnFacts(ctx, job, "item1"); err != nil {
			t.Fatal(err)
		}
		last, err := r.Runs.Last(ctx, b)
		if err != nil || !bytes.Equal(last.Config.Body, snapshot("receipt")) || last.Config.Mode != agentdomain.ModeChat {
			t.Fatalf("wake config = %+v, %v; want the receipt's", last.Config, err)
		}
	})
}

// A message queued on a busy branch carries the config its request
// resolved (commits-5#23), as an admitted run would: the wake run that
// delivers it starts with it.
func TestQueuedSendCarriesConfig(t *testing.T) {
	t.Parallel()
	oneRig(t, func(t *testing.T, r *rig) {
		b := r.idle(t, "1").Branch
		r.config = domain.ConfigSnapshot{Body: snapshot("queued"), Mode: agentdomain.ModeAgent, FgWindow: time.Minute}
		if out := r.send(t, b, "k2"); out.Queued {
			t.Fatalf("send on an idle branch = %+v", out)
		}
		out := r.send(t, b, "k3")
		if !out.Queued {
			t.Fatalf("send on a busy branch = %+v", out)
		}
		items, err := r.Stores.Inbox.Pending(ctx, b)
		if err != nil || len(items) == 0 || items[0].Config() == nil {
			t.Fatalf("pending items %v, %v", items, err)
		}
		got, _, err := domain.DecodeTurnConfig(items[0].Config())
		if err != nil || !bytes.Equal(got.Body, snapshot("queued")) {
			t.Fatalf("queued config = %+v, %v", got, err)
		}
	})
}

// A wake job is merged per branch.
func TestWakeDedupeKey(t *testing.T) {
	t.Parallel()
	if (runapp.WakeJob{Kind: runapp.WakeBranch, Branch: "b1"}).DedupeKey() != "wake:branch:b1" {
		t.Fatal("dedupe key")
	}
}

// countingRuns counts the run reads a wake makes.
type countingRuns struct {
	runapp.RunStore
	n int
}

func (c *countingRuns) Active(ctx context.Context, b kernel.BranchID) (*domain.Record, error) {
	c.n++
	return c.RunStore.Active(ctx, b)
}

func (c *countingRuns) Last(ctx context.Context, b kernel.BranchID) (*domain.Record, error) {
	c.n++
	return c.RunStore.Last(ctx, b)
}

// A wake with nothing pending on the branch decides WakeNone from the
// inbox alone and reads no runs; with items pending it reads them.
func TestWakeOnFactsReadsRunsOnlyWhenPending(t *testing.T) {
	t.Parallel()
	for _, pending := range []bool{false, true} {
		oneRig(t, func(t *testing.T, r *rig) {
			b := r.idle(t, "1").Branch
			job := runapp.WakeJob{Kind: runapp.WakeBranch, Owner: owner, Branch: b}
			if pending {
				job = r.queued(t, b, "q1")
			}
			runs := &countingRuns{RunStore: r.Runs}
			u := runapp.NewWakes(runapp.NewAdmission(runs, r.Stores.Conversation, r, r.Stores, ownKeys{}, textOnly{}), r.Stores.Inbox)
			if err := u.WakeOnFacts(ctx, job, "item1"); err != nil {
				t.Fatal(err)
			}
			if (runs.n > 0) != pending {
				t.Fatalf("pending %t: %d run reads", pending, runs.n)
			}
		})
	}
}

// Port of the continue cases of chat rows 32 and 37: the branch tail
// decides, and a rejection takes no slot.
func TestContinueRun(t *testing.T) {
	t.Parallel()
	oneRig(t, func(t *testing.T, r *rig) {
		answered := r.idle(t, "1")
		before := r.runCount(t)
		if _, err := r.admission().ContinueRun(ctx, p1, answered.Branch, "c1"); !errors.Is(err, domain.ErrNotContinuable) ||
			r.runCount(t) != before {
			t.Fatalf("complete text tail: %v, %d runs", err, r.runCount(t)-before)
		}
		user := r.failedTurn(t, "2")
		out, err := r.admission().ContinueRun(ctx, p1, user.Branch, "c2")
		if err != nil || r.run(t, out.Run).Kind != domain.KindContinue {
			t.Fatalf("user tail: %+v, %v", out, err)
		}
		before = r.runCount(t)
		if _, err := r.admission().ContinueRun(ctx, p1, user.Branch, "c3"); !errors.Is(err, domain.ErrSlotBusy) || r.runCount(t) != before {
			t.Fatalf("busy: %v, %d runs", err, r.runCount(t)-before)
		}
	})
}
