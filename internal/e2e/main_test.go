//go:build e2e

package e2e

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"
)

// bins holds the binaries TestMain built for this run.
var bins struct {
	dir                    string
	server, desktop, mochy string
}

func TestMain(m *testing.M) {
	if probe := os.Getenv("MOCHY_E2E_PROBE"); probe != "" {
		os.Exit(runProbe(probe, m))
	}
	dir, err := os.MkdirTemp("", "mochy-e2e-bin-")
	if err != nil {
		fmt.Fprintln(os.Stderr, "e2e:", err)
		os.Exit(1)
	}
	code := func() int {
		defer os.RemoveAll(dir)
		bins.dir = dir
		bins.server = filepath.Join(dir, "server")
		bins.desktop = filepath.Join(dir, "desktop")
		bins.mochy = filepath.Join(dir, "mochy")
		// Build all three binaries in one invocation so shared packages compile
		// once on the host's native backend.
		outDir := dir + string(os.PathSeparator)
		if err := build(outDir, nil, "./cmd/server", "./cmd/desktop", "./cmd/mochy"); err != nil {
			fmt.Fprintln(os.Stderr, "e2e: build:", err)
			return 1
		}
		return m.Run()
	}()
	os.Exit(code)
}

// build compiles pkgs from the module root into out, with -race when the test
// binary itself was built with it, so the processes are checked too.
func build(out string, flags []string, pkgs ...string) error {
	args := make([]string, 0, 3+len(flags)+1+len(pkgs))
	args = append(args, "build", "-o", out)
	args = append(args, flags...)
	if raceEnabled {
		args = append(args, "-race")
	}
	args = append(args, pkgs...)
	cmd := exec.Command("go", args...)
	cmd.Dir = "../.." // the module root
	cmd.Env = append(os.Environ(), "GOWORK=off")
	b, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("%w\n%s", err, b)
	}
	return nil
}

// supported reports whether the desktop binary exists for this OS.
func supported() bool { return runtime.GOOS == "darwin" || runtime.GOOS == "linux" }
