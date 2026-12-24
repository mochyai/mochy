package app

import (
	"testing"
	"testing/synctest"

	"github.com/mochyai/mochy/internal/activity/domain"
	"github.com/mochyai/mochy/internal/kernel"
)

// A wake that never arrives (lost, or merged away) is caught by the next
// Resync: it compares every tree's version with the ones the feed has
// seen, sends the moved and the new trees whole, the gone ones deleted,
// and leaves the rest alone.
func TestFollowFeedResyncCatchesALostWake(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		s := newFakeStore()
		mustProject(t, s, facts(listed("o", "a", "x"), listed("o", "b", "y"), listed("o", "c", "z"))...)
		ch := NewFollowFeed(s, s, realClock{}, DefaultCoalesce).Watch(t.Context(), alice)
		greeted(t, ch)
		// Three commits whose wakes are lost: a moves, c goes, d is new.
		mustProject(t, s, domain.TitleSet{Branch: "x", Title: "moved"})
		mustProject(t, s, domain.TreeDeleted{Tree: "c", Owner: "o"})
		mustProject(t, s, listed("o", "d", "w")...)
		quiet(t, ch)
		s.sigs <- Signal{Kind: SignalResync}
		if p := recv(t, ch).PrefChanged; p == nil || p.Topic != PrefTopicAll {
			t.Fatalf("resync first frame %+v", p)
		}
		ts := recv(t, ch).Trees
		got := map[kernel.TreeID]domain.TreeView{}
		for _, v := range ts {
			got[v.Tree] = v
		}
		if len(ts) != 3 || got["a"].Items[0].Title != "moved" || !got["c"].Deleted || len(got["d"].Items) != 1 {
			t.Fatalf("resync trees %+v", ts)
		}
		s.sigs <- Signal{Kind: SignalResync}
		if p := recv(t, ch).PrefChanged; p == nil {
			t.Fatal("second resync sent no pref-changed")
		}
		quiet(t, ch) // nothing moved since
	})
}

// A deleted tree goes as deleted on its wake, at a version past the one the
// device has (a client takes only a newer version of a tree); a tree whose
// last listed entry left goes empty, and comes back whole when an entry
// lists again.
func TestFollowFeedDeletedAndEmptiedTrees(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		s := newFakeStore()
		mustProject(t, s, facts(listed("o", "gone", "g"), listed("o", "t", "x"))...)
		ch := NewFollowFeed(s, s, realClock{}, DefaultCoalesce).Watch(t.Context(), alice)
		var had kernel.Seq
		for _, v := range greeted(t, ch).Trees {
			if v.Tree == "gone" {
				had = v.Version
			}
		}
		mustProject(t, s, domain.TreeDeleted{Tree: "gone", Owner: "o"})
		s.sigs <- Signal{Kind: SignalChanged, Trees: []kernel.TreeID{"gone"}}
		if ts := recv(t, ch).Trees; len(ts) != 1 || !ts[0].Deleted || ts[0].Tree != "gone" || ts[0].Version <= had {
			t.Fatalf("deleted trees %+v, the device had version %d", ts, had)
		}
		mustProject(t, s, fork("o", "t", "y", domain.OriginUser), domain.BranchDeleted{Branch: "x"})
		s.sigs <- Signal{Kind: SignalChanged, Trees: []kernel.TreeID{"t"}}
		if ts := recv(t, ch).Trees; len(ts) != 1 || ts[0].Deleted || len(ts[0].Items) != 0 {
			t.Fatalf("emptied trees %+v", ts)
		}
		mustProject(t, s, say("y", 1, "user", "back", t0))
		s.sigs <- Signal{Kind: SignalChanged, Trees: []kernel.TreeID{"t"}}
		if ts := recv(t, ch).Trees; len(ts) != 1 || len(ts[0].Items) != 1 || ts[0].Items[0].Branch != "y" {
			t.Fatalf("relisted trees %+v", ts)
		}
	})
}

// A wake for a tree the reader already has at that version sends nothing,
// so a version taken before an earlier one committed is never skipped:
// the reread after each wake sees the tree as committed.
func TestFollowFeedWakeAtSeenVersionSendsNothing(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		s := newFakeStore()
		mustProject(t, s, listed("o", "t", "x")...)
		ch := NewFollowFeed(s, s, realClock{}, DefaultCoalesce).Watch(t.Context(), alice)
		greeted(t, ch)
		s.sigs <- Signal{Kind: SignalChanged, Trees: []kernel.TreeID{"t", "unknown"}}
		quiet(t, ch)
	})
}
