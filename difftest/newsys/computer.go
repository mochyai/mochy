package newsys

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// computer is the server's mochy client on a temp MOCHY_HOME, reaching its
// server through the harness proxy.
type computer struct {
	id      string
	proxy   *Proxy
	home    string
	workDir string
	log     string
	cmd     *exec.Cmd
	done    chan struct{}
}

// pairComputer pairs through the daemon's pairing routes and the device
// route the web page approves on, as the user's two sides would.
func pairComputer(ctx context.Context, s *server, bin, dir string) (*computer, error) {
	return pairAt(ctx, s.base(), s.token, bin, dir)
}

// Computer is a paired new-server client (a user machine) another package can
// drive, as the load harness does.
type Computer struct{ c *computer }

// PairComputer pairs a computer with the server at api (its /api root) and
// starts client on it, as StartComputer does for a scenario. token is the
// server's launch token.
func PairComputer(ctx context.Context, api, token, client, dir string) (*Computer, error) {
	c, err := pairAt(ctx, api, token, client, dir)
	if err != nil {
		return nil, err
	}
	return &Computer{c}, nil
}

// ID is the paired machine's id.
func (c *Computer) ID() string { return c.c.id }

// Stop stops the client as Ctrl-C would.
func (c *Computer) Stop() { c.c.stop() }

// pairAt is pairComputer over an explicit API root and launch token.
func pairAt(ctx context.Context, api, token, bin, dir string) (*computer, error) {
	pub, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return nil, err
	}
	var start struct {
		PairID string `json:"pair_id"`
		Code   string `json:"code"`
	}
	if err := post(ctx, api, token, "/machine/v1/pair/start", map[string]any{"public_key": []byte(pub),
		"hostname": "difftest", "os": runtime.GOOS, "arch": runtime.GOARCH, "client_version": "difftest"}, &start); err != nil {
		return nil, err
	}
	if err := post(ctx, api, token, "/machines/pair/confirm", map[string]any{"code": start.Code, "name": "difftest"}, nil); err != nil {
		return nil, err
	}
	var fin struct {
		MachineID string `json:"machine_id"`
	}
	sig := ed25519.Sign(key, pairMessage(start.PairID, "finalize"))
	if err := post(ctx, api, token, "/machine/v1/pair/finalize", map[string]any{"pair_id": start.PairID, "sig": sig}, &fin); err != nil {
		return nil, err
	}
	u, err := url.Parse(api)
	if err != nil {
		return nil, err
	}
	p, err := NewProxy(u.Host)
	if err != nil {
		return nil, err
	}
	c := &computer{id: fin.MachineID, proxy: p, home: filepath.Join(dir, "home"), workDir: filepath.Join(dir, "work"), done: make(chan struct{})}
	if err := c.start(bin, key); err != nil {
		p.Close()
		return nil, err
	}
	return c, nil
}

// pairMessage is what the daemon signs: a context and length-prefixed parts.
func pairMessage(pairID, action string) []byte {
	var b bytes.Buffer
	b.WriteString("mochy-pair-v1")
	for _, part := range []string{pairID, action} {
		fmt.Fprintf(&b, "\x00%d:", len(part))
		b.WriteString(part)
	}
	return b.Bytes()
}

func (c *computer) start(bin string, key ed25519.PrivateKey) error {
	for _, d := range []string{c.home, c.workDir} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			return err
		}
	}
	cfg, _ := json.Marshal(map[string]string{"server": "http://" + c.proxy.Addr(), "machine_id": c.id, "key_file": "key-difftest"})
	if err := os.WriteFile(filepath.Join(c.home, "config.json"), cfg, 0o600); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(c.home, "key-difftest"), key.Seed(), 0o600); err != nil {
		return err
	}
	c.log = filepath.Join(c.home, "client.log")
	logFile, err := os.Create(c.log)
	if err != nil {
		return err
	}
	c.cmd = exec.Command(bin, "run", "--workdir", c.workDir)
	// Pin the reported shell rather than inheriting the host's.
	c.cmd.Env = append(cleanEnv(), "MOCHY_HOME="+c.home, "SHELL=/bin/sh")
	c.cmd.Stdout, c.cmd.Stderr = logFile, logFile
	if err := c.cmd.Start(); err != nil {
		logFile.Close()
		return err
	}
	go func() { _ = c.cmd.Wait(); logFile.Close(); close(c.done) }()
	return nil
}

// stop interrupts the client as Ctrl-C would, then kills it after 10s.
func (c *computer) stop() {
	c.proxy.Close()
	select {
	case <-c.done:
		return
	default:
	}
	_ = c.cmd.Process.Signal(os.Interrupt)
	select {
	case <-c.done:
	case <-time.After(10 * time.Second):
		_ = c.cmd.Process.Kill()
		<-c.done
	}
}

// fact reads one computer fact for a Check. The client's spooled outputs
// are its process records.
func (c *computer) fact(what, arg string) any {
	switch what {
	case "alive":
		raw, err := os.ReadFile(filepath.Join(c.workDir, arg))
		if err != nil {
			return "no pid file"
		}
		pid, err := strconv.Atoi(strings.TrimSpace(string(raw)))
		if err != nil {
			return "bad pid file"
		}
		return syscall.Kill(pid, 0) == nil
	case "spools":
		recs, _ := filepath.Glob(filepath.Join(c.home, "exec", "worlds", "*", "procs", "*"))
		return len(recs)
	case "log":
		raw, _ := os.ReadFile(c.log)
		return strings.Contains(string(raw), arg)
	}
	return "unknown fact " + what
}

// post sends an authenticated JSON request under api.
func post(ctx context.Context, api, token, path string, in, out any) error {
	body, err := json.Marshal(in)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, api+path, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	if resp.StatusCode/100 != 2 {
		return fmt.Errorf("newsys: POST %s: %d %s", path, resp.StatusCode, raw)
	}
	if out == nil {
		return nil
	}
	return json.Unmarshal(raw, out)
}
