//go:build e2e

package e2e

import (
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/environment/sandbox/docker/dockertest"
	"github.com/mochyai/mochy/internal/testkit"
	"github.com/mochyai/mochy/internal/testkit/fakeoai"
)

// testPGImage is the database the restart test owns: a container of its own,
// never the shared test server, so restarting it drops every connection.
const testPGImage = "postgres:17"

// dockerPG is a PostgreSQL container the test may restart and remove.
type dockerPG struct {
	name string
	dsn  string
}

// dockerOutput runs one docker command and returns its trimmed output.
func dockerOutput(t *testing.T, args ...string) string {
	t.Helper()
	out, err := exec.Command("docker", args...).CombinedOutput()
	if err != nil {
		t.Fatalf("docker %s: %v\n%s", strings.Join(args, " "), err, out)
	}
	return strings.TrimSpace(string(out))
}

// freePort is a host port nothing is listening on.
func freePort(t *testing.T) int {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	return l.Addr().(*net.TCPAddr).Port
}

// startDockerPG starts the container and waits until it accepts connections,
// then returns it with the DSN to its database. The container is removed when
// the test ends. The host port is fixed: restarting a container whose port
// Docker picked may publish a different one, and the processes under test
// keep the DSN they started with.
func startDockerPG(t *testing.T) *dockerPG {
	t.Helper()
	name := fmt.Sprintf("mochy-e2e-pg-%d", time.Now().UnixNano())
	t.Cleanup(func() { _ = exec.Command("docker", "rm", "-f", name).Run() })
	hostPort := freePort(t)
	dockerOutput(t, "run", "-d", "--name", name,
		"-e", "POSTGRES_PASSWORD=test", "-e", "POSTGRES_USER=test", "-e", "POSTGRES_DB=mochy",
		"-p", fmt.Sprintf("127.0.0.1:%d:5432", hostPort), testPGImage)
	p := &dockerPG{name: name}
	p.waitReady(t)
	p.dsn = fmt.Sprintf("postgres://test:test@127.0.0.1:%d/mochy?sslmode=disable", hostPort)
	return p
}

// waitReady waits until the container accepts connections over TCP. The
// entrypoint's temporary server during initialization answers only on the
// socket, so pg_isready there would report ready too early.
func (p *dockerPG) waitReady(t *testing.T) {
	t.Helper()
	eventually(t, p.name+" to accept connections", func() bool {
		return exec.Command("docker", "exec", p.name, "pg_isready", "-h", "127.0.0.1", "-U", "test", "-d", "mochy").Run() == nil
	})
}

// restart restarts the container; every connection to it drops.
func (p *dockerPG) restart(t *testing.T) error {
	t.Helper()
	return exec.Command("docker", "restart", p.name).Run()
}

// A database restart in the middle of a streamed reply leaves the process
// serving: /livez stays 200 throughout, /readyz recovers, the run ends
// finished or with exactly one RUN_ERROR, and a stop made on the other
// instance reaches the holder once the listener has reconnected.
func TestPGRestartMidRun(t *testing.T) {
	_ = dockertest.New(t) // skips without a daemon, fails when one is required
	pg := startDockerPG(t)
	dsn, dir := pg.dsn, t.TempDir()

	gate := fakeoai.NewGate()
	t.Cleanup(gate.Release)
	up := fakeoai.New(t, held(gate, "par", "tial", "ly"), fakeoai.Text("after the restart"), fakeoai.Text("after the restart"))
	flags := []string{"--lease-ttl", "60s"}
	a := startServer(t, "A", dsn, filepath.Join(dir, "a"), flags...)
	b := startServer(t, "B", dsn, filepath.Join(dir, "b"), flags...)
	preset := a.configure(up)
	adm := a.newTree(preset, "hi")
	content := func(e event) bool { return e.Type == "TEXT_MESSAGE_CONTENT" }
	seen := a.follow(adm, "").until(t, content)
	reached(t, gate)

	restarted := make(chan error, 1)
	go func() { restarted <- pg.restart(t) }()
	ticker := time.NewTicker(20 * time.Millisecond)
	defer ticker.Stop()
	live := true
	for waiting := true; waiting; {
		select {
		case err := <-restarted:
			if err != nil {
				t.Fatalf("docker restart: %v", err)
			}
			waiting = false
		case <-ticker.C:
			if code, _ := a.do(http.MethodGet, "/livez", nil); code != http.StatusOK {
				live = false
			}
		}
	}
	if !live {
		t.Fatal("/livez stopped answering 200 while the database restarted")
	}
	pg.waitReady(t)
	gate.Release()

	es := a.resume(adm, lastCursor(t, seen)).toEndBy(t, time.Now().Add(bootTimeout))
	end := es[len(es)-1]
	stream := append(append([]event(nil), seen...), es...)
	for _, p := range []*proc{a, b} {
		eventually(t, p.name+" ready after the restart", func() bool {
			code, _ := p.do(http.MethodGet, "/readyz", nil)
			return code == http.StatusOK
		})
	}
	var run struct {
		Outcome struct {
			Kind string `json:"kind"`
		} `json:"outcome"`
	}
	eventually(t, "B to read the run after the restart", func() bool {
		code, body := b.do(http.MethodGet, "/api/runs/"+adm.Run, nil)
		return code == http.StatusOK && json.Unmarshal(body, &run) == nil
	})
	switch end.Type {
	case "RUN_FINISHED":
		if run.Outcome.Kind != "completed" {
			t.Fatalf("the finished run's outcome is %q", run.Outcome.Kind)
		}
		got := text(stream)
		if got != "partially" && got != "after the restart" {
			t.Fatalf("the finished run's text %q, %d upstream calls, events: %s", got, chatCalls(up), types(stream))
		}
		h := withoutKeptPartials(t, a.history(adm.Branch))
		if len(h) != 2 || h[1].Body.Role != "assistant" || h[1].Body.Incomplete || texts(h) != "hi|"+got {
			t.Fatalf("want one completed reply %q in history, got %q", got, texts(h))
		}
	case "RUN_ERROR":
		if run.Outcome.Kind != "failed" {
			t.Fatalf("the failed run's outcome is %q", run.Outcome.Kind)
		}
		if n := strings.Count(types(stream), "RUN_ERROR"); n != 1 {
			t.Fatalf("%d RUN_ERROR events, want exactly one: %s", n, types(stream))
		}
	default:
		t.Fatalf("the run ended with %s", end.Raw)
	}

	// The listener has reconnected: a run held on A is stopped from B.
	gate2 := fakeoai.NewGate()
	t.Cleanup(gate2.Release)
	up2 := fakeoai.New(t, held(gate2, "par", "tial", "ly"))
	preset2 := a.configureAt(up2, "stopper")
	body := message(preset2, "stop me")
	b.signal(syscall.SIGSTOP) // so that A claims the run
	var second admission
	a.call(http.MethodPost, "/api/branches/"+adm.Branch+"/messages", body, http.StatusAccepted, &second)
	reached(t, gate2)
	b.signal(syscall.SIGCONT)
	sn := a.follow(second, "")
	sn.until(t, content)
	b.call(http.MethodPost, "/api/runs/stop", map[string]any{"key": body["key"]}, http.StatusNoContent, nil)
	got := sn.toEndBy(t, time.Now().Add(testkit.Patience))
	if end := got[len(got)-1]; end.Type != "RUN_FINISHED" {
		t.Fatalf("the stop made on B ended A's run with %s", end.Raw)
	}
	b.call(http.MethodGet, "/api/runs/"+second.Run, nil, http.StatusOK, &run)
	if run.Outcome.Kind != "stopped" {
		t.Fatalf("the stopped run's outcome is %q", run.Outcome.Kind)
	}
}
