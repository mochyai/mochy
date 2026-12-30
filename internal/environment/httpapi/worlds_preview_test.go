//go:build darwin || linux

package httpapi_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/environment/app"
	environmentdata "github.com/mochyai/mochy/internal/environment/data"
	"github.com/mochyai/mochy/internal/environment/domain"
	"github.com/mochyai/mochy/internal/environment/httpapi"
	"github.com/mochyai/mochy/internal/execenv"
	"github.com/mochyai/mochy/internal/execenv/fake"
	"github.com/mochyai/mochy/internal/identity"
	"github.com/mochyai/mochy/internal/kernel"
	machinedomain "github.com/mochyai/mochy/internal/machine/domain"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/sqlite"
	"github.com/mochyai/mochy/internal/testkit/logicalclock"
)

type httpMachines struct{}

func (httpMachines) GetStatus(context.Context, kernel.OwnerID, kernel.MachineID) (machinedomain.StatusView, error) {
	return machinedomain.StatusView{}, machinedomain.ErrNotOwner
}
func (httpMachines) ListMachines(context.Context, kernel.Principal) ([]machinedomain.StatusView, error) {
	return nil, nil
}
func (httpMachines) Machine(context.Context, kernel.MachineID) (*machinedomain.Machine, error) {
	return nil, store.ErrNotFound
}
func (httpMachines) OwnedMachines(context.Context, kernel.OwnerID) ([]*machinedomain.Machine, error) {
	return nil, nil
}
func (httpMachines) MachineAt(context.Context, store.Snapshot, kernel.MachineID) (*machinedomain.Machine, error) {
	return nil, store.ErrNotFound
}
func (httpMachines) OwnedMachinesAt(context.Context, store.Snapshot, kernel.OwnerID) ([]*machinedomain.Machine, error) {
	return nil, nil
}

type invFake struct {
	*fake.Provisioner
	descs map[string]execenv.Description
}

func (p *invFake) Ensure(ctx context.Context, key execenv.WorldKey, spec execenv.Spec) (execenv.Ref, error) {
	ref, err := p.Provisioner.Ensure(ctx, key, spec)
	if err != nil {
		return ref, err
	}
	p.descs[ref.Handle] = execenv.Description{Ref: ref, Owner: spec.Owner, Key: key, State: "running", Status: "Up"}
	return ref, nil
}
func (p *invFake) Stop(ctx context.Context, ref execenv.Ref, grace time.Duration) error {
	if err := p.Provisioner.Stop(ctx, ref, grace); err != nil {
		return err
	}
	if d, ok := p.descs[ref.Handle]; ok {
		d.State, d.Status = "exited", "Exited"
		p.descs[ref.Handle] = d
	}
	return nil
}
func (p *invFake) Describe(_ context.Context, ref execenv.Ref) (execenv.Description, error) {
	if d, ok := p.descs[ref.Handle]; ok {
		return d, nil
	}
	return execenv.Description{}, execenv.ErrNotFound
}
func (p *invFake) Owned(_ context.Context, o kernel.OwnerID) ([]execenv.Description, error) {
	var out []execenv.Description
	for _, d := range p.descs {
		if d.Owner == o {
			out = append(out, d)
		}
	}
	return out, nil
}

func (p *invFake) driver() execenv.Driver {
	return execenv.Driver{
		Provisioner:   p,
		Inventory:     p,
		Suspender:     p,
		VolumeCleaner: p,
		Dialer:        p,
		DaemonInfo:    p,
	}
}

func TestWorldsAndPreviewsHTTPAPI(t *testing.T) {
	ctx := t.Context()
	db, err := sqlite.Open(ctx, "sqlite:"+t.TempDir(), []store.Migrations{environmentdata.Migrations()})
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	clk := logicalclock.New(time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC))
	repos := environmentdata.New(db)
	worldsRepo := environmentdata.NewWorldsRepo(db)
	psRepo := environmentdata.NewProviderStateRepo(db)
	prevRepo := environmentdata.NewPreviewsRepo(db)

	sbBackend := fake.NewBackend(t.TempDir())
	sbBackend.SetDaemonStatus(execenv.DaemonStatus{ID: "d1", IsolationVerified: true, UsesNamedVolumes: true})
	sbProv := &invFake{Provisioner: sbBackend.New(), descs: make(map[string]execenv.Description)}
	plan := app.SandboxPlan{Provider: fake.ProviderID, Auth: true}
	lc := app.NewLifecycle(app.LifecycleConfig{
		Plan:            plan,
		DB:              db,
		Worlds:          worldsRepo,
		ProviderState:   psRepo,
		Previews:        prevRepo,
		Driver:          sbProv.driver(),
		Clock:           clk,
		AllowedProfiles: []domain.Profile{domain.ProfileDefault, domain.ProfileHeavy},
		AllowedTiers:    []domain.CapabilityTier{domain.TierStandard, domain.TierElevated},
	})
	ws := app.Worlds{app.MachineProvider: fake.NewBackend(t.TempDir()).New().Driver(), fake.ProviderID: sbProv.driver()}
	sbs := app.NewSandboxes(plan, ws, repos).WithLifecycle(lc)
	ue := app.NewUserEnvironments(sbs, httpMachines{}).WithLifecycle(lc)
	prevs := app.NewPreviews(app.PreviewsConfig{
		DB:        db,
		Store:     prevRepo,
		Lifecycle: lc,
		AuthURL: func(_ context.Context, id, ticket, _ string) (string, error) {
			origin := "http://" + id + ".localhost:8080"
			if ticket == "" {
				return origin, nil
			}
			return origin + "/_mochy_preview_auth?ticket=" + ticket, nil
		},
		Clock: clk,
	})

	mux := http.NewServeMux()
	httpapi.Register(mux, httpapi.UseCases{
		GetBranchEnv: app.NewGetBranchEnv(repos, allowAll),
		SetFocus:     app.NewSetFocus(repos, allowAll),
		MountMachine: app.NewMountMachine(repos, allowAll, httpMachines{}, clk),
		DetachMount:  app.NewDetachMount(repos, allowAll),
		Default:      app.NewOwnerDefault(repos, httpMachines{}, plan, clk),
		NotFound:     store.ErrNotFound,
		Environments: ue,
		Previews:     prevs,
	})

	alice := kernel.Principal{Owner: "alice"}
	doReq := func(method, path, body string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, path, bytes.NewBufferString(body))
		r = r.WithContext(identity.WithPrincipal(r.Context(), alice))
		r = r.WithContext(identity.WithExternal(r.Context(), identity.External{SessionID: "sess-1", Expires: clk.Now().Add(time.Hour)}))
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, r)
		return w
	}

	// 1. POST /environments creates primary persistent world (first persistent needs no extra confirm).
	w := doReq(http.MethodPost, "/environments", `{"trust":"personal","persistent":true}`)
	if w.Code != http.StatusCreated {
		t.Fatalf("create primary = %d %s", w.Code, w.Body.String())
	}
	var primary map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &primary); err != nil {
		t.Fatal(err)
	}
	worldID, _ := primary["world_id"].(string)
	if worldID == "" || primary["tier"] != "primary" || primary["can_upgrade_spec"] != true {
		t.Fatalf("primary DTO = %+v", primary)
	}

	// 2. Second persistent personal env without confirm_additional_persistent -> 409.
	w = doReq(http.MethodPost, "/environments", `{"trust":"personal","persistent":true}`)
	if w.Code != http.StatusConflict {
		t.Fatalf("2nd persistent without confirm = %d %s, want 409", w.Code, w.Body.String())
	}

	// 3. Isolated env creation succeeds low-friction.
	w = doReq(http.MethodPost, "/environments", `{"trust":"isolated","persistent":false}`)
	if w.Code != http.StatusCreated {
		t.Fatalf("create isolated = %d %s", w.Code, w.Body.String())
	}

	// 4. PATCH /environments/{id}/spec upgrades profile & startup_cmd.
	w = doReq(http.MethodPatch, "/environments/"+worldID+"/spec", `{"profile":"heavy","startup_cmd":"echo ok"}`)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"heavy"`) {
		t.Fatalf("upgrade spec = %d %s", w.Code, w.Body.String())
	}

	// 5. Manual sleep while held returns 409 with active_holds; after release returns 200; wake returns 200.
	if _, err := lc.AcquireHold(ctx, worldID, domain.Hold{
		WorldID: worldID, HoldKey: "run:busy", Kind: domain.HoldRun, PreventsSleep: true, AttemptID: "a1",
	}); err != nil {
		t.Fatal(err)
	}
	w = doReq(http.MethodPost, "/environments/"+worldID+"/sleep", "")
	if w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), `"run"`) {
		t.Fatalf("busy sleep = %d %s, want 409 with active_holds", w.Code, w.Body.String())
	}
	if _, err := lc.ReleaseHold(ctx, worldID, "run:busy", "a1"); err != nil {
		t.Fatal(err)
	}
	w = doReq(http.MethodPost, "/environments/"+worldID+"/sleep", "")
	if w.Code != http.StatusOK {
		t.Fatalf("idle sleep = %d %s", w.Code, w.Body.String())
	}
	w = doReq(http.MethodPost, "/environments/"+worldID+"/wake", "")
	if w.Code != http.StatusOK {
		t.Fatalf("wake = %d %s", w.Code, w.Body.String())
	}

	// 6. Preview create, list, open-ticket (Cache-Control: no-store), and revoke.
	w = doReq(http.MethodPost, "/environments/"+worldID+"/previews", `{"port":3000,"initial_path":"/","title":"App"}`)
	if w.Code != http.StatusCreated {
		t.Fatalf("create preview = %d %s", w.Code, w.Body.String())
	}
	var prev map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &prev); err != nil {
		t.Fatal(err)
	}
	pid, _ := prev["id"].(string)
	w = doReq(http.MethodPost, "/environments/previews/"+pid+"/open-ticket", "")
	if w.Code != http.StatusOK || w.Header().Get("Cache-Control") != "no-store" || !strings.Contains(w.Body.String(), "/_mochy_preview_auth?ticket=") {
		t.Fatalf("open-ticket = %d cc=%q body=%s", w.Code, w.Header().Get("Cache-Control"), w.Body.String())
	}
	for _, tc := range []struct {
		acceptLang []string
		wantSuffix string
	}{
		{[]string{"en-US;q=0.1, zh-CN;q=0.9"}, "&lang=zh-CN"},
		{[]string{"zh-CN;q=0, en-US;q=1"}, "&lang=en"},
		{[]string{"zh_CN"}, "&lang=zh-CN"},
		{[]string{"en;q=0.2", "zh;q=0.8"}, "&lang=zh-CN"},
	} {
		req := httptest.NewRequest(http.MethodPost, "/environments/previews/"+pid+"/open-ticket", nil)
		req = req.WithContext(identity.WithPrincipal(req.Context(), kernel.Principal{Owner: "alice"}))
		for _, value := range tc.acceptLang {
			req.Header.Add("Accept-Language", value)
		}
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		var ticket struct {
			URL string `json:"url"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &ticket); err != nil {
			t.Fatalf("open-ticket decode: %v", err)
		}
		if rec.Code != http.StatusOK || !strings.HasSuffix(ticket.URL, tc.wantSuffix) {
			t.Fatalf("open-ticket Accept-Language=%q -> %d url=%q, want suffix %q", tc.acceptLang, rec.Code, ticket.URL, tc.wantSuffix)
		}
	}
	w = doReq(http.MethodDelete, "/environments/previews/"+pid, "")
	if w.Code != http.StatusNoContent {
		t.Fatalf("revoke preview = %d %s", w.Code, w.Body.String())
	}

	// 7. DELETE primary world without confirm=true -> 409; with confirm=true -> 204.
	w = doReq(http.MethodDelete, "/environments/"+worldID, "")
	if w.Code != http.StatusConflict {
		t.Fatalf("delete without confirm = %d %s, want 409", w.Code, w.Body.String())
	}
	w = doReq(http.MethodDelete, "/environments/"+worldID+"?confirm=true", "")
	if w.Code != http.StatusNoContent {
		t.Fatalf("delete with confirm = %d %s, want 204", w.Code, w.Body.String())
	}

	// 8. GET /branches/{branch}/environment exposes trust ("personal" vs "isolated").
	bPers := domain.NewBranchEnv("b-http-pers", "alice", "t-http-pers")
	bIso, _ := domain.NewBranchEnvWithBoundary("b-http-iso", "alice", "t-http-iso", domain.IsolatedBoundary("B-http"))
	for _, e := range []*domain.BranchEnv{bPers, bIso} {
		if _, err := repos.Branches.Save(ctx, e, 0); err != nil {
			t.Fatal(err)
		}
	}
	w = doReq(http.MethodGet, "/branches/b-http-pers/environment", "")
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"trust":"personal"`) {
		t.Fatalf("personal branch env = %d %s", w.Code, w.Body.String())
	}
	w = doReq(http.MethodGet, "/branches/b-http-iso/environment", "")
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"trust":"isolated"`) {
		t.Fatalf("isolated branch env = %d %s", w.Code, w.Body.String())
	}
}
