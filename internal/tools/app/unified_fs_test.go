//go:build darwin || linux

package app_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"strings"
	"sync/atomic"
	"testing"

	convapp "github.com/mochyai/mochy/internal/conversation/app"
	"github.com/mochyai/mochy/internal/execenv"
	filesapp "github.com/mochyai/mochy/internal/files/app"
	filesdomain "github.com/mochyai/mochy/internal/files/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/msg/wire"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/tool"
	"github.com/mochyai/mochy/internal/toolrt"
	"github.com/mochyai/mochy/internal/tools/app"
	"github.com/mochyai/mochy/internal/tools/domain"
)

// fsCountingWorld wraps a World and counts FS() calls so tests can assert that
// space-only and denied native operations never touch the World.
type fsCountingWorld struct {
	execenv.World
	fsCalls atomic.Int32
}

func (w *fsCountingWorld) FS() execenv.FS {
	w.fsCalls.Add(1)
	return w.World.FS()
}

// nonRenamerFS strips execenv.Renamer while optionally failing Remove to test
// guarded fallback and partial-copy cleanup in Move.
type nonRenamerFS struct {
	base      execenv.FS
	removeErr error
}

func (f *nonRenamerFS) Resolve(ctx context.Context, p string) (execenv.Target, error) {
	return f.base.Resolve(ctx, p)
}
func (f *nonRenamerFS) Stat(ctx context.Context, t execenv.Target) (execenv.Info, error) {
	return f.base.Stat(ctx, t)
}
func (f *nonRenamerFS) Read(ctx context.Context, t execenv.Target, off, max int64) ([]byte, execenv.Version, error) {
	return f.base.Read(ctx, t, off, max)
}
func (f *nonRenamerFS) Write(ctx context.Context, t execenv.Target, data []byte, g execenv.Guard) (execenv.Version, error) {
	return f.base.Write(ctx, t, data, g)
}
func (f *nonRenamerFS) Remove(ctx context.Context, t execenv.Target, g execenv.Guard) error {
	if f.removeErr != nil && !strings.HasSuffix(t.Path, "dest.txt") {
		return f.removeErr
	}
	return f.base.Remove(ctx, t, g)
}
func (f *nonRenamerFS) ReadDir(ctx context.Context, t execenv.Target) ([]execenv.Info, error) {
	return f.base.ReadDir(ctx, t)
}
func (f *nonRenamerFS) Walk(ctx context.Context, t execenv.Target, spec execenv.WalkSpec) (execenv.WalkResult, error) {
	return f.base.Walk(ctx, t, spec)
}
func (f *nonRenamerFS) Extensions(ctx context.Context) (execenv.FSExtensions, error) {
	ext, err := f.base.Extensions(ctx)
	if err != nil {
		return execenv.FSExtensions{}, err
	}
	ext.Renamer = nil
	return ext, nil
}

type nonRenamerWorld struct {
	execenv.World
	fsys execenv.FS
}

func (w nonRenamerWorld) FS() execenv.FS { return w.fsys }

// extendedSpace wraps memSpace with the extended O(1) Copy/Move/Impact
// capabilities provided by files/app.Space.
type extendedSpace struct {
	*memSpace
	deleteRefErr    error
	copyEntryCalls  atomic.Int32
	copyAttCalls    atomic.Int32
	moveEntryCalls  atomic.Int32
	moveTreeCalls   atomic.Int32
	deleteImpCalls  atomic.Int32
	deleteTreeCalls atomic.Int32
	attBodies       map[string][]byte
}

func newExtendedSpace() *extendedSpace {
	return &extendedSpace{memSpace: newMemSpace(), attBodies: map[string][]byte{}}
}

func (s *extendedSpace) Stat(ctx context.Context, owner kernel.OwnerID, p filesdomain.Path) (filesdomain.EntryView, error) {
	v, err := s.memSpace.Stat(ctx, owner, p)
	if err == nil && v.FileID == "" {
		v.FileID = filesdomain.FileID("f_test_" + p.Base())
	}
	return v, err
}

func (s *extendedSpace) CopyEntry(ctx context.Context, owner kernel.OwnerID, src, dst filesdomain.Path, check func(context.Context, store.Tx) error) (filesdomain.EntryView, error) {
	s.copyEntryCalls.Add(1)
	s.mu.Lock()
	data, ok := s.data[src.String()]
	s.mu.Unlock()
	if !ok {
		return filesdomain.EntryView{}, filesdomain.ErrNotFound
	}
	return s.Put(ctx, owner, dst, data, "application/octet-stream", check)
}

func (s *extendedSpace) CopyAttachment(ctx context.Context, owner kernel.OwnerID, key string, dst filesdomain.Path, check func(context.Context, store.Tx) error) (filesdomain.EntryView, error) {
	s.copyAttCalls.Add(1)
	data, ok := s.attBodies[key]
	if !ok {
		return filesdomain.EntryView{}, errors.New("files: object deleted")
	}
	return s.Put(ctx, owner, dst, data, "application/octet-stream", check)
}

func (s *extendedSpace) MoveEntry(ctx context.Context, owner kernel.OwnerID, src, dst filesdomain.Path, expected filesdomain.EntryToken, check func(context.Context, store.Tx) error) (filesdomain.EntryView, error) {
	return s.MoveEntryWithOptions(ctx, owner, src, dst, filesapp.MoveOptions{Expected: expected}, check)
}

func (s *extendedSpace) MoveEntryWithOptions(ctx context.Context, owner kernel.OwnerID, src, dst filesdomain.Path, opts filesapp.MoveOptions, check func(context.Context, store.Tx) error) (filesdomain.EntryView, error) {
	s.moveEntryCalls.Add(1)
	s.mu.Lock()
	data, ok := s.data[src.String()]
	tok := s.tokens[src.String()]
	_, dstExists := s.data[dst.String()]
	dstTok := s.tokens[dst.String()]
	s.mu.Unlock()
	if !ok {
		return filesdomain.EntryView{}, filesdomain.ErrNotFound
	}
	if opts.Expected != "" && tok != opts.Expected {
		return filesdomain.EntryView{}, filesdomain.ErrVersionConflict
	}
	if dstExists {
		if !opts.Overwrite {
			return filesdomain.EntryView{}, filesdomain.ErrVersionConflict
		}
		if opts.ExpectedDst != "" && dstTok != opts.ExpectedDst {
			return filesdomain.EntryView{}, filesdomain.ErrVersionConflict
		}
		if s.deleteRefErr != nil {
			return filesdomain.EntryView{}, s.deleteRefErr
		}
	}
	ev, err := s.Put(ctx, owner, dst, data, "application/octet-stream", check)
	if err != nil {
		return filesdomain.EntryView{}, err
	}
	if err := s.DeleteExpected(ctx, owner, src, tok, nil); err != nil {
		return filesdomain.EntryView{}, err
	}
	return ev, nil
}

func (s *extendedSpace) MoveTree(ctx context.Context, owner kernel.OwnerID, srcDir, dstDir filesdomain.Path, check func(context.Context, store.Tx) error) (int, error) {
	s.moveTreeCalls.Add(1)
	if check != nil {
		if err := check(ctx, nil); err != nil {
			return 0, err
		}
	}
	var entries []filesdomain.EntryView
	if err := s.Walk(ctx, owner, srcDir, func(e filesdomain.EntryView) error {
		entries = append(entries, e)
		return nil
	}); err != nil {
		return 0, err
	}
	moved := 0
	for _, e := range entries {
		rel := domain.PullRel(srcDir.String(), e.Path.String())
		dp, err := filesdomain.ParsePath(domain.JoinCloud(dstDir.String(), rel))
		if err != nil {
			return moved, err
		}
		if _, err := s.MoveEntry(ctx, owner, e.Path, dp, e.Token, nil); err != nil {
			return moved, err
		}
		moved++
	}
	return moved, nil
}

func (s *extendedSpace) DeleteEntryWithImpact(ctx context.Context, owner kernel.OwnerID, p filesdomain.Path, expected filesdomain.EntryToken, force bool, _ string, check func(context.Context, store.Tx) error) error {
	s.deleteImpCalls.Add(1)
	if !force && s.deleteRefErr != nil {
		return s.deleteRefErr
	}
	return s.DeleteExpected(ctx, owner, p, expected, check)
}

func (s *extendedSpace) DeleteTreeWithImpact(ctx context.Context, owner kernel.OwnerID, dir filesdomain.Path, force bool, _ string, check func(context.Context, store.Tx) error) (int, error) {
	s.deleteTreeCalls.Add(1)
	if !force && s.deleteRefErr != nil {
		return 0, s.deleteRefErr
	}
	if check != nil {
		if err := check(ctx, nil); err != nil {
			return 0, err
		}
	}
	var entries []filesdomain.EntryView
	if err := s.Walk(ctx, owner, dir, func(e filesdomain.EntryView) error {
		entries = append(entries, e)
		return nil
	}); err != nil {
		return 0, err
	}
	for _, e := range entries {
		if err := s.DeleteExpected(ctx, owner, e.Path, e.Token, nil); err != nil {
			return 0, err
		}
	}
	return len(entries), nil
}

type mockAttachmentStore struct {
	blobs     map[string][]byte
	mimes     map[string]string
	names     map[string]string
	statCalls atomic.Int32
	openCalls atomic.Int32
	readCalls atomic.Int32
	stored    map[string]convapp.StoredAttachment
	revoked   map[string]bool
}

func newMockAttachmentStore() *mockAttachmentStore {
	return &mockAttachmentStore{
		blobs:   map[string][]byte{},
		mimes:   map[string]string{},
		names:   map[string]string{},
		stored:  map[string]convapp.StoredAttachment{},
		revoked: map[string]bool{},
	}
}

func (m *mockAttachmentStore) add(node string, idx int, key, name, mime string, body []byte) {
	k := node + "/" + string(rune('0'+idx))
	m.stored[k] = convapp.StoredAttachment{Key: key, Name: name, Mime: mime}
	m.blobs[key] = body
	m.mimes[key] = mime
	m.names[key] = name
}

func (m *mockAttachmentStore) PutImage(_ context.Context, _ kernel.OwnerID, mime string, r io.Reader) (string, error) {
	data, err := io.ReadAll(r)
	if err != nil {
		return "", err
	}
	key := "stored/fitted.png"
	m.blobs[key] = data
	m.mimes[key] = mime
	return key, nil
}

func (m *mockAttachmentStore) ReadBounded(_ context.Context, _ kernel.OwnerID, key string, maxBytes int64) ([]byte, string, error) {
	m.readCalls.Add(1)
	b, ok := m.blobs[key]
	if !ok {
		return nil, "", filesdomain.ErrNotFound
	}
	if int64(len(b)) > maxBytes {
		return nil, "", filesdomain.ErrTooLarge
	}
	return b, m.mimes[key], nil
}

func (m *mockAttachmentStore) Stat(_ context.Context, _ kernel.OwnerID, key string) (filesapp.ObjectMeta, error) {
	m.statCalls.Add(1)
	b, ok := m.blobs[key]
	if !ok {
		return filesapp.ObjectMeta{}, filesdomain.ErrNotFound
	}
	return filesapp.ObjectMeta{
		Size:      int64(len(b)),
		MediaType: m.mimes[key],
		Name:      m.names[key],
		Hash:      filesdomain.HashOf(b),
	}, nil
}

func (m *mockAttachmentStore) Open(_ context.Context, _ kernel.OwnerID, key string) (filesapp.ObjectMeta, io.ReadCloser, error) {
	m.openCalls.Add(1)
	b, ok := m.blobs[key]
	if !ok {
		return filesapp.ObjectMeta{}, nil, filesdomain.ErrNotFound
	}
	return filesapp.ObjectMeta{
		Size:      int64(len(b)),
		MediaType: m.mimes[key],
		Name:      m.names[key],
		Hash:      filesdomain.HashOf(b),
	}, io.NopCloser(bytes.NewReader(b)), nil
}

func (m *mockAttachmentStore) ResolveAttachment(_ context.Context, _ kernel.OwnerID, _ kernel.BranchID, node kernel.NodeID, idx int) (wire.Image, error) {
	k := string(node) + "/" + string(rune('0'+idx))
	if m.revoked[k] {
		return wire.Image{}, errors.New("files: object deleted")
	}
	att, ok := m.stored[k]
	if !ok {
		return wire.Image{}, convapp.ErrImageNotFound
	}
	return wire.Image{Key: att.Key, Mime: att.Mime}, nil
}

func (m *mockAttachmentStore) ResolveStoredAttachment(_ context.Context, _ kernel.OwnerID, _ kernel.BranchID, node kernel.NodeID, idx int) (convapp.StoredAttachment, error) {
	k := string(node) + "/" + string(rune('0'+idx))
	if m.revoked[k] {
		return convapp.StoredAttachment{}, errors.New("files: object deleted")
	}
	att, ok := m.stored[k]
	if !ok {
		return convapp.StoredAttachment{}, convapp.ErrImageNotFound
	}
	return att, nil
}

// TestUnifiedFSPermissionsMatrix verifies FSPermissions across s3-only, fs-only,
// s3+fs, and Desktop (CloudSpace == nil), ensuring s3-only denies every native
// World path BEFORE touching World.FS().
func TestUnifiedFSPermissionsMatrix(t *testing.T) {
	t.Parallel()
	sp := newExtendedSpace()
	sp.seed("docs/a.txt", "hello\n")
	atts := newMockAttachmentStore()
	atts.add("n1", 0, "att/k0", "note.txt", "text/plain", []byte("line1\nline2\n"))
	sp.attBodies["att/k0"] = []byte("line1\nline2\n")

	e := newEnv(t, generalTools(app.GeneralDeps{
		CloudSpace:   sp,
		Images:       atts,
		Conversation: atts,
		Clock:        wallClock{},
	}))
	cw := &fsCountingWorld{World: e.world}

	runWithSel := func(sel tool.Selection, name string, a map[string]any) toolrt.Outcome {
		inv := e.inv(name, jsonArgs(a))
		inv.Selection = sel
		inv.World = cw
		inv.Branch = "b1"
		return e.exec(t, inv)
	}

	// 1. Legacy s3-only: denies EVERY native path without ever calling World.FS().
	s3Sel := tool.Selection{Mode: "agent", Groups: []string{domain.GroupS3}}
	for _, tc := range []struct {
		name string
		args map[string]any
	}{
		{app.ToolReadFile, args("file_path", "/work/a.txt")},
		{app.ToolWriteFile, args("file_path", "/work/a.txt", "content", "x")},
		{app.ToolEditFile, args("file_path", "/work/a.txt", "old_string", "a", "new_string", "b")},
		{app.ToolDeleteFile, args("file_path", "/work/a.txt")},
		{app.ToolGlob, args("pattern", "*.txt", "path", "/work")},
		{app.ToolGlob, args("pattern", "*.txt")},
		{domain.ToolCopy, args("source", "/work/a.txt", "dest", "/work/b.txt")},
		{domain.ToolCopy, args("source", "space:/docs/a.txt", "dest", "/work/a.txt")},
		{domain.ToolCopy, args("source", "/work/a.txt", "dest", "space:/docs/b.txt")},
		{domain.ToolCopy, args("source", "attachment:/n1/0", "dest", "/work/note.txt")},
		{domain.ToolMove, args("source", "/work/a.txt", "dest", "/work/b.txt")},
	} {
		out := runWithSel(s3Sel, tc.name, tc.args)
		if !out.IsError {
			t.Fatalf("s3-only %s(%v) unexpectedly succeeded: %+v", tc.name, tc.args, out.Result)
		}
	}
	if got := cw.fsCalls.Load(); got != 0 {
		t.Fatalf("s3-only called World.FS() %d times, want 0", got)
	}

	// s3-only permits space:/ and attachment:/->space:/ with zero World.FS() calls.
	wantText(t, runWithSel(s3Sel, app.ToolReadFile, args("file_path", "space:/docs/a.txt")), false, "1\thello")
	wantText(t, runWithSel(s3Sel, app.ToolReadFile, args("file_path", "attachment:/n1/0")), false, "1\tline1")
	wantText(t, runWithSel(s3Sel, domain.ToolCopy, args("source", "space:/docs/a.txt", "dest", "space:/docs/a2.txt")), false, `"new":1`)
	wantText(t, runWithSel(s3Sel, domain.ToolCopy, args("source", "attachment:/n1/0", "dest", "space:/saved/note.txt")), false, `"new":1`)
	wantText(t, runWithSel(s3Sel, domain.ToolFileInfo, args("path", "space:/docs/a.txt")), false, `"size":6`)
	if _, ok := e.cat.Snapshot(domain.ToolFileDownloadLink); ok {
		t.Fatalf("retired tool %q must not be registered even with CloudSpace enabled", domain.ToolFileDownloadLink)
	}
	if got := cw.fsCalls.Load(); got != 0 {
		t.Fatalf("s3-only space ops called World.FS() %d times, want 0", got)
	}

	// 2. fs-only and s3+fs permit native World + space:/.
	for i, groups := range [][]string{{app.GroupFS}, {app.GroupFS, domain.GroupS3}} {
		sel := tool.Selection{Mode: "agent", Groups: groups}
		name := "local-fs.txt"
		if i == 1 {
			name = "local-s3fs.txt"
		}
		wantText(t, runWithSel(sel, app.ToolWriteFile, args("file_path", name, "content", "ok")), false, "created successfully")
		wantText(t, runWithSel(sel, app.ToolReadFile, args("file_path", "space:/docs/a.txt")), false, "1\thello")
	}

	// 3. Desktop (CloudSpace == nil): Copy & Move work on World and attachments;
	// FileInfo and FileDownloadLink are omitted; space:/ is cleanly refused.
	desk := newEnv(t, generalTools(app.GeneralDeps{
		CloudSpace:   nil,
		Images:       atts,
		Conversation: atts,
		Clock:        wallClock{},
	}))
	for _, omitted := range []string{domain.ToolFileInfo, domain.ToolFileDownloadLink} {
		if _, ok := desk.cat.Snapshot(omitted); ok {
			t.Fatalf("Desktop registered cloud-only tool %q", omitted)
		}
	}
	inv := desk.inv(domain.ToolCopy, jsonArgs(args("source", "attachment:/n1/0", "dest", "extracted.txt")))
	inv.Branch = "b1"
	wantText(t, desk.exec(t, inv), false, `"new":1`)
	wantText(t, desk.exec(t, desk.inv(domain.ToolMove, jsonArgs(args("source", "extracted.txt", "dest", "moved.txt")))), false, `"moved_files":1`)
	wantText(t, desk.exec(t, desk.inv(domain.ToolCopy, jsonArgs(args("source", "space:/a.txt", "dest", "out.txt")))), true, "File Space is unavailable")
}

// TestCopyAllFiveRoutes exercises all 5 Copy routes including SHA-256 skip and
// O(1) space-side CopyEntry/CopyAttachment with zero World boot.
func TestCopyAllFiveRoutes(t *testing.T) {
	t.Parallel()
	sp := newExtendedSpace()
	sp.seed("src/a.txt", "alpha")
	sp.seed("src/sub/b.txt", "beta")
	atts := newMockAttachmentStore()
	atts.add("n1", 0, "att/bin0", "report.bin", "application/octet-stream", []byte{0x00, 0x01, 0x02, 0x03})
	sp.attBodies["att/bin0"] = []byte{0x00, 0x01, 0x02, 0x03}

	e := newEnv(t, generalTools(app.GeneralDeps{
		CloudSpace:   sp,
		Images:       atts,
		Conversation: atts,
		Clock:        wallClock{},
	}))
	cw := &fsCountingWorld{World: e.world}

	runCopy := func(src, dest string, world execenv.World) CopyOut {
		inv := e.inv(domain.ToolCopy, jsonArgs(args("source", src, "dest", dest)))
		inv.World = world
		inv.Branch = "b1"
		o := e.exec(t, inv)
		if o.IsError {
			t.Fatalf("Copy(%q -> %q) error: %+v", src, dest, o.Result)
		}
		var out CopyOut
		if err := json.Unmarshal([]byte(o.Result.Parts[0].Text), &out); err != nil {
			t.Fatalf("unmarshal Copy output %q: %v", o.Result.Parts[0].Text, err)
		}
		return out
	}

	// Route 5: space:/ -> space:/ (file + dir, O(1) CopyEntry, zero World boot).
	out5File := runCopy("space:/src/a.txt", "space:/copied/a.txt", cw)
	if out5File.New != 1 || cw.fsCalls.Load() != 0 || sp.copyEntryCalls.Load() != 1 {
		t.Fatalf("route 5 file = %+v (fsCalls=%d, copyEntry=%d)", out5File, cw.fsCalls.Load(), sp.copyEntryCalls.Load())
	}
	// Repeat skips via SHA-256 without another CopyEntry.
	out5Skip := runCopy("space:/src/a.txt", "space:/copied/a.txt", cw)
	if out5Skip.Unchanged != 1 || sp.copyEntryCalls.Load() != 1 {
		t.Fatalf("route 5 repeat = %+v (copyEntry=%d)", out5Skip, sp.copyEntryCalls.Load())
	}
	out5Dir := runCopy("space:/src/", "space:/mirror/", cw)
	if out5Dir.New != 2 || cw.fsCalls.Load() != 0 {
		t.Fatalf("route 5 dir = %+v (fsCalls=%d)", out5Dir, cw.fsCalls.Load())
	}

	// Route 4b: attachment:/ -> space:/ (O(1) CopyAttachment, zero World boot).
	out4Space := runCopy("attachment:/n1/0", "space:/archive/", cw)
	if out4Space.New != 1 || out4Space.Dest != "space:/archive/report.bin" || cw.fsCalls.Load() != 0 || sp.copyAttCalls.Load() != 1 {
		t.Fatalf("route 4b = %+v (fsCalls=%d, copyAtt=%d)", out4Space, cw.fsCalls.Load(), sp.copyAttCalls.Load())
	}

	// Route 4a: attachment:/ -> World.
	out4World := runCopy("attachment:/n1/0", "downloads/report.bin", e.world)
	if out4World.New != 1 {
		t.Fatalf("route 4a = %+v", out4World)
	}

	// Route 2: space:/ -> World.
	out2 := runCopy("space:/src/", "pulled", e.world)
	if out2.New != 2 {
		t.Fatalf("route 2 = %+v", out2)
	}

	// Route 1: World -> World (file + dir + SHA-256 skip).
	out1File := runCopy("pulled/a.txt", "dup/a.txt", e.world)
	if out1File.New != 1 {
		t.Fatalf("route 1 file = %+v", out1File)
	}
	out1Skip := runCopy("pulled/a.txt", "dup/a.txt", e.world)
	if out1Skip.Unchanged != 1 {
		t.Fatalf("route 1 skip = %+v", out1Skip)
	}
	out1Dir := runCopy("pulled", "dupdir", e.world)
	if out1Dir.New != 2 {
		t.Fatalf("route 1 dir = %+v", out1Dir)
	}

	// Route 3: World -> space:/.
	out3 := runCopy("dupdir", "space:/uploaded", e.world)
	if out3.New != 2 {
		t.Fatalf("route 3 = %+v", out3)
	}
}

type CopyOut struct {
	Source    string `json:"source"`
	Dest      string `json:"dest"`
	New       int    `json:"new"`
	Updated   int    `json:"updated"`
	Unchanged int    `json:"unchanged"`
	Errors    int    `json:"errors"`
	Details   string `json:"details"`
}

// TestMoveUnifiedFS verifies World->World Renamer + fallback cleanup,
// space:/->space:/ MoveEntry/MoveTree + /.agents/ guard, and cross-env refusal.
func TestMoveUnifiedFS(t *testing.T) {
	t.Parallel()
	sp := newExtendedSpace()
	sp.seed("docs/a.txt", "hello")
	sp.seed("docs/sub/b.txt", "world")
	sp.seed(".agents/skills/s/SKILL.md", "skill")

	e := newEnv(t, generalTools(app.GeneralDeps{CloudSpace: sp, Clock: wallClock{}}))
	cw := &fsCountingWorld{World: e.world}

	// 1. Cross-env & attachment:/ refused with Copy + Delete instruction.
	for _, tc := range []struct{ src, dest string }{
		{"space:/docs/a.txt", "local.txt"},
		{"local.txt", "space:/docs/a.txt"},
		{"attachment:/n1/0", "local.txt"},
		{"space:/docs/a.txt", "attachment:/n1/0"},
	} {
		o := e.exec(t, e.inv(domain.ToolMove, jsonArgs(args("source", tc.src, "dest", tc.dest))))
		wantText(t, o, true, "Copy")
	}

	// 2. space:/ -> space:/ single file + dir with zero World boot.
	inv := e.inv(domain.ToolMove, jsonArgs(args("source", "space:/docs/a.txt", "dest", "space:/docs/renamed.txt")))
	inv.World = cw
	wantText(t, e.exec(t, inv), false, `"moved_files":1`)
	if cw.fsCalls.Load() != 0 || sp.moveEntryCalls.Load() != 1 {
		t.Fatalf("space file Move: fsCalls=%d moveEntryCalls=%d", cw.fsCalls.Load(), sp.moveEntryCalls.Load())
	}
	// Overwrite false (default) refuses existing destination.
	sp.seed("docs/existing.txt", "keep")
	invNoClob := e.inv(domain.ToolMove, jsonArgs(args("source", "space:/docs/renamed.txt", "dest", "space:/docs/existing.txt")))
	invNoClob.World = cw
	wantText(t, e.exec(t, invNoClob), true, "already exists")
	// Overwrite true replaces existing destination.
	invClob := e.inv(domain.ToolMove, jsonArgs(args("source", "space:/docs/renamed.txt", "dest", "space:/docs/existing.txt", "overwrite", true)))
	invClob.World = cw
	wantText(t, e.exec(t, invClob), false, `"moved_files":1`)

	// Directory move via MoveTree.
	invDir := e.inv(domain.ToolMove, jsonArgs(args("source", "space:/docs/", "dest", "space:/archive/")))
	invDir.World = cw
	wantText(t, e.exec(t, invDir), false, `"moved_files":2`)
	if sp.moveTreeCalls.Load() != 1 || cw.fsCalls.Load() != 0 {
		t.Fatalf("space dir Move: moveTreeCalls=%d fsCalls=%d", sp.moveTreeCalls.Load(), cw.fsCalls.Load())
	}

	// Protected /.agents/ prefix refused.
	invAgents := e.inv(domain.ToolMove, jsonArgs(args("source", "space:/.agents/skills/s/SKILL.md", "dest", "space:/stolen.md")))
	invAgents.World = cw
	wantText(t, e.exec(t, invAgents), true, "not permitted")

	writeWorld := func(p, body string) {
		t.Helper()
		tgt, err := e.world.FS().Resolve(t.Context(), p)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := e.world.FS().Write(t.Context(), tgt, []byte(body), execenv.Any()); err != nil {
			t.Fatal(err)
		}
	}

	// 3. World -> World via Renamer (respecting overwrite flag).
	writeWorld("wsrc.txt", "payload")
	writeWorld("wexist.txt", "old")
	wantText(t, e.exec(t, e.inv(domain.ToolMove, jsonArgs(args("source", "wsrc.txt", "dest", "wexist.txt")))), true, "already exists")
	wantText(t, e.exec(t, e.inv(domain.ToolMove, jsonArgs(args("source", "wsrc.txt", "dest", "wexist.txt", "overwrite", true)))), false, `"moved_files":1`)

	// 4. World -> World fallback when Renamer is absent, including cleanup on Remove error.
	writeWorld("fbsrc.txt", "fallback-data")
	fbFS := &nonRenamerFS{base: e.world.FS()}
	invFB := e.inv(domain.ToolMove, jsonArgs(args("source", "fbsrc.txt", "dest", "fbdst.txt")))
	invFB.World = nonRenamerWorld{World: e.world, fsys: fbFS}
	wantText(t, e.exec(t, invFB), false, `"moved_files":1`)

	writeWorld("failrm.txt", "keep-source")
	failFS := &nonRenamerFS{base: e.world.FS(), removeErr: errors.New("remove failed")}
	invFail := e.inv(domain.ToolMove, jsonArgs(args("source", "failrm.txt", "dest", "dest.txt")))
	invFail.World = nonRenamerWorld{World: e.world, fsys: failFS}
	wantText(t, e.exec(t, invFail), true, "remove failed")
	// Partial destination copy must have been cleaned up.
	tgt, err := e.world.FS().Resolve(t.Context(), "dest.txt")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.world.FS().Stat(t.Context(), tgt); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("partial copy dest.txt was not cleaned up: err=%v", err)
	}
}

// TestDeleteSpaceRefGuardAndRecursive verifies Delete calls DeleteEntryWithImpact
// / DeleteTreeWithImpact with force=false and refuses referenced files cleanly.
func TestDeleteSpaceRefGuardAndRecursive(t *testing.T) {
	t.Parallel()
	sp := newExtendedSpace()
	sp.seed("docs/ref.txt", "referenced\n")
	sp.seed("dir/a.txt", "a\n")
	sp.seed("dir/b.txt", "b\n")
	sp.seed(".agents/skills/x/SKILL.md", "skill\n")

	s := newCloudSession(t, nil)
	e := newEnv(t, generalTools(app.GeneralDeps{CloudSpace: sp, Clock: wallClock{}}))
	s.e = e

	// Read file to acquire Witness.
	s.callNoWorld(t, app.ToolReadFile, args("file_path", "space:/docs/ref.txt"))

	// Active reference causes DeleteEntryWithImpact(force=false) to refuse cleanly.
	sp.deleteRefErr = errors.New("files: delete confirmation required")
	refused := s.callNoWorld(t, app.ToolDeleteFile, args("file_path", "space:/docs/ref.txt"))
	wantText(t, refused, true, "actively referenced")
	if sp.deleteImpCalls.Load() != 1 {
		t.Fatalf("deleteImpCalls = %d, want 1", sp.deleteImpCalls.Load())
	}

	// Recursive directory delete refuses without recursive: true, and refuses referenced dirs.
	wantText(t, s.callNoWorld(t, app.ToolDeleteFile, args("file_path", "space:/dir/")), true, "recursive: true")
	wantText(t, s.callNoWorld(t, app.ToolDeleteFile, args("file_path", "space:/dir/", "recursive", true)), true, "actively referenced")
	wantText(t, s.callNoWorld(t, app.ToolDeleteFile, args("file_path", "space:/.agents/", "recursive", true)), true, "not permitted")

	// Clearing reference allows recursive delete.
	sp.deleteRefErr = nil
	wantText(t, s.callNoWorld(t, app.ToolDeleteFile, args("file_path", "space:/dir/", "recursive", true)), false, "Directory deleted successfully: space:/dir/ (2 files)")
	if sp.deleteTreeCalls.Load() < 2 {
		t.Fatalf("deleteTreeCalls = %d, want >= 2", sp.deleteTreeCalls.Load())
	}
}

// TestFileInfoAndRetiredDownloadLink verifies FileInfo returns metadata and
// FileDownloadLink is retired from registration while IsCloudTool stays true.
func TestFileInfoAndRetiredDownloadLink(t *testing.T) {
	t.Parallel()
	sp := newExtendedSpace()
	sp.seed("docs/spec.md", "# spec\n")
	e := newEnv(t, generalTools(app.GeneralDeps{CloudSpace: sp, Clock: fixedClock{}}))

	infoOut := e.exec(t, e.inv(domain.ToolFileInfo, jsonArgs(args("path", "space:/docs/spec.md"))))
	if infoOut.IsError {
		t.Fatalf("FileInfo failed: %+v", infoOut.Result)
	}
	wantText(t, infoOut, false, `"path":"space:/docs/spec.md"`)
	wantText(t, infoOut, false, `"file_id":"f_test_spec.md"`)

	if _, ok := e.cat.Snapshot(domain.ToolFileDownloadLink); ok {
		t.Fatalf("retired tool %q must not be registered", domain.ToolFileDownloadLink)
	}
	if !domain.IsCloudTool(domain.ToolFileDownloadLink) {
		t.Fatalf("IsCloudTool(%q) = false, want true", domain.ToolFileDownloadLink)
	}
}

// TestReadAttachmentTextBinaryAndRevocation verifies Read on text, binary, and
// revoked attachments (with s3-only vs fs hints and zero blob reads on revoked).
func TestReadAttachmentTextBinaryAndRevocation(t *testing.T) {
	t.Parallel()
	atts := newMockAttachmentStore()
	atts.add("n1", 0, "att/txt", "notes.md", "text/markdown", []byte("one\ntwo\nthree\n"))
	atts.add("n1", 1, "att/bin", "archive.pdf", "application/pdf", []byte("%PDF-1.7\x00\x01\x02"))
	atts.add("n1", 2, "att/gone", "secret.png", "image/png", []byte("\x89PNG\r\n\x1a\n"))
	atts.revoked["n1/2"] = true

	sp := newExtendedSpace()
	e := newEnv(t, generalTools(app.GeneralDeps{
		CloudSpace:   sp,
		Images:       atts,
		Conversation: atts,
		Clock:        wallClock{},
	}))

	// Bounded UTF-8 text pagination works even with World == nil.
	invTxt := e.inv(app.ToolReadFile, jsonArgs(args("file_path", "attachment:/n1/0", "offset", 2, "limit", 1)))
	invTxt.World = nil
	invTxt.Branch = "b1"
	wantExact(t, e.exec(t, invTxt), false, "2\ttwo")

	// Binary attachment returns metadata + Copy hint (native dest under fs, space:/ under s3-only).
	invBinFS := e.inv(app.ToolReadFile, jsonArgs(args("file_path", "attachment:/n1/1")))
	invBinFS.World = nil
	invBinFS.Branch = "b1"
	wantText(t, e.exec(t, invBinFS), false, `Copy(source="attachment:/n1/1", dest="/work/<filename>")`)

	invBinS3 := e.inv(app.ToolReadFile, jsonArgs(args("file_path", "attachment:/n1/1")))
	invBinS3.World = nil
	invBinS3.Branch = "b1"
	invBinS3.Selection = tool.Selection{Mode: "agent", Groups: []string{domain.GroupS3}}
	wantText(t, e.exec(t, invBinS3), false, `Copy(source="attachment:/n1/1", dest="space:/<filename>")`)

	// Revoked attachment is rejected BEFORE Images.Stat/Open/ReadBounded.
	statBefore := atts.statCalls.Load()
	openBefore := atts.openCalls.Load()
	readBefore := atts.readCalls.Load()

	invRevRead := e.inv(app.ToolReadFile, jsonArgs(args("file_path", "attachment:/n1/2")))
	invRevRead.World = nil
	invRevRead.Branch = "b1"
	wantText(t, e.exec(t, invRevRead), true, "deleted by the user")

	invRevCopy := e.inv(domain.ToolCopy, jsonArgs(args("source", "attachment:/n1/2", "dest", "space:/out.png")))
	invRevCopy.World = nil
	invRevCopy.Branch = "b1"
	wantText(t, e.exec(t, invRevCopy), true, "deleted by the user")

	if atts.statCalls.Load() != statBefore || atts.openCalls.Load() != openBefore || atts.readCalls.Load() != readBefore {
		t.Fatalf("revoked attachment touched ImageStore: stat=%d open=%d read=%d",
			atts.statCalls.Load()-statBefore, atts.openCalls.Load()-openBefore, atts.readCalls.Load()-readBefore)
	}
}
