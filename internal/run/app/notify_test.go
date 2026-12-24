package app_test

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	actapp "github.com/mochyai/mochy/internal/activity/app"
	agentdomain "github.com/mochyai/mochy/internal/agent/domain"
	inboxdomain "github.com/mochyai/mochy/internal/inbox/domain"
	"github.com/mochyai/mochy/internal/kernel"
	runapp "github.com/mochyai/mochy/internal/run/app"
	rundomain "github.com/mochyai/mochy/internal/run/domain"
	ldomain "github.com/mochyai/mochy/internal/run/domain/loop"
	"github.com/mochyai/mochy/internal/store"
)

// monitorNotice is a fired monitor's notice for b under key.
func monitorNotice(b kernel.BranchID, key string) runapp.BranchNotice {
	exit := 1
	return runapp.BranchNotice{Owner: owner, Branch: b, Key: inboxdomain.IdempotencyKey(key),
		Content: inboxdomain.MonitorContent(inboxdomain.MonitorNotice{ID: "m1", Description: "CI", Prompt: "fix it",
			Status: inboxdomain.MonitorFired, Fire: 1, Exit: &exit, Output: "failed"})}
}

// notify runs NotifyIn in its own Tx, which then fails with fail, if any.
func notify(d fx, n runapp.BranchNotice, fail error) error {
	return d.Loop().InTx(ctx, func(ctx context.Context, _ store.Tx, l *actapp.Listing) error {
		if err := d.Stores.NotifyIn(ctx, l, n); err != nil {
			return err
		}
		return fail
	})
}

func wakeOf(b kernel.BranchID) runapp.WakeJob {
	return runapp.WakeJob{Kind: runapp.WakeBranch, Owner: owner, Branch: b}
}

// A notice for a live idle branch lands in its inbox under its key, with
// the branch's run.wake in the same Tx, and the wake starts a run.
func TestNotifyInQueuesAndWakes(t *testing.T) {
	t.Parallel()
	rigs(t, func(t *testing.T, r *rig) {
		b := r.idle(t, "1").Branch
		clearWake(t, r.fx, wakeOf(b))
		n := monitorNotice(b, "monitor:m1:1000")
		if err := notify(r.fx, n, nil); err != nil {
			t.Fatal(err)
		}
		ns := notices(t, r.fx, b)
		if len(ns) != 1 || ns[0].ID() != inboxdomain.ItemIDFor(owner, n.Key) ||
			ns[0].Content().Notice.Source != "monitor:m1" || ns[0].Mode() != inboxdomain.Queued {
			t.Fatalf("notices %+v", ns)
		}
		if !wakeQueued(t, r.fx, wakeOf(b)) {
			t.Fatal("no run.wake for the notified branch")
		}
		before := r.runCount(t)
		if err := r.wakes().WakeOnFacts(ctx, wakeOf(b), "w1"); err != nil {
			t.Fatal(err)
		}
		last, err := r.Runs.Last(ctx, b)
		if err != nil || r.runCount(t) != before+1 || last == nil || last.Kind != rundomain.KindWake {
			t.Fatalf("after the wake: runs %d (was %d), last %+v, %v", r.runCount(t), before, last, err)
		}
	})
}

// The same key again writes nothing and wakes nothing: a redone commit
// delivers once.
func TestNotifyInDuplicateKey(t *testing.T) {
	t.Parallel()
	rigs(t, func(t *testing.T, r *rig) {
		b := r.idle(t, "1").Branch
		n := monitorNotice(b, "monitor:m1:1000")
		if err := notify(r.fx, n, nil); err != nil {
			t.Fatalf("first NotifyIn: %v", err)
		}
		clearWake(t, r.fx, wakeOf(b))
		if err := notify(r.fx, n, nil); err != nil {
			t.Fatalf("second NotifyIn: %v", err)
		}
		if ns := notices(t, r.fx, b); len(ns) != 1 {
			t.Fatalf("%d notices, want 1", len(ns))
		}
		if wakeQueued(t, r.fx, wakeOf(b)) {
			t.Fatal("a duplicate notice enqueued a run.wake")
		}
	})
}

// A rolled-back Tx leaves neither the notice nor the wake, and the key is
// still free for the retry.
func TestNotifyInRollsBack(t *testing.T) {
	t.Parallel()
	oneRig(t, func(t *testing.T, r *rig) {
		b := r.idle(t, "1").Branch
		clearWake(t, r.fx, wakeOf(b))
		n := monitorNotice(b, "monitor:m1:1000")
		boom := errors.New("boom")
		if err := notify(r.fx, n, boom); !errors.Is(err, boom) {
			t.Fatal(err)
		}
		if len(notices(t, r.fx, b)) != 0 || wakeQueued(t, r.fx, wakeOf(b)) {
			t.Fatal("a rolled-back NotifyIn left a notice or a run.wake")
		}
		if err := notify(r.fx, n, nil); err != nil {
			t.Fatalf("retry: %v", err)
		}
		if len(notices(t, r.fx, b)) != 1 || !wakeQueued(t, r.fx, wakeOf(b)) {
			t.Fatal("the retry did not queue the notice and its run.wake")
		}
	})
}

// No one reads a deleted branch, or one that never existed: nothing is
// written for it.
func TestNotifyInBranchGone(t *testing.T) {
	t.Parallel()
	rigs(t, func(t *testing.T, r *rig) {
		deleted := r.idle(t, "1").Branch
		r.deleteBranch(t, deleted)
		clearWake(t, r.fx, wakeOf(deleted))
		for _, b := range []kernel.BranchID{deleted, "b-none"} {
			if err := notify(r.fx, monitorNotice(b, "monitor:m1:"+string(b)), nil); err != nil {
				t.Fatalf("%s: NotifyIn: %v", b, err)
			}
			if len(notices(t, r.fx, b)) != 0 || wakeQueued(t, r.fx, wakeOf(b)) {
				t.Fatalf("%s: a gone branch got a notice or a run.wake", b)
			}
		}
	})
}

// A running branch starts no second run; its run takes the notice at its
// next round boundary.
func TestNotifyInBusyBranchAbsorbsAtBoundary(t *testing.T) {
	t.Parallel()
	oneRig(t, func(t *testing.T, r *rig) {
		w := answered(t, r.fx, "1")
		n := monitorNotice(w.Branch, "monitor:m1:1000")
		if err := notify(r.fx, n, nil); err != nil {
			t.Fatal(err)
		}
		before := r.runCount(t)
		if err := r.wakes().WakeOnFacts(ctx, wakeOf(w.Branch), "w1"); err != nil {
			t.Fatal(err)
		}
		if r.runCount(t) != before {
			t.Fatal("a notice on a running branch started another run")
		}
		id := string(inboxdomain.ItemIDFor(owner, n.Key))
		if !slices.ContainsFunc(pending(t, r.fx, w.Branch, inboxdomain.RoundBoundary),
			func(it ldomain.InputItem) bool { return it.ID == id }) {
			t.Fatal("the notice is not claimable at the next round boundary")
		}
	})
}

// A notice alone never wakes a branch whose last run was a pure-image
// model; it waits in the inbox for a run that reads text.
func TestNotifyInPureImageKeepsNotice(t *testing.T) {
	t.Parallel()
	cat := testCatalog()
	oneRig(t, func(t *testing.T, r *rig) {
		r.config.Body = frozen(t, cat, agentdomain.RunConfig{Model: "m-t2i", Mode: agentdomain.ModeChat})
		r.config.Mode = agentdomain.ModeChat
		a := r.imageAdmission(ownKeys{}, cat)
		out, err := a.AdmitRun(ctx, p1, runapp.AdmitRunInput{Target: rundomain.NewTree(), Key: "pure-1", Message: text("draw a cat")})
		if err != nil {
			t.Fatal(err)
		}
		r.attempt(t, runapp.Attempt{Run: out.Run, Lease: r.lease(t, out.Run)})
		n := monitorNotice(out.Branch, "monitor:m1:1000")
		if err := notify(r.fx, n, nil); err != nil {
			t.Fatal(err)
		}
		before := r.runCount(t)
		if err := runapp.NewWakes(a, r.Stores.Inbox).WakeOnFacts(ctx, wakeOf(out.Branch), "w1"); err != nil {
			t.Fatal(err)
		}
		if r.runCount(t) != before {
			t.Fatal("a notice woke a pure-image branch")
		}
		ps, err := r.Inbox.Pending(ctx, out.Branch)
		if err != nil || len(ps) != 1 || ps[0].ID() != inboxdomain.ItemIDFor(owner, n.Key) {
			t.Fatalf("pending %+v, %v; want the notice", ps, err)
		}
	})
}

// Root is the user's conversation a branch runs under: itself on a plain
// branch; the delegating branch for a sub-agent, in a tree of its own or
// forked into its parent's; the top of the chain for a nested one; and a
// later independent wake run does not move it.
func TestRunsRoot(t *testing.T) {
	t.Parallel()
	root := func(t *testing.T, r *rig, b kernel.BranchID, tree kernel.TreeID) (kernel.BranchID, kernel.TreeID) {
		t.Helper()
		rb, rt, err := r.Runs.Root(ctx, b, tree)
		if err != nil {
			t.Fatal(err)
		}
		return rb, rt
	}
	t.Run("plain branch", func(t *testing.T) {
		t.Parallel()
		oneRig(t, func(t *testing.T, r *rig) {
			w := answered(t, r.fx, "1")
			if b, tree := root(t, r, w.Branch, w.Tree); b != w.Branch || tree != w.Tree {
				t.Fatalf("root %s/%s, want %s/%s", tree, b, w.Tree, w.Branch)
			}
		})
	})
	for _, fork := range []bool{false, true} {
		name := map[bool]string{false: "sub-agent in its own tree", true: "forked sub-agent"}[fork]
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			oneRig(t, func(t *testing.T, r *rig) {
				w := answered(t, r.fx, "1")
				child := spawn(t, r, w, runapp.DelegationIntent{Task: "work", Title: "Child", Fork: fork, Call: "call_1"})
				if (child.Tree == w.Tree) != fork {
					t.Fatalf("child tree %s, parent tree %s", child.Tree, w.Tree)
				}
				if b, tree := root(t, r, child.Branch, child.Tree); b != w.Branch || tree != w.Tree {
					t.Fatalf("root %s/%s, want %s/%s", tree, b, w.Tree, w.Branch)
				}
				finishSubagentRun(t, r, child, "answer")
				wakeSubagent(t, r, child.Branch, "child-wake")
				if b, tree := root(t, r, child.Branch, child.Tree); b != w.Branch || tree != w.Tree {
					t.Fatalf("after a wake run: root %s/%s, want %s/%s", tree, b, w.Tree, w.Branch)
				}
			})
		})
	}
	t.Run("nested sub-agent", func(t *testing.T) {
		t.Parallel()
		oneRig(t, func(t *testing.T, r *rig) {
			w := answered(t, r.fx, "1")
			child := spawn(t, r, w, runapp.DelegationIntent{Task: "work", Title: "Child"})
			in := claim(t, r.fx, child.ID, time.Minute)
			cw := runWrite(t, r.fx, child.ID, in.Lease)
			open(t, r.fx, cw)
			res, err := writes(r.fx).CommitRound(ctx, cw, assistant(cw, "child-progress"))
			if err != nil {
				t.Fatal(err)
			}
			cw.Expected = res.Head
			grandchild := spawn(t, r, cw, runapp.DelegationIntent{Task: "nested", Title: "Grandchild"})
			if grandchild.Tree == child.Tree || grandchild.Tree == w.Tree {
				t.Fatalf("grandchild tree %s, child %s, root %s", grandchild.Tree, child.Tree, w.Tree)
			}
			if b, tree := root(t, r, grandchild.Branch, grandchild.Tree); b != w.Branch || tree != w.Tree {
				t.Fatalf("root %s/%s, want %s/%s", tree, b, w.Tree, w.Branch)
			}
		})
	})
}
