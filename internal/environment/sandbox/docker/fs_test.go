package docker

import (
	"archive/tar"
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"math/rand/v2"
	"net"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/client"

	"github.com/mochyai/mochy/internal/environment/sandbox/posix"
	"github.com/mochyai/mochy/internal/execenv"
)

func TestParseDirEntrySymlinkMode(t *testing.T) {
	link, err := parseDirEntry("a1ff 1 1700000000 loop")
	if err != nil {
		t.Fatalf("parseDirEntry: %v", err)
	}
	if link.Name != "loop" || link.IsDir || link.Mode.IsDir() || link.Mode&fs.ModeSymlink == 0 {
		t.Fatalf("symlink entry = %+v (mode %v), want ModeSymlink with IsDir=false", link, link.Mode)
	}
	dir, err := parseDirEntry("41ed 4096 1700000000 sub")
	if err != nil {
		t.Fatalf("parseDirEntry: %v", err)
	}
	if !dir.IsDir || !dir.Mode.IsDir() || dir.Mode&fs.ModeSymlink != 0 {
		t.Fatalf("dir entry = %+v (mode %v), want directory", dir, dir.Mode)
	}
}

func TestReadDirScriptKeepsSymlinks(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("readDirScript targets Linux container coreutils/busybox stat -c")
	}
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "a.txt"), []byte("hello"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(root, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	for name, target := range map[string]string{
		"symfile":  "a.txt",
		"symdir":   "sub",
		"loop":     ".",
		"dangling": "no-such-target",
	} {
		if err := os.Symlink(target, filepath.Join(root, name)); err != nil {
			t.Fatal(err)
		}
	}
	out, err := exec.Command("sh", "-c", readDirScript, "sh", root).Output()
	if err != nil {
		t.Fatalf("readDirScript: %v", err)
	}
	got := map[string]execenv.Info{}
	for rec := range bytes.SplitSeq(out, []byte{0}) {
		if len(rec) == 0 {
			continue
		}
		info, err := parseDirEntry(string(rec))
		if err != nil {
			t.Fatalf("parseDirEntry(%q): %v", rec, err)
		}
		got[info.Name] = info
	}
	if len(got) != 6 {
		t.Fatalf("entries = %+v, want 6", got)
	}
	if a := got["a.txt"]; a.IsDir || !a.Mode.IsRegular() || a.Size != 5 {
		t.Fatalf("a.txt = %+v", a)
	}
	if sub := got["sub"]; !sub.IsDir || !sub.Mode.IsDir() {
		t.Fatalf("sub = %+v", sub)
	}
	for _, name := range []string{"symfile", "symdir", "loop", "dangling"} {
		e, ok := got[name]
		if !ok {
			t.Fatalf("missing %s in %+v", name, got)
		}
		if e.IsDir || e.Mode.IsDir() || e.Mode&fs.ModeSymlink == 0 {
			t.Fatalf("%s = %+v (mode %v), want ModeSymlink with IsDir=false", name, e, e.Mode)
		}
	}
}

type streamFile struct {
	size  int64
	mtime time.Time
	open  func(ctx context.Context) io.ReadCloser
}

// streamFSAPI stubs the archive, stat and exec-write methods of api so fsys can
// be tested without a Docker daemon.
type streamFSAPI struct {
	api
	mu               sync.Mutex
	ownerLabel       string
	cid              string
	alive            bool
	files            map[string][]byte
	mtimes           map[string]time.Time
	dirs             map[string]bool
	links            map[string]string
	rawTar           map[string][]byte
	streamers        map[string]streamFile
	execPaths        map[string]string
	nextExec         int
	writeSeq         int64
	copyCount        atomic.Int32
	copied           []string
	openBodies       atomic.Int32
	onCopyFrom       func(p string)
	copyStatOverride map[string]container.PathStat
	onPostWrite      func(p string)
}

func (s *streamFSAPI) ready(context.Context) error { return nil }

func (s *streamFSAPI) ContainerInspect(_ context.Context, id string, _ client.ContainerInspectOptions) (client.ContainerInspectResult, error) {
	if !s.alive || id != s.cid {
		return client.ContainerInspectResult{}, notFoundErr{}
	}
	return client.ContainerInspectResult{
		Container: container.InspectResponse{
			ID:     s.cid,
			Config: &container.Config{Labels: map[string]string{s.ownerLabel: "u1"}},
		},
	}, nil
}

func (s *streamFSAPI) ContainerStatPath(_ context.Context, _ string, o client.ContainerStatPathOptions) (client.ContainerStatPathResult, error) {
	if !s.alive {
		return client.ContainerStatPathResult{}, notFoundErr{}
	}
	p := o.Path
	s.mu.Lock()
	defer s.mu.Unlock()
	if target, ok := s.links[p]; ok {
		return client.ContainerStatPathResult{Stat: container.PathStat{Name: path.Base(p), Mode: fs.ModeSymlink, LinkTarget: target}}, nil
	}
	if s.dirs[p] {
		return client.ContainerStatPathResult{Stat: container.PathStat{Name: path.Base(p), Mode: fs.ModeDir | 0o755}}, nil
	}
	if sf, ok := s.streamers[p]; ok {
		return client.ContainerStatPathResult{Stat: container.PathStat{Name: path.Base(p), Mode: 0o644, Size: sf.size, Mtime: sf.mtime}}, nil
	}
	if data, ok := s.files[p]; ok {
		return client.ContainerStatPathResult{Stat: container.PathStat{Name: path.Base(p), Mode: 0o644, Size: int64(len(data)), Mtime: s.mtimes[p]}}, nil
	}
	if _, ok := s.rawTar[p]; ok {
		return client.ContainerStatPathResult{Stat: container.PathStat{Name: path.Base(p), Mode: fs.ModeNamedPipe | 0o644}}, nil
	}
	return client.ContainerStatPathResult{}, notFoundErr{}
}

func (s *streamFSAPI) CopyFromContainer(ctx context.Context, _ string, o client.CopyFromContainerOptions) (client.CopyFromContainerResult, error) {
	p := o.SourcePath
	s.copyCount.Add(1)
	if s.onCopyFrom != nil {
		s.onCopyFrom(p)
	}
	s.mu.Lock()
	s.copied = append(s.copied, p)
	alive := s.alive
	sf, hasStreamer := s.streamers[p]
	raw, hasRaw := s.rawTar[p]
	data, hasFile := s.files[p]
	mtime := s.mtimes[p]
	overrideStat, hasOverride := s.copyStatOverride[p]
	if hasFile {
		data = append([]byte(nil), data...)
	}
	s.mu.Unlock()
	if !alive {
		return client.CopyFromContainerResult{}, notFoundErr{}
	}
	if hasStreamer {
		pst := container.PathStat{Name: path.Base(p), Mode: 0o644, Size: sf.size, Mtime: sf.mtime}
		if hasOverride {
			pst = overrideStat
		}
		return client.CopyFromContainerResult{Content: s.track(sf.open(ctx)), Stat: pst}, nil
	}
	if hasRaw {
		pst := container.PathStat{Name: path.Base(p), Mode: fs.ModeNamedPipe | 0o644}
		if hasOverride {
			pst = overrideStat
		}
		return client.CopyFromContainerResult{Content: s.track(io.NopCloser(bytes.NewReader(raw))), Stat: pst}, nil
	}
	if !hasFile {
		return client.CopyFromContainerResult{}, notFoundErr{}
	}
	pst := container.PathStat{Name: path.Base(p), Mode: 0o644, Size: int64(len(data)), Mtime: mtime}
	if hasOverride {
		pst = overrideStat
	}
	pr, pw := io.Pipe()
	go func() {
		tw := tar.NewWriter(pw)
		hdr := &tar.Header{Name: path.Base(p), Typeflag: tar.TypeReg, Mode: 0o644, Size: int64(len(data))}
		if err := tw.WriteHeader(hdr); err != nil {
			_ = pw.CloseWithError(err)
			return
		}
		for off := 0; off < len(data); off += 16 << 10 {
			if err := ctx.Err(); err != nil {
				_ = pw.CloseWithError(err)
				return
			}
			end := min(len(data), off+16<<10)
			if _, err := tw.Write(data[off:end]); err != nil {
				_ = pw.CloseWithError(err)
				return
			}
		}
		if err := tw.Close(); err != nil {
			_ = pw.CloseWithError(err)
			return
		}
		_ = pw.Close()
	}()
	return client.CopyFromContainerResult{Content: s.track(pr), Stat: pst}, nil
}

func (s *streamFSAPI) ExecCreate(_ context.Context, _ string, opts client.ExecCreateOptions) (client.ExecCreateResult, error) {
	if !s.alive {
		return client.ExecCreateResult{}, notFoundErr{}
	}
	if len(opts.Cmd) < 5 || opts.Cmd[2] != writeScript {
		return client.ExecCreateResult{}, fmt.Errorf("unexpected exec cmd %v", opts.Cmd)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.nextExec++
	id := fmt.Sprintf("exec-%d", s.nextExec)
	if s.execPaths == nil {
		s.execPaths = map[string]string{}
	}
	s.execPaths[id] = opts.Cmd[4]
	return client.ExecCreateResult{ID: id}, nil
}

func (s *streamFSAPI) ExecAttach(_ context.Context, execID string, _ client.ExecAttachOptions) (client.ExecAttachResult, error) {
	s.mu.Lock()
	dst := s.execPaths[execID]
	s.mu.Unlock()
	done := make(chan struct{})
	conn := &stubWriteConn{
		onCloseWrite: func(data []byte) {
			s.mu.Lock()
			if s.files == nil {
				s.files = map[string][]byte{}
			}
			if s.mtimes == nil {
				s.mtimes = map[string]time.Time{}
			}
			if target, ok := s.links[dst]; ok {
				dst = target
			}
			s.writeSeq++
			s.files[dst] = append([]byte(nil), data...)
			s.mtimes[dst] = time.Unix(1700000000+s.writeSeq, 123456789+s.writeSeq).UTC()
			postWrite := s.onPostWrite
			s.mu.Unlock()
			if postWrite != nil {
				postWrite(dst)
			}
			close(done)
		},
	}
	return client.ExecAttachResult{
		HijackedResponse: client.HijackedResponse{
			Conn:   conn,
			Reader: bufio.NewReader(&waitEOFReader{done: done}),
		},
	}, nil
}

func (s *streamFSAPI) ExecInspect(_ context.Context, _ string, _ client.ExecInspectOptions) (client.ExecInspectResult, error) {
	return client.ExecInspectResult{Running: false, PID: 1, ExitCode: 0}, nil
}

type stubWriteConn struct {
	net.Conn
	buf          bytes.Buffer
	once         sync.Once
	onCloseWrite func([]byte)
}

func (c *stubWriteConn) Write(p []byte) (int, error) { return c.buf.Write(p) }

func (c *stubWriteConn) CloseWrite() error {
	c.once.Do(func() { c.onCloseWrite(c.buf.Bytes()) })
	return nil
}

func (c *stubWriteConn) Close() error { return c.CloseWrite() }

type waitEOFReader struct{ done <-chan struct{} }

func (r *waitEOFReader) Read([]byte) (int, error) {
	<-r.done
	return 0, io.EOF
}

type countingReadCloser struct {
	io.ReadCloser
	n atomic.Int64
}

func (c *countingReadCloser) Read(p []byte) (int, error) {
	n, err := c.ReadCloser.Read(p)
	c.n.Add(int64(n))
	return n, err
}

func (s *streamFSAPI) track(rc io.ReadCloser) io.ReadCloser {
	s.openBodies.Add(1)
	return &trackedCloser{ReadCloser: rc, open: &s.openBodies}
}

type trackedCloser struct {
	io.ReadCloser
	open   *atomic.Int32
	closed atomic.Bool
}

func (c *trackedCloser) Close() error {
	if c.closed.CompareAndSwap(false, true) {
		c.open.Add(-1)
	}
	return c.ReadCloser.Close()
}

func newStubFS(t *testing.T, cfg Config, cli *streamFSAPI) (fsys, *world) {
	t.Helper()
	p := newProvider(cli, cfg, slog.New(slog.DiscardHandler))
	cli.ownerLabel = p.ownerLabel()
	if cli.cid == "" {
		cli.cid = "0123456789ab"
	}
	w := &world{p: p, id: cli.cid, ref: execenv.Ref{Provider: p.id, Handle: cli.cid}}
	return fsys{w: w}, w
}

func TestFSStatAndReadStreamingCases(t *testing.T) {
	ctx := context.Background()
	small := []byte("hello streaming docker world!")
	cli := &streamFSAPI{
		alive: true,
		files: map[string][]byte{
			"/empty.txt":       {},
			"/small.txt":       small,
			"/real/target.txt": []byte("target-bytes"),
		},
		dirs:  map[string]bool{"/dir": true},
		links: map[string]string{"/link.txt": "/real/target.txt"},
		rawTar: map[string][]byte{
			"/fifo": buildTar(t, tarItem{hdr: tar.Header{Name: "fifo", Typeflag: tar.TypeFifo, Mode: 0o644}}).Bytes(),
		},
	}
	f, _ := newStubFS(t, Config{}, cli)

	// Empty file.
	info, err := f.Stat(ctx, execenv.Target{Path: "/empty.txt"})
	if err != nil {
		t.Fatalf("Stat empty: %v", err)
	}
	if info.Size != 0 || info.Version != posix.VersionOf(nil) {
		t.Fatalf("Stat empty = %+v, want size 0 version %q", info, posix.VersionOf(nil))
	}
	data, v, err := f.Read(ctx, execenv.Target{Path: "/empty.txt"}, 0, 16)
	if err != nil || len(data) != 0 || v != info.Version {
		t.Fatalf("Read empty = %q %q %v, want empty %q nil", data, v, err, info.Version)
	}

	// Small file across offsets and lengths.
	sinfo, err := f.Stat(ctx, execenv.Target{Path: "/small.txt"})
	if err != nil {
		t.Fatalf("Stat small: %v", err)
	}
	if sinfo.Size != int64(len(small)) || sinfo.Version != posix.VersionOf(small) {
		t.Fatalf("Stat small = %+v, want size %d version %q", sinfo, len(small), posix.VersionOf(small))
	}
	for _, tc := range []struct {
		off, max int64
		want     string
	}{
		{0, 100, string(small)},
		{0, 5, string(small[:5])},
		{6, 9, string(small[6:15])},
		{20, 100, string(small[20:])},
		{int64(len(small)), 10, ""},
		{int64(len(small)) + 10, 10, ""},
	} {
		b, rv, err := f.Read(ctx, execenv.Target{Path: "/small.txt"}, tc.off, tc.max)
		if err != nil {
			t.Fatalf("Read(%d,%d): %v", tc.off, tc.max, err)
		}
		if string(b) != tc.want || rv != sinfo.Version {
			t.Fatalf("Read(%d,%d) = %q %q, want %q %q", tc.off, tc.max, b, rv, tc.want, sinfo.Version)
		}
	}

	// Symlink resolves to target for both Stat and Read.
	cli.copied = nil
	linfo, err := f.Stat(ctx, execenv.Target{Path: "/link.txt"})
	if err != nil {
		t.Fatalf("Stat symlink: %v", err)
	}
	wantLinkVer := posix.VersionOf([]byte("target-bytes"))
	if linfo.Name != "link.txt" || linfo.Size != 12 || linfo.Version != wantLinkVer {
		t.Fatalf("Stat symlink = %+v, want link.txt size 12 ver %q", linfo, wantLinkVer)
	}
	b, lv, err := f.Read(ctx, execenv.Target{Path: "/link.txt"}, 7, 5)
	if err != nil || string(b) != "bytes" || lv != wantLinkVer {
		t.Fatalf("Read symlink = %q %q %v, want bytes %q nil", b, lv, err, wantLinkVer)
	}
	if len(cli.copied) != 2 || cli.copied[0] != "/real/target.txt" || cli.copied[1] != "/real/target.txt" {
		t.Fatalf("symlink copies = %v, want two copies of /real/target.txt", cli.copied)
	}

	// Directory: Stat skips CopyFromContainer; Read errors.
	before := cli.copyCount.Load()
	dinfo, err := f.Stat(ctx, execenv.Target{Path: "/dir"})
	if err != nil || !dinfo.IsDir || dinfo.Version != "" {
		t.Fatalf("Stat dir = %+v %v", dinfo, err)
	}
	if cli.copyCount.Load() != before {
		t.Fatalf("Stat dir called CopyFromContainer")
	}
	if _, _, err := f.Read(ctx, execenv.Target{Path: "/dir"}, 0, 10); err == nil || !strings.Contains(err.Error(), "directory") {
		t.Fatalf("Read dir err = %v, want directory error", err)
	}

	// Non-regular entry in tar fails cleanly.
	if _, _, err := f.Read(ctx, execenv.Target{Path: "/fifo"}, 0, 10); err == nil || !strings.Contains(err.Error(), "not a regular file") {
		t.Fatalf("Read fifo err = %v, want not a regular file", err)
	}

	// Invalid Read parameters fail without touching daemon.
	before = cli.copyCount.Load()
	if _, _, err := f.Read(ctx, execenv.Target{Path: "/small.txt"}, -1, 10); err == nil {
		t.Fatal("Read with negative off succeeded")
	}
	if _, _, err := f.Read(ctx, execenv.Target{Path: "/small.txt"}, 0, 0); err == nil {
		t.Fatal("Read with zero max succeeded")
	}
	if cli.copyCount.Load() != before {
		t.Fatal("invalid Read called CopyFromContainer")
	}

	// Missing file when container is alive is fs.ErrNotExist, not ErrNotFound.
	if _, err := f.Stat(ctx, execenv.Target{Path: "/nope"}); !errors.Is(err, fs.ErrNotExist) || errors.Is(err, execenv.ErrNotFound) {
		t.Fatalf("Stat missing = %v, want fs.ErrNotExist only", err)
	}
	if _, _, err := f.Read(ctx, execenv.Target{Path: "/nope"}, 0, 10); !errors.Is(err, fs.ErrNotExist) || errors.Is(err, execenv.ErrNotFound) {
		t.Fatalf("Read missing = %v, want fs.ErrNotExist only", err)
	}
	if ver, exists, err := f.current(ctx, "/nope"); err != nil || exists || ver != "" {
		t.Fatalf("current missing = %q %v %v, want empty false nil", ver, exists, err)
	}

	// Missing container maps to execenv.ErrNotFound.
	cli.alive = false
	if _, err := f.Stat(ctx, execenv.Target{Path: "/small.txt"}); !errors.Is(err, execenv.ErrNotFound) {
		t.Fatalf("Stat gone container = %v, want ErrNotFound", err)
	}
	if _, _, err := f.Read(ctx, execenv.Target{Path: "/small.txt"}, 0, 10); !errors.Is(err, execenv.ErrNotFound) {
		t.Fatalf("Read gone container = %v, want ErrNotFound", err)
	}
	if _, _, err := f.current(ctx, "/small.txt"); !errors.Is(err, execenv.ErrNotFound) {
		t.Fatalf("current gone container = %v, want ErrNotFound", err)
	}

	// Context cancellation mid-stream aborts Read with context.Canceled after
	// archive bytes have already started streaming.
	cli.alive = true
	cctx, cancel := context.WithCancel(ctx)
	defer cancel()
	var cr *cancelAfterReader
	cli.streamers = map[string]streamFile{
		"/cancel.bin": {
			size: 64 << 10,
			open: func(context.Context) io.ReadCloser {
				cr = &cancelAfterReader{
					r:           newStreamTar(t, "cancel.bin", bytes.Repeat([]byte("z"), 4<<10), 64<<10),
					cancel:      cancel,
					cancelAfter: 4 << 10,
				}
				return cr
			},
		},
	}
	if _, _, err := f.Read(cctx, execenv.Target{Path: "/cancel.bin"}, 0, 64<<10); !errors.Is(err, context.Canceled) {
		t.Fatalf("mid-stream canceled Read = %v, want context.Canceled", err)
	}
	if cr == nil || cr.readBytes.Load() < 4<<10 {
		t.Fatalf("cancel fired before mid-stream bytes were returned: %+v", cr)
	}

	if open := cli.openBodies.Load(); open != 0 {
		t.Fatalf("leaked %d unclosed archive readers", open)
	}
}

func TestFSStatAndReadLargeFileExceedsMemoryBytes(t *testing.T) {
	ctx := context.Background()
	payload := make([]byte, 256<<10)
	r := rand.NewChaCha8([32]byte{7})
	r.Read(payload)
	wantVer := posix.VersionOf(payload)

	cli := &streamFSAPI{
		alive: true,
		files: map[string][]byte{"/huge.bin": payload},
	}
	// MemoryBytes is 4x smaller than the file; Stat, current and Read must all
	// stream the full file without being capped by container MemoryBytes.
	f, _ := newStubFS(t, Config{MemoryBytes: 64 << 10}, cli)
	tg := execenv.Target{Path: "/huge.bin"}

	info, err := f.Stat(ctx, tg)
	if err != nil {
		t.Fatalf("Stat large file: %v", err)
	}
	if info.Size != int64(len(payload)) || info.Version != wantVer {
		t.Fatalf("Stat = %+v, want size %d version %q", info, len(payload), wantVer)
	}

	cur, exists, err := f.current(ctx, tg.Path)
	if err != nil || !exists || cur != wantVer {
		t.Fatalf("current = %q %v %v, want %q true nil", cur, exists, err, wantVer)
	}

	// Reading a middle slice returns only the requested bytes plus the full-file Version.
	off, want := int64(100<<10), int64(32<<10)
	slice, v, err := f.Read(ctx, tg, off, want)
	if err != nil {
		t.Fatalf("Read middle slice: %v", err)
	}
	if !bytes.Equal(slice, payload[off:off+want]) || v != wantVer {
		t.Fatalf("Read slice len=%d ver=%q, want len=%d ver=%q", len(slice), v, want, wantVer)
	}

	// A Read requesting more than container MemoryBytes is not truncated by
	// MemoryBytes; the caller's max governs the returned slice.
	full, fv, err := f.Read(ctx, tg, 0, int64(len(payload)))
	if err != nil {
		t.Fatalf("Read full: %v", err)
	}
	if !bytes.Equal(full, payload) || fv != wantVer {
		t.Fatalf("Read full len=%d ver=%q, want %d %q", len(full), fv, len(payload), wantVer)
	}

	if open := cli.openBodies.Load(); open != 0 {
		t.Fatalf("leaked %d unclosed archive readers", open)
	}
}

type repeatReader struct {
	pattern []byte
	pos     int
	rem     int64
}

func (r *repeatReader) Read(p []byte) (int, error) {
	if r.rem <= 0 {
		return 0, io.EOF
	}
	if int64(len(p)) > r.rem {
		p = p[:r.rem]
	}
	n := copy(p, r.pattern[r.pos:])
	r.pos += n
	if r.pos == len(r.pattern) {
		r.pos = 0
	}
	r.rem -= int64(n)
	return n, nil
}

// newStreamTar emits a tar header, size payload bytes repeating pattern, and
// padding plus the 1024-byte tar trailer without materializing the payload.
func newStreamTar(t *testing.T, name string, pattern []byte, size int64) io.ReadCloser {
	t.Helper()
	var hdr bytes.Buffer
	tw := tar.NewWriter(&hdr)
	if err := tw.WriteHeader(&tar.Header{Name: name, Typeflag: tar.TypeReg, Mode: 0o644, Size: size}); err != nil {
		t.Fatal(err)
	}
	pad := (-size) & 511
	return io.NopCloser(io.MultiReader(
		bytes.NewReader(hdr.Bytes()),
		&repeatReader{pattern: pattern, rem: size},
		bytes.NewReader(make([]byte, pad+1024)),
	))
}

type cancelAfterReader struct {
	r           io.ReadCloser
	cancel      context.CancelFunc
	cancelAfter int64
	readBytes   atomic.Int64
}

func (c *cancelAfterReader) Read(p []byte) (int, error) {
	cur := c.readBytes.Load()
	if cur >= c.cancelAfter {
		c.cancel()
		return 0, errors.New("stream aborted")
	}
	if rem := c.cancelAfter - cur; int64(len(p)) > rem {
		p = p[:rem]
	}
	n, err := c.r.Read(p)
	c.readBytes.Add(int64(n))
	return n, err
}

func (c *cancelAfterReader) Close() error { return c.r.Close() }

func TestFSTieredVersionAndEarlyStopOver512MiB(t *testing.T) {
	ctx := context.Background()
	const fileSize int64 = (512 << 20) + (1 << 20)
	mtime := time.Unix(1700000123, 987654321).UTC()
	wantVer := execenv.Version(fmt.Sprintf("m:%d:%d", fileSize, mtime.UnixNano()))

	var pattern [32 << 10]byte
	for i := range pattern {
		pattern[i] = byte(i*31 + 17)
	}
	var lastReader *countingReadCloser
	cli := &streamFSAPI{
		alive: true,
		links: map[string]string{"/link513m.bin": "/over512m.bin"},
		streamers: map[string]streamFile{
			"/over512m.bin": {
				size:  fileSize,
				mtime: mtime,
				open: func(context.Context) io.ReadCloser {
					lastReader = &countingReadCloser{
						ReadCloser: newStreamTar(t, "over512m.bin", pattern[:], fileSize),
					}
					return lastReader
				},
			},
		},
	}
	f, w := newStubFS(t, Config{}, cli)
	if w.p.cfg.MemoryBytes != Defaults.MemoryBytes {
		t.Fatalf("default MemoryBytes = %d, want %d", w.p.cfg.MemoryBytes, Defaults.MemoryBytes)
	}
	tg := execenv.Target{Path: "/over512m.bin"}

	// Stat and current return m:<size>:<mtime_ns> with zero CopyFromContainer calls.
	info, err := f.Stat(ctx, tg)
	if err != nil {
		t.Fatalf("Stat 513 MiB: %v", err)
	}
	if info.Size != fileSize || info.Version != wantVer {
		t.Fatalf("Stat = %+v, want size %d version %q", info, fileSize, wantVer)
	}
	linfo, err := f.Stat(ctx, execenv.Target{Path: "/link513m.bin"})
	if err != nil || linfo.Name != "link513m.bin" || linfo.Size != fileSize || linfo.Version != wantVer {
		t.Fatalf("Stat symlink 513 MiB = %+v %v, want size %d version %q", linfo, err, fileSize, wantVer)
	}
	cur, exists, err := f.current(ctx, tg.Path)
	if err != nil || !exists || cur != wantVer {
		t.Fatalf("current 513 MiB = %q %v %v, want %q true nil", cur, exists, err, wantVer)
	}
	if copies := cli.copyCount.Load(); copies != 0 {
		t.Fatalf("Stat/current CopyFromContainer calls = %d, want 0", copies)
	}

	// Read(0, 128 KiB) stops early after reading ~128 KiB (< 256 KiB) and closes rc.
	wantHead := bytes.Repeat(pattern[:], 4) // 128 KiB
	got, v, err := f.Read(ctx, tg, 0, 128<<10)
	if err != nil {
		t.Fatalf("Read 513 MiB head: %v", err)
	}
	if !bytes.Equal(got, wantHead) || v != wantVer {
		t.Fatalf("Read head len=%d ver=%q, want %d %q", len(got), v, len(wantHead), wantVer)
	}
	if lastReader == nil || lastReader.n.Load() >= 256<<10 {
		t.Fatalf("underlying reader read %d bytes, want < %d", lastReader.n.Load(), 256<<10)
	}
	if open := cli.openBodies.Load(); open != 0 {
		t.Fatalf("leaked %d unclosed archive readers after head read", open)
	}

	// Non-zero offset read also stops early without draining the rest of the 513 MiB tar.
	gotMid, mv, err := f.Read(ctx, tg, 64<<10, 64<<10)
	if err != nil {
		t.Fatalf("Read 513 MiB offset 64 KiB: %v", err)
	}
	if !bytes.Equal(gotMid, bytes.Repeat(pattern[:], 2)) || mv != wantVer {
		t.Fatalf("Read mid len=%d ver=%q, want %d %q", len(gotMid), mv, 64<<10, wantVer)
	}
	if lastReader.n.Load() >= 256<<10 {
		t.Fatalf("mid read consumed %d bytes, want < %d", lastReader.n.Load(), 256<<10)
	}

	// Reads at or past EOF make 0 CopyFromContainer calls and return metaVersion.
	before := cli.copyCount.Load()
	for _, off := range []int64{fileSize, fileSize + 100} {
		b, ev, err := f.Read(ctx, tg, off, 100)
		if err != nil || len(b) != 0 || ev != wantVer {
			t.Fatalf("Read(%d, 100) = len=%d ver=%q err=%v, want empty %q nil", off, len(b), ev, err, wantVer)
		}
	}
	if copies := cli.copyCount.Load(); copies != before {
		t.Fatalf("EOF Read CopyFromContainer calls = %d, want 0", copies-before)
	}
	if open := cli.openBodies.Load(); open != 0 {
		t.Fatalf("leaked %d unclosed archive readers", open)
	}
}

func TestFSReadSinglePassOver4MiB(t *testing.T) {
	ctx := context.Background()
	payload := make([]byte, 5<<20)
	r := rand.NewChaCha8([32]byte{9})
	r.Read(payload)
	mtime := time.Unix(1700000555, 111222333).UTC()
	wantVer := posix.MetaVersion(int64(len(payload)), mtime)

	cli := &streamFSAPI{
		alive:  true,
		files:  map[string][]byte{"/five.bin": payload},
		mtimes: map[string]time.Time{"/five.bin": mtime},
	}
	f, w := newStubFS(t, Config{}, cli)
	tg := execenv.Target{Path: "/five.bin", DisplayPath: "five.bin"}

	// Direct Read for 5 MiB completes in one CopyFromContainer transfer.
	got, v, err := f.Read(ctx, tg, 0, 16<<20+1)
	if err != nil {
		t.Fatalf("Read 5 MiB: %v", err)
	}
	if !bytes.Equal(got, payload) || v != wantVer {
		t.Fatalf("Read 5 MiB len=%d ver=%q, want %d %q", len(got), v, len(payload), wantVer)
	}
	if copies := cli.copyCount.Load(); copies != 1 {
		t.Fatalf("CopyFromContainer calls = %d, want 1", copies)
	}

	// execenv.ReadFile reads the entire 5 MiB in a single CopyFromContainer
	// transfer because the trailing EOF Read at off == size short-circuits.
	cli.copyCount.Store(0)
	full, fv, err := execenv.ReadFile(ctx, w.FS(), tg, 16<<20)
	if err != nil {
		t.Fatalf("ReadFile 5 MiB: %v", err)
	}
	if !bytes.Equal(full, payload) || fv != wantVer {
		t.Fatalf("ReadFile 5 MiB len=%d ver=%q, want %d %q", len(full), fv, len(payload), wantVer)
	}
	if copies := cli.copyCount.Load(); copies != 1 {
		t.Fatalf("ReadFile CopyFromContainer calls = %d, want 1", copies)
	}

	if open := cli.openBodies.Load(); open != 0 {
		t.Fatalf("leaked %d unclosed archive readers", open)
	}
}

func TestFSWriteStatReadVersionConsistency(t *testing.T) {
	ctx := context.Background()
	cases := []struct {
		name           string
		path           string
		size           int
		chunk          int64
		wantMeta       bool
		wantStatCopies int32
	}{
		{"small_256KiB", "/small256k.bin", posix.ContentHashMax, 64 << 10, false, 1},
		{"large_300KiB", "/large300k.bin", 300 << 10, 7777, true, 0},
	}
	for i, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			data := make([]byte, tc.size)
			r := rand.NewChaCha8([32]byte{byte(20 + i)})
			r.Read(data)

			cli := &streamFSAPI{alive: true}
			f, _ := newStubFS(t, Config{}, cli)
			tg := execenv.Target{Path: tc.path, DisplayPath: path.Base(tc.path)}

			v, err := f.Write(ctx, tg, data, execenv.CreateIfAbsent())
			if err != nil {
				t.Fatalf("Write: %v", err)
			}
			if tc.wantMeta {
				if !strings.HasPrefix(string(v), fmt.Sprintf("m:%d:", tc.size)) {
					t.Fatalf("Write version = %q, want m:%d:<mtime_ns>", v, tc.size)
				}
			} else if v != posix.VersionOf(data) {
				t.Fatalf("Write version = %q, want SHA-256 %q", v, posix.VersionOf(data))
			}

			// Stat and current match Write's version.
			cli.copyCount.Store(0)
			info, err := f.Stat(ctx, tg)
			if err != nil {
				t.Fatalf("Stat: %v", err)
			}
			if info.Size != int64(tc.size) || info.Version != v {
				t.Fatalf("Stat = size %d ver %q, want %d %q", info.Size, info.Version, tc.size, v)
			}
			if copies := cli.copyCount.Load(); copies != tc.wantStatCopies {
				t.Fatalf("Stat CopyFromContainer calls = %d, want %d", copies, tc.wantStatCopies)
			}

			cli.copyCount.Store(0)
			cur, exists, err := f.current(ctx, tg.Path)
			if err != nil || !exists || cur != v {
				t.Fatalf("current = %q %v %v, want %q true nil", cur, exists, err, v)
			}
			if copies := cli.copyCount.Load(); copies != tc.wantStatCopies {
				t.Fatalf("current CopyFromContainer calls = %d, want %d", copies, tc.wantStatCopies)
			}

			// Chunked Read matches Write/Stat version on every chunk and reassembles exact bytes.
			var got []byte
			for off := int64(0); off < int64(len(data)); {
				b, bv, err := f.Read(ctx, tg, off, tc.chunk)
				if err != nil {
					t.Fatalf("Read(%d): %v", off, err)
				}
				if len(b) == 0 || int64(len(b)) > tc.chunk || bv != v {
					t.Fatalf("Read(%d) = len %d ver %q, want (0,%d] %q", off, len(b), bv, tc.chunk, v)
				}
				got = append(got, b...)
				off += int64(len(b))
			}
			if !bytes.Equal(got, data) {
				t.Fatal("concatenated chunked reads differ from written payload")
			}

			// EOF Read returns empty slice with the same version (0 copies for > 256 KiB).
			cli.copyCount.Store(0)
			eofBytes, eofVer, err := f.Read(ctx, tg, int64(len(data)), 16)
			if err != nil || len(eofBytes) != 0 || eofVer != v {
				t.Fatalf("EOF Read = len %d ver %q err %v, want 0 %q nil", len(eofBytes), eofVer, err, v)
			}
			if tc.wantMeta && cli.copyCount.Load() != 0 {
				t.Fatalf("large EOF Read made %d CopyFromContainer calls, want 0", cli.copyCount.Load())
			}

			// Optimistic guard with matching version succeeds; stale version conflicts.
			updated := append([]byte(nil), data...)
			updated[0] ^= 0xff
			cli.copyCount.Store(0)
			v2, err := f.Write(ctx, tg, updated, execenv.IfVersion(v))
			if err != nil {
				t.Fatalf("guarded Write: %v", err)
			}
			if v2 == v {
				t.Fatalf("guarded Write version did not change: %q", v2)
			}
			if tc.wantMeta && cli.copyCount.Load() != 0 {
				t.Fatalf("large guarded Write made %d CopyFromContainer calls, want 0", cli.copyCount.Load())
			}
			if _, err := f.Write(ctx, tg, data, execenv.IfVersion(v)); !errors.Is(err, execenv.ErrVersionConflict) {
				t.Fatalf("stale guarded Write err = %v, want ErrVersionConflict", err)
			}
			if open := cli.openBodies.Load(); open != 0 {
				t.Fatalf("leaked %d unclosed archive readers", open)
			}
		})
	}
}

func TestFSReadCopyFromStatRaceAndSizeMismatch(t *testing.T) {
	ctx := context.Background()

	t.Run("replaced_large_uses_copy_pathstat_version", func(t *testing.T) {
		t1 := time.Unix(1700001000, 100).UTC()
		t2 := time.Unix(1700002000, 200).UTC()
		oldData := bytes.Repeat([]byte("A"), 400<<10)
		newData := bytes.Repeat([]byte("B"), 350<<10)

		var cli *streamFSAPI
		cli = &streamFSAPI{
			alive:  true,
			files:  map[string][]byte{"/race.bin": oldData},
			mtimes: map[string]time.Time{"/race.bin": t1},
			onCopyFrom: func(p string) {
				cli.mu.Lock()
				cli.files[p] = newData
				cli.mtimes[p] = t2
				cli.mu.Unlock()
			},
		}
		f, _ := newStubFS(t, Config{}, cli)
		got, v, err := f.Read(ctx, execenv.Target{Path: "/race.bin"}, 0, 16)
		if err != nil {
			t.Fatalf("Read: %v", err)
		}
		wantVer := posix.MetaVersion(int64(len(newData)), t2)
		if string(got) != string(newData[:16]) || v != wantVer {
			t.Fatalf("Read = %q ver=%q, want %q ver=%q", got, v, newData[:16], wantVer)
		}
		if open := cli.openBodies.Load(); open != 0 {
			t.Fatalf("leaked %d unclosed archive readers", open)
		}
	})

	t.Run("shrunk_below_threshold_returns_sha256_and_conflicts_mid_stream", func(t *testing.T) {
		t1 := time.Unix(1700003000, 300).UTC()
		bigData := bytes.Repeat([]byte("L"), 400<<10)
		smallData := []byte("tiny-after-truncate")

		// Standalone Read: large at statPath, shrunk to <= 256 KiB before CopyFromContainer.
		var cli *streamFSAPI
		cli = &streamFSAPI{
			alive:  true,
			files:  map[string][]byte{"/shrink.bin": bigData},
			mtimes: map[string]time.Time{"/shrink.bin": t1},
			onCopyFrom: func(p string) {
				cli.mu.Lock()
				cli.files[p] = smallData
				cli.mtimes[p] = t1.Add(time.Second)
				cli.mu.Unlock()
			},
		}
		f, _ := newStubFS(t, Config{}, cli)
		got, v, err := f.Read(ctx, execenv.Target{Path: "/shrink.bin"}, 0, 64)
		if err != nil {
			t.Fatalf("Read after shrink: %v", err)
		}
		if string(got) != string(smallData) || v != posix.VersionOf(smallData) {
			t.Fatalf("Read after shrink = %q ver=%q, want %q SHA-256 %q", got, v, smallData, posix.VersionOf(smallData))
		}

		// Mid-stream via execenv.NewReader: chunk 1 reads large metaVersion, then
		// file shrinks to <= 256 KiB between statPath and CopyFromContainer on chunk 2.
		var copies atomic.Int32
		var cli2 *streamFSAPI
		cli2 = &streamFSAPI{
			alive:  true,
			files:  map[string][]byte{"/stream.bin": bigData},
			mtimes: map[string]time.Time{"/stream.bin": t1},
			onCopyFrom: func(p string) {
				if copies.Add(1) == 2 {
					cli2.mu.Lock()
					cli2.files[p] = smallData
					cli2.mtimes[p] = t1.Add(time.Second)
					cli2.mu.Unlock()
				}
			},
		}
		_, w2 := newStubFS(t, Config{}, cli2)
		tg := execenv.Target{Path: "/stream.bin", DisplayPath: "stream.bin"}
		r, rv, err := execenv.NewReader(ctx, w2.FS(), tg)
		if err != nil {
			t.Fatalf("NewReader: %v", err)
		}
		if !strings.HasPrefix(string(rv), "m:") {
			t.Fatalf("initial version = %q, want m:...", rv)
		}
		first := make([]byte, 128<<10)
		if _, err := io.ReadFull(r, first); err != nil {
			t.Fatalf("drain first chunk: %v", err)
		}
		buf := make([]byte, 64<<10)
		if _, err := r.Read(buf); !errors.Is(err, execenv.ErrVersionConflict) {
			t.Fatalf("refill after shrink err = %v, want ErrVersionConflict", err)
		}
		if open := cli.openBodies.Load() + cli2.openBodies.Load(); open != 0 {
			t.Fatalf("leaked %d unclosed archive readers", open)
		}
	})

	t.Run("tar_header_size_mismatch_returns_version_conflict", func(t *testing.T) {
		t1 := time.Unix(1700004000, 400).UTC()
		// statPath and CopyFromContainer PathStat report 400 KiB, while the tar
		// entry header reports 300 KiB (shrunk mid-archive). Even when off >= hdr.Size
		// (350 KiB >= 300 KiB), Read must fail with ErrVersionConflict instead of
		// returning clean EOF with the stale PathStat version.
		actual := bytes.Repeat([]byte("S"), 300<<10)
		staleStat := container.PathStat{Name: "mismatch.bin", Mode: 0o644, Size: 400 << 10, Mtime: t1}
		cli := &streamFSAPI{
			alive: true,
			streamers: map[string]streamFile{
				"/mismatch.bin": {
					size:  400 << 10,
					mtime: t1,
					open: func(context.Context) io.ReadCloser {
						return newStreamTar(t, "mismatch.bin", actual[:32<<10], int64(len(actual)))
					},
				},
			},
			copyStatOverride: map[string]container.PathStat{"/mismatch.bin": staleStat},
		}
		f, _ := newStubFS(t, Config{}, cli)
		if _, _, err := f.Read(ctx, execenv.Target{Path: "/mismatch.bin"}, 350<<10, 64<<10); !errors.Is(err, execenv.ErrVersionConflict) {
			t.Fatalf("Read with tar hdr.Size != pst.Size err = %v, want ErrVersionConflict", err)
		}
		if open := cli.openBodies.Load(); open != 0 {
			t.Fatalf("leaked %d unclosed archive readers", open)
		}
	})
}

func TestFSWriteLargeVanishedBeforeStat(t *testing.T) {
	ctx := context.Background()
	data := bytes.Repeat([]byte("V"), 300<<10)
	var cli *streamFSAPI
	cli = &streamFSAPI{
		alive: true,
		onPostWrite: func(p string) {
			cli.mu.Lock()
			delete(cli.files, p)
			delete(cli.mtimes, p)
			cli.mu.Unlock()
		},
	}
	f, _ := newStubFS(t, Config{}, cli)
	_, err := f.Write(ctx, execenv.Target{Path: "/vanish.bin", DisplayPath: "vanish.bin"}, data, execenv.CreateIfAbsent())
	if err == nil {
		t.Fatal("Write succeeded when file vanished before version stat")
	}
	if errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("Write err = %v, must not wrap fs.ErrNotExist", err)
	}
	if !strings.Contains(err.Error(), "file vanished before version stat") {
		t.Fatalf("Write err = %v, want vanished message", err)
	}
}
