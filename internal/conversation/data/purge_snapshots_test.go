package data_test

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/conversation/app"
	conversationdata "github.com/mochyai/mochy/internal/conversation/data"
	"github.com/mochyai/mochy/internal/conversation/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/msg/wire"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/query"
	"github.com/mochyai/mochy/internal/store/storetest/matrix"
)

// TestPurgeDeletedCleansUnusedToolSnapshots verifies that PurgeDeletedIn
// deletes unreferenced conv_tool_snapshots older than domain.Retention (and
// evicts them from the Store's local cache) while preserving snapshots still
// referenced by a live branch.
func TestPurgeDeletedCleansUnusedToolSnapshots(t *testing.T) {
	t.Parallel()
	matrix.Run(t, []store.Migrations{conversationdata.Migrations()}, func(t *testing.T, db store.DB) {
		ctx := t.Context()
		st := conversationdata.New(db, wire.NewRegistry())
		f := &fixture{db: db, st: st, rec: &recorder{}, id: "snap-purge"}

		shared := wire.ToolSnapshot{
			Hash:          "snap-shared-hash",
			Name:          "Read",
			Desc:          "shared tool",
			ParamsJSON:    json.RawMessage(`{"type":"object"}`),
			CompatVersion: 1,
		}
		orphan := wire.ToolSnapshot{
			Hash:          "snap-orphan-hash",
			Name:          "CustomMCP",
			Desc:          "only on deleted tree",
			ParamsJSON:    json.RawMessage(`{"type":"object"}`),
			CompatVersion: 1,
		}

		// Persist both snapshots at t0.
		f.do(t, func(r app.Repos) error {
			return app.PutSnapshots(ctx, r, []wire.ToolSnapshot{shared, orphan}, t0)
		})

		// Tree 1 (deleted): references both shared and orphan snapshots.
		tDel, bDel := f.tree("del"), f.branch("del")
		f.openRoot(t, tDel, bDel)
		lDel := f.acquire(t, bDel)
		if _, err := f.append(bDel, 1, &lDel, wire.ContextEpochEntry{
			ContextEpoch: wire.ContextEpoch{
				Tools: []wire.ToolRef{
					{Name: shared.Name, Hash: shared.Hash},
					{Name: orphan.Name, Hash: orphan.Hash},
				},
				Reason: wire.EpochReasonInitial,
			},
			Text: "epoch del",
		}); err != nil {
			t.Fatal(err)
		}
		f.release(t, lDel)
		f.deleteBranch(t, bDel)

		// Tree 2 (live): references only shared snapshot.
		tLive, bLive := f.tree("live"), f.branch("live")
		f.openRoot(t, tLive, bLive)
		lLive := f.acquire(t, bLive)
		if _, err := f.append(bLive, 1, &lLive, wire.ContextEpochEntry{
			ContextEpoch: wire.ContextEpoch{
				Tools:  []wire.ToolRef{{Name: shared.Name, Hash: shared.Hash}},
				Reason: wire.EpochReasonInitial,
			},
			Text: "epoch live",
		}); err != nil {
			t.Fatal(err)
		}
		f.release(t, lLive)

		// Purge past retention.
		purgeAt := domain.PurgeDue(t0).Add(time.Second)
		p := f.purgeAll(t, purgeAt)
		if len(p.DroppedTrees) == 0 && p.Trees != 1 {
			t.Fatalf("expected 1 dropped tree, got %+v", p)
		}

		countSnap := func(hash string) int {
			var n int
			if err := db.Read(ctx, func(_ context.Context, sn store.Snapshot) error {
				return query.Of(sn).QueryRow(`SELECT COUNT(*) FROM conv_tool_snapshots WHERE hash = ?`, hash).Scan(&n)
			}); err != nil {
				t.Fatal(err)
			}
			return n
		}
		if got := countSnap(orphan.Hash); got != 0 {
			t.Fatalf("orphan snapshot count after purge = %d, want 0", got)
		}
		if got := countSnap(shared.Hash); got != 1 {
			t.Fatalf("shared snapshot count after purge = %d, want 1", got)
		}

		// Local snapshotCache must also have evicted orphan.Hash so Get does not
		// return a deleted row and a subsequent Put re-inserts it cleanly.
		if err := st.View(ctx, func(ctx context.Context, r app.Reads) error {
			got, err := r.Snapshots().Get(ctx, []string{orphan.Hash, shared.Hash})
			if err != nil {
				return err
			}
			if _, ok := got[orphan.Hash]; ok {
				t.Fatalf("local cache still returned evicted orphan snapshot %q", orphan.Hash)
			}
			if _, ok := got[shared.Hash]; !ok {
				t.Fatalf("shared snapshot missing from Get")
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}

		// Re-inserting orphan after eviction succeeds even on the same Store.
		f.do(t, func(r app.Repos) error {
			return app.PutSnapshots(ctx, r, []wire.ToolSnapshot{orphan}, purgeAt)
		})
		if got := countSnap(orphan.Hash); got != 1 {
			t.Fatalf("re-inserted orphan snapshot count = %d, want 1", got)
		}
		_ = kernel.TreeID("")
	})
}

// TestPutRefreshPreventsConcurrentSnapshotPurge verifies both:
//  1. Reusing an older-than-retention snapshot via Put on a fresh Store
//     refreshes created_at (and caches the authoritative row on commit) so
//     PurgeUnusedSnapshots does not delete it.
//  2. On PostgreSQL under READ COMMITTED, Put's ON CONFLICT DO UPDATE takes a
//     row lock that blocks a concurrent PurgeUnusedSnapshots until Put commits
//     its conv_log entry, preventing dangling snapshot hashes.
func TestPutRefreshPreventsConcurrentSnapshotPurge(t *testing.T) {
	t.Parallel()
	matrix.Run(t, []store.Migrations{conversationdata.Migrations()}, func(t *testing.T, db store.DB) {
		ctx := t.Context()
		st1 := conversationdata.New(db, wire.NewRegistry())
		st2 := conversationdata.New(db, wire.NewRegistry())

		snap := wire.ToolSnapshot{
			Hash:          "snap-refresh-hash",
			Name:          "Read",
			Desc:          "reused tool",
			ParamsJSON:    json.RawMessage(`{"type":"object"}`),
			CompatVersion: 1,
		}
		// Seed snapshot at t0 (older than retention relative to now).
		if err := db.InTx(ctx, func(ctx context.Context, tx store.Tx) error {
			return app.PutSnapshots(ctx, st1.Bind(tx, nil), []wire.ToolSnapshot{snap}, t0)
		}); err != nil {
			t.Fatal(err)
		}

		now := domain.PurgeDue(t0).Add(time.Hour)
		olderThan := now.Add(-domain.Retention)

		countSnap := func() int {
			var n int
			if err := db.Read(ctx, func(_ context.Context, sn store.Snapshot) error {
				return query.Of(sn).QueryRow(`SELECT COUNT(*) FROM conv_tool_snapshots WHERE hash = ?`, snap.Hash).Scan(&n)
			}); err != nil {
				t.Fatal(err)
			}
			return n
		}

		// 1. Fresh Store st2 reuses snap via Put at now: created_at refreshes and
		// PurgeUnusedSnapshots(olderThan) must NOT delete it even with no conv_log row yet.
		if err := db.InTx(ctx, func(ctx context.Context, tx store.Tx) error {
			return app.PutSnapshots(ctx, st2.Bind(tx, nil), []wire.ToolSnapshot{snap}, now)
		}); err != nil {
			t.Fatal(err)
		}
		var purged int
		if err := db.InTx(ctx, func(ctx context.Context, tx store.Tx) error {
			var err error
			purged, err = st1.Bind(tx, nil).Purges().PurgeUnusedSnapshots(ctx, []string{snap.Hash}, olderThan)
			return err
		}); err != nil {
			t.Fatal(err)
		}
		if purged != 0 || countSnap() != 1 {
			t.Fatalf("after Put refresh: purged=%d count=%d, want 0 and 1", purged, countSnap())
		}

		// 2. On PostgreSQL, verify concurrent Put vs PurgeUnusedSnapshots serializes
		// on the row lock when created_at is stale (<= olderThan).
		if db.Engine() != store.EnginePG {
			return
		}
		// Backdate created_at so PurgeUnusedSnapshots considers snap eligible.
		if err := db.InTx(ctx, func(_ context.Context, tx store.Tx) error {
			_, err := query.Of(tx).Exec(`UPDATE conv_tool_snapshots SET created_at = ? WHERE hash = ?`, t0, snap.Hash)
			return err
		}); err != nil {
			t.Fatal(err)
		}

		st3 := conversationdata.New(db, wire.NewRegistry())
		putLocked := make(chan struct{})
		releasePut := make(chan struct{})
		putDone := make(chan error, 1)
		go func() {
			putDone <- db.InTx(ctx, func(ctx context.Context, tx store.Tx) error {
				if err := app.PutSnapshots(ctx, st3.Bind(tx, nil), []wire.ToolSnapshot{snap}, now); err != nil {
					return err
				}
				close(putLocked)
				<-releasePut
				return nil
			})
		}()

		<-putLocked
		purgeDone := make(chan int, 1)
		purgeErr := make(chan error, 1)
		go func() {
			var n int
			err := db.InTx(ctx, func(ctx context.Context, tx store.Tx) error {
				var err error
				n, err = st1.Bind(tx, nil).Purges().PurgeUnusedSnapshots(ctx, []string{snap.Hash}, olderThan)
				return err
			})
			purgeDone <- n
			purgeErr <- err
		}()

		// PurgeUnusedSnapshots must block on Put's row lock rather than deleting
		// the snapshot before Put commits.
		select {
		case n := <-purgeDone:
			t.Fatalf("PurgeUnusedSnapshots returned early (purged=%d) while Put held the row lock", n)
		case <-time.After(150 * time.Millisecond):
		}

		close(releasePut)
		if err := <-putDone; err != nil {
			t.Fatalf("concurrent Put: %v", err)
		}
		n := <-purgeDone
		if err := <-purgeErr; err != nil {
			t.Fatalf("concurrent PurgeUnusedSnapshots: %v", err)
		}
		if n != 0 || countSnap() != 1 {
			t.Fatalf("after concurrent Put + PurgeUnusedSnapshots: purged=%d count=%d, want 0 and 1", n, countSnap())
		}
	})
}
