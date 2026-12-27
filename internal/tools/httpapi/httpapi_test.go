package httpapi_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"

	"github.com/mochyai/mochy/internal/identity"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/llm"
	"github.com/mochyai/mochy/internal/tool"
	"github.com/mochyai/mochy/internal/toolrt"
	"github.com/mochyai/mochy/internal/tools/app"
	"github.com/mochyai/mochy/internal/tools/httpapi"
)

func catalog(t *testing.T) *app.Catalog {
	t.Helper()
	c, err := app.RegisterTools(context.Background(), app.Deps{}, app.GeneralTools(app.GeneralDeps{}))
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func handler(c *app.Catalog, w *app.Web, clientGroups ...string) http.Handler {
	mux := http.NewServeMux()
	httpapi.Register(mux, c, w, clientGroups...)
	return mux
}

func get(t *testing.T, h http.Handler, method string, authed bool) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, "/tools", nil)
	if authed {
		req = req.WithContext(identity.WithPrincipal(req.Context(), kernel.Principal{Owner: "o1", Subject: "u1"}))
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func TestListTools(t *testing.T) {
	c := catalog(t)
	rec := get(t, handler(c, newWeb(t, &memRepo{})), http.MethodGet, true)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body %s", rec.Code, rec.Body)
	}
	if ct := rec.Header().Get("Content-Type"); ct != "application/json" {
		t.Errorf("Content-Type = %q", ct)
	}
	var body struct {
		Tools []struct {
			Name  string `json:"name"`
			Desc  string `json:"desc"`
			Group string `json:"group"`
			Needs struct {
				World bool `json:"world"`
			} `json:"needs"`
		} `json:"tools"`
		Groups []string `json:"groups"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode: %v", err)
	}
	want := c.ListTools()
	if len(body.Tools) != len(want) || len(want) == 0 {
		t.Fatalf("got %d tools, want %d (non-zero)", len(body.Tools), len(want))
	}
	var names []string
	for i, e := range body.Tools {
		w := want[i]
		if e.Name != w.Name || e.Desc != w.Desc || e.Group != w.Group || e.Needs.World != w.Needs.World {
			t.Errorf("tool %d = %+v, want %+v", i, e, w)
		}
		names = append(names, e.Name)
	}
	if !slices.IsSorted(names) {
		t.Errorf("tools not in name order: %v", names)
	}
	if !slices.Contains(body.Groups, "runner") {
		t.Errorf("groups = %v, want runner for general tools", body.Groups)
	}
}

func TestListToolsEmptyCatalog(t *testing.T) {
	c, err := app.RegisterTools(context.Background(), app.Deps{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	rec := get(t, handler(c, newWeb(t, &memRepo{})), http.MethodGet, true)
	if rec.Code != http.StatusOK || rec.Body.String() != "{\"tools\":[],\"groups\":[]}\n" {
		t.Fatalf("got %d %q, want 200 with empty tools and groups", rec.Code, rec.Body)
	}
}

type stubTool struct {
	name, group string
}

func (s stubTool) Info(context.Context) (*llm.ToolInfo, error) {
	return &llm.ToolInfo{Name: s.name, Desc: s.name}, nil
}

func (s stubTool) Traits() tool.Traits {
	return tool.Traits{Idempotent: tool.Yes, Yieldable: tool.No, ConcurrentSafe: tool.Yes, Group: s.group}
}

func (stubTool) InvokableRun(context.Context, string, ...llm.ToolOption) (string, error) {
	return "", nil
}

func TestListToolsGroups(t *testing.T) {
	tools := []toolrt.Tool{
		stubTool{name: "Read", group: "fs"},
		stubTool{name: "Exec", group: "shell"},
		stubTool{name: "Todo", group: "todo"},
		stubTool{name: "Delegate", group: "delegation"},
		stubTool{name: "ReadSession", group: "sessions"},
		stubTool{name: "WebSearch", group: "web"},
		stubTool{name: "GetObject", group: "s3"},
		stubTool{name: "GenerateImage", group: "image"},
		stubTool{name: "ActivateSkill", group: "skills"},
		stubTool{name: "AskUser", group: "interaction"},
	}
	c, err := app.RegisterTools(context.Background(), app.Deps{}, tools)
	if err != nil {
		t.Fatal(err)
	}
	rec := get(t, handler(c, newWeb(t, &memRepo{}), "interaction"), http.MethodGet, true)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", rec.Code, rec.Body)
	}
	var body struct {
		Groups []string `json:"groups"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode: %v", err)
	}
	want := []string{"agent", "image", "runner", "s3", "web"}
	if !slices.Equal(body.Groups, want) {
		t.Fatalf("groups = %v, want %v", body.Groups, want)
	}
}

func TestListToolsRejects(t *testing.T) {
	h := handler(catalog(t), newWeb(t, &memRepo{}))
	tests := []struct {
		name   string
		method string
		authed bool
		want   int
	}{
		{"no principal", http.MethodGet, false, http.StatusUnauthorized},
		{"wrong method", http.MethodPost, true, http.StatusMethodNotAllowed},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if rec := get(t, h, tt.method, tt.authed); rec.Code != tt.want {
				t.Fatalf("status = %d, want %d", rec.Code, tt.want)
			}
		})
	}
}
