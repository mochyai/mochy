//go:build darwin || linux

package app_test

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/mochyai/mochy/internal/execenv"
	"github.com/mochyai/mochy/internal/resourceuri"
	"github.com/mochyai/mochy/internal/tools/app"
	"github.com/mochyai/mochy/internal/tools/domain"
)

func TestTreeWorld(t *testing.T) {
	t.Parallel()
	s := newSession(t)
	s.put(t, "README.md", "hello world\n")
	s.put(t, "src/main.go", "package main\n")
	s.put(t, "src/sub/deep.go", "package sub\n")
	s.put(t, "src/sub/deeper/hidden.go", "package deeper\n")

	// Default depth (2) shows root children and src children, stopping at sub/.
	o := s.call(t, app.ToolTree, args())
	wantDefault := strings.Join([]string{
		".",
		"├── README.md  (12 B)",
		"└── src/",
		"    ├── main.go  (13 B)",
		"    └── sub/",
	}, "\n")
	wantExact(t, o, false, wantDefault)

	// Depth 1 gives a clean single-level directory listing.
	o = s.call(t, app.ToolTree, args("depth", 1))
	wantDepth1 := strings.Join([]string{
		".",
		"├── README.md  (12 B)",
		"└── src/",
	}, "\n")
	wantExact(t, o, false, wantDepth1)

	// Subdirectory path with depth 2 expands sub/deeper/.
	o = s.call(t, app.ToolTree, args("path", "src", "depth", 2))
	wantSub := strings.Join([]string{
		"src",
		"├── main.go  (13 B)",
		"└── sub/",
		"    ├── deep.go  (12 B)",
		"    └── deeper/",
	}, "\n")
	wantExact(t, o, false, wantSub)

	// Invalid depth, missing directory, file path, and attachment:/ are rejected cleanly.
	wantText(t, s.call(t, app.ToolTree, args("depth", 0)), true, "depth must be at least 1")
	wantText(t, s.call(t, app.ToolTree, args("path", "nope")), true, "Directory does not exist")
	wantText(t, s.call(t, app.ToolTree, args("path", "README.md")), true, "Path is not a directory")
	wantText(t, s.call(t, app.ToolTree, args("path", "attachment:/n1/0")), true, "Tree lists directories, not attachment:/ references")
}

func TestTreeWorldTruncatesAtCap(t *testing.T) {
	t.Parallel()
	s := newSession(t)
	for i := range domain.TreeMaxEntries + 15 {
		s.put(t, fmt.Sprintf("f-%03d.txt", i), "x")
	}
	o := s.call(t, app.ToolTree, args("depth", 1))
	if o.IsError {
		t.Fatalf("Tree error: %s", text(o))
	}
	got := text(o)
	if !strings.Contains(got, "… (truncated; narrow path or lower depth)") {
		t.Fatalf("expected truncation notice, got tail: %q", got[max(0, len(got)-120):])
	}
}

func TestTreeCloudSpaceWithoutWorld(t *testing.T) {
	t.Parallel()
	sp := newMemSpace()
	sp.seed("notes/a.md", "alpha")
	sp.seed("notes/sub/b.md", "bravo!")
	sp.seed("notes/sub/deep/c.md", "charlie")
	sp.seed("top.txt", "top")
	s := newCloudSession(t, sp)

	// Root space:/ with default depth 2 runs with nil World (zero machine boot).
	o := s.callNoWorld(t, app.ToolTree, args("path", "space:/"))
	wantRoot := strings.Join([]string{
		"space:/",
		"├── notes/",
		"│   ├── a.md  (5 B)",
		"│   └── sub/",
		"└── top.txt  (3 B)",
	}, "\n")
	wantExact(t, o, false, wantRoot)

	// Depth 1 on space:/notes shows only immediate children of notes/.
	o = s.callNoWorld(t, app.ToolTree, args("path", "space:/notes", "depth", 1))
	wantNotes := strings.Join([]string{
		"space:/notes/",
		"├── a.md  (5 B)",
		"└── sub/",
	}, "\n")
	wantExact(t, o, false, wantNotes)

	// File path is rejected as not a directory; zero object GETs happened.
	wantText(t, s.callNoWorld(t, app.ToolTree, args("path", resourceuri.FormatSpace("top.txt"))), true, "Path is not a directory")
	if sp.gets.Load() != 0 {
		t.Fatalf("Tree read cloud objects: gets=%d", sp.gets.Load())
	}

	// Empty space reports empty directory cleanly.
	empty := newCloudSession(t, newMemSpace())
	wantExact(t, empty.callNoWorld(t, app.ToolTree, args("path", "space:/")), false, "space:/\n(empty directory)")
}

func TestTreeDesktopHidesCloudSpace(t *testing.T) {
	t.Parallel()
	s := newCloudSession(t, nil)
	snap, ok := s.e.cat.Snapshot(app.ToolTree)
	if !ok {
		t.Fatal("Tree not registered when CloudSpace is nil")
	}
	if strings.Contains(snap.Desc, "space:/") || strings.Contains(snap.Desc, "File Space") {
		t.Fatalf("Desktop Tree desc leaked cloud space: %q", snap.Desc)
	}
	if strings.Contains(string(snap.ParamsJSON), "space:/") || strings.Contains(string(snap.ParamsJSON), "File Space") {
		t.Fatalf("Desktop Tree params leaked cloud space: %s", snap.ParamsJSON)
	}
	wantText(t, s.callNoWorld(t, app.ToolTree, args("path", "space:/")), true, "File Space is unavailable")
}

func TestTreeHiddenFilteringAndExplicitHiddenRoot(t *testing.T) {
	t.Parallel()
	s := newSession(t)
	s.put(t, ".env", "secret=1\n")
	s.put(t, ".agents/memories/global/summary.md", "hi\n")
	s.put(t, "src/main.go", "package main\n")

	// Default include_hidden=false hides dot-prefixed children.
	o := s.call(t, app.ToolTree, args("depth", 2))
	wantVisible := strings.Join([]string{
		".",
		"└── src/",
		"    └── main.go  (13 B)",
	}, "\n")
	wantExact(t, o, false, wantVisible)

	// include_hidden=true reveals dot-prefixed children.
	oInc := s.call(t, app.ToolTree, args("depth", 1, "include_hidden", true))
	wantInc := strings.Join([]string{
		".",
		"├── .agents/",
		"├── .env  (9 B)",
		"└── src/",
	}, "\n")
	wantExact(t, oInc, false, wantInc)

	// Explicit hidden root path is never filtered out.
	oHiddenRoot := s.call(t, app.ToolTree, args("path", ".agents/memories", "depth", 2))
	wantHiddenRoot := strings.Join([]string{
		".agents/memories",
		"└── global/",
		"    └── summary.md  (3 B)",
	}, "\n")
	wantExact(t, oHiddenRoot, false, wantHiddenRoot)

	// Root directory with ONLY hidden entries explains hidden omission clearly.
	sOnlyHidden := newSession(t)
	sOnlyHidden.put(t, ".a", "1")
	sOnlyHidden.put(t, ".b", "2")
	wantExact(t, sOnlyHidden.call(t, app.ToolTree, args("depth", 1)), false,
		".\n(no visible entries; 2 hidden omitted — pass include_hidden=true to show)")
}

func TestTreeRoundRobinFairnessAndUnreadableChild(t *testing.T) {
	t.Parallel()
	s := newSession(t)
	for i := range 250 {
		s.put(t, fmt.Sprintf("Downloads/file-%03d.bin", i), "x")
	}
	s.put(t, "Projects/mochy/go.mod", "module mochy\n")
	s.put(t, "Documents/notes.txt", "notes\n")

	// Downloads/ has 250 files (> TreeMaxEntries), yet round-robin keeps
	// Projects/mochy/ and Documents/notes.txt visible at depth=2 while showing
	// an explicit omitted count under Downloads/.
	o := s.call(t, app.ToolTree, args("depth", 2))
	if o.IsError {
		t.Fatalf("Tree error: %s", text(o))
	}
	got := text(o)
	for _, want := range []string{
		"Projects/",
		"mochy/",
		"Documents/",
		"notes.txt",
		"Downloads/",
		"more entries)",
		"… (truncated; narrow path or lower depth)",
	} {
		if !strings.Contains(got, want) {
			t.Fatalf("round-robin Tree missing %q:\n%s", want, got)
		}
	}

	// Unreadable child directory renders "(unreadable)" without failing Tree.
	sUnreadable := newSession(t)
	sUnreadable.put(t, "ok/a.txt", "hi")
	sUnreadable.put(t, "locked/secret.txt", "no")
	inv := sUnreadable.e.inv(app.ToolTree, jsonArgs(args("depth", 2)))
	inv.World = unreadableDirWorld{World: sUnreadable.world, deniedSuffix: "/locked"}
	oUnread := sUnreadable.e.exec(t, inv)
	if oUnread.IsError {
		t.Fatalf("Tree with unreadable child failed: %s", text(oUnread))
	}
	wantUnread := strings.Join([]string{
		".",
		"├── locked/  (unreadable)",
		"└── ok/",
		"    └── a.txt  (2 B)",
	}, "\n")
	wantExact(t, oUnread, false, wantUnread)
}

type unreadableDirWorld struct {
	execenv.World
	deniedSuffix string
}

func (w unreadableDirWorld) FS() execenv.FS {
	return unreadableDirFS{FS: w.World.FS(), deniedSuffix: w.deniedSuffix}
}

type unreadableDirFS struct {
	execenv.FS
	deniedSuffix string
}

func (f unreadableDirFS) ReadDir(ctx context.Context, t execenv.Target) ([]execenv.Info, error) {
	if strings.HasSuffix(t.Path, f.deniedSuffix) {
		return nil, errors.New("permission denied")
	}
	return f.FS.ReadDir(ctx, t)
}

func TestTreeCloudSpaceEmptyFolderBrowse(t *testing.T) {
	t.Parallel()
	sp := newMemSpace()
	sp.makeFolder("Projects")
	sp.makeFolder("Documents/Reports")
	sp.seed("notes/a.md", "alpha")
	sp.seed(".hidden/secret.md", "shh")
	s := newCloudSession(t, sp)

	o := s.callNoWorld(t, app.ToolTree, args("path", "space:/", "depth", 2))
	want := strings.Join([]string{
		"space:/",
		"├── Documents/",
		"│   └── Reports/",
		"├── Projects/",
		"└── notes/",
		"    └── a.md  (5 B)",
	}, "\n")
	wantExact(t, o, false, want)

	// Explicit hidden cloud directory works even with default include_hidden=false.
	oHid := s.callNoWorld(t, app.ToolTree, args("path", "space:/.hidden", "depth", 1))
	wantExact(t, oHid, false, "space:/.hidden/\n└── secret.md  (3 B)")
}
