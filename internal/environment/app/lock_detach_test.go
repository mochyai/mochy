//go:build darwin || linux

package app

import (
	"context"
	"errors"
	"testing"

	"github.com/mochyai/mochy/internal/environment/domain"
	"github.com/mochyai/mochy/internal/execenv"
	"github.com/mochyai/mochy/internal/kernel"
	machinedomain "github.com/mochyai/mochy/internal/machine/domain"
)

func TestPinWorldFailsClosedAfterDetachOrLockBeforeFirstOp(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	t.Run("deferred auto-default pin then lock", func(t *testing.T) {
		h := newHarness(t)
		w, err := h.resolve.Do(ctx, root)
		if err != nil {
			t.Fatal(err)
		}
		cw := CallWorld(w)
		if err := PinWorld(ctx, cw); err != nil {
			t.Fatal(err)
		}
		lock := NewSetBranchLock(h.repos(), allowAllAccess())
		if _, err := lock.Do(ctx, me, root, true); err != nil {
			t.Fatal(err)
		}
		if _, err := cw.FS().Resolve(ctx, "a.txt"); !errors.Is(err, domain.ErrIsolatedBoundaryRefused) {
			t.Fatalf("first op after lock = %v, want ErrIsolatedBoundaryRefused", err)
		}
		if s := h.branches.snap(t, root); len(s.Mounts) != 0 {
			t.Fatalf("mounts = %+v, want 0 mounts after refused deferred pin", s.Mounts)
		}
	})

	t.Run("focused machine pin then detach", func(t *testing.T) {
		h := newHarness(t)
		mount := NewMountMachine(h.repos(), allowAllAccess(), h.machines, h.clock)
		focus := NewSetFocus(h.repos(), allowAllAccess())
		if err := mount.Do(ctx, me, root, laptop); err != nil {
			t.Fatal(err)
		}
		if err := focus.Do(ctx, me, root, domain.Focus{Machine: laptop}); err != nil {
			t.Fatal(err)
		}
		w, err := h.resolve.Do(ctx, root)
		if err != nil {
			t.Fatal(err)
		}
		cw := CallWorld(w)
		if err := PinWorld(ctx, cw); err != nil {
			t.Fatal(err)
		}
		detach := NewDetachMount(h.repos(), allowAllAccess())
		if err := detach.Do(ctx, me, root, laptop); err != nil {
			t.Fatal(err)
		}
		var unmounted *domain.ErrMachineUnmounted
		if _, err := cw.FS().Resolve(ctx, "a.txt"); !errors.As(err, &unmounted) || unmounted.Machine != laptop {
			t.Fatalf("first op after detach = %v, want *ErrMachineUnmounted(%s)", err, laptop)
		}
	})
}

func TestLazyWorldZeroSQLWhenUnchangedAndFailsImmediatelyAfterDetach(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	h := newHarness(t)
	h.resolve.hintsActive.Store(true)
	h.branches.onSave = h.resolve.InvalidateBranch
	w, err := h.resolve.Do(ctx, root)
	if err != nil {
		t.Fatal(err)
	}
	cw := CallWorld(w)
	tg, err := cw.FS().Resolve(ctx, "hello.txt")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := cw.FS().Write(ctx, tg, []byte("hello"), execenv.Any()); err != nil {
		t.Fatal(err)
	}

	// Multiple subsequent FS and Process operations with no detach/lock perform 0 extra branches.Get calls.
	getsBefore := h.branches.gets
	if got, _, err := cw.FS().Read(ctx, tg, 0, 16); err != nil || string(got) != "hello" {
		t.Fatalf("Read = %q, %v", got, err)
	}
	if _, err := cw.FS().Stat(ctx, tg); err != nil {
		t.Fatal(err)
	}
	cmd := execenv.Cmd{Argv: []string{"sh", "-c", "printf ok"}, Env: []string{"PATH=/bin:/usr/bin"}}
	if err := cw.Process().Start(ctx, "k-ok", cmd); err != nil {
		t.Fatal(err)
	}
	if _, err := cw.Process().Wait(ctx, "k-ok"); err != nil {
		t.Fatal(err)
	}
	if err := cw.Process().Release(ctx, "k-ok"); err != nil {
		t.Fatal(err)
	}
	if h.branches.gets != getsBefore {
		t.Fatalf("steady-state ops performed %d extra branches.Get calls, want 0", h.branches.gets-getsBefore)
	}

	// Detach bumps the mutation generation; the very next FS/Process op on the already-open handle fails closed.
	detach := NewDetachMount(h.repos(), allowAllAccess())
	if err := detach.Do(ctx, me, root, laptop); err != nil {
		t.Fatal(err)
	}
	var unmounted *domain.ErrMachineUnmounted
	if _, err := cw.FS().Resolve(ctx, "hello.txt"); !errors.As(err, &unmounted) || unmounted.Machine != laptop {
		t.Fatalf("FS.Resolve after detach = %v, want *ErrMachineUnmounted(%s)", err, laptop)
	}
	unmounted = nil
	if _, err := cw.FS().Write(ctx, tg, []byte("nope"), execenv.Any()); !errors.As(err, &unmounted) {
		t.Fatalf("FS.Write after detach = %v, want *ErrMachineUnmounted", err)
	}
	unmounted = nil
	if err := cw.Process().Start(ctx, "k-fail", cmd); !errors.As(err, &unmounted) {
		t.Fatalf("Process.Start after detach = %v, want *ErrMachineUnmounted", err)
	}
}

func TestDetachedDefaultMachineNotSilentlyRemounted(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	r := newUseRig(t)
	delete(r.machines, "m2")
	delete(r.status, "m2")

	mount := NewMountMachine(r.repos(), allowAllAccess(), r.machines, r.clock)
	detach := NewDetachMount(r.repos(), allowAllAccess())
	if err := mount.Do(ctx, me, root, laptop); err != nil {
		t.Fatal(err)
	}
	if err := detach.Do(ctx, me, root, laptop); err != nil {
		t.Fatal(err)
	}

	// ResolveWorld must not silently re-mount the detached machine.
	if _, err := r.resolve.Do(ctx, root); !errors.Is(err, domain.ErrNoFocus) {
		t.Fatalf("ResolveWorld after detach = %v, want ErrNoFocus", err)
	}

	// ListMachines must mark it Unasked=false so prompt/UI doesn't treat it as auto-default.
	list := NewListMachines(r.status, r.repos(), r.machines, SandboxPlan{})
	views, err := list.Do(ctx, me, root)
	if err != nil {
		t.Fatal(err)
	}
	if len(views) != 1 || views[0].Mounted || views[0].Unasked {
		t.Fatalf("ListMachines after detach = %+v, want Mounted=false Unasked=false", views)
	}

	// UseMachine must ask approval rather than auto-mounting the detached machine.
	res, err := r.do(laptop)
	if err != nil {
		t.Fatal(err)
	}
	if res.Ask == nil || res.Mounted {
		t.Fatalf("UseMachine after detach = %+v, want Ask != nil and Mounted=false", res)
	}
}

func TestDetachFocusFallbackMatrix(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	t.Run("falls back to remaining mounted machine", func(t *testing.T) {
		h := newHarness(t)
		h.machines["m2"] = domain.MachineInfo{Machine: "m2", Owner: owner}
		mount := NewMountMachine(h.repos(), allowAllAccess(), h.machines, h.clock)
		focus := NewSetFocus(h.repos(), allowAllAccess())
		detach := NewDetachMount(h.repos(), allowAllAccess())
		for _, m := range []kernel.MachineID{laptop, "m2"} {
			if err := mount.Do(ctx, me, root, m); err != nil {
				t.Fatal(err)
			}
		}
		if err := focus.Do(ctx, me, root, domain.Focus{Machine: laptop}); err != nil {
			t.Fatal(err)
		}
		if err := detach.Do(ctx, me, root, laptop); err != nil {
			t.Fatal(err)
		}
		if s := h.branches.snap(t, root); s.Focus.Machine != "m2" || len(s.Mounts) != 1 {
			t.Fatalf("after detach m1 = %+v, want focus=m2 mounts=[m2]", s)
		}
	})

	t.Run("falls back to mounted world when no machines remain", func(t *testing.T) {
		h := newHarness(t)
		e, v, err := h.branches.Get(ctx, root)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := e.AttachApproved(h.machines[laptop], t0); err != nil {
			t.Fatal(err)
		}
		e.MountWorld("w-custom")
		if err := e.FocusMachine(laptop); err != nil {
			t.Fatal(err)
		}
		if _, err := h.branches.Save(ctx, e, v); err != nil {
			t.Fatal(err)
		}
		detach := NewDetachMount(h.repos(), allowAllAccess()).WithSandbox(SandboxPlan{Provider: "fake"})
		if err := detach.Do(ctx, me, root, laptop); err != nil {
			t.Fatal(err)
		}
		if s := h.branches.snap(t, root); s.FocusWorldID != "w-custom" || s.Focus.Machine != "" {
			t.Fatalf("after detach with mounted world = %+v, want FocusWorldID=w-custom", s)
		}
	})

	t.Run("falls back to base sandbox when sandbox available and 0 mounts remain", func(t *testing.T) {
		h := newHarness(t)
		mount := NewMountMachine(h.repos(), allowAllAccess(), h.machines, h.clock)
		focus := NewSetFocus(h.repos(), allowAllAccess())
		if err := mount.Do(ctx, me, root, laptop); err != nil {
			t.Fatal(err)
		}
		if err := focus.Do(ctx, me, root, domain.Focus{Machine: laptop}); err != nil {
			t.Fatal(err)
		}
		detach := NewDetachMount(h.repos(), allowAllAccess()).WithSandbox(SandboxPlan{Provider: "fake"})
		if err := detach.Do(ctx, me, root, laptop); err != nil {
			t.Fatal(err)
		}
		if s := h.branches.snap(t, root); !s.Focus.None() || len(s.Mounts) != 0 {
			t.Fatalf("after detach with sandbox = %+v, want empty focus (base sandbox) and 0 mounts", s)
		}
	})

	t.Run("keeps focus machine on sandboxless deployment with 0 mounts remaining", func(t *testing.T) {
		h := newHarness(t)
		mount := NewMountMachine(h.repos(), allowAllAccess(), h.machines, h.clock)
		focus := NewSetFocus(h.repos(), allowAllAccess())
		if err := mount.Do(ctx, me, root, laptop); err != nil {
			t.Fatal(err)
		}
		if err := focus.Do(ctx, me, root, domain.Focus{Machine: laptop}); err != nil {
			t.Fatal(err)
		}
		detach := NewDetachMount(h.repos(), allowAllAccess())
		if err := detach.Do(ctx, me, root, laptop); err != nil {
			t.Fatal(err)
		}
		if s := h.branches.snap(t, root); s.Focus.Machine != laptop || len(s.Mounts) != 0 {
			t.Fatalf("after detach without sandbox = %+v, want Focus.Machine=%s and 0 mounts", s, laptop)
		}
	})
}

func TestLiveLockFiltersUnmountedMachinesAndPreservesMounted(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	r := newUseRig(t)
	mount := NewMountMachine(r.repos(), allowAllAccess(), r.machines, r.clock)
	lock := NewSetBranchLock(r.repos(), allowAllAccess())
	if err := mount.Do(ctx, me, root, laptop); err != nil {
		t.Fatal(err)
	}
	snap, err := lock.Do(ctx, me, root, true)
	if err != nil {
		t.Fatal(err)
	}
	if !snap.EnvLocked || !snap.Boundary.IsIsolated() || snap.Boundary.ID != "lock-"+string(tree) {
		t.Fatalf("locked snap = %+v, want EnvLocked=true Boundary=lock-%s", snap, tree)
	}
	list := NewListMachines(r.status, r.repos(), r.machines, SandboxPlan{})
	views, err := list.Do(ctx, me, root)
	if err != nil {
		t.Fatal(err)
	}
	if len(views) != 1 || views[0].Status.ID != laptop || !views[0].Mounted {
		t.Fatalf("ListMachines while locked = %+v, want only mounted %s", views, laptop)
	}
	// Already-mounted machine stays focusable and usable while locked.
	focus := NewSetFocus(r.repos(), allowAllAccess())
	if err := focus.Do(ctx, me, root, domain.Focus{Machine: laptop}); err != nil {
		t.Fatalf("focus mounted machine while locked = %v", err)
	}
	w, err := r.resolve.Do(ctx, root)
	if err != nil {
		t.Fatalf("resolve mounted machine while locked = %v", err)
	}
	if _, err := w.FS().Resolve(ctx, "ok.txt"); err != nil {
		t.Fatalf("op on mounted machine while locked = %v", err)
	}
	// Unlocking restores personal boundary and exposes unmounted m2 again.
	snap, err = lock.Do(ctx, me, root, false)
	if err != nil {
		t.Fatal(err)
	}
	if snap.EnvLocked || snap.Boundary.IsIsolated() {
		t.Fatalf("unlocked snap = %+v, want EnvLocked=false personal boundary", snap)
	}
	r.status["m2"] = view("m2", "Work PC", "", machinedomain.PresenceOnline)
	views, err = list.Do(ctx, me, root)
	if err != nil {
		t.Fatal(err)
	}
	if len(views) != 2 {
		t.Fatalf("ListMachines after unlock = %d, want 2", len(views))
	}
}
