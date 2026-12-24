package data_test

import (
	"context"
	"errors"
	"io/fs"
	"reflect"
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

func migrationsUpTo0004(t *testing.T, full store.Migrations) store.Migrations {
	t.Helper()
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

func TestMigration0005PopulatedSQLite(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	dsn := "sqlite:" + t.TempDir()
	pre := migrationsUpTo0004(t, environmentdata.Migrations())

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

	// Reopen with full migrations (applies 0005 over populated 0004 tables).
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
