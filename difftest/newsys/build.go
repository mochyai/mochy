// Package newsys runs the server (the mochy module's cmd/server) and its
// user-machine client (cmd/mochy) as external processes on isolated
// PostgreSQL databases and state directories. It never imports the mochy
// module.
package newsys

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
)

var buildMu sync.Mutex

// Binary is the built new server.
type Binary struct {
	SHA    string // the mochy tree's git object id, "-dirty" when it has changes
	Server string
	// Mochy is the user-machine client, built beside the server.
	Mochy string
	Flags string // its --help text, to see which flags this build has
}

// Build compiles src/cmd/server and cmd/mochy into cacheDir/bin/<sha>-race/,
// the race detector on, so a data race in either fails the run (raceError
// reads the server's log). A clean tree is built once; a dirty one is
// rebuilt every time (go's own cache keeps that cheap). Git is only read.
func Build(src, cacheDir string) (Binary, error) { return build(src, cacheDir, true) }

// BuildPlain compiles the same binaries without the race detector. Race
// instrumentation lengthens a CPU-bound turn several times over, and the
// batcher flushes by real time, so a soak that counts statements per turn
// reads the instrumentation as extra statements.
func BuildPlain(src, cacheDir string) (Binary, error) { return build(src, cacheDir, false) }

func build(src, cacheDir string, race bool) (Binary, error) {
	buildMu.Lock()
	defer buildMu.Unlock()
	sha, err := git(src, "rev-parse", "HEAD:./")
	if err != nil {
		return Binary{}, err
	}
	dirty, err := git(src, "status", "--porcelain", "--", ".")
	if err != nil {
		return Binary{}, err
	}
	if dirty != "" {
		sha += "-dirty"
	}
	dir := binDir(cacheDir, sha, race)
	b := Binary{SHA: sha, Server: filepath.Join(dir, "server"), Mochy: filepath.Join(dir, "mochy")}
	for bin, pkg := range map[string]string{b.Server: "./cmd/server", b.Mochy: "./cmd/mochy"} {
		if dirty == "" && exists(bin) {
			continue
		}
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return Binary{}, err
		}
		cmd := exec.Command("go", buildArgs(bin+".tmp", pkg, race)...)
		cmd.Dir = src
		cmd.Env = append(os.Environ(), "GOWORK=off", "GOFLAGS=-mod=readonly")
		if out, err := cmd.CombinedOutput(); err != nil {
			return Binary{}, fmt.Errorf("newsys: build %s: %w\n%s", pkg, err, out)
		}
		if err := os.Rename(bin+".tmp", bin); err != nil {
			return Binary{}, err
		}
	}
	// --help exits 0 with flag's ContinueOnError and prints to stderr.
	out, _ := exec.Command(b.Server, "--help").CombinedOutput()
	b.Flags = string(out)
	return b, nil
}

// binDir is where a build of a tree goes, apart from the load harness's
// plain build of the same tree (load/build.go).
func binDir(cacheDir, sha string, race bool) string {
	mode := "plain"
	if race {
		mode = "race"
	}
	return filepath.Join(cacheDir, "bin", "mochy-"+sha+"-"+mode)
}

// buildArgs is the go build command of one binary; with race, the detector
// is on, so a data race in the server is a failure of the run.
func buildArgs(out, pkg string, race bool) []string {
	args := []string{"build", "-o", out}
	if race {
		args = []string{"build", "-race", "-o", out}
	}
	return append(args, pkg)
}

// raceError is the failure a server log with a race detector report is, or
// nil. The detector prints "WARNING: DATA RACE" to stderr, which the run
// keeps in the server's log.
func raceError(log string) error {
	raw, err := os.ReadFile(log)
	if err != nil {
		return nil
	}
	if strings.Contains(string(raw), "WARNING: DATA RACE") {
		return fmt.Errorf("race detector reported a data race, log %s", log)
	}
	return nil
}
func (b Binary) has(name string) bool {
	return strings.Contains(b.Flags, "-"+name+" ") || strings.Contains(b.Flags, "-"+name+"\n")
}

func git(dir string, args ...string) (string, error) {
	out, err := exec.Command("git", append([]string{"-C", dir}, args...)...).Output()
	if err != nil {
		return "", fmt.Errorf("newsys: git %v in %s: %w", args, dir, err)
	}
	return strings.TrimSpace(string(out)), nil
}

func exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}
