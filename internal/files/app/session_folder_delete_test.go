package app_test

import (
	"context"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/files/app"
	"github.com/mochyai/mochy/internal/files/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/store"
)

// TestDeleteTreeClearsSessionFoldersForMoveTree verifies that deleting a cloud
// space directory (via DeleteTreeWithImpact or DeleteTree.Do) removes stale
// files_session_folders rows under it so a subsequent MoveTree into the freed
// path does not fail with a unique-index error.
func TestDeleteTreeClearsSessionFoldersForMoveTree(t *testing.T) {
	t.Parallel()
	runStore(t, func(t *testing.T, f *fx) {
		space := app.NewSpace(f.db, f.bind, f.blobs, f.clock, f.cfg, []byte("test-secret-key"), time.Hour)
		ctx := f.ctx
		dirA := path(t, "Uploads/session-a")
		dirB := path(t, "Uploads/session-b")
		dirC := path(t, "Uploads/session-c")

		// Seed two session folders and empty directory markers.
		must(t, f.db.InTx(ctx, func(ctx context.Context, tx store.Tx) error {
			st := f.bind.Bind(ctx, tx)
			for _, sf := range []domain.SessionFolder{
				{Owner: user.Owner, TreeID: "tree-a", FolderPath: dirA, CreatedAt: t0},
				{Owner: user.Owner, TreeID: "tree-b", FolderPath: dirB, CreatedAt: t0},
				{Owner: user.Owner, TreeID: "tree-c", FolderPath: dirC, CreatedAt: t0},
			} {
				if err := st.PutFolder(user.Owner, sf.FolderPath); err != nil {
					return err
				}
				if err := st.UpsertSessionFolder(sf); err != nil {
					return err
				}
			}
			return nil
		}))

		// 1. DeleteTreeWithImpact removes dirA's session folder binding so MoveTree(dirB -> dirA) succeeds.
		if _, err := space.DeleteTreeWithImpact(ctx, user.Owner, dirA, true, "", nil); err != nil {
			t.Fatalf("DeleteTreeWithImpact(dirA): %v", err)
		}
		if _, err := space.MoveTree(ctx, user.Owner, dirB, dirA, nil); err != nil {
			t.Fatalf("MoveTree(dirB -> dirA) after DeleteTreeWithImpact: %v", err)
		}
		must(t, f.db.Read(ctx, func(_ context.Context, sn store.Snapshot) error {
			st := f.bind.Rows(sn)
			if _, ok, err := st.SessionFolder(user.Owner, "tree-a"); err != nil || ok {
				t.Fatalf("tree-a session folder after DeleteTreeWithImpact = ok=%v err=%v, want absent", ok, err)
			}
			sf, ok, err := st.SessionFolder(user.Owner, "tree-b")
			if err != nil || !ok || sf.FolderPath != dirA || !sf.UserMoved {
				t.Fatalf("tree-b session folder after MoveTree = (%+v, ok=%v, err=%v), want path=%s user_moved=true", sf, ok, err, dirA)
			}
			return nil
		}))

		// 2. DeleteTree.Do removes dirC's session folder binding as well.
		delTree := app.NewDeleteTree(f.db, f.bind, f.clock, f.cfg)
		if err := delTree.Do(ctx, user, dirC); err != nil {
			t.Fatalf("DeleteTree.Do(dirC): %v", err)
		}
		must(t, f.db.Read(ctx, func(_ context.Context, sn store.Snapshot) error {
			if _, ok, err := f.bind.Rows(sn).SessionFolder(user.Owner, "tree-c"); err != nil || ok {
				t.Fatalf("tree-c session folder after DeleteTree.Do = ok=%v err=%v, want absent", ok, err)
			}
			return nil
		}))

		// 3. RefService.RemoveTreeSessionFoldersInTx removes bindings for purged conversation trees.
		refs := app.NewRefService(f.db, f.bind, f.clock, f.cfg)
		must(t, f.db.InTx(ctx, func(ctx context.Context, tx store.Tx) error {
			return refs.RemoveTreeSessionFoldersInTx(ctx, tx, map[kernel.OwnerID][]kernel.TreeID{
				user.Owner: {"tree-b"},
			})
		}))
		must(t, f.db.Read(ctx, func(_ context.Context, sn store.Snapshot) error {
			if _, ok, err := f.bind.Rows(sn).SessionFolder(user.Owner, "tree-b"); err != nil || ok {
				t.Fatalf("tree-b session folder after RemoveTreeSessionFoldersInTx = ok=%v err=%v, want absent", ok, err)
			}
			return nil
		}))
	})
}
