package newsys

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
)

func TestSharedServerIsRefused(t *testing.T) {
	_, _, err := CreateDB(context.Background(), "postgres://u:p@127.0.0.1:55449/x?sslmode=disable", "guard")
	if !errors.Is(err, ErrSharedServer) {
		t.Fatalf("create db on 55449: %v", err)
	}
}

// The default server build is race-instrumented: the build args carry -race and
// the binary lives apart from the load harness's and BuildPlain's builds of
// the tree. BuildPlain's args have no detector.
func TestBuildIsRaceInstrumented(t *testing.T) {
	args := buildArgs("/tmp/server", "./cmd/server", true)
	if !slices.Contains(args, "-race") {
		t.Fatalf("build args %q have no -race", args)
	}
	if got, load := binDir("/cache", "abc", true), filepath.Join("/cache", "bin", "mochy-abc"); got == load {
		t.Fatalf("race build dir %q is the load harness's", got)
	}
	if got, plain := binDir("/cache", "abc", false), filepath.Join("/cache", "bin", "mochy-abc-plain"); got != plain {
		t.Fatalf("plain build dir %q, want %q", got, plain)
	}
	if plain := buildArgs("/tmp/server", "./cmd/server", false); slices.Contains(plain, "-race") {
		t.Fatalf("plain build args %q carry -race", plain)
	}
}

// A server log with the detector's report fails the run; one without it,
// or one not there, does not.
func TestRaceReportFailsTheRun(t *testing.T) {
	dir := t.TempDir()
	clean := filepath.Join(dir, "clean.log")
	racy := filepath.Join(dir, "racy.log")
	for path, body := range map[string]string{clean: "server started\n", racy: "WARNING: DATA RACE\nWrite at 0x00\n"} {
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := (&server{log: clean}).raceReport(); err != nil {
		t.Fatalf("clean log reported a race: %v", err)
	}
	err := (&server{log: racy}).raceReport()
	if err == nil || !strings.Contains(err.Error(), "data race") {
		t.Fatalf("race report: %v, want data race error", err)
	}
	if err := raceError(filepath.Join(dir, "absent.log")); err != nil {
		t.Fatalf("a missing log: %v", err)
	}
}

const help = `Usage of server:
  -drain-grace duration
    	how long a drain may take
  -webfetch-allow-private
    	let WebFetch reach private networks
`

// A server whose log holds a race report fails the cleanup that stops it,
// whatever the test itself did. The child run exits non-zero exactly
// when the cleanup reports the race.
func TestServerStopReportsRace(t *testing.T) {
	if os.Getenv("DIFFTEST_STOP_RACE_CHILD") == "1" {
		logPath := filepath.Join(t.TempDir(), "racy.log")
		if err := os.WriteFile(logPath, []byte("WARNING: DATA RACE\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		cmd := exec.Command("sleep", "60")
		cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		s := &server{cmd: cmd, done: make(chan struct{}), log: logPath}
		go func() { _ = cmd.Wait(); close(s.done) }()
		s.stopAndCheck(t)
		return
	}
	cmd := exec.Command(os.Args[0], "-test.run=^TestServerStopReportsRace$")
	cmd.Env = append(os.Environ(), "DIFFTEST_STOP_RACE_CHILD=1")
	if out, err := cmd.CombinedOutput(); err == nil {
		t.Fatalf("a race report in the log did not fail the server stop:\n%s", out)
	}
}

func TestHasMatchesWholeFlags(t *testing.T) {
	b := Binary{Flags: help}
	for name, want := range map[string]bool{"drain-grace": true, "webfetch-allow-private": true, "drain": false, "ask-away-timeout": false} {
		if got := b.has(name); got != want {
			t.Errorf("has(%q) = %v, want %v", name, got, want)
		}
	}
}
