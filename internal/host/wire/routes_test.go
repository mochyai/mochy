package wire

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/mochyai/mochy/internal/execenv"
	"github.com/mochyai/mochy/internal/host/app"
	hostdomain "github.com/mochyai/mochy/internal/host/domain"
	"github.com/mochyai/mochy/internal/host/httpapi"
	"github.com/mochyai/mochy/internal/identity"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/push/apns"
	"github.com/mochyai/mochy/internal/push/relay"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/sqlite"
	"github.com/mochyai/mochy/internal/store/storetest/matrix"
)

const wantJSONNotFound = `{"error":"NOT_FOUND","message":"not found"}`

type noIdentity struct{}

func (noIdentity) Authenticate(context.Context, *http.Request) (identity.External, error) {
	return identity.External{}, identity.ErrRejected
}
func (noIdentity) ID() string           { return "local" }
func (noIdentity) Routes() http.Handler { return nil }

// tag marks a request with the middleware it went through without setting a
// Principal, so real context handlers return immediately without blocking.
func tag(name string) func(http.Handler) http.Handler {
	return func(h http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Middleware", name)
			h.ServeHTTP(w, r)
		})
	}
}

func testPushConfig(t *testing.T) *PushConfig {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	der, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	return &PushConfig{
		APNs: &apns.Config{
			KeyID:         "TESTKEY123",
			TeamID:        "TESTTEAM12",
			BundleID:      "ai.mochy.ios",
			PrivateKeyPEM: kernel.NewSecret(string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der}))),
		},
	}
}

func buildFullStack(t *testing.T) *stack {
	t.Helper()
	db, err := sqlite.Open(t.Context(), matrix.Storage(t, store.EngineSQLite, Migrations()), Migrations())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	cat := catalogWith(map[hostdomain.SandboxProviderID]func(hostdomain.DeploymentPlan) (execenv.Driver, error){
		hostdomain.SandboxDocker: func(hostdomain.DeploymentPlan) (execenv.Driver, error) {
			return execenv.Driver{Provisioner: sandbox{opened: new(execenv.Ref)}}, nil
		},
	})
	plan := testPlan(t, hostdomain.BinaryServer, hostdomain.FormSingle, "")
	plan.Sandbox = hostdomain.SandboxDocker
	opt := memoryOn()
	opt.Machines = &Machines{}
	opt.Push = testPushConfig(t)
	s, err := buildStack(t.Context(), db, testKeys(t), plan, cat, opt, "", nil, nil)
	if err != nil {
		t.Fatalf("buildStack: %v", err)
	}
	t.Cleanup(s.releaseBlob)
	return s
}

func wrapNativeMuxes(rest, stream *http.ServeMux) http.Handler {
	return httpapi.New(httpapi.Config{
		Ready:        func() app.Readiness { return app.Readiness{Ready: true} },
		Caps:         func() hostdomain.Capabilities { return hostdomain.Capabilities{} },
		Identity:     noIdentity{},
		Rest:         tag("rest"),
		Stream:       tag("stream"),
		NativeRest:   rest,
		NativeStream: stream,
	})
}

func isJSONNotFound(rec *httptest.ResponseRecorder) bool {
	return rec.Code == http.StatusNotFound && strings.TrimSpace(rec.Body.String()) == wantJSONNotFound
}

// TestNativeMuxRouting builds the real native REST and stream muxes from a
// full stack (proving zero ServeMux pattern conflicts across all 19 contexts)
// and verifies middleware selection for every native route.
func TestNativeMuxRouting(t *testing.T) {
	t.Parallel()
	s := buildFullStack(t)
	h := wrapNativeMuxes(s.nativeMuxes())

	for _, c := range []struct {
		method, path, mw string
	}{
		{"POST", "/api/trees", "rest"},
		{"POST", "/api/branches/b1/messages", "rest"},
		{"POST", "/api/branches/b1/send-now", "rest"},
		{"POST", "/api/branches/b1/continue", "rest"},
		{"POST", "/api/branches/b1/regenerate", "rest"},
		{"POST", "/api/branches/b1/cancel", "rest"},
		{"POST", "/api/branches/b1/switch-channel", "rest"},
		{"GET", "/api/branches/b1/leaf", "rest"},
		{"DELETE", "/api/branches/b1", "rest"},
		{"POST", "/api/trees/t1/fork", "rest"},
		{"GET", "/api/runs/active", "rest"},
		{"GET", "/api/runs/r1", "rest"},
		{"POST", "/api/runs/stop", "rest"},
		{"PATCH", "/api/inbox/i1/delivery", "rest"},
		{"GET", "/api/branches/b1/events", "stream"},
		{"GET", "/api/executions/x1", "rest"},
		{"GET", "/api/executions/x1/lineage", "rest"},
		{"POST", "/api/executions/x1/cancel", "rest"},
		{"GET", "/api/trees/t1/tasks", "rest"},
		{"POST", "/api/trees/t1/tasks/k1/cancel", "rest"},
		{"GET", "/api/trees/t1/monitors", "rest"},
		{"POST", "/api/trees/t1/monitors/m1/cancel", "rest"},
		{"GET", "/api/branches/b1/history", "rest"},
		{"GET", "/api/branches/b1/messages", "rest"},
		{"GET", "/api/branches/b1/files", "rest"},
		{"POST", "/api/branches/b1/attachments/resolve", "rest"},
		{"GET", "/api/branches/b1/attachments/content", "rest"},
		{"GET", "/api/trees/t1/map", "rest"},
		{"GET", "/api/trees/t1/messages", "rest"},
		{"PATCH", "/api/branches/b1", "rest"},
		{"POST", "/api/conversation-imports", "rest"},
		{"DELETE", "/api/inbox/i1", "rest"},
		{"GET", "/api/branches/b1/inbox", "rest"},
		{"GET", "/api/branches/b1/questions", "rest"},
		{"GET", "/api/runs/r1/questions", "rest"},
		{"POST", "/api/questions/q1/answer", "rest"},
		{"POST", "/api/questions/q1/presence", "rest"},
		{"GET", "/api/branches/b1/environment", "rest"},
		{"PUT", "/api/branches/b1/environment/focus", "rest"},
		{"POST", "/api/branches/b1/environment/mounts", "rest"},
		{"DELETE", "/api/branches/b1/environment/mounts", "rest"},
		{"DELETE", "/api/branches/b1/environment/mounts/m1", "rest"},
		{"GET", "/api/environment/default", "rest"},
		{"PUT", "/api/environment/default", "rest"},
		{"GET", "/api/environments", "rest"},
		{"GET", "/api/environments/e1", "rest"},
		{"GET", "/api/environments/e1/files", "rest"},
		{"GET", "/api/environments/e1/files/content", "rest"},
		{"POST", "/api/environments/e1/files", "rest"},
		{"GET", "/api/environments/e1/terminal", "stream"},
		{"GET", "/api/machines", "rest"},
		{"GET", "/api/machines/host", "rest"},
		{"GET", "/api/machines/install", "rest"},
		{"GET", "/api/machines/pair", "rest"},
		{"GET", "/api/machines/pair/ABCD-1234", "rest"},
		{"POST", "/api/machines/pair/confirm", "rest"},
		{"PATCH", "/api/machines/m1", "rest"},
		{"DELETE", "/api/machines/m1", "rest"},
		{"POST", "/api/files/presign-upload", "rest"},
		{"POST", "/api/files/commit", "rest"},
		{"POST", "/api/files/upload", "rest"},
		{"GET", "/api/files/download-url", "rest"},
		{"GET", "/api/cloud-space/files", "rest"},
		{"POST", "/api/cloud-space/files", "rest"},
		{"DELETE", "/api/cloud-space/files/f1", "rest"},
		{"DELETE", "/api/cloud-space/entries/f1", "rest"},
		{"POST", "/api/cloud-space/entries/f1/move", "rest"},
		{"GET", "/api/cloud-space/entries/f1/delete-impact", "rest"},
		{"GET", "/api/cloud-space/entries/f1/references", "rest"},
		{"POST", "/api/cloud-space/save-attachment", "rest"},
		{"GET", "/api/cloud-space/files/f1/download-url", "rest"},
		{"GET", "/api/cloud-space/files/f1/content", "rest"},
		{"POST", "/api/cloud-space/upload-plan", "rest"},
		{"POST", "/api/cloud-space/folders", "rest"},
		{"POST", "/api/cloud-space/folders/d1/move", "rest"},
		{"GET", "/api/cloud-space/folders/d1/delete-impact", "rest"},
		{"DELETE", "/api/cloud-space/folders/d1", "rest"},
		{"GET", "/api/host-ui", "rest"},
		{"POST", "/api/host-ui/open", "rest"},
		{"POST", "/api/host-ui/downloads", "rest"},
		{"POST", "/api/host-ui/notifications", "rest"},
		{"POST", "/api/host-ui/notifications/access", "rest"},
		{"POST", "/api/host-ui/reveal", "rest"},
		{"POST", "/api/host-ui/open-path", "rest"},
		{"GET", "/api/experience/consent", "rest"},
		{"PUT", "/api/experience/consent", "rest"},
		{"PUT", "/api/experience/turns/t1", "rest"},
		{"GET", "/api/experience/recordings", "rest"},
		{"GET", "/api/experience/recordings/r1/bundle", "rest"},
		{"PATCH", "/api/experience/recordings/r1", "rest"},
		{"GET", "/api/memory/settings", "rest"},
		{"PUT", "/api/memory/settings", "rest"},
		{"GET", "/api/memory/readiness", "rest"},
		{"GET", "/api/memory/sections", "rest"},
		{"DELETE", "/api/memory", "rest"},
		{"PUT", "/api/push/devices/d1", "rest"},
		{"DELETE", "/api/push/devices/d1", "rest"},
		{"PUT", "/api/push/branches/b1/live-activity", "rest"},
		{"GET", "/api/agents", "rest"},
		{"POST", "/api/agents", "rest"},
		{"GET", "/api/agents/a1", "rest"},
		{"PUT", "/api/agents/a1", "rest"},
		{"PATCH", "/api/agents/a1", "rest"},
		{"DELETE", "/api/agents/a1", "rest"},
		{"POST", "/api/agents/reorder", "rest"},
		{"GET", "/api/trees/t1/agent-draft", "rest"},
		{"PUT", "/api/trees/t1/agent-draft", "rest"},
		{"DELETE", "/api/trees/t1/agent-draft", "rest"},
		{"POST", "/api/trees/t1/agent-draft/promote", "rest"},
		{"POST", "/api/trees/t1/agent-draft/save-as", "rest"},
		{"GET", "/api/skills", "rest"},
		{"GET", "/api/skills/review", "rest"},
		{"GET", "/api/channels", "rest"},
		{"POST", "/api/channels", "rest"},
		{"PATCH", "/api/channels/c1", "rest"},
		{"DELETE", "/api/channels/c1", "rest"},
		{"GET", "/api/channels/official", "rest"},
		{"GET", "/api/channels/presets", "rest"},
		{"POST", "/api/channels/reorder", "rest"},
		{"POST", "/api/channels/reset", "rest"},
		{"POST", "/api/channels/probe", "rest"},
		{"GET", "/api/channels/c1/balance", "rest"},
		{"GET", "/api/channels/c1/remote-models", "rest"},
		{"POST", "/api/channels/c1/unlinked", "rest"},
		{"PUT", "/api/channels/c1/binding", "rest"},
		{"PUT", "/api/channels/c1/unlinked", "rest"},
		{"DELETE", "/api/channels/c1/unlinked", "rest"},
		{"GET", "/api/routing-policy", "rest"},
		{"PUT", "/api/routing-policy", "rest"},
		{"POST", "/api/catalog", "rest"},
		{"POST", "/api/catalog/reorder", "rest"},
		{"POST", "/api/catalog/reset", "rest"},
		{"PATCH", "/api/catalog/m1", "rest"},
		{"PUT", "/api/catalog/m1/bindings", "rest"},
		{"GET", "/api/models", "rest"},
		{"POST", "/api/models/match", "rest"},
		{"GET", "/api/models/presets", "rest"},
		{"GET", "/api/models/m1/route-preview", "rest"},
		{"GET", "/api/models/m1/capabilities", "rest"},
		{"GET", "/api/request-formats", "rest"},
		{"GET", "/api/model/settings", "rest"},
		{"PUT", "/api/model/settings", "rest"},
		{"POST", "/api/admin/keyring-check", "rest"},
		{"GET", "/api/admin/channels", "rest"},
		{"POST", "/api/admin/catalog", "rest"},
		{"GET", "/api/admin/usage/summary", "rest"},
		{"GET", "/api/usage/stats", "rest"},
		{"GET", "/api/usage/trees/t1", "rest"},
		{"GET", "/api/usage/runs/r1", "rest"},
		{"GET", "/api/usage/requests", "rest"},
		{"GET", "/api/usage/site", "rest"},
		{"GET", "/api/tools", "rest"},
		{"GET", "/api/tools/web-settings", "rest"},
		{"PUT", "/api/tools/web-settings", "rest"},
		{"GET", "/api/activity/list", "rest"},
		{"GET", "/api/activity/search", "rest"},
		{"POST", "/api/activity/branches/b1/read", "rest"},
		{"POST", "/api/activity/branches/b1/unread", "rest"},
		{"POST", "/api/activity/trees/t1/ack", "rest"},
		{"GET", "/api/activity/stream", "stream"},
		{"POST", "/api/activity/stream", "stream"},
	} {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(c.method, c.path, nil))
		if got := rec.Header().Get("Middleware"); got != c.mw {
			t.Errorf("%s %s: middleware %q (code %d body %q), want %q", c.method, c.path, got, rec.Code, rec.Body.String(), c.mw)
		}
		if isJSONNotFound(rec) || rec.Code == http.StatusMethodNotAllowed {
			t.Errorf("%s %s: unrouted (%d %q), want matched handler", c.method, c.path, rec.Code, rec.Body.String())
		}
	}

	// Wrong method on a stream route stays on rest middleware with 405.
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/branches/b1/events", nil))
	if rec.Code != http.StatusMethodNotAllowed || rec.Header().Get("Middleware") != "rest" {
		t.Fatalf("POST /api/branches/b1/events = %d mw=%q, want 405 via rest", rec.Code, rec.Header().Get("Middleware"))
	}
	// Unregistered sub-paths under context prefixes fall through to JSON 404.
	for _, p := range []string{"/api/admin/nonexistent", "/api/channels/nonexistent/unknown", "/api/usage/unknown"} {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, p, nil))
		if !isJSONNotFound(rec) || rec.Header().Get("Middleware") != "rest" {
			t.Errorf("GET %s = %d mw=%q body=%q, want JSON 404 via rest", p, rec.Code, rec.Header().Get("Middleware"), rec.Body.String())
		}
	}
}

// TestDisabledOptionalSlicesReturnJSONNotFound verifies that turning off any
// optional context slice omits only its sub-routes and sends them to
// host/httpapi's JSON 404 rather than a plain-text 404.
func TestDisabledOptionalSlicesReturnJSONNotFound(t *testing.T) {
	t.Parallel()
	s := buildFullStack(t)
	s.Memory = nil
	s.Push = nil
	s.Capture.Upload = nil
	s.Environments = nil
	s.Machine.Daemon = nil
	s.ownHost = true
	s.Files.Space = nil
	s.Imports = nil

	h := wrapNativeMuxes(s.nativeMuxes())

	for _, c := range []struct {
		method, path string
		disabled     bool
	}{
		{"GET", "/api/memory/settings", false},
		{"GET", "/api/memory/readiness", true},
		{"GET", "/api/memory/sections", true},
		{"DELETE", "/api/memory", true},
		{"PUT", "/api/push/devices/d1", true},
		{"DELETE", "/api/push/devices/d1", true},
		{"PUT", "/api/push/branches/b1/live-activity", true},
		{"GET", "/api/experience/consent", false},
		{"PUT", "/api/experience/turns/t1", true},
		{"GET", "/api/experience/recordings", true},
		{"GET", "/api/machines", false},
		{"GET", "/api/machines/host", false},
		{"GET", "/api/machines/install", true},
		{"POST", "/api/machines/pair/confirm", true},
		{"PATCH", "/api/machines/m1", true},
		{"GET", "/api/environment/default", false},
		{"GET", "/api/environments", true},
		{"GET", "/api/environments/e1", true},
		{"GET", "/api/environments/e1/terminal", true},
		{"POST", "/api/files/presign-upload", false},
		{"POST", "/api/files/commit", false},
		{"GET", "/api/branches/b1/files", false},
		{"GET", "/api/cloud-space/files", true},
		{"POST", "/api/cloud-space/upload-plan", true},
		{"POST", "/api/cloud-space/entries/f1/move", true},
		{"GET", "/api/cloud-space/entries/f1/delete-impact", true},
		{"GET", "/api/cloud-space/entries/f1/references", true},
		{"POST", "/api/cloud-space/save-attachment", true},
		{"GET", "/api/branches/b1/history", false},
		{"POST", "/api/conversation-imports", true},
	} {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(c.method, c.path, nil))
		if c.disabled {
			if !isJSONNotFound(rec) || rec.Header().Get("Content-Type") != "application/json" || rec.Header().Get("Middleware") != "rest" {
				t.Errorf("disabled %s %s = %d ct=%q mw=%q body=%q, want JSON 404 via rest",
					c.method, c.path, rec.Code, rec.Header().Get("Content-Type"), rec.Header().Get("Middleware"), rec.Body.String())
			}
			continue
		}
		if isJSONNotFound(rec) || rec.Code == http.StatusMethodNotAllowed || rec.Header().Get("Middleware") != "rest" {
			t.Errorf("active %s %s = %d mw=%q body=%q, want matched handler via rest",
				c.method, c.path, rec.Code, rec.Header().Get("Middleware"), rec.Body.String())
		}
	}
}

func TestPushRelayRouteAndModes(t *testing.T) {
	matrix.One(t, Migrations(), func(t *testing.T, db store.DB) {
		plan := testPlan(t, hostdomain.BinaryServer, hostdomain.FormSingle, "")

		// 1. Direct APNs without ServeRelay: push enabled, /api/push/relay disabled (hits session auth).
		apnsOnly := testPushConfig(t)
		rt, err := New(catalog(nil), nil, &keyStore{}, Options{Push: apnsOnly}).Assemble(t.Context(), plan, db, booting)
		if err != nil {
			t.Fatalf("Assemble(apns only): %v", err)
		}
		rec := httptest.NewRecorder()
		rt.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodPost, relay.Path, strings.NewReader(`{}`)))
		if rec.Code != http.StatusUnauthorized || !strings.Contains(rec.Body.String(), "invalid or expired token") {
			t.Fatalf("disabled %s = %d %s, want session 401 behind Rest", relay.Path, rec.Code, rec.Body.String())
		}

		// 2. Direct APNs + ServeRelay: /api/push/relay mounted publicly with its own bearer check.
		apnsServe := testPushConfig(t)
		apnsServe.ServeRelay = &relay.ServerConfig{BearerToken: kernel.NewSecret("relay-tok")}
		rtServe, err := New(catalog(nil), nil, &keyStore{}, Options{Push: apnsServe}).Assemble(t.Context(), plan, db, booting)
		if err != nil {
			t.Fatalf("Assemble(apns+serve): %v", err)
		}
		rec = httptest.NewRecorder()
		rtServe.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodPost, relay.Path, strings.NewReader(`{}`)))
		if rec.Code != http.StatusUnauthorized || strings.TrimSpace(rec.Body.String()) != `{"error":"unauthorized"}` {
			t.Fatalf("mounted %s without bearer = %d %s, want relay 401", relay.Path, rec.Code, rec.Body.String())
		}
		req := httptest.NewRequest(http.MethodPost, relay.Path, strings.NewReader(`{}`))
		req.Header.Set("Authorization", "Bearer relay-tok")
		rec = httptest.NewRecorder()
		rtServe.Handler().ServeHTTP(rec, req)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("mounted %s with bearer and empty body = %d %s, want 400", relay.Path, rec.Code, rec.Body.String())
		}

		// 3. Relay client mode: capabilities reports push=true and /api/push/relay is not mounted.
		relayOpt := Options{Push: &PushConfig{Relay: &relay.ClientConfig{EndpointURL: "https://relay.example.com"}}}
		rtRelay, err := New(catalog(nil), nil, &keyStore{}, relayOpt).Assemble(t.Context(), plan, db, booting)
		if err != nil {
			t.Fatalf("Assemble(relay client): %v", err)
		}
		capRec := httptest.NewRecorder()
		rtRelay.Handler().ServeHTTP(capRec, httptest.NewRequest(http.MethodGet, "/api/capabilities", nil))
		if !strings.Contains(capRec.Body.String(), `"push":true`) {
			t.Fatalf("relay client capabilities = %s, want push:true", capRec.Body.String())
		}
		rec = httptest.NewRecorder()
		rtRelay.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodPost, relay.Path, strings.NewReader(`{}`)))
		if rec.Code != http.StatusUnauthorized || !strings.Contains(rec.Body.String(), "invalid or expired token") {
			t.Fatalf("relay client %s = %d %s, want session 401 (relay route disabled)", relay.Path, rec.Code, rec.Body.String())
		}

		// 4. Invalid combinations rejected with ErrInvalidConfig.
		both := testPushConfig(t)
		both.Relay = &relay.ClientConfig{EndpointURL: "https://relay.example.com"}
		if _, err := New(catalog(nil), nil, &keyStore{}, Options{Push: both}).Assemble(t.Context(), plan, db, booting); !errors.Is(err, hostdomain.ErrInvalidConfig) {
			t.Fatalf("APNs+Relay err = %v, want ErrInvalidConfig", err)
		}
		serveNoAPNs := &PushConfig{ServeRelay: &relay.ServerConfig{}}
		if _, err := New(catalog(nil), nil, &keyStore{}, Options{Push: serveNoAPNs}).Assemble(t.Context(), plan, db, booting); !errors.Is(err, hostdomain.ErrInvalidConfig) {
			t.Fatalf("ServeRelay without APNs err = %v, want ErrInvalidConfig", err)
		}
	})
}
