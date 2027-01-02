package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/mochyai/mochy/internal/host/app"
	"github.com/mochyai/mochy/internal/host/domain"
	"github.com/mochyai/mochy/internal/identity"
	"github.com/mochyai/mochy/internal/store"
)

type provider struct{ routes http.Handler }

func (provider) Authenticate(context.Context, *http.Request) (identity.External, error) {
	return identity.External{}, nil
}
func (provider) ID() string             { return "local" }
func (p provider) Routes() http.Handler { return p.routes }

func tag(name string) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Add("X-MW", name)
			next.ServeHTTP(w, r)
		})
	}
}

func text(s string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(s)) })
}

func newHandler(ready bool, routes http.Handler) http.Handler {
	rest := http.NewServeMux()
	rest.Handle("GET /x/", text("x"))
	stream := http.NewServeMux()
	stream.Handle("GET /branches/{id}/events", text("sse"))
	return New(Config{
		Ready: func() app.Readiness { return app.Readiness{Ready: ready, State: "serving"} },
		Caps: func() domain.Capabilities {
			return domain.Capabilities{Form: domain.FormDesktop, Identity: "local",
				Sandboxes: []domain.SandboxProviderID{"vm"}, CloudSpace: false}
		},
		Identity:     provider{routes: routes},
		Rest:         tag("rest"),
		Stream:       tag("stream"),
		NativeRest:   rest,
		NativeStream: stream,
	})
}

func TestRoutes(t *testing.T) {
	cases := []struct {
		name, method, path string
		ready              bool
		routes             http.Handler
		code               int
		body, mw           string
	}{
		{"livez always", "GET", "/livez", false, nil, 200, "", ""},
		{"readyz serving", "GET", "/readyz", true, nil, 200, "", ""},
		{"readyz not ready", "GET", "/readyz", false, nil, 503, "", ""},
		{"api health without compat", "GET", "/api/health", true, nil, 200, "", ""},
		{"api capabilities public", "GET", "/api/capabilities", true, nil, 200, "", ""},
		{"rest mount", "GET", "/api/x/1", true, nil, 200, "x", "rest"},
		{"stream mount", "GET", "/api/branches/b1/events", true, nil, 200, "sse", "stream"},
		{"stream method mismatch uses rest", "POST", "/api/branches/b1/events", true, nil, 405, "", "rest"},
		{"bare native path not found", "GET", "/x/1", true, nil, 404, "", ""},
		{"no ticket route", "POST", "/auth/ticket", true, nil, 404, "", ""},
		{"auth routes not bare", "GET", "/auth/login", true, text("auth"), 404, "", ""},
		{"no auth routes", "GET", "/auth/login", true, nil, 404, "", ""},
		{"no blob handler", "GET", "/blob/k", true, nil, 404, "", ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			rec := httptest.NewRecorder()
			newHandler(c.ready, c.routes).ServeHTTP(rec, httptest.NewRequest(c.method, c.path, nil))
			if rec.Code != c.code {
				t.Fatalf("code %d, want %d", rec.Code, c.code)
			}
			if c.body != "" && rec.Body.String() != c.body {
				t.Fatalf("body %q, want %q", rec.Body.String(), c.body)
			}
			if got := rec.Header().Get("X-MW"); got != c.mw {
				t.Fatalf("middleware %q, want %q", got, c.mw)
			}
		})
	}
}

func TestCapabilitiesDocument(t *testing.T) {
	for _, path := range []string{"/capabilities", "/api/capabilities"} {
		t.Run(path, func(t *testing.T) {
			rec := httptest.NewRecorder()
			newHandler(true, nil).ServeHTTP(rec, httptest.NewRequest("GET", path, nil))
			var got map[string]any
			if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
				t.Fatal(err)
			}
			if got["form"] != "desktop" || got["identity"] != "local" || rec.Header().Get("X-MW") != "" {
				t.Fatalf("capabilities %v (mw %q)", got, rec.Header().Get("X-MW"))
			}
			if _, present := got["extensions"]; present {
				t.Fatalf("unexpected extensions: %v", got)
			}
			if _, present := got["blob_public_origin"]; present {
				t.Fatalf("unexpected blob_public_origin: %v", got)
			}
			if sb, _ := got["sandboxes"].([]any); len(sb) != 1 || sb[0] != "vm" {
				t.Fatalf("sandboxes %v", got["sandboxes"])
			}
			if cs, ok := got["cloud_space"].(bool); !ok || cs {
				t.Fatalf("cloud_space = %v (present=%v), want false", got["cloud_space"], ok)
			}
		})
	}
}

// /capabilities answers HEAD as it answers GET, as /api/capabilities does,
// and refuses other methods with 405 naming the ones it allows.
func TestCapabilitiesMethods(t *testing.T) {
	for _, path := range []string{"/capabilities", "/api/capabilities"} {
		rec := httptest.NewRecorder()
		newHandler(true, nil).ServeHTTP(rec, httptest.NewRequest(http.MethodHead, path, nil))
		if rec.Code != http.StatusOK || rec.Header().Get("Content-Type") != "application/json" {
			t.Fatalf("HEAD %s = %d %q, want 200 application/json", path, rec.Code, rec.Header().Get("Content-Type"))
		}
	}
	for _, m := range []string{http.MethodPost, http.MethodPut, http.MethodDelete} {
		rec := httptest.NewRecorder()
		newHandler(true, nil).ServeHTTP(rec, httptest.NewRequest(m, "/capabilities", nil))
		if rec.Code != http.StatusMethodNotAllowed || rec.Header().Get("Allow") != "GET, HEAD" {
			t.Fatalf("%s /capabilities = %d Allow %q, want 405 and GET, HEAD", m, rec.Code, rec.Header().Get("Allow"))
		}
	}
}

// /readyz reports the store's liveness beside the state, so a 503 in
// state serving reads as a store that stopped renewing.
func TestReadyzReportsStore(t *testing.T) {
	h := New(Config{
		Ready:    func() app.Readiness { return app.Readiness{State: "serving"} },
		Caps:     func() domain.Capabilities { return domain.Capabilities{} },
		Identity: provider{}, Rest: tag("rest"), Stream: tag("stream"),
	})
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("GET", "/readyz", nil))
	var got map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if rec.Code != 503 || got["state"] != "serving" || got["store_alive"] != false {
		t.Fatalf("readyz %d %v", rec.Code, got)
	}
}

// /readyz carries schema_ahead, a list empty when the database is level
// with the binary, and stays 200 when it is ahead.
func TestReadyzReportsSchemaAhead(t *testing.T) {
	for _, c := range []struct {
		ahead []store.SchemaAhead
		want  string
	}{
		{[]store.SchemaAhead{}, `[]`},
		{[]store.SchemaAhead{{Component: "run", Applied: 9, Known: 8}}, `[{"component":"run","applied":9,"known":8}]`},
	} {
		h := New(Config{
			Ready: func() app.Readiness {
				return app.Readiness{Ready: true, State: "serving", StoreAlive: true, SchemaAhead: c.ahead}
			},
			Caps:     func() domain.Capabilities { return domain.Capabilities{} },
			Identity: provider{}, Rest: tag("rest"), Stream: tag("stream"),
		})
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest("GET", "/readyz", nil))
		var got map[string]json.RawMessage
		if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
			t.Fatal(err)
		}
		if rec.Code != 200 || string(got["schema_ahead"]) != c.want {
			t.Errorf("readyz %d schema_ahead %s, want 200 %s", rec.Code, got["schema_ahead"], c.want)
		}
	}
}

func TestCapabilitiesIncludesSandboxAndPreviewFields(t *testing.T) {
	h := New(Config{
		Ready: func() app.Readiness { return app.Readiness{Ready: true, State: "serving"} },
		Caps: func() domain.Capabilities {
			return domain.Capabilities{
				Form:               domain.FormCloud,
				Identity:           "oidc",
				Sandboxes:          []domain.SandboxProviderID{domain.SandboxE2B},
				SandboxTiers:       []string{"standard"},
				SandboxProfiles:    []string{"default", "heavy"},
				PreviewMode:        domain.PreviewModeIsolatedProxy,
				IsolationAvailable: true,
				StrongIsolation:    true,
			}
		},
		Identity: provider{}, Rest: tag("rest"), Stream: tag("stream"),
	})
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/capabilities", nil))
	var got map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got["preview_mode"] != "isolated_proxy" || got["isolation_available"] != true || got["strong_isolation"] != true {
		t.Fatalf("capabilities = %v", got)
	}
	if tiers, _ := got["sandbox_tiers"].([]any); len(tiers) != 1 || tiers[0] != "standard" {
		t.Fatalf("sandbox_tiers = %v", got["sandbox_tiers"])
	}
	if profs, _ := got["sandbox_profiles"].([]any); len(profs) != 2 || profs[0] != "default" || profs[1] != "heavy" {
		t.Fatalf("sandbox_profiles = %v", got["sandbox_profiles"])
	}
}

func TestPreviewHostDispatchedBeforeCorsAndAPI(t *testing.T) {
	previewCalled := false
	h := New(Config{
		Ready:    func() app.Readiness { return app.Readiness{Ready: true, State: "serving"} },
		Caps:     func() domain.Capabilities { return domain.Capabilities{} },
		Identity: provider{},
		Rest:     tag("rest"),
		Stream:   tag("stream"),
		Preview: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			previewCalled = true
			w.WriteHeader(http.StatusTeapot)
			_, _ = w.Write([]byte("preview:" + r.URL.Path))
		}),
		PreviewHost: func(host string) bool {
			return host == "pv1.localhost:8080" || host == "unknown.preview.example"
		},
	})

	// Preview host must bypass CORS, /api/capabilities, and SPA frontend completely.
	req := httptest.NewRequest(http.MethodGet, "http://pv1.localhost:8080/api/capabilities", nil)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if !previewCalled || rec.Code != http.StatusTeapot || rec.Body.String() != "preview:/api/capabilities" {
		t.Fatalf("preview dispatch = called:%v code:%d body:%q", previewCalled, rec.Code, rec.Body.String())
	}
	if got := rec.Header().Get("Access-Control-Allow-Origin"); got != "" {
		t.Fatalf("preview response leaked main-app CORS header: %q", got)
	}

	// Main host still serves /api/capabilities normally.
	previewCalled = false
	mainReq := httptest.NewRequest(http.MethodGet, "http://localhost:8080/api/capabilities", nil)
	mainRec := httptest.NewRecorder()
	h.ServeHTTP(mainRec, mainReq)
	if previewCalled || mainRec.Code != http.StatusOK {
		t.Fatalf("main host = previewCalled:%v code:%d", previewCalled, mainRec.Code)
	}
}

func TestCapabilitiesBlobPublicOrigin(t *testing.T) {
	cases := []struct {
		name       string
		cfg        domain.RawConfig
		optOrigin  string
		wantPublic bool
		wantOrigin string
	}{
		{
			name:       "localfs omits origin",
			cfg:        domain.RawConfig{BlobDir: "/b"},
			optOrigin:  "https://ignored.example.com",
			wantPublic: false,
			wantOrigin: "",
		},
		{
			name:       "s3 without presign omits origin",
			cfg:        domain.RawConfig{BlobURL: "s3://bkt"},
			optOrigin:  "https://ignored.example.com",
			wantPublic: false,
			wantOrigin: "",
		},
		{
			name:       "s3 presign endpoint exposes origin",
			cfg:        domain.RawConfig{BlobURL: "s3://bkt", PresignEndpoint: "https://s3.example.com"},
			optOrigin:  "https://bkt.s3.example.com",
			wantPublic: true,
			wantOrigin: "https://bkt.s3.example.com",
		},
		{
			name:       "s3 presign public origin exposes origin",
			cfg:        domain.RawConfig{BlobURL: "s3://bkt", PresignPublicOrigin: "https://files.example.com"},
			optOrigin:  "https://files.example.com",
			wantPublic: true,
			wantOrigin: "https://files.example.com",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tc.cfg.Form = domain.FormSingle
			tc.cfg.DSN = "sqlite:/s/db"
			tc.cfg.Listen = "127.0.0.1:0"
			tc.cfg.Timings = domain.DefaultTimings()
			plan, err := domain.Plan(domain.BinaryServer, tc.cfg)
			if err != nil {
				t.Fatal(err)
			}
			h := New(Config{
				Ready: func() app.Readiness { return app.Readiness{Ready: true, State: "serving"} },
				Caps: func() domain.Capabilities {
					return domain.DeriveCapabilities(plan, domain.Optional{BlobPublicOrigin: tc.optOrigin})
				},
				Identity: provider{},
				Rest:     tag("rest"),
				Stream:   tag("stream"),
			})
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/capabilities", nil))
			if rec.Code != http.StatusOK {
				t.Fatalf("status = %d, want 200", rec.Code)
			}
			var got map[string]any
			if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
				t.Fatal(err)
			}
			if got["blob_public_url"] != tc.wantPublic {
				t.Fatalf("blob_public_url = %v, want %v", got["blob_public_url"], tc.wantPublic)
			}
			rawOrigin, present := got["blob_public_origin"]
			if tc.wantOrigin == "" {
				if present {
					t.Fatalf("blob_public_origin = %v, want omitted", rawOrigin)
				}
				return
			}
			if rawOrigin != tc.wantOrigin {
				t.Fatalf("blob_public_origin = %v (present=%v), want %q", rawOrigin, present, tc.wantOrigin)
			}
		})
	}
}
