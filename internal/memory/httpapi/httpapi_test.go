package httpapi_test

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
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
	memoryapp "github.com/mochyai/mochy/internal/memory/app"
	memorydata "github.com/mochyai/mochy/internal/memory/data"
	memorydomain "github.com/mochyai/mochy/internal/memory/domain"
	"github.com/mochyai/mochy/internal/memory/httpapi"
	memoryworker "github.com/mochyai/mochy/internal/memory/worker"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/sqlite"
	"github.com/mochyai/mochy/internal/testkit/logicalclock"
	"github.com/mochyai/mochy/internal/toolrt"
	workapp "github.com/mochyai/mochy/internal/work/app"
	workdata "github.com/mochyai/mochy/internal/work/data"
)

type fakeFileTree struct {
	mu    sync.Mutex
	files map[kernel.OwnerID]map[string][]byte
	db    store.DB
	bind  memoryapp.Binder
}

func newFakeFileTree(db store.DB, bind memoryapp.Binder) *fakeFileTree {
	return &fakeFileTree{files: map[kernel.OwnerID]map[string][]byte{}, db: db, bind: bind}
}

func (f *fakeFileTree) tok(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

func (f *fakeFileTree) Root() memoryapp.RootSpec {
	return memoryapp.RootSpec{DisplayRoot: "space:/.agents/memories", Space: toolrt.PathSpaceCloud, Prefix: memorydomain.CloudRoot}
}

func (f *fakeFileTree) EnsureRoot(ctx context.Context, _ kernel.OwnerID) error {
	return ctx.Err()
}

func (f *fakeFileTree) List(ctx context.Context, o kernel.OwnerID) (map[string]memorydomain.ListedFile, error) {
	if err := f.db.Read(ctx, func(context.Context, store.Snapshot) error { return nil }); err != nil {
		return nil, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	out := map[string]memorydomain.ListedFile{}
	for p, b := range f.files[o] {
		out[p] = memorydomain.ListedFile{Token: f.tok(b)}
	}
	return out, nil
}

func (f *fakeFileTree) Read(_ context.Context, o kernel.OwnerID, relPath string) ([]byte, string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	b, ok := f.files[o][relPath]
	if !ok {
		return nil, "", fs.ErrNotExist
	}
	return append([]byte(nil), b...), f.tok(b), nil
}

func (f *fakeFileTree) ReadMeta(ctx context.Context, o kernel.OwnerID, relPath string) (memoryapp.ReadResult, error) {
	b, tok, err := f.Read(ctx, o, relPath)
	if err != nil {
		return memoryapp.ReadResult{}, err
	}
	return memoryapp.ReadResult{Data: b, Token: tok}, nil
}

func (f *fakeFileTree) ReadForEpoch(ctx context.Context, o kernel.OwnerID, _ string, _ int64, fn func(context.Context, memoryapp.EpochReader) error) error {
	return fn(ctx, f)
}

func (f *fakeFileTree) Write(_ context.Context, o kernel.OwnerID, relPath string, data []byte, _ string, _ memoryapp.WriteFence) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.files[o] == nil {
		f.files[o] = map[string][]byte{}
	}
	f.files[o][relPath] = append([]byte(nil), data...)
	return f.tok(data), nil
}

func (f *fakeFileTree) Delete(_ context.Context, o kernel.OwnerID, relPath, _ string, _ memoryapp.WriteFence) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.files[o], relPath)
	return nil
}

func (f *fakeFileTree) PublishSummary(ctx context.Context, req memoryapp.SummaryPublishReq) (string, error) {
	tok, err := f.Write(ctx, req.Owner, req.RelPath, []byte(req.NewText), req.FileExpected, memoryapp.WriteFence{})
	return tok, err
}

func (f *fakeFileTree) RemoveSectionSummary(ctx context.Context, req memoryapp.SummaryRemoveReq) error {
	return f.Delete(ctx, req.Owner, req.RelPath, req.ExpectedFile, memoryapp.WriteFence{})
}

func (f *fakeFileTree) RecoverPendingSummary(context.Context, kernel.OwnerID, string, string, int64, memorydomain.PendingSummaryPublish, memorydomain.SummaryPublishMeta, bool) (memoryapp.SummaryRecoveryOutcome, error) {
	return memoryapp.SummaryRecoveryNone, nil
}

func (f *fakeFileTree) BeginReset(ctx context.Context, o kernel.OwnerID, scopeID string, commitInTx func(context.Context, store.Tx, string, []memorydomain.ResetVictim) (int64, bool, error)) error {
	f.mu.Lock()
	var victims []memorydomain.ResetVictim
	for p, b := range f.files[o] {
		victims = append(victims, memorydomain.ResetVictim{RelPath: p, Token: f.tok(b)})
	}
	f.mu.Unlock()
	return f.db.InTx(ctx, func(txCtx context.Context, tx store.Tx) error {
		if err := f.bind(tx).V2.LockScope(o, scopeID); err != nil {
			return err
		}
		_, _, err := commitInTx(txCtx, tx, "", victims)
		return err
	})
}

func (f *fakeFileTree) ReconcileResetVictim(ctx context.Context, _ *kernel.LeaseRef, o kernel.OwnerID, scopeID string, _ int64, v memorydomain.ResetVictim, settleInTx func(store.Tx) (bool, error)) error {
	f.mu.Lock()
	if b, ok := f.files[o][v.RelPath]; ok && f.tok(b) == v.Token {
		delete(f.files[o], v.RelPath)
	}
	f.mu.Unlock()
	return f.db.InTx(ctx, func(_ context.Context, tx store.Tx) error {
		if err := f.bind(tx).V2.LockScope(o, scopeID); err != nil {
			return err
		}
		_, err := settleInTx(tx)
		return err
	})
}

func (f *fakeFileTree) WithDispatchBarrier(ctx context.Context, fn func(context.Context, memoryapp.EpochReader) error) error {
	return fn(ctx, f)
}

type env struct {
	db       store.DB
	tree     *fakeFileTree
	settings *memoryapp.SettingsService
	svc      *memoryapp.Service
	queue    *workapp.Queue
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
		tree:     newFakeFileTree(db, bind),
		settings: memoryapp.NewSettingsService(db, bind),
		clock:    clk,
	}
	s := httpapi.Services{
		Settings: e.settings,
		Log:      slog.New(slog.NewTextHandler(io.Discard, nil)),
	}
	if withService {
		reg := workapp.NewRegistry()
		workStore := workdata.New(db, workdata.Options{Kinds: reg.Spec})
		e.queue = workapp.NewQueue(workStore, clk)
		cfg := memorydomain.DefaultConfig()
		cfg.Enabled = true
		e.svc = memoryapp.New(cfg, memoryapp.Deps{
			DB:       db,
			Bind:     bind,
			BindRead: memorydata.ReadBinder(db),
			Tree:     e.tree,
			Work:     e.queue,
			Clock:    clk,
		})
		for _, k := range memoryworker.Kinds(e.svc) {
			if err := reg.Register(k); err != nil {
				t.Fatal(err)
			}
		}
		for k, hook := range memoryworker.Terminal(e.svc) {
			workStore.RegisterTerminal(k, hook)
		}
		workStore.Seal()
		s.Service = e.svc
	}
	mux := http.NewServeMux()
	httpapi.Register(mux, s)
	return e, mux
}

func seedCard(t *testing.T, e *env, o kernel.OwnerID, relPath, id, title, summary, body string) {
	t.Helper()
	raw, err := memorydomain.FormatCard(memorydomain.Card{
		ID:        id,
		Title:     title,
		Summary:   summary,
		Origin:    memorydomain.OriginBackground,
		UpdatedAt: e.clock.Now().UTC(),
		Body:      body,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.tree.Write(t.Context(), o, relPath, raw, "", memoryapp.WriteFence{}); err != nil {
		t.Fatal(err)
	}
	sec := memorydomain.SectionOfRelPath(relPath)
	sumPath := memorydomain.SummaryRelPathOfSection(sec)
	rendered := memorydomain.RenderSummary([]memorydomain.CardEntry{{
		RelPath: relPath,
		Card: memorydomain.Card{
			ID:        id,
			Title:     title,
			Summary:   summary,
			Origin:    memorydomain.OriginBackground,
			UpdatedAt: e.clock.Now().UTC(),
			Body:      body,
		},
	}}, memorydomain.SummaryMaxTokens, memorydomain.SummaryMaxLines)
	if _, err := e.tree.Write(t.Context(), o, sumPath, []byte(rendered), "", memoryapp.WriteFence{}); err != nil {
		t.Fatal(err)
	}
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

// GET /memory/sections lists the caller's DB-backed sections by name with
// descriptions derived from their active cards.
func TestSectionsRoute(t *testing.T) {
	e, h := newEnv(t, true)
	if w := do(h, http.MethodGet, "/memory/sections", "", ""); w.Code != http.StatusUnauthorized {
		t.Fatalf("signed out sections = %d; want 401", w.Code)
	}
	w := do(h, http.MethodGet, "/memory/sections", "", "alice")
	if w.Code != http.StatusOK || strings.TrimSpace(w.Body.String()) != `{"sections":[]}` {
		t.Fatalf("no sections = %d %s", w.Code, w.Body)
	}
	seedCard(t, e, "alice", "sections/work/cards/mochy.md", "c-work", "Mochy backend", "Go services", "Details")
	seedCard(t, e, "alice", "sections/finance/cards/budget.md", "c-fin", "Budget", "Monthly budget", "Details")
	seedCard(t, e, "bob", "sections/bobs/cards/other.md", "c-bob", "Bob", "Not alice's", "Details")
	w = do(h, http.MethodGet, "/memory/sections", "", "alice")
	var resp struct {
		Sections []struct {
			Name        string `json:"name"`
			Description string `json:"description"`
		} `json:"sections"`
	}
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &resp) != nil {
		t.Fatalf("sections = %d %s", w.Code, w.Body)
	}
	if len(resp.Sections) != 2 || resp.Sections[0].Name != "finance" || resp.Sections[1].Name != "work" {
		t.Fatalf("sections = %+v; want [finance, work]", resp.Sections)
	}
	if err := e.db.Close(); err != nil {
		t.Fatal(err)
	}
	if w := do(h, http.MethodGet, "/memory/sections", "", "alice"); w.Code != http.StatusInternalServerError {
		t.Fatalf("sections on closed db = %d; want 500", w.Code)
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

	// Seed 5 global cards in DB to verify derived summary, bounds, and readiness.
	for i := range 5 {
		ch := string(rune('1' + i))
		seedCard(t, e, "alice", memorydomain.GlobalCardsPrefix+"card-"+ch+".md", "c-"+ch, "Card "+ch, "Summary "+ch, "body "+ch)
	}

	// Default threshold (20): valid derived summary and max_thread_count=5, not yet ready.
	w = do(h, http.MethodGet, "/memory/readiness", "", "alice")
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &got) != nil || got.Ready || got.MaxThreadCount != 5 || !got.ValidSummary {
		t.Fatalf("readiness default = %d %+v", w.Code, got)
	}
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

	// Store failure maps to 503 without leaking raw error text.
	if err := e.db.Close(); err != nil {
		t.Fatal(err)
	}
	if w := do(h, http.MethodGet, "/memory/readiness", "", "alice"); w.Code != http.StatusServiceUnavailable ||
		!strings.Contains(w.Body.String(), "memory service unavailable") {
		t.Fatalf("readiness failure = %d %s; want 503 generic message", w.Code, w.Body)
	}
}

func TestResetSuccessAndUnavailable(t *testing.T) {
	e, h := newEnv(t, true)

	if w := do(h, http.MethodDelete, "/memory", "", ""); w.Code != http.StatusUnauthorized {
		t.Fatalf("signed out delete = %d; want 401", w.Code)
	}

	seedCard(t, e, "alice", memorydomain.GlobalCardsPrefix+"pref.md", "c-1", "Pref", "Summary", "Body")
	if w := do(h, http.MethodDelete, "/memory", "", "alice"); w.Code != http.StatusNoContent {
		t.Fatalf("reset = %d %s; want 204", w.Code, w.Body)
	}
	var got struct {
		MaxThreadCount int  `json:"max_thread_count"`
		ValidSummary   bool `json:"valid_summary"`
	}
	w := do(h, http.MethodGet, "/memory/readiness", "", "alice")
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &got) != nil || got.MaxThreadCount != 0 || got.ValidSummary {
		t.Fatalf("readiness after reset = %d %+v; want 0 cards and invalid summary", w.Code, got)
	}

	// Store failure during reset maps to 503 without leaking raw error text.
	if err := e.db.Close(); err != nil {
		t.Fatal(err)
	}
	if w := do(h, http.MethodDelete, "/memory", "", "bob"); w.Code != http.StatusServiceUnavailable ||
		!strings.Contains(w.Body.String(), "memory service unavailable") {
		t.Fatalf("reset db failure = %d %s; want 503 generic message", w.Code, w.Body)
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
