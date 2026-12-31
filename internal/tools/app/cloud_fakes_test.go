//go:build darwin || linux

package app_test

import (
	"archive/tar"
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"path"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/iotest"
	"time"

	"github.com/mochyai/mochy/internal/execenv"
	filesapp "github.com/mochyai/mochy/internal/files/app"
	filesdomain "github.com/mochyai/mochy/internal/files/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/tool"
	"github.com/mochyai/mochy/internal/toolrt"
	"github.com/mochyai/mochy/internal/tools/app"
)

// memWorld is a world whose FS is in memory. With trees it moves whole
// trees as tar streams as a container does (TreeArchiver/TreeExtractor);
// without, it moves files one at a time as a user machine does.
type memWorld struct{ fs *memFS }

func (w memWorld) Capabilities() execenv.Capabilities {
	return execenv.Capabilities{FS: true, Process: true}
}
func (w memWorld) FS() execenv.FS {
	if w.fs.trees {
		return treesFS{w.fs}
	}
	return w.fs
}
func (w memWorld) Process() execenv.Process                         { return nil }
func (w memWorld) Browser(context.Context) (execenv.Browser, error) { return nil, nil }
func (w memWorld) Ref() execenv.Ref                                 { return execenv.Ref{Provider: "mem", Handle: "w"} }

// batchReaderWorld exposes batchReaderFS (FS + BatchReader, without Trees) so
// tests can exercise batchPush's small-file batched read path directly.
type batchReaderWorld struct{ fs *batchReaderFS }

func (w batchReaderWorld) Capabilities() execenv.Capabilities {
	return execenv.Capabilities{FS: true, Process: true}
}
func (w batchReaderWorld) FS() execenv.FS                                   { return w.fs }
func (w batchReaderWorld) Process() execenv.Process                         { return nil }
func (w batchReaderWorld) Browser(context.Context) (execenv.Browser, error) { return nil, nil }
func (w batchReaderWorld) Ref() execenv.Ref                                 { return execenv.Ref{Provider: "mem", Handle: "wb"} }

type batchReaderFS struct {
	*memFS
	batchReads atomic.Int32
	batchFiles atomic.Int32
	batchErr   error
	onBatch    func(ctx context.Context, ts []execenv.Target) ([][]byte, error)
}

var _ execenv.BatchReader = (*batchReaderFS)(nil)

func (f *batchReaderFS) Extensions(context.Context) (execenv.FSExtensions, error) {
	return execenv.FSExtensions{BatchReader: f}, nil
}

func newBatchReaderFS(files map[string]string) *batchReaderFS {
	return &batchReaderFS{memFS: newMemFS(false, files)}
}

func (f *batchReaderFS) ReadFiles(ctx context.Context, ts []execenv.Target) ([][]byte, error) {
	f.batchReads.Add(1)
	f.batchFiles.Add(int32(len(ts)))
	if f.onBatch != nil {
		return f.onBatch(ctx, ts)
	}
	if f.batchErr != nil {
		return nil, f.batchErr
	}
	out := make([][]byte, len(ts))
	f.mu.Lock()
	defer f.mu.Unlock()
	for i, t := range ts {
		if err := f.readErr[t.Path]; err != nil {
			return nil, err
		}
		b, ok := f.files[t.Path]
		if !ok {
			return nil, fmt.Errorf("%s: %w", t.Path, fs.ErrNotExist)
		}
		out[i] = bytes.Clone(b)
	}
	return out, nil
}

type memFS struct {
	trees bool
	mu    sync.Mutex
	files map[string][]byte // absolute path → content
	links map[string]string // symbolic links: absolute path → target
	// rawArchive, when set, is what Archive returns.
	rawArchive []byte
	archiveErr error
	extractErr error
	writeErr   error
	walkSpecs  []execenv.WalkSpec
	omitHash   map[string]bool
	readErr    map[string]error
	onRead     func(ctx context.Context, path string) error
	reads      atomic.Int32 // files read from the start
	writes     atomic.Int32
	walks      atomic.Int32
	extracts   atomic.Int32
}

func newMemFS(trees bool, files map[string]string) *memFS {
	f := &memFS{trees: trees, files: map[string][]byte{}, links: map[string]string{}}
	for p, c := range files {
		f.files[p] = []byte(c)
	}
	return f
}

func (f *memFS) file(p string) (string, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	b, ok := f.files[p]
	return string(b), ok
}

func (f *memFS) Resolve(_ context.Context, p string) (execenv.Target, error) {
	full := path.Clean(p)
	if !path.IsAbs(p) {
		full = path.Join("/root", p)
	}
	return execenv.Target{Path: full, DisplayPath: full}, nil
}

func (f *memFS) isDir(p string) bool {
	for q := range f.files {
		if strings.HasPrefix(q, p+"/") {
			return true
		}
	}
	return false
}

func (f *memFS) Stat(_ context.Context, t execenv.Target) (execenv.Info, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if b, ok := f.files[t.Path]; ok {
		return execenv.Info{Name: path.Base(t.Path), Size: int64(len(b)), Mode: 0o644}, nil
	}
	if f.isDir(t.Path) {
		return execenv.Info{Name: path.Base(t.Path), Mode: fs.ModeDir | 0o755, IsDir: true}, nil
	}
	return execenv.Info{}, fmt.Errorf("%s: %w", t.Path, fs.ErrNotExist)
}

func (f *memFS) lastWalkSpec(t *testing.T) execenv.WalkSpec {
	t.Helper()
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.walkSpecs) == 0 {
		t.Fatal("Walk was not called")
	}
	return f.walkSpecs[len(f.walkSpecs)-1]
}

func (f *memFS) Read(ctx context.Context, t execenv.Target, off, max int64) ([]byte, execenv.Version, error) {
	if off == 0 {
		f.reads.Add(1) // one per file read, however many chunks
		f.mu.Lock()
		hook := f.onRead
		f.mu.Unlock()
		if hook != nil {
			if err := hook(ctx, t.Path); err != nil {
				return nil, "", err
			}
		}
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.readErr[t.Path]; err != nil {
		return nil, "", err
	}
	b, ok := f.files[t.Path]
	if !ok {
		return nil, "", fmt.Errorf("%s: %w", t.Path, fs.ErrNotExist)
	}
	if off >= int64(len(b)) {
		return nil, "v", nil
	}
	return b[off:min(int64(len(b)), off+max)], "v", nil
}

func (f *memFS) Write(_ context.Context, t execenv.Target, data []byte, _ execenv.Guard) (execenv.Version, error) {
	f.writes.Add(1)
	if f.writeErr != nil {
		return "", f.writeErr
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.files[t.Path] = bytes.Clone(data)
	return "v", nil
}

func (f *memFS) Remove(context.Context, execenv.Target, execenv.Guard) error {
	return execenv.ErrUnsupported
}

func (f *memFS) ReadDir(_ context.Context, t execenv.Target) ([]execenv.Info, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if !f.isDir(t.Path) {
		return nil, fmt.Errorf("%s: %w", t.Path, fs.ErrNotExist)
	}
	seen := map[string]execenv.Info{}
	for q, b := range f.files {
		rest, ok := strings.CutPrefix(q, t.Path+"/")
		if !ok {
			continue
		}
		name, deeper, _ := strings.Cut(rest, "/")
		if deeper != "" {
			seen[name] = execenv.Info{Name: name, Mode: fs.ModeDir | 0o755, IsDir: true}
		} else {
			seen[name] = execenv.Info{Name: name, Size: int64(len(b)), Mode: 0o644}
		}
	}
	for q := range f.links {
		if rest, ok := strings.CutPrefix(q, t.Path+"/"); ok && !strings.Contains(rest, "/") {
			seen[rest] = execenv.Info{Name: rest, Mode: fs.ModeSymlink | 0o777}
		}
	}
	var out []execenv.Info
	for _, n := range slices.Sorted(func(yield func(string) bool) {
		for k := range seen {
			if !yield(k) {
				return
			}
		}
	}) {
		out = append(out, seen[n])
	}
	return out, nil
}

func (f *memFS) Walk(_ context.Context, t execenv.Target, spec execenv.WalkSpec) (execenv.WalkResult, error) {
	f.walks.Add(1)
	res, err := execenv.CompileWalkRegex(spec.MatchRegex)
	if err != nil {
		return execenv.WalkResult{}, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.walkSpecs = append(f.walkSpecs, spec)
	if !f.isDir(t.Path) {
		return execenv.WalkResult{}, fmt.Errorf("%s: %w", t.Path, fs.ErrNotExist)
	}
	var keys []string
	prefix := t.Path + "/"
	if t.Path == "/" {
		prefix = "/"
	}
	for p := range f.files {
		if strings.HasPrefix(p, prefix) {
			keys = append(keys, p)
		}
	}
	slices.Sort(keys)
	var (
		out   execenv.WalkResult
		bytes int64
	)
	for _, p := range keys {
		rel := strings.TrimPrefix(p, prefix)
		if !execenv.MatchWalkRegex(res, rel) {
			continue
		}
		b := f.files[p]
		entry := execenv.WalkEntry{Rel: rel, Size: int64(len(b))}
		if spec.HashUpTo > 0 && int64(len(b)) <= spec.HashUpTo && !f.omitHash[rel] {
			sum := sha256.Sum256(b)
			entry.SHA256 = sum[:]
		}
		if spec.MaxMatches > 0 && len(out.Entries) >= spec.MaxMatches {
			out.Truncated = true
			return out, nil
		}
		eb := execenv.WalkEntryBytes(rel)
		if spec.MaxBytes > 0 && bytes+eb > spec.MaxBytes {
			out.Truncated = true
			return out, nil
		}
		bytes += eb
		out.Entries = append(out.Entries, entry)
	}
	return out, nil
}

func (f *memFS) Extensions(context.Context) (execenv.FSExtensions, error) {
	return execenv.FSExtensions{}, nil
}

// treesFS adds execenv.TreeArchiver and execenv.TreeExtractor to a memFS.
type treesFS struct{ *memFS }

var (
	_ execenv.TreeArchiver  = treesFS{}
	_ execenv.TreeExtractor = treesFS{}
)

func (f treesFS) Extensions(context.Context) (execenv.FSExtensions, error) {
	return execenv.FSExtensions{Archiver: f, Extractor: f}, nil
}

func (f treesFS) Archive(_ context.Context, t execenv.Target) (io.ReadCloser, error) {
	if f.archiveErr != nil {
		return nil, f.archiveErr
	}
	if f.rawArchive != nil {
		return io.NopCloser(bytes.NewReader(f.rawArchive)), nil
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	base := path.Base(t.Path)
	if data, ok := f.files[t.Path]; ok {
		writeEntry(tw, base, data)
	} else {
		_ = tw.WriteHeader(&tar.Header{Name: base + "/", Typeflag: tar.TypeDir, Mode: 0o755})
		var keys []string
		for p := range f.files {
			if strings.HasPrefix(p, t.Path+"/") {
				keys = append(keys, p)
			}
		}
		slices.Sort(keys)
		for _, p := range keys {
			writeEntry(tw, base+"/"+strings.TrimPrefix(p, t.Path+"/"), f.files[p])
		}
		for p, target := range f.links {
			if strings.HasPrefix(p, t.Path+"/") {
				_ = tw.WriteHeader(&tar.Header{Name: base + "/" + strings.TrimPrefix(p, t.Path+"/"), Typeflag: tar.TypeSymlink, Linkname: target})
			}
		}
	}
	_ = tw.Close()
	return io.NopCloser(&buf), nil
}

func (f treesFS) Extract(_ context.Context, t execenv.Target, r io.Reader) error {
	f.extracts.Add(1)
	if f.extractErr != nil {
		return f.extractErr
	}
	tr := tar.NewReader(r)
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
		data, err := io.ReadAll(tr)
		if err != nil {
			return err
		}
		f.mu.Lock()
		f.files[path.Join(t.Path, hdr.Name)] = data
		f.mu.Unlock()
	}
}

func writeEntry(tw *tar.Writer, name string, data []byte) {
	_ = tw.WriteHeader(&tar.Header{Name: name, Size: int64(len(data)), Mode: 0o644, Typeflag: tar.TypeReg})
	_, _ = tw.Write(data)
}

// memSpace is an owner's cloud space in memory: Path → bytes. getErr fails
// reads of a path, bodyErr cuts them short after their content, putErr
// fails every write.
type cachedSpaceHash struct {
	raw  []byte
	hash filesdomain.ContentHash
}

type memSpace struct {
	mu                sync.Mutex
	spaceID           string
	spaceIDErr        error
	seq               int64
	data              map[string][]byte
	folders           map[string]bool
	hashes            map[string]cachedSpaceHash
	tokens            map[string]filesdomain.EntryToken
	mtimes            map[string]time.Time
	getErr            map[string]error
	bodyErr           map[string]error
	putErr            error
	failAfterPut      bool
	beforePut         func()
	beforePutExpected func()
	beforeRead        func()
	gets              atomic.Int32
	puts              atomic.Int32
	walks             atomic.Int32
	// read, when set, answers every read instead (a store that blocks).
	read func(ctx context.Context) error
}

var _ app.CloudSpace = (*memSpace)(nil)

func newMemSpace() *memSpace {
	return &memSpace{
		spaceID: "space-1",
		data:    map[string][]byte{},
		folders: map[string]bool{},
		tokens:  map[string]filesdomain.EntryToken{},
		mtimes:  map[string]time.Time{},
		getErr:  map[string]error{},
	}
}

func (s *memSpace) makeFolder(p string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.folders == nil {
		s.folders = map[string]bool{}
	}
	s.folders[strings.Trim(p, "/")] = true
}

func (s *memSpace) nextToken() filesdomain.EntryToken {
	s.seq++
	return filesdomain.EntryToken(fmt.Sprintf("tok-%d", s.seq))
}

func (s *memSpace) seed(p, content string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.data[p] = []byte(content)
	s.tokens[p] = s.nextToken()
}

func (s *memSpace) seedAt(p, content string, mod time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.data[p] = []byte(content)
	s.tokens[p] = s.nextToken()
	s.mtimes[p] = mod
}

func (s *memSpace) setSpaceID(id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.spaceID = id
}

func (s *memSpace) contentOf(p string) (string, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	b, ok := s.data[p]
	return string(b), ok
}

func (s *memSpace) SpaceID(_ context.Context, _ kernel.OwnerID) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.spaceIDErr != nil {
		return "", s.spaceIDErr
	}
	return s.spaceID, nil
}

func (s *memSpace) view(p string) filesdomain.EntryView {
	b := s.data[p]
	fp, _ := filesdomain.ParsePath(p)
	tok := s.tokens[p]
	if tok == "" {
		tok = filesdomain.EntryToken("t-" + p)
	}
	mod := s.mtimes[p]
	if mod.IsZero() {
		mod = time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC)
	}
	var hash filesdomain.ContentHash
	if cached, ok := s.hashes[p]; ok && len(cached.raw) == len(b) && (len(b) == 0 || &cached.raw[0] == &b[0]) {
		hash = cached.hash
	} else {
		hash = filesdomain.HashOf(b)
		if s.hashes == nil {
			s.hashes = map[string]cachedSpaceHash{}
		}
		s.hashes[p] = cachedSpaceHash{raw: b, hash: hash}
	}
	return filesdomain.EntryView{Owner: owner, Path: fp, Token: tok, Size: int64(len(b)),
		Hash: hash, MediaType: "text/plain", Modified: mod}
}

func (s *memSpace) Browse(_ context.Context, o kernel.OwnerID, dir filesdomain.Path, q string) (filesdomain.Browsed, error) {
	if o != owner {
		return filesdomain.Browsed{}, nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	prefix := ""
	if !dir.IsRoot() {
		prefix = dir.String() + "/"
	}
	if q != "" {
		var hits []filesdomain.EntryView
		for k := range s.data {
			fp, err := filesdomain.ParsePath(k)
			if err == nil && fp.Within(dir) && fp != dir && filesdomain.NameMatches(fp, q) {
				hits = append(hits, s.view(k))
			}
		}
		return filesdomain.Browse(nil, hits), nil
	}
	dirSet := map[string]bool{}
	var entries []filesdomain.EntryView
	for k := range s.data {
		if prefix != "" && !strings.HasPrefix(k, prefix) {
			continue
		}
		rest := strings.TrimPrefix(k, prefix)
		if rest == "" {
			continue
		}
		if idx := strings.IndexByte(rest, '/'); idx >= 0 {
			dirSet[prefix+rest[:idx]] = true
		} else {
			entries = append(entries, s.view(k))
		}
	}
	for f := range s.folders {
		if f == "" {
			continue
		}
		if prefix != "" && !strings.HasPrefix(f, prefix) {
			continue
		}
		rest := strings.TrimPrefix(f, prefix)
		if rest == "" {
			continue
		}
		if idx := strings.IndexByte(rest, '/'); idx >= 0 {
			dirSet[prefix+rest[:idx]] = true
		} else {
			dirSet[f] = true
		}
	}
	dirs := make([]filesdomain.Path, 0, len(dirSet))
	for d := range dirSet {
		dp, err := filesdomain.ParseDir(d)
		if err == nil {
			dirs = append(dirs, dp)
		}
	}
	return filesdomain.Browse(dirs, entries), nil
}

func (s *memSpace) Walk(_ context.Context, o kernel.OwnerID, p filesdomain.Path, fn func(filesdomain.EntryView) error) error {
	s.walks.Add(1)
	if o != owner {
		return nil
	}
	s.mu.Lock()
	var vs []filesdomain.EntryView
	for k := range s.data {
		fp, err := filesdomain.ParsePath(k)
		if err == nil && fp.Within(p) {
			vs = append(vs, s.view(k))
		}
	}
	s.mu.Unlock()
	slices.SortFunc(vs, func(a, b filesdomain.EntryView) int { return strings.Compare(a.Path.String(), b.Path.String()) })
	for _, v := range vs {
		if err := fn(v); err != nil {
			return err
		}
	}
	return nil
}

func (s *memSpace) Read(ctx context.Context, _ kernel.OwnerID, p filesdomain.Path, _, _ int64) (filesdomain.EntryView, io.ReadCloser, error) {
	s.gets.Add(1)
	if s.read != nil {
		return filesdomain.EntryView{}, nil, s.read(ctx)
	}
	s.mu.Lock()
	hook := s.beforeRead
	s.mu.Unlock()
	if hook != nil {
		hook()
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.getErr[p.String()]; err != nil {
		return filesdomain.EntryView{}, nil, err
	}
	b, ok := s.data[p.String()]
	if !ok {
		return filesdomain.EntryView{}, nil, filesdomain.ErrNotFound
	}
	var body io.Reader = bytes.NewReader(bytes.Clone(b))
	if err := s.bodyErr[p.String()]; err != nil {
		body = io.MultiReader(body, iotest.ErrReader(err))
	}
	return s.view(p.String()), io.NopCloser(body), nil
}

func (s *memSpace) Stat(_ context.Context, _ kernel.OwnerID, p filesdomain.Path) (filesdomain.EntryView, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.data[p.String()]; !ok {
		return filesdomain.EntryView{}, filesdomain.ErrNotFound
	}
	return s.view(p.String()), nil
}

func (s *memSpace) Put(ctx context.Context, _ kernel.OwnerID, p filesdomain.Path, data []byte, _ string, check func(context.Context, store.Tx) error) (filesdomain.EntryView, error) {
	if check != nil {
		if err := check(ctx, nil); err != nil {
			return filesdomain.EntryView{}, err
		}
	}
	s.mu.Lock()
	hook := s.beforePut
	s.mu.Unlock()
	if hook != nil {
		hook()
	}
	s.puts.Add(1)
	if s.putErr != nil {
		return filesdomain.EntryView{}, s.putErr
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.data[p.String()] = bytes.Clone(data)
	s.tokens[p.String()] = s.nextToken()
	return s.view(p.String()), nil
}

func (s *memSpace) PutExpected(ctx context.Context, _ kernel.OwnerID, p filesdomain.Path, data []byte, _ string, expected filesdomain.EntryToken,
	check func(context.Context, store.Tx) error) (filesdomain.EntryView, error) {
	if check != nil {
		if err := check(ctx, nil); err != nil {
			return filesdomain.EntryView{}, err
		}
	}
	s.mu.Lock()
	hook := s.beforePutExpected
	s.mu.Unlock()
	if hook != nil {
		hook()
	}
	s.puts.Add(1)
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.putErr != nil && !s.failAfterPut {
		return filesdomain.EntryView{}, s.putErr
	}
	cur := s.tokens[p.String()]
	if cur != expected {
		return filesdomain.EntryView{}, filesdomain.ErrVersionConflict
	}
	s.data[p.String()] = bytes.Clone(data)
	s.tokens[p.String()] = s.nextToken()
	if s.failAfterPut {
		err := s.putErr
		if err == nil {
			err = errConnLost
		}
		return filesdomain.EntryView{}, err
	}
	return s.view(p.String()), nil
}

func (s *memSpace) DeleteExpected(ctx context.Context, _ kernel.OwnerID, p filesdomain.Path, expected filesdomain.EntryToken,
	check func(context.Context, store.Tx) error) error {
	if check != nil {
		if err := check(ctx, nil); err != nil {
			return err
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.putErr != nil && !s.failAfterPut {
		return s.putErr
	}
	cur, ok := s.tokens[p.String()]
	if !ok {
		return filesdomain.ErrNotFound
	}
	if cur != expected {
		return filesdomain.ErrVersionConflict
	}
	delete(s.data, p.String())
	delete(s.tokens, p.String())
	if s.failAfterPut {
		if s.putErr != nil {
			return s.putErr
		}
		return errConnLost
	}
	return nil
}

func (s *memSpace) Delete(ctx context.Context, _ kernel.OwnerID, p filesdomain.Path, check func(context.Context, store.Tx) error) error {
	if check != nil {
		if err := check(ctx, nil); err != nil {
			return err
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.data[p.String()]; !ok {
		return filesdomain.ErrNotFound
	}
	delete(s.data, p.String())
	delete(s.tokens, p.String())
	delete(s.mtimes, p.String())
	return nil
}

var fixedNow = time.Date(2026, 11, 9, 12, 0, 0, 0, time.UTC)

type fixedClock struct{}

func (fixedClock) Now() time.Time                        { return fixedNow }
func (fixedClock) NewTimer(d time.Duration) kernel.Timer { return wallTimer{time.NewTimer(d)} }

// cloudCatalog registers the general (unified FS) tools on space with the given file limit.
func cloudCatalog(t *testing.T, space app.CloudSpace, maxFile int64) *app.Catalog {
	t.Helper()
	cat, err := app.RegisterTools(t.Context(), app.Deps{Clock: wallClock{}},
		app.GeneralTools(app.GeneralDeps{CloudSpace: space, Clock: wallClock{}, MaxFileSize: maxFile}))
	if err != nil {
		t.Fatal(err)
	}
	return cat
}

var cloudRound atomic.Int32

// cloudCall is a call of name in a round with world w; emit records its
// progress, yieldNow lets it move.
func cloudCall(name, args string, w execenv.World, emit toolrt.Emitter, yieldNow <-chan struct{}) toolrt.Invocation {
	pos := tool.Pos{Path: "c", Round: int(cloudRound.Add(1))}
	exec := kernel.DeriveExecID("run-cloud", pos)
	return toolrt.Invocation{
		Scope: toolrt.Scope{Owner: owner, Run: "run", RunExec: "run-cloud", Branch: "b", Exec: exec, Pos: pos,
			Lease:     &kernel.LeaseRef{Key: kernel.ExecFenceKey(exec), Gen: 1},
			Selection: tool.Selection{Mode: "agent", Groups: []string{"runner", "s3"}}, World: w, Emit: emit, YieldNow: yieldNow},
		Name: name, Args: args,
	}
}

// progressLog keeps every progress report.
type progressLog struct {
	mu   sync.Mutex
	got  []tool.Progress
	fail error
}

func (p *progressLog) Progress(_ kernel.ExecID, v tool.Progress) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.got = append(p.got, v)
	return p.fail
}

func (p *progressLog) Output(kernel.ExecID, []byte) error { return nil }

func (p *progressLog) last(t *testing.T) tool.Progress {
	t.Helper()
	p.mu.Lock()
	defer p.mu.Unlock()
	if len(p.got) == 0 {
		t.Fatal("no progress reported")
	}
	return p.got[len(p.got)-1]
}

func (p *progressLog) monotonic(t *testing.T) {
	t.Helper()
	p.mu.Lock()
	defer p.mu.Unlock()
	for i := 1; i < len(p.got); i++ {
		if p.got[i].Done < p.got[i-1].Done || p.got[i].Bytes < p.got[i-1].Bytes {
			t.Fatalf("progress went back: %+v then %+v", p.got[i-1], p.got[i])
		}
	}
}

var errUnavailable = errors.New("503")

type toolProgress = tool.Progress

func (*memSpace) MoveEntryWithOptions(context.Context, kernel.OwnerID, filesdomain.Path, filesdomain.Path, filesapp.MoveOptions, func(context.Context, store.Tx) error) (filesdomain.EntryView, error) {
	return filesdomain.EntryView{}, errors.New("space does not support moves")
}

func (*memSpace) MoveTree(context.Context, kernel.OwnerID, filesdomain.Path, filesdomain.Path, func(context.Context, store.Tx) error) (int, error) {
	return 0, errors.New("space does not support moves")
}

func (s *memSpace) CopyEntry(ctx context.Context, owner kernel.OwnerID, src, dst filesdomain.Path, check func(context.Context, store.Tx) error) (filesdomain.EntryView, error) {
	s.mu.Lock()
	data, ok := s.data[src.String()]
	s.mu.Unlock()
	if !ok {
		return filesdomain.EntryView{}, filesdomain.ErrNotFound
	}
	return s.Put(ctx, owner, dst, bytes.Clone(data), "application/octet-stream", check)
}

func (*memSpace) CopyAttachment(context.Context, kernel.OwnerID, string, filesdomain.Path, func(context.Context, store.Tx) error) (filesdomain.EntryView, error) {
	return filesdomain.EntryView{}, errors.New("space does not support attachment copy")
}

func (s *memSpace) DeleteEntryWithImpact(ctx context.Context, owner kernel.OwnerID, p filesdomain.Path, expected filesdomain.EntryToken, _ bool, _ string, check func(context.Context, store.Tx) error) error {
	return s.DeleteExpected(ctx, owner, p, expected, check)
}

func (s *memSpace) DeleteTreeWithImpact(ctx context.Context, o kernel.OwnerID, dir filesdomain.Path, _ bool, _ string, check func(context.Context, store.Tx) error) (int, error) {
	if check != nil {
		if err := check(ctx, nil); err != nil {
			return 0, err
		}
	}
	if o != owner {
		return 0, nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.putErr != nil && !s.failAfterPut {
		return 0, s.putErr
	}
	var keys []string
	for k := range s.data {
		fp, err := filesdomain.ParsePath(k)
		if err == nil && fp.Within(dir) {
			keys = append(keys, k)
		}
	}
	for _, k := range keys {
		delete(s.data, k)
		delete(s.tokens, k)
		delete(s.mtimes, k)
	}
	if s.failAfterPut {
		if s.putErr != nil {
			return 0, s.putErr
		}
		return 0, errConnLost
	}
	return len(keys), nil
}
