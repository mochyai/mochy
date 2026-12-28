//go:build darwin || linux

package app

import (
	"context"
	"errors"
	"reflect"
	"testing"

	actapp "github.com/mochyai/mochy/internal/activity/app"
	"github.com/mochyai/mochy/internal/environment/domain"
	"github.com/mochyai/mochy/internal/kernel"
	machinedomain "github.com/mochyai/mochy/internal/machine/domain"
	"github.com/mochyai/mochy/internal/store"
)

func TestInheritFocus(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	h := newHarness(t)
	if err := h.apply.Do(ctx, h.settle(root, laptop)); err != nil {
		t.Fatal(err)
	}
	parent := h.branches.snap(t, root)

	if _, err := InheritFocus(ctx, h.branches, owner, tree, root, "b2"); err != nil {
		t.Fatal(err)
	}
	want := parent
	want.Branch = "b2"
	if got := h.branches.snap(t, "b2"); !reflect.DeepEqual(got, want) {
		t.Fatalf("child = %+v, want %+v", got, want)
	}
	if _, err := h.resolve.Do(ctx, "b2"); err != nil {
		t.Fatalf("child resolves without a new approval: %v", err)
	}

	// Admission again on an existing child keeps its own state.
	if err := NewSetFocus(h.repos(), allowAllAccess()).Do(ctx, me, "b2", domain.Focus{}); err != nil {
		t.Fatal(err)
	}
	if _, err := InheritFocus(ctx, h.branches, owner, tree, root, "b2"); err != nil {
		t.Fatal(err)
	}
	if got := h.branches.snap(t, "b2"); !got.Focus.None() {
		t.Fatalf("re-admission overwrote the child focus: %+v", got)
	}

	if _, err := InheritFocus(ctx, h.branches, owner, tree, "missing", "b3"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("InheritFocus from a missing parent = %v", err)
	}
	if _, _, err := h.branches.Get(ctx, "b3"); !errors.Is(err, store.ErrNotFound) {
		t.Fatal("a failed inherit created the child")
	}
}

func TestMountMachineByOwner(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	h := newHarness(t)
	mount := NewMountMachine(h.repos(), allowAllAccess(), h.machines, h.clock)
	if err := mount.Do(ctx, me, root, laptop); err != nil {
		t.Fatal(err)
	}
	if err := mount.Do(ctx, me, root, laptop); err != nil {
		t.Fatalf("second mount = %v, want idempotent", err)
	}
	s := h.branches.snap(t, root)
	if len(s.Mounts) != 1 || !s.Focus.None() {
		t.Fatalf("branch = %+v, want m1 mounted and focus unchanged", s)
	}
	if err := NewSetFocus(h.repos(), allowAllAccess()).Do(ctx, me, root, domain.Focus{Machine: laptop}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.resolve.Do(ctx, root); err != nil {
		t.Fatalf("Resolve after a hand mount = %v", err)
	}
}

func TestBranchCommandsRejectOthers(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	stranger := kernel.Principal{Owner: "o2"}
	h := newHarness(t)
	r := h.repos()
	h.machines["m2"] = domain.MachineInfo{Machine: "m2", Owner: "o2"}
	h.machines["m3"] = domain.MachineInfo{Machine: "m3", Owner: owner, Revoked: true}
	mount := NewMountMachine(r, allowAllAccess(), h.machines, h.clock)
	tests := []struct {
		name string
		do   func() error
		want error
	}{
		{"get by stranger", func() error { _, err := NewGetBranchEnv(r, allowAllAccess()).Do(ctx, stranger, root); return err }, domain.ErrForeignOwner},
		{"mount by stranger", func() error { return mount.Do(ctx, stranger, root, "m2") }, domain.ErrForeignOwner},
		{"mount foreign machine", func() error { return mount.Do(ctx, me, root, "m2") }, domain.ErrForeignOwner},
		{"mount revoked machine", func() error { return mount.Do(ctx, me, root, "m3") }, domain.ErrMachineRevoked},
		{"mount unknown machine", func() error { return mount.Do(ctx, me, root, "m9") }, store.ErrNotFound},
		{"mount on missing branch", func() error { return mount.Do(ctx, me, "nope", laptop) }, store.ErrNotFound},
		{"focus unmounted", func() error { return NewSetFocus(r, allowAllAccess()).Do(ctx, me, root, domain.Focus{Machine: laptop}) }, domain.ErrMountNotActive},
		{"focus by stranger", func() error { return NewSetFocus(r, allowAllAccess()).Do(ctx, stranger, root, domain.Focus{}) }, domain.ErrForeignOwner},
		{"detach unmounted", func() error { return NewDetachMount(r, allowAllAccess()).Do(ctx, me, root, laptop) }, domain.ErrMountNotActive},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if err := tc.do(); !errors.Is(err, tc.want) {
				t.Fatalf("err = %v, want %v", err, tc.want)
			}
			if s := h.branches.snap(t, root); len(s.Mounts) != 0 || !s.Focus.None() {
				t.Fatalf("branch changed: %+v", s)
			}
		})
	}
}

// Unmounting keeps the focus, so the next call reports the machine
// unmounted rather than running anywhere else.
func TestDetachFocusedMount(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	h := newHarness(t)
	if err := h.apply.Do(ctx, h.settle(root, laptop)); err != nil {
		t.Fatal(err)
	}
	h.branches.conflicts = 1
	if err := NewDetachMount(h.repos(), allowAllAccess()).Do(ctx, me, root, laptop); err != nil {
		t.Fatal(err)
	}
	got, err := NewGetBranchEnv(h.repos(), allowAllAccess()).Do(ctx, me, root)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Mounts) != 0 || got.Focus.Machine != laptop {
		t.Fatalf("branch = %+v, want unmounted with the focus kept", got)
	}
}

func TestSetFocusUnchangedDoesNotWrite(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	h := newHarness(t)
	saves := h.branches.saves
	if err := NewSetFocus(h.repos(), allowAllAccess()).Do(ctx, me, root, domain.Focus{}); err != nil {
		t.Fatal(err)
	}
	if h.branches.saves != saves {
		t.Fatal("setting the current focus wrote the row")
	}
}

// Port of TestMachineMount_SameIDIsNoop, TestMachineMount_MountAuthorizesWithoutSwitching,
// TestMachineMount_UnmountKeepsFocus, TestMachineMount_RejectedMountKeepsPreviousMount,
// TestMachineMount_RejectsForeignRevokedUnknownAndAnonymous and
// TestGetMountedMachine_HidesRevokedAndForeign: the old per-conversation
// machine slot. Mounting replaces the mounted machine without moving the
// focus; "" unmounts and keeps it; a machine the caller cannot use is
// ErrForeignOwner and changes nothing; a revoked mount reads as none.
func TestSessionMachine(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	h := newHarness(t)
	h.machines["m2"] = domain.MachineInfo{Machine: "m2", Owner: owner}
	h.machines["mx"] = domain.MachineInfo{Machine: "mx", Owner: "o2"}
	h.machines["mr"] = domain.MachineInfo{Machine: "mr", Owner: owner, Revoked: true}
	u := NewSessionMachine(h.repos(), allowAllAccess(), h.machines, h.clock)
	if err := h.apply.Do(ctx, h.settle(root, laptop)); err != nil {
		t.Fatal(err)
	}
	saves := h.branches.saves
	if err := u.Set(ctx, me, root, laptop); err != nil || h.branches.saves != saves {
		t.Fatalf("same machine = %v, saves %d → %d; want a no-op", err, saves, h.branches.saves)
	}
	if err := u.Set(ctx, me, root, "m2"); err != nil {
		t.Fatal(err)
	}
	if s := h.branches.snap(t, root); s.Focus.Machine != laptop || len(s.Mounts) != 2 || s.Mounts[0].Machine != laptop || s.Mounts[1].Machine != "m2" {
		t.Fatalf("after mounting m2: %+v; want m1+m2 mounted and focus kept", s)
	}
	for _, m := range []kernel.MachineID{"mx", "mr", "m9"} {
		if err := u.Set(ctx, me, root, m); !errors.Is(err, domain.ErrForeignOwner) {
			t.Fatalf("mount %s = %v, want ErrForeignOwner", m, err)
		}
	}
	if err := u.Set(ctx, kernel.Principal{}, root, "m2"); !errors.Is(err, domain.ErrForeignOwner) {
		t.Fatalf("anonymous = %v", err)
	}
	if err := u.Set(ctx, me, "nope", "m2"); !errors.Is(err, domain.ErrForeignOwner) {
		t.Fatalf("unknown branch = %v", err)
	}
	if got, err := u.Get(ctx, me, root); err != nil || got != laptop {
		t.Fatalf("Get = %q, %v; want m1 kept first after the rejected mounts", got, err)
	}
	h.machines[laptop] = domain.MachineInfo{Machine: laptop, Owner: owner, Revoked: true}
	if got, err := u.Get(ctx, me, root); err != nil || got != "" {
		t.Fatalf("Get revoked = %q, %v; want none", got, err)
	}
	if err := u.Set(ctx, me, root, ""); err != nil {
		t.Fatal(err)
	}
	if s := h.branches.snap(t, root); len(s.Mounts) != 0 || s.Focus.Machine != laptop {
		t.Fatalf("after unmount: %+v; want nothing mounted and the focus kept", s)
	}
	if err := u.Set(ctx, me, root, ""); err != nil {
		t.Fatalf("unmount with nothing mounted = %v", err)
	}
	if _, err := u.Get(ctx, kernel.Principal{Owner: "o2"}, root); !errors.Is(err, domain.ErrForeignOwner) {
		t.Fatalf("Get on another's branch = %v", err)
	}
}

func TestGetBranchEnvFiltersRevokedReassignedAndMissingMounts(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	h := newHarness(t)
	if err := h.apply.Do(ctx, h.settle(root, laptop)); err != nil {
		t.Fatal(err)
	}
	get := NewGetBranchEnv(h.repos(), allowAllAccess(), h.machines)
	got, err := get.Do(ctx, me, root)
	if err != nil || len(got.Mounts) != 1 || got.Mounts[0].Machine != laptop {
		t.Fatalf("active mount = %+v, %v", got, err)
	}

	// Revoked machine is filtered out of Mounts.
	h.machines[laptop] = domain.MachineInfo{Machine: laptop, Owner: owner, Revoked: true}
	got, err = get.Do(ctx, me, root)
	if err != nil || len(got.Mounts) != 0 {
		t.Fatalf("revoked mount = %+v, %v; want empty Mounts", got, err)
	}

	// Reassigned machine is filtered out of Mounts.
	h.machines[laptop] = domain.MachineInfo{Machine: laptop, Owner: "o2"}
	got, err = get.Do(ctx, me, root)
	if err != nil || len(got.Mounts) != 0 {
		t.Fatalf("reassigned mount = %+v, %v; want empty Mounts", got, err)
	}

	// Deleted/unknown machine is filtered out of Mounts.
	delete(h.machines, laptop)
	got, err = get.Do(ctx, me, root)
	if err != nil || len(got.Mounts) != 0 {
		t.Fatalf("missing mount = %+v, %v; want empty Mounts", got, err)
	}
}

func TestDetachMountClearIsIdempotent(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	h := newHarness(t)
	if err := h.apply.Do(ctx, h.settle(root, laptop)); err != nil {
		t.Fatal(err)
	}
	detach := NewDetachMount(h.repos(), allowAllAccess())
	if err := detach.Clear(ctx, me, root); err != nil {
		t.Fatal(err)
	}
	if s := h.branches.snap(t, root); len(s.Mounts) != 0 || s.Focus.Machine != laptop {
		t.Fatalf("after clear = %+v; want unmounted with focus kept", s)
	}
	saves := h.branches.saves
	if err := detach.Clear(ctx, me, root); err != nil || h.branches.saves != saves {
		t.Fatalf("second clear = %v, saves %d -> %d; want no-op", err, saves, h.branches.saves)
	}
	if err := detach.Clear(ctx, kernel.Principal{Owner: "o2"}, root); !errors.Is(err, domain.ErrForeignOwner) {
		t.Fatalf("foreign clear = %v, want ErrForeignOwner", err)
	}
	if err := detach.Clear(ctx, me, "missing"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("missing branch clear = %v, want ErrNotFound", err)
	}
}

func allowAllAccess() *actapp.BranchAccess {
	return actapp.NewBranchAccess(fakeEnvReadDB{}, actapp.NewGetSessions(func(_ store.Snapshot, q actapp.SessionPage) ([]actapp.SessionEntry, error) {
		return []actapp.SessionEntry{{Tree: q.Tree, Branch: q.Branch}}, nil
	}))
}

type fakeEnvReadDB struct{ store.DB }

func (fakeEnvReadDB) Read(ctx context.Context, fn func(context.Context, store.Snapshot) error) error {
	return fn(ctx, nil)
}

// TestBranchEnvHidesNonVisibleBranch verifies that every public
// branch-environment use case, given the branch access it requires, refuses
// a branch access does not list (hidden or deleted) even when an
// environment_branches row exists for it, while visible branches remain
// accessible.
func TestBranchEnvHidesNonVisibleBranch(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	h := newHarness(t)
	hidden := kernel.BranchID("b-legacy-hidden")
	if _, err := InheritFocus(ctx, h.branches, owner, tree, root, hidden); err != nil {
		t.Fatalf("seed legacy hidden env row: %v", err)
	}
	access := actapp.NewBranchAccess(fakeEnvReadDB{}, actapp.NewGetSessions(func(_ store.Snapshot, q actapp.SessionPage) ([]actapp.SessionEntry, error) {
		if q.Owner == owner && q.Branch == root {
			return []actapp.SessionEntry{{Tree: tree, Branch: root}}, nil
		}
		return nil, nil
	}))
	repos := Repos{Branches: h.branches}

	// Visible branch works across all public use cases.
	if _, err := NewGetBranchEnv(repos, access, h.machines).Do(ctx, me, root); err != nil {
		t.Fatalf("GetBranchEnv(visible) = %v", err)
	}
	if err := NewMountMachine(repos, access, h.machines, h.clock).Do(ctx, me, root, laptop); err != nil {
		t.Fatalf("MountMachine(visible) = %v", err)
	}
	if _, err := NewSessionMachine(repos, access, h.machines, h.clock).Get(ctx, me, root); err != nil {
		t.Fatalf("SessionMachine.Get(visible) = %v", err)
	}

	// Legacy hidden branch row is refused with ErrForeignOwner on every public op.
	if _, err := NewGetBranchEnv(repos, access, h.machines).Do(ctx, me, hidden); !errors.Is(err, domain.ErrForeignOwner) {
		t.Fatalf("GetBranchEnv(hidden) = %v, want ErrForeignOwner", err)
	}
	if err := NewSetFocus(repos, access).Do(ctx, me, hidden, domain.Focus{}); !errors.Is(err, domain.ErrForeignOwner) {
		t.Fatalf("SetFocus(hidden) = %v, want ErrForeignOwner", err)
	}
	if err := NewMountMachine(repos, access, h.machines, h.clock).Do(ctx, me, hidden, laptop); !errors.Is(err, domain.ErrForeignOwner) {
		t.Fatalf("MountMachine(hidden) = %v, want ErrForeignOwner", err)
	}
	if err := NewDetachMount(repos, access).Clear(ctx, me, hidden); !errors.Is(err, domain.ErrForeignOwner) {
		t.Fatalf("DetachMount.Clear(hidden) = %v, want ErrForeignOwner", err)
	}
	sm := NewSessionMachine(repos, access, h.machines, h.clock)
	if _, err := sm.Get(ctx, me, hidden); !errors.Is(err, domain.ErrForeignOwner) {
		t.Fatalf("SessionMachine.Get(hidden) = %v, want ErrForeignOwner", err)
	}
	if err := sm.Set(ctx, me, hidden, laptop); !errors.Is(err, domain.ErrForeignOwner) {
		t.Fatalf("SessionMachine.Set(hidden) = %v, want ErrForeignOwner", err)
	}
}

func TestSessionMachinePrepareInitialAndInitBranchEnv(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	h := newHarness(t)
	const second = kernel.MachineID("m2")
	const foreign = kernel.MachineID("mx")
	h.machines[second] = domain.MachineInfo{Machine: second, Owner: owner}
	h.machines[foreign] = domain.MachineInfo{Machine: foreign, Owner: "o2"}
	sm := NewSessionMachine(h.repos(), allowAllAccess(), h.machines, h.clock)

	// Valid multi-machine initial set focusing the first machine and suppressing an unmounted default.
	prepared, err := sm.PrepareInitial(ctx, me, InitialBranchEnvInput{
		MachineIDs:          []kernel.MachineID{laptop, second, laptop},
		UnmountedMachineIDs: []kernel.MachineID{"m-default-removed", second},
		Focus:               &InitialFocus{Kind: "machine", MachineID: laptop},
	})
	if err != nil {
		t.Fatalf("PrepareInitial = %v", err)
	}
	if len(prepared.Machines) != 2 || prepared.FocusMachine != laptop || len(prepared.Unmounted) != 1 || prepared.Unmounted[0] != "m-default-removed" {
		t.Fatalf("prepared = %+v", prepared)
	}

	bNew := kernel.BranchID("b-init-multi")
	e, err := InitBranchEnv(ctx, h.branches, owner, tree, "", bNew, domain.PersonalBoundary(), &prepared, h.clock.Now())
	if err != nil {
		t.Fatalf("InitBranchEnv = %v", err)
	}
	if !e.Mounted(laptop) || !e.Mounted(second) || e.Focus().Machine != laptop || !e.WasUnmounted("m-default-removed") {
		t.Fatalf("initialized branch = %+v", e.Snapshot())
	}

	// Explicit manual mounts are also allowed when starting locked.
	bLocked := kernel.BranchID("b-init-locked")
	lockedEnv, err := InitBranchEnv(ctx, h.branches, owner, tree, "", bLocked, domain.IsolatedBoundary("lock-"+string(tree)), &prepared, h.clock.Now())
	if err != nil {
		t.Fatalf("InitBranchEnv locked = %v", err)
	}
	if !lockedEnv.EnvLocked() || !lockedEnv.Mounted(laptop) || !lockedEnv.Mounted(second) || lockedEnv.Focus().Machine != laptop {
		t.Fatalf("locked initialized branch = %+v", lockedEnv.Snapshot())
	}

	// Focusing an unmounted machine or passing a foreign/revoked machine is rejected.
	if _, err := sm.PrepareInitial(ctx, me, InitialBranchEnvInput{
		MachineIDs: []kernel.MachineID{laptop},
		Focus:      &InitialFocus{Kind: "machine", MachineID: second},
	}); !errors.Is(err, ErrInvalidInitialEnv) {
		t.Fatalf("focus unmounted = %v, want ErrInvalidInitialEnv", err)
	}
	if _, err := sm.PrepareInitial(ctx, me, InitialBranchEnvInput{
		MachineIDs: []kernel.MachineID{foreign},
	}); !errors.Is(err, domain.ErrForeignOwner) {
		t.Fatalf("foreign machine = %v, want ErrForeignOwner", err)
	}
	if _, err := sm.PrepareInitial(ctx, me, InitialBranchEnvInput{
		Focus: &InitialFocus{Kind: "sandbox"},
	}); !errors.Is(err, ErrNoSandbox) {
		t.Fatalf("sandbox focus without lifecycle = %v, want ErrNoSandbox", err)
	}
}

type staticOnlineStatus struct {
	online map[kernel.MachineID]bool
}

func (s staticOnlineStatus) ListMachines(context.Context, kernel.Principal) ([]machinedomain.StatusView, error) {
	out := make([]machinedomain.StatusView, 0, len(s.online))
	for id, on := range s.online {
		p := machinedomain.PresenceOffline
		if on {
			p = machinedomain.PresenceOnline
		}
		out = append(out, machinedomain.StatusView{ID: id, Owner: owner, Presence: p})
	}
	return out, nil
}

func (s staticOnlineStatus) GetStatus(_ context.Context, _ kernel.OwnerID, id kernel.MachineID) (machinedomain.StatusView, error) {
	p := machinedomain.PresenceOffline
	if s.online[id] {
		p = machinedomain.PresenceOnline
	}
	return machinedomain.StatusView{ID: id, Owner: owner, Presence: p}, nil
}

func TestDetachMountSkipsOfflineMachinesForFallbackFocus(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	h := newHarness(t)
	const offM = kernel.MachineID("m-off")
	const onM = kernel.MachineID("m-on")
	h.machines[offM] = domain.MachineInfo{Machine: offM, Owner: owner}
	h.machines[onM] = domain.MachineInfo{Machine: onM, Owner: owner}
	sm := NewSessionMachine(h.repos(), allowAllAccess(), h.machines, h.clock)
	prepared, err := sm.PrepareInitial(ctx, me, InitialBranchEnvInput{
		MachineIDs: []kernel.MachineID{laptop, offM, onM},
		Focus:      &InitialFocus{Kind: "machine", MachineID: laptop},
	})
	if err != nil {
		t.Fatal(err)
	}
	b := kernel.BranchID("b-detach-offline")
	if _, err := InitBranchEnv(ctx, h.branches, owner, tree, "", b, domain.PersonalBoundary(), &prepared, h.clock.Now()); err != nil {
		t.Fatal(err)
	}
	detach := NewDetachMount(h.repos(), allowAllAccess()).WithStatus(staticOnlineStatus{
		online: map[kernel.MachineID]bool{laptop: true, offM: false, onM: true},
	})
	if err := detach.Do(ctx, me, b, laptop); err != nil {
		t.Fatalf("DetachMount = %v", err)
	}
	got, _, err := h.branches.Get(ctx, b)
	if err != nil {
		t.Fatal(err)
	}
	if got.Focus().Machine != onM {
		t.Fatalf("fallback focus = %q, want online %q (skipping offline %q)", got.Focus().Machine, onM, offM)
	}
}
