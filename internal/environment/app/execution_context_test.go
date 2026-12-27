//go:build darwin || linux

package app_test

import (
	"context"
	"errors"
	"testing"

	"github.com/mochyai/mochy/internal/environment/app"
	"github.com/mochyai/mochy/internal/environment/domain"
	"github.com/mochyai/mochy/internal/execenv"
	"github.com/mochyai/mochy/internal/kernel"
	machinedomain "github.com/mochyai/mochy/internal/machine/domain"
	"github.com/mochyai/mochy/internal/store"
)

func TestExecutionContextReusesExistingPrimaryWithoutFocus(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	rig := newLifecycleRig(t, true, true)
	e := domain.NewBranchEnv("branch", "alice", "tree")
	before, err := rig.resolve.ExecutionContext(ctx, e)
	if err != nil || before.Target.ID != "" || before.CreateKind != domain.LifecyclePersistentWorkspace {
		t.Fatalf("before workspace exists: %+v, %v", before, err)
	}
	if _, err := rig.worldsRepo.DefaultPrimary(ctx, "alice"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("context read created a workspace: %v", err)
	}
	opened, err := rig.lc.AcquireAndOpen(ctx, app.AcquireReq{Owner: "alice", Primary: true, Persistent: true, Name: "Development"})
	if err != nil {
		t.Fatal(err)
	}
	opened.Release()
	stopped, err := rig.lc.Sleep(ctx, kernel.Principal{Owner: "alice"}, opened.Row.ID, true)
	if err != nil {
		t.Fatal(err)
	}
	got, err := rig.resolve.ExecutionContext(ctx, e)
	want := app.EnvironmentRef{ID: opened.Row.ID, Name: "Development", Kind: domain.LifecyclePersistentWorkspace, Image: "debian:bookworm-slim"}
	if err != nil || got.Target != want || !got.Predicted || got.CreateKind != "" {
		t.Fatalf("sleeping primary: %+v, %v; target want %+v (predicted=true)", got, err, want)
	}
	if _, err := rig.repos.Branches.Save(ctx, e, 0); err != nil {
		t.Fatal(err)
	}
	cur, err := rig.resolve.Current(ctx, kernel.Principal{Owner: "alice"}, e.Branch())
	if err != nil || cur.Kind != app.CurrentSandbox || cur.WorldID != opened.Row.ID || !cur.Predicted {
		t.Fatalf("Current sleeping primary: %+v, %v; want WorldID=%s Predicted=true", cur, err, opened.Row.ID)
	}
	// Once explicitly mounted by the user, the same primary is the active target (Predicted=false).
	e.MountWorld(opened.Row.ID)
	if _, err := rig.repos.Branches.Save(ctx, e, 1); err != nil {
		t.Fatal(err)
	}
	gotMounted, err := rig.resolve.ExecutionContext(ctx, e)
	if err != nil || gotMounted.Target != want || gotMounted.Predicted {
		t.Fatalf("explicitly mounted primary: %+v, %v; want Predicted=false", gotMounted, err)
	}
	curMounted, err := rig.resolve.Current(ctx, kernel.Principal{Owner: "alice"}, e.Branch())
	if err != nil || curMounted.Kind != app.CurrentSandbox || curMounted.WorldID != opened.Row.ID || curMounted.Predicted {
		t.Fatalf("Current mounted primary: %+v, %v; want WorldID=%s Predicted=false", curMounted, err, opened.Row.ID)
	}
	after, err := rig.worldsRepo.Get(ctx, opened.Row.ID)
	if err != nil || after.StoppedAt.IsZero() || !after.StoppedAt.Equal(stopped.StoppedAt) {
		t.Fatalf("context read changed sleeping workspace: %+v, %v", after, err)
	}
}

func TestExecutionContextSeparatesSelectedComputerFromApprovedWorlds(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	rig := newLifecycleRig(t, true, true)
	rig.machines.items["m-paired"] = machinedomain.RestoreMachine(machinedomain.MachineSnapshot{
		ID: "m-paired", Owner: "alice", Origin: machinedomain.OriginPaired, Name: "Mac mini",
		Capabilities: machinedomain.Capabilities{OS: "darwin", Arch: "arm64"},
		Meta:         machinedomain.Metadata{Shell: "/bin/zsh", WorkDir: "/work/notes"},
	})
	e := domain.NewBranchEnv("branch", "alice", "tree")
	if err := e.ApplyApproval(domain.MachineInfo{Machine: "m-paired", Owner: "alice"}, rig.clock.Now()); err != nil {
		t.Fatal(err)
	}
	w, err := rig.lc.AcquireAndOpen(ctx, app.AcquireReq{Owner: "alice", Primary: true, Persistent: true, Name: "Development"})
	if err != nil {
		t.Fatal(err)
	}
	w.Release()
	e.MountWorld(w.Row.ID)
	e.MountWorld("deleted")
	e.SetEnvLocked(true)

	got, err := rig.resolve.ExecutionContext(ctx, e)
	desktop := app.EnvironmentRef{ID: "m-paired", Name: "Mac mini", Kind: "user_machine",
		OS: "darwin", Arch: "arm64", Shell: "/bin/zsh", WorkDir: "/work/notes"}
	primary := app.EnvironmentRef{ID: w.Row.ID, Name: "Development", Kind: domain.LifecyclePersistentWorkspace, Image: "debian:bookworm-slim"}
	if err != nil || got.Target != desktop || got.Predicted || got.CreateKind != "" || len(got.Approved) != 2 || got.Approved[0] != desktop || got.Approved[1] != primary {
		t.Fatalf("focus and approvals: %+v, %v", got, err)
	}
}

func TestComputerFocusListsOnlyAccessibleWorkspaces(t *testing.T) {
	ctx := t.Context()
	var snapshot store.Snapshot
	var lookupErr error
	allowed, calls := true, 0
	rig := newLifecycleRigWithGate(t, true, true, func(_ context.Context, sn store.Snapshot, owner kernel.OwnerID) (bool, error) {
		if owner != "alice" || sn != snapshot {
			t.Fatal("unexpected owner or snapshot")
		}
		calls++
		return allowed, lookupErr
	})
	e := domain.NewBranchEnv("branch", "alice", "tree")
	if err := e.ApplyApproval(domain.MachineInfo{Machine: "m-paired", Owner: "alice"}, rig.clock.Now()); err != nil {
		t.Fatal(err)
	}
	if v, err := rig.resolve.ExecutionContext(ctx, e); err != nil || v.Target.ID != "m-paired" || v.NoSandbox || calls != 0 {
		t.Fatal(v, err, calls)
	}
	w, err := rig.lc.AcquireAndOpen(ctx, app.AcquireReq{Owner: "alice", Primary: true, Persistent: true, Name: "Development"})
	if err != nil {
		t.Fatal(err)
	}
	w.Release()
	e.MountWorld(w.Row.ID)
	e.MountWorld("missing")
	check := func(visible bool) {
		t.Helper()
		before := calls
		if err := rig.db.Read(ctx, func(ctx context.Context, sn store.Snapshot) error {
			snapshot = sn
			v, err := rig.resolve.ExecutionContextAt(ctx, sn, e)
			if err != nil {
				return err
			}
			if v.Target.ID != "m-paired" || calls != before+1 || v.NoSandbox == visible || len(v.Approved) == 0 || v.Approved[0] != v.Target {
				t.Errorf("computer focus: %+v, checks=%d", v, calls-before)
			}
			if visible && (len(v.Approved) != 2 || v.Approved[1].ID != w.Row.ID) || !visible && len(v.Approved) != 1 {
				t.Errorf("workspace visible=%v, got %+v", visible, v.Approved)
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
	}
	check(true)
	allowed = false
	check(false)
	lookupErr = errors.New("policy unavailable")
	check(false)
	allowed, lookupErr = true, nil
	check(true)
}

func TestExecutionContextPredictsAndReusesIsolatedWorld(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	rig := newLifecycleRig(t, true, true)
	e, err := domain.NewBranchEnvWithBoundary("branch", "alice", "tree", domain.IsolatedBoundary("isolated"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := rig.repos.Branches.Save(ctx, e, 0); err != nil {
		t.Fatal(err)
	}
	before, err := rig.resolve.ExecutionContext(ctx, e)
	if err != nil || before.Target.ID != "" || before.CreateKind != domain.LifecycleEphemeralSandbox {
		t.Fatalf("uncreated isolated world: %+v, %v", before, err)
	}
	world, err := rig.resolve.Do(ctx, e.Branch())
	if err != nil {
		t.Fatal(err)
	}
	target, err := app.ResolveCallTarget(ctx, app.CallWorld(world))
	if err != nil || target.WorldID == "" {
		t.Fatalf("resolve real execution target: %+v, %v", target, err)
	}
	// e still has no focus, as in a new call resolving by its isolated key.
	after, err := rig.resolve.ExecutionContext(ctx, e)
	if err != nil || after.Target.ID != target.WorldID || after.Target.Kind != domain.LifecycleEphemeralSandbox || after.Target.Name == "" || after.CreateKind != "" {
		t.Fatalf("reuse isolated world: %+v, %v; want %s", after, err, target.WorldID)
	}
}

func TestExecutionContextDoesNotPredictCreationForLegacyKey(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	rig := newLifecycleRig(t, true, true)
	e := domain.NewBranchEnv("branch", "alice", "tree")
	e.FocusSandbox(domain.SandboxFocus{Key: "old-world"})
	got, err := rig.resolve.ExecutionContext(ctx, e)
	if err != nil || got.Target.Kind != domain.LifecycleEphemeralSandbox || got.Target.ID != "" || got.CreateKind != "" {
		t.Fatalf("legacy world may still be adopted: %+v, %v", got, err)
	}
}

func TestExecutionContextDoesNotPromiseFallbackForMissingFocus(t *testing.T) {
	t.Parallel()
	rig := newLifecycleRig(t, true, true)
	e := domain.NewBranchEnv("branch", "alice", "tree")
	e.FocusWorld("missing", domain.SandboxFocus{})
	got, err := rig.resolve.ExecutionContext(t.Context(), e)
	if err != nil || got.Target.ID != "" || got.CreateKind != "" || got.NoSandbox {
		t.Fatalf("missing focus: %+v, %v", got, err)
	}
}

func TestExecutionContextReportsNoSandboxWhenUnconfigured(t *testing.T) {
	t.Parallel()
	rig := newLifecycleRig(t, true, true)
	noSB, err := app.NewResolveWorld(rig.repos, app.Worlds{app.MachineProvider: execenv.Driver{}}, app.SandboxPlan{}, rig.machines, rig.machines, nil)
	if err != nil {
		t.Fatal(err)
	}
	e := domain.NewBranchEnv("branch", "alice", "tree")
	got, err := noSB.ExecutionContext(t.Context(), e)
	if err != nil || !got.NoSandbox {
		t.Fatalf("no-sandbox ExecutionContext = %+v, %v; want NoSandbox=true", got, err)
	}
}
