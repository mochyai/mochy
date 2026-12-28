package data_test

import (
	"context"
	"errors"
	"io/fs"
	"reflect"
	"strconv"
	"strings"
	"sync"
	"testing"
	"testing/fstest"
	"time"

	environmentdata "github.com/mochyai/mochy/internal/environment/data"
	"github.com/mochyai/mochy/internal/environment/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/query"
	"github.com/mochyai/mochy/internal/store/sqlite"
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

func TestMigration0005PopulatedSQLite(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	dsn := "sqlite:" + t.TempDir()
	pre := migrationsUpTo(t, environmentdata.Migrations(), 4)

	db4, err := sqlite.Open(ctx, dsn, []store.Migrations{pre})
	if err != nil {
		t.Fatal(err)
	}
	err = db4.InTx(ctx, func(ctx context.Context, tx store.Tx) error {
		q := query.Of(tx)
		if _, err := q.Exec(
			`INSERT INTO environment_branches (branch_id, owner, tree_id, trust, boundary_id, focus_machine, focus_sandbox_key, focus_sandbox_handle, focus_world_id, mounts, version)
			 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			"b-old", "owner-1", "t-1", "personal", "", "m-1", "", "", "", `[{"machine":"m-1","attached_at":"2026-10-30T09:00:00Z"}]`, 1,
		); err != nil {
			return err
		}
		_, err := q.Exec(
			`INSERT INTO environment_worlds (id, owner, provider, daemon_id, world_key, container_name, handle, trust, boundary_id, persistent, is_default, capability_tier, profile, network_mode, image, home_dir, startup_cmd, machine_id, mac_address, volume_name, legacy_no_volume, last_active_at, created_at, updated_at)
			 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			"w-old", "owner-1", "docker", "d-1", "primary/owner-1", "mochy-old", "ctr-old", "personal", "", true, true, "standard", "default", "net", "img", "/home", "", "", "", "vol-1", false, t0, t0, t0,
		)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := db4.Close(); err != nil {
		t.Fatal(err)
	}

	// Reopen with full migrations (applies 0005..0006 over populated 0004 tables).
	db5, err := sqlite.Open(ctx, dsn, []store.Migrations{environmentdata.Migrations()})
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := db5.Close(); err != nil {
			t.Errorf("close db5: %v", err)
		}
	}()

	repos := environmentdata.New(db5)
	bEnv, v, err := repos.Branches.Get(ctx, "b-old")
	if err != nil {
		t.Fatal(err)
	}
	if v != 1 || bEnv.EnvLocked() || len(bEnv.MountedWorlds()) != 0 || len(bEnv.UnmountedMachines()) != 0 || !bEnv.Mounted("m-1") {
		t.Fatalf("migrated branch = %+v (v=%d)", bEnv.Snapshot(), v)
	}
	bEnv.SetEnvLocked(true)
	bEnv.MountWorld("w-old")
	if err := bEnv.Detach("m-1", true); err != nil {
		t.Fatal(err)
	}
	if _, err := repos.Branches.Save(ctx, bEnv, v); err != nil {
		t.Fatal(err)
	}
	gotB, _, err := repos.Branches.Get(ctx, "b-old")
	if err != nil {
		t.Fatal(err)
	}
	if !gotB.EnvLocked() || !reflect.DeepEqual(gotB.MountedWorlds(), []string{"w-old"}) || !reflect.DeepEqual(gotB.UnmountedMachines(), []kernel.MachineID{"m-1"}) {
		t.Fatalf("updated migrated branch = %+v", gotB.Snapshot())
	}

	worlds := environmentdata.NewWorldsRepo(db5)
	wRow, err := worlds.Get(ctx, "w-old")
	if err != nil {
		t.Fatal(err)
	}
	if wRow.Name != "" || wRow.SourceTreeID != "" || wRow.SourceBranchID != "" {
		t.Fatalf("migrated world = %+v, want empty new columns", wRow)
	}
	if err := worlds.Rename(ctx, "w-old", "主力工作区", t0); err != nil {
		t.Fatal(err)
	}
	wRow, err = worlds.Get(ctx, "w-old")
	if err != nil {
		t.Fatal(err)
	}
	if wRow.Name != "主力工作区" {
		t.Fatalf("renamed world.Name = %q, want 主力工作区", wRow.Name)
	}
}

func TestWave1ColumnsAndLockShared(t *testing.T) {
	t.Parallel()
	matrix.Run(t, []store.Migrations{environmentdata.Migrations()}, func(t *testing.T, db store.DB) {
		ctx := context.Background()
		repos := environmentdata.New(db)
		binder := environmentdata.Binder(db)
		worlds := environmentdata.NewWorldsRepo(db)

		e := mounted("b-wave1", "t-1", "m-1")
		e.SetEnvLocked(true)
		e.MountWorld("w-1")
		e.MountWorld("w-2")
		if err := e.Detach("m-1", true); err != nil {
			t.Fatal(err)
		}
		v, err := repos.Branches.Save(ctx, e, 0)
		must(t, "save branch", err)
		got, gv, err := repos.Branches.Get(ctx, "b-wave1")
		must(t, "get branch", err)
		gotSnap, wantSnap := got.Snapshot(), e.Snapshot()
		if len(gotSnap.Mounts) == 0 {
			gotSnap.Mounts = nil
		}
		if len(wantSnap.Mounts) == 0 {
			wantSnap.Mounts = nil
		}
		if v != 1 || gv != 1 || !reflect.DeepEqual(gotSnap, wantSnap) {
			t.Fatalf("branch round-trip = %+v (v=%d), want %+v", gotSnap, gv, wantSnap)
		}

		// Verify LockShared through Binder inside a transaction.
		must(t, "lock shared", db.InTx(ctx, func(ctx context.Context, tx store.Tx) error {
			locked, err := binder(tx).Branches.LockShared(ctx, "b-wave1")
			if err != nil {
				return err
			}
			if !locked.EnvLocked() || len(locked.MountedWorlds()) != 2 {
				t.Fatalf("locked = %+v", locked.Snapshot())
			}
			_, err = binder(tx).Branches.LockShared(ctx, "b-missing")
			if !errors.Is(err, store.ErrNotFound) {
				t.Fatalf("missing LockShared err = %v, want ErrNotFound", err)
			}
			return nil
		}))

		// Verify world name & source provenance round-trip + Rename.
		w := makePrimaryWorld("w-wave1", owner, t0)
		w.Name = "工作区"
		w.SourceTreeID = "t-1"
		w.SourceBranchID = "b-wave1"
		_, _, err = worlds.CreateOrGet(ctx, w)
		must(t, "insert world", err)
		gotW, err := worlds.Get(ctx, w.ID)
		must(t, "get world", err)
		if gotW.Name != "工作区" || gotW.SourceTreeID != "t-1" || gotW.SourceBranchID != "b-wave1" {
			t.Fatalf("world round-trip = %+v", gotW)
		}
		must(t, "rename world", worlds.Rename(ctx, w.ID, "工作区 2", t0))
		gotW, err = worlds.Get(ctx, w.ID)
		must(t, "get renamed world", err)
		if gotW.Name != "工作区 2" {
			t.Fatalf("renamed world = %q, want 工作区 2", gotW.Name)
		}
	})
}

func TestLiveLockFenceVsSpaceWriteRacePG(t *testing.T) {
	t.Parallel()
	matrix.Run(t, []store.Migrations{environmentdata.Migrations()}, func(t *testing.T, db store.DB) {
		ctx := context.Background()
		repos := environmentdata.New(db)
		binder := environmentdata.Binder(db)

		b := domain.NewBranchEnv("b-fence-space", owner, "t-fence")
		v, err := repos.Branches.Save(ctx, b, 0)
		must(t, "seed branch", err)

		if db.Engine() != store.EnginePG {
			// On SQLite (single writer), verify LockShared observes live SetEnvLocked commit.
			b.SetEnvLocked(true)
			_, err = repos.Branches.Save(ctx, b, v)
			must(t, "lock branch", err)
			must(t, "lock shared after lock", db.InTx(ctx, func(ctx context.Context, tx store.Tx) error {
				cur, err := binder(tx).Branches.LockShared(ctx, "b-fence-space")
				if err != nil {
					return err
				}
				if !cur.EnvLocked() {
					t.Fatal("LockShared did not observe EnvLocked=true")
				}
				return nil
			}))
			return
		}

		// PG two-independent-connection fence test:
		// Tx1 holds SELECT ... FOR SHARE on environment_branches; Tx2 tries to UPDATE env_locked=true.
		// Tx2 MUST block until Tx1 commits; after Tx2 commits, Tx3's LockShared MUST observe EnvLocked=true.
		sharedAcquired := make(chan struct{})
		releaseTx1 := make(chan struct{})
		tx2Started := make(chan struct{})
		tx2Done := make(chan error, 1)

		var wg sync.WaitGroup
		wg.Add(2)
		go func() {
			defer wg.Done()
			err := db.InTx(ctx, func(ctx context.Context, tx store.Tx) error {
				cur, err := binder(tx).Branches.LockShared(ctx, "b-fence-space")
				if err != nil {
					return err
				}
				if cur.EnvLocked() {
					return errors.New("tx1 unexpectedly saw EnvLocked=true before tx2")
				}
				close(sharedAcquired)
				<-releaseTx1
				return nil
			})
			if err != nil {
				t.Errorf("tx1 failed: %v", err)
			}
		}()

		go func() {
			defer wg.Done()
			<-sharedAcquired
			close(tx2Started)
			tx2Done <- db.InTx(ctx, func(ctx context.Context, tx store.Tx) error {
				cur, ver, err := binder(tx).Branches.Get(ctx, "b-fence-space")
				if err != nil {
					return err
				}
				cur.SetEnvLocked(true)
				_, err = binder(tx).Branches.Save(ctx, cur, ver)
				return err
			})
		}()

		<-tx2Started
		// Give PG a brief moment to execute the UPDATE and confirm it is blocked by FOR SHARE.
		select {
		case err := <-tx2Done:
			t.Fatalf("tx2 UPDATE completed while tx1 still held FOR SHARE (err=%v)", err)
		case <-time.After(150 * time.Millisecond):
		}
		close(releaseTx1)
		if err := <-tx2Done; err != nil {
			t.Fatalf("tx2 failed after tx1 release: %v", err)
		}
		wg.Wait()

		must(t, "tx3 observes lock", db.InTx(ctx, func(ctx context.Context, tx store.Tx) error {
			cur, err := binder(tx).Branches.LockShared(ctx, "b-fence-space")
			if err != nil {
				return err
			}
			if !cur.EnvLocked() {
				t.Fatal("tx3 LockShared did not observe committed EnvLocked=true")
			}
			return nil
		}))
	})
}

func TestLiveLockFenceVsSessionSendRacePG(t *testing.T) {
	t.Parallel()
	matrix.Run(t, []store.Migrations{environmentdata.Migrations()}, func(t *testing.T, db store.DB) {
		ctx := context.Background()
		repos := environmentdata.New(db)
		binder := environmentdata.Binder(db)

		for _, id := range []kernel.BranchID{"b-alpha", "b-beta"} {
			_, err := repos.Branches.Save(ctx, domain.NewBranchEnv(id, owner, "t-send"), 0)
			must(t, "seed "+string(id), err)
		}

		lockPair := func(a, b kernel.BranchID) error {
			first, second := a, b
			if second < first {
				first, second = second, first
			}
			return db.InTx(ctx, func(ctx context.Context, tx store.Tx) error {
				br := binder(tx).Branches
				if _, err := br.LockShared(ctx, first); err != nil {
					return err
				}
				if second != first {
					if _, err := br.LockShared(ctx, second); err != nil {
						return err
					}
				}
				return nil
			})
		}

		if db.Engine() != store.EnginePG {
			must(t, "sorted lock pair", lockPair("b-beta", "b-alpha"))
			return
		}

		// PG crossing lock orders (alpha->beta, beta->alpha) normalized to sorted order + concurrent SetEnvLocked must never deadlock.
		var wg sync.WaitGroup
		for range 8 {
			wg.Add(3)
			go func() {
				defer wg.Done()
				if err := lockPair("b-alpha", "b-beta"); err != nil {
					t.Errorf("alpha->beta lockPair: %v", err)
				}
			}()
			go func() {
				defer wg.Done()
				if err := lockPair("b-beta", "b-alpha"); err != nil {
					t.Errorf("beta->alpha lockPair: %v", err)
				}
			}()
			go func() {
				defer wg.Done()
				err := db.InTx(ctx, func(ctx context.Context, tx store.Tx) error {
					br := binder(tx).Branches
					cur, ver, err := br.Get(ctx, "b-beta")
					if err != nil {
						return err
					}
					cur.SetEnvLocked(!cur.EnvLocked())
					_, err = br.Save(ctx, cur, ver)
					return err
				})
				if err != nil && !errors.Is(err, store.ErrVersionConflict) {
					t.Errorf("concurrent lock toggle: %v", err)
				}
			}()
		}
		wg.Wait()
	})
}

func runUpgradeEnv(t *testing.T, fn func(t *testing.T, open func(migs []store.Migrations) store.DB)) {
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

// TestMigration0006PrimaryIndexBoolAndRollback verifies on both SQLite and
// PostgreSQL that upgrading 0001..0005 -> 0001..0006:
//  1. Rebuilds environment_worlds_owner_primary_live on SQLite using INTEGER
//     boolean literals (= 1) instead of = true so INDEXED BY and targeted
//     ON CONFLICT clauses match the partial unique index.
//  2. Preserves primary world uniqueness and reclaim/recreate across upgrade.
//  3. Remains rollback-safe when reopened with the 0001..0005 migration catalog.
func TestMigration0006PrimaryIndexBoolAndRollback(t *testing.T) {
	t.Parallel()
	full := environmentdata.Migrations()
	v5 := migrationsUpTo(t, full, 5)

	runUpgradeEnv(t, func(t *testing.T, open func([]store.Migrations) store.DB) {
		ctx := t.Context()
		o := kernel.OwnerID("owner-prim-0006")

		// Stage 1: Populate 0001..0005 schema with a live primary personal world.
		db5 := open([]store.Migrations{v5})
		worlds5 := environmentdata.NewWorldsRepo(db5)
		w1 := makePrimaryWorld("w-prim-0005", o, t0)
		got1, created1, err := worlds5.EnsureDefaultPrimary(ctx, w1)
		must(t, "seed primary in 0005", err)
		if !created1 || got1.ID != w1.ID {
			t.Fatalf("seed primary = (created=%v id=%q), want (true, %q)", created1, got1.ID, w1.ID)
		}
		if db5.Engine() == store.EngineSQLite {
			// Pre-0006 SQLite index uses = true, so INDEXED BY with = 1 must fail.
			err = db5.Read(ctx, func(_ context.Context, sn store.Snapshot) error {
				var gotOwner string
				return query.Of(sn).QueryRow(
					`SELECT owner FROM environment_worlds INDEXED BY environment_worlds_owner_primary_live
					 WHERE owner = ? AND trust = 'personal' AND persistent = 1 AND is_default = 1 AND reclaimed_at IS NULL`,
					string(o),
				).Scan(&gotOwner)
			})
			if err == nil {
				t.Fatal("pre-0006 SQLite unexpectedly allowed INDEXED BY with = 1")
			}
		}
		must(t, "close db5", db5.Close())

		// Stage 2: Upgrade to 0001..0006.
		db6 := open([]store.Migrations{full})
		closed := false
		t.Cleanup(func() {
			if !closed {
				if err := db6.Close(); err != nil {
					t.Errorf("close db6: %v", err)
				}
			}
		})

		if db6.Engine() == store.EngineSQLite {
			// Verify sqlite_master contains = 1 and zero = true.
			var idxSQL string
			must(t, "read sqlite_master index sql", db6.Read(ctx, func(_ context.Context, sn store.Snapshot) error {
				return query.Of(sn).QueryRow(
					`SELECT sql FROM sqlite_master WHERE type = 'index' AND name = 'environment_worlds_owner_primary_live'`,
				).Scan(&idxSQL)
			}))
			lowerSQL := strings.ToLower(idxSQL)
			if !strings.Contains(lowerSQL, "persistent = 1 and is_default = 1") || strings.Contains(lowerSQL, "= true") {
				t.Fatalf("unexpected sqlite_master index sql: %s", idxSQL)
			}

			// Deterministic partial-index eligibility check with = 1.
			var indexedOwner string
			must(t, "INDEXED BY with = 1 after 0006", db6.Read(ctx, func(_ context.Context, sn store.Snapshot) error {
				return query.Of(sn).QueryRow(
					`SELECT owner FROM environment_worlds INDEXED BY environment_worlds_owner_primary_live
					 WHERE owner = ? AND trust = 'personal' AND persistent = 1 AND is_default = 1 AND reclaimed_at IS NULL`,
					string(o),
				).Scan(&indexedOwner)
			}))
			if indexedOwner != string(o) {
				t.Fatalf("INDEXED BY owner = %q, want %q", indexedOwner, o)
			}

			// Targeted ON CONFLICT with = 1 parses and enforces uniqueness.
			var affected int64
			must(t, "targeted ON CONFLICT with = 1", db6.InTx(ctx, func(_ context.Context, tx store.Tx) error {
				res, err := query.Of(tx).Exec(
					`INSERT INTO environment_worlds (id, owner, provider, world_key, trust, persistent, is_default, last_active_at, created_at, updated_at)
					 VALUES ('w-prim-dup', ?, 'docker', 'primary-alt/o', 'personal', 1, 1, ?, ?, ?)
					 ON CONFLICT (owner) WHERE trust = 'personal' AND persistent = 1 AND is_default = 1 AND reclaimed_at IS NULL DO NOTHING`,
					string(o), t0, t0, t0,
				)
				if err != nil {
					return err
				}
				affected, err = res.RowsAffected()
				return err
			}))
			if affected != 0 {
				t.Fatalf("targeted ON CONFLICT duplicate primary RowsAffected = %d, want 0", affected)
			}
		}

		// Verify EnsureDefaultPrimary + MarkReclaimed reuse after 0006.
		worlds6 := environmentdata.NewWorldsRepo(db6)
		wDup := makePrimaryWorld("w-prim-dup-repo", o, t0.Add(time.Minute))
		wDup.WorldKey = "primary-alt/" + string(o)
		gotDup, createdDup, err := worlds6.EnsureDefaultPrimary(ctx, wDup)
		must(t, "converge existing primary after 0006", err)
		if createdDup || gotDup.ID != w1.ID {
			t.Fatalf("converge = (created=%v id=%q), want (false, %q)", createdDup, gotDup.ID, w1.ID)
		}
		must(t, "reclaim w1", worlds6.MarkReclaimed(ctx, w1.ID, "", t0.Add(2*time.Minute)))
		w2 := makePrimaryWorld("w-prim-0006", o, t0.Add(3*time.Minute))
		got2, created2, err := worlds6.EnsureDefaultPrimary(ctx, w2)
		must(t, "create fresh primary after reclaim", err)
		if !created2 || got2.ID != w2.ID {
			t.Fatalf("fresh primary = (created=%v id=%q), want (true, %q)", created2, got2.ID, w2.ID)
		}

		// Stage 3: Rollback reopening with 0001..0005 catalog (SchemaAhead).
		closed = true
		must(t, "close db6", db6.Close())

		dbBack := open([]store.Migrations{v5})
		t.Cleanup(func() {
			if err := dbBack.Close(); err != nil {
				t.Errorf("close dbBack: %v", err)
			}
		})
		worldsBack := environmentdata.NewWorldsRepo(dbBack)
		gotBack, err := worldsBack.DefaultPrimary(ctx, o)
		must(t, "rollback DefaultPrimary", err)
		if gotBack.ID != w2.ID {
			t.Fatalf("rollback DefaultPrimary = %q, want %q", gotBack.ID, w2.ID)
		}
		wDupBack := makePrimaryWorld("w-prim-rb-dup", o, t0.Add(4*time.Minute))
		wDupBack.WorldKey = "primary-rb-alt/" + string(o)
		gotRB, createdRB, err := worldsBack.EnsureDefaultPrimary(ctx, wDupBack)
		must(t, "rollback EnsureDefaultPrimary converge", err)
		if createdRB || gotRB.ID != w2.ID {
			t.Fatalf("rollback converge = (created=%v id=%q), want (false, %q)", createdRB, gotRB.ID, w2.ID)
		}
		must(t, "rollback MarkReclaimed", worldsBack.MarkReclaimed(ctx, w2.ID, "", t0.Add(5*time.Minute)))
		w3 := makePrimaryWorld("w-prim-rb-new", o, t0.Add(6*time.Minute))
		got3, created3, err := worldsBack.EnsureDefaultPrimary(ctx, w3)
		must(t, "rollback EnsureDefaultPrimary after reclaim", err)
		if !created3 || got3.ID != w3.ID {
			t.Fatalf("rollback new primary = (created=%v id=%q), want (true, %q)", created3, got3.ID, w3.ID)
		}
	})
}
