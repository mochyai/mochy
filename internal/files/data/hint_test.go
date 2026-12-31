package data_test

import (
	"context"
	"errors"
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
		wantOne := func(what string, owner kernel.OwnerID) {
			t.Helper()
			got := heardPrefHints(t, db, ch)
			want := kernel.PrefHint{Owner: owner, Topic: filesdata.HintTopic}
			if len(got) != 1 || got[0] != want {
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
		wantOne("entry create", owner)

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
		wantOne("entry overwrite", owner)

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

		must(t, "entry move", inTx(func(s app.Store) error {
			return s.MoveEntryRow(owner, pA, pB, v2.Token, fid, 3, t0.Add(2*time.Second))
		}))
		wantOne("entry move", owner)

		// Entry delete conflict publishes no hint; valid delete publishes {owner, "space"}.
		if err := inTx(func(s app.Store) error {
			return s.Apply(app.Changes{Entries: []app.EntryWrite{{Owner: owner, Path: pB, Expected: v2.Token, Delete: true}}})
		}); !errors.Is(err, domain.ErrVersionConflict) {
			t.Fatalf("stale delete = %v; want ErrVersionConflict", err)
		}
		wantNone("entry delete conflict")

		tok3 := domain.FormatEntryToken(o2.ID(), 3)
		must(t, "entry delete", inTx(func(s app.Store) error {
			return s.Apply(app.Changes{Entries: []app.EntryWrite{{Owner: owner, Path: pB, Expected: tok3, ExpectedFileID: fid, Delete: true}}})
		}))
		wantOne("entry delete", owner)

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
		wantOne("folder create", owner)

		must(t, "duplicate folder create", inTx(func(s app.Store) error {
			return s.PutFolder(owner, fSub)
		}))
		wantNone("duplicate folder create")

		// MoveFolders on existing tree publishes {owner, "space"} (coalesced to one hint).
		must(t, "folder move", inTx(func(s app.Store) error {
			return s.MoveFolders(owner, fSrc, fDst)
		}))
		wantOne("folder move", owner)

		// MoveFolders on missing tree publishes no hint.
		must(t, "missing folder move", inTx(func(s app.Store) error {
			return s.MoveFolders(owner, fSrc, mustPath("other"))
		}))
		wantNone("missing folder move")

		// DropFolders on non-empty path publishes {owner, "space"}; on missing path publishes no hint.
		must(t, "folder non-empty drop", inTx(func(s app.Store) error {
			return s.DropFolders(owner, fDst)
		}))
		wantOne("folder non-empty drop", owner)

		must(t, "folder missing drop", inTx(func(s app.Store) error {
			return s.DropFolders(owner, fDst)
		}))
		wantNone("folder missing drop")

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
