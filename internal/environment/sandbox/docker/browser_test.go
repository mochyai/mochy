package docker

// Ported from the old runner's
// internal/infra/sandbox/docker/file_browser_test.go: the file browser
// refuses the kernel's virtual file systems by whole path segments and
// resolves links one segment at a time.

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/moby/moby/api/types/container"

	sandboxhelper "github.com/mochyai/mochy/internal/environment/sandbox/helper"
	"github.com/mochyai/mochy/internal/environment/sandbox/posix"
	"github.com/mochyai/mochy/internal/execenv"
)

func TestNormalizeBrowserPath_BlocksVirtualFilesystems(t *testing.T) {
	for _, value := range []string{"/proc", "/proc/1/status", "/sys", "/sys/class", "/dev", "/dev/null", "/tmp/../proc/1", "relative", "", "/a\x00b"} {
		if _, err := sandboxhelper.NormalizeBrowserPath(value); !errors.Is(err, execenv.ErrPathRefused) {
			t.Fatalf("%q error = %v, want ErrPathRefused", value, err)
		}
	}
	for _, value := range []string{"/", "/proc-safe", "/devices", "/home/user/file.txt"} {
		if _, err := sandboxhelper.NormalizeBrowserPath(value); err != nil {
			t.Fatalf("%q unexpectedly rejected: %v", value, err)
		}
	}
}

func TestCollectBrowserEntries_RootSkipsForbiddenLinksAndSpecialNodes(t *testing.T) {
	names := []string{"proc", "sys", "dev", "proc-link", "socket", "safe.txt", "home"}
	var resolved []string
	entries := posix.CollectBrowserEntries(names, "/", "/", func(value string) (posix.BrowserStat, error) {
		resolved = append(resolved, value)
		switch value {
		case "/proc-link":
			return posix.BrowserStat{}, execenv.ErrPathRefused
		case "/socket":
			return browserStatFromPathStat(container.PathStat{Mode: os.ModeSocket}), nil
		case "/home":
			return browserStatFromPathStat(container.PathStat{Mode: os.ModeDir | 0o755, Mtime: time.Unix(1, 0)}), nil
		default:
			return browserStatFromPathStat(container.PathStat{Mode: 0o644, Size: 3, Mtime: time.Unix(2, 0)}), nil
		}
	})
	// /proc, /sys, /dev must be rejected by normalizeBrowserPath inside
	// collectBrowserEntries before resolve is even invoked.
	for _, r := range resolved {
		if r == "/proc" || r == "/sys" || r == "/dev" {
			t.Fatalf("forbidden path %q reached resolve", r)
		}
	}
	if len(entries) != 2 || entries[0].Name != "safe.txt" || entries[1].Name != "home" {
		t.Fatalf("entries = %+v", entries)
	}
	if !entries[0].IsRegular || entries[0].IsDir || !entries[1].IsDir || entries[0].Path != "/safe.txt" {
		t.Fatalf("entry types = %+v", entries)
	}
}

func TestPosixBrowserListCommand_PassesPathAsArgumentAndIsPosix(t *testing.T) {
	requestedPath := "/tmp/a; touch /tmp/injected"
	command := posixBrowserListCommand(requestedPath, 10001)
	if len(command) != 6 || command[0] != "sh" || command[1] != "-c" {
		t.Fatalf("command = %v", command)
	}
	if command[4] != requestedPath || command[5] != "10001" {
		t.Fatalf("path/limit args = %q/%q", command[4], command[5])
	}
	if strings.Contains(command[2], requestedPath) {
		t.Fatalf("path must not be interpolated into script: %q", command[2])
	}
	if strings.Contains(command[2], "read -d") || strings.Contains(command[2], "read -r -d") {
		t.Fatalf("script must be POSIX dash-compatible without read -d: %q", command[2])
	}
}

func resolveBrowserPathWithStat(requested string, statPath func(string) (container.PathStat, error)) (string, container.PathStat, error) {
	var raw container.PathStat
	res, _, err := posix.ResolveBrowserPath(requested, func(value string) (posix.BrowserStat, error) {
		st, err := statPath(value)
		bst, cerr := classifyBrowserStat(value, st, err)
		if cerr == nil {
			raw = st
		}
		return bst, cerr
	})
	return res, raw, err
}

func TestResolveBrowserPathWithStat_RejectsIntermediateLinkIntoProc(t *testing.T) {
	var statCalls []string
	_, _, err := resolveBrowserPathWithStat("/safe/proc-dir/self/status", func(value string) (container.PathStat, error) {
		statCalls = append(statCalls, value)
		switch value {
		case "/safe":
			return container.PathStat{Mode: os.ModeDir | 0o755}, nil
		case "/safe/proc-dir":
			return container.PathStat{Mode: os.ModeSymlink, LinkTarget: "/proc"}, nil
		default:
			t.Fatalf("forbidden target must be rejected before stat: %s", value)
			return container.PathStat{}, nil
		}
	})
	if !errors.Is(err, execenv.ErrPathRefused) {
		t.Fatalf("error = %v", err)
	}
	if want := []string{"/safe", "/safe/proc-dir"}; strings.Join(statCalls, ",") != strings.Join(want, ",") {
		t.Fatalf("stat calls = %v, want %v", statCalls, want)
	}
}

func TestResolveBrowserPathWithStat_ResolvesIntermediateRelativeLink(t *testing.T) {
	resolved, stat, err := resolveBrowserPathWithStat("/safe/link/file.txt", func(value string) (container.PathStat, error) {
		switch value {
		case "/safe", "/data":
			return container.PathStat{Mode: os.ModeDir | 0o755}, nil
		case "/safe/link":
			return container.PathStat{Mode: os.ModeSymlink, LinkTarget: "../data"}, nil
		case "/data/file.txt":
			return container.PathStat{Mode: 0o644, Size: 7}, nil
		default:
			return container.PathStat{}, errors.New("unexpected stat: " + value)
		}
	})
	if err != nil || resolved != "/data/file.txt" || !stat.Mode.IsRegular() || stat.Size != 7 {
		t.Fatalf("resolved/stat/error = %q/%+v/%v", resolved, stat, err)
	}
}

// A chain of links resolves through at most maxSymlinkHops of them; a
// loop is refused instead of followed forever.
func TestResolveBrowserPathWithStat_BoundsLinkHops(t *testing.T) {
	chain := func(n int) func(string) (container.PathStat, error) {
		return func(value string) (container.PathStat, error) {
			var i int
			if _, err := fmt.Sscanf(value, "/l%d", &i); err == nil && i < n {
				return container.PathStat{Mode: os.ModeSymlink, LinkTarget: fmt.Sprintf("/l%d", i+1)}, nil
			}
			return container.PathStat{Mode: 0o644, Size: 1}, nil
		}
	}
	if resolved, _, err := resolveBrowserPathWithStat("/l0", chain(posix.MaxSymlinkHops)); err != nil || resolved != fmt.Sprintf("/l%d", posix.MaxSymlinkHops) {
		t.Fatalf("%d hops: %q %v", posix.MaxSymlinkHops, resolved, err)
	}
	if _, _, err := resolveBrowserPathWithStat("/l0", chain(posix.MaxSymlinkHops+1)); !errors.Is(err, execenv.ErrPathRefused) {
		t.Fatalf("%d hops: err = %v, want ErrPathRefused", posix.MaxSymlinkHops+1, err)
	}
	loop := func(string) (container.PathStat, error) {
		return container.PathStat{Mode: os.ModeSymlink, LinkTarget: "/loop"}, nil
	}
	if _, _, err := resolveBrowserPathWithStat("/loop", loop); !errors.Is(err, execenv.ErrPathRefused) {
		t.Fatalf("loop: err = %v, want ErrPathRefused", err)
	}
}

func TestResolveBrowserPathWithStat_MissingIsNotExist(t *testing.T) {
	_, _, err := resolveBrowserPathWithStat("/missing", func(string) (container.PathStat, error) {
		return container.PathStat{}, notFoundErr{}
	})
	if !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("err = %v, want fs.ErrNotExist", err)
	}
}

// notFoundErr is the daemon's not-found answer, as errdefs reads it.
type notFoundErr struct{}

func (notFoundErr) Error() string { return "Could not find the file /missing in container c1" }
func (notFoundErr) NotFound()     {}
