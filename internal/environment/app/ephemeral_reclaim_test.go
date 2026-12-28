//go:build darwin || linux

package app_test

import (
	"testing"

	"github.com/mochyai/mochy/internal/environment/app"
	"github.com/mochyai/mochy/internal/environment/domain"
	"github.com/mochyai/mochy/internal/kernel"
)

func TestLifecycleReclaimEphemeralForTreeAndBranches(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	rig := newLifecycleRig(t, false, false)

	owner := kernel.OwnerID("alice")
	treeA := kernel.TreeID("tree-a")
	branchA1 := kernel.BranchID("br-a1")
	branchA2 := kernel.BranchID("br-a2")

	// 1. Personal persistent workspace tied to treeA: must NEVER be reclaimed.
	pers, err := rig.lc.AcquireAndOpen(ctx, app.AcquireReq{
		Owner:          owner,
		Primary:        true,
		Boundary:       domain.PersonalBoundary(),
		Persistent:     true,
		SourceTreeID:   treeA,
		SourceBranchID: branchA1,
	})
	if err != nil {
		t.Fatalf("acquire persistent: %v", err)
	}
	pers.Release()

	// 2. Personal ephemeral sandbox tied to treeA/branchA1: reclaimed by ReclaimEphemeralForBranches.
	ephB1, err := rig.lc.AcquireAndOpen(ctx, app.AcquireReq{
		Owner:          owner,
		Boundary:       domain.PersonalBoundary(),
		Persistent:     false,
		SourceTreeID:   treeA,
		SourceBranchID: branchA1,
	})
	if err != nil {
		t.Fatalf("acquire personal ephemeral: %v", err)
	}
	ephB1.Release()

	// 3. Isolated ephemeral sandbox tied to treeA/branchA2: reclaimed by ReclaimEphemeralForTree.
	ephB2, err := rig.lc.AcquireAndOpen(ctx, app.AcquireReq{
		Owner:          owner,
		Boundary:       domain.IsolatedBoundary("bnd-a2"),
		Persistent:     false,
		SourceTreeID:   treeA,
		SourceBranchID: branchA2,
	})
	if err != nil {
		t.Fatalf("acquire isolated ephemeral: %v", err)
	}
	ephB2.Release()

	if err := rig.lc.ReclaimEphemeralForBranches(ctx, owner, []kernel.BranchID{branchA1}); err != nil {
		t.Fatalf("ReclaimEphemeralForBranches: %v", err)
	}
	if got, err := rig.worldsRepo.Get(ctx, ephB1.Row.ID); err != nil || !got.Reclaimed() {
		t.Fatalf("branchA1 ephemeral world = %+v %v, want reclaimed", got, err)
	}
	if got, err := rig.worldsRepo.Get(ctx, ephB2.Row.ID); err != nil || got.Reclaimed() {
		t.Fatalf("branchA2 ephemeral world = %+v %v, want still live", got, err)
	}
	if got, err := rig.worldsRepo.Get(ctx, pers.Row.ID); err != nil || got.Reclaimed() {
		t.Fatalf("persistent world = %+v %v, want still live", got, err)
	}

	if err := rig.lc.ReclaimEphemeralForTree(ctx, owner, treeA); err != nil {
		t.Fatalf("ReclaimEphemeralForTree: %v", err)
	}
	if got, err := rig.worldsRepo.Get(ctx, ephB2.Row.ID); err != nil || !got.Reclaimed() {
		t.Fatalf("treeA ephemeral world = %+v %v, want reclaimed", got, err)
	}
	if got, err := rig.worldsRepo.Get(ctx, pers.Row.ID); err != nil || got.Reclaimed() {
		t.Fatalf("persistent world = %+v %v, want still live after tree purge", got, err)
	}
}
