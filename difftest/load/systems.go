package load

import (
	"encoding/json"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// model is the one model the test channel lists.
const model = "difftest-model"

// key is the fixed 64-hex MOCHY_ROOT_KEY the server needs.
const key = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"

// channel is the eino block pointing the test channel at this run's upstream.
func channel(upstream string) map[string]any {
	return map[string]any{"default_model": model, "channels": []any{map[string]any{
		"id": "difftest", "name": "difftest", "format": "openai", "base_url": upstream, "api_key": "x",
		"models": []any{map[string]any{"id": model}}}}}
}

// startNew runs the server as newsys does and reads its announcement.
func startNew(bin, dir, dsn, upstream string) (*proc, error) {
	return startNewEnv(bin, dir, dsn, upstream)
}

// startNewMachines is startNew with user machines on, as newsys starts the
// server a paired computer connects to.
func startNewMachines(bin, dir, dsn, upstream string) (*proc, error) {
	return startNewDeploy(bin, dir, dsn, upstream, true)
}

// startNewEnv is startNew with more environment for the server, such as the
// launch token two instances share.
func startNewEnv(bin, dir, dsn, upstream string, env ...string) (*proc, error) {
	return startNewDeploy(bin, dir, dsn, upstream, false, env...)
}

// startNewDeploy is startNewEnv plus the machines block a computer pairs
// against.
func startNewDeploy(bin, dir, dsn, upstream string, machines bool, env ...string) (*proc, error) {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	path := filepath.Join(dir, "deploy.json")
	cfg := map[string]any{
		"eino":   channel(upstream),
		"titles": map[string]any{"enabled": false},
	}
	if machines {
		// As newsys: computers pair and connect with auth off, as the one
		// local user, on a loopback server.
		cfg["server"] = map[string]any{"base_url": "http://127.0.0.1"}
		cfg["machines"] = map[string]any{"enabled": true, "allow_unauthenticated_loopback": true}
	}
	if err := writeJSON(path, cfg); err != nil {
		return nil, err
	}
	args := []string{"--form=single", "--dsn", dsn, "--state-dir", filepath.Join(dir, "state"),
		"--listen", "127.0.0.1:0", "--deploy-config", path}
	var pprofAddr string
	if profiling() {
		port, err := freePort()
		if err != nil {
			return nil, err
		}
		pprofAddr = "127.0.0.1:" + strconv.Itoa(port)
		args = append(args, "--pprof-addr", pprofAddr)
	}
	cmd := exec.Command(bin, args...)
	cmd.Dir = dir
	cmd.Env = append(append(cleanEnv(), "MOCHY_ROOT_KEY="+key), env...)
	ann := make(chan [2]string, 1)
	p, err := start(cmd, filepath.Join(dir, "server.log"), func(line string) bool {
		var a struct {
			Addr        string `json:"addr"`
			LaunchToken string `json:"launch_token"`
		}
		if json.Unmarshal([]byte(line), &a) != nil || a.Addr == "" {
			return false
		}
		ann <- [2]string{a.Addr, a.LaunchToken}
		return true
	})
	if err != nil {
		return nil, err
	}
	select {
	case a := <-ann:
		p.api, p.token, p.pprof = "http://"+a[0]+"/api", a[1], pprofAddr
	case <-p.done:
	case <-time.After(90 * time.Second):
	}
	if p.api == "" {
		p.stop(time.Second)
		return nil, errNoAnnouncement
	}
	return p, p.ready(90 * time.Second)
}

// cleanEnv drops what either server reads from the environment, so the
// harness's own cannot change what a server does.
func cleanEnv() []string {
	prefixes := []string{"MOCHY_", "MACHINES_", "RUNNER_", "CLIENT_EXECUTOR_", "OIDC_", "WEB_", "LOG_", "SERVER_", "STORAGE_", "MEMORY_"}
	var out []string
	for _, kv := range os.Environ() {
		k, _, _ := strings.Cut(kv, "=")
		drop := strings.HasSuffix(strings.ToLower(k), "_proxy") || k == "DATABASE_DSN" || k == "SKILLS_DIRS" ||
			k == "DEEPSEEK_API_KEY" || k == "PROVIDER_ENCRYPTION_KEY"
		for _, p := range prefixes {
			drop = drop || strings.HasPrefix(k, p)
		}
		if !drop {
			out = append(out, kv)
		}
	}
	return out
}

func writeJSON(path string, v any) error {
	raw, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, raw, 0o600)
}

func freePort() (int, error) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return 0, err
	}
	defer ln.Close()
	return ln.Addr().(*net.TCPAddr).Port, nil
}
