package data_test

import (
	"slices"
	"testing"

	"github.com/mochyai/mochy/internal/activity/domain"
	"github.com/mochyai/mochy/internal/kernel"
)

// listOrder is the listed branches of tree t in the order the list shows.
func (h *harness) listOrder(tree kernel.TreeID) []kernel.BranchID {
	h.t.Helper()
	var out []kernel.BranchID
	for _, tr := range h.snapshot().Trees {
		if tr.Tree != tree {
			continue
		}
		for _, it := range tr.Items {
			out = append(out, it.Branch)
		}
	}
	return out
}

// Pinning moves the flag and the tree's version and nothing else: the
// branch keeps its last activity, so unpinning puts it back where it was.
// A pinned branch sorts before the unpinned ones, and pinning what is pinned
// is no change (code:conversation#51), on both engines.
func TestPinMovesOnlyTheFlagAndOrdersFirst(t *testing.T) {
	t.Parallel()
	engines(t, func(t *testing.T, h *harness) {
		h.branchTree()
		order := h.listOrder("t")
		if len(order) < 2 {
			t.Fatalf("the fixture lists %v, want at least two branches", order)
		}
		last := order[len(order)-1]
		before, version := h.items()[last], h.treeVersion("t")

		h.project(domain.PinSet{Branch: last, Pinned: true})
		pinned := h.items()[last]
		if !pinned.Pinned || !pinned.LastActivityAt.Equal(before.LastActivityAt) || h.treeVersion("t") != version+1 {
			t.Fatalf("pinned %s: pinned %v, activity %v, version %d; want pinned, activity %v, version %d",
				last, pinned.Pinned, pinned.LastActivityAt, h.treeVersion("t"), before.LastActivityAt, version+1)
		}
		if got := h.listOrder("t"); got[0] != last || len(got) != len(order) {
			t.Fatalf("order while pinned %v, want %s first of %d", got, last, len(order))
		}

		h.project(domain.PinSet{Branch: last, Pinned: true})
		if h.treeVersion("t") != version+1 {
			t.Fatal("pinning a pinned branch moved the tree version")
		}

		h.project(domain.PinSet{Branch: last, Pinned: false})
		if got := h.listOrder("t"); !slices.Equal(got, order) {
			t.Fatalf("order after unpinning %v, want %v back", got, order)
		}
		if got := h.items()[last].LastActivityAt; !got.Equal(before.LastActivityAt) || h.treeVersion("t") != version+2 {
			t.Fatalf("after unpinning: activity %v, version %d; want %v, %d", got, h.treeVersion("t"), before.LastActivityAt, version+2)
		}
	})
}
