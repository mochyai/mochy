package dockertest

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

const requireDockerChildEnv = "DOCKERTEST_REQUIRE_DOCKER_CHILD"

// TestRequireDocker: without a daemon the Docker cases skip, and fail
// instead when MOCHY_REQUIRE_DOCKER=1. Skip and failure end the test, so
// each case runs in a child process whose DOCKER_HOST names no daemon.
func TestRequireDocker(t *testing.T) {
	if os.Getenv(requireDockerChildEnv) == "1" {
		New(t)
		t.Log("New returned")
		return
	}
	for _, tc := range []struct {
		name    string
		require string
		ok      bool
		want    string
	}{
		{"unset skips", "", true, "--- SKIP: TestRequireDocker"},
		{"not 1 skips", "0", true, "--- SKIP: TestRequireDocker"},
		{"required fails", "1", false, "docker is not available and MOCHY_REQUIRE_DOCKER=1"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			cmd := exec.Command(os.Args[0], "-test.run=^TestRequireDocker$", "-test.v")
			cmd.Env = []string{"HOME=" + dir, "DOCKER_CONFIG=" + dir,
				"DOCKER_HOST=unix://" + filepath.Join(dir, "no-daemon.sock"), requireDockerChildEnv + "=1"}
			if tc.require != "" {
				cmd.Env = append(cmd.Env, RequireDockerEnv+"="+tc.require)
			}
			out, err := cmd.CombinedOutput()
			if (err == nil) != tc.ok {
				t.Fatalf("child err = %v, want ok=%v\n%s", err, tc.ok, out)
			}
			if !strings.Contains(string(out), tc.want) || strings.Contains(string(out), "New returned") {
				t.Fatalf("child output lacks %q or went on without docker\n%s", tc.want, out)
			}
		})
	}
}
