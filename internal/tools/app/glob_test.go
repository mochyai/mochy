//go:build darwin || linux

package app_test

import (
	"context"
	"fmt"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/execenv"
	"github.com/mochyai/mochy/internal/tools/app"
)

// touch sets name's mtime to base plus i seconds.
func (s *session) touch(t *testing.T, name string, i int) {
	t.Helper()
	at := time.Unix(1_700_000_000+int64(i), 0)
	if err := os.Chtimes(s.path(t, name), at, at); err != nil {
		t.Fatal(err)
	}
}

func globLines(t *testing.T, s *session, a map[string]any) []string {
	t.Helper()
	o := s.call(t, app.ToolGlob, a)
	if o.IsError {
		t.Fatalf("Glob %v: %s", a, text(o))
	}
	return strings.Split(text(o), "\n")
}

// Port of TestGlob_BraceExpansion* and the rg flags: braces expanded, no
// ignore files, hidden files included, newest first (mtime descending), names
// at any depth.
func TestGlobMatchesNewestFirst(t *testing.T) {
	t.Parallel()
	s := newSession(t)
	for i, f := range []string{"z/new.ts", ".hidden.js", "ignored.js", "a.go", ".gitignore"} {
		s.put(t, f, "x")
		s.touch(t, f, 10-i)
	}
	s.put(t, ".gitignore", "ignored.js\n")
	s.touch(t, ".gitignore", 0)
	got := strings.Join(globLines(t, s, args("pattern", "**/*.{js,ts}")), ",")
	if got != "z/new.ts,.hidden.js,ignored.js" {
		t.Fatalf("got %s", got)
	}
	if got := strings.Join(globLines(t, s, args("pattern", "*.ts")), ","); got != "z/new.ts" {
		t.Fatalf("a name pattern matches at any depth: %s", got)
	}
	if got := strings.Join(globLines(t, s, args("pattern", "*.ts", "path", "z")), ","); got != "z/new.ts" {
		t.Fatalf("results are relative to the workdir: %s", got)
	}
	abs := s.path(t, "z") + "/*.ts"
	if got := strings.Join(globLines(t, s, args("pattern", abs)), ","); got != "z/new.ts" {
		t.Fatalf("absolute pattern: %s", got)
	}
}

// Port of TestGlob_Truncation: 150 files give the 100 newest and the note.
func TestGlobTruncation(t *testing.T) {
	t.Parallel()
	s := newSession(t)
	for i := range 150 {
		f := fmt.Sprintf("f%03d.txt", i)
		s.put(t, f, "x")
		s.touch(t, f, i)
	}
	lines := globLines(t, s, args("pattern", "*.txt"))
	if len(lines) != 101 || lines[0] != "f149.txt" || lines[99] != "f050.txt" ||
		lines[100] != "(Results are truncated. Consider using a more specific path or pattern.)" {
		t.Fatalf("got %d lines: first %q, last %q", len(lines), lines[0], lines[len(lines)-1])
	}
}

// Port of fsearch TestGlob_SymlinksNotFollowed.
func TestGlobSymlinksNotFollowed(t *testing.T) {
	t.Parallel()
	s := newSession(t)
	s.put(t, "real/a.go", "")
	if err := os.Symlink(s.path(t, "real"), s.path(t, "link")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(s.path(t, "real/a.go"), s.path(t, "b.go")); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(globLines(t, s, args("pattern", "*.go")), ","); got != "real/a.go" {
		t.Fatalf("got %s", got)
	}
}

// No match is empty, a missing directory and an empty pattern are errors.
func TestGlobEdges(t *testing.T) {
	t.Parallel()
	s := newSession(t)
	s.put(t, "a.go", "")
	wantExact(t, s.call(t, app.ToolGlob, args("pattern", "*.rs")), false, "No files found")
	for _, path := range []string{"nope", s.path(t, "nope")} {
		wantExact(t, s.call(t, app.ToolGlob, args("pattern", "*", "path", path)), true,
			errText("Directory does not exist: "+path+". Note: your current working directory is "+s.path(t, ".")+"."))
	}
	wantExact(t, s.call(t, app.ToolGlob, args("pattern", "*", "path", "a.go")), true, errText("Path is not a directory: a.go"))
	wantExact(t, s.call(t, app.ToolGlob, args("path", ".")), true, errText("pattern is required"))
}

// An absolute pattern names its own search root, and an explicit path
// beside it is still checked.
func TestGlobAbsolutePatternChecksPath(t *testing.T) {
	t.Parallel()
	s := newSession(t)
	s.put(t, "z/a.ts", "")
	s.put(t, "a.go", "")
	abs := s.path(t, "z") + "/*.ts"
	wantExact(t, s.call(t, app.ToolGlob, args("pattern", abs, "path", "nope")), true,
		errText("Directory does not exist: nope. Note: your current working directory is "+s.path(t, ".")+"."))
	wantExact(t, s.call(t, app.ToolGlob, args("pattern", abs, "path", "a.go")), true, errText("Path is not a directory: a.go"))
	if got := strings.Join(globLines(t, s, args("pattern", abs, "path", ".")), ","); got != "z/a.ts" {
		t.Fatalf("absolute pattern with a valid path: %s", got)
	}
}

// Patterns that compile to zero regexes (e.g. "/" or "{,}") must never fall
// through to an unfiltered Walk; they return "No files found".
func TestGlobZeroRegexPatternsReturnNoFiles(t *testing.T) {
	t.Parallel()
	s := newSession(t)
	s.put(t, "a.go", "x")
	s.put(t, "sub/b.go", "y")
	for _, pat := range []string{"/", "{,}"} {
		wantExact(t, s.call(t, app.ToolGlob, args("pattern", pat)), false, "No files found")
	}
}

type walkCountingWorld struct {
	execenv.World
	walks    *atomic.Int32
	readDirs *atomic.Int32
	forceTr  bool
	empty    bool
}

func (w walkCountingWorld) FS() execenv.FS {
	return walkCountingFS{FS: w.World.FS(), walks: w.walks, readDirs: w.readDirs, forceTr: w.forceTr, empty: w.empty}
}

type walkCountingFS struct {
	execenv.FS
	walks    *atomic.Int32
	readDirs *atomic.Int32
	forceTr  bool
	empty    bool
}

func (f walkCountingFS) ReadDir(ctx context.Context, t execenv.Target) ([]execenv.Info, error) {
	f.readDirs.Add(1)
	return f.FS.ReadDir(ctx, t)
}

func (f walkCountingFS) Walk(ctx context.Context, t execenv.Target, spec execenv.WalkSpec) (execenv.WalkResult, error) {
	f.walks.Add(1)
	if f.empty {
		return execenv.WalkResult{Truncated: f.forceTr}, nil
	}
	res, err := f.FS.Walk(ctx, t, spec)
	if f.forceTr {
		res.Truncated = true
	}
	return res, err
}

// Glob traverses a nested directory tree in a single FS.Walk call (zero ReadDir
// calls) and surfaces Walk's Truncated flag even when zero entries were returned.
func TestGlobUsesSingleWalkAndSurfacesTruncation(t *testing.T) {
	t.Parallel()
	s := newSession(t)
	for i := range 20 {
		s.put(t, fmt.Sprintf("d%02d/sub/f%02d.go", i, i), "x")
	}
	var walks, readDirs atomic.Int32
	inv := s.e.inv(app.ToolGlob, jsonArgs(args("pattern", "**/*.go")))
	inv.World = walkCountingWorld{World: s.world, walks: &walks, readDirs: &readDirs}
	o := s.e.exec(t, inv)
	if o.IsError || len(strings.Split(text(o), "\n")) != 20 {
		t.Fatalf("Glob nested = isErr=%v text=%q", o.IsError, text(o))
	}
	if walks.Load() != 1 || readDirs.Load() != 0 {
		t.Fatalf("walks=%d readDirs=%d, want 1 and 0", walks.Load(), readDirs.Load())
	}

	invTr := s.e.inv(app.ToolGlob, jsonArgs(args("pattern", "**/*.go")))
	invTr.World = walkCountingWorld{World: s.world, walks: &walks, readDirs: &readDirs, forceTr: true, empty: true}
	oTr := s.e.exec(t, invTr)
	wantExact(t, oTr, false, "No files found\n(Results are truncated. Consider using a more specific path or pattern.)")

	// Brace expansion beyond execenv.MaxWalkPatterns (64) collapses into one
	// alternation instead of failing pattern-count validation.
	exts := make([]string, 70)
	for i := range exts {
		exts[i] = fmt.Sprintf("e%02d", i)
	}
	s.put(t, "many/hit.e69", "ok")
	if got := strings.Join(globLines(t, s, args("pattern", "**/*.{"+strings.Join(exts, ",")+"}")), ","); got != "many/hit.e69" {
		t.Fatalf("Glob 70 braces = %q, want many/hit.e69", got)
	}
}
