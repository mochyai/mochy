//go:build darwin || linux

package app_test

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	envapp "github.com/mochyai/mochy/internal/environment/app"
	environmentdata "github.com/mochyai/mochy/internal/environment/data"
	envdomain "github.com/mochyai/mochy/internal/environment/domain"
	"github.com/mochyai/mochy/internal/execenv"
	"github.com/mochyai/mochy/internal/execenv/fake"
	"github.com/mochyai/mochy/internal/kernel"
	machinedomain "github.com/mochyai/mochy/internal/machine/domain"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/sqlite"
	"github.com/mochyai/mochy/internal/testkit/logicalclock"
	"github.com/mochyai/mochy/internal/tool"
	"github.com/mochyai/mochy/internal/toolrt"
	"github.com/mochyai/mochy/internal/tools/app"
	"github.com/mochyai/mochy/internal/tools/domain"
)

type previewTestMachines struct{}

func (previewTestMachines) GetStatus(context.Context, kernel.OwnerID, kernel.MachineID) (machinedomain.StatusView, error) {
	return machinedomain.StatusView{}, machinedomain.ErrNotOwner
}
func (previewTestMachines) ListMachines(context.Context, kernel.Principal) ([]machinedomain.StatusView, error) {
	return nil, nil
}
func (previewTestMachines) Machine(context.Context, kernel.MachineID) (*machinedomain.Machine, error) {
	return nil, store.ErrNotFound
}
func (previewTestMachines) OwnedMachines(context.Context, kernel.OwnerID) ([]*machinedomain.Machine, error) {
	return nil, nil
}
func (previewTestMachines) MachineAt(context.Context, store.Snapshot, kernel.MachineID) (*machinedomain.Machine, error) {
	return nil, store.ErrNotFound
}
func (previewTestMachines) OwnedMachinesAt(context.Context, store.Snapshot, kernel.OwnerID) ([]*machinedomain.Machine, error) {
	return nil, nil
}

func TestCreatePreviewStripsOpenTicketPathFromModelText(t *testing.T) {
	t.Parallel()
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

	clk := logicalclock.New(time.Date(2026, 12, 18, 12, 0, 0, 0, time.UTC))
	repos := environmentdata.New(db)
	worldsRepo := environmentdata.NewWorldsRepo(db)
	psRepo := environmentdata.NewProviderStateRepo(db)
	prevRepo := environmentdata.NewPreviewsRepo(db)

	sbBackend := fake.NewBackend(t.TempDir())
	sbBackend.SetDaemonStatus(execenv.DaemonStatus{ID: "d-prev", IsolationVerified: true})
	sbProv := sbBackend.New()
	plan := envapp.SandboxPlan{Provider: fake.ProviderID, Auth: true}

	lc := envapp.NewLifecycle(envapp.LifecycleConfig{
		Plan:          plan,
		DB:            db,
		Worlds:        worldsRepo,
		ProviderState: psRepo,
		Previews:      prevRepo,
		Driver:        sbProv.Driver(),
		Clock:         clk,
	})
	ws := envapp.Worlds{envapp.MachineProvider: fake.NewBackend(t.TempDir()).New().Driver(), fake.ProviderID: sbProv.Driver()}
	resolve, err := envapp.NewResolveWorld(repos, ws, plan, previewTestMachines{}, previewTestMachines{}, clk)
	if err != nil {
		t.Fatal(err)
	}
	resolve.WithLifecycle(lc)

	prevs := envapp.NewPreviews(envapp.PreviewsConfig{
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

	alice := kernel.Principal{Owner: "alice"}
	wv, err := lc.CreateUserWorld(ctx, alice, envapp.CreateWorldReq{Persistent: true})
	if err != nil {
		t.Fatal(err)
	}
	bEnv := envdomain.NewBranchEnv("b-prev", "alice", "t-prev")
	bEnv.FocusWorld(wv.World.ID, envdomain.SandboxFocus{Key: wv.World.WorldKey, Handle: wv.World.Handle})
	if _, err := repos.Branches.Save(ctx, bEnv, 0); err != nil {
		t.Fatal(err)
	}

	ts := app.EnvTools(app.EnvDeps{
		Previews: prevs,
		Current:  resolve,
	})
	e := newEnv(t, ts)

	// Verify Preview description tells the model to verify listening port and call proactively,
	// and Environment description does not claim containers are disposable.
	for _, tl := range ts {
		ti, err := tl.Info(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if ti.Name == app.ToolPreview {
			if !strings.Contains(ti.Desc, "listening") || !strings.Contains(ti.Desc, "proactively") {
				t.Fatalf("Preview desc missing guidance: %q", ti.Desc)
			}
		}
		if ti.Name == domain.ToolEnvironment {
			if strings.Contains(strings.ToLower(ti.Desc), "disposable") {
				t.Fatalf("Environment desc still contains 'disposable': %q", ti.Desc)
			}
		}
	}

	// Execute Preview and verify open_ticket_path is absent from Content but present in Display.
	w, err := resolve.Do(ctx, "b-prev")
	if err != nil {
		t.Fatal(err)
	}
	cw := envapp.CallWorld(w)
	sel := tool.Selection{Mode: "agent", Groups: []string{app.GroupShell}}
	o, err := e.cat.Execute(ctx, toolrt.Invocation{
		Name: app.ToolPreview,
		Args: `{"action":"open","port":3000,"path":"/app","title":"Dev App"}`,
		Scope: toolrt.Scope{
			Owner:     "alice",
			Branch:    "b-prev",
			Exec:      "ex-prev",
			Selection: sel,
			World:     cw,
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	var text string
	if o.Result != nil {
		for _, p := range o.Result.Parts {
			text += p.Text
		}
	}
	if o.IsError {
		t.Fatalf("Preview returned error outcome: %s", text)
	}
	if strings.Contains(text, "open_ticket_path") || strings.Contains(text, "open-ticket") {
		t.Fatalf("model-facing text leaked open_ticket_path: %s", text)
	}
	var opened map[string]any
	if err := json.Unmarshal([]byte(text), &opened); err != nil || opened["reused"] != false || opened["status"] != "active" {
		t.Fatalf("first open must report a new active preview: %s", text)
	}
	var disp map[string]app.PreviewDisplay
	if err := json.Unmarshal(o.Display, &disp); err != nil {
		t.Fatalf("unmarshal Display: %v (%s)", err, o.Display)
	}
	if disp["preview"].PreviewID == "" || disp["preview"].Port != 3000 || !strings.HasSuffix(disp["preview"].OpenTicketPath, "/open-ticket") {
		t.Fatalf("Display = %+v, want populated PreviewID/Port/OpenTicketPath", disp["preview"])
	}

	invoke := func(args string, wantErr bool) map[string]any {
		t.Helper()
		out, err := e.cat.Execute(ctx, toolrt.Invocation{Name: app.ToolPreview, Args: args, Scope: toolrt.Scope{Owner: "alice", Branch: "b-prev", Exec: "ex-prev", Selection: sel, World: cw}})
		if err != nil || out.IsError != wantErr {
			t.Fatalf("Preview %s: %+v %v", args, out, err)
		}
		if wantErr {
			return nil
		}
		var got map[string]any
		if err := json.Unmarshal([]byte(out.Result.Parts[0].Text), &got); err != nil {
			t.Fatal(err)
		}
		return got
	}
	id := disp["preview"].PreviewID
	otherWorld, err := lc.CreateUserWorld(ctx, alice, envapp.CreateWorldReq{Persistent: true, ConfirmAdditionalPersistent: true})
	if err != nil {
		t.Fatal(err)
	}
	wrongTarget := envapp.CreatePreviewReq{TargetKind: envdomain.TargetSandbox, WorldID: otherWorld.World.ID}
	if closed, err := prevs.CloseForTarget(ctx, alice, wrongTarget, id); err == nil || closed {
		t.Fatalf("closed a preview from another environment: %v, %v", closed, err)
	}
	if got, err := prevs.ListForTarget(ctx, alice, wrongTarget); err != nil || len(got) != 0 {
		t.Fatalf("previews from another environment: %v, %v", got, err)
	}
	repeated := invoke(`{"action":"open","port":3000,"path":"/app","ttl_minutes":5}`, false)
	if repeated["reused"] != true || repeated["status"] != "active" || !strings.Contains(fmt.Sprint(repeated["delivery"]), "chat") {
		t.Fatalf("missing preview delivery information: %v", repeated)
	}
	if repeated["preview_id"] != id || repeated["expires_at"] != disp["preview"].ExpiresAt || repeated["title"] != "Dev App" {
		t.Fatalf("reuse changed the grant: %v", repeated)
	}
	other := invoke(`{"action":"open","port":3000,"path":"/other"}`, false)
	if other["preview_id"] == id {
		t.Fatal("different initial paths shared a preview")
	}
	list := invoke(`{"action":"list"}`, false)["previews"].([]any)
	if len(list) != 2 {
		t.Fatalf("active previews: %v", list)
	}
	invoke(`{"action":"close"}`, true)
	invoke(`{"action":"open","port":65536}`, true)
	invoke(`{"action":"unknown"}`, true)
	capped := invoke(`{"action":"open","port":3000,"ttl_minutes":1441}`, false)
	if capped["expires_at"] != clk.Now().Add(24*time.Hour).UTC().Format(time.RFC3339) {
		t.Fatalf("max lifetime: %v", capped)
	}
	invoke(`{"action":"close","preview_id":"`+capped["preview_id"].(string)+`"}`, false)
	closeArgs := `{"action":"close","preview_id":"` + id + `"}`
	closed := invoke(closeArgs, false)
	if closed["status"] != "inactive" || closed["service"] != "unchanged" {
		t.Fatalf("missing post-close state: %v", closed)
	}
	if closed["closed"] != true || invoke(closeArgs, false)["closed"] != false {
		t.Fatal("expected only the first close to revoke the preview")
	}
	remaining := invoke(`{"action":"list"}`, false)["previews"].([]any)
	if len(remaining) != 1 || remaining[0].(map[string]any)["preview_id"] != other["preview_id"] {
		t.Fatalf("remaining previews: %v", remaining)
	}
	if invoke(`{"action":"open","port":3000,"path":"/app"}`, false)["preview_id"] == id {
		t.Fatal("reopened revoked preview")
	}
}
