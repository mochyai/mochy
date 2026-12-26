package data_test

import (
	"errors"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/files/app"
	"github.com/mochyai/mochy/internal/files/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/store"
)

type level struct {
	es   []domain.EntryView
	dirs []domain.Path
}

func levelOf(t *testing.T, db store.DB, owner kernel.OwnerID, dir string) (level, error) {
	t.Helper()
	d, err := domain.ParseDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	return read(t, db, func(s app.Store) (level, error) {
		es, dirs, err := s.Level(owner, d)
		return level{es, dirs}, err
	})
}

func seed(t *testing.T, db store.DB, owner kernel.OwnerID, ps ...string) {
	t.Helper()
	for _, p := range ps {
		must(t, p, apply(t, db, put(owner, view(t, owner, p, pending(t, owner, domain.UseEntry, p, p)), "")))
	}
}

// A level is the files directly in dir and the subdirectories holding
// files, each found once however many files it holds; a sibling sharing
// the name's prefix (d-x, d0) and LIKE's wildcards in names do not leak in.
func testLevel(t *testing.T, db store.DB) {
	seed(t, db, "lv", "d", "d/a", "d/b/x", "d/b/y/z", "d/c/q", "d-x", "d0", "e", "p%_/f", "p%_/g/h", "pa_/f")
	seed(t, db, "lw", "d/z/other")
	for _, tt := range []struct {
		dir        string
		want, dirs []string
	}{
		{"", []string{"d", "d-x", "d0", "e"}, []string{"d", "p%_", "pa_"}},
		{"d", []string{"d/a"}, []string{"d/b", "d/c"}},
		{"d/b", []string{"d/b/x"}, []string{"d/b/y"}},
		{"p%_", []string{"p%_/f"}, []string{"p%_/g"}},
		{"zz", nil, nil},
	} {
		l, err := levelOf(t, db, "lv", tt.dir)
		if err != nil || !equal(paths(l.es), tt.want) || !equal(dirNames(l.dirs), tt.dirs) {
			t.Errorf("level %q = %v %v, %v; want %v %v", tt.dir, paths(l.es), dirNames(l.dirs), err, tt.want, tt.dirs)
		}
	}
}

// Folders made are kept once, listed under their parents with the
// directories that hold files, and dropped with their subtree only.
func testFolders(t *testing.T, db store.DB) {
	seed(t, db, "fo", "a/file")
	for _, p := range []string{"a", "a/empty", "b/c/d", "b/c/d", "a0"} {
		fp, err := domain.ParsePath(p)
		if err != nil {
			t.Fatal(err)
		}
		_, err = read(t, db, func(s app.Store) (struct{}, error) { return struct{}{}, s.PutFolder("fo", fp) })
		must(t, "put folder "+p, err)
	}
	l, err := levelOf(t, db, "fo", "")
	if err != nil || !equal(dirNames(l.dirs), []string{"a", "a0", "b"}) || len(l.es) != 0 {
		t.Fatalf("root = %v %v, %v", paths(l.es), dirNames(l.dirs), err)
	}
	if l, err := levelOf(t, db, "fo", "b"); err != nil || !equal(dirNames(l.dirs), []string{"b/c"}) {
		t.Fatalf("b = %v, %v", dirNames(l.dirs), err)
	}
	a, _ := domain.ParsePath("a")
	_, err = read(t, db, func(s app.Store) (struct{}, error) { return struct{}{}, s.DropFolders("fo", a) })
	must(t, "drop", err)
	fs, err := read(t, db, func(s app.Store) ([]domain.Path, error) { return s.Folders("fo", domain.Path{}) })
	if err != nil || !equal(dirNames(fs), []string{"a0", "b/c/d"}) {
		t.Fatalf("after drop = %v, %v", dirNames(fs), err)
	}
	if _, err := read(t, db, func(s app.Store) (struct{}, error) { return struct{}{}, s.DropFolders("fo", domain.Path{}) }); !errors.Is(err, domain.ErrInvalidPath) {
		t.Fatalf("drop root = %v", err)
	}
	if _, err := read(t, db, func(s app.Store) (struct{}, error) { return struct{}{}, s.DropSessionFolders("fo", domain.Path{}) }); !errors.Is(err, domain.ErrInvalidPath) {
		t.Fatalf("drop session folders root = %v", err)
	}
}

// An entry keeps its MD5 and modified time; a row without them reads
// zero values.
func testEntryColumns(t *testing.T, db store.DB) {
	o := pending(t, "ec", domain.UseEntry, "f", "f")
	v := view(t, "ec", "f", o)
	v.MD5, v.Modified = domain.MD5Of([]byte("f")), t0.Add(time.Second)
	must(t, "put", apply(t, db, put("ec", v, "")))
	seed(t, db, "ec", "g")
	l, err := levelOf(t, db, "ec", "")
	if err != nil || len(l.es) != 2 {
		t.Fatalf("level = %+v, %v", l, err)
	}
	if got := l.es[0]; got.MD5 != v.MD5 || !got.Modified.Equal(v.Modified) {
		t.Fatalf("f = %+v", got)
	}
	if got := l.es[1]; !got.MD5.IsZero() || !got.Modified.IsZero() {
		t.Fatalf("g = %+v", got)
	}
}
