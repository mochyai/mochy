package data_test

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/files/app"
	filesdata "github.com/mochyai/mochy/internal/files/data"
	"github.com/mochyai/mochy/internal/files/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/storetest"
)

func heardPrefHints(t *testing.T, db store.DB, ch <-chan store.Hint) []kernel.PrefHint {
	t.Helper()
	var got []kernel.PrefHint
	for _, h := range storetest.AwaitMarker(t, db, ch, kernel.PrefTopic) {
		if h.Topic != kernel.PrefTopic {
			continue
		}
		p, err := kernel.DecodePrefHint(h.Payload)
		if err != nil {
			t.Fatalf("hint payload %q: %v", h.Payload, err)
		}
		got = append(got, p)
	}
	return got
}

func TestSpaceHints(t *testing.T) {
	t.Parallel()
	runMatrix(t, func(t *testing.T, db store.DB) {
		ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
		defer cancel()

		ch := storetest.Subscribe(t, ctx, db, kernel.PrefTopic)
		rows := filesdata.Binder(db)
		inTx := func(fn func(s app.Store) error) error {
			return db.InTx(ctx, func(_ context.Context, tx store.Tx) error {
				return fn(rows(tx))
			})
		}
		wantOne := func(what string, owner kernel.OwnerID, wantPaths ...string) {
			t.Helper()
			got := heardPrefHints(t, db, ch)
			want := kernel.PrefHint{Owner: owner, Topic: filesdata.HintTopic, Paths: wantPaths}
			if len(got) != 1 || !reflect.DeepEqual(got[0], want) {
				t.Fatalf("%s: heard %+v; want [%+v]", what, got, want)
			}
		}
		wantNone := func(what string) {
			t.Helper()
			if got := heardPrefHints(t, db, ch); len(got) != 0 {
				t.Fatalf("%s: expected no hints, heard %+v", what, got)
			}
		}

		mustPath := func(raw string) domain.Path {
			t.Helper()
			p, err := domain.ParsePath(raw)
			must(t, "parse path "+raw, err)
			return p
		}

		const owner kernel.OwnerID = "space-hint-u1"
		pA := mustPath("docs/a.txt")
		pB := mustPath("docs/b.txt")
		pMissing := mustPath("docs/missing.txt")

		// Object-only writes (insert, update, drop, target update) publish no space hint.
		oAtt := pending(t, owner, domain.UseAttachment, "", "scratch")
		must(t, "insert attachment object", inTx(func(s app.Store) error {
			return s.Apply(app.Changes{Objects: []app.ObjectWrite{{Obj: oAtt}}})
		}))
		wantNone("insert attachment object")

		must(t, "commit attachment object", oAtt.Commit(domain.Observed{Size: 7, Hash: domain.HashOf([]byte("scratch"))}, t0))
		must(t, "update attachment object", inTx(func(s app.Store) error {
			return s.Apply(app.Changes{Objects: []app.ObjectWrite{{Obj: oAtt, Expected: 1}}})
		}))
		wantNone("update attachment object")

		must(t, "drop attachment object", inTx(func(s app.Store) error {
			return s.Apply(app.Changes{DropObjects: []app.ObjectRef{{Owner: owner, ID: oAtt.ID(), Expected: 2}}})
		}))
		wantNone("drop attachment object")

		o1 := pending(t, owner, domain.UseEntry, pA.String(), "hello")
		must(t, "insert entry object", inTx(func(s app.Store) error {
			return s.Apply(app.Changes{Objects: []app.ObjectWrite{{Obj: o1}}})
		}))
		wantNone("insert entry object")

		must(t, "update object target", inTx(func(s app.Store) error {
			return s.UpdateObjectTarget(owner, o1.ID(), pA)
		}))
		wantNone("update object target")

		// Entry create publishes {owner, "space"}.
		fid := domain.NewFileID()
		v1 := domain.EntryView{
			Owner: owner, Path: pA, FileID: fid, ObjectID: o1.ID(), Version: 1,
			Token: domain.FormatEntryToken(o1.ID(), 1),
			Size:  5, Hash: domain.HashOf([]byte("hello")), MediaType: "text/plain",
			CreatedAt: t0, Modified: t0,
		}
		must(t, "entry create", inTx(func(s app.Store) error {
			return s.Apply(app.Changes{Entries: []app.EntryWrite{{Owner: owner, Path: pA, Entry: v1}}})
		}))
		wantOne("entry create", owner, "docs")

		// Duplicate entry create (CAS conflict) publishes no hint.
		if err := inTx(func(s app.Store) error {
			return s.Apply(app.Changes{Entries: []app.EntryWrite{{Owner: owner, Path: pA, Entry: v1}}})
		}); !errors.Is(err, domain.ErrVersionConflict) {
			t.Fatalf("duplicate create = %v; want ErrVersionConflict", err)
		}
		wantNone("entry create conflict")

		// expectNoEntry (Expected == "" && Delete) publishes no hint on success or conflict.
		must(t, "expectNoEntry absent", inTx(func(s app.Store) error {
			return s.Apply(app.Changes{Entries: []app.EntryWrite{{Owner: owner, Path: pMissing, Delete: true}}})
		}))
		wantNone("expectNoEntry absent")

		if err := inTx(func(s app.Store) error {
			return s.Apply(app.Changes{Entries: []app.EntryWrite{{Owner: owner, Path: pA, Delete: true}}})
		}); !errors.Is(err, domain.ErrVersionConflict) {
			t.Fatalf("expectNoEntry existing = %v; want ErrVersionConflict", err)
		}
		wantNone("expectNoEntry existing")

		// Entry overwrite publishes {owner, "space"}.
		o2 := pending(t, owner, domain.UseEntry, pA.String(), "world!")
		must(t, "insert o2", inTx(func(s app.Store) error {
			return s.Apply(app.Changes{Objects: []app.ObjectWrite{{Obj: o2}}})
		}))
		wantNone("insert o2")

		v2 := domain.EntryView{
			Owner: owner, Path: pA, FileID: fid, ObjectID: o2.ID(), Version: 2,
			Token: domain.FormatEntryToken(o2.ID(), 2),
			Size:  6, Hash: domain.HashOf([]byte("world!")), MediaType: "text/plain",
			CreatedAt: t0, Modified: t0.Add(time.Second),
		}
		must(t, "entry overwrite", inTx(func(s app.Store) error {
			return s.Apply(app.Changes{Entries: []app.EntryWrite{{Owner: owner, Path: pA, Entry: v2, Expected: v1.Token, ExpectedFileID: fid}}})
		}))
		wantOne("entry overwrite", owner, "docs")

		// Overwrite with stale token (CAS conflict) publishes no hint.
		if err := inTx(func(s app.Store) error {
			return s.Apply(app.Changes{Entries: []app.EntryWrite{{Owner: owner, Path: pA, Entry: v2, Expected: v1.Token}}})
		}); !errors.Is(err, domain.ErrVersionConflict) {
			t.Fatalf("stale overwrite = %v; want ErrVersionConflict", err)
		}
		wantNone("entry overwrite conflict")

		// MoveEntryRow conflict publishes no hint; valid move publishes {owner, "space"}.
		if err := inTx(func(s app.Store) error {
			return s.MoveEntryRow(owner, pA, pB, v1.Token, fid, 3, t0.Add(2*time.Second))
		}); !errors.Is(err, domain.ErrVersionConflict) {
			t.Fatalf("stale move = %v; want ErrVersionConflict", err)
		}
		wantNone("entry move conflict")

		must(t, "entry rename in same dir", inTx(func(s app.Store) error {
			return s.MoveEntryRow(owner, pA, pB, v2.Token, fid, 3, t0.Add(2*time.Second))
		}))
		wantOne("entry rename in same dir", owner, "docs")

		// Cross-directory move emits delete-entry scope for src and upsert scope for dst.
		pCross := mustPath("moved-dst/b.txt")
		tok3 := domain.FormatEntryToken(o2.ID(), 3)
		must(t, "entry cross-dir move", inTx(func(s app.Store) error {
			return s.MoveEntryRow(owner, pB, pCross, tok3, fid, 4, t0.Add(3*time.Second))
		}))
		wantOne("entry cross-dir move", owner, "docs/.", "moved-dst")

		// Entry delete conflict publishes no hint; valid delete publishes {owner, "space"}.
		if err := inTx(func(s app.Store) error {
			return s.Apply(app.Changes{Entries: []app.EntryWrite{{Owner: owner, Path: pCross, Expected: v2.Token, Delete: true}}})
		}); !errors.Is(err, domain.ErrVersionConflict) {
			t.Fatalf("stale delete = %v; want ErrVersionConflict", err)
		}
		wantNone("entry delete conflict")

		tok4 := domain.FormatEntryToken(o2.ID(), 4)
		must(t, "entry delete", inTx(func(s app.Store) error {
			return s.Apply(app.Changes{Entries: []app.EntryWrite{{Owner: owner, Path: pCross, Expected: tok4, ExpectedFileID: fid, Delete: true}}})
		}))
		wantOne("entry delete", owner, "moved-dst/.")

		// Rolled-back Tx publishes no hint even when writes succeeded inside the tx.
		rollbackErr := errors.New("abort tx")
		if err := inTx(func(s app.Store) error {
			if err := s.Apply(app.Changes{Entries: []app.EntryWrite{{Owner: owner, Path: pA, Entry: v1}}}); err != nil {
				return err
			}
			if err := s.PutFolder(owner, mustPath("rollback-dir")); err != nil {
				return err
			}
			return rollbackErr
		}); !errors.Is(err, rollbackErr) {
			t.Fatalf("rollback tx = %v; want %v", err, rollbackErr)
		}
		wantNone("rolled-back tx")

		// Folder create publishes {owner, "space"}; duplicate PutFolder publishes no hint.
		fSrc := mustPath("notes")
		fSub := mustPath("notes/sub")
		fDst := mustPath("archive")
		must(t, "folder create", inTx(func(s app.Store) error {
			return s.PutFolder(owner, fSub)
		}))
		wantOne("folder create", owner, "notes/sub")

		must(t, "duplicate folder create", inTx(func(s app.Store) error {
			return s.PutFolder(owner, fSub)
		}))
		wantNone("duplicate folder create")

		// MoveFolders on existing tree publishes {owner, "space"} (coalesced to one hint).
		must(t, "folder move", inTx(func(s app.Store) error {
			return s.MoveFolders(owner, fSrc, fDst)
		}))
		wantOne("folder move", owner, "archive/", "notes/")

		// MoveFolders on missing tree publishes no hint.
		must(t, "missing folder move", inTx(func(s app.Store) error {
			return s.MoveFolders(owner, fSrc, mustPath("other"))
		}))
		wantNone("missing folder move")

		// DropFolders on non-empty path publishes {owner, "space"}; on missing path publishes no hint.
		must(t, "folder non-empty drop", inTx(func(s app.Store) error {
			return s.DropFolders(owner, fDst)
		}))
		wantOne("folder non-empty drop", owner, "archive/")

		must(t, "folder missing drop", inTx(func(s app.Store) error {
			return s.DropFolders(owner, fDst)
		}))
		wantNone("folder missing drop")

		// Root entry create & delete publish ["."]; multi-dir Apply batches into
		// one hint, and >32 distinct scopes collapse to unscoped (Paths == nil).
		pRoot := mustPath("top.txt")
		oRoot := pending(t, owner, domain.UseEntry, pRoot.String(), "root")
		must(t, "insert oRoot", inTx(func(s app.Store) error {
			return s.Apply(app.Changes{Objects: []app.ObjectWrite{{Obj: oRoot}}})
		}))
		wantNone("insert oRoot")

		rootFID := domain.NewFileID()
		rootEntry := domain.EntryView{
			Owner: owner, Path: pRoot, FileID: rootFID, ObjectID: oRoot.ID(), Version: 1,
			Token: domain.FormatEntryToken(oRoot.ID(), 1),
			Size:  4, Hash: domain.HashOf([]byte("root")), MediaType: "text/plain",
			CreatedAt: t0, Modified: t0,
		}
		must(t, "root entry create", inTx(func(s app.Store) error {
			return s.Apply(app.Changes{Entries: []app.EntryWrite{{Owner: owner, Path: pRoot, Entry: rootEntry}}})
		}))
		wantOne("root entry create", owner, ".")

		must(t, "root entry delete", inTx(func(s app.Store) error {
			return s.Apply(app.Changes{Entries: []app.EntryWrite{{Owner: owner, Path: pRoot, Expected: rootEntry.Token, ExpectedFileID: rootFID, Delete: true}}})
		}))
		wantOne("root entry delete", owner, ".")

		// Multi-directory Apply batches into one sorted hint with exact scopes.
		oBatch1 := pending(t, owner, domain.UseEntry, "alpha/one.txt", "1")
		oBatch2 := pending(t, owner, domain.UseEntry, "beta/two.txt", "2")
		must(t, "insert batch objects", inTx(func(s app.Store) error {
			return s.Apply(app.Changes{Objects: []app.ObjectWrite{{Obj: oBatch1}, {Obj: oBatch2}}})
		}))
		wantNone("insert batch objects")

		must(t, "batch apply two dirs", inTx(func(s app.Store) error {
			return s.Apply(app.Changes{Entries: []app.EntryWrite{
				{Owner: owner, Path: mustPath("beta/two.txt"), Entry: domain.EntryView{
					Owner: owner, Path: mustPath("beta/two.txt"), FileID: domain.NewFileID(), ObjectID: oBatch2.ID(), Version: 1,
					Token: domain.FormatEntryToken(oBatch2.ID(), 1), Size: 1, Hash: domain.HashOf([]byte("2")), MediaType: "text/plain", CreatedAt: t0, Modified: t0,
				}},
				{Owner: owner, Path: mustPath("alpha/one.txt"), Entry: domain.EntryView{
					Owner: owner, Path: mustPath("alpha/one.txt"), FileID: domain.NewFileID(), ObjectID: oBatch1.ID(), Version: 1,
					Token: domain.FormatEntryToken(oBatch1.ID(), 1), Size: 1, Hash: domain.HashOf([]byte("1")), MediaType: "text/plain", CreatedAt: t0, Modified: t0,
				}},
			}})
		}))
		wantOne("batch apply two dirs", owner, "alpha", "beta")

		// Writing >32 distinct directories in one Apply collapses Paths to nil.
		var manyObjs []app.ObjectWrite
		var manyEntries []app.EntryWrite
		for i := range 33 {
			p := mustPath(fmt.Sprintf("many-%02d/f.txt", i))
			o := pending(t, owner, domain.UseEntry, p.String(), "x")
			manyObjs = append(manyObjs, app.ObjectWrite{Obj: o})
			manyEntries = append(manyEntries, app.EntryWrite{
				Owner: owner, Path: p, Entry: domain.EntryView{
					Owner: owner, Path: p, FileID: domain.NewFileID(), ObjectID: o.ID(), Version: 1,
					Token: domain.FormatEntryToken(o.ID(), 1), Size: 1, Hash: domain.HashOf([]byte("x")), MediaType: "text/plain", CreatedAt: t0, Modified: t0,
				},
			})
		}
		must(t, "insert 33 objects", inTx(func(s app.Store) error {
			return s.Apply(app.Changes{Objects: manyObjs})
		}))
		wantNone("insert 33 objects")
		must(t, "apply 33 dirs collapses paths", inTx(func(s app.Store) error {
			return s.Apply(app.Changes{Entries: manyEntries})
		}))
		wantOne("apply 33 dirs collapses paths", owner)

		// MoveSubtree moves entries across nested subfolders and publishes one combined subtree hint.
		oSub1 := pending(t, owner, domain.UseEntry, "tree-src/sub1/a.txt", "a")
		oSub2 := pending(t, owner, domain.UseEntry, "tree-src/sub2/b.txt", "b")
		must(t, "insert subtree objects", inTx(func(s app.Store) error {
			return s.Apply(app.Changes{Objects: []app.ObjectWrite{{Obj: oSub1}, {Obj: oSub2}}})
		}))
		wantNone("insert subtree objects")
		fidSub1, fidSub2 := domain.NewFileID(), domain.NewFileID()
		tokSub1, tokSub2 := domain.FormatEntryToken(oSub1.ID(), 1), domain.FormatEntryToken(oSub2.ID(), 1)
		must(t, "seed subtree entries", inTx(func(s app.Store) error {
			return s.Apply(app.Changes{Entries: []app.EntryWrite{
				{Owner: owner, Path: mustPath("tree-src/sub1/a.txt"), Entry: domain.EntryView{
					Owner: owner, Path: mustPath("tree-src/sub1/a.txt"), FileID: fidSub1, ObjectID: oSub1.ID(), Version: 1,
					Token: tokSub1, Size: 1, Hash: domain.HashOf([]byte("a")), MediaType: "text/plain", CreatedAt: t0, Modified: t0,
				}},
				{Owner: owner, Path: mustPath("tree-src/sub2/b.txt"), Entry: domain.EntryView{
					Owner: owner, Path: mustPath("tree-src/sub2/b.txt"), FileID: fidSub2, ObjectID: oSub2.ID(), Version: 1,
					Token: tokSub2, Size: 1, Hash: domain.HashOf([]byte("b")), MediaType: "text/plain", CreatedAt: t0, Modified: t0,
				}},
			}})
		}))
		wantOne("seed subtree entries", owner, "tree-src/sub1", "tree-src/sub2")

		must(t, "MoveSubtree", inTx(func(s app.Store) error {
			return s.MoveSubtree(owner, mustPath("tree-src"), mustPath("tree-dst"), []app.EntryMove{
				{Src: mustPath("tree-src/sub1/a.txt"), Dst: mustPath("tree-dst/sub1/a.txt"), Expected: tokSub1, ExpectedFileID: fidSub1, NewVersion: 2},
				{Src: mustPath("tree-src/sub2/b.txt"), Dst: mustPath("tree-dst/sub2/b.txt"), Expected: tokSub2, ExpectedFileID: fidSub2, NewVersion: 2},
			}, t0.Add(4*time.Second))
		}))
		wantOne("MoveSubtree", owner, "tree-dst/", "tree-src/")

		// Single very long directory path whose JSON exceeds store.MaxHintBytes falls
		// back to an unscoped hint instead of failing the transaction with ErrHintTooLarge.
		longPath := mustPath(strings.Repeat("a", 110) + "/" + strings.Repeat("b", 110) + "/f.txt")
		oLong := pending(t, owner, domain.UseEntry, longPath.String(), "long")
		must(t, "insert long path object", inTx(func(s app.Store) error {
			return s.Apply(app.Changes{Objects: []app.ObjectWrite{{Obj: oLong}}})
		}))
		wantNone("insert long path object")
		must(t, "apply long path falls back to unscoped", inTx(func(s app.Store) error {
			return s.Apply(app.Changes{Entries: []app.EntryWrite{{Owner: owner, Path: longPath, Entry: domain.EntryView{
				Owner: owner, Path: longPath, FileID: domain.NewFileID(), ObjectID: oLong.ID(), Version: 1,
				Token: domain.FormatEntryToken(oLong.ID(), 1), Size: 4, Hash: domain.HashOf([]byte("long")), MediaType: "text/plain", CreatedAt: t0, Modified: t0,
			}}}})
		}))
		wantOne("apply long path falls back to unscoped", owner)

		// Read-only snapshot bound via Binder publishes no hint.
		must(t, "read snapshot", db.Read(ctx, func(_ context.Context, sn store.Snapshot) error {
			_, err := rows(sn).Folders(owner, domain.Path{})
			return err
		}))
		wantNone("read snapshot")

		// Binder(nil) falls back to Bind without panicking or publishing hints.
		nilRows := filesdata.Binder(nil)
		must(t, "Binder(nil) PutFolder", db.InTx(ctx, func(_ context.Context, tx store.Tx) error {
			return nilRows(tx).PutFolder(owner, mustPath("no-hints"))
		}))
		wantNone("Binder(nil) PutFolder")
	})
}
