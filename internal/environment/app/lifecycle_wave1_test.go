//go:build darwin || linux

package app_test

import (
	"context"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/environment/app"
	"github.com/mochyai/mochy/internal/environment/domain"
	"github.com/mochyai/mochy/internal/kernel"
)

func TestNeutralNamingRenameCountdownsAndUniqueDelegateWorldKeys(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	rig := newLifecycleRig(t, true, false)
	alice := kernel.Principal{Owner: "alice"}

	// Create three persistent workspaces with blank name -> neutral auto-naming.
	var ids []string
	var names []string
	for i := range 3 {
		d, err := rig.lc.CreateUserWorld(ctx, alice, app.CreateWorldReq{
			Persistent:                  true,
			ConfirmAdditionalPersistent: i > 0,
		})
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, d.World.ID)
		names = append(names, d.World.Name)
		if d.World.Lifecycle() != domain.LifecyclePersistentWorkspace {
			t.Fatalf("lifecycle = %q, want %q", d.World.Lifecycle(), domain.LifecyclePersistentWorkspace)
		}
		if !d.NeverAutoDestroy || !d.AutoDestroyAt.IsZero() {
			t.Fatalf("persistent workspace countdowns = never:%v destroy:%v, want never=true destroy=zero", d.NeverAutoDestroy, d.AutoDestroyAt)
		}
		if d.IdleTimeoutSec <= 0 || d.IdleSleepAt.IsZero() {
			t.Fatalf("running workspace idle countdown = sec:%d at:%v, want positive and non-zero", d.IdleTimeoutSec, d.IdleSleepAt)
		}
	}
	wantNames := []string{"工作区", "工作区 2", "工作区 3"}
	for i, want := range wantNames {
		if names[i] != want {
			t.Fatalf("workspace %d name = %q, want %q", i, names[i], want)
		}
	}

	// RenameWorld updates Name cleanly.
	renamed, err := rig.lc.RenameWorld(ctx, alice, ids[0], "后端 API")
	if err != nil {
		t.Fatal(err)
	}
	if renamed.World.Name != "后端 API" {
		t.Fatalf("renamed.World.Name = %q, want 后端 API", renamed.World.Name)
	}

	// Two isolated branches sharing the same boundary ID must each get a distinct ephemeral sandbox world.
	boundary := domain.IsolatedBoundary("lock-tree-1")
	parent, err := domain.NewBranchEnvWithBoundary("b-parent", "alice", "tree-1", boundary)
	if err != nil {
		t.Fatal(err)
	}
	parent.SetEnvLocked(true)
	if _, err := rig.repos.Branches.Save(ctx, parent, 0); err != nil {
		t.Fatal(err)
	}
	child, err := domain.NewBranchEnvWithBoundary("b-child", "alice", "tree-1", boundary)
	if err != nil {
		t.Fatal(err)
	}
	child.SetEnvLocked(true)
	if _, err := rig.repos.Branches.Save(ctx, child, 0); err != nil {
		t.Fatal(err)
	}

	pw, err := rig.resolve.Do(ctx, "b-parent")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pw.FS().Resolve(ctx, "p.txt"); err != nil {
		t.Fatal(err)
	}
	cw, err := rig.resolve.Do(ctx, "b-child")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := cw.FS().Resolve(ctx, "c.txt"); err != nil {
		t.Fatal(err)
	}
	if pw.Ref().Handle == cw.Ref().Handle {
		t.Fatalf("parent and child isolated branches shared sandbox handle %q; want unique WorldKey per branch", pw.Ref().Handle)
	}

	// Verify ephemeral sandbox detail has lifecycle, source_tree_id, source_branch_id, and stopped retention countdown.
	pSnap, _, err := rig.repos.Branches.Get(ctx, "b-parent")
	if err != nil {
		t.Fatal(err)
	}
	ephemID := pSnap.FocusWorldID()
	if ephemID == "" {
		t.Fatal("parent branch did not record FocusWorldID for ephemeral sandbox")
	}
	detail, err := rig.lc.GetUserWorld(ctx, alice, ephemID)
	if err != nil {
		t.Fatal(err)
	}
	if detail.World.Lifecycle() != domain.LifecycleEphemeralSandbox || detail.NeverAutoDestroy {
		t.Fatalf("ephemeral detail = lifecycle:%q never:%v", detail.World.Lifecycle(), detail.NeverAutoDestroy)
	}
	if detail.World.SourceTreeID != "tree-1" || detail.World.SourceBranchID != "b-parent" {
		t.Fatalf("source provenance = tree:%q branch:%q, want tree-1/b-parent", detail.World.SourceTreeID, detail.World.SourceBranchID)
	}
	if _, err := rig.lc.Sleep(ctx, alice, ephemID, true); err != nil {
		t.Fatal(err)
	}
	stopped, err := rig.lc.GetUserWorld(ctx, alice, ephemID)
	if err != nil {
		t.Fatal(err)
	}
	if stopped.StoppedRetentionSec <= 0 || stopped.AutoDestroyAt.IsZero() || !stopped.IdleSleepAt.IsZero() {
		t.Fatalf("stopped ephemeral countdowns = ret:%d destroy:%v idle:%v", stopped.StoppedRetentionSec, stopped.AutoDestroyAt, stopped.IdleSleepAt)
	}
	if !stopped.AutoDestroyAt.After(rig.clock.Now().Add(-time.Second)) {
		t.Fatalf("AutoDestroyAt = %v, want >= now %v", stopped.AutoDestroyAt, rig.clock.Now())
	}
}
