//go:build e2e

package e2e

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/machine/domain"
)

// machinesConfig turns on user machines for a loopback server, as the old
// machines section with allow_unauthenticated_loopback did. grace is the
// pending grace in seconds: a disconnect is offline after it.
func machinesConfig(t *testing.T, grace int) []string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "deploy.json")
	cfg := fmt.Sprintf(`{"server":{"base_url":"http://127.0.0.1"},"machines":{"enabled":true,"allow_unauthenticated_loopback":true,"pending_grace_seconds":%d}}`, grace)
	if err := os.WriteFile(path, []byte(cfg), 0o600); err != nil {
		t.Fatal(err)
	}
	return []string{"--deploy-config", path}
}

// netProxy is the computer's network: it forwards to one server, can be
// pointed at another, and can cut every connection.
type netProxy struct {
	ln     net.Listener
	mu     sync.Mutex
	target string
	down   bool
	gen    uint64
	conns  map[net.Conn]bool
}

func newNetProxy(t *testing.T, target string) *netProxy {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	p := &netProxy{ln: ln, target: target, conns: map[net.Conn]bool{}}
	t.Cleanup(func() { p.offline(); ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go p.serve(c)
		}
	}()
	return p
}

func (p *netProxy) serve(c net.Conn) {
	p.mu.Lock()
	down, target, gen := p.down, p.target, p.gen
	p.mu.Unlock()
	if down {
		c.Close()
		return
	}
	up, err := net.Dial("tcp", target)
	if err != nil {
		c.Close()
		return
	}
	p.mu.Lock()
	if p.down || p.gen != gen {
		p.mu.Unlock()
		up.Close()
		c.Close()
		return
	}
	p.conns[c], p.conns[up] = true, true
	p.mu.Unlock()
	go func() { _, _ = io.Copy(up, c); up.Close() }()
	_, _ = io.Copy(c, up)
	c.Close()
}

func (p *netProxy) offline() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.down = true
	p.gen++
	for c := range p.conns {
		c.Close()
	}
	p.conns = map[net.Conn]bool{}
}

// cut drops every connection and lets new ones through, as a network
// change does.
func (p *netProxy) cut() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.gen++
	for c := range p.conns {
		c.Close()
	}
	p.conns = map[net.Conn]bool{}
}

func (p *netProxy) online(target string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.down, p.target = false, target
}

// computer is a real mochy client on its own MOCHY_HOME, paired to the
// servers' store and reaching them through its proxy.
type computer struct {
	t       *testing.T
	id      string
	home    string
	workDir string
	proxy   *netProxy
	key     ed25519.PrivateKey
	cmd     *exec.Cmd
	done    chan struct{}
	log     *bytes.Buffer
	logMu   *sync.Mutex
}

// pairComputer pairs a fresh key through s, as the daemon and the web user
// would, and returns the computer, not yet running.
func pairComputer(t *testing.T, s *proc) *computer {
	t.Helper()
	pub, key, _ := ed25519.GenerateKey(rand.Reader)
	var start struct {
		PairID string `json:"pair_id"`
		Code   string `json:"code"`
	}
	s.call(http.MethodPost, "/api/machine/v1/pair/start", map[string]any{"public_key": []byte(pub), "hostname": "e2e"}, http.StatusOK, &start)
	s.call(http.MethodPost, "/api/machines/pair/confirm", map[string]any{"code": start.Code, "name": "e2e"}, http.StatusOK, nil)
	var fin struct {
		MachineID string `json:"machine_id"`
	}
	sig := ed25519.Sign(key, domain.PairSigningBytes(domain.PairingID(start.PairID), domain.PairActionFinalize))
	s.call(http.MethodPost, "/api/machine/v1/pair/finalize", map[string]any{"pair_id": start.PairID, "sig": sig}, http.StatusOK, &fin)
	dir := t.TempDir()
	c := &computer{t: t, id: fin.MachineID, home: filepath.Join(dir, "home"), workDir: filepath.Join(dir, "work"),
		proxy: newNetProxy(t, s.addr()), key: key, log: &bytes.Buffer{}, logMu: &sync.Mutex{}}
	t.Cleanup(func() { checkLogs(t, "mochy", c.logs()) })
	for _, d := range []string{c.home, c.workDir} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	cfg, _ := json.Marshal(map[string]string{"server": "http://" + c.proxy.ln.Addr().String(), "machine_id": c.id, "key_file": "key-e2e"})
	if err := os.WriteFile(filepath.Join(c.home, "config.json"), cfg, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(c.home, "key-e2e"), key.Seed(), 0o600); err != nil {
		t.Fatal(err)
	}
	return c
}

func (c *computer) Write(b []byte) (int, error) {
	c.logMu.Lock()
	defer c.logMu.Unlock()
	return c.log.Write(b)
}

func (c *computer) logs() string {
	c.logMu.Lock()
	defer c.logMu.Unlock()
	return c.log.String()
}

// start runs the client; t's end stops it as Ctrl-C would.
func (c *computer) start() {
	c.t.Helper()
	c.cmd = exec.Command(bins.mochy, "run", "--workdir", c.workDir)
	// Isolate HOME/ZDOTDIR on the child process so login-env and interactive
	// terminal shells never source personal shell dotfiles.
	c.cmd.Env = append(withoutEnv(os.Environ(), "HOME", "ZDOTDIR"), "HOME="+c.home, "MOCHY_HOME="+c.home)
	c.cmd.Stdout, c.cmd.Stderr = c, c
	if err := c.cmd.Start(); err != nil {
		c.t.Fatal(err)
	}
	c.done = make(chan struct{})
	done := c.done
	go func() { _ = c.cmd.Wait(); close(done) }()
	c.t.Cleanup(c.stop)
}

// stop interrupts the client and waits for it to exit.
func (c *computer) stop() {
	select {
	case <-c.done:
		return
	default:
	}
	_ = c.cmd.Process.Signal(os.Interrupt)
	select {
	case <-c.done:
	case <-time.After(20 * time.Second):
		_ = c.cmd.Process.Kill()
		<-c.done
	}
}

func (c *computer) path(name string) string { return filepath.Join(c.workDir, name) }

func (c *computer) alive(pidFile string) bool {
	raw, err := os.ReadFile(c.path(pidFile))
	if err != nil {
		return false
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(raw)))
	return err == nil && syscall.Kill(pid, 0) == nil
}

// records counts the client's process records (its spooled outputs).
func (c *computer) records() int {
	recs, _ := filepath.Glob(filepath.Join(c.home, "exec", "worlds", "*", "procs", "*"))
	return len(recs)
}

func (p *proc) addr() string {
	return strings.TrimPrefix(p.client.base, "http://")
}

func (p *proc) online(id string) bool {
	var out struct {
		Machines []struct {
			ID     string `json:"id"`
			Online bool   `json:"online"`
		} `json:"machines"`
	}
	p.call(http.MethodGet, "/api/machines", nil, http.StatusOK, &out)
	for _, m := range out.Machines {
		if m.ID == id {
			return m.Online
		}
	}
	return false
}

// holds reports whether this server has taken the computer's connection: it
// logs that only after the holder key is held here. online cannot say so:
// the list reads the shared database, so a computer that has left the
// previous server stays online until that server sees its socket end.
func (p *proc) holds(id string) bool {
	return strings.Contains(p.logs(), `msg="machine: connected" machine_id=`+id+" ")
}

// useOnce is the model's first round on a computer: it focuses the
// machine.
func useOnce(machine string) string {
	return jsonArgs(map[string]any{"action": "switch", "environment_id": machine})
}

// cancelTask cancels a background task on branch's tree.
func (p *proc) cancelTask(branch, id string) {
	p.call(http.MethodPost, fmt.Sprintf("/api/trees/%s/tasks/%s/cancel", p.treeOf(branch), id), nil, http.StatusOK, nil)
}
