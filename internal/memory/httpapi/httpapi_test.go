package httpapi_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/identity"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/kernel/logicalclock"
	memoryapp "github.com/mochyai/mochy/internal/memory/app"
	memorydata "github.com/mochyai/mochy/internal/memory/data"
	memorydomain "github.com/mochyai/mochy/internal/memory/domain"
	"github.com/mochyai/mochy/internal/memory/httpapi"
	memoryworker "github.com/mochyai/mochy/internal/memory/worker"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/sqlite"
	workapp "github.com/mochyai/mochy/internal/work/app"
	workdata "github.com/mochyai/mochy/internal/work/data"
	workdomain "github.com/mochyai/mochy/internal/work/domain"
)

const validSummary = "v1\n\n## User Profile\nA user.\n## User preferences\nConcise.\n## General Tips\nCheck sources.\n## What's in Memory\nSome history.\n"

type fakeCloud struct {
	mu      sync.Mutex
	files   map[kernel.OwnerID]map[string][]byte
	readErr error
	listErr error
}

func newFakeCloud() *fakeCloud {
	return &fakeCloud{files: map[kernel.OwnerID]map[string][]byte{}}
}

func (c *fakeCloud) put(o kernel.OwnerID, p string, data []byte) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.files[o] == nil {
		c.files[o] = map[string][]byte{}
	}
	c.files[o][p] = append([]byte(nil), data...)
}

func (c *fakeCloud) List(_ context.Context, o kernel.OwnerID) (map[string]memorydomain.ListedFile, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.listErr != nil {
		return nil, c.listErr
	}
	out := map[string]memorydomain.ListedFile{}
	for p := range c.files[o] {
		out[p] = memorydomain.ListedFile{Token: "tok"}
	}
	return out, nil
}

func (c *fakeCloud) Read(_ context.Context, o kernel.OwnerID, p string) ([]byte, string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.readErr != nil {
		return nil, "", c.readErr
	}
	b, ok := c.files[o][p]
	if !ok {
		return nil, "", fs.ErrNotExist
	}
	return append([]byte(nil), b...), "tok", nil
}

func (c *fakeCloud) LocalRoot() string { return "" }

func (c *fakeCloud) PrepareWrite(context.Context, kernel.OwnerID, string, []byte, string) (memoryapp.CloudWrite, string, error) {
	return func(context.Context, store.Tx) error { return nil }, "tok", nil
}

func (c *fakeCloud) WriteIf(ctx context.Context, o kernel.OwnerID, p string, data []byte, expected string, preCheck func(context.Context) error) error {
	if preCheck != nil {
		if err := preCheck(ctx); err != nil {
			return err
		}
	}
	return c.Write(ctx, o, p, data, expected)
}

func (c *fakeCloud) Write(_ context.Context, o kernel.OwnerID, p string, data []byte, _ string) error {
	c.put(o, p, data)
	return nil
}

func (c *fakeCloud) Delete(_ context.Context, o kernel.OwnerID, p string, _ string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	delete(c.files[o], p)
	return nil
}

func (c *fakeCloud) DeleteIf(ctx context.Context, o kernel.OwnerID, p string, expected string, preCheck func(context.Context) error) error {
	if preCheck != nil {
		if err := preCheck(ctx); err != nil {
			return err
		}
	}
	return c.Delete(ctx, o, p, expected)
}

func (c *fakeCloud) DeleteIn(ctx context.Context, _ store.Tx, o kernel.OwnerID, p string, expected string) error {
	return c.Delete(ctx, o, p, expected)
}

type env struct {
	db       store.DB
	settings *memoryapp.SettingsService
	svc      *memoryapp.Service
	queue    *workapp.Queue
	cloud    *fakeCloud
	clock    *logicalclock.Clock
}

func newEnv(t *testing.T, withService bool) (*env, http.Handler) {
	t.Helper()
	db, err := sqlite.Open(t.Context(), "sqlite:"+t.TempDir(), []store.Migrations{memorydata.Migrations(), workdata.Migrations()})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })

	clk := logicalclock.New(time.Date(2026, 11, 1, 12, 0, 0, 0, time.UTC))
	bind := memorydata.Binder(db)
	e := &env{
		db:       db,
		settings: memoryapp.NewSettingsService(db, bind),
		cloud:    newFakeCloud(),
		clock:    clk,
	}
	s := httpapi.Services{
		Settings: e.settings,
		Log:      slog.New(slog.NewTextHandler(io.Discard, nil)),
	}
	if withService {
		reg := workapp.NewRegistry()
		terminal := map[workdomain.KindName]workapp.TerminalHook{}
		workStore := workdata.New(db, workdata.Options{Kinds: reg.Spec, Terminal: terminal})
		e.queue = workapp.NewQueue(workStore, clk)
		cfg := memorydomain.DefaultConfig()
		cfg.Enabled = true
		e.svc = memoryapp.New(cfg, memoryapp.Deps{
			DB:       db,
			Bind:     bind,
			BindRead: memorydata.ReadBinder(db),
			Work:     e.queue,
			Cloud:    e.cloud,
			Clock:    clk,
		})
		for _, k := range memoryworker.Kinds(e.svc) {
			if err := reg.Register(k); err != nil {
				t.Fatal(err)
			}
		}
		for k, hook := range memoryworker.Terminal(e.svc) {
			terminal[k] = hook
		}
		s.Service = e.svc
	}
	mux := http.NewServeMux()
	httpapi.Register(mux, s)
	return e, mux
}

func do(h http.Handler, method, path, body, owner string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	if owner != "" {
		req = req.WithContext(identity.WithPrincipal(req.Context(), kernel.Principal{Owner: kernel.OwnerID(owner), Subject: owner + "-sub"}))
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func TestSettingsRoutesAndStrictJSON(t *testing.T) {
	_, h := newEnv(t, false)

	// Unauthenticated callers get 401.
	if w := do(h, http.MethodGet, "/memory/settings", "", ""); w.Code != http.StatusUnauthorized {
		t.Fatalf("GET signed out = %d; want 401", w.Code)
	}
	if w := do(h, http.MethodPut, "/memory/settings", `{"enabled":true}`, ""); w.Code != http.StatusUnauthorized {
		t.Fatalf("PUT signed out = %d; want 401", w.Code)
	}

	// Default is false; PUT toggles true and back to false.
	var got struct {
		Enabled bool `json:"enabled"`
	}
	w := do(h, http.MethodGet, "/memory/settings", "", "alice")
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &got) != nil || got.Enabled {
		t.Fatalf("initial GET = %d %s", w.Code, w.Body)
	}
	w = do(h, http.MethodPut, "/memory/settings", `{"enabled":true}`, "alice")
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &got) != nil || !got.Enabled {
		t.Fatalf("PUT true = %d %s", w.Code, w.Body)
	}
	w = do(h, http.MethodGet, "/memory/settings", "", "alice")
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &got) != nil || !got.Enabled {
		t.Fatalf("GET after true = %d %s", w.Code, w.Body)
	}

	// Owners are isolated.
	w = do(h, http.MethodGet, "/memory/settings", "", "bob")
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &got) != nil || got.Enabled {
		t.Fatalf("bob GET = %d %s; want false", w.Code, w.Body)
	}

	// Strict JSON and 4 KiB cap checks do not alter stored state.
	for _, bad := range []string{
		`{}`,
		`{"enabled":"yes"}`,
		`{"enabled":false,"extra":1}`,
		`{"enabled":false}{"enabled":true}`,
		`{`,
		strings.Repeat(" ", 4097-len(`{"enabled":false}`)) + `{"enabled":false}`,
	} {
		if w := do(h, http.MethodPut, "/memory/settings", bad, "alice"); w.Code != http.StatusBadRequest {
			t.Fatalf("bad body %q: got %d; want 400", bad[:min(len(bad), 40)], w.Code)
		}
	}
	w = do(h, http.MethodGet, "/memory/settings", "", "alice")
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &got) != nil || !got.Enabled {
		t.Fatalf("state after bad PUTs = %d %s; want still true", w.Code, w.Body)
	}

	// Exact 4 KiB body succeeds.
	exact := strings.Repeat(" ", 4096-len(`{"enabled":false}`)) + `{"enabled":false}`
	w = do(h, http.MethodPut, "/memory/settings", exact, "alice")
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &got) != nil || got.Enabled {
		t.Fatalf("exact 4KiB PUT = %d %s", w.Code, w.Body)
	}

	// Store failure maps to 500 on both GET and PUT.
	e2, h2 := newEnv(t, false)
	if err := e2.db.Close(); err != nil {
		t.Fatal(err)
	}
	if w := do(h2, http.MethodGet, "/memory/settings", "", "alice"); w.Code != http.StatusInternalServerError {
		t.Fatalf("GET on closed db = %d; want 500", w.Code)
	}
	if w := do(h2, http.MethodPut, "/memory/settings", `{"enabled":true}`, "alice"); w.Code != http.StatusInternalServerError {
		t.Fatalf("PUT on closed db = %d; want 500", w.Code)
	}
}

type settingsBody struct {
	Enabled bool   `json:"enabled"`
	Model   string `json:"model"`
}

func settingsOK(t *testing.T, w *httptest.ResponseRecorder, what string, want settingsBody) {
	t.Helper()
	var got map[string]any
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &got) != nil {
		t.Fatalf("%s = %d %s; want 200", what, w.Code, w.Body)
	}
	if len(got) != 3 || got["enabled"] != want.Enabled || got["model"] != want.Model || got["default_model"] != "" {
		t.Fatalf("%s body = %s; want %+v", what, w.Body, want)
	}
}

func TestSettingsCarryMemoryModel(t *testing.T) {
	_, h := newEnv(t, false)

	settingsOK(t, do(h, http.MethodGet, "/memory/settings", "", "alice"), "initial GET", settingsBody{})

	// Model alone keeps the switch; the name is trimmed.
	settingsOK(t, do(h, http.MethodPut, "/memory/settings", `{"model":" mem-a "}`, "alice"), "PUT model", settingsBody{Model: "mem-a"})
	settingsOK(t, do(h, http.MethodGet, "/memory/settings", "", "alice"), "GET after model", settingsBody{Model: "mem-a"})

	// Enabled alone keeps the model.
	settingsOK(t, do(h, http.MethodPut, "/memory/settings", `{"enabled":true}`, "alice"), "PUT enabled", settingsBody{Enabled: true, Model: "mem-a"})

	// Both fields apply together.
	settingsOK(t, do(h, http.MethodPut, "/memory/settings", `{"enabled":false,"model":"mem-b"}`, "alice"), "PUT both", settingsBody{Model: "mem-b"})
	settingsOK(t, do(h, http.MethodGet, "/memory/settings", "", "alice"), "GET after both", settingsBody{Model: "mem-b"})

	// Owners are isolated.
	settingsOK(t, do(h, http.MethodGet, "/memory/settings", "", "bob"), "bob GET", settingsBody{})

	// An empty string clears the model.
	settingsOK(t, do(h, http.MethodPut, "/memory/settings", `{"model":""}`, "alice"), "PUT clear", settingsBody{})
	settingsOK(t, do(h, http.MethodGet, "/memory/settings", "", "alice"), "GET after clear", settingsBody{})

	// A body naming neither field, or a non-string model, is rejected and stores nothing.
	for _, bad := range []string{``, `{}`, `{"model":null}`, `{"model":1}`, `{"model":"x","other":1}`} {
		if w := do(h, http.MethodPut, "/memory/settings", bad, "alice"); w.Code != http.StatusBadRequest {
			t.Fatalf("bad body %q: got %d; want 400", bad, w.Code)
		}
	}
	settingsOK(t, do(h, http.MethodGet, "/memory/settings", "", "alice"), "GET after bad PUTs", settingsBody{})
}

// When Service is nil, settings routes stay available while readiness and reset are 404.
func TestServiceNilMountsSettingsOnly(t *testing.T) {
	_, h := newEnv(t, false)
	if w := do(h, http.MethodGet, "/memory/settings", "", "alice"); w.Code != http.StatusOK {
		t.Fatalf("settings GET = %d; want 200", w.Code)
	}
	if w := do(h, http.MethodGet, "/memory/readiness", "", "alice"); w.Code != http.StatusNotFound {
		t.Fatalf("readiness with nil Service = %d; want 404", w.Code)
	}
	if w := do(h, http.MethodDelete, "/memory", "", "alice"); w.Code != http.StatusNotFound {
		t.Fatalf("delete with nil Service = %d; want 404", w.Code)
	}
	if w := do(h, http.MethodGet, "/memory/sections", "", "alice"); w.Code != http.StatusNotFound {
		t.Fatalf("sections with nil Service = %d; want 404", w.Code)
	}
}

// GET /memory/sections lists the caller's sections by name, each with its
// summary's first line and whether it has a summary to load.
func TestSectionsRoute(t *testing.T) {
	e, h := newEnv(t, true)
	if w := do(h, http.MethodGet, "/memory/sections", "", ""); w.Code != http.StatusUnauthorized {
		t.Fatalf("signed out sections = %d; want 401", w.Code)
	}
	w := do(h, http.MethodGet, "/memory/sections", "", "alice")
	if w.Code != http.StatusOK || strings.TrimSpace(w.Body.String()) != `{"sections":[]}` {
		t.Fatalf("no sections = %d %s", w.Code, w.Body)
	}
	e.cloud.put("alice", "sections/work/summary.md", []byte("# Mochy backend\n- fact\n"))
	e.cloud.put("alice", "sections/finance/cards/c.md", []byte("card"))
	e.cloud.put("alice", "sections/_global/summary.md", []byte("reserved"))
	e.cloud.put("bob", "sections/bobs/summary.md", []byte("not alice's"))
	w = do(h, http.MethodGet, "/memory/sections", "", "alice")
	want := `{"sections":[{"name":"finance","description":""},` +
		`{"name":"work","description":"Mochy backend"}]}`
	if w.Code != http.StatusOK || strings.TrimSpace(w.Body.String()) != want {
		t.Fatalf("sections = %d %s, want %s", w.Code, w.Body, want)
	}
	e.cloud.listErr = errors.New("cloud down")
	if w := do(h, http.MethodGet, "/memory/sections", "", "alice"); w.Code != http.StatusInternalServerError {
		t.Fatalf("sections with the cloud down = %d; want 500", w.Code)
	}
}

func TestReadinessValidationStatusAndErrors(t *testing.T) {
	e, h := newEnv(t, true)

	if w := do(h, http.MethodGet, "/memory/readiness", "", ""); w.Code != http.StatusUnauthorized {
		t.Fatalf("signed out readiness = %d; want 401", w.Code)
	}

	var got struct {
		Ready          bool `json:"ready"`
		MaxThreadCount int  `json:"max_thread_count"`
		ValidSummary   bool `json:"valid_summary"`
	}
	w := do(h, http.MethodGet, "/memory/readiness", "", "alice")
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &got) != nil || got.Ready || got.MaxThreadCount != 0 || got.ValidSummary {
		t.Fatalf("initial readiness = %d %s", w.Code, w.Body)
	}

	for _, bad := range []string{"", "0", "-1", "4097", "abc"} {
		if w := do(h, http.MethodGet, "/memory/readiness?min_consolidated_threads="+bad, "", "alice"); w.Code != http.StatusBadRequest {
			t.Fatalf("min_consolidated_threads=%q: got %d; want 400", bad, w.Code)
		}
	}

	// Seed a valid v2 summary and 5 topic cards to verify bounds and readiness.
	e.cloud.put("alice", memorydomain.GlobalSummaryRelPath, []byte(validSummary))
	for i := range 5 {
		name := memorydomain.GlobalCardsPrefix + "card-" + string(rune('1'+i)) + ".md"
		e.cloud.put("alice", name, []byte("---\nid: \"c"+string(rune('1'+i))+"\"\ntitle: \"Card\"\nsummary: \"Sum\"\norigin: \"background\"\n---\nbody\n"))
	}

	// Default threshold (20): valid summary and max_thread_count=5, not yet ready.
	w = do(h, http.MethodGet, "/memory/readiness", "", "alice")
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &got) != nil || got.Ready || got.MaxThreadCount != 5 || !got.ValidSummary {
		t.Fatalf("readiness default = %d %+v", w.Code, got)
	}
	// Threshold 1..5 -> ready=true; threshold 4096 -> valid param, ready=false.
	w = do(h, http.MethodGet, "/memory/readiness?min_consolidated_threads=5", "", "alice")
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &got) != nil || !got.Ready {
		t.Fatalf("readiness min=5 = %d %+v", w.Code, got)
	}
	w = do(h, http.MethodGet, "/memory/readiness?min_consolidated_threads=1", "", "alice")
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &got) != nil || !got.Ready {
		t.Fatalf("readiness min=1 = %d %+v", w.Code, got)
	}
	w = do(h, http.MethodGet, "/memory/readiness?min_consolidated_threads=4096", "", "alice")
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &got) != nil || got.Ready {
		t.Fatalf("readiness min=4096 = %d %+v", w.Code, got)
	}

	// Cloud read failure maps to 503 without leaking raw error text.
	e.cloud.readErr = errors.New("cloud unavailable")
	if w := do(h, http.MethodGet, "/memory/readiness", "", "alice"); w.Code != http.StatusServiceUnavailable ||
		!strings.Contains(w.Body.String(), "memory service unavailable") || strings.Contains(w.Body.String(), "cloud unavailable") {
		t.Fatalf("readiness failure = %d %s; want 503 generic message", w.Code, w.Body)
	}
}

func TestResetSuccessBusyAndUnavailable(t *testing.T) {
	e, h := newEnv(t, true)

	if w := do(h, http.MethodDelete, "/memory", "", ""); w.Code != http.StatusUnauthorized {
		t.Fatalf("signed out delete = %d; want 401", w.Code)
	}

	e.cloud.put("alice", memorydomain.SummaryFile, []byte(validSummary))
	if w := do(h, http.MethodDelete, "/memory", "", "alice"); w.Code != http.StatusNoContent {
		t.Fatalf("reset = %d %s; want 204", w.Code, w.Body)
	}
	if _, _, err := e.cloud.Read(t.Context(), "alice", memorydomain.SummaryFile); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("summary after reset: err = %v; want fs.ErrNotExist", err)
	}

	// A live reset item on the owner's lane makes a concurrent reset return 409 ErrBusy.
	payload, err := json.Marshal(memoryapp.Task{Owner: "alice"})
	if err != nil {
		t.Fatal(err)
	}
	err = e.db.InTx(t.Context(), func(ctx context.Context, tx store.Tx) error {
		_, _, err := e.queue.EnqueueTx(ctx, tx, workapp.EnqueueReq{
			Kind:    memoryapp.KindReset,
			Key:     workdomain.DedupeKey("alice"),
			Payload: payload,
			Due:     e.clock.Now().Add(time.Minute),
		})
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	if w := do(h, http.MethodDelete, "/memory", "", "alice"); w.Code != http.StatusConflict {
		t.Fatalf("busy reset = %d %s; want 409", w.Code, w.Body)
	}

	// Cloud failure during reset maps to 503 without leaking raw error text.
	e.cloud.listErr = errors.New("cloud down")
	if w := do(h, http.MethodDelete, "/memory", "", "bob"); w.Code != http.StatusServiceUnavailable ||
		!strings.Contains(w.Body.String(), "memory service unavailable") || strings.Contains(w.Body.String(), "cloud down") {
		t.Fatalf("reset cloud failure = %d %s; want 503 generic message", w.Code, w.Body)
	}
}

// While maintenance backs off after failed librarian runs, the settings say
// when it tries again, so the client can tell the owner memory is paused; a
// settings change with memory on wakes it.
func TestSettingsSayWhenMaintenanceRetries(t *testing.T) {
	e, h := newEnv(t, true)
	o := kernel.OwnerID("alice")
	var got map[string]any
	w := do(h, http.MethodGet, "/memory/settings", "", "alice")
	if json.Unmarshal(w.Body.Bytes(), &got) != nil || got["retry_at"] != nil {
		t.Fatalf("settings without a backoff = %s", w.Body)
	}
	retry := e.clock.Now().Add(10 * time.Minute)
	if err := e.db.InTx(t.Context(), func(_ context.Context, tx store.Tx) error {
		_, err := memorydata.NewV2Store(tx, e.db.Engine()).RecordRunFailure(o, memorydomain.DefaultScopeID, retry, e.clock.Now())
		return err
	}); err != nil {
		t.Fatal(err)
	}
	w = do(h, http.MethodGet, "/memory/settings", "", "alice")
	got = nil
	if json.Unmarshal(w.Body.Bytes(), &got) != nil {
		t.Fatalf("settings = %s", w.Body)
	}
	if at, _ := got["retry_at"].(string); at != retry.Format(time.RFC3339) {
		t.Fatalf("retry_at = %v, want %s", got["retry_at"], retry.Format(time.RFC3339))
	}

	// Choosing a model, with memory on, ends the backoff at once.
	do(h, http.MethodPut, "/memory/settings", `{"enabled":true}`, "alice")
	w = do(h, http.MethodPut, "/memory/settings", `{"model":"mem-a"}`, "alice")
	got = nil
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &got) != nil || got["retry_at"] != nil {
		t.Fatalf("settings after choosing a model = %d %s, want no retry_at", w.Code, w.Body)
	}
}
