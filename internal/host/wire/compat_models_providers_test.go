package wire

import (
	"bytes"
	"log/slog"
	"net/http"
	"strings"
	"testing"

	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/storetest/matrix"
)

// Model row 71 at the HTTP layer: "api_key" set, "" and omitted give
// has_api_key true, false and unchanged; neither a body nor a log line
// carries the key.
func TestCompatProviderKeyTriState(t *testing.T) {
	matrix.One(t, Migrations(), func(t *testing.T, db store.DB) {
		var logs bytes.Buffer
		prev := slog.Default()
		slog.SetDefault(slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug})))
		t.Cleanup(func() { slog.SetDefault(prev) })
		g := newModelsRig(t, db, nil)
		const o, k1, k2 = "alice", "sk-first-secret-1111", "sk-second-secret-2222"
		var bodies []string
		step := func(name, method, path string, body any, code int, hasKey bool) {
			t.Helper()
			r := g.do(t, o, method, path, body).want(t, name, code)
			if r.obj["has_api_key"] != hasKey {
				t.Fatalf("%s: has_api_key in %s, want %v", name, r.raw, hasKey)
			}
			bodies = append(bodies, r.raw)
		}
		step("create with key", http.MethodPost, "/v1/providers", map[string]any{"id": "p/1", "name": "P",
			"base_url": "https://p.example/v1", "supported_formats": []string{"openai"}, "api_key": k1}, http.StatusCreated, true)
		step("omitted keeps", http.MethodPut, "/v1/providers/p%2F1", map[string]any{"name": "P2"}, http.StatusOK, true)
		step("empty clears", http.MethodPut, "/v1/providers/p%2F1", map[string]any{"api_key": ""}, http.StatusOK, false)
		step("omitted keeps none", http.MethodPut, "/v1/providers/p%2F1", map[string]any{"name": "P3"}, http.StatusOK, false)
		step("set again", http.MethodPut, "/v1/providers/p%2F1", map[string]any{"api_key": k2}, http.StatusOK, true)
		step("create without key", http.MethodPost, "/v1/providers", map[string]any{"id": "p2", "name": "Q",
			"base_url": "", "supported_formats": []string{"anthropic"}}, http.StatusCreated, false)
		list := g.do(t, o, http.MethodGet, "/v1/providers", nil).want(t, "list", http.StatusOK)
		bodies = append(bodies, list.raw)
		if p := list.find("p/1"); p == nil || p["has_api_key"] != true || p["name"] != "P3" || p["enabled"] != true ||
			p["execution_mode"] != "server" {
			t.Fatalf("listed %s", list.raw)
		}
		for _, b := range append(bodies, logs.String()) {
			if strings.Contains(b, "secret") || strings.Contains(b, k1) || strings.Contains(b, k2) {
				t.Fatalf("a key leaked: %s", b)
			}
		}
	})
}

// Old TestProviderInlineImages_CreateAndUpdate, and the provider field
// rules: enabled defaults to true, an unrelated update keeps inline_images,
// a duplicate id is 409, a link-local base URL is 400, unknown is 404.
func TestCompatProviderFields(t *testing.T) {
	t.Parallel()
	matrix.One(t, Migrations(), func(t *testing.T, db store.DB) {
		g := newModelsRig(t, db, nil)
		const o = "alice"
		base := map[string]any{"id": "gw", "name": "gw", "base_url": "https://gw.example/anthropic",
			"supported_formats": []string{"anthropic", "openai-response"}}
		r := g.do(t, o, http.MethodPost, "/v1/providers", base).want(t, "create", http.StatusCreated)
		if r.obj["inline_images"] != false || r.obj["enabled"] != true || r.obj["position"] != 0.0 ||
			strings.Join(strs(r.obj["supported_formats"]), ",") != "anthropic,openai-response" {
			t.Fatalf("create %s", r.raw)
		}
		for _, st := range []struct {
			body   map[string]any
			inline bool
		}{
			{map[string]any{"inline_images": true}, true},
			{map[string]any{"name": "renamed"}, true},
			{map[string]any{"inline_images": false}, false},
		} {
			if r := g.do(t, o, http.MethodPut, "/v1/providers/gw", st.body).want(t, "update", http.StatusOK); r.obj["inline_images"] != st.inline {
				t.Fatalf("after %v: %s", st.body, r.raw)
			}
		}
		if r := g.do(t, o, http.MethodPut, "/v1/providers/gw", map[string]any{"enabled": false}); r.obj["enabled"] != false {
			t.Fatalf("disable %s", r.raw)
		}
		created := map[string]any{"id": "gw2", "name": "gw2", "base_url": "https://gw.example", "inline_images": true,
			"enabled": false, "supported_formats": []string{"openai"}}
		if r := g.do(t, o, http.MethodPost, "/v1/providers", created).want(t, "create on", http.StatusCreated); r.obj["inline_images"] != true || r.obj["enabled"] != false {
			t.Fatalf("create on %s", r.raw)
		}
		g.do(t, o, http.MethodPost, "/v1/providers", base).want(t, "duplicate", http.StatusConflict)
		bad := map[string]any{"id": "meta", "name": "m", "base_url": "http://169.254.169.254/", "supported_formats": []string{"openai"}}
		g.do(t, o, http.MethodPost, "/v1/providers", bad).want(t, "metadata base url", http.StatusBadRequest)
		g.do(t, o, http.MethodPost, "/v1/providers", map[string]any{"id": "x"}).want(t, "no name", http.StatusBadRequest)
		g.do(t, o, http.MethodPut, "/v1/providers/nope", map[string]any{"name": "x"}).want(t, "unknown", http.StatusNotFound)
		g.do(t, o, http.MethodDelete, "/v1/providers/gw2", nil).want(t, "delete", http.StatusNoContent)
		g.do(t, o, http.MethodDelete, "/v1/providers/gw2", nil).want(t, "delete again", http.StatusNotFound)
	})
}

func strs(v any) []string {
	var out []string
	for _, e := range v.([]any) {
		out = append(out, e.(string))
	}
	return out
}
