package execenvtest

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"io/fs"
	"math/rand/v2"
	"slices"
	"testing"

	"github.com/mochyai/mochy/internal/execenv"
)

var fsCases = []testCase{
	{"FSRoundTripInPlace", testFSRoundTripInPlace},
	{"FSGuards", testFSGuards},
	{"FSCommitCheck", testFSCommitCheck},
	{"FSBoundedRead", testFSBoundedRead},
	{"FSMissingFile", testFSMissingFile},
	{"FSReadDirKeepsSymlinks", testFSReadDirKeepsSymlinks},
	{"FSWalk", testFSWalk},
}

func testFSRoundTripInPlace(t *testing.T, s Subject) {
	ctx := testCtx(t)
	w := ensure(t, s).w
	writeFile(t, w, "dir/f.txt", "first")
	if out, e := run(t, w, "chmod 640 dir/f.txt"); e.Code != 0 {
		t.Fatalf("chmod: %q %+v", out, e)
	}
	tg, err := w.FS().Resolve(ctx, "dir/f.txt")
	must(t, "Resolve", err)
	if tg.DisplayPath != "dir/f.txt" {
		t.Fatalf("DisplayPath = %q, want dir/f.txt", tg.DisplayPath)
	}
	v, err := w.FS().Write(ctx, tg, []byte("second"), execenv.Any())
	must(t, "Write", err)
	b, rv, err := w.FS().Read(ctx, tg, 0, 100)
	must(t, "Read", err)
	if string(b) != "second" || rv != v {
		t.Fatalf("Read = %q %q, want second %q", b, rv, v)
	}
	info, err := w.FS().Stat(ctx, tg)
	must(t, "Stat", err)
	t.Logf("Stat: %+v", info)
	s.NotApplicable.Has(t, "FileModes", info.Mode.Perm() == 0o640)
	if info.Size != 6 || info.Version != v {
		t.Fatalf("Stat = %+v, want size 6, version %q", info, v)
	}
	dtg, err := w.FS().Resolve(ctx, "dir")
	must(t, "Resolve dir", err)
	din, err := w.FS().Stat(ctx, dtg)
	must(t, "Stat dir", err)
	if !din.IsDir || info.IsDir {
		t.Fatalf("IsDir: dir %v, file %v, want true, false", din.IsDir, info.IsDir)
	}
}

func testFSGuards(t *testing.T, s Subject) {
	ctx := testCtx(t)
	w := ensure(t, s).w
	tg, err := w.FS().Resolve(ctx, "g.txt")
	must(t, "Resolve", err)
	v1, err := w.FS().Write(ctx, tg, []byte("one"), execenv.CreateIfAbsent())
	must(t, "CreateIfAbsent on a missing file", err)
	_, err = w.FS().Write(ctx, tg, []byte("x"), execenv.CreateIfAbsent())
	wantErr(t, "CreateIfAbsent on an existing file", err, execenv.ErrVersionConflict)
	v2, err := w.FS().Write(ctx, tg, []byte("two"), execenv.IfVersion(v1))
	must(t, "IfVersion current", err)
	_, err = w.FS().Write(ctx, tg, []byte("x"), execenv.IfVersion(v1))
	wantErr(t, "IfVersion stale", err, execenv.ErrVersionConflict)
	if out, e := run(t, w, "printf external > g.txt"); e.Code != 0 {
		t.Fatalf("external write: %q %+v", out, e)
	}
	_, err = w.FS().Write(ctx, tg, []byte("x"), execenv.IfVersion(v2))
	wantErr(t, "IfVersion after an external change", err, execenv.ErrVersionConflict)
	v3, err := w.FS().Write(ctx, tg, []byte("three"), execenv.Any())
	must(t, "Any", err)
	err = w.FS().Remove(ctx, tg, execenv.IfVersion(v2))
	wantErr(t, "Remove with a stale version", err, execenv.ErrVersionConflict)
	must(t, "Remove current", w.FS().Remove(ctx, tg, execenv.IfVersion(v3)))
	if _, ok := readFile(t, w, "g.txt"); ok {
		t.Fatal("file present after Remove")
	}
	_, err = w.FS().Write(ctx, tg, []byte("x"), execenv.IfVersion(v3))
	wantErr(t, "IfVersion on a removed file", err, execenv.ErrVersionConflict)
}

func testFSCommitCheck(t *testing.T, s Subject) {
	ctx := testCtx(t)
	wd := ensure(t, s)
	fsys := wd.w.FS()

	blocked := execenv.WithCommitCheck(ctx, func(context.Context, func() error) error {
		return fs.ErrPermission
	})

	// Denied Write on a new file must not create the file.
	newTarget, err := fsys.Resolve(ctx, "blocked/new.txt")
	must(t, "Resolve new", err)
	_, err = fsys.Write(blocked, newTarget, []byte("secret"), execenv.CreateIfAbsent())
	wantErr(t, "Write new denied at commit", err, fs.ErrPermission)
	if _, ok := readFile(t, wd.w, "blocked/new.txt"); ok {
		t.Fatal("denied Write published a new file")
	}

	// Denied overwrite must leave existing content intact.
	v1 := writeFile(t, wd.w, "existing.txt", "original")
	existing, err := fsys.Resolve(ctx, "existing.txt")
	must(t, "Resolve existing", err)
	_, err = fsys.Write(blocked, existing, []byte("mutated"), execenv.IfVersion(v1))
	wantErr(t, "Write overwrite denied at commit", err, fs.ErrPermission)
	if got, ok := readFile(t, wd.w, "existing.txt"); !ok || got != "original" {
		t.Fatalf("existing after denied overwrite = %q (ok=%v), want original", got, ok)
	}

	// Denied Remove must leave existing file intact.
	err = fsys.Remove(blocked, existing, execenv.IfVersion(v1))
	wantErr(t, "Remove denied at commit", err, fs.ErrPermission)
	if got, ok := readFile(t, wd.w, "existing.txt"); !ok || got != "original" {
		t.Fatalf("existing after denied remove = %q (ok=%v), want original", got, ok)
	}

	// Allowing commit check runs around both Write and Remove.
	var checks int
	allowed := execenv.WithCommitCheck(ctx, func(_ context.Context, publish func() error) error {
		checks++
		return publish()
	})
	v2, err := fsys.Write(allowed, existing, []byte("updated"), execenv.IfVersion(v1))
	must(t, "Write allowed at commit", err)
	if checks != 1 {
		t.Fatalf("commit checks after Write = %d, want 1", checks)
	}
	if got, ok := readFile(t, wd.w, "existing.txt"); !ok || got != "updated" {
		t.Fatalf("existing after allowed write = %q (ok=%v), want updated", got, ok)
	}
	must(t, "Remove allowed at commit", fsys.Remove(allowed, existing, execenv.IfVersion(v2)))
	if checks != 2 {
		t.Fatalf("commit checks after Remove = %d, want 2", checks)
	}
	if _, ok := readFile(t, wd.w, "existing.txt"); ok {
		t.Fatal("existing still present after allowed Remove")
	}
}

func testFSBoundedRead(t *testing.T, s Subject) {
	w := ensure(t, s).w
	data := make([]byte, 300<<10)
	r := rand.NewChaCha8([32]byte{1})
	r.Read(data)
	tg, err := w.FS().Resolve(testCtx(t), "big.bin")
	must(t, "Resolve", err)
	v, err := w.FS().Write(testCtx(t), tg, data, execenv.Any())
	must(t, "Write", err)
	var got []byte
	for off := int64(0); off < int64(len(data)); {
		b, bv, err := w.FS().Read(testCtx(t), tg, off, 7777)
		must(t, "Read", err)
		if len(b) == 0 || len(b) > 7777 || bv != v {
			t.Fatalf("Read at %d: %d bytes, version %q (want %q)", off, len(b), bv, v)
		}
		got = append(got, b...)
		off += int64(len(b))
	}
	if !bytes.Equal(got, data) {
		t.Fatal("concatenated reads differ from the file")
	}
	b, _, err := w.FS().Read(testCtx(t), tg, int64(len(data)), 10)
	must(t, "Read at the end", err)
	if len(b) != 0 {
		t.Fatalf("Read at the end returned %d bytes", len(b))
	}
}

// A missing file is fs.ErrNotExist, never ErrNotFound (that is the world).
func testFSMissingFile(t *testing.T, s Subject) {
	ctx := testCtx(t)
	w := ensure(t, s).w
	tg, err := w.FS().Resolve(ctx, "absent/x.txt")
	must(t, "Resolve a missing path", err)
	_, err = w.FS().Stat(ctx, tg)
	wantErr(t, "Stat", err, fs.ErrNotExist)
	_, _, err = w.FS().Read(ctx, tg, 0, 10)
	wantErr(t, "Read", err, fs.ErrNotExist)
	if errors.Is(err, execenv.ErrNotFound) {
		t.Fatalf("Read of a missing file matches ErrNotFound: %v", err)
	}
	writeFile(t, w, "d/a.txt", "a")
	writeFile(t, w, "d/b.txt", "bb")
	dir, err := w.FS().Resolve(ctx, "d")
	must(t, "Resolve dir", err)
	ents, err := w.FS().ReadDir(ctx, dir)
	must(t, "ReadDir", err)
	if len(ents) != 2 || ents[0].Name != "a.txt" || ents[1].Name != "b.txt" || ents[1].Size != 2 {
		t.Fatalf("ReadDir = %+v, want a.txt and b.txt (2 bytes)", ents)
	}
}

// ReadDir reports symbolic links as links (ModeSymlink, IsDir false),
// dangling links included, rather than resolving their targets.
func testFSReadDirKeepsSymlinks(t *testing.T, s Subject) {
	ctx := testCtx(t)
	w := ensure(t, s).w
	writeFile(t, w, "d/a.txt", "hello")
	writeFile(t, w, "d/sub/b.txt", "sub")
	if out, e := run(t, w, "ln -s a.txt d/symfile"); e.Code != 0 {
		t.Fatalf("make file link: %q %+v", out, e)
	}
	out, _ := run(t, w, "test -L d/symfile && echo link")
	s.NotApplicable.Need(t, "Symlinks", out == "link\n")
	if out, e := run(t, w, "ln -s sub d/symdir && ln -s . d/loop && ln -s missing d/dangling"); e.Code != 0 {
		t.Fatalf("make links: %q %+v", out, e)
	}
	dir, err := w.FS().Resolve(ctx, "d")
	must(t, "Resolve d", err)
	ents, err := w.FS().ReadDir(ctx, dir)
	must(t, "ReadDir d", err)
	byName := make(map[string]execenv.Info, len(ents))
	for _, e := range ents {
		byName[e.Name] = e
	}
	if len(byName) != 6 {
		t.Fatalf("ReadDir = %+v, want 6 entries", ents)
	}
	if a := byName["a.txt"]; a.IsDir || !a.Mode.IsRegular() || a.Mode&fs.ModeSymlink != 0 || a.Size != 5 {
		t.Fatalf("a.txt = %+v, want regular file of 5 bytes", a)
	}
	if sub := byName["sub"]; !sub.IsDir || !sub.Mode.IsDir() || sub.Mode&fs.ModeSymlink != 0 {
		t.Fatalf("sub = %+v, want directory", sub)
	}
	for _, name := range []string{"symfile", "symdir", "loop", "dangling"} {
		e, ok := byName[name]
		if !ok {
			t.Fatalf("ReadDir missing %q: %+v", name, ents)
		}
		if e.IsDir || e.Mode.IsDir() || e.Mode&fs.ModeSymlink == 0 {
			t.Fatalf("%s = %+v (mode %v), want symlink with IsDir=false", name, e, e.Mode)
		}
	}
}

func testFSWalk(t *testing.T, s Subject) {
	ctx := testCtx(t)
	w := ensure(t, s).w

	missing, err := w.FS().Resolve(ctx, "no-such-walk-dir")
	must(t, "Resolve missing", err)
	if _, err := w.FS().Walk(ctx, missing, execenv.WalkSpec{}); !errors.Is(err, fs.ErrNotExist) || errors.Is(err, execenv.ErrNotFound) {
		t.Fatalf("Walk missing err = %v, want fs.ErrNotExist (not ErrNotFound)", err)
	}

	writeFile(t, w, "wt/b.txt", "bb")
	writeFile(t, w, "wt/a/x.go", "package x")
	writeFile(t, w, "wt/a/y.txt", "long-content-over-five-bytes")
	writeFile(t, w, "wt/.hidden.go", "package h")
	// Probe symlink support outside wt/ so a copying ln -s does not add an extra file to wt/.
	if out, e := run(t, w, "ln -s wt/b.txt probe-sym"); e.Code != 0 {
		t.Fatalf("probe link: %q %+v", out, e)
	}
	if out, _ := run(t, w, "test -L probe-sym && echo link"); s.NotApplicable.Has(t, "Symlinks", out == "link\n") {
		if out, e := run(t, w, "ln -s b.txt wt/symfile && ln -s a wt/symdir && ln -s . wt/loop && ln -s missing wt/dangling"); e.Code != 0 {
			t.Fatalf("make links: %q %+v", out, e)
		}
	}

	root, err := w.FS().Resolve(ctx, "wt")
	must(t, "Resolve wt", err)

	// Full walk: regular files only (no symlinks), deterministic name-sorted DFS.
	all, err := w.FS().Walk(ctx, root, execenv.WalkSpec{})
	must(t, "Walk all", err)
	if all.Truncated {
		t.Fatalf("Walk all unexpectedly truncated: %+v", all)
	}
	wantRels := []string{".hidden.go", "a/x.go", "a/y.txt", "b.txt"}
	gotRels := make([]string, len(all.Entries))
	for i, e := range all.Entries {
		gotRels[i] = e.Rel
		if e.ModTime.IsZero() {
			t.Errorf("entry %s has zero ModTime", e.Rel)
		}
		if len(e.SHA256) != 0 {
			t.Errorf("entry %s unexpectedly hashed when HashUpTo=0", e.Rel)
		}
	}
	if !slices.Equal(gotRels, wantRels) {
		t.Fatalf("Walk all rels = %v, want %v", gotRels, wantRels)
	}

	// MatchRegex pushdown (multiple patterns OR'd).
	filtered, err := w.FS().Walk(ctx, root, execenv.WalkSpec{
		MatchRegex: []string{`\.go$`, `^b\.txt$`},
	})
	must(t, "Walk regex", err)
	var filtRels []string
	for _, e := range filtered.Entries {
		filtRels = append(filtRels, e.Rel)
	}
	if !slices.Equal(filtRels, []string{".hidden.go", "a/x.go", "b.txt"}) || filtered.Truncated {
		t.Fatalf("Walk regex = %v truncated=%v", filtRels, filtered.Truncated)
	}

	// Invalid regex returns error.
	if _, err := w.FS().Walk(ctx, root, execenv.WalkSpec{MatchRegex: []string{"("}}); err == nil {
		t.Fatal("Walk invalid regex succeeded")
	}

	// HashUpTo hashes files <= limit and omits larger ones.
	hashed, err := w.FS().Walk(ctx, root, execenv.WalkSpec{HashUpTo: 10})
	must(t, "Walk hashed", err)
	wantBB := sha256.Sum256([]byte("bb"))
	for _, e := range hashed.Entries {
		switch e.Rel {
		case "b.txt":
			if !bytes.Equal(e.SHA256, wantBB[:]) || e.Size != 2 {
				t.Fatalf("b.txt = size %d hash %x, want 2 %x", e.Size, e.SHA256, wantBB)
			}
		case "a/y.txt":
			if len(e.SHA256) != 0 {
				t.Fatalf("a/y.txt (> HashUpTo) unexpectedly hashed: %x", e.SHA256)
			}
		}
	}

	// MaxMatches stops cleanly with Truncated=true.
	capped, err := w.FS().Walk(ctx, root, execenv.WalkSpec{MaxMatches: 2})
	must(t, "Walk MaxMatches", err)
	if !capped.Truncated || len(capped.Entries) != 2 {
		t.Fatalf("Walk MaxMatches=2 = len %d truncated=%v", len(capped.Entries), capped.Truncated)
	}

	// MaxBytes stops cleanly with Truncated=true.
	byteCapped, err := w.FS().Walk(ctx, root, execenv.WalkSpec{MaxBytes: execenv.WalkEntryBytes(".hidden.go")})
	must(t, "Walk MaxBytes", err)
	if !byteCapped.Truncated || len(byteCapped.Entries) != 1 {
		t.Fatalf("Walk MaxBytes = len %d truncated=%v", len(byteCapped.Entries), byteCapped.Truncated)
	}
}
