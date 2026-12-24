package data_test

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/mochyai/mochy/internal/activity/app"
	"github.com/mochyai/mochy/internal/activity/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/msg/wire"
	"github.com/mochyai/mochy/internal/store"
)

// Each writer Tx bumps the version of every tree it changed once and
// leaves the others; Trees reads a tree whole at its version, a tree with
// no listed entry empty, and drops a deleted tree; Stamps lists every
// tree's version (rows 14, 29).
func TestTreeVersionsAndReads(t *testing.T) {
	t.Parallel()
	engines(t, func(t *testing.T, h *harness) {
		ctx := t.Context()
		h.branchTree()
		h.project(domain.BranchForked{Branch: "solo", Owner: "alice", Tree: "t2", Origin: domain.OriginUser, At: t0},
			domain.MessageCommitted{Branch: "solo", Head: 1, Nodes: []wire.CommittedNode{{No: 50, Role: "user", Visible: true, Preview: "s"}}})
		vt, v2 := h.treeVersion("t"), h.treeVersion("t2")
		if v2 != 1 {
			t.Fatalf("t2 at %d after one Tx, want 1", v2)
		}
		h.project(domain.BranchForked{Branch: "grown", Owner: "alice", Tree: "t", Parent: "main", AtNo: 4, Origin: domain.OriginUser, At: t0},
			domain.MessageCommitted{Branch: "grown", Head: 5, Nodes: []wire.CommittedNode{{No: 51, Role: "user", Visible: true, Preview: "u3"}}},
			domain.BranchDeleted{Branch: "retry"})
		if h.treeVersion("t") != vt+1 || h.treeVersion("t2") != v2 {
			t.Fatalf("versions t %d (was %d) t2 %d (was %d)", h.treeVersion("t"), vt, h.treeVersion("t2"), v2)
		}
		views, err := h.s.Trees(ctx, "alice", []kernel.TreeID{"t", "t2", "nope"})
		if err != nil || len(views) != 2 || views[0].Tree != "t" || views[0].Version != vt+1 {
			t.Fatalf("Trees = %+v %v", views, err)
		}
		var items []kernel.BranchID
		for _, it := range views[0].Items {
			items = append(items, it.Branch)
		}
		if slices.Contains(items, "retry") || !slices.Contains(items, "grown") {
			t.Fatalf("tree t items %v", items)
		}
		h.project(domain.BranchDeleted{Branch: "solo"})
		views, err = h.s.Trees(ctx, "alice", []kernel.TreeID{"t2"})
		if err != nil || len(views) != 1 || len(views[0].Items) != 0 || views[0].Version != v2+1 {
			t.Fatalf("emptied t2 = %+v %v", views, err)
		}
		h.project(domain.TreeDeleted{Tree: "t2", Owner: "alice"})
		stamps, err := h.s.Stamps(ctx, "alice")
		if err != nil || len(stamps) != 1 || stamps[0] != (domain.TreeStamp{Tree: "t", Version: vt + 1}) {
			t.Fatalf("Stamps = %+v %v", stamps, err)
		}
		if views, _ = h.s.Trees(ctx, "alice", []kernel.TreeID{"t2"}); len(views) != 0 {
			t.Fatalf("deleted t2 still read %+v", views)
		}
		if snap := h.snapshot(); len(snap.Trees) != 1 || snap.Trees[0].Version != vt+1 {
			t.Fatalf("snapshot %+v", snap)
		}
	})
}

// A writer Tx that fails after Apply leaves neither rows nor a version.
func TestApplyRollsBackWithTheWriter(t *testing.T) {
	t.Parallel()
	engines(t, func(t *testing.T, h *harness) {
		boom := errors.New("writer failed")
		err := h.db.InTx(t.Context(), func(ctx context.Context, tx store.Tx) error {
			f := domain.BranchForked{Branch: "a", Owner: "alice", Tree: "t", Origin: domain.OriginUser, At: t0}
			if err := app.NewApply().Do(ctx, h.s.Bind(tx), []domain.Fact{f}); err != nil {
				return err
			}
			return boom
		})
		if !errors.Is(err, boom) {
			t.Fatal(err)
		}
		if stamps, err := h.s.Stamps(t.Context(), "alice"); err != nil || len(stamps) != 0 || len(h.snapshot().Trees) != 0 {
			t.Fatalf("rolled back write left %+v %v", stamps, err)
		}
	})
}

func TestSearch(t *testing.T) {
	t.Parallel()
	engines(t, func(t *testing.T, h *harness) {
		ctx := t.Context()
		h.fork("a", "", 0, 0)
		h.say("a", "user", "100% done_ok", nil)
		h.project(domain.TitleSet{Branch: "a", Title: "Deploy Plan"})
		h.project(domain.BranchForked{Branch: "b", Owner: "alice", Tree: "t2", Origin: domain.OriginUser, At: t0},
			domain.MessageCommitted{Branch: "b", Head: 1, Nodes: []wire.CommittedNode{{No: 9, Role: "user", Visible: true, Preview: "x"}}})
		h.project(domain.BranchDeleted{Branch: "b"})
		search := app.NewSearch(h.s)
		for q, want := range map[string]int{"deploy": 1, "100%": 1, "%0": 0, "done_ok": 1, "d_ne": 0, "x": 0} {
			if got, err := search.Do(ctx, alice, q, 10); err != nil || len(got) != want {
				t.Errorf("search %q = %d items %v, want %d", q, len(got), err, want)
			}
		}
	})
}

// Search pins each storage engine's real non-ASCII case-folding contract:
// exact-case non-ASCII and ASCII case-folding match on both engines, while
// non-ASCII case-folding matches on PostgreSQL (ILIKE) and does not match
// on SQLite (LIKE folds ASCII only).
func TestSearchNonASCIICaseFolding(t *testing.T) {
	t.Parallel()
	engines(t, func(t *testing.T, h *harness) {
		ctx := t.Context()
		seed := []struct {
			branch         kernel.BranchID
			title, preview string
		}{
			{"lat", "Ébauche Plan", "normal"},
			{"prev", "plain", "CAFÉ notes"},
			{"cyr", "Привет мир", "cyr"},
			{"cjk", "部署计划", "中文预览"},
		}
		for _, s := range seed {
			h.fork(s.branch, "", 0, 0)
			h.say(s.branch, "user", s.preview, nil)
			h.project(domain.TitleSet{Branch: s.branch, Title: s.title})
		}

		search := app.NewSearch(h.s)
		exactMatches := map[string]kernel.BranchID{
			"Ébauche": "lat",
			"plan":    "lat",
			"CAFÉ":    "prev",
			"notes":   "prev",
			"Привет":  "cyr",
			"部署":      "cjk",
			"中文":      "cjk",
		}
		for q, wantBranch := range exactMatches {
			got, err := search.Do(ctx, alice, q, 10)
			if err != nil || len(got) != 1 || got[0].Branch != wantBranch {
				t.Errorf("exact search %q = %+v (%v), want 1 item %q", q, got, err, wantBranch)
			}
		}

		wantFolded := 0
		if h.db.Engine() == store.EnginePG {
			wantFolded = 1
		}
		for q, wantBranch := range map[string]kernel.BranchID{
			"ébauche": "lat",
			"café":    "prev",
			"привет":  "cyr",
		} {
			got, err := search.Do(ctx, alice, q, 10)
			if err != nil || len(got) != wantFolded {
				t.Errorf("engine %s non-ASCII folded search %q = %d items (%v), want %d",
					h.db.Engine(), q, len(got), err, wantFolded)
				continue
			}
			if wantFolded == 1 && got[0].Branch != wantBranch {
				t.Errorf("engine %s non-ASCII folded search %q matched %q, want %q",
					h.db.Engine(), q, got[0].Branch, wantBranch)
			}
		}
	})
}
