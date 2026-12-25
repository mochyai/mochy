package data_test

import (
	"errors"
	"testing"
	"time"

	"context"
	"github.com/mochyai/mochy/internal/files/app"
	filesdata "github.com/mochyai/mochy/internal/files/data"
	"github.com/mochyai/mochy/internal/files/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/query"
	"github.com/mochyai/mochy/internal/store/storetest/matrix"
)

func TestMigrationParity(t *testing.T) {
	t.Parallel()
	matrix.CheckMigrationParity(t, []store.Migrations{filesdata.Migrations()})
}

func TestStore(t *testing.T) {
	t.Parallel()
	runMatrix(t, func(t *testing.T, db store.DB) {
		for _, c := range []struct {
			name string
			fn   func(*testing.T, store.DB)
		}{
			{"ObjectRoundTripAndCAS", testObjectCAS},
			{"IdemUnique", testIdemUnique},
			{"NamedKeyUnique", testNamedKeyUnique},
			{"OwnerIsolation", testOwnerIsolation},
			{"EntryCAS", testEntryCAS},
			{"ListEntries", testListEntries},
			{"Level", testLevel},
			{"Folders", testFolders},
			{"EntryColumns", testEntryColumns},
			{"DropObject", testDropObject},
			{"ReclaimInTx", testReclaimInTx},
			{"SpaceID", testSpaceID},
		} {
			t.Run(c.name, func(t *testing.T) { c.fn(t, db) })
		}
	})
}

var t0 = time.Date(2026, 10, 30, 12, 0, 0, 0, time.UTC)

var limits = func() domain.Limits {
	l, err := domain.NewLimits(map[domain.Use]int64{domain.UseAttachment: 100, domain.UseEntry: 100}, time.Hour)
	if err != nil {
		panic(err)
	}
	return l
}()

func pending(t *testing.T, owner kernel.OwnerID, use domain.Use, target string, content string) domain.Object {
	t.Helper()
	var p domain.Path
	if target != "" {
		var err error
		if p, err = domain.ParsePath(target); err != nil {
			t.Fatal(err)
		}
	}
	d := domain.Declared{Size: int64(len(content)), Hash: domain.HashOf([]byte(content)), MediaType: "text/plain", Name: "n.txt"}
	o, err := domain.NewPending(owner, use, d, p, t0, limits)
	if err != nil {
		t.Fatal(err)
	}
	return o
}

// bind is files' Binder over files/data, queueing reclaims in the test
// jobs table.
var bind = app.Binder{Rows: filesdata.Bind, Work: txWork{}}

func apply(t *testing.T, db store.DB, ch app.Changes) error {
	t.Helper()
	return db.InTx(t.Context(), func(ctx context.Context, tx store.Tx) error { return bind.Bind(ctx, tx).Apply(ch) })
}

func read[T any](t *testing.T, db store.DB, fn func(s app.Store) (T, error)) (T, error) {
	t.Helper()
	var v T
	err := db.InTx(t.Context(), func(ctx context.Context, tx store.Tx) (err error) {
		v, err = fn(bind.Bind(ctx, tx))
		return err
	})
	return v, err
}

func testObjectCAS(t *testing.T, db store.DB) {
	o := pending(t, "u1", domain.UseAttachment, "", "hello")
	must(t, "insert", apply(t, db, app.Changes{Objects: []app.ObjectWrite{{Obj: o}}}))
	if err := apply(t, db, app.Changes{Objects: []app.ObjectWrite{{Obj: o}}}); !errors.Is(err, domain.ErrVersionConflict) {
		t.Fatalf("second insert = %v, want ErrVersionConflict", err)
	}
	type got struct {
		o domain.Object
		v app.Version
	}
	g, err := read(t, db, func(s app.Store) (got, error) {
		o, v, err := s.Object("u1", o.ID())
		return got{o, v}, err
	})
	if err != nil || g.v != 1 || g.o.Snapshot() != o.Snapshot() {
		t.Fatalf("read = %+v v%d, %v; want %+v v1", g.o.Snapshot(), g.v, err, o.Snapshot())
	}
	must(t, "commit", o.Commit(domain.Observed{Size: 5, Hash: domain.HashOf([]byte("hello"))}, t0))
	if err := apply(t, db, app.Changes{Objects: []app.ObjectWrite{{Obj: o, Expected: 2}}}); !errors.Is(err, domain.ErrVersionConflict) {
		t.Fatalf("stale CAS = %v, want ErrVersionConflict", err)
	}
	must(t, "CAS", apply(t, db, app.Changes{Objects: []app.ObjectWrite{{Obj: o, Expected: 1}}}))
	g, err = read(t, db, func(s app.Store) (got, error) {
		o, v, err := s.Object("u1", o.ID())
		return got{o, v}, err
	})
	if err != nil || g.v != 2 || g.o.State() != domain.Committed || g.o.Key() != o.Key() {
		t.Fatalf("after CAS = %s v%d, %v", g.o.State(), g.v, err)
	}
}

func testIdemUnique(t *testing.T, db store.DB) {
	a, b := pending(t, "u1", domain.UseAttachment, "", "a"), pending(t, "u1", domain.UseAttachment, "", "b")
	theirs := pending(t, "u2", domain.UseAttachment, "", "a")
	must(t, "first", apply(t, db, app.Changes{Objects: []app.ObjectWrite{{Obj: a, IdemKey: "w:1"}}}))
	if err := apply(t, db, app.Changes{Objects: []app.ObjectWrite{{Obj: b, IdemKey: "w:1"}}}); !errors.Is(err, domain.ErrVersionConflict) {
		t.Fatalf("idem clash = %v, want ErrVersionConflict", err)
	}
	must(t, "other owner, same key", apply(t, db, app.Changes{Objects: []app.ObjectWrite{{Obj: theirs, IdemKey: "w:1"}}}))
	must(t, "no key twice", apply(t, db, app.Changes{Objects: []app.ObjectWrite{{Obj: b}, {Obj: pending(t, "u1", domain.UseAttachment, "", "c")}}}))
	o, err := read(t, db, func(s app.Store) (domain.Object, error) {
		o, _, err := s.ObjectByIdem("u1", "w:1")
		return o, err
	})
	if err != nil || o.ID() != a.ID() {
		t.Fatalf("by idem = %s, %v; want %s", o.ID(), err, a.ID())
	}
}

func named(t *testing.T, owner kernel.OwnerID, name, content string) domain.Object {
	t.Helper()
	o, err := domain.NewNamedAttachment(owner, "d", name, domain.Declared{Size: int64(len(content)),
		Hash: domain.HashOf([]byte(content)), MediaType: "text/plain"}, t0, limits)
	if err != nil {
		t.Fatal(err)
	}
	return o
}

// A named key is stored with its row, read back by (owner, key), and an
// (owner, key) pair holds one row; ID-keyed rows (NULL key) never clash.
func testNamedKeyUnique(t *testing.T, db store.DB) {
	a := named(t, "u1", "k.txt", "a")
	must(t, "first", apply(t, db, app.Changes{Objects: []app.ObjectWrite{{Obj: a}}}))
	if err := apply(t, db, app.Changes{Objects: []app.ObjectWrite{{Obj: named(t, "u1", "k.txt", "b")}}}); !errors.Is(err, domain.ErrVersionConflict) {
		t.Fatalf("key clash = %v, want ErrVersionConflict", err)
	}
	must(t, "other owner, same name", apply(t, db, app.Changes{Objects: []app.ObjectWrite{{Obj: named(t, "u2", "k.txt", "a")}}}))
	must(t, "two ID-keyed rows", apply(t, db, app.Changes{Objects: []app.ObjectWrite{
		{Obj: pending(t, "u1", domain.UseAttachment, "", "p")}, {Obj: pending(t, "u1", domain.UseAttachment, "", "q")}}}))
	o, err := read(t, db, func(s app.Store) (domain.Object, error) {
		o, _, err := s.ObjectByKey("u1", "u/u1/d/k.txt")
		return o, err
	})
	if err != nil || o != a {
		t.Fatalf("by key = %+v, %v; want %+v", o.Snapshot(), err, a.Snapshot())
	}
	got, err := read(t, db, func(s app.Store) (domain.Object, error) {
		o, _, err := s.Object("u1", a.ID())
		return o, err
	})
	if err != nil || got.Key() != "u/u1/d/k.txt" {
		t.Fatalf("by id key = %q, %v", got.Key(), err)
	}
	if _, err := read(t, db, func(s app.Store) (domain.Object, error) {
		o, _, err := s.ObjectByKey("u2", "u/u1/d/k.txt")
		return o, err
	}); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("other owner by key = %v, want ErrNotFound", err)
	}
}

func testOwnerIsolation(t *testing.T, db store.DB) {
	o := pending(t, "u1", domain.UseAttachment, "", "x")
	must(t, "insert", apply(t, db, app.Changes{Objects: []app.ObjectWrite{{Obj: o}}}))
	if _, err := read(t, db, func(s app.Store) (domain.Object, error) {
		o, _, err := s.Object("u2", o.ID())
		return o, err
	}); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("other owner's object = %v, want ErrNotFound", err)
	}
	objs, err := read(t, db, func(s app.Store) ([]domain.Object, error) { return s.Objects("u2", []domain.ObjectID{o.ID()}) })
	if err != nil || len(objs) != 0 {
		t.Fatalf("other owner's Objects = %d, %v", len(objs), err)
	}
	if err := apply(t, db, app.Changes{Objects: []app.ObjectWrite{{Obj: pending(t, "u2", domain.UseAttachment, "", "x")}}}); err != nil {
		t.Fatalf("u2 insert: %v", err)
	}
	stolen := domain.RestoreObject(domain.ObjectSnapshot{Owner: "u2", ID: o.ID(), Use: o.Use(), Declared: o.Declared(),
		State: domain.Committed, ExpiresAt: o.ExpiresAt()})
	if err := apply(t, db, app.Changes{Objects: []app.ObjectWrite{{Obj: stolen, Expected: 1}}}); !errors.Is(err, domain.ErrVersionConflict) {
		t.Fatalf("CAS on another owner's row = %v, want ErrVersionConflict", err)
	}
	if err := apply(t, db, app.Changes{Objects: []app.ObjectWrite{{Obj: stolen}}}); !errors.Is(err, domain.ErrVersionConflict) {
		t.Fatalf("insert reusing another owner's id = %v, want ErrVersionConflict", err)
	}
}

func view(t *testing.T, owner kernel.OwnerID, p string, o domain.Object) domain.EntryView {
	t.Helper()
	path, err := domain.ParsePath(p)
	if err != nil {
		t.Fatal(err)
	}
	d := o.Declared()
	return domain.EntryView{
		Owner:     owner,
		Path:      path,
		FileID:    domain.NewFileID(),
		ObjectID:  o.ID(),
		Version:   1,
		Token:     domain.FormatEntryToken(o.ID(), 1),
		Size:      d.Size,
		Hash:      d.Hash,
		MediaType: d.MediaType,
	}
}

func put(owner kernel.OwnerID, v domain.EntryView, expected domain.EntryToken) app.Changes {
	return app.Changes{Entries: []app.EntryWrite{{Owner: owner, Entry: v, Path: v.Path, Expected: expected}}}
}

func del(owner kernel.OwnerID, p domain.Path, expected domain.EntryToken) app.Changes {
	return app.Changes{Entries: []app.EntryWrite{{Owner: owner, Path: p, Expected: expected, Delete: true}}}
}

func testEntryCAS(t *testing.T, db store.DB) {
	o1, o2 := pending(t, "u1", domain.UseEntry, "e/a", "1"), pending(t, "u1", domain.UseEntry, "e/a", "22")
	v1, v2 := view(t, "u1", "e/a", o1), view(t, "u1", "e/a", o2)
	v2.FileID = v1.FileID
	v2.Version = 2
	v2.Token = domain.FormatEntryToken(o2.ID(), 2)
	for _, tt := range []struct {
		name string
		ch   app.Changes
		want error
	}{
		{"delete absent expecting absent", del("u1", v1.Path, ""), nil},
		{"create", put("u1", v1, ""), nil},
		{"create again", put("u1", v1, ""), domain.ErrVersionConflict},
		{"delete expecting absent", del("u1", v1.Path, ""), domain.ErrVersionConflict},
		{"replace with stale token", put("u1", v2, "stale"), domain.ErrVersionConflict},
		{"other owner replace", put("u2", v2, v1.Token), domain.ErrVersionConflict},
		{"replace", put("u1", v2, v1.Token), nil},
		{"delete with old token", del("u1", v1.Path, v1.Token), domain.ErrVersionConflict},
	} {
		if err := apply(t, db, tt.ch); !errors.Is(err, tt.want) || (tt.want == nil && err != nil) {
			t.Fatalf("%s: err = %v, want %v", tt.name, err, tt.want)
		}
	}
	e, err := read(t, db, func(s app.Store) (domain.SpaceEntry, error) { return s.Entry("u1", v1.Path) })
	if err != nil || e.View() != v2 {
		t.Fatalf("entry = %+v, %v; want %+v", e.View(), err, v2)
	}
	m, err := read(t, db, func(s app.Store) (map[domain.Path]domain.EntryView, error) {
		return s.Entries("u1", []domain.Path{v1.Path, mustPath(t, "e/none")})
	})
	if err != nil || len(m) != 1 || m[v1.Path] != v2 {
		t.Fatalf("Entries = %v, %v", m, err)
	}
	must(t, "delete", apply(t, db, del("u1", v1.Path, v2.Token)))
	if _, err := read(t, db, func(s app.Store) (domain.SpaceEntry, error) { return s.Entry("u1", v1.Path) }); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("deleted entry = %v, want ErrNotFound", err)
	}
}

func mustPath(t *testing.T, s string) domain.Path {
	t.Helper()
	p, err := domain.ParsePath(s)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func paths(es []domain.EntryView) []string {
	var out []string
	for _, e := range es {
		out = append(out, e.Path.String())
	}
	return out
}

func dirNames(ds []domain.Path) []string {
	var out []string
	for _, d := range ds {
		out = append(out, d.String())
	}
	return out
}

type page struct {
	es   []domain.EntryView
	dirs []domain.Path
	next string
}

func list(t *testing.T, db store.DB, dir, cursor string, limit int) (page, error) {
	t.Helper()
	d, err := domain.ParseDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	return read(t, db, func(s app.Store) (page, error) {
		es, dirs, next, err := s.ListEntries("lu", d, cursor, limit)
		return page{es, dirs, next}, err
	})
}

func testListEntries(t *testing.T, db store.DB) {
	for _, p := range []string{"d", "d/a", "d/b/x", "d/b/y", "d-x", "d0", "e"} {
		must(t, p, apply(t, db, put("lu", view(t, "lu", p, pending(t, "lu", domain.UseEntry, p, p)), "")))
	}
	must(t, "other owner", apply(t, db, put("lx", view(t, "lx", "d/z", pending(t, "lx", domain.UseEntry, "d/z", "z")), "")))
	for _, tt := range []struct {
		dir, cursor string
		limit       int
		want, dirs  []string
		next        string
	}{
		{"d", "", 2, []string{"d", "d/a"}, nil, "d/a"},
		{"d", "d/a", 2, []string{"d/b/x", "d/b/y"}, []string{"d/b"}, ""},
		{"d/b", "", 10, []string{"d/b/x", "d/b/y"}, nil, ""},
		{"", "", 10, []string{"d", "d-x", "d/a", "d/b/x", "d/b/y", "d0", "e"}, []string{"d"}, ""},
		{"zz", "", 10, nil, nil, ""},
	} {
		pg, err := list(t, db, tt.dir, tt.cursor, tt.limit)
		if err != nil || !equal(paths(pg.es), tt.want) || !equal(dirNames(pg.dirs), tt.dirs) || pg.next != tt.next {
			t.Errorf("list %q after %q: %v %v next %q, %v; want %v %v next %q",
				tt.dir, tt.cursor, paths(pg.es), dirNames(pg.dirs), pg.next, err, tt.want, tt.dirs, tt.next)
		}
	}
	if _, err := list(t, db, "d", "../x", 2); !errors.Is(err, domain.ErrInvalidPath) {
		t.Fatalf("bad cursor = %v, want ErrInvalidPath", err)
	}
}

func equal(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func testDropObject(t *testing.T, db store.DB) {
	o := pending(t, "du", domain.UseAttachment, "", "x")
	must(t, "insert", apply(t, db, app.Changes{Objects: []app.ObjectWrite{{Obj: o}}}))
	ref := app.ObjectRef{Owner: "du", ID: o.ID(), Expected: 1}
	stale := ref
	stale.Expected = 7
	if err := apply(t, db, app.Changes{DropObjects: []app.ObjectRef{stale}}); !errors.Is(err, domain.ErrVersionConflict) {
		t.Fatalf("stale drop = %v, want ErrVersionConflict", err)
	}
	must(t, "drop", apply(t, db, app.Changes{DropObjects: []app.ObjectRef{ref}}))
	must(t, "drop again", apply(t, db, app.Changes{DropObjects: []app.ObjectRef{ref}}))
	if _, err := read(t, db, func(s app.Store) (domain.Object, error) {
		o, _, err := s.Object("du", o.ID())
		return o, err
	}); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("dropped row = %v", err)
	}
}

// Reclaim items commit with the rows that schedule them, once per
// (ID, Stage), and roll back with them.
func testReclaimInTx(t *testing.T, db store.DB) {
	o := pending(t, "ru", domain.UseAttachment, "", "x")
	r := app.ReclaimAt{Owner: "ru", ID: o.ID(), Stage: app.StagePending, At: t0}
	must(t, "insert", apply(t, db, app.Changes{Objects: []app.ObjectWrite{{Obj: o}}, Reclaim: []app.ReclaimAt{r, r}}))
	key := string(o.ID()) + "@pending"
	if p := jobs(t, db)[key]; p != `{"owner":"ru","object_id":"`+string(o.ID())+`","stage":"pending"}` {
		t.Fatalf("job %s payload %q", key, p)
	}
	o2 := pending(t, "ru", domain.UseAttachment, "", "y")
	r2 := app.ReclaimAt{Owner: "ru", ID: o2.ID(), Stage: app.StagePending, At: t0}
	err := apply(t, db, app.Changes{Objects: []app.ObjectWrite{{Obj: o2}, {Obj: o2}}, Reclaim: []app.ReclaimAt{r2}})
	if !errors.Is(err, domain.ErrVersionConflict) {
		t.Fatalf("failing apply = %v", err)
	}
	err = db.InTx(t.Context(), func(ctx context.Context, tx store.Tx) error {
		if err := bind.Bind(ctx, tx).Apply(app.Changes{Objects: []app.ObjectWrite{{Obj: o2}}, Reclaim: []app.ReclaimAt{r2}}); err != nil {
			return err
		}
		return errors.New("later step failed")
	})
	if err == nil {
		t.Fatal("Do returned nil")
	}
	if _, ok := jobs(t, db)[string(o2.ID())+"@pending"]; ok {
		t.Fatal("reclaim item survived the rollback")
	}
	if _, err := read(t, db, func(s app.Store) (domain.Object, error) {
		o, _, err := s.Object("ru", o2.ID())
		return o, err
	}); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("row survived the rollback: %v", err)
	}
}

func testSpaceID(t *testing.T, db store.DB) {
	first := domain.NewSpaceID()
	got, err := read(t, db, func(s app.Store) (string, error) {
		return s.EnsureSpaceID("u1", first, t0)
	})
	if err != nil || got != first {
		t.Fatalf("first EnsureSpaceID = %q, %v; want %q", got, err, first)
	}
	// A second call with a different candidate must keep and return the original row.
	again, err := read(t, db, func(s app.Store) (string, error) {
		return s.EnsureSpaceID("u1", domain.NewSpaceID(), t0.Add(time.Hour))
	})
	if err != nil || again != first {
		t.Fatalf("second EnsureSpaceID = %q, %v; want %q", again, err, first)
	}
	other := domain.NewSpaceID()
	gotOther, err := read(t, db, func(s app.Store) (string, error) {
		return s.EnsureSpaceID("u2", other, t0.Add(time.Minute))
	})
	if err != nil || gotOther != other || gotOther == first {
		t.Fatalf("other owner EnsureSpaceID = %q, %v; want %q", gotOther, err, other)
	}
	// Verify created_at round-trips as UTC time.Time on both PG and SQLite.
	var createdAt time.Time
	err = db.Read(t.Context(), func(_ context.Context, rh store.Snapshot) error {
		return query.Of(rh).QueryRow(`SELECT created_at FROM files_spaces WHERE owner = ?`, "u1").Scan(&createdAt)
	})
	if err != nil || !createdAt.Equal(t0) {
		t.Fatalf("created_at = %v, %v; want %v", createdAt, err, t0)
	}
}
