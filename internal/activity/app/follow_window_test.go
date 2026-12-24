package app

import (
	"context"
	"fmt"
	"slices"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/mochyai/mochy/internal/activity/domain"
	"github.com/mochyai/mochy/internal/kernel"
)

func seedTimedTrees(t *testing.T, s *fakeStore, n int) {
	t.Helper()
	for i := range n {
		at := t0.Add(time.Duration(i+1) * time.Second)
		tr := kernel.TreeID(fmt.Sprintf("t%02d", i))
		br := kernel.BranchID(fmt.Sprintf("b%02d", i))
		mustProject(t, s,
			domain.BranchForked{Branch: br, Owner: "o", Tree: tr, Origin: domain.OriginUser, At: at},
			say(br, 1, "user", fmt.Sprintf("msg-%02d", i), at),
		)
	}
}

// TestFollowFeedAnchoredWindowMultiClient verifies one owner reader serves
// multiple clients with different head window sizes (K=2, K=4, unpaged) using
// Subscribe + Stamps at start (no cold All for paginated clients) and
// broadcasts updates and deletions for trees outside a client's head window.
func TestFollowFeedAnchoredWindowMultiClient(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		s := newFakeStore()
		seedTimedTrees(t, s, 5) // t04 newest .. t00 oldest
		ff := NewFollowFeed(s, s, realClock{}, DefaultCoalesce)
		ctx := t.Context()

		c2 := ff.WatchWith(ctx, alice, WatchOptions{Limit: 2})
		snap2 := greeted(t, c2)
		if len(snap2.Trees) != 2 || snap2.Trees[0].Tree != "t04" || snap2.Trees[1].Tree != "t03" || snap2.NextCursor == nil {
			t.Fatalf("c2 snapshot = %+v", snap2)
		}
		if s.count("all") != 0 || s.count("stamps") != 1 || s.count("subscribe") != 1 {
			t.Fatalf("paginated start calls: all=%d stamps=%d subscribe=%d", s.count("all"), s.count("stamps"), s.count("subscribe"))
		}

		c4 := ff.WatchWith(ctx, alice, WatchOptions{Limit: 4})
		snap4 := greeted(t, c4)
		if len(snap4.Trees) != 4 || snap4.Trees[0].Tree != "t04" || snap4.Trees[3].Tree != "t01" || snap4.NextCursor == nil {
			t.Fatalf("c4 snapshot = %+v", snap4)
		}
		if s.count("all") != 0 || s.count("subscribe") != 1 || s.count("stamps") != 1 {
			t.Fatalf("second paginated client calls: all=%d subscribe=%d stamps=%d", s.count("all"), s.count("subscribe"), s.count("stamps"))
		}

		cFull := ff.Watch(ctx, alice)
		snapFull := greeted(t, cFull)
		if len(snapFull.Trees) != 5 || snapFull.NextCursor != nil {
			t.Fatalf("legacy full snapshot = %+v", snapFull)
		}

		// Update t00 (outside c2's top-2 and c4's top-4): all three receive it
		// from a single Trees read.
		mustProject(t, s, domain.TitleSet{Branch: "b00", Title: "bumped"})
		s.sigs <- Signal{Kind: SignalChanged, Trees: []kernel.TreeID{"t00"}}
		for name, ch := range map[string]<-chan Frame{"c2": c2, "c4": c4, "full": cFull} {
			ts := recv(t, ch).Trees
			if len(ts) != 1 || ts[0].Tree != "t00" || ts[0].Items[0].Title != "bumped" {
				t.Fatalf("%s update = %+v", name, ts)
			}
		}
		if s.count("trees") != 1 {
			t.Fatalf("trees reads = %d, want 1", s.count("trees"))
		}

		// Delete t00: all three receive Deleted at seen[t00]+1.
		verBefore := s.version("o", "t00")
		mustProject(t, s, domain.TreeDeleted{Tree: "t00", Owner: "o"})
		s.sigs <- Signal{Kind: SignalChanged, Trees: []kernel.TreeID{"t00"}}
		for name, ch := range map[string]<-chan Frame{"c2": c2, "c4": c4, "full": cFull} {
			ts := recv(t, ch).Trees
			if len(ts) != 1 || ts[0].Tree != "t00" || !ts[0].Deleted || ts[0].Version != verBefore+1 {
				t.Fatalf("%s delete = %+v, want deleted at %d", name, ts, verBefore+1)
			}
		}
	})
}

// hookListView wraps fakeStore so tests can inject a commit between Subscribe /
// Stamps and Page, and record exact Trees arguments during Resync.
type hookListView struct {
	*fakeStore
	mu         sync.Mutex
	onPage     func()
	treesCalls [][]kernel.TreeID
}

func (h *hookListView) Page(ctx context.Context, o kernel.OwnerID, after *domain.TreeCursor, limit int) (domain.Snapshot, error) {
	h.mu.Lock()
	fn := h.onPage
	h.onPage = nil
	h.mu.Unlock()
	if fn != nil {
		fn()
	}
	return h.fakeStore.Page(ctx, o, after, limit)
}

func (h *hookListView) Trees(ctx context.Context, o kernel.OwnerID, ts []kernel.TreeID) ([]domain.TreeView, error) {
	h.mu.Lock()
	h.treesCalls = append(h.treesCalls, slices.Clone(ts))
	h.mu.Unlock()
	return h.fakeStore.Trees(ctx, o, ts)
}

// TestFollowFeedSubscribeBeforePageOrdering verifies that a commit arriving
// after Subscribe/Stamps and before a client's Page read is delivered cleanly
// to existing and joining clients with strictly monotonic versions and no
// duplicate delta when its queued wake arrives afterward.
func TestFollowFeedSubscribeBeforePageOrdering(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		base := newFakeStore()
		seedTimedTrees(t, base, 3)
		hv := &hookListView{fakeStore: base}
		ff := NewFollowFeed(hv, hv, realClock{}, DefaultCoalesce)

		// First client joins cleanly at initial state.
		a := ff.WatchWith(t.Context(), alice, WatchOptions{Limit: 2})
		snapA := greeted(t, a)
		if snapA.Trees[0].Tree != "t02" || snapA.Trees[0].Version != 1 {
			t.Fatalf("a snapshot = %+v", snapA.Trees[0])
		}

		// Right before client B's Page runs, commit t02 -> v2 and queue its wake.
		hv.mu.Lock()
		hv.onPage = func() {
			mustProject(t, base, domain.TitleSet{Branch: "b02", Title: "mid-join"})
			base.sigs <- Signal{Kind: SignalChanged, Trees: []kernel.TreeID{"t02"}}
		}
		hv.mu.Unlock()

		b := ff.WatchWith(t.Context(), alice, WatchOptions{Limit: 2})
		snapB := greeted(t, b)
		if snapB.Trees[0].Tree != "t02" || snapB.Trees[0].Version != 2 || snapB.Trees[0].Items[0].Title != "mid-join" {
			t.Fatalf("b snapshot = %+v", snapB.Trees[0])
		}
		// Existing client A must receive t02@v2, and neither A nor B may receive
		// a duplicate t02@v2 when the queued wake is processed.
		deltaA := recv(t, a).Trees
		if len(deltaA) != 1 || deltaA[0].Tree != "t02" || deltaA[0].Version != 2 {
			t.Fatalf("a delta = %+v", deltaA)
		}
		quiet(t, a)
		quiet(t, b)

		// A later commit arrives strictly after both snapshots.
		mustProject(t, base, domain.TitleSet{Branch: "b02", Title: "after-join"})
		base.sigs <- Signal{Kind: SignalChanged, Trees: []kernel.TreeID{"t02"}}
		for name, ch := range map[string]<-chan Frame{"a": a, "b": b} {
			ts := recv(t, ch).Trees
			if len(ts) != 1 || ts[0].Version != 3 || ts[0].Items[0].Title != "after-join" {
				t.Fatalf("%s post-join delta = %+v", name, ts)
			}
		}
	})
}

// TestFollowFeedResyncReadsOnlyChangedTrees verifies Resync uses Stamps + Diff
// and calls Trees only with changed tree IDs (skipping Trees entirely when
// only deletions happened).
func TestFollowFeedResyncReadsOnlyChangedTrees(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		base := newFakeStore()
		seedTimedTrees(t, base, 4)
		hv := &hookListView{fakeStore: base}
		ff := NewFollowFeed(hv, hv, realClock{}, DefaultCoalesce)

		ch := ff.WatchWith(t.Context(), alice, WatchOptions{Limit: 2})
		greeted(t, ch)

		// Lost delete of t00 only: Resync should emit Deleted without calling Trees.
		mustProject(t, base, domain.TreeDeleted{Tree: "t00", Owner: "o"})
		base.sigs <- Signal{Kind: SignalResync}
		if p := recv(t, ch).PrefChanged; p == nil || p.Topic != PrefTopicAll {
			t.Fatalf("resync 1 pref = %+v", p)
		}
		if ts := recv(t, ch).Trees; len(ts) != 1 || ts[0].Tree != "t00" || !ts[0].Deleted {
			t.Fatalf("resync 1 trees = %+v", ts)
		}
		hv.mu.Lock()
		calls1 := len(hv.treesCalls)
		hv.mu.Unlock()
		if calls1 != 0 {
			t.Fatalf("delete-only resync called Trees %d times, want 0", calls1)
		}

		// Lost update of t01 only: Resync should call Trees with ["t01"] alone.
		mustProject(t, base, domain.TitleSet{Branch: "b01", Title: "resynced"})
		base.sigs <- Signal{Kind: SignalResync}
		if p := recv(t, ch).PrefChanged; p == nil || p.Topic != PrefTopicAll {
			t.Fatalf("resync 2 pref = %+v", p)
		}
		if ts := recv(t, ch).Trees; len(ts) != 1 || ts[0].Tree != "t01" || ts[0].Items[0].Title != "resynced" {
			t.Fatalf("resync 2 trees = %+v", ts)
		}
		hv.mu.Lock()
		calls := slices.Clone(hv.treesCalls)
		hv.mu.Unlock()
		if len(calls) != 1 || !slices.Equal(calls[0], []kernel.TreeID{"t01"}) {
			t.Fatalf("resync 2 Trees args = %v, want [[t01]]", calls)
		}
	})
}
