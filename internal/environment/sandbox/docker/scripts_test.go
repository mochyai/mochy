package docker

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/environment/sandbox/posix"
	"github.com/mochyai/mochy/internal/execenv"
)

// runRunner runs script through the runner on a fresh record and returns how
// long it took, the seal and the output.
func runRunner(t *testing.T, script string) (time.Duration, string, string) {
	t.Helper()
	rec := filepath.Join(t.TempDir(), "rec")
	if err := os.MkdirAll(rec, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(rec, "out"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	t0 := time.Now()
	cmd := exec.Command("sh", "-c", posix.RunnerScript, "mochy-runner", rec, posix.RootScript, "sh", "-c", script)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("runnerScript(%q): %v (%s)", script, err, out)
	}
	took := time.Since(t0)
	seal, err := os.ReadFile(filepath.Join(rec, "exit"))
	if err != nil {
		t.Fatalf("read exit: %v", err)
	}
	data, err := os.ReadFile(filepath.Join(rec, "out"))
	if err != nil {
		t.Fatalf("read out: %v", err)
	}
	return took, strings.TrimSpace(string(seal)), string(data)
}

// A command that a signal kills leaves in the output only what it printed:
// the shell that waits for it in the runner writes nothing about the death
// (a shell reports it as "Terminated" or "Killed" on its own stderr).
func TestRunnerScriptKilledCommandOutputIsOnlyWhatItPrinted(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("runnerScript targets Linux /proc in containers")
	}
	for _, c := range []struct{ script, out, seal string }{
		{"kill -TERM $$", "", "x 143 0"},
		{"echo printed; kill -TERM $$", "printed\n", "x 143 8"},
		{"echo printed >&2; kill -KILL $$", "printed\n", "x 137 8"},
	} {
		_, seal, out := runRunner(t, c.script)
		if seal != c.seal || out != c.out {
			t.Errorf("%q: seal %q output %q, want seal %q output %q", c.script, seal, out, c.seal, c.out)
		}
	}
}

func TestRunnerScriptSealGrace(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("runnerScript targets Linux /proc in containers")
	}
	took, seal, out := runRunner(t, "echo fast")
	if seal != "x 0 5" || out != "fast\n" || took >= 500*time.Millisecond {
		t.Fatalf("fast: took=%v seal=%q out=%q", took, seal, out)
	}

	took, seal, out = runRunner(t, "(sleep 0.2; echo late) & echo early")
	if seal != "x 0 11" || out != "early\nlate\n" || took >= execenv.SealGrace {
		t.Fatalf("within grace: took=%v seal=%q out=%q", took, seal, out)
	}

	pidFile := filepath.Join(t.TempDir(), "bg.pid")
	t.Cleanup(func() {
		if b, err := os.ReadFile(pidFile); err == nil {
			if pid, err := strconv.Atoi(strings.TrimSpace(string(b))); err == nil && pid > 0 {
				if p, err := os.FindProcess(pid); err == nil {
					_ = p.Kill() // the background sleep may have ended already
				}
			}
		}
	})
	took, seal, out = runRunner(t, "sleep 30 & echo $! > '"+pidFile+"'; echo early")
	if seal != "x 0 6" || out != "early\n" || took < execenv.SealGrace-100*time.Millisecond || took > execenv.SealGrace+time.Second {
		t.Fatalf("past grace: took=%v seal=%q out=%q", took, seal, out)
	}
}
