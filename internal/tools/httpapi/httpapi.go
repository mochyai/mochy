// Package httpapi is the tools REST entry: GET /tools lists the registered
// tools; GET and PUT /tools/web-settings read and change the caller's web
// search and fetch settings, whose provider keys are write-only. host
// mounts the handler behind authentication.
package httpapi

import (
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"slices"
	"strings"

	"github.com/mochyai/mochy/internal/httpkit"
	"github.com/mochyai/mochy/internal/identity"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/tool"
	"github.com/mochyai/mochy/internal/tools/app"
	"github.com/mochyai/mochy/internal/tools/domain"
)

// maxBody bounds a request body: a few names and keys.
const maxBody = 64 << 10

// Register adds the tools routes to mux. The request ctx must carry the
// Principal identity's middleware put there. clientGroups names groups
// every run receives automatically, omitted from the switchable groups list.
func Register(mux *http.ServeMux, c *app.Catalog, w *app.Web, clientGroups ...string) {
	groups := tool.SwitchableGroups(c.Groups(), clientGroups)
	mux.HandleFunc("GET /tools", func(rw http.ResponseWriter, r *http.Request) {
		if _, ok := principal(rw, r); ok {
			writeJSON(rw, http.StatusOK, toolsJSON{Tools: c.ListTools(), Groups: groups})
		}
	})
	mux.HandleFunc("GET /tools/web-settings", func(rw http.ResponseWriter, r *http.Request) {
		p, ok := principal(rw, r)
		if !ok {
			return
		}
		v, err := w.View(r.Context(), p.Owner)
		answer(rw, r, v, err)
	})
	mux.HandleFunc("PUT /tools/web-settings", func(rw http.ResponseWriter, r *http.Request) {
		p, ok := principal(rw, r)
		if !ok {
			return
		}
		var in webIn
		if err := json.NewDecoder(http.MaxBytesReader(rw, r.Body, maxBody)).Decode(&in); err != nil {
			writeJSON(rw, http.StatusBadRequest, errorJSON{Code: "bad_request", Message: err.Error()})
			return
		}
		u := app.WebUpdate{Settings: domain.WebSettings{Method: domain.SearchMethod(in.Method), Model: in.Model,
			Provider: in.Provider, Fetch: domain.FetchMethod(in.FetchMethod), FetchProvider: in.FetchProvider},
			Keys: make(map[string]kernel.Secret, len(in.Keys))}
		for name, k := range in.Keys {
			u.Keys[name] = kernel.NewSecret(strings.TrimSpace(k))
		}
		v, err := w.Update(r.Context(), p.Owner, u)
		answer(rw, r, v, err)
	})
}

type toolsJSON struct {
	Tools  []app.ToolEntry `json:"tools"`
	Groups []string        `json:"groups"`
}

// webIn is a PUT body: the whole choice, and the keys to change, a
// provider's key set by a value and cleared by "".
type webIn struct {
	Method        string            `json:"method"`
	Model         string            `json:"model"`
	Provider      string            `json:"provider"`
	FetchMethod   string            `json:"fetch_method"`
	FetchProvider string            `json:"fetch_provider"`
	Keys          map[string]string `json:"keys"`
}

// webJSON is the settings as the page shows them: whether each provider
// has a key, never the key; the deployment's default search and fetch
// providers, "" for none; the providers to choose from for each.
type webJSON struct {
	Method          string          `json:"method"`
	Model           string          `json:"model"`
	Provider        string          `json:"provider"`
	FetchMethod     string          `json:"fetch_method"`
	FetchProvider   string          `json:"fetch_provider"`
	Keys            map[string]bool `json:"keys"`
	Deployment      string          `json:"deployment"`
	DeploymentFetch string          `json:"deployment_fetch"`
	Providers       []string        `json:"providers"`
	FetchProviders  []string        `json:"fetch_providers"`
}

func answer(w http.ResponseWriter, r *http.Request, v app.WebView, err error) {
	switch {
	case errors.Is(err, domain.ErrInvalidWebSettings):
		writeJSON(w, http.StatusBadRequest, errorJSON{Code: "invalid_web_settings", Message: err.Error()})
		return
	case err != nil:
		slog.ErrorContext(r.Context(), "tools: request failed", "method", r.Method, "path", r.URL.Path, "err", err)
		writeJSON(w, http.StatusInternalServerError, errorJSON{Code: "internal", Message: "internal error"})
		return
	}
	keys := make(map[string]bool, len(domain.KeyProviders))
	for _, p := range domain.KeyProviders {
		keys[p] = slices.Contains(v.Saved, p)
	}
	set := v.Settings
	writeJSON(w, http.StatusOK, webJSON{Method: string(set.Method), Model: set.Model, Provider: set.Provider,
		FetchMethod: string(set.Fetch), FetchProvider: set.FetchProvider, Keys: keys,
		Deployment: v.DeploymentSearch, DeploymentFetch: v.DeploymentFetch,
		Providers: domain.SearchProviders, FetchProviders: domain.FetchProviders})
}

func principal(w http.ResponseWriter, r *http.Request) (kernel.Principal, bool) {
	p, ok := identity.PrincipalFrom(r.Context())
	if !ok {
		writeJSON(w, http.StatusUnauthorized, errorJSON{Code: "unauthorized", Message: "no authenticated caller"})
	}
	return p, ok
}

type errorJSON struct {
	Code    string `json:"error"`
	Message string `json:"message"`
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	httpkit.WriteJSON(w, status, v)
}
