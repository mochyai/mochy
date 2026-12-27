//go:build darwin || linux

package httpapi_test

import (
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/environment/app"
	environmentdata "github.com/mochyai/mochy/internal/environment/data"
	"github.com/mochyai/mochy/internal/environment/domain"
	"github.com/mochyai/mochy/internal/environment/httpapi"
	"github.com/mochyai/mochy/internal/execenv"
	"github.com/mochyai/mochy/internal/execenv/fake"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/sqlite"
	"github.com/mochyai/mochy/internal/testkit/logicalclock"
)

func TestBranchLockWorldMountsAndRenameHTTPAPI(t *testing.T) {
	ctx := t.Context()
	db, err := sqlite.Open(ctx, "sqlite:"+t.TempDir(), []store.Migrations{environmentdata.Migrations()})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := db.Close(); err != nil {
			t.Errorf("close db: %v", err)
		}
	})

	clk := logicalclock.New(time.Date(2026, 12, 18, 10, 0, 0, 0, time.UTC))
	repos := environmentdata.New(db)
	worldsRepo := environmentdata.NewWorldsRepo(db)
	psRepo := environmentdata.NewProviderStateRepo(db)
	prevRepo := environmentdata.NewPreviewsRepo(db)

	sbBackend := fake.NewBackend(t.TempDir())
	sbBackend.SetDaemonStatus(execenv.DaemonStatus{ID: "d-1", IsolationVerified: true, StrongIsolation: true})
	sbProv := &invFake{Provisioner: sbBackend.New(), descs: map[string]execenv.Description{}}
	plan := app.SandboxPlan{Provider: fake.ProviderID, Auth: true}

	lc := app.NewLifecycle(app.LifecycleConfig{
		Plan:          plan,
		DB:            db,
		Worlds:        worldsRepo,
		ProviderState: psRepo,
		Previews:      prevRepo,
		Driver:        sbProv.driver(),
		Clock:         clk,
	})
	ws := app.Worlds{app.MachineProvider: fake.NewBackend(t.TempDir()).New().Driver(), fake.ProviderID: sbProv.driver()}
	sbs := app.NewSandboxes(plan, ws, repos).WithLifecycle(lc)
	ue := app.NewUserEnvironments(sbs, httpMachines{}).WithLifecycle(lc)

	bEnv := domain.NewBranchEnv("b-1", me, "t-1")
	if _, err := bEnv.AttachApproved(domain.MachineInfo{Machine: "m-1", Owner: me}, clk.Now()); err != nil {
		t.Fatal(err)
	}
	if err := bEnv.FocusMachine("m-1"); err != nil {
		t.Fatal(err)
	}
	if _, err := repos.Branches.Save(ctx, bEnv, 0); err != nil {
		t.Fatal(err)
	}

	ms := machines{
		"m-1": {Machine: "m-1", Owner: me},
		"m-2": {Machine: "m-2", Owner: me},
	}
	mux := http.NewServeMux()
	httpapi.Register(mux, httpapi.UseCases{
		GetBranchEnv:  app.NewGetBranchEnv(repos, allowAll, ms),
		SetFocus:      app.NewSetFocus(repos, allowAll).WithLifecycle(lc),
		MountMachine:  app.NewMountMachine(repos, allowAll, ms, clk),
		MountWorld:    app.NewMountWorld(repos, allowAll, lc),
		DetachMount:   app.NewDetachMount(repos, allowAll).WithSandbox(plan),
		DetachWorld:   app.NewDetachWorld(repos, allowAll, lc),
		SetBranchLock: app.NewSetBranchLock(repos, allowAll),
		Environments:  ue,
		NotFound:      errNotFound,
	})

	// Create a persistent workspace -> gets neutral name "工作区" and countdown DTOs.
	w := call(mux, "POST", "/environments", `{"persistent":true,"startup_cmd":"echo hi"}`, true)
	if w.Code != http.StatusCreated {
		t.Fatalf("POST /environments = %d: %s", w.Code, w.Body)
	}
	var envResp struct {
		ID               string `json:"id"`
		WorldID          string `json:"world_id"`
		Name             string `json:"name"`
		Lifecycle        string `json:"lifecycle"`
		StartupCmd       string `json:"startup_cmd"`
		IdleTimeoutSec   int64  `json:"idle_timeout_sec"`
		IdleSleepAt      int64  `json:"idle_sleep_at"`
		NeverAutoDestroy bool   `json:"never_auto_destroy"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &envResp); err != nil {
		t.Fatal(err)
	}
	if envResp.WorldID == "" || envResp.Name != "工作区" || envResp.Lifecycle != domain.LifecyclePersistentWorkspace ||
		envResp.StartupCmd != "echo hi" || !envResp.NeverAutoDestroy || envResp.IdleTimeoutSec <= 0 || envResp.IdleSleepAt <= 0 {
		t.Fatalf("created env = %+v", envResp)
	}

	// PATCH /environments/{id} renames it.
	w = call(mux, "PATCH", "/environments/"+envResp.WorldID, `{"name":"Web 服务"}`, true)
	if w.Code != http.StatusOK {
		t.Fatalf("PATCH /environments/{id} = %d: %s", w.Code, w.Body)
	}
	if err := json.Unmarshal(w.Body.Bytes(), &envResp); err != nil {
		t.Fatal(err)
	}
	if envResp.Name != "Web 服务" {
		t.Fatalf("renamed env.Name = %q, want Web 服务", envResp.Name)
	}

	// PUT /branches/b-1/environment/lock locks the branch and returns branchEnvJSON.
	w = call(mux, "PUT", "/branches/b-1/environment/lock", `{"locked":true}`, true)
	if w.Code != http.StatusOK {
		t.Fatalf("PUT lock = %d: %s", w.Code, w.Body)
	}
	var branchResp struct {
		Trust             string   `json:"trust"`
		EnvLocked         bool     `json:"env_locked"`
		MountedWorlds     []string `json:"mounted_worlds"`
		UnmountedMachines []string `json:"unmounted_machines"`
		Focus             struct {
			Kind      string `json:"kind"`
			MachineID string `json:"machine_id"`
			WorldID   string `json:"world_id"`
		} `json:"focus"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &branchResp); err != nil {
		t.Fatal(err)
	}
	if !branchResp.EnvLocked || branchResp.Trust != "isolated" {
		t.Fatalf("locked branchResp = %+v", branchResp)
	}

	// POST /branches/b-1/environment/mounts with world_id works while locked.
	w = call(mux, "POST", "/branches/b-1/environment/mounts", `{"world_id":"`+envResp.WorldID+`"}`, true)
	if w.Code != http.StatusNoContent {
		t.Fatalf("POST mount world = %d: %s", w.Code, w.Body)
	}

	// PUT /branches/b-1/environment/focus with kind="sandbox" & world_id focuses that world.
	w = call(mux, "PUT", "/branches/b-1/environment/focus", `{"kind":"sandbox","world_id":"`+envResp.WorldID+`"}`, true)
	if w.Code != http.StatusNoContent {
		t.Fatalf("PUT focus sandbox world = %d: %s", w.Code, w.Body)
	}

	// DELETE /branches/b-1/environment/mounts/m-1 records m-1 in unmounted_machines.
	w = call(mux, "DELETE", "/branches/b-1/environment/mounts/m-1", "", true)
	if w.Code != http.StatusNoContent {
		t.Fatalf("DELETE machine mount = %d: %s", w.Code, w.Body)
	}

	// GET /branches/b-1/environment reflects mounted_worlds, focus.world_id, and unmounted_machines.
	w = call(mux, "GET", "/branches/b-1/environment", "", true)
	if w.Code != http.StatusOK {
		t.Fatalf("GET branch env = %d: %s", w.Code, w.Body)
	}
	branchResp = struct {
		Trust             string   `json:"trust"`
		EnvLocked         bool     `json:"env_locked"`
		MountedWorlds     []string `json:"mounted_worlds"`
		UnmountedMachines []string `json:"unmounted_machines"`
		Focus             struct {
			Kind      string `json:"kind"`
			MachineID string `json:"machine_id"`
			WorldID   string `json:"world_id"`
		} `json:"focus"`
	}{}
	if err := json.Unmarshal(w.Body.Bytes(), &branchResp); err != nil {
		t.Fatal(err)
	}
	if len(branchResp.MountedWorlds) != 1 || branchResp.MountedWorlds[0] != envResp.WorldID {
		t.Fatalf("mounted_worlds = %v, want [%s]", branchResp.MountedWorlds, envResp.WorldID)
	}
	if branchResp.Focus.Kind != "sandbox" || branchResp.Focus.WorldID != envResp.WorldID {
		t.Fatalf("focus = %+v, want sandbox/%s", branchResp.Focus, envResp.WorldID)
	}
	if len(branchResp.UnmountedMachines) != 1 || branchResp.UnmountedMachines[0] != "m-1" {
		t.Fatalf("unmounted_machines = %v, want [m-1]", branchResp.UnmountedMachines)
	}

	// DELETE /branches/b-1/environment/world-mounts/{world} detaches the world.
	w = call(mux, "DELETE", "/branches/b-1/environment/world-mounts/"+envResp.WorldID, "", true)
	if w.Code != http.StatusNoContent {
		t.Fatalf("DELETE world mount = %d: %s", w.Code, w.Body)
	}
	w = call(mux, "GET", "/branches/b-1/environment", "", true)
	if err := json.Unmarshal(w.Body.Bytes(), &branchResp); err != nil {
		t.Fatal(err)
	}
	if len(branchResp.MountedWorlds) != 0 {
		t.Fatalf("mounted_worlds after detach = %v, want empty", branchResp.MountedWorlds)
	}
}
