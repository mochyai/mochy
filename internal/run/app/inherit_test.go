package app_test

import (
	"context"
	envapp "github.com/mochyai/mochy/internal/environment/app"
	environmentdata "github.com/mochyai/mochy/internal/environment/data"
	envdomain "github.com/mochyai/mochy/internal/environment/domain"
	"github.com/mochyai/mochy/internal/kernel"
	runapp "github.com/mochyai/mochy/internal/run/app"
	rundomain "github.com/mochyai/mochy/internal/run/domain"
	"github.com/mochyai/mochy/internal/store"
	"testing"
	"time"
)

// env reads b's environment row.
func env(t *testing.T, d fx, b kernel.BranchID) *envdomain.BranchEnv {
	t.Helper()
	var e *envdomain.BranchEnv
	err := d.DB.InTx(ctx, func(ctx context.Context, tx store.Tx) error {
		var err error
		e, _, err = environmentdata.Binder(d.DB)(tx).Branches.Get(ctx, b)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return e
}

// focus mounts machine m on b and focuses it.
func focus(t *testing.T, d fx, b kernel.BranchID, m kernel.MachineID) {
	t.Helper()
	err := d.DB.InTx(ctx, func(ctx context.Context, tx store.Tx) error {
		r := environmentdata.Binder(d.DB)(tx).Branches
		e, v, err := r.Get(ctx, b)
		if err != nil {
			return err
		}
		if _, err := e.AttachApproved(envdomain.MachineInfo{Machine: m, Owner: owner}, time.Now()); err != nil {
			return err
		}
		if err := e.FocusMachine(m); err != nil {
			return err
		}
		_, err = r.Save(ctx, e, v)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
}

// commitFork admits run id as a fork of src's tree at target.
func commitFork(t *testing.T, d fx, id string, tree kernel.TreeID, target rundomain.AdmitTarget) kernel.BranchID {
	t.Helper()
	p := plan(t, id, target, tree, kernel.BranchID("b-"+id))
	if _, err := d.Stores.Admit(ctx, p); err != nil {
		t.Fatal(err)
	}
	return p.Branch
}

// A root fork takes focus and mounts from the tree's last active branch,
// not from the root it hangs under.
func TestRootForkInheritsLastActiveBranch(t *testing.T) {
	t.Parallel()
	one(t, func(t *testing.T, d fx) {
		root := answered(t, d, "1")
		focus(t, d, root.Branch, "m-root")
		no := firstNo(t, d, root.Branch)
		b := commitFork(t, d, "b", root.Tree, rundomain.ForkAtNo(root.Tree, no))
		focus(t, d, b, "m-b")
		bw := runWrite(t, d, "r-b", acquire(t, d, b))
		open(t, d, bw)
		if _, err := writes(d).CommitRound(ctx, bw, assistant(bw, "ab")); err != nil {
			t.Fatal(err)
		}
		c := commitFork(t, d, "c", root.Tree, rundomain.ForkFromRoot(root.Tree))
		e := env(t, d, c)
		if e.Focus().Machine != "m-b" || !e.Mounted("m-b") {
			t.Fatalf("root fork env focus %v mounts %v, want branch b's", e.Focus(), e.Mounts())
		}
	})
}

// Switching A's machine leaves sibling B, and a fork
// copies its parent as it is at fork time.
func TestForkCopiesParentAtForkTime(t *testing.T) {
	t.Parallel()
	one(t, func(t *testing.T, d fx) {
		a := answered(t, d, "1")
		focus(t, d, a.Branch, "m1")
		no := firstNo(t, d, a.Branch)
		b := commitFork(t, d, "b", a.Tree, rundomain.ForkAtNo(a.Tree, no))
		focus(t, d, a.Branch, "m2")
		if e := env(t, d, b); e.Focus().Machine != "m1" || e.Mounted("m2") {
			t.Fatalf("sibling b focus %v mounts %v, want m1 only", e.Focus(), e.Mounts())
		}
		c := commitFork(t, d, "c", a.Tree, rundomain.ForkAtNo(a.Tree, no))
		if e := env(t, d, c); e.Focus().Machine != "m2" || !e.Mounted("m1") || !e.Mounted("m2") {
			t.Fatalf("later fork focus %v mounts %v, want a's current", e.Focus(), e.Mounts())
		}
	})
}

// A tree opened by a queued message has no environment row yet; a root
// fork of it starts fresh rather than failing.
func TestRootForkOfTreeWithoutEnv(t *testing.T) {
	t.Parallel()
	one(t, func(t *testing.T, d fx) {
		q := queueOnly("b-q", "t-q", "k-q", "h", "queued")
		q.Owner, q.Target = owner, rundomain.NewTree()
		if c, err := d.Stores.Admit(ctx, q); err != nil || !c.Queued {
			t.Fatalf("queue = %+v, %v", c, err)
		}
		c := commitFork(t, d, "c", "t-q", rundomain.ForkFromRoot("t-q"))
		if e := env(t, d, c); !e.Focus().None() || len(e.Mounts()) != 0 || e.Tree() != "t-q" {
			t.Fatalf("root fork env %+v", e.Snapshot())
		}
	})
}

// Port of the send half of TestMachineMount_*: a message's mount lands in
// the admission's Tx on the run's branch, after the inherited focus and
// mounts. It replaces the mounted machine and keeps the focus; "" unmounts
// and keeps the focus too.
func TestAdmitCarriesTheMount(t *testing.T) {
	t.Parallel()
	one(t, func(t *testing.T, d fx) {
		a := answered(t, d, "1")
		focus(t, d, a.Branch, "m1")
		no := firstNo(t, d, a.Branch)
		p := plan(t, "b", rundomain.ForkAtNo(a.Tree, no), a.Tree, "b-b")
		p.Mount = &envapp.SendMount{Info: envdomain.MachineInfo{Machine: "m2", Owner: owner}}
		if _, err := d.Stores.Admit(ctx, p); err != nil {
			t.Fatal(err)
		}
		if e := env(t, d, p.Branch); e.Focus().Machine != "m1" || !e.Mounted("m1") || !e.Mounted("m2") {
			t.Fatalf("mounted fork: focus %v mounts %v; want m1+m2 mounted, focus kept", e.Focus(), e.Mounts())
		}
		q := plan(t, "c", rundomain.ForkAtNo(a.Tree, no), a.Tree, "b-c")
		q.Mount = &envapp.SendMount{Detach: true}
		if _, err := d.Stores.Admit(ctx, q); err != nil {
			t.Fatal(err)
		}
		if e := env(t, d, q.Branch); e.Focus().Machine != "m1" || len(e.Mounts()) != 0 {
			t.Fatalf("unmounted fork: focus %v mounts %v; want none, focus kept", e.Focus(), e.Mounts())
		}
		if e := env(t, d, a.Branch); !e.Mounted("m1") {
			t.Fatal("a fork's mount changed its parent")
		}
	})
}

// A queued turn retains its mount or detach intent when WakeOnFacts later
// admits the wake run that delivers it.
func TestQueuedTurnRetainsMountIntentOnWake(t *testing.T) {
	t.Parallel()
	oneRig(t, func(t *testing.T, r *rig) {
		p := queueOnly("b-queued", "t-queued", "queued-mount", "hash", "use my machine")
		p.Target = rundomain.NewTree()
		p.Config = r.config
		p.Mount = &envapp.SendMount{Info: envdomain.MachineInfo{Machine: "m-requested", Owner: owner}}
		if _, err := r.Stores.Admit(ctx, p); err != nil {
			t.Fatal(err)
		}
		if err := r.wakes().WakeOnFacts(ctx, runapp.WakeJob{Kind: runapp.WakeBranch, Owner: owner, Branch: p.Branch}, "mount-wake-1"); err != nil {
			t.Fatal(err)
		}
		if e := env(t, r.fx, p.Branch); !e.Mounted("m-requested") {
			t.Fatalf("queued request mount lost: mounts=%v", e.Mounts())
		}

		// End the first wake run, then queue a turn with Detach: true and wake again.
		active, err := r.Runs.Active(ctx, p.Branch)
		if err != nil || active == nil {
			t.Fatalf("active run = %+v, %v", active, err)
		}
		in := claim(t, r.fx, active.ID, time.Minute)
		if err := r.Stores.EndRun(ctx, endPlan(t, r.fx, active.ID, in.Lease, rundomain.Completed())); err != nil {
			t.Fatal(err)
		}

		detachPlan := queueOnly(p.Branch, p.Tree, "queued-detach", "hash-2", "detach machine")
		detachPlan.Config = r.config
		detachPlan.Mount = &envapp.SendMount{Detach: true}
		if _, err := r.Stores.Admit(ctx, detachPlan); err != nil {
			t.Fatal(err)
		}
		if err := r.wakes().WakeOnFacts(ctx, runapp.WakeJob{Kind: runapp.WakeBranch, Owner: owner, Branch: p.Branch}, "mount-wake-2"); err != nil {
			t.Fatal(err)
		}
		if e := env(t, r.fx, p.Branch); len(e.Mounts()) != 0 {
			t.Fatalf("queued detach lost: mounts=%v, want empty", e.Mounts())
		}
	})
}

func TestNewTreeAppliesInitialMultiMountAndFocus(t *testing.T) {
	t.Parallel()
	one(t, func(t *testing.T, d fx) {
		p := plan(t, "k-init-multi", rundomain.NewTree(), "t-init-multi", "b-init-multi")
		p.InitialEnv = &envapp.InitialBranchEnv{
			Machines: []envdomain.MachineInfo{
				{Machine: "m1", Owner: owner},
				{Machine: "m2", Owner: owner},
			},
			Unmounted:    []kernel.MachineID{"m-default"},
			FocusMachine: "m1",
		}
		if _, err := d.Stores.Admit(ctx, p); err != nil {
			t.Fatal(err)
		}
		e := env(t, d, p.Branch)
		if !e.Mounted("m1") || !e.Mounted("m2") || e.Focus().Machine != "m1" || !e.WasUnmounted("m-default") {
			t.Fatalf("new tree initial env = %+v, want m1+m2 mounted, focus=m1, unmounted=[m-default]", e.Snapshot())
		}

		// Locked new tree also preserves explicit manual initial mounts and focus.
		locked := plan(t, "k-init-locked", rundomain.NewTree(), "t-init-locked", "b-init-locked")
		locked.Boundary = envdomain.IsolatedBoundary("lock-t-init-locked")
		locked.InitialEnv = p.InitialEnv
		if _, err := d.Stores.Admit(ctx, locked); err != nil {
			t.Fatal(err)
		}
		le := env(t, d, locked.Branch)
		if !le.EnvLocked() || !le.Mounted("m1") || !le.Mounted("m2") || le.Focus().Machine != "m1" {
			t.Fatalf("locked new tree initial env = %+v", le.Snapshot())
		}
	})
}
