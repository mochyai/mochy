package app_test

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	convdomain "github.com/mochyai/mochy/internal/conversation/domain"
	execdomain "github.com/mochyai/mochy/internal/execution/domain"
	inboxdomain "github.com/mochyai/mochy/internal/inbox/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/msg/wire"
	runapp "github.com/mochyai/mochy/internal/run/app"
	"github.com/mochyai/mochy/internal/run/domain"
	"github.com/mochyai/mochy/internal/store"
)

type afterLastRead struct {
	runapp.RunStore
	after func()
}

func (r afterLastRead) Last(ctx context.Context, b kernel.BranchID) (*domain.Record, error) {
	last, err := r.RunStore.Last(ctx, b)
	if err == nil {
		r.after()
	}
	return last, err
}

func TestContinueKeyRaceAfterBusySlot(t *testing.T) {
	t.Parallel()
	for _, change := range []bool{false, true} {
		t.Run(fmt.Sprintf("switchChannel=%t", change), func(t *testing.T) {
			t.Parallel()
			rigs(t, func(t *testing.T, r *rig) {
				b := r.idle(t, "initial").Branch
				active := r.send(t, b, "active")
				before := r.runCount(t)
				in := runapp.ContinueInput{Branch: b, Key: "continue"}
				var winner runapp.AdmitOutput
				reads := 0
				runs := afterLastRead{r.Runs, func() {
					reads++
					switch reads {
					case 1:
						// The first attempt saw a busy slot. Free it for the retry.
						lease := r.lease(t, active.Run)
						if err := r.EndRun(ctx, endPlan(t, r.fx, active.Run, lease, domain.Failed("internal_error"))); err != nil {
							t.Fatal(err)
						}
					case 2:
						// Another request commits after the retry's reads, before its write.
						var err error
						winner, err = r.admission().ContinueWith(ctx, p1, in)
						if err != nil {
							t.Fatal(err)
						}
					}
				}}
				a := runapp.NewAdmission(runs, r.Stores.Conversation, r, r.Stores, ownKeys{}, textOnly{})
				retry := in
				retry.SwitchChannel = change
				out, err := a.ContinueWith(ctx, p1, retry)
				if reads != 2 || winner.Run == "" || winner.Replayed || r.runCount(t) != before+1 {
					t.Fatalf("reads=%d winner=%+v runs added=%d", reads, winner, r.runCount(t)-before)
				}
				if change {
					if !errors.Is(err, domain.ErrIdempotencyConflict) {
						t.Fatalf("changed request: got %v, want idempotency conflict", err)
					}
					return
				}
				winner.Replayed = true
				if err != nil || out != winner {
					t.Fatalf("got %+v, %v; want %+v", out, err, winner)
				}
			})
		})
	}
}

func TestSendAdmitsOneRunPerBranch(t *testing.T) {
	t.Parallel()
	rigs(t, func(t *testing.T, r *rig) {
		const n = 8
		b := r.idle(t, "1").Branch
		before := r.runCount(t)
		// Every first-pass Send reads the branch idle before any commits.
		var barrier sync.WaitGroup
		barrier.Add(n)
		var calls atomic.Int32
		r.resolve = func() {
			if calls.Add(1) <= n {
				barrier.Done()
				barrier.Wait()
			}
		}
		a := r.admission()
		outs := make([]runapp.AdmitOutput, n)
		errs := make([]error, n)
		var wg sync.WaitGroup
		for i := range n {
			wg.Add(1)
			go func() {
				defer wg.Done()
				key := domain.AdmitKey(fmt.Sprintf("k%d", i))
				outs[i], errs[i] = a.Send(ctx, p1, runapp.SendInput{Branch: b, Key: key, Message: text("hi")})
			}()
		}
		wg.Wait()
		admitted := 0
		for i := range n {
			if errs[i] != nil {
				t.Fatalf("send %d: %v", i, errs[i])
			}
			if !outs[i].Queued {
				admitted++
			}
		}
		// The admitted run's message went into history, the rest
		// to the inbox.
		runs, inbox := r.runCount(t)-before, r.pendingTurns(t, b)
		if admitted != 1 || runs != 1 || inbox != n-1 {
			t.Fatalf("admitted %d, runs %d, inbox %d; want 1, 1, %d", admitted, runs, inbox, n-1)
		}
		if got := userTexts(t, r.fx, b); len(got) != 2 || got[1] != "hi" {
			t.Fatalf("history users %q, want the admitted message after the first", got)
		}
	})
}

func TestSend(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name    string
		setup   func(t *testing.T, r *rig, b kernel.BranchID)
		in      runapp.SendInput
		queued  bool
		replay  bool
		err     error
		deleted bool
	}{
		{"idle admits", nil, runapp.SendInput{Key: "k1", Message: text("a")}, false, false, nil, false},
		{"same key replays", sendKey("k1"), runapp.SendInput{Key: "k1", Message: text("k1")}, false, true, nil, false},
		{"same key other message", sendKey("k1"), runapp.SendInput{Key: "k1", Message: text("x")}, false, false, domain.ErrIdempotencyConflict, false},
		{"busy queues", sendKey("k1"), runapp.SendInput{Key: "k2", Message: text("b")}, true, false, nil, false},
		{"queued resend replays the receipt", sendKey("k1", "k2"), runapp.SendInput{Key: "k2", Message: text("k2")}, true, true, nil, false},
		{"deleted branch", nil, runapp.SendInput{Key: "k1", Message: text("a")}, false, false, wire.ErrBranchDeleted, true},
		{"queue on idle queues", nil, runapp.SendInput{Key: "k1", Message: text("a"), Queue: true}, true, false, nil, false},
		{"queue on busy queues", sendKey("k1"), runapp.SendInput{Key: "k2", Message: text("b"), Queue: true}, true, false, nil, false},
		{"queue on deleted branch", nil, runapp.SendInput{Key: "k1", Message: text("a"), Queue: true}, false, false, wire.ErrBranchDeleted, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			oneRig(t, func(t *testing.T, r *rig) {
				b := r.idle(t, "1").Branch
				if tt.deleted {
					r.deleteBranch(t, b)
				}
				if tt.setup != nil {
					tt.setup(t, r, b)
				}
				before := r.runCount(t)
				tt.in.Branch = b
				out, err := r.admission().Send(ctx, p1, tt.in)
				if !errors.Is(err, tt.err) {
					t.Fatalf("err = %v, want %v", err, tt.err)
				}
				if err != nil {
					return
				}
				if out.Queued != tt.queued || out.Replayed != tt.replay {
					t.Fatalf("out = %+v", out)
				}
				created := r.runCount(t) - before
				if want := map[bool]int{true: 0, false: 1}[tt.queued || tt.replay]; created != want {
					t.Fatalf("created %d runs, want %d", created, want)
				}
				if !tt.queued {
					s := r.run(t, out.Run)
					if s.State != execdomain.StateLive || s.Kind != domain.KindUser || s.Lineage.Root != out.Run {
						t.Fatalf("run = %+v", s)
					}
				}
			})
		})
	}
}

// sendKey is a setup that sends each key to the branch.
func sendKey(keys ...string) func(t *testing.T, r *rig, b kernel.BranchID) {
	return func(t *testing.T, r *rig, b kernel.BranchID) {
		for _, k := range keys {
			r.send(t, b, k)
		}
	}
}

func TestAdmitRun(t *testing.T) {
	t.Parallel()
	oneRig(t, func(t *testing.T, r *rig) {
		src := r.idle(t, "1")
		a := r.admission()
		in := runapp.AdmitRunInput{Target: domain.NewTree(), Key: "n1", Message: text("hello")}
		before := r.runCount(t)
		out, err := a.AdmitRun(ctx, p1, in)
		if err != nil {
			t.Fatal(err)
		}
		if out.Tree == "" || out.Branch == "" || out.Tree == src.Tree || r.run(t, out.Run).Lineage.RootBranch != out.Branch {
			t.Fatalf("new tree out = %+v", out)
		}
		again, err := a.AdmitRun(ctx, p1, in)
		if err != nil || !again.Replayed || again.Branch != out.Branch || r.runCount(t)-before != 1 {
			t.Fatalf("resend must replay the same branch: %+v, %v", again, err)
		}
		fork, err := a.AdmitRun(ctx, p1, runapp.AdmitRunInput{Target: domain.Fork(src.Tree, lastNode(t, r, src.Branch)),
			Key: "f1", Message: text("x")})
		if err != nil || fork.Tree != src.Tree || fork.Branch == src.Branch {
			t.Fatalf("fork out = %+v, %v", fork, err)
		}
		_, err = a.AdmitRun(ctx, p1, runapp.AdmitRunInput{Target: domain.ExistingBranch(src.Branch), Key: "e1"})
		if !errors.Is(err, domain.ErrInvalidRun) {
			t.Fatalf("existing target: err = %v", err)
		}
	})
}

// Queue on a new tree mints the tree and branch and queues the message
// there, with no run; only a new tree can be queued.
func TestAdmitRunQueue(t *testing.T) {
	t.Parallel()
	oneRig(t, func(t *testing.T, r *rig) {
		src := r.idle(t, "1")
		a := r.admission()
		before := r.runCount(t)
		out, err := a.AdmitRun(ctx, p1, runapp.AdmitRunInput{Target: domain.NewTree(), Key: "q1", Message: text("later"), Queue: true})
		if err != nil {
			t.Fatal(err)
		}
		if !out.Queued || out.Run != "" || out.Tree == "" || out.Branch == "" || r.runCount(t) != before {
			t.Fatalf("queued new tree out = %+v, runs %d", out, r.runCount(t)-before)
		}
		// The plan's owner is the queued tree's: the branch is p1's.
		if v, err := r.Conversation.BranchRows(ctx, owner, out.Branch); err != nil || r.pendingTurns(t, out.Branch) != 1 {
			t.Fatalf("queued branch rows %+v, %v; pending %d", v, err, r.pendingTurns(t, out.Branch))
		}
		_, err = a.AdmitRun(ctx, p1, runapp.AdmitRunInput{Target: domain.Fork(src.Tree, lastNode(t, r, src.Branch)),
			Key: "q2", Message: text("x"), Queue: true})
		if !errors.Is(err, domain.ErrInvalidRun) {
			t.Fatalf("queued fork: err = %v", err)
		}
	})
}

// lastNode is the id of b's last visible node.
func lastNode(t *testing.T, r *rig, b kernel.BranchID) kernel.NodeID {
	t.Helper()
	h, err := r.Conversation.BranchRows(ctx, owner, b)
	if err != nil || len(h.Rows) == 0 {
		t.Fatalf("rows %+v, %v", h.Rows, err)
	}
	return h.Rows[len(h.Rows)-1].Node.ID
}

// TestAdmitExistingDeletedAndVisibleGuards verifies that admitIn always rejects
// deleted branches on TargetExisting (including hidden wake runs) while gating
// BranchVisible strictly on non-hidden admissions.
func TestAdmitExistingDeletedAndVisibleGuards(t *testing.T) {
	t.Parallel()
	one(t, func(t *testing.T, d fx) {
		hiddenCfg := validAgentConfig(t, true)
		visibleCfg := validAgentConfig(t, false)
		adm := runapp.NewAdmission(d.Runs, d.Stores.Conversation, staticCfg{visibleCfg}, d.Stores, ownKeys{}, textOnly{})
		del := runapp.NewDeleteBranch(d.DeleteDeps())
		p := kernel.Principal{Owner: owner}

		// 1. Admit a hidden branch and finish its first run so the branch is idle.
		initPlan, err := adm.PlanHidden(ctx, p, runapp.AdmitHiddenInput{
			Key: "guard-hidden-init", Message: text("internal"), Config: hiddenCfg,
		})
		if err != nil {
			t.Fatalf("PlanHidden: %v", err)
		}
		var hidden runapp.AdmitOutput
		if err := d.DB.InTx(ctx, func(ctx context.Context, tx store.Tx) error {
			var aerr error
			hidden, aerr = adm.AdmitIn(ctx, tx, p, initPlan)
			return aerr
		}); err != nil {
			t.Fatalf("AdmitIn: %v", err)
		}
		in := claim(t, d, hidden.Run, time.Minute)
		if err := d.EndRun(ctx, endPlan(t, d, hidden.Run, in.Lease, domain.Completed())); err != nil {
			t.Fatalf("EndRun: %v", err)
		}

		existingPlan := func(id string, cfg domain.ConfigSnapshot, wakeHead inboxdomain.ItemID) runapp.AdmissionPlan {
			target := domain.ExistingBranch(hidden.Branch)
			key := domain.AdmitKey("k-" + id)
			r, err := domain.Admit(domain.AdmitRequest{
				Owner: owner, Target: target, AdmitKey: key, Kind: domain.KindUser, Config: cfg,
			}, domain.Placement{Exec: kernel.ExecID("r-" + id), Tree: hidden.Tree, Branch: hidden.Branch},
				nil, convdomain.BranchStatus{Tree: hidden.Tree}, time.Now())
			if err != nil {
				t.Fatal(err)
			}
			return runapp.AdmissionPlan{
				Owner: owner, Run: &r, Branch: hidden.Branch, Tree: hidden.Tree, RootBranch: hidden.Branch,
				Key: key, Target: target, Message: text("msg " + id), WakeHead: wakeHead,
			}
		}

		// 2. Non-hidden run and queue-only admission on a live hidden branch fail BranchVisible.
		if _, err := d.Stores.Admit(ctx, existingPlan("non-hidden", visibleCfg, "")); !errors.Is(err, convdomain.ErrBranchNotFound) {
			t.Fatalf("non-hidden on hidden branch: err = %v, want ErrBranchNotFound", err)
		}
		queueOnly := runapp.AdmissionPlan{
			Owner: owner, Branch: hidden.Branch, Tree: hidden.Tree, Key: "k-queue-hidden",
			Target: domain.ExistingBranch(hidden.Branch), Message: text("queued"),
		}
		if _, err := d.Stores.Admit(ctx, queueOnly); !errors.Is(err, convdomain.ErrBranchNotFound) {
			t.Fatalf("queue-only on hidden branch: err = %v, want ErrBranchNotFound", err)
		}

		// 3. Hidden run on a live hidden branch (even without WakeHead) bypasses BranchVisible and succeeds.
		second := existingPlan("hidden-followup", hiddenCfg, "")
		if _, err := d.Stores.Admit(ctx, second); err != nil {
			t.Fatalf("hidden follow-up on live hidden branch: err = %v, want nil", err)
		}
		in2 := claim(t, d, second.Run.ID, time.Minute)
		if err := d.EndRun(ctx, endPlan(t, d, second.Run.ID, in2.Lease, domain.Completed())); err != nil {
			t.Fatalf("EndRun second: %v", err)
		}

		// 4. Delete the hidden branch; hidden runs (with or without WakeHead) must be rejected with ErrBranchDeleted.
		if _, err := del.Do(ctx, owner, hidden.Branch); err != nil {
			t.Fatalf("DeleteBranch.Do(hidden): %v", err)
		}
		if _, err := d.Stores.Admit(ctx, existingPlan("hidden-del-wake", hiddenCfg, "item-1")); !errors.Is(err, convdomain.ErrBranchDeleted) {
			t.Fatalf("hidden wake on deleted branch: err = %v, want ErrBranchDeleted", err)
		}
		if _, err := d.Stores.Admit(ctx, existingPlan("hidden-del-nowake", hiddenCfg, "")); !errors.Is(err, convdomain.ErrBranchDeleted) {
			t.Fatalf("hidden non-wake on deleted branch: err = %v, want ErrBranchDeleted", err)
		}
	})
}
