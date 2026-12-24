//go:build darwin || linux

package app

import (
	"context"
	"errors"
	"testing"

	"github.com/mochyai/mochy/internal/environment/domain"
	"github.com/mochyai/mochy/internal/execenv"
	"github.com/mochyai/mochy/internal/execenv/fake"
	"github.com/mochyai/mochy/internal/kernel"
)

type stubWorld struct{ execenv.World }

func TestPinWorldPassThroughNonLazy(t *testing.T) {
	t.Parallel()
	if err := PinWorld(context.Background(), stubWorld{}); err != nil {
		t.Fatalf("PinWorld(stubWorld) = %v, want nil", err)
	}
	if err := PinWorld(context.Background(), nil); err != nil {
		t.Fatalf("PinWorld(nil) = %v, want nil", err)
	}
}

func TestPinWorldFixesTargetAndPreservesBranchCache(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	h := newHarness(t)
	m2 := kernel.MachineID("m2")
	h.machines[m2] = domain.MachineInfo{Machine: m2, Owner: owner}
	if err := h.apply.Do(ctx, h.settle(root, laptop)); err != nil {
		t.Fatal(err)
	}

	roundWorld, err := h.resolve.Do(ctx, root)
	if err != nil {
		t.Fatal(err)
	}

	// Open m1 once so branchOpener caches m1; a pinned call for m1 must reuse
	// b.world without an extra Ensure.
	probe1 := CallWorld(roundWorld)
	if _, err := probe1.FS().Resolve(ctx, "x"); err != nil {
		t.Fatal(err)
	}
	ensuresAfterM1 := h.worlds.ensures

	pinnedSame := CallWorld(roundWorld)
	if err := PinWorld(ctx, pinnedSame); err != nil {
		t.Fatal(err)
	}
	if _, err := pinnedSame.FS().Resolve(ctx, "same"); err != nil {
		t.Fatal(err)
	}
	if h.worlds.ensures != ensuresAfterM1 {
		t.Fatalf("openPinned on cached machine did extra Ensure: got %d, want %d", h.worlds.ensures, ensuresAfterM1)
	}

	// Pin a call while focused on m1 (before it opens), then switch branch to m2
	// and open m2 so branchOpener caches m2.
	pinnedOld := CallWorld(roundWorld)
	if err := PinWorld(ctx, pinnedOld); err != nil {
		t.Fatal(err)
	}
	if err := h.apply.Do(ctx, h.settle(root, m2)); err != nil {
		t.Fatal(err)
	}
	onM2 := CallWorld(roundWorld)
	tgM2, err := onM2.FS().Resolve(ctx, "m2.txt")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := onM2.FS().Write(ctx, tgM2, []byte("b"), execenv.Any()); err != nil {
		t.Fatal(err)
	}
	ensuresAfterM2 := h.worlds.ensures

	// Now pinnedOld runs its first FS op: it must write to m1, NOT m2, and must
	// NOT overwrite branchOpener's m2 cache.
	tgOld, err := pinnedOld.FS().Resolve(ctx, "m1.txt")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pinnedOld.FS().Write(ctx, tgOld, []byte("a"), execenv.Any()); err != nil {
		t.Fatal(err)
	}
	if got := pinnedOld.(*lazyWorld).EnvironmentID(); got != string(laptop) {
		t.Fatalf("pinnedOld EnvironmentID = %q, want %q", got, laptop)
	}

	// Verify file landed on m1 and NOT on m2.
	tgM2Check, err := onM2.FS().Resolve(ctx, "m1.txt")
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := onM2.FS().Read(ctx, tgM2Check, 0, 10); err == nil {
		t.Fatal("m1.txt unexpectedly exists on m2")
	}
	if got, _, err := pinnedOld.FS().Read(ctx, tgOld, 0, 10); err != nil || string(got) != "a" {
		t.Fatalf("m1.txt read = %q, %v; want a", got, err)
	}

	// Next call on roundWorld must still reuse branchOpener's cached m2 without
	// another Ensure.
	ensuresBeforeNextM2 := h.worlds.ensures
	nextM2 := CallWorld(roundWorld)
	if _, err := nextM2.FS().Resolve(ctx, "m2.txt"); err != nil {
		t.Fatal(err)
	}
	if h.worlds.ensures != ensuresBeforeNextM2 || ensuresBeforeNextM2 < ensuresAfterM2 {
		t.Fatalf("branchOpener cache was clobbered by openPinned: ensures %d -> %d", ensuresBeforeNextM2, h.worlds.ensures)
	}
	if got := nextM2.(*lazyWorld).EnvironmentID(); got != string(m2) {
		t.Fatalf("nextM2 EnvironmentID = %q, want %q", got, m2)
	}
}

// TestPinWorldDestroyedSandboxReturnsNotFound verifies that a pinned call
// targeting a switched-to sandbox that is destroyed before the call's first FS
// op fails explicitly with execenv.ErrNotFound instead of falling back to the
// branch's default sandbox or mutating branch focus.
func TestPinWorldDestroyedSandboxReturnsNotFound(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	h := newSandboxHarness(t, true)
	other := h.inv.add(t, owner, tree)
	if _, err := h.sb.Switch(ctx, me, root, other); err != nil {
		t.Fatal(err)
	}
	roundWorld, err := h.resolve.Do(ctx, root)
	if err != nil {
		t.Fatal(err)
	}
	pinned := CallWorld(roundWorld)
	if err := PinWorld(ctx, pinned); err != nil {
		t.Fatal(err)
	}
	savesAfterPin := h.branches.saves
	if err := h.inv.Destroy(ctx, execenv.Ref{Provider: fake.ProviderID, Handle: other}); err != nil {
		t.Fatal(err)
	}
	if _, err := pinned.FS().Resolve(ctx, "x"); !errors.Is(err, execenv.ErrNotFound) {
		t.Fatalf("pinned Resolve after sandbox destroy = %v, want execenv.ErrNotFound", err)
	}
	if h.branches.saves != savesAfterPin {
		t.Fatalf("pinned sandbox failure mutated branch: saves %d -> %d", savesAfterPin, h.branches.saves)
	}
	if got := h.branches.snap(t, root).Focus.Sandbox.Handle; got != other {
		t.Fatalf("focus sandbox handle = %q, want %q (no fallback rewrite)", got, other)
	}
}

// TestPinWorldReadOnlyOnUnfocusedBranchWithDefaultMachine verifies that
// PinWorld on an unfocused branch with an owner default machine does not save
// or mutate branch focus; focus is persisted only when the pinned world is
// actually opened (and still without clobbering a later explicit focus).
func TestPinWorldReadOnlyOnUnfocusedBranchWithDefaultMachine(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	h := newHarness(t)
	h.defaults[owner] = laptop
	savesBefore := h.branches.saves

	roundWorld, err := h.resolve.Do(ctx, root)
	if err != nil {
		t.Fatal(err)
	}
	pinned := CallWorld(roundWorld)
	if err := PinWorld(ctx, pinned); err != nil {
		t.Fatalf("PinWorld: %v", err)
	}
	if h.branches.saves != savesBefore {
		t.Fatalf("PinWorld saved unfocused branch: saves %d -> %d", savesBefore, h.branches.saves)
	}
	if f := h.branches.snap(t, root).Focus; f != (domain.Focus{}) {
		t.Fatalf("PinWorld mutated unfocused branch focus to %+v", f)
	}

	// Opening the pinned world while still unfocused persists the deferred pin.
	if _, err := pinned.FS().Resolve(ctx, "x"); err != nil {
		t.Fatalf("pinned Resolve: %v", err)
	}
	if got := h.branches.snap(t, root).Focus.Machine; got != laptop {
		t.Fatalf("focus after opening pinned default = %q, want %q", got, laptop)
	}
}
