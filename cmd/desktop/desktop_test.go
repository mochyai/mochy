//go:build darwin || linux || windows

package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/host/app"
	"github.com/mochyai/mochy/internal/host/domain"
	"github.com/mochyai/mochy/internal/identity/local"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/query"
)

func boot(t *testing.T, dir string) (*desktop, *app.Running, error) {
	t.Helper()
	d, err := newDesktop(testConfig(dir), procEnv, nil, nil)
	if err != nil {
		t.Fatalf("newDesktop: %v", err)
	}
	r, err := d.boot.Run(t.Context(), d.in)
	return d, r, err
}

func ignoreOpen(app.OpenWindow) error { return nil }

// testConfig has the desktop's default timings, which have no probe delay
// for a drain to idle through.
func testConfig(dir string) config {
	return config{StateDir: dir, Listen: "127.0.0.1:0", Timings: domain.DesktopTimings(), MemoriesDir: filepath.Join(dir, "memories")}
}

func drain(t *testing.T, d *desktop) {
	t.Helper()
	// A cancelled ctx skips the probe delay; releasing still gets the grace.
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := d.drain.Run(ctx); err != nil {
		t.Errorf("Drain: %v", err)
	}
}

func readyz(t *testing.T, addr string) int {
	t.Helper()
	resp, err := testClient.Get("http://" + addr + "/readyz")
	if err != nil {
		t.Fatalf("GET /readyz: %v", err)
	}
	resp.Body.Close()
	return resp.StatusCode
}

func machines(t *testing.T, db store.DB) []string {
	t.Helper()
	var ids []string
	err := db.Read(t.Context(), func(_ context.Context, rh store.Snapshot) error {
		q := query.Of(rh)

		rows, err := q.Query(`SELECT id FROM machine_machines ORDER BY id`)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var id string
			if err := rows.Scan(&id); err != nil {
				return err
			}
			ids = append(ids, id)
		}
		return rows.Err()
	})
	if err != nil {
		t.Fatalf("list machines: %v", err)
	}
	return ids
}

func TestDesktopLifecycle(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	d, r, err := boot(t, dir)
	if err != nil {
		t.Fatalf("Boot: %v", err)
	}
	if code := readyz(t, r.RT.Addr()); code != http.StatusOK {
		t.Errorf("/readyz = %d, want 200", code)
	}
	first := machines(t, r.DB)
	if len(first) != 1 {
		t.Fatalf("machines = %v, want the local machine only", first)
	}

	if _, _, err := boot(t, dir); !errors.Is(err, store.ErrLocked) {
		t.Errorf("second Boot: %v, want ErrLocked", err)
	}
	if err := run(t.Context(), testConfig(dir), nil, ignoreOpen); !errors.Is(err, store.ErrLocked) {
		t.Errorf("second run: %v, want ErrLocked", err)
	}

	drain(t, d)
	d, r, err = boot(t, dir)
	if err != nil {
		t.Fatalf("Boot after drain: %v", err)
	}
	defer drain(t, d)
	if again := machines(t, r.DB); len(again) != 1 || again[0] != first[0] {
		t.Errorf("machines after restart = %v, want %v", again, first)
	}
}

func TestRunServesUntilCancelled(t *testing.T) {
	useStubShell(t)
	dir := migratedTempDir(t)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	cfg := servingConfig(t, dir)
	go func() { done <- run(ctx, cfg, nil, ignoreOpen) }()

	waitServing(t, cfg.Listen, done)
	if _, err := os.Stat(filepath.Join(dir, "instance.json")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("instance.json: %v; nothing should write the launch token to disk", err)
	}
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Errorf("run: %v", err)
		}
	case <-time.After(time.Minute):
		t.Fatal("run did not return after cancel")
	}
}

// servingConfig is testConfig on a loopback port picked up front, so the
// test knows where run listens.
func servingConfig(t *testing.T, dir string) config {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	cfg := testConfig(dir)
	cfg.Listen = l.Addr().String()
	l.Close()
	return cfg
}

// waitServing polls addr's /readyz until it answers 200.
func waitServing(t *testing.T, addr string, done <-chan error) {
	t.Helper()
	deadline := time.Now().Add(30 * time.Second)
	for time.Now().Before(deadline) {
		select {
		case err := <-done:
			t.Fatalf("run returned before serving: %v", err)
		default:
		}
		if resp, err := testClient.Get("http://" + addr + "/readyz"); err == nil {
			resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				return
			}
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("run never became ready")
}

// A new desktop's owner starts with the built-in model catalog, as on a
// server without a deployment config.
func TestDesktopOwnerStartsWithBuiltInModels(t *testing.T) {
	t.Parallel()
	cfg := testConfig(migratedTempDir(t))
	cfg.LaunchToken = strings.Repeat("t", local.MinTokenLen)
	d, err := newDesktop(cfg, procEnv, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	r, err := d.boot.Run(t.Context(), d.in)
	if err != nil {
		t.Fatalf("Boot: %v", err)
	}
	defer drain(t, d)
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, "http://"+r.RT.Addr()+"/api/models", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.AddCookie(&http.Cookie{Name: local.CookieName, Value: cfg.LaunchToken})
	resp, err := testClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var models []struct{ Key string }
	if err := json.NewDecoder(resp.Body).Decode(&models); err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /api/models = %d, %v", resp.StatusCode, err)
	}
	if !slices.Contains(keys(models), "claude-opus-5-5") {
		t.Fatalf("models = %v; want the built-in catalog", models)
	}
}

func keys(models []struct{ Key string }) []string {
	out := make([]string, len(models))
	for i, m := range models {
		out[i] = m.Key
	}
	return out
}

// Desktop boots without cloud space (capabilities cloud_space: false,
// sandboxes: [], cloud space routes 404, no cloud tools registered) and watches
// ~/.agents/skills live so newly added skills appear without restarting.
func TestDesktopNoCloudSpaceAndLiveLocalSkills(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv(SkillsDirsEnv, "")
	t.Setenv(MemoriesDirEnv, "")
	cfg := testConfig(migratedTempDir(t))
	cfg.LaunchToken = strings.Repeat("t", local.MinTokenLen)
	d, err := newDesktop(cfg, procEnv, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	r, err := d.boot.Run(t.Context(), d.in)
	if err != nil {
		t.Fatalf("Boot: %v", err)
	}
	defer drain(t, d)

	doAuth := func(method, path string) *http.Response {
		t.Helper()
		req, err := http.NewRequestWithContext(t.Context(), method, "http://"+r.RT.Addr()+path, nil)
		if err != nil {
			t.Fatal(err)
		}
		req.AddCookie(&http.Cookie{Name: local.CookieName, Value: cfg.LaunchToken})
		resp, err := testClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		return resp
	}

	// 1. /capabilities reports cloud_space: false and empty sandboxes.
	resp, err := testClient.Get("http://" + r.RT.Addr() + "/capabilities")
	if err != nil {
		t.Fatal(err)
	}
	var caps struct {
		Form       string   `json:"form"`
		CloudSpace bool     `json:"cloud_space"`
		Sandboxes  []string `json:"sandboxes"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&caps); err != nil || resp.StatusCode != http.StatusOK {
		resp.Body.Close()
		t.Fatalf("GET /capabilities = %d, %v", resp.StatusCode, err)
	}
	resp.Body.Close()
	if caps.Form != "desktop" || caps.CloudSpace || len(caps.Sandboxes) != 0 {
		t.Fatalf("capabilities = %+v, want form=desktop cloud_space=false sandboxes=[]", caps)
	}

	// 2. Cloud space API and signed routes are 404.
	for _, rt := range []struct{ method, path string }{
		{http.MethodGet, "/api/cloud-space/files"},
		{http.MethodPut, "/api/signed/cloud-space/tok"},
	} {
		resp := doAuth(rt.method, rt.path)
		resp.Body.Close()
		if resp.StatusCode != http.StatusNotFound {
			t.Fatalf("%s %s = %d, want 404", rt.method, rt.path, resp.StatusCode)
		}
	}

	// 3. GET /api/tools omits cloud space tools.
	toolsResp := doAuth(http.MethodGet, "/api/tools")
	var toolsBody struct {
		Tools []struct {
			Name string `json:"name"`
		} `json:"tools"`
	}
	if err := json.NewDecoder(toolsResp.Body).Decode(&toolsBody); err != nil || toolsResp.StatusCode != http.StatusOK {
		toolsResp.Body.Close()
		t.Fatalf("GET /api/tools = %d, %v", toolsResp.StatusCode, err)
	}
	toolsResp.Body.Close()
	for _, tl := range toolsBody.Tools {
		switch tl.Name {
		case "cloud_pull", "cloud_push", "cloud_tree", "get_download_url", "get_object_info":
			t.Fatalf("desktop registered cloud tool %q", tl.Name)
		}
	}

	// 4. ~/.agents/skills did not exist at boot, yet creating a skill later is
	// discovered live by GET /api/skills without a restart.
	listSkills := func() []string {
		t.Helper()
		resp := doAuth(http.MethodGet, "/api/skills")
		defer resp.Body.Close()
		var body struct {
			Skills []struct {
				Name string `json:"name"`
			} `json:"skills"`
		}
		if err := json.NewDecoder(resp.Body).Decode(&body); err != nil || resp.StatusCode != http.StatusOK {
			t.Fatalf("GET /api/skills = %d, %v", resp.StatusCode, err)
		}
		var out []string
		for _, s := range body.Skills {
			out = append(out, s.Name)
		}
		return out
	}
	if got := listSkills(); len(got) != 0 {
		t.Fatalf("initial desktop skills = %v, want empty", got)
	}
	skillDir := filepath.Join(home, ".agents", "skills", "demo")
	if err := os.MkdirAll(skillDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(skillDir, "SKILL.md"), []byte("---\nname: demo\ndescription: Live desktop skill\n---\nUse demo.\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := listSkills(); !slices.Equal(got, []string{"demo"}) {
		t.Fatalf("desktop skills after creating ~/.agents/skills/demo = %v, want [demo]", got)
	}
}

// Desktop enables memory backed by ~/.agents/memories by default: readiness
// and reset routes are mounted, the directory is not created while there are
// zero cards, pre-existing ~/.agents/memories/memory_summary.md is imported
// once into the database on first access, and DELETE /api/memory clears DB
// memory without deleting unmanaged legacy files or resurrecting them.
func TestDesktopDefaultLocalMemoryDir(t *testing.T) {
	// Case 1: Empty-dir invariant — ~/.agents/memories is never created when empty.
	t.Run("empty_dir_invariant", func(t *testing.T) {
		home := t.TempDir()
		t.Setenv("HOME", home)
		t.Setenv("USERPROFILE", home)
		t.Setenv(SkillsDirsEnv, "")
		t.Setenv(MemoriesDirEnv, "")
		cfg := testConfig(migratedTempDir(t))
		cfg.MemoriesDir = ""
		cfg.LaunchToken = strings.Repeat("t", local.MinTokenLen)
		d, err := newDesktop(cfg, procEnv, nil, nil)
		if err != nil {
			t.Fatal(err)
		}
		r, err := d.boot.Run(t.Context(), d.in)
		if err != nil {
			t.Fatalf("Boot: %v", err)
		}
		defer drain(t, d)

		req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, "http://"+r.RT.Addr()+"/api/memory/readiness?min_consolidated_threads=1", nil)
		if err != nil {
			t.Fatal(err)
		}
		req.AddCookie(&http.Cookie{Name: local.CookieName, Value: cfg.LaunchToken})
		resp, err := testClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		var body struct {
			Ready          bool `json:"ready"`
			ValidSummary   bool `json:"valid_summary"`
			MaxThreadCount int  `json:"max_thread_count"`
		}
		if err := json.NewDecoder(resp.Body).Decode(&body); err != nil || resp.StatusCode != http.StatusOK {
			t.Fatalf("GET /api/memory/readiness = %d, %v", resp.StatusCode, err)
		}
		if body.Ready || body.ValidSummary || body.MaxThreadCount != 0 {
			t.Fatalf("initial readiness = %+v, want all zero", body)
		}
		memDir := filepath.Join(home, ".agents", "memories")
		if _, err := os.Stat(memDir); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("~/.agents/memories created before any write: %v", err)
		}
	})

	// Case 2: Pre-existing legacy file is seeded once into DB; Reset clears DB
	// without deleting unmanaged legacy files or resurrecting them.
	t.Run("seed_and_reset", func(t *testing.T) {
		home := t.TempDir()
		t.Setenv("HOME", home)
		t.Setenv("USERPROFILE", home)
		t.Setenv(SkillsDirsEnv, "")
		t.Setenv(MemoriesDirEnv, "")
		memDir := filepath.Join(home, ".agents", "memories")
		if err := os.MkdirAll(memDir, 0o700); err != nil {
			t.Fatal(err)
		}
		summary := "v1\n\n## User Profile\nDesktop user.\n## User preferences\nTabs.\n## General Tips\nKeep local.\n## What's in Memory\nInitial.\n"
		summaryPath := filepath.Join(memDir, "memory_summary.md")
		if err := os.WriteFile(summaryPath, []byte(summary), 0o600); err != nil {
			t.Fatal(err)
		}

		cfg := testConfig(migratedTempDir(t))
		cfg.MemoriesDir = ""
		cfg.LaunchToken = strings.Repeat("t", local.MinTokenLen)
		d, err := newDesktop(cfg, procEnv, nil, nil)
		if err != nil {
			t.Fatal(err)
		}
		r, err := d.boot.Run(t.Context(), d.in)
		if err != nil {
			t.Fatalf("Boot: %v", err)
		}
		defer drain(t, d)

		doAuth := func(method, path, body string) *http.Response {
			t.Helper()
			var rdr io.Reader
			if body != "" {
				rdr = strings.NewReader(body)
			}
			req, err := http.NewRequestWithContext(t.Context(), method, "http://"+r.RT.Addr()+path, rdr)
			if err != nil {
				t.Fatal(err)
			}
			if body != "" {
				req.Header.Set("Content-Type", "application/json")
			}
			req.AddCookie(&http.Cookie{Name: local.CookieName, Value: cfg.LaunchToken})
			resp, err := testClient.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			return resp
		}
		readiness := func() (ready, valid bool, count int) {
			t.Helper()
			resp := doAuth(http.MethodGet, "/api/memory/readiness?min_consolidated_threads=1", "")
			defer resp.Body.Close()
			var body struct {
				Ready          bool `json:"ready"`
				ValidSummary   bool `json:"valid_summary"`
				MaxThreadCount int  `json:"max_thread_count"`
			}
			if err := json.NewDecoder(resp.Body).Decode(&body); err != nil || resp.StatusCode != http.StatusOK {
				t.Fatalf("GET /api/memory/readiness = %d, %v", resp.StatusCode, err)
			}
			return body.Ready, body.ValidSummary, body.MaxThreadCount
		}
		// While memory is disabled (default), readiness never seeds legacy files.
		if ready, valid, count := readiness(); ready || valid || count != 0 {
			t.Fatalf("disabled readiness = (%v, %v, %d), want all zero", ready, valid, count)
		}
		// Enabling memory allows one-time seeding into DB.
		enResp := doAuth(http.MethodPut, "/api/memory/settings", `{"enabled":true}`)
		enResp.Body.Close()
		if enResp.StatusCode != http.StatusOK {
			t.Fatalf("PUT /api/memory/settings = %d, want 200", enResp.StatusCode)
		}
		if ready, valid, count := readiness(); !ready || !valid || count != 1 {
			t.Fatalf("seeded readiness = (%v, %v, %d), want (true, true, 1)", ready, valid, count)
		}
		resp := doAuth(http.MethodDelete, "/api/memory", "")
		resp.Body.Close()
		if resp.StatusCode != http.StatusNoContent {
			t.Fatalf("DELETE /api/memory = %d, want 204", resp.StatusCode)
		}
		if ready, valid, count := readiness(); ready || valid || count != 0 {
			t.Fatalf("readiness after reset = (%v, %v, %d), want all zero (no resurrection)", ready, valid, count)
		}
		if _, err := os.Stat(summaryPath); err != nil {
			t.Fatalf("unmanaged legacy file %s was unexpectedly removed: %v", summaryPath, err)
		}
	})

	// Case 3: Explicit --memories-dir="" or MOCHY_MEMORIES_DIR=off disables
	// local mirror/seed without backfilling ~/.agents/memories.
	t.Run("explicit_disable", func(t *testing.T) {
		home := t.TempDir()
		t.Setenv("HOME", home)
		t.Setenv("USERPROFILE", home)

		parsedFlag, err := parseConfig([]string{"--state-dir", migratedTempDir(t), "--memories-dir="}, func(string) string { return "" }, io.Discard)
		if err != nil {
			t.Fatalf("parseConfig(--memories-dir=): %v", err)
		}
		if !parsedFlag.MemoriesDirDisabled || parsedFlag.MemoriesDir != "" {
			t.Fatalf("flag disable = (dir=%q disabled=%v), want empty + true", parsedFlag.MemoriesDir, parsedFlag.MemoriesDirDisabled)
		}
		d, err := newDesktop(parsedFlag, procEnv, nil, nil)
		if err != nil {
			t.Fatalf("newDesktop(explicit disable): %v", err)
		}
		if d.in.Cfg.MemoryDir != "" {
			t.Fatalf("MemoryDir = %q, want empty when explicitly disabled", d.in.Cfg.MemoryDir)
		}

		parsedEnv, err := parseConfig([]string{"--state-dir", migratedTempDir(t)}, func(k string) string {
			if k == MemoriesDirEnv {
				return "off"
			}
			return ""
		}, io.Discard)
		if err != nil {
			t.Fatalf("parseConfig(MOCHY_MEMORIES_DIR=off): %v", err)
		}
		if !parsedEnv.MemoriesDirDisabled || parsedEnv.MemoriesDir != "" {
			t.Fatalf("env off = (dir=%q disabled=%v), want empty + true", parsedEnv.MemoriesDir, parsedEnv.MemoriesDirDisabled)
		}
	})
}

// Desktop's launch URL goes through /api/launch so a service worker's SPA
// fallback never hides Grant on restart; readiness checks do not mint tickets.
func TestDesktopLaunchRouteAndWindowsReady(t *testing.T) {
	t.Parallel()
	d, r, err := boot(t, migratedTempDir(t))
	if err != nil {
		t.Fatalf("Boot: %v", err)
	}
	defer drain(t, d)

	var minted int
	w := &windows{
		ctx:  t.Context(),
		base: "http://" + r.RT.Addr(),
		ticket: func() string {
			minted++
			return d.ticket()
		},
	}
	if !w.ready() || minted != 0 {
		t.Fatalf("ready() = %v minted=%d, want true and 0 tickets minted", w.ready(), minted)
	}
	u := w.pageURL()
	if !strings.HasPrefix(u, "http://"+r.RT.Addr()+"/api/launch?"+local.TicketParam+"=") || minted != 1 {
		t.Fatalf("pageURL = %q minted=%d", u, minted)
	}

	noRedirect := &http.Client{
		Transport:     testClient.Transport,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	resp, err := noRedirect.Get(u)
	if err != nil {
		t.Fatalf("GET %s: %v", u, err)
	}
	rawBody, err := io.ReadAll(resp.Body)
	resp.Body.Close()
	if err != nil {
		t.Fatalf("read launch body: %v", err)
	}
	if resp.StatusCode != http.StatusOK ||
		resp.Header.Get("Cache-Control") != "no-store" ||
		resp.Header.Get("Referrer-Policy") != "no-referrer" ||
		resp.Header.Get("Content-Type") != "text/html; charset=utf-8" ||
		!strings.Contains(string(rawBody), `window.location.replace("/")`) {
		t.Fatalf("GET /api/launch = %d ct=%q cc=%q rp=%q body=%q",
			resp.StatusCode, resp.Header.Get("Content-Type"), resp.Header.Get("Cache-Control"), resp.Header.Get("Referrer-Policy"), string(rawBody))
	}
	var launchCookie *http.Cookie
	for _, c := range resp.Cookies() {
		if c.Name == local.CookieName {
			launchCookie = c
		}
	}
	if launchCookie == nil {
		t.Fatalf("GET /api/launch set cookies %v, want %s", resp.Cookies(), local.CookieName)
	}

	// Same-origin navigation to / with the granted cookie serves the app page.
	indexReq, err := http.NewRequestWithContext(t.Context(), http.MethodGet, "http://"+r.RT.Addr()+"/", nil)
	if err != nil {
		t.Fatal(err)
	}
	indexReq.Header.Set("Sec-Fetch-Site", "same-origin")
	indexReq.Header.Set("Sec-Fetch-Mode", "navigate")
	indexReq.AddCookie(launchCookie)
	indexResp, err := testClient.Do(indexReq)
	if err != nil {
		t.Fatal(err)
	}
	indexResp.Body.Close()
	wantRoot := http.StatusNotFound
	if frontend() != nil {
		wantRoot = http.StatusOK
	}
	if indexResp.StatusCode != wantRoot {
		t.Fatalf("GET / with launch cookie = %d, want %d", indexResp.StatusCode, wantRoot)
	}

	// Reusing the spent ticket without the cookie is rejected.
	again, err := noRedirect.Get(u)
	if err != nil {
		t.Fatal(err)
	}
	again.Body.Close()
	if again.StatusCode != http.StatusForbidden {
		t.Fatalf("reused ticket = %d, want 403", again.StatusCode)
	}

	// The granted cookie authenticates native API calls.
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, "http://"+r.RT.Addr()+"/api/models", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.AddCookie(launchCookie)
	apiResp, err := testClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	apiResp.Body.Close()
	if apiResp.StatusCode != http.StatusOK {
		t.Fatalf("GET /api/models with launch cookie = %d, want 200", apiResp.StatusCode)
	}
}
