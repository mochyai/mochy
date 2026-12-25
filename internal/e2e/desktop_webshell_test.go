//go:build e2e

package e2e

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/machine/domain"
	"github.com/mochyai/mochy/internal/testkit/fakeoai"
)

// Desktop launched with --headless --mode=web connects its embedded remote
// executor to the configured server, opens no local HTTP server port, runs
// exec_command tool calls through the server, and exits cleanly on SIGINT.
func TestDesktopWebShellHeadlessRemoteExecutor(t *testing.T) {
	t.Parallel()
	if !supported() {
		t.Skip("desktop is built for darwin and linux only")
	}

	dir := t.TempDir()
	srv := startServer(t, "server", "sqlite:"+filepath.Join(dir, "srv-state"), filepath.Join(dir, "srv-state"), machinesConfig(t, 5)...)

	// Pair a fresh Ed25519 key against the real server.
	pub, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	var start struct {
		PairID string `json:"pair_id"`
		Code   string `json:"code"`
	}
	srv.call(http.MethodPost, "/api/machine/v1/pair/start", map[string]any{"public_key": []byte(pub), "hostname": "desktop-e2e"}, http.StatusOK, &start)
	srv.call(http.MethodPost, "/api/v1/machines/pair/confirm", map[string]any{"code": start.Code, "name": "desktop-e2e"}, http.StatusOK, nil)
	var fin struct {
		MachineID string `json:"machine_id"`
	}
	sig := ed25519.Sign(key, domain.PairSigningBytes(domain.PairingID(start.PairID), domain.PairActionFinalize))
	srv.call(http.MethodPost, "/api/machine/v1/pair/finalize", map[string]any{"pair_id": start.PairID, "sig": sig}, http.StatusOK, &fin)

	// Seed desktop stateDir with shell.json and pairings/key-<machineID>.
	deskState := filepath.Join(dir, "desktop-state")
	deskHome := filepath.Join(dir, "desktop-home")
	pairDir := filepath.Join(deskState, "pairings")
	for _, d := range []string{deskState, deskHome, pairDir} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	keyFile := "key-" + fin.MachineID
	if err := os.WriteFile(filepath.Join(pairDir, keyFile), key.Seed(), 0o600); err != nil {
		t.Fatal(err)
	}
	serverURL := "http://" + srv.addr()
	shellCfg, err := json.Marshal(map[string]any{
		"mode":             "web",
		"web_url":          serverURL,
		"executor_enabled": true,
		"pairings": map[string]any{
			serverURL: map[string]any{
				"machine_id": fin.MachineID,
				"name":       "desktop-e2e",
				"key_file":   keyFile,
			},
		},
		"auto_pair_prompted": map[string]bool{serverURL: true},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(deskState, "shell.json"), shellCfg, 0o600); err != nil {
		t.Fatal(err)
	}

	p := spawn(t, "desktop-web", bins.desktop,
		"--state-dir", deskState,
		"--headless",
		"--mode", "web",
		"--web-url", serverURL,
	)
	p.cmd.Env = append(withoutEnv(os.Environ(), "HOME", "ZDOTDIR"), "HOME="+deskHome)
	p.begin()

	eventually(t, "desktop remote executor online", func() bool {
		return srv.online(fin.MachineID) && srv.holds(fin.MachineID)
	})
	if strings.Contains(p.logs(), "desktop: listening on ") {
		t.Fatalf("web-shell mode opened a local listener:\n%s", p.logs())
	}

	up := fakeoai.New(t,
		fakeoai.Reply{ToolCalls: []fakeoai.ToolCall{{ID: "call_sw", Name: "Environment", Arguments: useOnce(fin.MachineID)}}},
		fakeoai.Reply{ToolCalls: []fakeoai.ToolCall{{ID: "call_exec", Name: "exec_command", Arguments: `{"cmd":"echo webshell-$((3*14))"}`}}},
		fakeoai.Text("webshell ok"),
	)
	preset := srv.configure(up, "shell")
	adm := srv.newTree(preset, "run on desktop remote executor")
	es := srv.follow(adm, "").toEnd(t)
	if end := es[len(es)-1]; end.Type != "RUN_FINISHED" {
		t.Fatalf("run ended with %s after %s", end.Raw, types(es))
	}
	if got := text(es); got != "webshell ok" {
		t.Fatalf("final text = %q, want webshell ok", got)
	}
	reqs := up.Requests()
	if len(reqs) != 3 {
		t.Fatalf("upstream calls = %d, want 3", len(reqs))
	}
	if !strings.Contains(string(reqs[2].Body), "webshell-42") {
		t.Fatalf("round 3 lacks remote exec output: %s", reqs[2].Body)
	}

	p.terminate()
	select {
	case <-p.exited:
		if p.err != nil {
			t.Fatalf("desktop-web exit error = %v\n%s", p.err, p.logs())
		}
	case <-time.After(15 * time.Second):
		t.Fatalf("desktop-web did not exit cleanly\n%s", p.logs())
	}
}

// Desktop launched with --headless (without --mode=web) preserves the local
// headless desktop server behavior even on a brand-new state directory.
func TestDesktopHeadlessDefaultPreservesLocalMode(t *testing.T) {
	t.Parallel()
	if !supported() {
		t.Skip("desktop is built for darwin and linux only")
	}
	stateDir := filepath.Join(t.TempDir(), "fresh-state")
	d := startDesktop(t, stateDir)
	var caps struct {
		Form string `json:"form"`
	}
	d.call(http.MethodGet, "/capabilities", nil, http.StatusOK, &caps)
	if caps.Form != "desktop" {
		t.Fatalf("capabilities form = %q, want desktop", caps.Form)
	}
	d.terminate()
}
