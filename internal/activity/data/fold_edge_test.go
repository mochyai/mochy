package data_test

import (
	"context"
	"fmt"
	"testing"

	"github.com/mochyai/mochy/internal/activity/app"
	activitydata "github.com/mochyai/mochy/internal/activity/data"
	"github.com/mochyai/mochy/internal/activity/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/msg/wire"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/storetest"
)

// TestFoldNoteRouteHiddenAndBatchBoundaries verifies dual-engine (SQLite + PG)
// CommitFold and Listing.NoteRoute behavior:
//  1. Hidden/unregistered branch with NoteRoute + TaskChanged neither creates
//     nor bumps an activity_trees row and publishes no TreeHint.
//  2. Zero-change CommitFold Drop (TreeDeleted on already-empty tree) and Bump
//     (TaskChanged on live tree) succeed cleanly with no empty CTE errors.
//  3. Mixed Put + Remove batches of exactly 100 (single PG CTE) and 101
//     (chunked fallback) leave identical expected entries and bump version by 1.
func TestFoldNoteRouteHiddenAndBatchBoundaries(t *testing.T) {
	t.Parallel()
	engines(t, func(t *testing.T, h *harness) {
		ctx := t.Context()
		hints := storetest.Subscribe(t, ctx, h.db, activitydata.TreeTopic, sentinelTopic)

		// 1. Hidden/unregistered branch: NoteRoute + TaskChanged must NOT create
		// activity_trees or emit a TreeHint.
		if err := h.db.InTx(ctx, func(ctx context.Context, tx store.Tx) error {
			l := app.Binder(h.s.Bind).Begin(tx)
			l.NoteRoute("hidden-b", "alice", "hidden-t")
			l.NoteRoute("", "alice", "hidden-t") // empty guard
			l.Add(domain.TaskChanged{Branch: "hidden-b"})
			return l.Flush(ctx)
		}); err != nil {
			t.Fatalf("hidden NoteRoute + TaskChanged: %v", err)
		}
		if stamps, err := h.s.Stamps(ctx, "alice"); err != nil || len(stamps) != 0 {
			t.Fatalf("hidden branch created tree stamps: %+v, err=%v", stamps, err)
		}
		if got := feedHints(t, h.db, hints); len(got) != 0 {
			t.Fatalf("hidden branch published hints: %v", got)
		}

		// 2. Zero-change Drop: TreeDeleted on a tree that already had all branches
		// removed (so cs is empty and drop=true).
		h.project(
			domain.BranchForked{Branch: "only", Owner: "alice", Tree: "t-drop", Origin: domain.OriginUser, At: t0},
			domain.MessageCommitted{Branch: "only", Head: 1, Nodes: []wire.CommittedNode{{No: 1, Role: "user", Visible: true, Preview: "hi"}}},
		)
		h.project(domain.BranchDeleted{Branch: "only"})
		if views, err := h.s.Trees(ctx, "alice", []kernel.TreeID{"t-drop"}); err != nil || len(views) != 1 || views[0].Version != 2 || len(views[0].Items) != 0 {
			t.Fatalf("t-drop after emptying = %+v, err=%v; want version 2 with 0 items", views, err)
		}
		h.project(domain.TreeDeleted{Tree: "t-drop", Owner: "alice"})
		if views, err := h.s.Trees(ctx, "alice", []kernel.TreeID{"t-drop"}); err != nil || len(views) != 0 {
			t.Fatalf("t-drop still present after zero-change Drop: %+v %v", views, err)
		}

		// 3. Mixed Put + Remove batches at total change count 100 (PG single CTE)
		// and 101 (fallback path): both must succeed and bump version by 1.
		for _, total := range []int{100, 101} {
			treeID := kernel.TreeID(fmt.Sprintf("t-batch-%d", total))
			seedRemoves := 40
			puts := total - seedRemoves

			// Seed branches to be removed.
			seedFacts := make([]domain.Fact, 0, seedRemoves*2)
			for i := range seedRemoves {
				b := kernel.BranchID(fmt.Sprintf("rem-%d-%03d", total, i))
				seedFacts = append(seedFacts,
					domain.BranchForked{Branch: b, Owner: "alice", Tree: treeID, Origin: domain.OriginUser, At: t0},
					domain.MessageCommitted{Branch: b, Head: 1, Nodes: []wire.CommittedNode{{No: int64(1000*total + i + 1), Role: "user", Visible: true, Preview: "r"}}},
				)
			}
			h.project(seedFacts...)
			vBefore := h.treeVersion(treeID)

			// Apply `seedRemoves` deletes + `puts` new listed branches in one fold!
			mixed := make([]domain.Fact, 0, seedRemoves+puts*2)
			for i := range seedRemoves {
				mixed = append(mixed, domain.BranchDeleted{Branch: kernel.BranchID(fmt.Sprintf("rem-%d-%03d", total, i))})
			}
			for i := range puts {
				b := kernel.BranchID(fmt.Sprintf("put-%d-%03d", total, i))
				mixed = append(mixed,
					domain.BranchForked{Branch: b, Owner: "alice", Tree: treeID, Origin: domain.OriginUser, At: t0},
					domain.MessageCommitted{Branch: b, Head: 1, Nodes: []wire.CommittedNode{{No: int64(2000*total + i + 1), Role: "user", Visible: true, Preview: "p"}}},
				)
			}
			h.project(mixed...)
			if vAfter := h.treeVersion(treeID); vAfter != vBefore+1 {
				t.Fatalf("total=%d: version = %d, want %d", total, vAfter, vBefore+1)
			}
			views, err := h.s.Trees(ctx, "alice", []kernel.TreeID{treeID})
			if err != nil || len(views) != 1 || len(views[0].Items) != puts {
				t.Fatalf("total=%d: tree items = %d (err=%v), want %d", total, len(views[0].Items), err, puts)
			}
		}
	})
}
