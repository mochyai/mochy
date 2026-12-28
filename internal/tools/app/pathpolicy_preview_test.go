//go:build darwin || linux

package app_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"image"
	"image/png"
	"strings"
	"testing"
	"time"

	envapp "github.com/mochyai/mochy/internal/environment/app"
	envdata "github.com/mochyai/mochy/internal/environment/data"
	envdomain "github.com/mochyai/mochy/internal/environment/domain"
	"github.com/mochyai/mochy/internal/execenv"
	execfake "github.com/mochyai/mochy/internal/execenv/fake"
	execapp "github.com/mochyai/mochy/internal/execution/app"
	"github.com/mochyai/mochy/internal/kernel"
	machinedomain "github.com/mochyai/mochy/internal/machine/domain"
	"github.com/mochyai/mochy/internal/resourceuri"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/sqlite"
	"github.com/mochyai/mochy/internal/testkit/logicalclock"
	"github.com/mochyai/mochy/internal/tool"
	"github.com/mochyai/mochy/internal/toolrt"
	"github.com/mochyai/mochy/internal/tools/app"
	"github.com/mochyai/mochy/internal/tools/domain"
)

func tinyPNGBytes(t *testing.T) []byte {
	t.Helper()
	var buf bytes.Buffer
	if err := png.Encode(&buf, image.NewRGBA(image.Rect(0, 0, 2, 2))); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// TestAllCloudSpaceToolsEnforcePathPolicy verifies every cloud-space mutating
// tool enforces PathPolicy.DenyWrite while keeping reads allowed.
func TestAllCloudSpaceToolsEnforcePathPolicy(t *testing.T) {
	t.Parallel()
	pngBytes := tinyPNGBytes(t)
	sp := newMemSpace()
	sp.seed("docs/note.md", "hello note\n")
	sp.seed("locked/file.md", "read only\n")
	sp.seed("locked/pic.png", string(pngBytes))

	f := newMemFS(false, map[string]string{"/root/upload.txt": "payload"})
	world := memWorld{f}
	clk := logicalclock.New(time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC))

	policy := &toolrt.PathPolicy{
		DenyWrite: []toolrt.PathRule{
			{Space: toolrt.PathSpaceCloud, Prefix: "locked"},
		},
	}

	imgStore := newFakeImageBlobs()
	imgRunner := &fakeImageRunner{}

	allTools := app.GeneralTools(app.GeneralDeps{CloudSpace: sp, Images: imgStore, Clock: clk, MaxFileSize: 1 << 20})
	allTools = append(allTools, app.ImageTools(app.ImageDeps{
		Models:     fakeImageCatalog{entries: testImageModels()},
		Runner:     imgRunner,
		Images:     imgStore,
		CloudSpace: sp,
		Clock:      clk,
	})...)

	cat, err := app.RegisterTools(t.Context(), app.Deps{Clock: clk}, allTools)
	if err != nil {
		t.Fatal(err)
	}
	sel := tool.Selection{
		Mode:       "agent",
		Groups:     []string{app.GroupFS, domain.GroupS3, domain.GroupImage},
		ImageModel: string(testImageModels()[0].ID),
	}

	call := func(name string, a map[string]any) toolrt.Outcome {
		t.Helper()
		inv := toolrt.Invocation{
			Scope: toolrt.Scope{
				Owner:      "alice",
				Branch:     "b-iso",
				Exec:       kernel.ExecID("ex-" + name),
				Selection:  sel,
				World:      world,
				PathPolicy: policy,
			},
			Name: name,
			Args: jsonArgs(a),
		}
		o, err := cat.Execute(t.Context(), inv)
		if err != nil {
			t.Fatalf("%s error: %v", name, err)
		}
		return o
	}

	// 1. Read-only prefix remains readable across cloud read tools.
	if o := call(app.ToolReadFile, map[string]any{"file_path": resourceuri.FormatSpace("locked/file.md")}); o.IsError {
		t.Fatalf("Read locked file failed: %s", text(o))
	}
	if o := call(domain.ToolFileInfo, map[string]any{"path": resourceuri.FormatSpace("locked/file.md")}); o.IsError {
		t.Fatalf("FileInfo locked file failed: %s", text(o))
	}
	if o := call(domain.ToolFileDownloadLink, map[string]any{"path": resourceuri.FormatSpace("locked/file.md")}); o.IsError {
		t.Fatalf("FileDownloadLink locked file failed: %s", text(o))
	}
	// 2. Every mutating cloud tool rejects writes into DenyWrite prefixes.
	for _, tc := range []struct {
		tool string
		args map[string]any
	}{
		{app.ToolWriteFile, map[string]any{"file_path": resourceuri.FormatSpace("locked/file.md"), "content": "poison"}},
		{app.ToolEditFile, map[string]any{"file_path": resourceuri.FormatSpace("locked/file.md"), "old_string": "read", "new_string": "write"}},
		{domain.ToolCopy, map[string]any{"source": "/root/upload.txt", "dest": resourceuri.FormatSpace("locked/poison.txt")}},
		{domain.ToolMove, map[string]any{"source": resourceuri.FormatSpace("docs/note.md"), "dest": resourceuri.FormatSpace("locked/moved.md")}},
		{domain.ToolDelete, map[string]any{"file_path": resourceuri.FormatSpace("locked/file.md")}},
	} {
		t.Run("deny_write/"+tc.tool, func(t *testing.T) {
			o := call(tc.tool, tc.args)
			if !o.IsError {
				t.Fatalf("%s allowed write to read-only root: %s", tc.tool, text(o))
			}
			if !strings.Contains(text(o), "denied") && !errors.Is(o.Err, toolrt.ErrPathDenied) {
				t.Fatalf("%s expected ErrPathDenied, got err=%v text=%q", tc.tool, o.Err, text(o))
			}
		})
	}

	// 3. Writable prefix remains readable and writable.
	if o := call(app.ToolReadFile, map[string]any{"file_path": resourceuri.FormatSpace("docs/note.md")}); o.IsError {
		t.Fatalf("Read docs failed: %s", text(o))
	}
	if o := call(app.ToolWriteFile, map[string]any{"file_path": resourceuri.FormatSpace("docs/new.md"), "content": "ok"}); o.IsError {
		t.Fatalf("Write docs failed: %s", text(o))
	}
}

type staticMachines struct{}

func (staticMachines) Machine(context.Context, kernel.MachineID) (*machinedomain.Machine, error) {
	return nil, store.ErrNotFound
}
func (staticMachines) OwnedMachines(context.Context, kernel.OwnerID) ([]*machinedomain.Machine, error) {
	return nil, nil
}
func (staticMachines) MachineAt(context.Context, store.Snapshot, kernel.MachineID) (*machinedomain.Machine, error) {
	return nil, store.ErrNotFound
}
func (staticMachines) OwnedMachinesAt(context.Context, store.Snapshot, kernel.OwnerID) ([]*machinedomain.Machine, error) {
	return nil, nil
}
func (staticMachines) GetStatus(context.Context, kernel.OwnerID, kernel.MachineID) (machinedomain.StatusView, error) {
	return machinedomain.StatusView{}, machinedomain.ErrNotOwner
}
func (staticMachines) ListMachines(context.Context, kernel.Principal) ([]machinedomain.StatusView, error) {
	return nil, nil
}

type stubSessions struct {
	sess execapp.Session
}

func (s stubSessions) BeginRead(context.Context, execapp.ToolScope, kernel.ExecID, kernel.ExecID) (execapp.Session, error) {
	return s.sess, nil
}
func (s stubSessions) Running(context.Context, execapp.ToolScope, string) ([]execapp.Session, error) {
	return nil, nil
}
func (s stubSessions) StopTask(context.Context, execapp.ToolScope, kernel.ExecID) (execapp.TaskStopped, error) {
	return execapp.TaskStopped{}, nil
}

type fakeInvProvider struct{ *execfake.Provisioner }

func (f fakeInvProvider) Describe(_ context.Context, ref execenv.Ref) (execenv.Description, error) {
	return execenv.Description{Ref: ref, State: "running"}, nil
}
func (f fakeInvProvider) Owned(context.Context, kernel.OwnerID) ([]execenv.Description, error) {
	return nil, nil
}
func (f fakeInvProvider) DeferRelease(context.Context, execenv.Ref, execenv.StartKey) error {
	return nil
}
func (f fakeInvProvider) Driver() execenv.Driver {
	d := f.Provisioner.Driver()
	d.Provisioner = f
	d.Inventory = f
	d.Deferrer = f
	return d
}

func TestPreviewEnvironmentActionsAndBoundaryAuthz(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	clk := logicalclock.New(time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC))
	db, err := sqlite.Open(ctx, "sqlite://"+t.TempDir()+"/tools.db", []store.Migrations{envdata.Migrations()})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	repos := envdata.New(db)
	worldsRepo := envdata.NewWorldsRepo(db)
	psRepo := envdata.NewProviderStateRepo(db)
	prevRepo := envdata.NewPreviewsRepo(db)

	sbBackend := execfake.NewBackend(t.TempDir())
	sbBackend.SetDaemonStatus(execenv.DaemonStatus{ID: "daemon-1", IsolationVerified: true, StrongIsolation: true})
	sbProv := fakeInvProvider{Provisioner: sbBackend.New()}
	machProv := execfake.NewBackend(t.TempDir()).New()

	plan := envapp.SandboxPlan{
		Provider: execfake.ProviderID,
		Auth:     false, // prove boundary authz holds even when Auth == false!
	}
	lc := envapp.NewLifecycle(envapp.LifecycleConfig{
		DB: db, Worlds: worldsRepo, ProviderState: psRepo, Previews: prevRepo,
		Driver: sbProv.Driver(), Plan: plan, Clock: clk,
		AllowedProfiles: []envdomain.Profile{envdomain.ProfileDefault, envdomain.ProfileHeavy},
		AllowedTiers:    []envdomain.CapabilityTier{envdomain.TierStandard},
	})
	worldsMap := envapp.Worlds{envapp.MachineProvider: machProv.Driver(), execfake.ProviderID: sbProv.Driver()}
	resolve, err := envapp.NewResolveWorld(repos, worldsMap, plan, staticMachines{}, staticMachines{}, clk)
	if err != nil {
		t.Fatal(err)
	}
	resolve.WithLifecycle(lc)
	sb := envapp.NewSandboxes(plan, worldsMap, repos).WithLifecycle(lc)
	useM := envapp.NewUseMachine(staticMachines{}, repos, staticMachines{}, plan, nil, nil, clk)
	listM := envapp.NewListMachines(staticMachines{}, repos, staticMachines{}, plan)
	previews := envapp.NewPreviews(envapp.PreviewsConfig{
		DB: db, Store: prevRepo, Lifecycle: lc, Clock: clk,
		OriginFor: func(id string) (string, error) { return "http://" + id + ".localhost:8080", nil },
	})

	// Seed personal branch and isolated B1 branch.
	bPers := envdomain.NewBranchEnv("b-pers", "alice", "t-pers")
	if _, err := repos.Branches.Save(ctx, bPers, 0); err != nil {
		t.Fatal(err)
	}
	bIso, err := envdomain.NewBranchEnvWithBoundary("b-iso", "alice", "t-iso", envdomain.IsolatedBoundary("B1"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := repos.Branches.Save(ctx, bIso, 0); err != nil {
		t.Fatal(err)
	}

	// Open personal primary world with an active run hold.
	runCtx := envapp.WithRunHold(ctx, envapp.RunHoldSpec{HoldKey: "run:r1", AttemptID: "a1"})
	wPers, err := resolve.Do(runCtx, "b-pers")
	if err != nil {
		t.Fatal(err)
	}
	persCallWorld := envapp.CallWorld(wPers)
	ctPers, err := envapp.ResolveCallTarget(runCtx, persCallWorld)
	if err != nil || ctPers.WorldID == "" {
		t.Fatalf("ResolveCallTarget(personal) = %+v, %v", ctPers, err)
	}

	// Register environment, preview, and file tools against the same branch.
	sessHandle := domain.EncodeHandle(domain.AwaitHandle{
		Tool:      app.ToolExecCommand,
		Provider:  ctPers.Ref.Provider,
		RefHandle: ctPers.Ref.Handle,
		StartKey:  "sk-1",
		Branch:    "b-pers",
		WorldID:   ctPers.WorldID,
	})
	sess := execapp.Session{
		View:   execapp.TaskView{ID: "ex-bg", Tool: app.ToolExecCommand, Status: execapp.TaskRunning},
		Handle: sessHandle,
	}
	allTools := append(
		app.EnvTools(app.EnvDeps{Use: useM, List: listM, Sandboxes: sb, Current: resolve, Previews: previews}),
		app.GeneralTools(app.GeneralDeps{Sessions: stubSessions{sess: sess}, Worlds: sbProv, Resolve: resolve, Clock: clk})...,
	)
	cat, err := app.RegisterTools(ctx, app.Deps{Clock: clk, Worlds: sbProv, Deferrer: sbProv, Resolve: resolve}, allTools)
	if err != nil {
		t.Fatal(err)
	}
	sel := tool.Selection{Mode: "agent", Groups: []string{app.GroupShell}}

	// 1. Preview on personal world returns structured Display + open_ticket_path.
	po, err := cat.Execute(runCtx, toolrt.Invocation{
		Scope: toolrt.Scope{Owner: "alice", Branch: "b-pers", Exec: "ex-p", Selection: sel, World: persCallWorld},
		Name:  app.ToolPreview,
		Args:  `{"action":"open","port":3000,"path":"/app","title":"Dev Server"}`,
	})
	if err != nil || po.IsError {
		t.Fatalf("Preview failed: o=%+v err=%v", po, err)
	}
	var pDisp map[string]app.PreviewDisplay
	if err := json.Unmarshal(po.Display, &pDisp); err != nil {
		t.Fatalf("decode display: %v", err)
	}
	if pDisp["preview"].Port != 3000 || !strings.HasSuffix(pDisp["preview"].OpenTicketPath, "/open-ticket") {
		t.Fatalf("preview display = %+v", pDisp["preview"])
	}

	// Configuration belongs to the lifecycle service. The agent cannot
	// reconfigure the workspace or implicitly create a sandbox.
	for _, args := range []string{`{}`, `{"profile":"heavy"}`, `{"action":"configure","profile":"heavy"}`} {
		uo, err := cat.Execute(runCtx, toolrt.Invocation{
			Scope: toolrt.Scope{Owner: "alice", Branch: "b-pers", Exec: "ex-u", Selection: sel},
			Name:  domain.ToolEnvironment, Args: args})
		if err != nil || !uo.IsError {
			t.Fatalf("accepted %s: %+v %v", args, uo, err)
		}
	}
	hold, ok := envapp.RunHoldFrom(runCtx)
	if !ok {
		t.Fatal("missing run hold")
	}
	if _, err := lc.UpgradeSpec(runCtx, kernel.Principal{Owner: "alice"}, envapp.UpgradeSpecReq{WorldID: ctPers.WorldID, Profile: envdomain.ProfileHeavy, ExcludeHoldKey: hold.HoldKey}); err != nil {
		t.Fatal(err)
	}
	upgraded, err := worldsRepo.Get(ctx, ctPers.WorldID)
	if err != nil || upgraded.Profile != envdomain.ProfileHeavy {
		t.Fatalf("upgraded world profile = %q (err=%v), want heavy", upgraded.Profile, err)
	}

	// 3. write_stdin from isolated branch B1 targeting personal session MUST fail with ErrIsolatedBoundaryRefused.
	so, err := cat.Execute(ctx, toolrt.Invocation{
		Scope: toolrt.Scope{Owner: "alice", Branch: "b-iso", Exec: "ex-s", Selection: sel},
		Name:  app.ToolWriteStdin,
		Args:  `{"session_id":"ex-bg","chars":"ls\n"}`,
	})
	if err != nil {
		t.Fatalf("write_stdin returned transport err: %v", err)
	}
	if !so.IsError || !errors.Is(so.Err, envdomain.ErrIsolatedBoundaryRefused) {
		t.Fatalf("write_stdin cross-boundary = isErr=%v err=%v text=%q, want ErrIsolatedBoundaryRefused", so.IsError, so.Err, text(so))
	}

	// 4. AwaitCall with isolated branch B1 targeting personal WorldID MUST fail with ErrIsolatedBoundaryRefused.
	badHandle := domain.EncodeHandle(domain.AwaitHandle{
		Tool:      app.ToolExecCommand,
		Provider:  ctPers.Ref.Provider,
		RefHandle: ctPers.Ref.Handle,
		StartKey:  "sk-1",
		Branch:    "b-iso",
		WorldID:   ctPers.WorldID,
	})
	ao, err := cat.AwaitCall(ctx, toolrt.AwaitScope{Owner: "alice", Exec: "ex-bg"},
		tool.Deferred{Kind: tool.DeferBackground, Exec: "ex-bg", Handle: badHandle}, nil)
	if err != nil {
		t.Fatalf("AwaitCall returned transport err: %v", err)
	}
	if !ao.IsError || !errors.Is(ao.Err, envdomain.ErrIsolatedBoundaryRefused) {
		t.Fatalf("AwaitCall cross-boundary = isErr=%v err=%v text=%q, want ErrIsolatedBoundaryRefused", ao.IsError, ao.Err, text(ao))
	}

	// List, create and switch must use the same ID even when a provider handle changes.
	runEnv := func(args string) map[string]any {
		t.Helper()
		out, err := cat.Execute(ctx, toolrt.Invocation{Name: domain.ToolEnvironment, Args: args, Scope: toolrt.Scope{Owner: "alice", Branch: "b-pers", Exec: "environment-action", Selection: sel}})
		if err != nil || out.IsError {
			t.Fatalf("Environment %s: %v %v", args, out, err)
		}
		var result map[string]any
		if err := json.Unmarshal([]byte(out.Result.Parts[0].Text), &result); err != nil {
			t.Fatal(err)
		}
		return result
	}
	initialList := runEnv(`{"action":"list"}`)
	oldTarget := initialList["current"].(map[string]any)["id"]
	if oldTarget != ctPers.WorldID || initialList["environments"].([]any)[0].(map[string]any)["id"] != oldTarget {
		t.Fatalf("inconsistent initial environment: %v", initialList)
	}
	created := runEnv(`{"action":"create"}`)["environment_id"]
	if created == "" || created == oldTarget || runEnv(`{"action":"list"}`)["current"].(map[string]any)["id"] != created {
		t.Fatal("create did not focus a new environment")
	}
	switched := runEnv(`{"action":"switch","environment_id":"` + ctPers.WorldID + `"}`)
	if switched["environment_id"] != oldTarget || runEnv(`{"action":"list"}`)["current"].(map[string]any)["id"] != oldTarget {
		t.Fatalf("switch: %v", switched)
	}
}
