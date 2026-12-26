package httpapi_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"

	"github.com/cloudwego/eino/schema"

	agentapp "github.com/mochyai/mochy/internal/agent/app"
	agentsql "github.com/mochyai/mochy/internal/agent/data/sql"
	agentdomain "github.com/mochyai/mochy/internal/agent/domain"
	"github.com/mochyai/mochy/internal/identity"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/kernel/wallclock"
	modelapp "github.com/mochyai/mochy/internal/model/app"
	modelsql "github.com/mochyai/mochy/internal/model/data/sql"
	modeldomain "github.com/mochyai/mochy/internal/model/domain"
	"github.com/mochyai/mochy/internal/run/app"
	"github.com/mochyai/mochy/internal/run/domain"
	"github.com/mochyai/mochy/internal/run/httpapi"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/storetest/matrix"
	"github.com/mochyai/mochy/internal/tool"
	"github.com/mochyai/mochy/internal/toolrt"
	toolsapp "github.com/mochyai/mochy/internal/tools/app"
	toolsdomain "github.com/mochyai/mochy/internal/tools/domain"
)

type spyConfig struct {
	lastSel *app.AgentSelection
	err     error
}

func (c *spyConfig) Resolve(_ context.Context, _ kernel.OwnerID, _ kernel.BranchID, sel *app.AgentSelection) (domain.ConfigSnapshot, error) {
	c.lastSel = sel
	if c.err != nil {
		return domain.ConfigSnapshot{}, c.err
	}
	return domain.ConfigSnapshot{Body: []byte(`{"v":1,"model":"m1","mode":"agent"}`), Mode: agentdomain.ModeAgent}, nil
}

func (c *spyConfig) ResolveWithLast(ctx context.Context, o kernel.OwnerID, b kernel.BranchID, last *domain.Record) (domain.ConfigSnapshot, error) {
	if last != nil {
		return last.Config, nil
	}
	return c.Resolve(ctx, o, b, nil)
}

type stubTool struct {
	name  tool.ToolName
	group string
}

func (s stubTool) Name() tool.ToolName { return s.name }
func (s stubTool) Traits() tool.Traits {
	return tool.Traits{
		Idempotent:     tool.Yes,
		Yieldable:      tool.No,
		ConcurrentSafe: tool.Yes,
		Group:          s.group,
		Modes:          []string{"agent"},
	}
}
func (s stubTool) Info(context.Context) (*schema.ToolInfo, error) {
	return &schema.ToolInfo{Name: string(s.name), Desc: "stub"}, nil
}
func (s stubTool) Execute(context.Context, toolrt.Scope, json.RawMessage) (toolrt.Outcome, error) {
	return toolrt.Outcome{}, nil
}

func TestPrepareAgentSparseOverrides(t *testing.T) {
	t.Parallel()
	matrix.Run(t, richMigrations(), func(t *testing.T, db store.DB) {
		ctx := t.Context()
		w := newWorld(t, db)
		w.seed(t)

		chRepo := modelsql.NewChannels(db)
		catRepo := modelsql.NewCatalog(db)
		rtRepo := modelsql.NewRoutes(db)
		catalog := modelapp.NewCatalog(catRepo, chRepo, rtRepo)
		mvImg, err := catalog.CreateModel(ctx, modelapp.CreateModelInput{
			Scope: modeldomain.OwnerScope("o1"),
			Key:   "img-key",
			Name:  "Image Model",
		})
		if err != nil {
			t.Fatal(err)
		}

		// Register only "web" group so legacy alias "runner" (fs/shell/todo) is unoffered.
		toolCat, err := toolsapp.RegisterTools(ctx, toolsapp.Deps{}, []toolrt.Tool{
			stubTool{name: "web_search", group: "web"},
		})
		if err != nil {
			t.Fatal(err)
		}

		cfg := &spyConfig{}
		admission := app.NewAdmission(w.runs, w.Stores.Conversation, cfg, w.Stores, images{}, images{})
		h := http.NewServeMux()
		httpapi.Register(h, httpapi.UseCases{
			Admission: admission,
			SendNow:   app.NewSendNow(admission),
			Queries:   app.NewQueries(w.runs),
			Stop:      app.NewStopByKey(w.runs, turns{w}.Do, stopper{w}),
			Delete:    app.NewDeleteBranch(w.DeleteDeps()),
			Models:    catalog,
			Tools:     toolCat,
		})
		srv := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
			if o := r.Header.Get("X-Owner"); o != "" {
				r = r.WithContext(identity.WithPrincipal(r.Context(), kernel.Principal{Owner: kernel.OwnerID(o)}))
			}
			h.ServeHTTP(rw, r)
		}))
		t.Cleanup(srv.Close)
		s := &server{Server: srv, w: w}

		// 1. Omitted tools/skills/image_model stay nil (inherit).
		r := s.do(t, "POST", "/trees", "o1", `{"key":"k-inherit","message":{"content":"hi"},"agent":{"preset_id":"p1"}}`)
		if r.Code != http.StatusAccepted {
			t.Fatalf("inherit = %d %v", r.Code, r.Body)
		}
		if cfg.lastSel == nil || cfg.lastSel.Tools != nil || cfg.lastSel.Skills != nil || cfg.lastSel.ImageModel != nil {
			t.Fatalf("inherit selection = %+v, want nil Tools/Skills/ImageModel", cfg.lastSel)
		}

		// 2. Explicit empty tools/skills/image_model stay non-nil empty (clear).
		r = s.do(t, "POST", "/trees", "o1", `{"key":"k-clear","message":{"content":"hi"},"agent":{"preset_id":"p1","tools":[],"skills":[],"image_model":""}}`)
		if r.Code != http.StatusAccepted {
			t.Fatalf("clear = %d %v", r.Code, r.Body)
		}
		if cfg.lastSel == nil || cfg.lastSel.Tools == nil || len(*cfg.lastSel.Tools) != 0 ||
			cfg.lastSel.Skills == nil || len(*cfg.lastSel.Skills) != 0 ||
			cfg.lastSel.ImageModel == nil || *cfg.lastSel.ImageModel != "" {
			t.Fatalf("clear selection = %+v, want non-nil &[] / &[] / &\"\"", cfg.lastSel)
		}

		// 3. Legacy alias filtered to empty still preserves non-nil &[]string{} (never nil).
		r = s.do(t, "POST", "/trees", "o1", `{"key":"k-alias-empty","message":{"content":"hi"},"agent":{"preset_id":"p1","tools":["runner"]}}`)
		if r.Code != http.StatusAccepted {
			t.Fatalf("alias-empty = %d %v", r.Code, r.Body)
		}
		if cfg.lastSel == nil || cfg.lastSel.Tools == nil || len(*cfg.lastSel.Tools) != 0 {
			t.Fatalf("filtered alias selection = %+v, want non-nil empty Tools", cfg.lastSel)
		}

		// 4. Offered tool group + skills + image_model key normalization.
		r = s.do(t, "POST", "/trees", "o1", `{"key":"k-norm","message":{"content":"hi"},"agent":{"preset_id":"p1","tools":["runner","web","web"],"skills":["pdf"],"image_model":"img-key"}}`)
		if r.Code != http.StatusAccepted {
			t.Fatalf("normalize = %d %v", r.Code, r.Body)
		}
		if cfg.lastSel == nil || cfg.lastSel.Tools == nil || !slices.Equal(*cfg.lastSel.Tools, []string{"web"}) ||
			cfg.lastSel.Skills == nil || !slices.Equal(*cfg.lastSel.Skills, []string{"pdf"}) ||
			cfg.lastSel.ImageModel == nil || *cfg.lastSel.ImageModel != string(mvImg.ID) {
			t.Fatalf("normalized selection = %+v, want tools=[web] skills=[pdf] image_model=%s", cfg.lastSel, mvImg.ID)
		}
	})
}

func TestAgentResolutionErrorCodes(t *testing.T) {
	t.Parallel()
	matrix.Run(t, migrations, func(t *testing.T, db store.DB) {
		w := newWorld(t, db)
		w.seed(t)
		cfg := &spyConfig{}
		admission := app.NewAdmission(w.runs, w.Stores.Conversation, cfg, w.Stores, images{}, images{})
		h := http.NewServeMux()
		httpapi.Register(h, httpapi.UseCases{
			Admission: admission,
			SendNow:   app.NewSendNow(admission),
			Queries:   app.NewQueries(w.runs),
			Stop:      app.NewStopByKey(w.runs, turns{w}.Do, stopper{w}),
			Delete:    app.NewDeleteBranch(w.DeleteDeps()),
		})
		srv := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
			if o := r.Header.Get("X-Owner"); o != "" {
				r = r.WithContext(identity.WithPrincipal(r.Context(), kernel.Principal{Owner: kernel.OwnerID(o)}))
			}
			h.ServeHTTP(rw, r)
		}))
		t.Cleanup(srv.Close)
		s := &server{Server: srv, w: w}

		cases := []struct {
			name       string
			err        error
			wantStatus int
			wantCode   string
		}{
			{"preset_not_found", agentdomain.ErrPresetNotFound, http.StatusNotFound, "preset_not_found"},
			{"draft_not_found", agentdomain.ErrDraftNotFound, http.StatusNotFound, "draft_not_found"},
			{"invalid_spec", fmt.Errorf("%w: bad override", agentdomain.ErrInvalidSpec), http.StatusBadRequest, "invalid_spec"},
			{"mode_conflict", agentdomain.ErrModeConflict, http.StatusBadRequest, "mode_conflict"},
			{"unknown_skill", fmt.Errorf("%w: ghost", agentdomain.ErrUnknownSkill), http.StatusBadRequest, "unknown_skill"},
			{"model_required", agentdomain.ErrModelRequired, http.StatusBadRequest, "model_required"},
			{"unknown_tool_group", fmt.Errorf("%w: nope", toolsdomain.ErrUnknownToolGroup), http.StatusBadRequest, "unknown_tool_group"},
		}
		for i, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				cfg.err = tc.err
				body := fmt.Sprintf(`{"key":"err-%d","message":{"content":"hi"},"agent":{"preset_id":"p1"}}`, i)
				r := s.do(t, "POST", "/trees", "o1", body)
				if r.Code != tc.wantStatus || r.Body["error"] != tc.wantCode {
					t.Fatalf("POST /trees = %d %v, want %d %q", r.Code, r.Body, tc.wantStatus, tc.wantCode)
				}
			})
		}
	})
}

// TestAgentResolutionRealForRunErrorCodes wires the real agent ResolveRunConfig.ForRun
// into run/httpapi and checks HTTP error codes end-to-end without stubbing ConfigResolver.
func TestAgentResolutionRealForRunErrorCodes(t *testing.T) {
	t.Parallel()
	migs := append(richMigrations(), agentsql.Migrations())
	matrix.Run(t, migs, func(t *testing.T, db store.DB) {
		ctx := t.Context()
		w := newWorld(t, db)
		w.seed(t)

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
		})
		if err != nil {
			t.Fatal(err)
		}

		agentStore := agentsql.New(db, wallclock.Clock{})
		agentPreset, _, err := agentdomain.NewPreset("o1", "p1", agentdomain.Spec{
			Name:       "Agent One",
			Mode:       agentdomain.ModeAgent,
			Model:      agentdomain.CatalogModelID(mvMain.ID),
			ToolGroups: []string{"web"},
		})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := agentStore.Create(ctx, agentPreset); err != nil {
			t.Fatal(err)
		}
		chatPreset, _, err := agentdomain.NewPreset("o1", "p-chat", agentdomain.Spec{
			Name:  "Chat One",
			Mode:  agentdomain.ModeChat,
			Model: agentdomain.CatalogModelID(mvMain.ID),
		})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := agentStore.Create(ctx, chatPreset); err != nil {
			t.Fatal(err)
		}

		resolver := agentapp.NewResolveRunConfig(agentStore, db, agentStore.Bind, catalog, toolCat, nil, nil)
		configs := app.Configs{Agents: resolver, Runs: w.runs}
		admission := app.NewAdmission(w.runs, w.Stores.Conversation, configs, w.Stores, images{}, images{})
		h := http.NewServeMux()
		httpapi.Register(h, httpapi.UseCases{
			Admission: admission,
			SendNow:   app.NewSendNow(admission),
			Queries:   app.NewQueries(w.runs),
			Stop:      app.NewStopByKey(w.runs, turns{w}.Do, stopper{w}),
			Delete:    app.NewDeleteBranch(w.DeleteDeps()),
			Models:    catalog,
			Tools:     toolCat,
		})
		srv := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
			if o := r.Header.Get("X-Owner"); o != "" {
				r = r.WithContext(identity.WithPrincipal(r.Context(), kernel.Principal{Owner: kernel.OwnerID(o)}))
			}
			h.ServeHTTP(rw, r)
		}))
		t.Cleanup(srv.Close)
		s := &server{Server: srv, w: w}

		cases := []struct {
			name       string
			agentJSON  string
			wantStatus int
			wantCode   string
		}{
			{"unknown tool group", `{"preset_id":"p1","tools":["nope"]}`, http.StatusBadRequest, "unknown_tool_group"},
			{"missing preset", `{"preset_id":"missing"}`, http.StatusNotFound, "preset_not_found"},
			{"unknown skill", `{"preset_id":"p1","skills":["ghost"]}`, http.StatusBadRequest, "unknown_skill"},
			{"chat preset with tools", `{"preset_id":"p-chat","tools":["web"]}`, http.StatusBadRequest, "mode_conflict"},
			{"tools without preset_id", `{"model":"main-key","tools":["web"]}`, http.StatusBadRequest, "invalid_spec"},
			{"valid sparse override", `{"preset_id":"p1","tools":[]}`, http.StatusAccepted, ""},
		}
		for i, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				body := fmt.Sprintf(`{"key":"real-%d","message":{"content":"hi"},"agent":%s}`, i, tc.agentJSON)
				r := s.do(t, "POST", "/trees", "o1", body)
				if r.Code != tc.wantStatus {
					t.Fatalf("POST /trees = %d %v, want %d", r.Code, r.Body, tc.wantStatus)
				}
				if tc.wantCode != "" && r.Body["error"] != tc.wantCode {
					t.Fatalf("POST /trees code = %v, want %q (body=%v)", r.Body["error"], tc.wantCode, r.Body)
				}
			})
		}
	})
}
