package data_test

import (
	"context"
	"io/fs"
	"strings"
	"testing"
	"testing/fstest"
	"time"
	"unicode/utf8"

	"github.com/mochyai/mochy/internal/files/app"
	filesdata "github.com/mochyai/mochy/internal/files/data"
	"github.com/mochyai/mochy/internal/files/domain"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/query"
	"github.com/mochyai/mochy/internal/store/storetest/matrix"
)

func pre0005Migrations(t *testing.T) store.Migrations {
	t.Helper()
	full := filesdata.Migrations()
	filter := func(src fs.FS) fs.FS {
		out := fstest.MapFS{}
		entries, err := fs.ReadDir(src, ".")
		if err != nil {
			t.Fatal(err)
		}
		for _, e := range entries {
			if strings.HasPrefix(e.Name(), "0005_") {
				continue
			}
			b, err := fs.ReadFile(src, e.Name())
			if err != nil {
				t.Fatal(err)
			}
			out[e.Name()] = &fstest.MapFile{Data: b}
		}
		return out
	}
	return store.Migrations{
		Component: full.Component,
		PG:        filter(full.PG),
		SQLite:    filter(full.SQLite),
	}
}

func runUpgrade0005(t *testing.T, fn func(t *testing.T, open func(migs []store.Migrations) store.DB)) {
	t.Helper()
	t.Run("sqlite", func(t *testing.T) {
		dsn := "sqlite:" + t.TempDir()
		opener := matrix.OpenWith(store.EngineSQLite, nil)
		fn(t, func(migs []store.Migrations) store.DB {
			db, err := opener(t.Context(), dsn, migs)
			if err != nil {
				t.Fatalf("sqlite open: %v", err)
			}
			return db
		})
	})
	t.Run("pg", func(t *testing.T) {
		dsn := matrix.PGDatabase(t)
		opener := matrix.OpenWith(store.EnginePG, nil)
		fn(t, func(migs []store.Migrations) store.DB {
			db, err := opener(t.Context(), dsn, migs)
			if err != nil {
				t.Fatalf("pg open: %v", err)
			}
			return db
		})
	})
}

// TestMigration0005BackfillRollbackAndSharedReleaseGuard verifies populated
// upgrade behavior on both SQLite and PostgreSQL:
//  1. Pre-existing entries receive deterministic, NUL-free, unique file_ids.
//  2. Moving /a -> /b then inserting /a without file_id (simulating a rolled-back
//     older binary) mints a fresh random file_id via trigger with zero collision.
//  3. The shared-release guard trigger preserves BOTH state and version while
//     returning 1 affected row when a rolled-back server attempts to release an
//     object still backed by active references or sibling entries, while allowing
//     unshared objects to release normally.
func TestMigration0005BackfillRollbackAndSharedReleaseGuard(t *testing.T) {
	t.Parallel()
	pre := pre0005Migrations(t)
	full := filesdata.Migrations()

	runUpgrade0005(t, func(t *testing.T, open func([]store.Migrations) store.DB) {
		ctx := t.Context()
		now := time.Now().UTC().Truncate(time.Second)
		nowMs := now.UnixMilli()

		// Stage 1: Populate pre-0005 schema (0001..0004).
		dbOld := open([]store.Migrations{pre})
		must(t, "seed pre-0005 rows", dbOld.InTx(ctx, func(_ context.Context, tx store.Tx) error {
			q := query.Of(tx)
			for _, obj := range []struct {
				id, owner, key string
			}{
				{"obj_a", "o1", "u/o1/o/obj_a"},
				{"obj_shared", "o1", "u/o1/o/obj_shared"},
				{"obj_unshared", "o1", "u/o1/o/obj_unshared"},
			} {
				if _, err := q.Exec(`INSERT INTO files_objects
					(owner, id, use, size, hash, media_type, name, target, state, expires_at, version, blob_key)
					VALUES (?, ?, 'entry', 12, 'deadbeef', 'text/plain', 'f.txt', '', 'bound', ?, 3, ?)`,
					obj.owner, obj.id, time.Time{}, obj.key); err != nil {
					return err
				}
			}
			for _, ent := range []struct {
				owner, path, objID string
			}{
				{"o1", "a.txt", "obj_a"},
				{"o1", "sib1.txt", "obj_shared"},
				{"o1", "sib2.txt", "obj_shared"},
				{"o1", "solo.txt", "obj_unshared"},
			} {
				if _, err := q.Exec(`INSERT INTO files_entries
					(owner, path, object_id, size, hash, md5, media_type, modified_at)
					VALUES (?, ?, ?, 12, 'deadbeef', '', 'text/plain', ?)`,
					ent.owner, ent.path, ent.objID, nowMs); err != nil {
					return err
				}
			}
			return nil
		}))
		must(t, "close pre-0005 db", dbOld.Close())

		// Stage 2: Upgrade by opening with full 0001..0005 migrations.
		db := open([]store.Migrations{full})
		t.Cleanup(func() { _ = db.Close() }) // test cleanup

		var fileIDA string
		must(t, "inspect backfilled file_ids", db.Read(ctx, func(_ context.Context, sn store.Snapshot) error {
			rows, err := query.Of(sn).Query(`SELECT path, file_id FROM files_entries WHERE owner = 'o1' ORDER BY path`)
			if err != nil {
				return err
			}
			defer rows.Close()
			seen := map[string]bool{}
			for rows.Next() {
				var p, fid string
				if err := rows.Scan(&p, &fid); err != nil {
					return err
				}
				if fid == "" || !strings.HasPrefix(fid, "f_leg_") {
					t.Errorf("path %q backfilled file_id = %q, want f_leg_ prefix", p, fid)
				}
				if strings.ContainsRune(fid, 0) || !utf8.ValidString(fid) {
					t.Errorf("path %q file_id contains NUL or invalid UTF-8: %q", p, fid)
				}
				if seen[fid] {
					t.Errorf("duplicate backfilled file_id %q", fid)
				}
				seen[fid] = true
				if p == "a.txt" {
					fileIDA = fid
				}
			}
			return rows.Err()
		}))

		// Stage 3: Move a.txt -> b.txt, then simulate rolled-back binary
		// inserting a new a.txt without specifying file_id.
		pA, err := domain.ParsePath("a.txt")
		must(t, "parse a.txt", err)
		pB, err := domain.ParsePath("b.txt")
		must(t, "parse b.txt", err)
		must(t, "move a.txt to b.txt", db.InTx(ctx, func(ctx context.Context, tx store.Tx) error {
			s := bind.Bind(ctx, tx)
			return s.MoveEntryRow("o1", pA, pB, "", "", 2, now)
		}))
		var recreatedFID string
		must(t, "rollback insert a.txt without file_id", db.InTx(ctx, func(_ context.Context, tx store.Tx) error {
			q := query.Of(tx)
			if _, err := q.Exec(`INSERT INTO files_entries
				(owner, path, object_id, size, hash, md5, media_type, modified_at)
				VALUES ('o1', 'a.txt', 'obj_a', 12, 'deadbeef', '', 'text/plain', ?)`, nowMs); err != nil {
				return err
			}
			return q.QueryRow(`SELECT file_id FROM files_entries WHERE owner = 'o1' AND path = 'a.txt'`).Scan(&recreatedFID)
		}))
		if recreatedFID == "" || !strings.HasPrefix(recreatedFID, "f_rb_") || recreatedFID == fileIDA {
			t.Fatalf("rollback trigger file_id = %q (original %q), want distinct f_rb_*", recreatedFID, fileIDA)
		}

		// Stage 4: Verify files_objects_guard_shared_release trigger:
		// 4a. Multi-sibling object (sib1.txt + sib2.txt -> obj_shared):
		//     rolled-back binary releases obj_shared while sib2.txt still exists.
		var state string
		var version int64
		var affected int64
		must(t, "rollback release on multi-sibling object", db.InTx(ctx, func(_ context.Context, tx store.Tx) error {
			q := query.Of(tx)
			res, err := q.Exec(`UPDATE files_objects SET state = 'released', version = version + 1
				WHERE owner = 'o1' AND id = 'obj_shared' AND state = 'bound' AND version = 3`)
			if err != nil {
				return err
			}
			affected, err = res.RowsAffected()
			if err != nil {
				return err
			}
			return q.QueryRow(`SELECT state, version FROM files_objects WHERE owner = 'o1' AND id = 'obj_shared'`).Scan(&state, &version)
		}))
		if affected != 1 {
			t.Fatalf("multi-sibling release RowsAffected = %d, want 1", affected)
		}
		if state != "bound" || version != 3 {
			t.Fatalf("multi-sibling object after guarded release = (%q, v%d), want (bound, v3)", state, version)
		}

		// 4b. Single-entry object with an active conversation reference:
		//     trigger must also preserve state AND version!
		must(t, "add active reference to obj_unshared", db.InTx(ctx, func(ctx context.Context, tx store.Tx) error {
			s := bind.Bind(ctx, tx)
			return s.InsertReferences([]domain.FileReference{{
				Owner:     "o1",
				RefKind:   domain.RefKindConvNode,
				RefID:     "b1:n1:0",
				ObjectID:  "obj_unshared",
				BranchID:  "b1",
				NodeID:    "n1",
				CreatedAt: now,
			}})
		}))
		must(t, "rollback release on referenced object", db.InTx(ctx, func(_ context.Context, tx store.Tx) error {
			q := query.Of(tx)
			res, err := q.Exec(`UPDATE files_objects SET state = 'released', version = version + 1
				WHERE owner = 'o1' AND id = 'obj_unshared' AND state = 'bound' AND version = 3`)
			if err != nil {
				return err
			}
			affected, err = res.RowsAffected()
			if err != nil {
				return err
			}
			return q.QueryRow(`SELECT state, version FROM files_objects WHERE owner = 'o1' AND id = 'obj_unshared'`).Scan(&state, &version)
		}))
		if affected != 1 {
			t.Fatalf("referenced release RowsAffected = %d, want 1", affected)
		}
		if state != "bound" || version != 3 {
			t.Fatalf("referenced object after guarded release = (%q, v%d), want (bound, v3)", state, version)
		}

		// 4c. Once active reference is removed and only 1 entry exists, release succeeds!
		must(t, "remove active ref and release unshared object", db.InTx(ctx, func(ctx context.Context, tx store.Tx) error {
			s := bind.Bind(ctx, tx)
			if _, err := s.DeleteNodeRefs("o1", "b1", "n1"); err != nil {
				return err
			}
			q := query.Of(tx)
			res, err := q.Exec(`UPDATE files_objects SET state = 'released', version = version + 1
				WHERE owner = 'o1' AND id = 'obj_unshared' AND state = 'bound' AND version = 3`)
			if err != nil {
				return err
			}
			affected, err = res.RowsAffected()
			if err != nil {
				return err
			}
			return q.QueryRow(`SELECT state, version FROM files_objects WHERE owner = 'o1' AND id = 'obj_unshared'`).Scan(&state, &version)
		}))
		if affected != 1 || state != "released" || version != 4 {
			t.Fatalf("unshared release = (rows=%d, state=%q, v%d), want (1, released, 4)", affected, state, version)
		}
	})
}

func TestSaveBackfillStateMonotonicAndPreservesCompletedAt(t *testing.T) {
	t.Parallel()
	matrix.Run(t, []store.Migrations{filesdata.Migrations()}, func(t *testing.T, db store.DB) {
		ctx := context.Background()
		completed := time.Unix(2000, 0).UTC()

		// Advance cursor from a -> b -> completed at c, then attempt regressions.
		must(t, "save cursor b", db.InTx(ctx, func(ctx context.Context, tx store.Tx) error {
			return bind.Bind(ctx, tx).SaveBackfillState(domain.BackfillNameConvRefs, "b", nil)
		}))
		must(t, "regress cursor a", db.InTx(ctx, func(ctx context.Context, tx store.Tx) error {
			return bind.Bind(ctx, tx).SaveBackfillState(domain.BackfillNameConvRefs, "a", nil)
		}))
		var cursor string
		var done bool
		must(t, "read after regression", db.InTx(ctx, func(ctx context.Context, tx store.Tx) error {
			var err error
			cursor, done, err = bind.Bind(ctx, tx).BackfillState(domain.BackfillNameConvRefs)
			return err
		}))
		if cursor != "b" || done {
			t.Fatalf("after regression = (%q, %v), want (b, false)", cursor, done)
		}

		must(t, "mark completed at c", db.InTx(ctx, func(ctx context.Context, tx store.Tx) error {
			return bind.Bind(ctx, tx).SaveBackfillState(domain.BackfillNameConvRefs, "c", &completed)
		}))
		must(t, "late nil-completed write must not clear completed_at", db.InTx(ctx, func(ctx context.Context, tx store.Tx) error {
			return bind.Bind(ctx, tx).SaveBackfillState(domain.BackfillNameConvRefs, "d", nil)
		}))
		must(t, "read after late write", db.InTx(ctx, func(ctx context.Context, tx store.Tx) error {
			var err error
			cursor, done, err = bind.Bind(ctx, tx).BackfillState(domain.BackfillNameConvRefs)
			return err
		}))
		if cursor != "c" || !done {
			t.Fatalf("after completed overwrite attempt = (%q, %v), want (c, true)", cursor, done)
		}
	})
}

var _ = app.KindReclaim
