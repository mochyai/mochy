//go:build darwin || linux

package app_test

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	actapp "github.com/mochyai/mochy/internal/activity/app"
	"github.com/mochyai/mochy/internal/environment/app"
	environmentdata "github.com/mochyai/mochy/internal/environment/data"
	"github.com/mochyai/mochy/internal/environment/domain"
	"github.com/mochyai/mochy/internal/execenv"
	"github.com/mochyai/mochy/internal/execenv/fake"
	"github.com/mochyai/mochy/internal/kernel"
	machinedomain "github.com/mochyai/mochy/internal/machine/domain"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/sqlite"
	"github.com/mochyai/mochy/internal/testkit/logicalclock"
)

type invProvisioner struct {
	*fake.Provisioner
	mu         sync.Mutex
	descs      map[string]execenv.Description
	ensureErr  error
	stopErr    error
	destroyErr error
}

func newInvProvisioner(p *fake.Provisioner) *invProvisioner {
	return &invProvisioner{Provisioner: p, descs: make(map[string]execenv.Description)}
}

func (p *invProvisioner) Driver() execenv.Driver {
	return execenv.Driver{
		Provisioner:   p,
		Inventory:     p,
		Suspender:     p,
		VolumeCleaner: p,
		Dialer:        p,
		DaemonInfo:    p,
	}
}

func (p *invProvisioner) Ensure(ctx context.Context, key execenv.WorldKey, spec execenv.Spec) (execenv.Ref, error) {
	p.mu.Lock()
	injected := p.ensureErr
	p.mu.Unlock()
	if injected != nil {
		return execenv.Ref{}, injected
	}
	ref, err := p.Provisioner.Ensure(ctx, key, spec)
	if err != nil {
		return ref, err
	}
	p.mu.Lock()
	p.descs[ref.Handle] = execenv.Description{
		Ref: ref, Owner: spec.Owner, Label: spec.Label, Key: key,
		Image: spec.Image, State: "running", Status: "Up", Network: spec.NetworkMode,
	}
	p.mu.Unlock()
	return ref, nil
}

func (p *invProvisioner) Stop(ctx context.Context, ref execenv.Ref, grace time.Duration) error {
	p.mu.Lock()
	injected := p.stopErr
	p.mu.Unlock()
	if injected != nil {
		return injected
	}
	if err := p.Provisioner.Stop(ctx, ref, grace); err != nil {
		return err
	}
	p.mu.Lock()
	if d, ok := p.descs[ref.Handle]; ok {
		d.State, d.Status = "exited", "Exited"
		p.descs[ref.Handle] = d
	}
	p.mu.Unlock()
	return nil
}

func (p *invProvisioner) Destroy(ctx context.Context, ref execenv.Ref) error {
	p.mu.Lock()
	injected := p.destroyErr
	p.mu.Unlock()
	if injected != nil {
		return injected
	}
	p.mu.Lock()
	delete(p.descs, ref.Handle)
	p.mu.Unlock()
	return p.Provisioner.Destroy(ctx, ref)
}

func (p *invProvisioner) Describe(_ context.Context, ref execenv.Ref) (execenv.Description, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if d, ok := p.descs[ref.Handle]; ok {
		return d, nil
	}
	for h, d := range p.descs {
		if strings.HasPrefix(h, ref.Handle) {
			return d, nil
		}
	}
	return execenv.Description{}, execenv.ErrNotFound
}

func (p *invProvisioner) Owned(_ context.Context, o kernel.OwnerID) ([]execenv.Description, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	var out []execenv.Description
	for _, d := range p.descs {
		if d.Owner == o {
			out = append(out, d)
		}
	}
	return out, nil
}

type lifecycleRig struct {
	db            store.DB
	repos         app.Repos
	worldsRepo    *environmentdata.WorldsRepo
	providerState *environmentdata.ProviderStateRepo
	previewsRepo  *environmentdata.PreviewsRepo
	sbBackend     *fake.Backend
	sbProvider    *invProvisioner
	machBackend   *fake.Backend
	machProvider  *fake.Provisioner
	lc            *app.Lifecycle
	resolve       *app.ResolveWorld
	sandboxes     *app.Sandboxes
	userEnvs      *app.UserEnvironments
	previews      *app.Previews
	clock         *logicalclock.Clock
	machines      *rigMachines
}

type rigMachines struct {
	items map[kernel.MachineID]*machinedomain.Machine
}

func (m *rigMachines) Machine(_ context.Context, id kernel.MachineID) (*machinedomain.Machine, error) {
	v, ok := m.items[id]
	if !ok {
		return nil, store.ErrNotFound
	}
	return v, nil
}

func (m *rigMachines) OwnedMachines(_ context.Context, o kernel.OwnerID) ([]*machinedomain.Machine, error) {
	var out []*machinedomain.Machine
	for _, v := range m.items {
		if v.Owner() == o {
			out = append(out, v)
		}
	}
	return out, nil
}

func (m *rigMachines) MachineAt(ctx context.Context, _ store.Snapshot, id kernel.MachineID) (*machinedomain.Machine, error) {
	return m.Machine(ctx, id)
}

func (m *rigMachines) OwnedMachinesAt(ctx context.Context, _ store.Snapshot, o kernel.OwnerID) ([]*machinedomain.Machine, error) {
	return m.OwnedMachines(ctx, o)
}

func (m *rigMachines) GetStatus(_ context.Context, o kernel.OwnerID, id kernel.MachineID) (machinedomain.StatusView, error) {
	v, ok := m.items[id]
	if !ok || v.Owner() != o {
		return machinedomain.StatusView{}, machinedomain.ErrNotOwner
	}
	return machinedomain.StatusView{ID: v.ID(), Owner: v.Owner(), Origin: v.Origin(), Presence: machinedomain.PresenceOnline}, nil
}

func (m *rigMachines) ListMachines(_ context.Context, p kernel.Principal) ([]machinedomain.StatusView, error) {
	var out []machinedomain.StatusView
	for _, v := range m.items {
		if v.Owner() == p.Owner {
			out = append(out, machinedomain.StatusView{ID: v.ID(), Owner: v.Owner(), Origin: v.Origin(), Presence: machinedomain.PresenceOnline})
		}
	}
	return out, nil
}

func newLifecycleRig(t *testing.T, auth bool, requireFirewall bool) *lifecycleRig {
	t.Helper()
	return newLifecycleRigWithGate(t, auth, requireFirewall, nil)
}

func newLifecycleRigWithGate(t *testing.T, auth, requireFirewall bool, gate app.SandboxGate) *lifecycleRig {
	t.Helper()
	db, err := sqlite.Open(t.Context(), "sqlite:"+t.TempDir(), []store.Migrations{environmentdata.Migrations()})
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	t.Cleanup(func() {
		if err := db.Close(); err != nil {
			t.Errorf("close db: %v", err)
		}
	})

	clk := logicalclock.New(time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC))
	repos := environmentdata.New(db)
	worldsRepo := environmentdata.NewWorldsRepo(db)
	psRepo := environmentdata.NewProviderStateRepo(db)
	prevRepo := environmentdata.NewPreviewsRepo(db)

	sbBackend := fake.NewBackend(t.TempDir())
	sbBackend.SetDaemonStatus(execenv.DaemonStatus{
		ID:                "daemon-1",
		IsolationVerified: true,
		StrongIsolation:   true,
		UsesNamedVolumes:  true,
	})
	sbProv := newInvProvisioner(sbBackend.New())
	machBackend := fake.NewBackend(t.TempDir())
	machProv := machBackend.New()

	ms := &rigMachines{items: map[kernel.MachineID]*machinedomain.Machine{
		"m-local":  machinedomain.RestoreMachine(machinedomain.MachineSnapshot{ID: "m-local", Owner: "alice", Origin: machinedomain.OriginLocal}),
		"m-paired": machinedomain.RestoreMachine(machinedomain.MachineSnapshot{ID: "m-paired", Owner: "alice", Origin: machinedomain.OriginPaired}),
	}}

	plan := app.SandboxPlan{Provider: fake.ProviderID, Auth: auth, Gate: gate}
	lc := app.NewLifecycle(app.LifecycleConfig{
		Plan:                       plan,
		DB:                         db,
		Worlds:                     worldsRepo,
		ProviderState:              psRepo,
		Previews:                   prevRepo,
		BackfillBranch:             environmentdata.BackfillBranchFocusWorldID,
		Driver:                     sbProv.Driver(),
		Clock:                      clk,
		DefaultImage:               "debian:bookworm-slim",
		AllowedProfiles:            []domain.Profile{domain.ProfileDefault, domain.ProfileHeavy},
		AllowedTiers:               []domain.CapabilityTier{domain.TierStandard, domain.TierElevated},
		RequireFirewallForIsolated: requireFirewall,
		IdleSleepAfter:             30 * time.Minute,
		IsolatedIdleSleepAfter:     15 * time.Minute,
		IsolatedReclaimAfter:       7 * 24 * time.Hour,
	})

	ws := app.Worlds{app.MachineProvider: machProv.Driver(), fake.ProviderID: sbProv.Driver()}
	rw, err := app.NewResolveWorld(repos, ws, plan, ms, ms, clk)
	if err != nil {
		t.Fatal(err)
	}
	rw.WithLifecycle(lc)
	sbs := app.NewSandboxes(plan, ws, repos).WithLifecycle(lc)
	ue := app.NewUserEnvironments(sbs, ms).WithLifecycle(lc)
	prevs := app.NewPreviews(app.PreviewsConfig{
		DB:             db,
		Store:          prevRepo,
		Lifecycle:      lc,
		Machines:       ms,
		SelfListenPort: 8080,
		AuthURL: func(_ context.Context, id, ticket, _ string) (string, error) {
			origin := "http://" + id + ".localhost:8080"
			if ticket == "" {
				return origin, nil
			}
			return origin + "/_mochy_preview_auth?ticket=" + ticket, nil
		},
		Clock: clk,
	})

	return &lifecycleRig{
		db:            db,
		repos:         repos,
		worldsRepo:    worldsRepo,
		providerState: psRepo,
		previewsRepo:  prevRepo,
		sbBackend:     sbBackend,
		sbProvider:    sbProv,
		machBackend:   machBackend,
		machProvider:  machProv,
		lc:            lc,
		resolve:       rw,
		sandboxes:     sbs,
		userEnvs:      ue,
		previews:      prevs,
		clock:         clk,
		machines:      ms,
	}
}

func TestSwitchByHandlePrefixKeepsWorldID(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	rig := newLifecycleRig(t, true, true)
	if _, err := rig.repos.Branches.Save(ctx, domain.NewBranchEnv("b", "alice", "tree"), 0); err != nil {
		t.Fatal(err)
	}
	ref, err := rig.sbProvider.Ensure(ctx, "0123456789abcdef", execenv.Spec{Owner: "alice", Label: "tree"})
	if err != nil {
		t.Fatal(err)
	}
	desc, err := rig.sbProvider.Describe(ctx, ref)
	if err != nil {
		t.Fatal(err)
	}
	world, err := rig.lc.AdoptDescription(ctx, desc)
	if err != nil {
		t.Fatal(err)
	}
	switched, err := rig.sandboxes.Switch(ctx, kernel.Principal{Owner: "alice"}, "b", app.ShortID(ref.Handle))
	if err != nil || switched.WorldID != world.ID {
		t.Fatalf("switch by short handle returned world %q, %v, want %q", switched.WorldID, err, world.ID)
	}
}

func TestLifecyclePrimaryIsolatedAndNoSandboxFailClosed(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	rig := newLifecycleRig(t, true, true)
	alice := kernel.Principal{Owner: "alice"}

	// Two personal branches converge on the same single primary persistent world.
	for _, b := range []kernel.BranchID{"b-p1", "b-p2"} {
		if _, err := rig.repos.Branches.Save(ctx, domain.NewBranchEnv(b, "alice", kernel.TreeID("t-"+string(b))), 0); err != nil {
			t.Fatal(err)
		}
	}
	w1, err := rig.resolve.Do(ctx, "b-p1")
	if err != nil {
		t.Fatal(err)
	}
	first := app.CallWorld(w1)
	t1, err := app.ResolveCallTarget(ctx, first)
	if err != nil {
		t.Fatal(err)
	}
	w2, err := rig.resolve.Do(ctx, "b-p2")
	if err != nil {
		t.Fatal(err)
	}
	second := app.CallWorld(w2)
	t2, err := app.ResolveCallTarget(ctx, second)
	if err != nil {
		t.Fatal(err)
	}
	if t1.WorldID == "" || t1.WorldID != t2.WorldID {
		t.Fatalf("personal branches did not converge on primary: %q vs %q", t1.WorldID, t2.WorldID)
	}

	type opened interface {
		Created() *app.Created
		EnvironmentID() string
	}
	created := first.(opened).Created()
	if created == nil || created.ID != t1.WorldID || first.(opened).EnvironmentID() != t1.WorldID {
		t.Fatalf("wrong environment identity for first use: %+v", created)
	}
	if second.(opened).Created() != nil || second.(opened).EnvironmentID() != t1.WorldID {
		t.Fatal("a second branch must reuse the same workspace without reporting creation")
	}

	// Isolated branch gets its own isolated world and never uses machines.
	isoEnv, err := domain.NewBranchEnvWithBoundary("b-iso", "alice", "t-iso", domain.IsolatedBoundary("bound-1"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := rig.repos.Branches.Save(ctx, isoEnv, 0); err != nil {
		t.Fatal(err)
	}
	wi, err := rig.resolve.Do(ctx, "b-iso")
	if err != nil {
		t.Fatal(err)
	}
	ti, err := app.ResolveCallTarget(ctx, app.CallWorld(wi))
	if err != nil {
		t.Fatal(err)
	}
	if ti.WorldID == "" || ti.WorldID == t1.WorldID {
		t.Fatalf("isolated branch got primary world %q", ti.WorldID)
	}

	// Firewall failure fails closed for isolated worlds.
	rig.sbBackend.SetDaemonStatus(execenv.DaemonStatus{
		ID:                "daemon-1",
		IsolationVerified: false,
		IsolationError:    "canary RST",
	})
	if _, err := rig.lc.AcquireAndOpen(ctx, app.AcquireReq{
		Owner: "alice", Boundary: domain.IsolatedBoundary("bound-2"),
	}); !errors.Is(err, app.ErrIsolationUnavailable) {
		t.Fatalf("unverified firewall err = %v, want ErrIsolationUnavailable", err)
	}

	// Daemon ID mismatch fails closed.
	rig.sbBackend.SetDaemonStatus(execenv.DaemonStatus{
		ID:                "daemon-WRONG",
		IsolationVerified: true,
	})
	if _, err := rig.lc.EnsureDaemonBound(ctx); !errors.Is(err, domain.ErrProviderDaemonMismatch) {
		t.Fatalf("daemon mismatch err = %v, want ErrProviderDaemonMismatch", err)
	}
	rig.sbBackend.SetDaemonStatus(execenv.DaemonStatus{ID: "daemon-1", IsolationVerified: true, UsesNamedVolumes: true})

	// Desktop / no-sandbox deployment fails closed with ErrIsolationRequiresSandbox.
	noSB, err := app.NewResolveWorld(rig.repos, app.Worlds{app.MachineProvider: rig.machProvider.Driver()}, app.SandboxPlan{}, rig.machines, rig.machines, rig.clock)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := noSB.Do(ctx, "b-iso"); !errors.Is(err, domain.ErrIsolationRequiresSandbox) {
		t.Fatalf("isolated without sandbox err = %v, want ErrIsolationRequiresSandbox", err)
	}

	// Isolated branch refuses ListMachines, UseMachine, MountMachine, Sandboxes.List(all=true).
	lm := app.NewListMachines(rig.machines, rig.repos, rig.machines, app.SandboxPlan{Provider: "docker", Auth: false})
	if got, err := lm.Do(ctx, alice, "b-iso"); err != nil || len(got) != 0 {
		t.Fatalf("isolated ListMachines = %+v, %v; want empty", got, err)
	}
	if _, err := lm.Get(ctx, alice, "b-iso", "m-local"); !errors.Is(err, domain.ErrIsolatedBoundaryRefused) {
		t.Fatalf("isolated ListMachines.Get = %v", err)
	}
	// Isolated/locked branch hides unmounted machines from ListMachines & refuses UseMachine,
	// while explicit user manual MountMachine is allowed and makes that machine visible.
	allowAll := actapp.NewBranchAccess(rig.db, actapp.NewGetSessions(func(_ store.Snapshot, q actapp.SessionPage) ([]actapp.SessionEntry, error) {
		return []actapp.SessionEntry{{Branch: q.Branch}}, nil
	}))
	if list, err := rig.sandboxes.List(ctx, alice, "b-iso", true); err != nil || len(list) != 1 || list[0].WorldID != ti.WorldID {
		t.Fatalf("isolated Sandboxes.List(all=true) = %+v, %v; want only own isolated world", list, err)
	}
	if granted, err := rig.repos.Trees.CrossSession(ctx, "t-iso"); err != nil || granted {
		t.Fatalf("isolated List(all=true) must not grant cross-session: %v, %v", granted, err)
	}
	mm := app.NewMountMachine(rig.repos, allowAll, rig.machines, rig.clock)
	if err := mm.Do(ctx, alice, "b-iso", "m-local"); err != nil {
		t.Fatalf("manual MountMachine on locked branch = %v, want nil", err)
	}
	if got, err := lm.Do(ctx, alice, "b-iso"); err != nil || len(got) != 1 || got[0].Status.ID != "m-local" {
		t.Fatalf("locked ListMachines after manual mount = %+v, %v; want [m-local]", got, err)
	}
	if err := app.NewDetachMount(rig.repos, allowAll).WithSandbox(app.SandboxPlan{Provider: "docker"}).Do(ctx, alice, "b-iso", "m-local"); err != nil {
		t.Fatalf("detach m-local = %v", err)
	}
}

func TestLifecycleHoldsNoWakeUpgradeSweepAndAdopt(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	rig := newLifecycleRig(t, false, false) // Auth=false proves boundary checks still hold!
	alice := kernel.Principal{Owner: "alice"}

	// Create personal branch & isolated branches B1, B2.
	bPers := domain.NewBranchEnv("b-pers", "alice", "t-pers")
	bIso1, _ := domain.NewBranchEnvWithBoundary("b-i1", "alice", "t-i1", domain.IsolatedBoundary("B1"))
	bIso2, _ := domain.NewBranchEnvWithBoundary("b-i2", "alice", "t-i2", domain.IsolatedBoundary("B2"))
	for _, e := range []*domain.BranchEnv{bPers, bIso1, bIso2} {
		if _, err := rig.repos.Branches.Save(ctx, e, 0); err != nil {
			t.Fatal(err)
		}
	}

	// Open primary world with lazy run hold via context.
	var (
		acquiredWorld string
		releaseRun    func()
	)
	runCtx := app.WithRunHold(ctx, app.RunHoldSpec{
		HoldKey:   "run:r1",
		AttemptID: "att-1",
		OnAcquire: func(worldID string, rel func()) {
			acquiredWorld = worldID
			releaseRun = rel
		},
	})
	lw, err := rig.resolve.Do(runCtx, "b-pers")
	if err != nil {
		t.Fatal(err)
	}
	cw := app.CallWorld(lw)
	// Before first operation: zero hold acquired (lazy!).
	if acquiredWorld != "" {
		t.Fatal("run hold acquired eagerly before first sandbox open")
	}
	target, err := app.ResolveCallTarget(runCtx, cw)
	if err != nil {
		t.Fatal(err)
	}
	if acquiredWorld != target.WorldID || releaseRun == nil {
		t.Fatalf("lazy run hold not acquired: %q vs %q", acquiredWorld, target.WorldID)
	}

	// Manual sleep while run hold is active returns ErrWorldBusyDetails with [run].
	if _, err := rig.lc.Sleep(ctx, alice, target.WorldID, true); !errors.Is(err, domain.ErrWorldBusy) {
		t.Fatalf("sleep while run hold active = %v, want ErrWorldBusy", err)
	}

	// UpgradeSpec with ExcludeHoldKey="run:r1" succeeds without hitting 409 on itself!
	startup := "echo booted"
	upgraded, err := rig.lc.UpgradeSpec(ctx, alice, app.UpgradeSpecReq{
		WorldID:        target.WorldID,
		Profile:        domain.ProfileHeavy,
		CapabilityTier: domain.TierElevated,
		StartupCmd:     &startup,
		ExcludeHoldKey: "run:r1",
	})
	if err != nil {
		t.Fatalf("self-run UpgradeSpec failed: %v", err)
	}
	if upgraded.Profile != domain.ProfileHeavy || upgraded.CapabilityTier != domain.TierElevated || upgraded.StartupCmd != startup {
		t.Fatalf("upgraded spec mismatch: %+v", upgraded)
	}

	// Release run hold, then sleep succeeds.
	releaseRun()
	if _, err := rig.lc.Sleep(ctx, alice, target.WorldID, true); err != nil {
		t.Fatalf("sleep after release failed: %v", err)
	}

	// OpenTarget with NoWake=true returns ErrWorldSleeping without waking.
	noWakeTarget := target
	noWakeTarget.NoWake = true
	if _, err := rig.resolve.OpenTarget(ctx, "b-pers", noWakeTarget); !errors.Is(err, domain.ErrWorldSleeping) {
		t.Fatalf("OpenTarget(NoWake) = %v, want ErrWorldSleeping", err)
	}

	// OpenTarget from isolated branch B1 targeting personal world is refused even with Auth=false!
	if _, err := rig.resolve.OpenTarget(ctx, "b-i1", target); !errors.Is(err, domain.ErrIsolatedBoundaryRefused) {
		t.Fatalf("isolated OpenTarget on personal world with Auth=false = %v, want ErrIsolatedBoundaryRefused", err)
	}

	// UserEnvironments auto-wakes stopped world for Browser and Upload.
	if _, _, err := rig.userEnvs.Upload(ctx, alice, target.WorldID, "hello.txt", strings.NewReader("hi")); err != nil {
		t.Fatalf("Upload auto-wake failed: %v", err)
	}

	// Adopt legacy container: volume_name == "" refuses UpgradeSpec and backfills focus_world_id.
	legRef, err := rig.sbProvider.Ensure(ctx, "branch/b-leg", execenv.Spec{Owner: "alice"})
	if err != nil {
		t.Fatal(err)
	}
	legBranch := domain.NewBranchEnv("b-leg", "alice", "t-leg")
	legBranch.FocusSandbox(domain.SandboxFocus{Key: "branch/b-leg", Handle: legRef.Handle})
	if _, err := rig.repos.Branches.Save(ctx, legBranch, 0); err != nil {
		t.Fatal(err)
	}
	desc, err := rig.sbProvider.Describe(ctx, legRef)
	if err != nil {
		t.Fatal(err)
	}
	adopted, err := rig.lc.AdoptDescription(ctx, desc)
	if err != nil {
		t.Fatal(err)
	}
	if adopted.VolumeName != "" || !adopted.Persistent || adopted.IsDefault {
		t.Fatalf("adopted legacy world = %+v", adopted)
	}
	if _, err := rig.lc.UpgradeSpec(ctx, alice, app.UpgradeSpecReq{WorldID: adopted.ID, Profile: domain.ProfileHeavy}); !errors.Is(err, domain.ErrLegacyNoVolumeUpgrade) {
		t.Fatalf("UpgradeSpec on legacy world = %v, want ErrLegacyNoVolumeUpgrade", err)
	}
	bfBranch, _, err := rig.repos.Branches.Get(ctx, "b-leg")
	if err != nil || bfBranch.FocusWorldID() != adopted.ID {
		t.Fatalf("backfilled branch focus_world_id = %q, want %q (err=%v)", bfBranch.FocusWorldID(), adopted.ID, err)
	}

	// SweepStep: isolated world with monitor_clock sleeps on idle, does NOT reclaim until clock hold released.
	isoOpened, err := rig.lc.AcquireAndOpen(ctx, app.AcquireReq{
		Owner: "alice", Boundary: domain.IsolatedBoundary("B1"),
	})
	if err != nil {
		t.Fatal(err)
	}
	isoOpened.Release()
	if err := rig.db.InTx(ctx, func(_ context.Context, tx store.Tx) error {
		_, err := rig.lc.Bind(tx).AcquireHoldIn(isoOpened.Row.ID, domain.Hold{
			WorldID: isoOpened.Row.ID, HoldKey: "mon:clock1", Kind: domain.HoldMonitorClock,
			PreventsSleep: false, Holder: "", AttemptID: "m1",
		})
		return err
	}); err != nil {
		t.Fatal(err)
	}
	// Advance past isolated idle sleep (15m): world stops despite monitor_clock!
	rig.clock.AdvanceTo(rig.clock.Now().Add(20 * time.Minute))
	if err := rig.lc.SweepStep(ctx); err != nil {
		t.Fatal(err)
	}
	afterIdle, err := rig.worldsRepo.Get(ctx, isoOpened.Row.ID)
	if err != nil || !afterIdle.Stopped() || afterIdle.Reclaimed() {
		t.Fatalf("after idle sweep with monitor_clock = stopped:%v reclaimed:%v", afterIdle.Stopped(), afterIdle.Reclaimed())
	}
	// Advance past 7d reclaim window: monitor_clock still blocks auto-reclaim!
	rig.clock.AdvanceTo(rig.clock.Now().Add(8 * 24 * time.Hour))
	if err := rig.lc.SweepStep(ctx); err != nil {
		t.Fatal(err)
	}
	stillHeld, err := rig.worldsRepo.Get(ctx, isoOpened.Row.ID)
	if err != nil || stillHeld.Reclaimed() {
		t.Fatal("monitor_clock hold failed to protect isolated world from reclaim")
	}
	// Release monitor_clock: next sweep reclaims it!
	if _, err := rig.lc.ReleaseHold(ctx, isoOpened.Row.ID, "mon:clock1", "m1"); err != nil {
		t.Fatal(err)
	}
	if err := rig.lc.SweepStep(ctx); err != nil {
		t.Fatal(err)
	}
	reclaimed, err := rig.worldsRepo.Get(ctx, isoOpened.Row.ID)
	if err != nil || !reclaimed.Reclaimed() {
		t.Fatalf("expected isolated world reclaimed after clock hold release: %+v", reclaimed)
	}

	// Additional persistent personal env requires explicit confirmation; Delete requires confirm=true.
	if _, err := rig.lc.CreateUserWorld(ctx, alice, app.CreateWorldReq{
		Trust: domain.TrustPersonal, Persistent: true, ConfirmAdditionalPersistent: false,
	}); !errors.Is(err, app.ErrAdditionalPersistentConfirm) {
		t.Fatalf("2nd persistent without confirm err = %v", err)
	}
	extra, err := rig.lc.CreateUserWorld(ctx, alice, app.CreateWorldReq{
		Trust: domain.TrustPersonal, Persistent: true, ConfirmAdditionalPersistent: true,
	})
	if err != nil {
		t.Fatalf("2nd persistent with confirm failed: %v", err)
	}
	if err := rig.lc.Delete(ctx, alice, extra.World.ID, false); !errors.Is(err, app.ErrDeleteConfirmRequired) {
		t.Fatalf("delete persistent without confirm err = %v", err)
	}
	if err := rig.lc.Delete(ctx, alice, extra.World.ID, true); err != nil {
		t.Fatalf("delete persistent with confirm failed: %v", err)
	}
}

func TestPreviewsServiceRules(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	rig := newLifecycleRig(t, true, false)
	alice := kernel.Principal{Owner: "alice"}

	// An isolated caller cannot use a machine it hasn't mounted.
	if _, err := rig.previews.Create(ctx, alice, app.CreatePreviewReq{
		TargetKind: domain.TargetLocalHost, MachineID: "m-local", Port: 3000,
		CallerBoundary: domain.Boundary{Trust: domain.TrustIsolated},
	}); !errors.Is(err, domain.ErrIsolatedBoundaryRefused) {
		t.Fatalf("unmounted machine preview: %v", err)
	}

	// Desktop local_host preview succeeds for OriginLocal, rejects legacy paired clients and SelfListenPort.
	if _, err := rig.previews.Create(ctx, alice, app.CreatePreviewReq{
		TargetKind: domain.TargetLocalHost, MachineID: "m-local", Port: 8080,
	}); !errors.Is(err, app.ErrPreviewPortForbidden) {
		t.Fatalf("self listen port err = %v, want ErrPreviewPortForbidden", err)
	}
	if _, err := rig.previews.Create(ctx, alice, app.CreatePreviewReq{
		TargetKind: domain.TargetLocalHost, MachineID: "m-paired", Port: 3000,
	}); !errors.Is(err, app.ErrPreviewTargetUnsupported) {
		t.Fatalf("paired machine preview err = %v, want ErrPreviewTargetUnsupported", err)
	}
	g, err := rig.previews.Create(ctx, alice, app.CreatePreviewReq{
		TargetKind: domain.TargetLocalHost, MachineID: "m-local", Port: 5173, InitialPath: "/app", Title: "Vite",
	})
	if err != nil {
		t.Fatalf("create local_host preview: %v", err)
	}

	// MintOpenTicket + single-use ConsumeTicket.
	tk, err := rig.previews.MintOpenTicket(ctx, alice, g.ID, "sess-1", rig.clock.Now().Add(time.Hour), "")
	if err != nil || !strings.Contains(tk.URL, "/_mochy_preview_auth?ticket=") {
		t.Fatalf("MintOpenTicket = %+v, %v", tk, err)
	}
	_, nonce, _ := strings.Cut(tk.URL, "ticket=")
	if _, _, err := rig.previews.ConsumeTicket(ctx, nonce, g.ID); err != nil {
		t.Fatalf("ConsumeTicket once: %v", err)
	}
	if _, _, err := rig.previews.ConsumeTicket(ctx, nonce, g.ID); !errors.Is(err, domain.ErrTicketInvalid) {
		t.Fatalf("ConsumeTicket twice err = %v, want ErrTicketInvalid", err)
	}

	// Revoke invalidates future ticket minting.
	if ok, err := rig.previews.Revoke(ctx, alice, g.ID); err != nil || !ok {
		t.Fatalf("Revoke = %v, %v", ok, err)
	}
	if _, err := rig.previews.MintOpenTicket(ctx, alice, g.ID, "sess-1", rig.clock.Now().Add(time.Hour), ""); !errors.Is(err, domain.ErrPreviewRevoked) {
		t.Fatalf("MintOpenTicket after revoke err = %v, want ErrPreviewRevoked", err)
	}
}

func TestLifecycleDeadStoppingVolumeVsNonVolumeRecovery(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	rig := newLifecycleRig(t, true, false)

	// 1. Volume-backed world with dead stopping_by holder: recovery destroys old
	// handle, rotates container_name, clears stopping_by, and wake recreates a fresh handle.
	opened, err := rig.lc.AcquireAndOpen(ctx, app.AcquireReq{
		Owner: "alice", Primary: true, Boundary: domain.PersonalBoundary(), Persistent: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	opened.Release()
	oldHandle := opened.Row.Handle
	oldName := opened.Row.ContainerName

	// Simulate a dead process that set stopping_by before crashing.
	if _, err := rig.worldsRepo.TryStartStop(ctx, opened.Row.ID, "dead-proc-1", rig.clock.Now(), true, rig.clock.Now()); err != nil {
		t.Fatal(err)
	}
	woken, err := rig.lc.AcquireAndOpen(ctx, app.AcquireReq{
		Owner: "alice", WorldID: opened.Row.ID, Boundary: domain.PersonalBoundary(),
	})
	if err != nil {
		t.Fatalf("dead-stopping volume recovery failed: %v", err)
	}
	defer woken.Release()
	if woken.Row.Handle == "" || woken.Row.Handle == oldHandle || woken.Row.ContainerName == oldName {
		t.Fatalf("volume recovery did not recreate fresh handle/name: old=(%s,%s) new=(%s,%s)",
			oldHandle, oldName, woken.Row.Handle, woken.Row.ContainerName)
	}
	if woken.Row.StoppingBy != "" {
		t.Fatalf("stopping_by not cleared: %q", woken.Row.StoppingBy)
	}

	// 2. Non-volume legacy world with dead stopping_by holder: re-issues Stop
	// and keeps the same container handle after confirming not running.
	legRef, err := rig.sbProvider.Ensure(ctx, "branch/b-deadstop-leg", execenv.Spec{Owner: "alice"})
	if err != nil {
		t.Fatal(err)
	}
	desc, err := rig.sbProvider.Describe(ctx, legRef)
	if err != nil {
		t.Fatal(err)
	}
	leg, err := rig.lc.AdoptDescription(ctx, desc)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := rig.worldsRepo.TryStartStop(ctx, leg.ID, "dead-proc-2", rig.clock.Now(), true, rig.clock.Now()); err != nil {
		t.Fatal(err)
	}
	if err := rig.lc.SweepStep(ctx); err != nil {
		t.Fatal(err)
	}
	afterLeg, err := rig.worldsRepo.Get(ctx, leg.ID)
	if err != nil {
		t.Fatal(err)
	}
	if afterLeg.StoppingBy != "" || !afterLeg.Stopped() {
		t.Fatalf("non-volume dead-stopping recovery = stopping_by:%q stopped:%v", afterLeg.StoppingBy, afterLeg.Stopped())
	}
}

func TestLifecycleWakeFenceCleanupUpgradeAdoptAndIsolatedFallback(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	rig := newLifecycleRig(t, true, false)
	alice := kernel.Principal{Owner: "alice"}

	// 1. Wake clears stopped_at even when provider.Ensure returns the identical handle.
	created, err := rig.lc.CreateUserWorld(ctx, alice, app.CreateWorldReq{
		Trust: domain.TrustPersonal, Persistent: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	wID := created.World.ID
	if _, err := rig.lc.Sleep(ctx, alice, wID, true); err != nil {
		t.Fatalf("sleep: %v", err)
	}
	stoppedRow, err := rig.worldsRepo.Get(ctx, wID)
	if err != nil || !stoppedRow.Stopped() {
		t.Fatalf("expected stopped row, got %+v err=%v", stoppedRow, err)
	}
	woken, err := rig.lc.Wake(ctx, alice, wID)
	if err != nil {
		t.Fatalf("wake: %v", err)
	}
	if woken.World.Stopped() {
		t.Fatalf("wake left stopped_at set: %+v", woken.World)
	}
	wokenRow, err := rig.worldsRepo.Get(ctx, wID)
	if err != nil || wokenRow.Stopped() {
		t.Fatalf("persisted row after wake still stopped: %+v err=%v", wokenRow, err)
	}

	// 2. Provider errors during Stop, Destroy, and Ensure clear their respective fences.
	boom := errors.New("provider boom")
	rig.sbProvider.mu.Lock()
	rig.sbProvider.stopErr = boom
	rig.sbProvider.mu.Unlock()
	if _, err := rig.lc.Sleep(ctx, alice, wID, true); !errors.Is(err, boom) {
		t.Fatalf("sleep with stopErr = %v, want boom", err)
	}
	afterStopErr, err := rig.worldsRepo.Get(ctx, wID)
	if err != nil || afterStopErr.StoppingBy != "" {
		t.Fatalf("stopping_by not cleared after Stop error: %+v err=%v", afterStopErr, err)
	}
	rig.sbProvider.mu.Lock()
	rig.sbProvider.stopErr = nil
	rig.sbProvider.destroyErr = boom
	rig.sbProvider.mu.Unlock()

	iso, err := rig.lc.CreateUserWorld(ctx, alice, app.CreateWorldReq{
		Trust: domain.TrustIsolated, Persistent: false,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := rig.lc.Delete(ctx, alice, iso.World.ID, true); !errors.Is(err, boom) {
		t.Fatalf("delete with destroyErr = %v, want boom", err)
	}
	afterDelErr, err := rig.worldsRepo.Get(ctx, iso.World.ID)
	if err != nil || afterDelErr.ReclaimingBy != "" || afterDelErr.Reclaimed() {
		t.Fatalf("reclaiming_by not cleared after Destroy error: %+v err=%v", afterDelErr, err)
	}
	rig.sbProvider.mu.Lock()
	rig.sbProvider.destroyErr = nil
	rig.sbProvider.ensureErr = boom
	rig.sbProvider.mu.Unlock()
	if _, err := rig.lc.CreateUserWorld(ctx, alice, app.CreateWorldReq{
		Trust: domain.TrustIsolated, Persistent: false,
	}); !errors.Is(err, boom) {
		t.Fatalf("create with ensureErr = %v, want boom", err)
	}
	rig.sbProvider.mu.Lock()
	rig.sbProvider.ensureErr = nil
	rig.sbProvider.mu.Unlock()
	allAlice, err := rig.worldsRepo.ListByOwner(ctx, "alice", false)
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range allAlice {
		if r.CreatingBy != "" {
			t.Fatalf("creating_by stuck on world %s after Ensure error: %q", r.ID, r.CreatingBy)
		}
	}

	// 3. UpgradeSpec refuses destructive image recreate on a persistent non-volume world,
	//    and fences + succeeds when upgrading a stopped volume-backed world.
	nonVol := domain.World{
		ID: "w-nonvol-pers", Owner: "alice", Provider: fake.ProviderID,
		WorldKey: "nonvol/pers", Trust: domain.TrustPersonal, Persistent: true,
		Profile: domain.ProfileDefault, CapabilityTier: domain.TierStandard,
		Image: "debian:12", LastActiveAt: rig.clock.Now(), CreatedAt: rig.clock.Now(), UpdatedAt: rig.clock.Now(),
	}
	if _, _, err := rig.worldsRepo.CreateOrGet(ctx, nonVol); err != nil {
		t.Fatal(err)
	}
	if _, err := rig.lc.UpgradeSpec(ctx, alice, app.UpgradeSpecReq{
		WorldID: nonVol.ID, Image: "debian:13",
	}); !errors.Is(err, domain.ErrLegacyNoVolumeUpgrade) {
		t.Fatalf("UpgradeSpec image change on persistent non-volume world = %v, want ErrLegacyNoVolumeUpgrade", err)
	}
	if _, err := rig.lc.Sleep(ctx, alice, wID, true); err != nil {
		t.Fatalf("sleep before stopped UpgradeSpec: %v", err)
	}
	upgradedStopped, err := rig.lc.UpgradeSpec(ctx, alice, app.UpgradeSpecReq{
		WorldID: wID, Profile: domain.ProfileHeavy,
	})
	if err != nil || upgradedStopped.Profile != domain.ProfileHeavy || upgradedStopped.StoppingBy != "" {
		t.Fatalf("UpgradeSpec on stopped world = %+v, err=%v", upgradedStopped, err)
	}
	// UpgradeSpec MUST preserve the named volume (only Delete/reclaim deletes it).
	for _, deletedVol := range rig.sbBackend.DeletedVolumes() {
		if deletedVol == upgradedStopped.VolumeName {
			t.Fatalf("UpgradeSpec deleted persistent volume %q", deletedVol)
		}
	}
	// Permanent Delete removes the named volume via execenv.VolumeCleaner.
	delWorld, err := rig.lc.CreateUserWorld(ctx, alice, app.CreateWorldReq{
		Trust: domain.TrustIsolated, Persistent: false,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := rig.lc.Delete(ctx, alice, delWorld.World.ID, true); err != nil {
		t.Fatalf("Delete isolated world: %v", err)
	}
	foundDeleted := false
	for _, v := range rig.sbBackend.DeletedVolumes() {
		if v == delWorld.World.VolumeName {
			foundDeleted = true
			break
		}
	}
	if delWorld.World.VolumeName != "" && !foundDeleted {
		t.Fatalf("Delete did not clean up volume %q (deleted=%v)", delWorld.World.VolumeName, rig.sbBackend.DeletedVolumes())
	}

	// 4. AdoptLegacyAll and adoptByKey adopt pre-existing containers (including labeled ones)
	//    instead of creating duplicates.
	preRef1, err := rig.sbProvider.Ensure(ctx, "branch/pre-all", execenv.Spec{Owner: "alice", Label: "tree-legacy-1"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := rig.lc.AdoptLegacyAll(ctx); err != nil {
		t.Fatalf("AdoptLegacyAll: %v", err)
	}
	adopted1, err := rig.worldsRepo.GetByKey(ctx, fake.ProviderID, "branch/pre-all")
	if err != nil || adopted1.Handle != preRef1.Handle || !adopted1.LegacyNoVolume {
		t.Fatalf("AdoptLegacyAll row = %+v err=%v", adopted1, err)
	}
	preRef2, err := rig.sbProvider.Ensure(ctx, "branch/pre-key", execenv.Spec{Owner: "alice"})
	if err != nil {
		t.Fatal(err)
	}
	opened2, err := rig.lc.AcquireAndOpen(ctx, app.AcquireReq{
		Owner: "alice", WorldKey: "branch/pre-key", Boundary: domain.PersonalBoundary(),
	})
	if err != nil {
		t.Fatalf("AcquireAndOpen adoptByKey: %v", err)
	}
	opened2.Release()
	if opened2.Row.Handle != preRef2.Handle || !opened2.Row.LegacyNoVolume {
		t.Fatalf("adoptByKey row = %+v, want handle=%s legacy=true", opened2.Row, preRef2.Handle)
	}

	// 5. On isolated branch, UseMachine.Do & ListMachines.Get return ErrUnknownEnvironment for
	//    non-machine sandbox IDs (enabling sandbox fallback) while refusing real machines.
	isoBranch, _ := domain.NewBranchEnvWithBoundary("b-iso-fb", "alice", "t-iso-fb", domain.IsolatedBoundary("B-fb"))
	if _, err := rig.repos.Branches.Save(ctx, isoBranch, 0); err != nil {
		t.Fatal(err)
	}
	plan := app.SandboxPlan{Provider: fake.ProviderID, Auth: true}
	lm := app.NewListMachines(rig.machines, rig.repos, rig.machines, plan)
	um := app.NewUseMachine(rig.machines, rig.repos, rig.machines, plan, nil, nil, rig.clock)
	if _, err := lm.Get(ctx, alice, "b-iso-fb", "sandbox-world-id"); !errors.Is(err, app.ErrUnknownEnvironment) {
		t.Fatalf("ListMachines.Get(sandbox id on isolated) = %v, want ErrUnknownEnvironment", err)
	}
	if _, err := lm.Get(ctx, alice, "b-iso-fb", "m-local"); !errors.Is(err, domain.ErrIsolatedBoundaryRefused) {
		t.Fatalf("ListMachines.Get(real machine on isolated) = %v, want ErrIsolatedBoundaryRefused", err)
	}
	if _, err := um.Do(ctx, app.UseCall{Principal: alice, Branch: "b-iso-fb", Machine: "sandbox-world-id"}); !errors.Is(err, app.ErrUnknownEnvironment) {
		t.Fatalf("UseMachine.Do(sandbox id on isolated) = %v, want ErrUnknownEnvironment", err)
	}
	if _, err := um.Do(ctx, app.UseCall{Principal: alice, Branch: "b-iso-fb", Machine: "m-local"}); !errors.Is(err, domain.ErrIsolatedBoundaryRefused) {
		t.Fatalf("UseMachine.Do(real machine on isolated) = %v, want ErrIsolatedBoundaryRefused", err)
	}
}

// A world whose first provisioning fails (a missing image, a refused spec)
// is not left behind as a stopped workspace; a row that is left behind
// anyway holds no data, so deleting it needs no confirmation.
func TestLifecycleFailedFirstProvisioningLeavesNoWorld(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	rig := newLifecycleRig(t, true, false)
	alice := kernel.Principal{Owner: "alice"}
	boom := errors.New("no such image")

	rig.sbProvider.mu.Lock()
	rig.sbProvider.ensureErr = boom
	rig.sbProvider.mu.Unlock()
	if _, err := rig.lc.CreateUserWorld(ctx, alice, app.CreateWorldReq{Trust: domain.TrustPersonal, Persistent: true}); !errors.Is(err, boom) {
		t.Fatalf("create primary with ensureErr = %v, want boom", err)
	}
	live, err := rig.worldsRepo.ListByOwner(ctx, "alice", false)
	if err != nil {
		t.Fatal(err)
	}
	if len(live) != 0 {
		t.Fatalf("live worlds after failed first provisioning = %+v, want none", live)
	}

	// The next attempt, once the provider works, creates the default workspace.
	rig.sbProvider.mu.Lock()
	rig.sbProvider.ensureErr = nil
	rig.sbProvider.mu.Unlock()
	created, err := rig.lc.CreateUserWorld(ctx, alice, app.CreateWorldReq{Trust: domain.TrustPersonal, Persistent: true})
	if err != nil {
		t.Fatalf("create primary after the provider recovered: %v", err)
	}
	if !created.World.IsDefault || created.World.Handle == "" {
		t.Fatalf("recovered primary = %+v, want a provisioned default world", created.World)
	}

	// A never-provisioned persistent row deletes without confirm; a
	// provisioned one still needs it.
	ghost := domain.World{
		ID: "w-ghost", Owner: "alice", Provider: fake.ProviderID,
		WorldKey: "ghost/persistent", Trust: domain.TrustPersonal, Persistent: true,
		Profile: domain.ProfileDefault, CapabilityTier: domain.TierStandard,
		LastActiveAt: rig.clock.Now(), CreatedAt: rig.clock.Now(), UpdatedAt: rig.clock.Now(),
	}
	if _, _, err := rig.worldsRepo.CreateOrGet(ctx, ghost); err != nil {
		t.Fatal(err)
	}
	if err := rig.lc.Delete(ctx, alice, ghost.ID, false); err != nil {
		t.Fatalf("delete never-provisioned persistent world without confirm = %v, want nil", err)
	}
	if err := rig.lc.Delete(ctx, alice, created.World.ID, false); !errors.Is(err, app.ErrDeleteConfirmRequired) {
		t.Fatalf("delete provisioned primary without confirm = %v, want ErrDeleteConfirmRequired", err)
	}
}
