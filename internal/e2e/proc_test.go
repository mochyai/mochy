//go:build e2e

package e2e

import (
	"bufio"
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

// bootTimeout bounds a boot; -race binaries over PostgreSQL need the room.
const bootTimeout = 90 * time.Second

// proc is one running binary and the client bound to its launch.
type proc struct {
	t      *testing.T
	name   string
	cmd    *exec.Cmd
	stdout io.Reader
	exited chan struct{}
	err    error // valid after exited is closed

	mu     sync.Mutex
	stderr strings.Builder
	// dsn is the store a server was started on.
	dsn string

	*client
}

// rootKey is shared by every server of a test, so processes over one
// store can open each other's sealed channel keys.
const rootKey = "e2e-root-key"

// startServer runs the server binary over dsn with its own state dir;
// extra are further flags. Background title summarization is disabled by
// default so existing tests asserting exact upstream call counts stay
// deterministic; use startServerWithTitles to exercise the default-on flow.
func startServer(t *testing.T, name, dsn, stateDir string, extra ...string) *proc {
	t.Helper()
	return startServerBin(t, bins.server, name, dsn, stateDir, extra...)
}

// startServerWithTitles runs the server binary with its real default title
// summarization configuration (MOCHY_TITLE_SUMMARY unset -> enabled).
func startServerWithTitles(t *testing.T, name, dsn, stateDir string, extra ...string) *proc {
	t.Helper()
	return startServerWithEnv(t, bins.server, name, dsn, stateDir, false, extra...)
}

// startServerBin is startServer with another build of the server.
func startServerBin(t *testing.T, bin, name, dsn, stateDir string, extra ...string) *proc {
	t.Helper()
	return startServerWithEnv(t, bin, name, dsn, stateDir, true, extra...)
}

func startServerWithEnv(t *testing.T, bin, name, dsn, stateDir string, disableTitles bool, extra ...string) *proc {
	t.Helper()
	args := append([]string{"--dsn", dsn, "--state-dir", stateDir, "--listen", "127.0.0.1:0"}, extra...)
	p := spawn(t, name, bin, args...)
	p.dsn = dsn
	env := append(withoutEnv(os.Environ(), "MOCHY_TITLE_SUMMARY"), "MOCHY_ROOT_KEY="+rootKey)
	if disableTitles {
		env = append(env, "MOCHY_TITLE_SUMMARY=off")
	}
	p.cmd.Env = env
	p.begin()
	line := make(chan string, 1)
	go func() {
		sc := bufio.NewScanner(p.stdout)
		if sc.Scan() {
			line <- sc.Text()
		}
		_, _ = io.Copy(io.Discard, p.stdout)
	}()
	var a struct {
		Addr        string `json:"addr"`
		LaunchToken string `json:"launch_token"`
	}
	select {
	case l := <-line:
		if err := json.Unmarshal([]byte(l), &a); err != nil {
			t.Fatalf("%s: announcement %q: %v", name, l, err)
		}
	case <-p.exited:
		t.Fatalf("%s exited before serving: %v\n%s", name, p.err, p.logs())
	case <-time.After(bootTimeout):
		t.Fatalf("%s: no announcement\n%s", name, p.logs())
	}
	p.client = newClient(t, a.Addr, a.LaunchToken)
	return p
}

// desktopToken is the launch token every e2e desktop is given; desktop
// keeps its token in memory, so the test supplies it.
const desktopToken = "e2e-desktop-launch-token-0123456789"

// startDesktop runs the desktop binary over stateDir, without windows.
// Desktop announces "listening on <addr>" on stderr only.
func startDesktop(t *testing.T, stateDir string) *proc {
	t.Helper()
	return startDesktopWithEnv(t, stateDir, true)
}

// startDesktopInHome runs the desktop binary with an isolated HOME (and no
// ZDOTDIR) in the child environment so parallel tests never mutate process env
// or source personal shell profiles.
func startDesktopInHome(t *testing.T, stateDir, home string) *proc {
	t.Helper()
	return startDesktopWithEnv(t, stateDir, true, "HOME="+home)
}

// startDesktopWithTitles runs the desktop binary with its real default title
// summarization configuration (MOCHY_TITLE_SUMMARY unset -> enabled).
func startDesktopWithTitles(t *testing.T, stateDir string) *proc {
	t.Helper()
	return startDesktopWithEnv(t, stateDir, false)
}

func startDesktopWithEnv(t *testing.T, stateDir string, disableTitles bool, extraEnv ...string) *proc {
	t.Helper()
	p := spawn(t, "desktop", bins.desktop, "--state-dir", stateDir, "--listen", "127.0.0.1:0", "--headless")
	drop := []string{"MOCHY_MEMORIES_DIR", "SKILLS_DIRS", "MOCHY_TITLE_SUMMARY"}
	for _, kv := range extraEnv {
		if k, _, ok := strings.Cut(kv, "="); ok {
			drop = append(drop, k)
			if k == "HOME" {
				drop = append(drop, "ZDOTDIR")
			}
		}
	}
	env := append(withoutEnv(os.Environ(), drop...), "MOCHY_LAUNCH_TOKEN="+desktopToken)
	env = append(env, extraEnv...)
	if disableTitles {
		env = append(env, "MOCHY_TITLE_SUMMARY=off")
	}
	p.cmd.Env = env
	p.begin()
	go func() { _, _ = io.Copy(io.Discard, p.stdout) }()
	const marker = "desktop: listening on "
	deadline := time.Now().Add(bootTimeout)
	for !strings.Contains(p.logs(), marker) {
		select {
		case <-p.exited:
			t.Fatalf("desktop exited before serving: %v\n%s", p.err, p.logs())
		case <-time.After(50 * time.Millisecond):
		}
		if time.Now().After(deadline) {
			t.Fatalf("desktop: not listening\n%s", p.logs())
		}
	}
	rest := p.logs()[strings.Index(p.logs(), marker)+len(marker):]
	addr, _, _ := strings.Cut(rest, "\n")
	p.client = newClient(t, strings.TrimSpace(addr), desktopToken)
	return p
}

// spawn prepares bin; begin starts it.
func spawn(t *testing.T, name, bin string, args ...string) *proc {
	return &proc{t: t, name: name, cmd: exec.Command(bin, args...), exited: make(chan struct{})}
}

func withoutEnv(env []string, names ...string) []string {
	out := make([]string, 0, len(env))
	for _, kv := range env {
		drop := false
		for _, name := range names {
			if strings.HasPrefix(kv, name+"=") {
				drop = true
				break
			}
		}
		if !drop {
			out = append(out, kv)
		}
	}
	return out
}

// begin starts the process and kills it, if still running, when t ends.
func (p *proc) begin() {
	t := p.t
	t.Helper()
	p.cmd.Stderr = (*logWriter)(p)
	out, err := p.cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	p.stdout = out
	if err := p.cmd.Start(); err != nil {
		t.Fatal(err)
	}
	go func() {
		p.err = p.cmd.Wait()
		close(p.exited)
	}()
	t.Cleanup(func() {
		_ = p.cmd.Process.Signal(syscall.SIGCONT) // a stopped process cannot die
		_ = p.cmd.Process.Kill()
		<-p.exited
		checkLogs(t, p.name, p.logs())
	})
}

// checkLogs fails t when a child process logged a data race, and otherwise
// dumps non-empty logs when t already failed.
func checkLogs(t *testing.T, name, logs string) {
	t.Helper()
	if strings.Contains(logs, "WARNING: DATA RACE") {
		t.Errorf("%s: data race in child process:\n%s", name, logs)
		return
	}
	if t.Failed() && logs != "" {
		t.Logf("%s stderr:\n%s", name, logs)
	}
}

type logWriter proc

func (w *logWriter) Write(b []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.stderr.Write(b)
}

func (p *proc) logs() string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.stderr.String()
}

func (p *proc) signal(sig syscall.Signal) {
	p.t.Helper()
	if err := p.cmd.Process.Signal(sig); err != nil {
		p.t.Fatalf("%s: signal %v: %v", p.name, sig, err)
	}
}

// kill sends SIGKILL and waits for the exit.
func (p *proc) kill() {
	p.t.Helper()
	p.signal(syscall.SIGKILL)
	<-p.exited
}

// terminate sends SIGTERM and expects a clean exit after the drain.
func (p *proc) terminate() {
	p.t.Helper()
	p.signal(syscall.SIGTERM)
	select {
	case <-p.exited:
		if p.err != nil {
			p.t.Fatalf("%s: exit after SIGTERM: %v\n%s", p.name, p.err, p.logs())
		}
	case <-time.After(bootTimeout):
		p.t.Fatalf("%s: no exit after SIGTERM\n%s", p.name, p.logs())
	}
}
