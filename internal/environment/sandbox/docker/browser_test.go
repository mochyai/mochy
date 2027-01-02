package docker

// Ported from the old runner's
// internal/infra/sandbox/docker/file_browser_test.go: the file browser
// refuses the kernel's virtual file systems by whole path segments and
// resolves links one segment at a time.

import (
	"archive/tar"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"path"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/client"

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

type rangeDockerAPI struct {
	*fakeDockerAPI
	dirs      map[string]bool
	files     map[string][]byte
	mtimes    map[string]time.Time
	copyCalls int
}

func (r *rangeDockerAPI) ContainerStatPath(ctx context.Context, cid string, opts client.ContainerStatPathOptions) (client.ContainerStatPathResult, error) {
	r.mu.Lock()
	if r.dirs[opts.Path] {
		r.mu.Unlock()
		return client.ContainerStatPathResult{Stat: container.PathStat{Name: path.Base(opts.Path), Mode: fs.ModeDir | 0o755}}, nil
	}
	if b, ok := r.files[opts.Path]; ok {
		mt := r.mtimes[opts.Path]
		r.mu.Unlock()
		return client.ContainerStatPathResult{Stat: container.PathStat{Name: path.Base(opts.Path), Mode: 0o644, Size: int64(len(b)), Mtime: mt}}, nil
	}
	r.mu.Unlock()
	return r.fakeDockerAPI.ContainerStatPath(ctx, cid, opts)
}

func (r *rangeDockerAPI) CopyFromContainer(_ context.Context, _ string, opts client.CopyFromContainerOptions) (client.CopyFromContainerResult, error) {
	r.mu.Lock()
	r.copyCalls++
	b, ok := r.files[opts.SourcePath]
	mt := r.mtimes[opts.SourcePath]
	r.mu.Unlock()
	if !ok {
		return client.CopyFromContainerResult{}, notFoundErr{}
	}
	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	_ = tw.WriteHeader(&tar.Header{Name: path.Base(opts.SourcePath), Mode: 0o644, Size: int64(len(b)), ModTime: mt}) // in-memory buffer write
	_, _ = tw.Write(b)                                                                                               // in-memory buffer write
	_ = tw.Close()                                                                                                   // in-memory buffer write
	return client.CopyFromContainerResult{Content: io.NopCloser(&buf)}, nil
}

func TestOpenFileRange_HelperFastPathAndFallback(t *testing.T) {
	payload := bytes.Repeat([]byte("abcdefghij012345"), 4096) // 64 KiB
	mod := time.Unix(1_700_000_000, 0).UTC()
	api := &rangeDockerAPI{
		fakeDockerAPI: newFakeDockerAPI(),
		dirs:          map[string]bool{"/tmp": true},
		files:         map[string][]byte{"/tmp/big.bin": payload},
		mtimes:        map[string]time.Time{"/tmp/big.bin": mod},
	}
	cid := "cid-range-1234567890"
	api.containers[cid] = &fakeContainer{id: cid, name: "s", status: "running", running: true, owner: "o1", image: "debian:bookworm-slim"}

	var sliceCalls int
	var failSlice bool
	api.execHandler = func(_ string, opts client.ExecCreateOptions, _ []byte) ([]byte, []byte, int) {
		if len(opts.Cmd) == 5 && opts.Cmd[0] == sandboxhelper.HelperBinPath && opts.Cmd[1] == "slice" {
			sliceCalls++
			if failSlice {
				return nil, []byte("unknown subcommand"), 2
			}
			off, _ := strconv.ParseInt(opts.Cmd[3], 10, 64)
			ln, _ := strconv.ParseInt(opts.Cmd[4], 10, 64)
			data := api.files[opts.Cmd[2]]
			var chunk []byte
			if off < int64(len(data)) {
				end := min(off+ln, int64(len(data)))
				chunk = data[off:end]
			}
			hdr, _ := json.Marshal(sandboxhelper.SliceHeader{Size: int64(len(data)), ModNanos: mod.UnixNano(), Length: int64(len(chunk))})
			return append(append(hdr, '\n'), chunk...), nil, 0
		}
		return nil, nil, 0
	}

	p := newProvider(api, Config{HelperDir: stageFakeHelperDir(t)}, slog.New(slog.DiscardHandler))
	w := &world{p: p, id: cid, ref: execenv.Ref{Provider: "docker", Handle: cid}}

	// 1. Bounded range with helper uses mochy-helper slice with 0 CopyFromContainer calls.
	bf, err := w.OpenFileRange(t.Context(), "/tmp/big.bin", 1024, 515)
	if err != nil {
		t.Fatalf("OpenFileRange(helper): %v", err)
	}
	got, err := io.ReadAll(bf)
	if cerr := bf.Close(); err != nil || cerr != nil {
		t.Fatalf("read/close = %v / %v", err, cerr)
	}
	if !bytes.Equal(got, payload[1024:1539]) || bf.Entry.Size != int64(len(payload)) || !bf.Entry.ModTime.Equal(mod) {
		t.Fatalf("helper slice mismatch: len=%d entry=%+v", len(got), bf.Entry)
	}
	if sliceCalls != 1 || api.copyCalls != 0 {
		t.Fatalf("sliceCalls=%d copyCalls=%d, want 1 and 0", sliceCalls, api.copyCalls)
	}

	// 2. Full stream (length < 0) bypasses helper and streams via CopyFromContainer.
	bfFull, err := w.OpenFileRange(t.Context(), "/tmp/big.bin", 0, -1)
	if err != nil {
		t.Fatalf("OpenFileRange(full): %v", err)
	}
	gotFull, err := io.ReadAll(bfFull)
	if cerr := bfFull.Close(); err != nil || cerr != nil {
		t.Fatalf("full read/close = %v / %v", err, cerr)
	}
	if !bytes.Equal(gotFull, payload) || sliceCalls != 1 || api.copyCalls != 1 {
		t.Fatalf("full: len=%d sliceCalls=%d copyCalls=%d", len(gotFull), sliceCalls, api.copyCalls)
	}

	// 3. Legacy helper exit with "unknown subcommand" falls back seamlessly and caches NoSlice so subsequent reads skip exec.
	failSlice = true
	bfFb, err := w.OpenFileRange(t.Context(), "/tmp/big.bin", 4096, 256)
	if err != nil {
		t.Fatalf("OpenFileRange(fallback): %v", err)
	}
	gotFb, err := io.ReadAll(bfFb)
	if cerr := bfFb.Close(); err != nil || cerr != nil {
		t.Fatalf("fallback read/close = %v / %v", err, cerr)
	}
	if !bytes.Equal(gotFb, payload[4096:4352]) || sliceCalls != 2 || api.copyCalls != 2 {
		t.Fatalf("fallback: len=%d sliceCalls=%d copyCalls=%d", len(gotFb), sliceCalls, api.copyCalls)
	}
	bfFb2, err := w.OpenFileRange(t.Context(), "/tmp/big.bin", 4096, 128)
	if err != nil {
		t.Fatalf("OpenFileRange(cached NoSlice): %v", err)
	}
	gotFb2, err := io.ReadAll(bfFb2)
	if cerr := bfFb2.Close(); err != nil || cerr != nil {
		t.Fatalf("cached NoSlice read/close = %v / %v", err, cerr)
	}
	if !bytes.Equal(gotFb2, payload[4096:4224]) || sliceCalls != 2 || api.copyCalls != 3 {
		t.Fatalf("cached NoSlice: sliceCalls=%d copyCalls=%d, want 2 and 3", sliceCalls, api.copyCalls)
	}

	// 4. Helper unavailable (empty HelperDir and removed staged binary) falls back cleanly.
	failSlice = false
	delete(api.copiedFiles, sandboxhelper.HelperBinPath)
	pNoHelper := newProvider(api, Config{HelperDir: t.TempDir()}, slog.New(slog.DiscardHandler))
	wNoHelper := &world{p: pNoHelper, id: cid, ref: execenv.Ref{Provider: "docker", Handle: cid}}
	bfNoH, err := wNoHelper.OpenFileRange(t.Context(), "/tmp/big.bin", 100, 50)
	if err != nil {
		t.Fatalf("OpenFileRange(no helper): %v", err)
	}
	gotNoH, err := io.ReadAll(bfNoH)
	if cerr := bfNoH.Close(); err != nil || cerr != nil {
		t.Fatalf("no helper read/close = %v / %v", err, cerr)
	}
	if !bytes.Equal(gotNoH, payload[100:150]) || api.copyCalls != 4 {
		t.Fatalf("no helper: len=%d copyCalls=%d", len(gotNoH), api.copyCalls)
	}

	// 5. Zero-length and out-of-bounds reads short-circuit before calling mochy-helper slice or CopyFromContainer.
	for _, tc := range []struct{ off, len int64 }{{0, 0}, {int64(len(payload)), 10}} {
		bfEmpty, err := w.OpenFileRange(t.Context(), "/tmp/big.bin", tc.off, tc.len)
		if err != nil {
			t.Fatalf("OpenFileRange(%d, %d): %v", tc.off, tc.len, err)
		}
		gotEmpty, err := io.ReadAll(bfEmpty)
		if cerr := bfEmpty.Close(); err != nil || cerr != nil {
			t.Fatalf("empty read/close = %v / %v", err, cerr)
		}
		if len(gotEmpty) != 0 || bfEmpty.Entry.Size != int64(len(payload)) || !bfEmpty.Entry.ModTime.Equal(mod) {
			t.Fatalf("empty(%d, %d): len=%d entry=%+v", tc.off, tc.len, len(gotEmpty), bfEmpty.Entry)
		}
	}
	if sliceCalls != 2 || api.copyCalls != 4 {
		t.Fatalf("short-circuit executed slice or copy: sliceCalls=%d copyCalls=%d, want 2 and 4", sliceCalls, api.copyCalls)
	}

	// 6. Concurrent replacement (zero stModTime, same size, changed ModNanos between sniff and range) is detected.
	api.files["/tmp/zero-mod.txt"] = []byte("0123456789")
	api.mtimes["/tmp/zero-mod.txt"] = time.Time{}
	wFresh := &world{p: newProvider(api, Config{HelperDir: stageFakeHelperDir(t)}, slog.New(slog.DiscardHandler)), id: cid, ref: execenv.Ref{Provider: "docker", Handle: cid}}
	origExec := api.execHandler
	mod = time.Unix(1_700_000_001, 0).UTC()
	bf1, err := wFresh.OpenFileRange(t.Context(), "/tmp/zero-mod.txt", 0, 4)
	if err != nil {
		t.Fatalf("zero-mod first open: %v", err)
	}
	_ = bf1.Close()
	mod = time.Unix(1_700_000_005, 0).UTC()
	bf2, err := wFresh.OpenFileRange(t.Context(), "/tmp/zero-mod.txt", 4, 4)
	if err != nil {
		t.Fatalf("zero-mod second open: %v", err)
	}
	_ = bf2.Close()
	if bf1.Entry.ModTime.Equal(bf2.Entry.ModTime) {
		t.Fatalf("zero-mod ModTime did not reflect replacement: %v == %v", bf1.Entry.ModTime, bf2.Entry.ModTime)
	}
	api.execHandler = origExec

	// 7. Negative offset rejected.
	if _, err := w.OpenFileRange(t.Context(), "/tmp/big.bin", -1, 10); err == nil {
		t.Fatal("want error for negative offset")
	}
}
