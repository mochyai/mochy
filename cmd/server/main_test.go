package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/store/storetest/matrix"
)

// childEnv makes the test binary run main instead of the tests, so the
// smoke test drives a real process and real signals.
const childEnv = "MOCHY_SERVER_SMOKE_CHILD"

func TestMain(m *testing.M) {
	if os.Getenv(childEnv) == "1" {
		os.Exit(run(context.Background(), os.Args[1:], os.Getenv, os.Stdout, os.Stderr))
	}
	os.Exit(m.Run())
}

func TestSmokeSQLite(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	smoke(t, "sqlite:"+filepath.Join(dir, "db"), dir, smokeRun{checkDefaultProbeWindow: true})
}

func TestSmokePostgres(t *testing.T) {
	t.Parallel()
	smoke(t, matrix.PGDatabase(t), t.TempDir(), smokeRun{checkDefaultProbeWindow: true})
}

// smokeRun is what a smoke case adds to the plain boot: arguments and
// environment, the startup summary's expected lines and a step run while
// the server serves, given its address and launch token.
type smokeRun struct {
	args, env, logged       []string
	wantWebSearch           bool
	checkDefaultProbeWindow bool
	step                    func(t *testing.T, base, token string)
}

// TestSmokeBuiltinPassword drives a real server process configured with
// MOCHY_PASSWORD on a non-loopback listener: no launch token is emitted or
// planted, /api/capabilities advertises identity "builtin", password login
// issues mochy_session for the admin owner, logout revokes it, and the
// password never reaches stdout, stderr, or the log file.
func TestSmokeBuiltinPassword(t *testing.T) {
	t.Parallel()
	const pw = "test-smoke-pass"
	dir := t.TempDir()
	web := filepath.Join(dir, "web")
	if err := os.MkdirAll(web, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(web, "index.html"), []byte("<html>app</html>"), 0o600); err != nil {
		t.Fatal(err)
	}
	logPath := filepath.Join(dir, "server.log")
	cmd := exec.Command(os.Args[0], "--dsn", "sqlite:"+filepath.Join(dir, "db"),
		"--state-dir", filepath.Join(dir, "state"), "--listen", "0.0.0.0:0",
		"--frontend-dir", web, "--log-file", logPath)
	cmd.Env = append(os.Environ(), childEnv+"=1", "MOCHY_DRAIN_PROBE_DELAY=0s", PasswordEnv+"="+pw)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	exited := make(chan error, 1)
	done := false
	stop := func() {
		if !done {
			_ = cmd.Process.Kill()
			<-exited
			done = true
		}
	}
	t.Cleanup(stop)
	lines := make(chan string, 1)
	go func() {
		sc := bufio.NewScanner(out)
		if sc.Scan() {
			lines <- sc.Text()
		}
		_, _ = io.Copy(io.Discard, out)
		exited <- cmd.Wait()
	}()

	var rawLine string
	var a announcement
	select {
	case rawLine = <-lines:
		if err := json.Unmarshal([]byte(rawLine), &a); err != nil {
			t.Fatalf("announcement %q: %v", rawLine, err)
		}
	case err := <-exited:
		done = true
		t.Fatalf("server exited before serving: %v\n%s", err, stderr.String())
	case <-time.After(60 * time.Second):
		stop()
		t.Fatalf("no announcement\n%s", stderr.String())
	}
	if a.Addr == "" || a.LaunchToken != "" {
		t.Fatalf("announcement %+v: want non-empty addr and empty launch_token", a)
	}
	_, port, err := net.SplitHostPort(a.Addr)
	if err != nil {
		t.Fatalf("split addr %q: %v", a.Addr, err)
	}
	base := "http://127.0.0.1:" + port

	// /api/capabilities is readable before login and reports identity="builtin".
	resp, err := testClient.Get(base + "/api/capabilities")
	if err != nil {
		t.Fatal(err)
	}
	var caps struct {
		Identity string `json:"identity"`
	}
	err = json.NewDecoder(resp.Body).Decode(&caps)
	resp.Body.Close()
	if err != nil || resp.StatusCode != http.StatusOK || caps.Identity != "builtin" {
		t.Fatalf("GET /api/capabilities = %d %+v (%v)", resp.StatusCode, caps, err)
	}

	// SPA routes do not plant a launch cookie when builtin auth is active.
	resp, err = testClient.Get(base + "/chat/abc")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK || len(resp.Cookies()) != 0 {
		t.Fatalf("GET /chat/abc = %d cookies %v, want 200 and no cookies", resp.StatusCode, resp.Cookies())
	}

	if code := get(t, base+"/api/auth/userinfo"); code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated /api/auth/userinfo = %d, want 401", code)
	}

	// Wrong password fails with 401; right password issues mochy_session.
	badResp, err := testClient.Post(base+"/api/auth/login", "application/json", strings.NewReader(`{"password":"wrong"}`))
	if err != nil {
		t.Fatal(err)
	}
	badResp.Body.Close()
	if badResp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("wrong password = %d, want 401", badResp.StatusCode)
	}

	loginResp, err := testClient.Post(base+"/api/auth/login", "application/json", strings.NewReader(`{"password":"`+pw+`"}`))
	if err != nil {
		t.Fatal(err)
	}
	loginResp.Body.Close()
	if loginResp.StatusCode != http.StatusOK || len(loginResp.Cookies()) != 1 {
		t.Fatalf("POST /api/auth/login = %d cookies %v", loginResp.StatusCode, loginResp.Cookies())
	}
	sessionCookie := loginResp.Cookies()[0]

	infoReq, err := http.NewRequest(http.MethodGet, base+"/api/auth/userinfo", nil)
	if err != nil {
		t.Fatal(err)
	}
	infoReq.AddCookie(sessionCookie)
	infoResp, err := testClient.Do(infoReq)
	if err != nil {
		t.Fatal(err)
	}
	var info struct {
		Sub     string `json:"sub"`
		Name    string `json:"name"`
		IsAdmin bool   `json:"is_admin"`
	}
	err = json.NewDecoder(infoResp.Body).Decode(&info)
	infoResp.Body.Close()
	if err != nil || infoResp.StatusCode != http.StatusOK || info.Sub == "" || info.Name != "Owner" || !info.IsAdmin {
		t.Fatalf("authenticated /api/auth/userinfo = %d %+v (%v)", infoResp.StatusCode, info, err)
	}

	logoutReq, err := http.NewRequest(http.MethodPost, base+"/api/auth/logout", nil)
	if err != nil {
		t.Fatal(err)
	}
	logoutReq.AddCookie(sessionCookie)
	logoutResp, err := testClient.Do(logoutReq)
	if err != nil {
		t.Fatal(err)
	}
	logoutResp.Body.Close()
	if logoutResp.StatusCode != http.StatusOK {
		t.Fatalf("POST /api/auth/logout = %d, want 200", logoutResp.StatusCode)
	}

	afterReq, err := http.NewRequest(http.MethodGet, base+"/api/auth/userinfo", nil)
	if err != nil {
		t.Fatal(err)
	}
	afterReq.AddCookie(sessionCookie)
	afterResp, err := testClient.Do(afterReq)
	if err != nil {
		t.Fatal(err)
	}
	afterResp.Body.Close()
	if afterResp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("post-logout /api/auth/userinfo = %d, want 401", afterResp.StatusCode)
	}

	if err := cmd.Process.Signal(syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	if err := <-exited; err != nil {
		done = true
		t.Fatalf("exit after SIGTERM: %v\n%s", err, stderr.String())
	}
	done = true
	logged, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(logged), "identity=builtin") {
		t.Errorf("log lacks identity=builtin:\n%s", logged)
	}
	for name, text := range map[string]string{"stdout": rawLine, "stderr": stderr.String(), "log": string(logged)} {
		if strings.Contains(text, pw) {
			t.Errorf("%s leaked MOCHY_PASSWORD", name)
		}
	}
}

// TestSmokeSearchCapability: a configured search backend is advertised to
// the frontend as web_search, not only registered as a tool.
func TestSmokeSearchCapability(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	smoke(t, "sqlite:"+filepath.Join(dir, "db"), dir, smokeRun{
		env:           []string{"MOCHY_SEARCH_BACKEND=firecrawl", "MOCHY_SEARCH_API_KEY=test"},
		wantWebSearch: true,
	})
}

// Enable each service on its own so a swapped or shared switch fails.
func TestSmokeMemoryAndPairing(t *testing.T) {
	t.Parallel()
	t.Run("memory", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		conf := writeFile(t, "memories:\n  enabled: true\n")
		smoke(t, "sqlite:"+filepath.Join(dir, "db"), dir, smokeRun{
			args:   []string{"-conf", conf},
			logged: []string{"memory=true", "pairing=false"},
			step: func(t *testing.T, base, token string) {
				var sections json.RawMessage
				call(t, http.MethodGet, base+"/api/memory/sections", token, "", nil, &sections)
			},
		})
	})
	t.Run("pairing", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		conf := writeFile(t, `server:
  base_url: http://127.0.0.1
machines:
  enabled: true
  allow_unauthenticated_loopback: true
`)
		smoke(t, "sqlite:"+filepath.Join(dir, "db"), dir, smokeRun{
			args:   []string{"-conf", conf},
			logged: []string{"memory=false", "pairing=true"},
			step: func(t *testing.T, base, token string) {
				var host struct{ Pairing bool }
				call(t, http.MethodGet, base+"/api/machines/host", token, "", nil, &host)
				if !host.Pairing {
					t.Error("host does not allow pairing")
				}
			},
		})
	})
}

// smoke boots the server, waits for /readyz 200, sends SIGTERM and expects
// exit code 0.
func smoke(t *testing.T, dsn, dir string, sr smokeRun) {
	t.Helper()
	web := filepath.Join(dir, "web")
	if err := os.MkdirAll(web, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(web, "index.html"), []byte("<html>app</html>"), 0o600); err != nil {
		t.Fatal(err)
	}
	logPath := filepath.Join(dir, "server.log")
	cmd := exec.Command(os.Args[0], append([]string{"--dsn", dsn, "--state-dir", filepath.Join(dir, "state"), "--listen", "127.0.0.1:0",
		"--frontend-dir", web, "--log-file", logPath}, sr.args...)...)
	// Core SQLite/PG smoke cases verify the default 5s probe window; feature-
	// wiring smoke cases zero the idle probe delay while keeping full SIGTERM
	// drain verification (just like TestSmokeBuiltinPassword).
	probeEnv := "MOCHY_DRAIN_PROBE_DELAY=0s"
	if sr.checkDefaultProbeWindow {
		probeEnv = "MOCHY_DRAIN_PROBE_DELAY="
	}
	cmd.Env = append(os.Environ(), childEnv+"=1", "MOCHY_DRAIN_GRACE=", "SERVER_SHUTDOWN_BUDGET=", probeEnv)
	cmd.Env = append(cmd.Env, sr.env...)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	exited := make(chan error, 1)
	var waitErr error
	done := false
	// stop kills the child if it still runs; stderr is safe to read after.
	stop := func() {
		if !done {
			_ = cmd.Process.Kill()
			waitErr, done = <-exited, true
		}
	}
	t.Cleanup(stop)
	lines := make(chan string, 1)
	go func() {
		sc := bufio.NewScanner(out)
		if sc.Scan() {
			lines <- sc.Text()
		}
		_, _ = io.Copy(io.Discard, out)
		exited <- cmd.Wait()
	}()

	var a announcement
	select {
	case line := <-lines:
		if err := json.Unmarshal([]byte(line), &a); err != nil {
			t.Fatalf("announcement %q: %v", line, err)
		}
	case waitErr = <-exited:
		done = true
		t.Fatalf("server exited before serving: %v\n%s", waitErr, stderr.String())
	case <-time.After(60 * time.Second):
		stop()
		t.Fatalf("no announcement\n%s", stderr.String())
	}
	if a.Addr == "" || a.LaunchToken == "" {
		t.Fatalf("announcement %+v is incomplete", a)
	}
	if code := get(t, "http://"+a.Addr+"/readyz"); code != http.StatusOK {
		t.Fatalf("/readyz = %d, want 200", code)
	}
	browser(t, "http://"+a.Addr)
	if sr.step != nil {
		sr.step(t, "http://"+a.Addr, a.LaunchToken)
	}

	sent := time.Now()
	if err := cmd.Process.Signal(syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	select {
	case waitErr = <-exited:
		done = true
		if waitErr != nil {
			t.Fatalf("exit after SIGTERM: %v\n%s", waitErr, stderr.String())
		}
	case <-time.After(60 * time.Second):
		stop()
		t.Fatalf("no exit after SIGTERM\n%s", stderr.String())
	}
	if sr.checkDefaultProbeWindow {
		if elapsed := time.Since(sent); elapsed < 5*time.Second {
			t.Errorf("server exited %s after SIGTERM, before the default 5s probe window ended", elapsed)
		}
	}
	if !strings.Contains(stderr.String(), "server: stopped: drained") {
		t.Errorf("stderr lacks the drained stop:\n%s", stderr.String())
	}
	// The startup summary names each part, in the file as on stderr.
	logged, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatal(err)
	}
	engine := "engine=sqlite"
	if strings.HasPrefix(dsn, "postgres") {
		engine = "engine=pg"
	}
	parts := sr.logged
	if parts == nil {
		parts = []string{"blob=localfs", "blob_public_url=false"}
	}
	webSearch := "web_search=false"
	if sr.wantWebSearch {
		webSearch = "web_search=true"
	}
	var summary string
	for line := range strings.Lines(string(logged)) {
		if strings.Contains(line, "server: serving") {
			summary = line
			break
		}
	}
	for _, want := range append([]string{"server: serving", engine, "identity=local", webSearch,
		"frontend=" + web, "log_file=" + logPath}, parts...) {
		if !strings.Contains(summary, want) {
			t.Errorf("startup summary lacks %q:\n%s", want, logged)
		}
	}
}

// browser walks the old frontend's way in: the page sets the launch
// cookie, which alone authenticates a same-origin /api call; /api/health
// reports the build version.
func browser(t *testing.T, base string) {
	t.Helper()
	resp, err := testClient.Get(base + "/chat/abc")
	if err != nil {
		t.Fatal(err)
	}
	page, err := io.ReadAll(resp.Body)
	resp.Body.Close()
	cs := resp.Cookies()
	if err != nil || resp.StatusCode != http.StatusOK || string(page) != "<html>app</html>" || len(cs) != 1 {
		t.Fatalf("GET /chat/abc = %d %q cookies %v (%v)", resp.StatusCode, page, cs, err)
	}
	if code := get(t, base+"/api/v1/nope"); code != http.StatusUnauthorized {
		t.Fatalf("/api without the cookie = %d, want 401", code)
	}
	req, err := http.NewRequest(http.MethodGet, base+"/api/v1/nope", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.AddCookie(cs[0])
	resp, err = testClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	var body map[string]string
	err = json.NewDecoder(resp.Body).Decode(&body)
	resp.Body.Close()
	if err != nil || resp.StatusCode != http.StatusNotFound || body["code"] != "NOT_FOUND" {
		t.Fatalf("/api with the cookie = %d %v (%v), want the JSON 404", resp.StatusCode, body, err)
	}
	resp, err = testClient.Get(base + "/api/health")
	if err != nil {
		t.Fatal(err)
	}
	var h struct{ Status, Version string }
	err = json.NewDecoder(resp.Body).Decode(&h)
	resp.Body.Close()
	if err != nil || resp.StatusCode != http.StatusOK || h.Status != "healthy" || h.Version != version {
		t.Fatalf("/api/health = %d %+v (%v), want 200 healthy %q", resp.StatusCode, h, err, version)
	}
}

func get(t *testing.T, url string) int {
	t.Helper()
	resp, err := testClient.Get(url)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	return resp.StatusCode
}

func TestRunExitCodes(t *testing.T) {
	dir := t.TempDir()
	tests := []struct {
		name string
		args []string
		want int
	}{
		{"usage error", []string{"--form=selfhost", "--state-dir", dir}, 2},
		{"bad section", []string{"--state-dir", dir, "--dsn", "sqlite:" + dir, "--log-format", "xml"}, 2},
		{"boot error", []string{"--state-dir", dir, "--dsn", "mysql://x"}, 1},
		{"non-loopback listen", []string{"--state-dir", dir, "--dsn", "sqlite:" + dir, "--listen", "0.0.0.0:0"}, 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			got := run(t.Context(), tt.args, func(string) string { return "" }, &stdout, &stderr)
			if got != tt.want {
				t.Errorf("exit = %d, want %d\n%s", got, tt.want, stderr.String())
			}
			if stdout.Len() != 0 {
				t.Errorf("stdout = %q, want nothing before serving", stdout.String())
			}
		})
	}
}

// A listen address that is already taken is a boot failure past the config
// (exit 1, as the old server exited): the store opened, nothing is announced
// on stdout, and the error names the address.
func TestRunPortInUse(t *testing.T) {
	dir := t.TempDir()
	taken, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer taken.Close()
	addr := taken.Addr().String()
	var stdout, stderr bytes.Buffer
	args := []string{"--state-dir", dir, "--dsn", "sqlite:" + filepath.Join(dir, "db"), "--listen", addr}
	if got := run(t.Context(), args, func(string) string { return "" }, &stdout, &stderr); got != 1 {
		t.Fatalf("exit = %d, want 1\n%s", got, stderr.String())
	}
	if !strings.Contains(stderr.String(), addr) || !strings.Contains(stderr.String(), "address already in use") {
		t.Errorf("stderr does not name %s as in use:\n%s", addr, stderr.String())
	}
	if stdout.Len() != 0 {
		t.Errorf("stdout = %q, want nothing before serving", stdout.String())
	}
}

func TestRunWeakLaunchToken(t *testing.T) {
	dir := t.TempDir()
	getenv := func(k string) string {
		if k == LaunchTokenEnv {
			return "short"
		}
		return ""
	}
	var stdout, stderr bytes.Buffer
	if got := run(t.Context(), []string{"--state-dir", dir, "--dsn", "sqlite:" + dir}, getenv, &stdout, &stderr); got != 2 {
		t.Fatalf("exit = %d, want 2\n%s", got, stderr.String())
	}
	if !strings.Contains(stderr.String(), LaunchTokenEnv) {
		t.Errorf("stderr %q does not name %s", stderr.String(), LaunchTokenEnv)
	}
}

// Logs go to stderr and, with a log file, to the file too, at the
// configured level: a boot that fails after the config loaded leaves its
// warnings and its error in both; stdout stays for the announcement.
func TestRunLogsToFile(t *testing.T) {
	dir := t.TempDir()
	logPath := filepath.Join(dir, "logs", "server.log")
	for _, tt := range []struct {
		level     string
		wantWarns bool
	}{{"info", true}, {"error", false}, {"loud", true}} {
		_ = os.Remove(logPath)
		var stdout, stderr bytes.Buffer
		args := []string{"--state-dir", dir, "--dsn", "sqlite:" + dir, "--listen", "0.0.0.0:0",
			"--search-backend", "brave", "--log-file", logPath, "--log-level", tt.level}
		if got := run(t.Context(), args, func(string) string { return "" }, &stdout, &stderr); got != 1 {
			t.Fatalf("exit = %d, want 1\n%s", got, stderr.String())
		}
		b, err := os.ReadFile(logPath)
		if err != nil {
			t.Fatal(err)
		}
		file := string(b)
		for _, out := range []string{file, stderr.String()} {
			if !strings.Contains(out, "level=ERROR") || !strings.Contains(out, "not loopback") {
				t.Errorf("level %s: no boot error in\n%s", tt.level, out)
			}
			if got := strings.Contains(out, "unknown log level"); got != (tt.level == "loud") {
				t.Errorf("level %s: unknown-level warning logged %v\n%s", tt.level, got, out)
			}
			if got := strings.Contains(out, "web search backend"); got != tt.wantWarns {
				t.Errorf("level %s: disabled warning logged %v, want %v\n%s", tt.level, got, tt.wantWarns, out)
			}
		}
		if stdout.Len() != 0 {
			t.Errorf("stdout = %q", stdout.String())
		}
	}
}

// Negative log file limits do not stop the start: the boot gets past the
// config (exit 1 at the non-loopback listen, not 2) and the file is written.
func TestRunNegativeLogLimits(t *testing.T) {
	dir := t.TempDir()
	logPath := filepath.Join(dir, "server.log")
	var stdout, stderr bytes.Buffer
	args := []string{"--state-dir", dir, "--dsn", "sqlite:" + dir, "--listen", "0.0.0.0:0",
		"--log-file", logPath, "--log-max-size=-1", "--log-max-backups=-1", "--log-max-age=-1"}
	if got := run(t.Context(), args, func(string) string { return "" }, &stdout, &stderr); got != 1 {
		t.Fatalf("exit = %d, want 1\n%s", got, stderr.String())
	}
	if b, err := os.ReadFile(logPath); err != nil || !strings.Contains(string(b), "not loopback") {
		t.Fatalf("log file %q, %v", b, err)
	}
}
