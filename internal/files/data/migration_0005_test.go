package data_test

import (
	"context"
	"database/sql"
	"io/fs"
	"maps"
	"slices"
	"strconv"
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

func migrationsUpTo(t *testing.T, full store.Migrations, maxVersion int) store.Migrations {
	t.Helper()
	filter := func(src fs.FS) fs.FS {
		out := fstest.MapFS{}
		entries, err := fs.ReadDir(src, ".")
		if err != nil {
			t.Fatal(err)
		}
		for _, e := range entries {
			if e.IsDir() || !strings.HasSuffix(e.Name(), ".sql") {
				continue
			}
			num, _, _ := strings.Cut(e.Name(), "_")
			ver, err := strconv.Atoi(num)
			if err != nil {
				t.Fatalf("parse migration version %q: %v", e.Name(), err)
			}
			if ver > maxVersion {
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
	full := filesdata.Migrations()
	pre := migrationsUpTo(t, full, 4)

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

		// Stage 2: Upgrade by opening with full migrations.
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

type fullObjectRow struct {
	owner     string
	id        string
	use       string
	size      int64
	hash      string
	md5       string
	mediaType string
	name      string
	target    string
	state     string
	expiresAt time.Time
	idemKey   sql.NullString
	blobKey   sql.NullString
	version   int64
}

func scanFullObjectRow(t *testing.T, q query.Q, owner, id string) fullObjectRow {
	t.Helper()
	var r fullObjectRow
	err := q.QueryRow(`SELECT owner, id, use, size, hash, md5, media_type, name, target, state, expires_at, idem_key, blob_key, version
		FROM files_objects WHERE owner = ? AND id = ?`, owner, id).Scan(
		&r.owner, &r.id, &r.use, &r.size, &r.hash, &r.md5, &r.mediaType,
		&r.name, &r.target, &r.state, &r.expiresAt, &r.idemKey, &r.blobKey, &r.version,
	)
	must(t, "scan full object row "+id, err)
	return r
}

// TestMigration0006SharedReleaseGuardFullRowAndRollback verifies on both SQLite
// and PostgreSQL that upgrading 0001..0005 -> 0001..0006:
//  1. Preserves every column of files_objects (including idem_key and PK
//     columns) while keeping RowsAffected() == 1 on guarded shared/referenced
//     releases.
//  2. Covers every column of files_objects reported by SQLite PRAGMA table_info.
//  3. Never recurses under SQLite PRAGMA recursive_triggers = ON.
//  4. Still allows unshared unreferenced objects to release normally.
//  5. Remains rollback-safe when reopened with the 0001..0005 migration catalog.
func TestMigration0006SharedReleaseGuardFullRowAndRollback(t *testing.T) {
	t.Parallel()
	full := filesdata.Migrations()
	v5 := migrationsUpTo(t, full, 5)
	v6 := migrationsUpTo(t, full, 6)

	runUpgrade0005(t, func(t *testing.T, open func([]store.Migrations) store.DB) {
		ctx := t.Context()
		now := time.Now().UTC().Truncate(time.Second)
		nowMs := now.UnixMilli()
		expOrig := time.Date(2027, 1, 2, 3, 4, 5, 0, time.UTC)
		expMut := time.Date(2028, 6, 7, 8, 9, 10, 0, time.UTC)

		// Stage 1: Populate 0001..0005 schema.
		db5 := open([]store.Migrations{v5})
		seedRow := func(q query.Q, r fullObjectRow) error {
			_, err := q.Exec(`INSERT INTO files_objects
				(owner, id, use, size, hash, md5, media_type, name, target, state, expires_at, idem_key, blob_key, version)
				VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
				r.owner, r.id, r.use, r.size, r.hash, r.md5, r.mediaType, r.name,
				r.target, r.state, r.expiresAt, r.idemKey.String, r.blobKey.String, r.version)
			return err
		}
		wantShared := fullObjectRow{
			owner: "o1", id: "obj_shared", use: "entry", size: 42,
			hash: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
			md5:  "0123456789abcdef0123456789abcdef", mediaType: "text/plain",
			name: "shared.txt", target: "dir/shared.txt", state: "bound",
			expiresAt: expOrig, idemKey: sql.NullString{String: "idem_shared", Valid: true},
			blobKey: sql.NullString{String: "u/o1/o/obj_shared", Valid: true}, version: 3,
		}
		wantRef := fullObjectRow{
			owner: "o1", id: "obj_ref", use: "attachment", size: 99,
			hash: "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb",
			md5:  "fedcba9876543210fedcba9876543210", mediaType: "application/pdf",
			name: "ref.pdf", target: "", state: "committed",
			expiresAt: expOrig, idemKey: sql.NullString{String: "idem_ref", Valid: true},
			blobKey: sql.NullString{String: "u/o1/o/obj_ref", Valid: true}, version: 5,
		}
		wantUnshared := fullObjectRow{
			owner: "o1", id: "obj_unshared", use: "entry", size: 12,
			hash: "cccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccc",
			md5:  "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", mediaType: "text/plain",
			name: "solo.txt", target: "solo.txt", state: "bound",
			expiresAt: expOrig, idemKey: sql.NullString{String: "idem_solo", Valid: true},
			blobKey: sql.NullString{String: "u/o1/o/obj_unshared", Valid: true}, version: 2,
		}
		must(t, "seed 0005 rows", db5.InTx(ctx, func(ctx context.Context, tx store.Tx) error {
			q := query.Of(tx)
			for _, r := range []fullObjectRow{wantShared, wantRef, wantUnshared} {
				if err := seedRow(q, r); err != nil {
					return err
				}
			}
			for _, ent := range []struct{ path, fid, obj string }{
				{"sib1.txt", "f_sib1", wantShared.id},
				{"sib2.txt", "f_sib2", wantShared.id},
				{"solo.txt", "f_solo", wantUnshared.id},
			} {
				if _, err := q.Exec(`INSERT INTO files_entries
					(owner, path, file_id, object_id, version, size, hash, md5, media_type, created_at, modified_at)
					VALUES ('o1', ?, ?, ?, 1, 12, 'deadbeef', '', 'text/plain', ?, ?)`,
					ent.path, ent.fid, ent.obj, nowMs, nowMs); err != nil {
					return err
				}
			}
			return bind.Bind(ctx, tx).InsertReferences([]domain.FileReference{{
				Owner:     "o1",
				RefKind:   domain.RefKindConvNode,
				RefID:     "b1:n1:0",
				ObjectID:  domain.ObjectID(wantRef.id),
				BranchID:  "b1",
				NodeID:    "n1",
				CreatedAt: now,
			}})
		}))
		must(t, "close 0005 db", db5.Close())

		// Stage 2: Upgrade to 0001..0006.
		db6 := open([]store.Migrations{v6})
		closed := false
		t.Cleanup(func() {
			if !closed {
				if err := db6.Close(); err != nil {
					t.Errorf("close db6: %v", err)
				}
			}
		})

		// Stage 3a (SQLite): Assert exact set equality with PRAGMA table_info(files_objects)
		// so adding a column to files_objects without updating the SQLite trigger fails fast.
		if db6.Engine() == store.EngineSQLite {
			must(t, "check files_objects columns", db6.Read(ctx, func(_ context.Context, sn store.Snapshot) error {
				rows, err := query.Of(sn).Query(`PRAGMA table_info(files_objects)`)
				if err != nil {
					return err
				}
				defer rows.Close()
				gotCols := map[string]bool{}
				for rows.Next() {
					var cid, notNull, pk int64
					var name, typ string
					var dflt any
					if err := rows.Scan(&cid, &name, &typ, &notNull, &dflt, &pk); err != nil {
						return err
					}
					gotCols[strings.ToLower(name)] = true
				}
				if err := rows.Err(); err != nil {
					return err
				}
				wantCols := map[string]bool{
					"owner": true, "id": true, "use": true, "size": true, "hash": true,
					"md5": true, "media_type": true, "name": true, "target": true,
					"state": true, "expires_at": true, "idem_key": true, "blob_key": true, "version": true,
				}
				if !maps.Equal(gotCols, wantCols) {
					t.Fatalf("files_objects columns = %v, want %v (update sqlite 0006 trigger if columns changed)",
						slices.Sorted(maps.Keys(gotCols)), slices.Sorted(maps.Keys(wantCols)))
				}
				return nil
			}))
		}

		// Stage 3b: Mutate ALL non-PK columns alongside state='released' on both
		// multi-entry (obj_shared) and active-ref (obj_ref) objects.
		for _, want := range []fullObjectRow{wantShared, wantRef} {
			var affected int64
			var got fullObjectRow
			must(t, "guarded multi-column release "+want.id, db6.InTx(ctx, func(_ context.Context, tx store.Tx) error {
				q := query.Of(tx)
				res, err := q.Exec(`UPDATE files_objects
					SET use = 'attachment', size = 9999, hash = 'dddd', md5 = 'eeee',
					    media_type = 'application/octet-stream', name = 'mutated.bin',
					    target = 'mutated/path', state = 'released', expires_at = ?,
					    idem_key = 'idem_mutated', blob_key = 'u/o1/o/mutated',
					    version = version + 1
					WHERE owner = ? AND id = ? AND version = ?`,
					expMut, want.owner, want.id, want.version)
				if err != nil {
					return err
				}
				affected, err = res.RowsAffected()
				if err != nil {
					return err
				}
				got = scanFullObjectRow(t, q, want.owner, want.id)
				return nil
			}))
			if affected != 1 {
				t.Fatalf("%s guarded release RowsAffected = %d, want 1", want.id, affected)
			}
			if got != want {
				t.Fatalf("%s partially modified:\n got: %+v\nwant: %+v", want.id, got, want)
			}
		}

		// Stage 3c: Mutate PK columns (owner, id) to non-colliding values alongside state='released'.
		var pkAffected int64
		var gotAfterPK fullObjectRow
		var movedCount int64
		must(t, "guarded PK-mutating release", db6.InTx(ctx, func(_ context.Context, tx store.Tx) error {
			q := query.Of(tx)
			res, err := q.Exec(`UPDATE files_objects
				SET owner = 'o_moved', id = 'obj_moved', size = 777, state = 'released', version = version + 1
				WHERE owner = ? AND id = ? AND version = ?`,
				wantShared.owner, wantShared.id, wantShared.version)
			if err != nil {
				return err
			}
			pkAffected, err = res.RowsAffected()
			if err != nil {
				return err
			}
			gotAfterPK = scanFullObjectRow(t, q, wantShared.owner, wantShared.id)
			return q.QueryRow(`SELECT COUNT(*) FROM files_objects WHERE owner = 'o_moved' AND id = 'obj_moved'`).Scan(&movedCount)
		}))
		if pkAffected != 1 || movedCount != 0 || gotAfterPK != wantShared {
			t.Fatalf("PK-mutating guarded release = (affected=%d moved=%d row=%+v), want (1, 0, %+v)",
				pkAffected, movedCount, gotAfterPK, wantShared)
		}

		// Stage 3d (SQLite): Verify PRAGMA recursive_triggers = ON on the same connection.
		if db6.Engine() == store.EngineSQLite {
			var recAffected int64
			var gotRec fullObjectRow
			must(t, "recursive_triggers=ON guarded release", db6.InTx(ctx, func(_ context.Context, tx store.Tx) error {
				q := query.Of(tx)
				if _, err := q.Exec(`PRAGMA recursive_triggers = ON`); err != nil {
					return err
				}
				var enabled int64
				if err := q.QueryRow(`PRAGMA recursive_triggers`).Scan(&enabled); err != nil {
					return err
				}
				if enabled != 1 {
					t.Fatalf("PRAGMA recursive_triggers = %d, want 1", enabled)
				}
				res, err := q.Exec(`UPDATE files_objects
					SET size = 8888, target = 'rec/path', state = 'released', version = version + 1
					WHERE owner = ? AND id = ? AND version = ?`,
					wantShared.owner, wantShared.id, wantShared.version)
				if err != nil {
					return err
				}
				recAffected, err = res.RowsAffected()
				if err != nil {
					return err
				}
				gotRec = scanFullObjectRow(t, q, wantShared.owner, wantShared.id)
				_, err = q.Exec(`PRAGMA recursive_triggers = OFF`)
				return err
			}))
			if recAffected != 1 || gotRec != wantShared {
				t.Fatalf("recursive_triggers=ON = (affected=%d row=%+v), want (1, %+v)", recAffected, gotRec, wantShared)
			}
		}

		// Stage 3e: Unshared unreferenced object releases normally.
		var soloAffected int64
		var gotSolo fullObjectRow
		must(t, "unshared release", db6.InTx(ctx, func(_ context.Context, tx store.Tx) error {
			q := query.Of(tx)
			res, err := q.Exec(`UPDATE files_objects SET state = 'released', version = version + 1
				WHERE owner = ? AND id = ? AND version = ?`,
				wantUnshared.owner, wantUnshared.id, wantUnshared.version)
			if err != nil {
				return err
			}
			soloAffected, err = res.RowsAffected()
			if err != nil {
				return err
			}
			gotSolo = scanFullObjectRow(t, q, wantUnshared.owner, wantUnshared.id)
			return nil
		}))
		if soloAffected != 1 || gotSolo.state != "released" || gotSolo.version != wantUnshared.version+1 {
			t.Fatalf("unshared release = (affected=%d state=%q v=%d), want (1, released, %d)",
				soloAffected, gotSolo.state, gotSolo.version, wantUnshared.version+1)
		}

		// Stage 4: Rollback reopening with 0001..0005 catalog (SchemaAhead).
		closed = true
		must(t, "close db6", db6.Close())

		dbBack := open([]store.Migrations{v5})
		t.Cleanup(func() {
			if err := dbBack.Close(); err != nil {
				t.Errorf("close dbBack: %v", err)
			}
		})
		var backAffected int64
		var backGot fullObjectRow
		must(t, "rollback reads and writes on 0006 db", dbBack.InTx(ctx, func(_ context.Context, tx store.Tx) error {
			q := query.Of(tx)
			res, err := q.Exec(`UPDATE files_objects SET size = 555, state = 'released', version = version + 1
				WHERE owner = ? AND id = ? AND version = ?`,
				wantShared.owner, wantShared.id, wantShared.version)
			if err != nil {
				return err
			}
			backAffected, err = res.RowsAffected()
			if err != nil {
				return err
			}
			backGot = scanFullObjectRow(t, q, wantShared.owner, wantShared.id)
			_, err = q.Exec(`INSERT INTO files_objects
				(owner, id, use, size, hash, md5, media_type, name, target, state, expires_at, idem_key, blob_key, version)
				VALUES ('o1', 'obj_rb_new', 'entry', 5, 'dddd', '', 'text/plain', 'n.txt', 'n.txt', 'bound', ?, NULL, NULL, 1)`, expOrig)
			return err
		}))
		if backAffected != 1 || backGot != wantShared {
			t.Fatalf("rollback guarded release = (affected=%d row=%+v), want (1, %+v)", backAffected, backGot, wantShared)
		}
	})
}

// TestMigration0007ObjectBoundEpochTriggerAndRollback verifies:
//  1. 0007 adds nullable bound_epoch on both PG and SQLite with parity.
//  2. SQLite files_objects_guard_shared_release preserves bound_epoch on guarded release.
//  3. Pre-0007 INSERT omitting bound_epoch succeeds with NULL (rollback safety).
func TestMigration0007ObjectBoundEpochTriggerAndRollback(t *testing.T) {
	t.Parallel()
	full := filesdata.Migrations()
	v6 := migrationsUpTo(t, full, 6)

	runUpgrade0005(t, func(t *testing.T, open func([]store.Migrations) store.DB) {
		ctx := t.Context()
		now := time.Now().UTC().Truncate(time.Second)
		db := open([]store.Migrations{full})
		defer db.Close()

		var be int64 = 7
		must(t, "seed bound_epoch object and sibling entries", db.InTx(ctx, func(_ context.Context, tx store.Tx) error {
			q := query.Of(tx)
			if _, err := q.Exec(`INSERT INTO files_objects
				(owner, id, use, size, hash, md5, media_type, name, target, state, expires_at, idem_key, blob_key, version, bound_epoch)
				VALUES ('o1', 'obj_be', 'entry', 10, 'aaaa', '', 'text/plain', 'a.md', '.agents/memories/a.md', 'bound', ?, NULL, NULL, 1, ?)`,
				now, be); err != nil {
				return err
			}
			for _, ent := range []struct{ p, fid string }{
				{".agents/memories/a.md", "f_be1"},
				{".agents/memories/b.md", "f_be2"},
			} {
				if _, err := q.Exec(`INSERT INTO files_entries
					(owner, path, file_id, object_id, version, size, hash, md5, media_type, created_at, modified_at)
					VALUES ('o1', ?, ?, 'obj_be', 1, 10, 'aaaa', '', 'text/plain', ?, ?)`,
					ent.p, ent.fid, now.UnixMilli(), now.UnixMilli()); err != nil {
					return err
				}
			}
			return nil
		}))

		// Attempt to overwrite bound_epoch alongside state='released'; trigger must restore 7.
		var gotBE sql.NullInt64
		var gotState string
		must(t, "guarded release preserves bound_epoch", db.InTx(ctx, func(_ context.Context, tx store.Tx) error {
			q := query.Of(tx)
			if _, err := q.Exec(`UPDATE files_objects SET state = 'released', bound_epoch = 99, version = version + 1 WHERE owner = 'o1' AND id = 'obj_be'`); err != nil {
				return err
			}
			return q.QueryRow(`SELECT state, bound_epoch FROM files_objects WHERE owner = 'o1' AND id = 'obj_be'`).Scan(&gotState, &gotBE)
		}))
		if gotState != "bound" || !gotBE.Valid || gotBE.Int64 != be {
			t.Fatalf("after guarded release: state=%q bound_epoch=%+v, want (bound, 7)", gotState, gotBE)
		}

		// Reopen with v6 catalog and perform legacy INSERT omitting bound_epoch.
		must(t, "close db", db.Close())
		dbBack := open([]store.Migrations{v6})
		defer dbBack.Close()
		var legacyBE sql.NullInt64
		must(t, "v6 insert omitting bound_epoch", dbBack.InTx(ctx, func(_ context.Context, tx store.Tx) error {
			q := query.Of(tx)
			if _, err := q.Exec(`INSERT INTO files_objects
				(owner, id, use, size, hash, md5, media_type, name, target, state, expires_at, idem_key, blob_key, version)
				VALUES ('o1', 'obj_legacy', 'entry', 5, 'bbbb', '', 'text/plain', 'l.md', 'l.md', 'bound', ?, NULL, NULL, 1)`, now); err != nil {
				return err
			}
			return q.QueryRow(`SELECT bound_epoch FROM files_objects WHERE owner = 'o1' AND id = 'obj_legacy'`).Scan(&legacyBE)
		}))
		if legacyBE.Valid {
			t.Fatalf("legacy insert bound_epoch = %+v, want NULL", legacyBE)
		}
	})
}
