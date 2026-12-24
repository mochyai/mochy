//go:build darwin || linux

package hostexec

import (
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// startShim starts shim with ready as its fd 3; reading ready ends once
// the shim has reported.
func startShim(shim *exec.Cmd) (io.ReadCloser, error) {
	ready, readyW, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	shim.ExtraFiles = []*os.File{readyW}
	err = shim.Start()
	readyW.Close()
	if err != nil {
		ready.Close()
		return nil, err
	}
	return ready, nil
}

// lookPath resolves argv[0] against the PATH of the command's env.
// A name with a slash is taken relative to the process directory.
func lookPath(name string, env []string, dir string) (string, error) {
	if strings.Contains(name, "/") {
		if !filepath.IsAbs(name) {
			name = filepath.Join(dir, name)
		}
		return name, nil
	}
	path := ""
	for _, kv := range env {
		if v, ok := strings.CutPrefix(kv, "PATH="); ok {
			path = v
		}
	}
	for _, d := range filepath.SplitList(path) {
		if !filepath.IsAbs(d) {
			d = filepath.Join(dir, d)
		}
		p := filepath.Join(d, name)
		if fi, err := os.Stat(p); err == nil && fi.Mode().IsRegular() && fi.Mode()&0o111 != 0 {
			return p, nil
		}
	}
	return "", fmt.Errorf("%s: %w", name, exec.ErrNotFound)
}

// stdinFile hands the bytes over as an unlinked file, so no copy goroutine
// can be blocked by a descendant holding stdin.
func stdinFile(b []byte) (*os.File, error) {
	if len(b) == 0 {
		return nil, nil
	}
	f, err := os.CreateTemp("", "hostexec-stdin-")
	if err != nil {
		return nil, err
	}
	os.Remove(f.Name())
	if _, err := f.Write(b); err != nil {
		f.Close()
		return nil, err
	}
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		f.Close()
		return nil, err
	}
	return f, nil
}

func closeFile(f *os.File) {
	if f != nil {
		f.Close()
	}
}

// shellCandidates lists the user's default shell, then the fallbacks.
func shellCandidates() []string {
	return []string{os.Getenv("SHELL"), "bash", "sh"}
}

func fallbackShell() string { return "/bin/sh" }

// nativeArgv runs script in a non-login shell; the host captures the login
// shell's environment once at startup (LoginEnv) so commands avoid paying the
// profile startup cost on every invocation.
func nativeArgv(shell, script string) []string {
	return []string{shell, "-c", script}
}

// openShared opens a record's file for reading.
func openShared(path string) (*os.File, error) { return os.Open(path) }

// removeRec removes a process or world record directory.
func removeRec(path string) error { return os.RemoveAll(path) }
