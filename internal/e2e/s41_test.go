//go:build e2e

package e2e

import (
	"crypto/rand"
	"encoding/hex"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mochyai/mochy/internal/environment/sandbox/docker/dockertest"
	"github.com/mochyai/mochy/internal/testkit/fakeoai"
)

// uniqueS41Prefix returns a per-test Docker label and container name prefix
// so concurrent test processes sharing a daemon do not remove each other's
// containers.
func uniqueS41Prefix(t *testing.T) string {
	t.Helper()
	var b [4]byte
	if _, err := rand.Read(b[:]); err != nil {
		t.Fatal(err)
	}
	return "mochye2e" + hex.EncodeToString(b[:])
}

// The single form with the Docker sandbox: a branch with no focus
// runs its first exec_command in a container made for it, and the result
// notes that the environment was auto-created; the second command runs in
// the same container without the note, and the old environment list shows
// it.
func TestS41DockerSandboxAutoCreates(t *testing.T) {
	t.Parallel()
	dockertest.New(t)
	prefix := uniqueS41Prefix(t)
	t.Cleanup(func() {
		out, err := exec.Command("docker", "ps", "-aq", "--filter", "label="+prefix+".user_id").Output()
		if ids := strings.Fields(string(out)); err == nil && len(ids) > 0 {
			if err := exec.Command("docker", append([]string{"rm", "-f"}, ids...)...).Run(); err != nil {
				t.Logf("remove the test's containers: %v", err)
			}
		}
	})
	dir := t.TempDir()
	conf := filepath.Join(dir, "deploy.yaml")
	if err := os.WriteFile(conf, []byte("runner:\n  enabled: true\n  label_prefix: "+prefix+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	up := fakeoai.New(t,
		fakeoai.Reply{ToolCalls: []fakeoai.ToolCall{{ID: "call_1", Name: "exec_command", Arguments: `{"cmd":"uname -s; echo $((6*7))"}`}}},
		fakeoai.Reply{ToolCalls: []fakeoai.ToolCall{{ID: "call_2", Name: "exec_command", Arguments: `{"cmd":"hostname"}`}}},
		fakeoai.Text("done"))
	s := startServer(t, "server", sqliteEngine.dsn(t), filepath.Join(dir, "state"), "--deploy-config", conf)
	preset := s.configure(up, "shell")
	adm := s.newTree(preset, "run it")
	if es := s.follow(adm, "").toEnd(t); text(es) != "done" {
		t.Fatalf("run = %q after %s", text(es), types(es))
	}
	reqs := up.Requests()
	if len(reqs) != 3 {
		t.Fatalf("upstream calls = %d, want 3", len(reqs))
	}
	first, second := string(reqs[1].Body), string(reqs[2].Body)
	if !strings.Contains(first, `Environment auto-created: `) || !strings.Contains(first, `Output:\nLinux\n42`) {
		t.Fatalf("the first result lacks the note or the output: %s", first)
	}
	if strings.Count(second, "Environment auto-created: ") != 1 {
		t.Fatalf("the second result notes the environment again: %s", second)
	}
	var envs []struct {
		ID      string `json:"id"`
		WorldID string `json:"world_id"`
		Kind    string `json:"kind"`
		State   string `json:"state"`
		Image   string `json:"image"`
	}
	s.call(http.MethodGet, "/api/environments", nil, http.StatusOK, &envs)
	if len(envs) != 1 || envs[0].Kind != "container" || envs[0].State != "running" {
		t.Fatalf("environments = %+v, want one running container", envs)
	}
	noteID := envs[0].WorldID
	if noteID == "" {
		noteID = envs[0].ID
	}
	if !strings.Contains(first, noteID) {
		t.Fatalf("environments = %+v, want the one the note names", envs)
	}
	hostOut, err := exec.Command("docker", "inspect", "--format", "{{.Config.Hostname}}", envs[0].ID).Output()
	if err != nil {
		t.Fatalf("inspect container %s hostname: %v", envs[0].ID, err)
	}
	wantHost := strings.TrimSpace(string(hostOut))
	if wantHost == "" || !strings.Contains(second, wantHost) {
		t.Fatalf("the second command ran elsewhere than %s (hostname %q): %s", envs[0].ID, wantHost, second)
	}
}
