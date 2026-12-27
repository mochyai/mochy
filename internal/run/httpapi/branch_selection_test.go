package httpapi_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	agentapp "github.com/mochyai/mochy/internal/agent/app"
	"github.com/mochyai/mochy/internal/agent/data/skilldir"
	agentsql "github.com/mochyai/mochy/internal/agent/data/sql"
	agentdomain "github.com/mochyai/mochy/internal/agent/domain"
	envdata "github.com/mochyai/mochy/internal/environment/data"
	execdomain "github.com/mochyai/mochy/internal/execution/domain"
	"github.com/mochyai/mochy/internal/identity"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/kernel/wallclock"
	modelapp "github.com/mochyai/mochy/internal/model/app"
	modelsql "github.com/mochyai/mochy/internal/model/data/sql"
	modeldomain "github.com/mochyai/mochy/internal/model/domain"
	"github.com/mochyai/mochy/internal/run/app"
	"github.com/mochyai/mochy/internal/run/httpapi"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/storetest/matrix"
	"github.com/mochyai/mochy/internal/toolrt"
	toolsapp "github.com/mochyai/mochy/internal/tools/app"
)

func TestBranchAgentSelectionHTTPAPI(t *testing.T) {
	t.Parallel()
	migs := append(richMigrations(), agentsql.Migrations())
	matrix.One(t, migs, func(t *testing.T, db store.DB) {
		ctx := t.Context()
		w := newWorld(t, db)
		w.seed(t)
		clk := wallclock.Clock{}

		chRepo := modelsql.NewChannels(db)
		catRepo := modelsql.NewCatalog(db)
		rtRepo := modelsql.NewRoutes(db)
		catalog := modelapp.NewCatalog(catRepo, chRepo, rtRepo)
		mvMain, err := catalog.CreateModel(ctx, modelapp.CreateModelInput{
			Scope: modeldomain.OwnerScope("o1"),
			Key:   "main-key",
			Name:  "Main Model",
		})
		if err != nil {
			t.Fatal(err)
		}

		toolCat, err := toolsapp.RegisterTools(ctx, toolsapp.Deps{}, []toolrt.Tool{
			stubTool{name: "web_search", group: "web"},
			stubTool{name: "generate_image", group: "image"},
		})
		if err != nil {
			t.Fatal(err)
		}

		agentSt := agentsql.New(db, clk)
		p, _, err := agentdomain.NewPreset("o1", "p1", agentdomain.Spec{
			Name:       "Helper",
			Mode:       agentdomain.ModeAgent,
			Model:      agentdomain.CatalogModelID(mvMain.ID),
			ToolGroups: []string{"web"},
		})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := agentSt.Create(ctx, p); err != nil {
			t.Fatal(err)
		}

		resolve := agentapp.NewResolveRunConfig(agentSt, db, agentSt.Bind, catalog, toolCat, skilldir.Open(""), nil)
		cfgs := &app.Configs{Agents: resolve, Runs: w.runs}
		admission := app.NewAdmission(w.runs, w.Stores.Conversation, cfgs, w.Stores, images{}, catalog)

		mux := http.NewServeMux()
		httpapi.Register(mux, httpapi.UseCases{
			Admission:    admission,
			SendNow:      app.NewSendNow(admission),
			Queries:      app.NewQueries(w.runs),
			Stop:         app.NewStopByKey(w.runs, turns{w}.Do, stopper{w}),
			Delete:       app.NewDeleteBranch(w.DeleteDeps()),
			Models:       catalog,
			Tools:        toolCat,
			Conversation: w.Stores.Conversation,
			Configs:      cfgs,
		})
		srv := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
			if o := r.Header.Get("X-Owner"); o != "" {
				r = r.WithContext(identity.WithPrincipal(r.Context(), kernel.Principal{Owner: kernel.OwnerID(o)}))
			}
			mux.ServeHTTP(rw, r)
		}))
		t.Cleanup(srv.Close)
		s := &server{Server: srv, w: w}

		// Seed branch via POST /trees so last run records selection.
		started := s.do(t, "POST", "/trees", "o1", `{"key":"k-start","message":{"content":"hi"},"agent":{"preset_id":"p1","model":"main-key"}}`)
		if started.Code != http.StatusAccepted {
			t.Fatalf("start = %d %v", started.Code, started.Body)
		}
		br := started.Body["branch"].(string)

		// Foreign owner and missing branch get 404; retired PUT gets 405.
		if r := s.do(t, "GET", "/branches/"+br+"/agent-selection", "o2", ""); r.Code != http.StatusNotFound {
			t.Fatalf("foreign GET = %d, want 404", r.Code)
		}
		if r := s.do(t, "GET", "/branches/missing-branch/agent-selection", "o1", ""); r.Code != http.StatusNotFound {
			t.Fatalf("missing GET = %d, want 404", r.Code)
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodPut, s.URL+"/branches/"+br+"/agent-selection", nil)
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("X-Owner", "o1")
		putResp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		_ = putResp.Body.Close()
		if putResp.StatusCode != http.StatusMethodNotAllowed {
			t.Fatalf("retired PUT = %d, want 405", putResp.StatusCode)
		}

		// Initial GET returns from="run", version=0, and recorded selection.
		r := s.do(t, "GET", "/branches/"+br+"/agent-selection", "o1", "")
		if r.Code != http.StatusOK || r.Body["from"] != "run" || r.Body["version"] != float64(0) || r.Body["run_id"] != started.Body["run"] {
			t.Fatalf("initial GET = %d %v", r.Code, r.Body)
		}

		// Finish initial agent run and commit a Chat turn: GET returns selection=chat + inactive_agent=p1.
		w.end(t, kernel.RunID(started.Body["run"].(string)), execdomain.Outcome{Status: execdomain.Completed})
		chatStarted := s.do(t, "POST", "/branches/"+br+"/messages", "o1",
			`{"key":"k-chat","message":{"content":"bare"},"agent":{"preset_id":"builtin:chat","model":"main-key"}}`)
		if chatStarted.Code != http.StatusAccepted {
			t.Fatalf("chat send = %d %v", chatStarted.Code, chatStarted.Body)
		}
		r = s.do(t, "GET", "/branches/"+br+"/agent-selection", "o1", "")
		if r.Code != http.StatusOK || r.Body["from"] != "run" || r.Body["run_id"] != chatStarted.Body["run"] {
			t.Fatalf("GET after Chat run = %d %v", r.Code, r.Body)
		}
		rawChat, _ := json.Marshal(r.Body["selection"])
		rawInactive, _ := json.Marshal(r.Body["inactive_agent"])
		var gotChat, gotInactive app.AgentSelection
		if err := json.Unmarshal(rawChat, &gotChat); err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal(rawInactive, &gotInactive); err != nil {
			t.Fatal(err)
		}
		if gotChat.PresetID != agentdomain.BuiltinPrefix+"chat" || gotInactive.PresetID != "p1" {
			t.Fatalf("GET after Chat run: selection=%+v inactive_agent=%+v", gotChat, gotInactive)
		}
	})
}

func TestPostTreesExplicitLockEnvOverridesPreset(t *testing.T) {
	t.Parallel()
	migs := append(richMigrations(), agentsql.Migrations())
	matrix.One(t, migs, func(t *testing.T, db store.DB) {
		ctx := t.Context()
		w := newWorld(t, db)
		w.seed(t)
		clk := wallclock.Clock{}

		chRepo := modelsql.NewChannels(db)
		catRepo := modelsql.NewCatalog(db)
		rtRepo := modelsql.NewRoutes(db)
		catalog := modelapp.NewCatalog(catRepo, chRepo, rtRepo)
		mv, err := catalog.CreateModel(ctx, modelapp.CreateModelInput{
			Scope: modeldomain.OwnerScope("o1"),
			Key:   "main-key",
			Name:  "Main Model",
		})
		if err != nil {
			t.Fatal(err)
		}
		toolCat, err := toolsapp.RegisterTools(ctx, toolsapp.Deps{}, []toolrt.Tool{
			stubTool{name: "web_search", group: "web"},
		})
		if err != nil {
			t.Fatal(err)
		}
		agentSt := agentsql.New(db, clk)
		pLocked, _, err := agentdomain.NewPreset("o1", "p-locked", agentdomain.Spec{
			Name:           "Locked Default",
			Mode:           agentdomain.ModeAgent,
			Model:          agentdomain.CatalogModelID(mv.ID),
			ToolGroups:     []string{"web"},
			DefaultLockEnv: true,
		})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := agentSt.Create(ctx, pLocked); err != nil {
			t.Fatal(err)
		}
		pUnlocked, _, err := agentdomain.NewPreset("o1", "p-unlocked", agentdomain.Spec{
			Name:       "Unlocked Default",
			Mode:       agentdomain.ModeAgent,
			Model:      agentdomain.CatalogModelID(mv.ID),
			ToolGroups: []string{"web"},
		})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := agentSt.Create(ctx, pUnlocked); err != nil {
			t.Fatal(err)
		}

		resolve := agentapp.NewResolveRunConfig(agentSt, db, agentSt.Bind, catalog, toolCat, skilldir.Open(""), nil)
		cfgs := &app.Configs{Agents: resolve, Runs: w.runs}
		admission := app.NewAdmission(w.runs, w.Stores.Conversation, cfgs, w.Stores, images{}, catalog)

		mux := http.NewServeMux()
		httpapi.Register(mux, httpapi.UseCases{
			Admission:    admission,
			SendNow:      app.NewSendNow(admission),
			Queries:      app.NewQueries(w.runs),
			Stop:         app.NewStopByKey(w.runs, turns{w}.Do, stopper{w}),
			Delete:       app.NewDeleteBranch(w.DeleteDeps()),
			Models:       catalog,
			Tools:        toolCat,
			Conversation: w.Stores.Conversation,
			Configs:      cfgs,
		})
		srv := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
			if o := r.Header.Get("X-Owner"); o != "" {
				r = r.WithContext(identity.WithPrincipal(r.Context(), kernel.Principal{Owner: kernel.OwnerID(o)}))
			}
			mux.ServeHTTP(rw, r)
		}))
		t.Cleanup(srv.Close)
		s := &server{Server: srv, w: w}
		envBranches := envdata.New(db).Branches

		// 1. DefaultLockEnv preset with no lock_env field -> locked.
		r1 := s.do(t, "POST", "/trees", "o1", `{"key":"k-l1","message":{"content":"hi"},"agent":{"preset_id":"p-locked"}}`)
		if r1.Code != http.StatusAccepted {
			t.Fatalf("r1 = %d %v", r1.Code, r1.Body)
		}
		e1, _, err := envBranches.Get(ctx, kernel.BranchID(r1.Body["branch"].(string)))
		if err != nil || !e1.EnvLocked() {
			t.Fatalf("default locked preset: envLocked=%v err=%v, want true", e1 != nil && e1.EnvLocked(), err)
		}

		// 2. DefaultLockEnv preset with explicit lock_env=false -> unlocked!
		r2 := s.do(t, "POST", "/trees", "o1", `{"key":"k-l2","message":{"content":"hi"},"agent":{"preset_id":"p-locked"},"lock_env":false}`)
		if r2.Code != http.StatusAccepted {
			t.Fatalf("r2 = %d %v", r2.Code, r2.Body)
		}
		e2, _, err := envBranches.Get(ctx, kernel.BranchID(r2.Body["branch"].(string)))
		if err != nil || e2.EnvLocked() {
			t.Fatalf("explicit lock_env=false on locked preset: envLocked=%v err=%v, want false", e2 != nil && e2.EnvLocked(), err)
		}

		// 3. Unlocked preset with explicit lock_env=true -> locked!
		r3 := s.do(t, "POST", "/trees", "o1", `{"key":"k-l3","message":{"content":"hi"},"agent":{"preset_id":"p-unlocked"},"lock_env":true}`)
		if r3.Code != http.StatusAccepted {
			t.Fatalf("r3 = %d %v", r3.Code, r3.Body)
		}
		e3, _, err := envBranches.Get(ctx, kernel.BranchID(r3.Body["branch"].(string)))
		if err != nil || !e3.EnvLocked() {
			t.Fatalf("explicit lock_env=true on unlocked preset: envLocked=%v err=%v, want true", e3 != nil && e3.EnvLocked(), err)
		}
	})
}
