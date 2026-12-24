package app

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"testing/synctest"
	"time"

	"github.com/mochyai/mochy/internal/activity/domain"
	"github.com/mochyai/mochy/internal/kernel"
)

// settle lets the bubble run past the coalescing window until every
// goroutine is blocked.
func settle() {
	time.Sleep(2 * DefaultCoalesce)
	synctest.Wait()
}

// recv takes the next frame, failing when none is ready once the bubble
// settled.
func recv(t *testing.T, ch <-chan Frame) Frame {
	t.Helper()
	settle()
	select {
	case f, ok := <-ch:
		if !ok {
			t.Fatal("stream closed")
		}
		return f
	default:
		t.Fatal("no frame")
	}
	return Frame{}
}

func quiet(t *testing.T, ch <-chan Frame) {
	t.Helper()
	settle()
	select {
	case f, ok := <-ch:
		t.Fatalf("unexpected frame %+v (open %v)", f, ok)
	default:
	}
}

func closed(t *testing.T, ch <-chan Frame) {
	t.Helper()
	settle()
	select {
	case f, ok := <-ch:
		if ok {
			t.Fatalf("frame %+v on a channel that should be closed", f)
		}
	default:
		t.Fatal("channel still open")
	}
}

// greeted takes a client's first two frames: the snapshot, then
// pref-changed "*".
func greeted(t *testing.T, ch <-chan Frame) *domain.Snapshot {
	t.Helper()
	f := recv(t, ch)
	if f.Snapshot == nil {
		t.Fatalf("first frame %+v, want the snapshot", f)
	}
	if p := recv(t, ch).PrefChanged; p == nil || p.Topic != PrefTopicAll {
		t.Fatalf("second frame %+v, want pref-changed *", p)
	}
	return f.Snapshot
}

// TestFollowFeedSharesOneReader (row 40): 20 clients of one owner share one
// subscription, one snapshot read and one read of the tree the wake names;
// each gets that one tree.
func TestFollowFeedSharesOneReader(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		s := newFakeStore()
		for i := range 50 {
			mustProject(t, s, listed("o", kernel.TreeID(fmt.Sprintf("t%02d", i)), kernel.BranchID(fmt.Sprintf("b%02d", i)))...)
		}
		ff := NewFollowFeed(s, s, realClock{}, DefaultCoalesce)
		ctx := t.Context()
		var chs []<-chan Frame
		for range 20 {
			chs = append(chs, ff.Watch(ctx, alice))
		}
		for _, ch := range chs {
			if snap := greeted(t, ch); len(snap.Trees) != 50 {
				t.Fatalf("snapshot of %d trees", len(snap.Trees))
			}
		}
		mustProject(t, s, domain.TitleSet{Branch: "b07", Title: "x"})
		s.sigs <- Signal{Kind: SignalChanged, Trees: []kernel.TreeID{"t07"}}
		for _, ch := range chs {
			ts := recv(t, ch).Trees
			if len(ts) != 1 || ts[0].Tree != "t07" || len(ts[0].Items) != 1 || ts[0].Items[0].Title != "x" {
				t.Fatalf("trees %+v", ts)
			}
		}
		if n := [3]int{s.count("subscribe"), s.count("stamps"), s.count("trees")}; n != [3]int{1, 1, 1} {
			t.Fatalf("subscribe, stamps, trees = %v; want one each", n)
		}
		late := ff.Watch(ctx, alice)
		if snap := greeted(t, late); len(snap.Trees) != 50 || snap.Trees[7].Items[0].Title != "x" {
			t.Fatalf("late client snapshot %+v", snap.Trees[7])
		}
		if s.count("subscribe") != 1 || s.count("stamps") != 1 {
			t.Fatalf("late client restarted feed: subscribe=%d stamps=%d", s.count("subscribe"), s.count("stamps"))
		}
	})
}

// TestFollowFeedCoalescesBursts (row 41): a burst of 100 wakes is one
// read of the tree at its last version.
func TestFollowFeedCoalescesBursts(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		s := newFakeStore()
		mustProject(t, s, listed("o", "t", "b")...)
		ff := NewFollowFeed(s, s, realClock{}, DefaultCoalesce)
		ch := ff.Watch(t.Context(), alice)
		greeted(t, ch)
		for i := range 100 {
			mustProject(t, s, domain.TitleSet{Branch: "b", Title: fmt.Sprint(i)})
			s.sigs <- Signal{Kind: SignalChanged, Trees: []kernel.TreeID{"t"}}
		}
		ts := recv(t, ch).Trees
		if len(ts) != 1 || ts[0].Version != s.version("o", "t") || ts[0].Items[0].Title != "99" {
			t.Fatalf("trees %+v", ts)
		}
		quiet(t, ch)
		if s.count("trees") != 1 {
			t.Fatalf("%d tree reads, want 1", s.count("trees"))
		}
	})
}

// TestFollowFeedCancelClosesOneClient (row 42): cancelling a closes only
// its channel; b still gets the next change. The last client leaving ends
// the feed, and the next one subscribes again.
func TestFollowFeedCancelClosesOneClient(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		s := newFakeStore()
		mustProject(t, s, listed("o", "t", "x")...)
		ff := NewFollowFeed(s, s, realClock{}, DefaultCoalesce)
		actx, cancelA := context.WithCancel(t.Context())
		bctx, cancelB := context.WithCancel(t.Context())
		a, b := ff.Watch(actx, alice), ff.Watch(bctx, alice)
		greeted(t, a)
		greeted(t, b)
		cancelA()
		closed(t, a)
		mustProject(t, s, domain.TitleSet{Branch: "x", Title: "2"})
		s.sigs <- Signal{Kind: SignalChanged, Trees: []kernel.TreeID{"t"}}
		if ts := recv(t, b).Trees; len(ts) != 1 || ts[0].Tree != "t" {
			t.Fatalf("b trees %+v", ts)
		}
		cancelB()
		closed(t, b)
		c := ff.Watch(t.Context(), alice)
		greeted(t, c)
		if s.count("subscribe") != 2 {
			t.Fatalf("subscriptions = %d, want 2", s.count("subscribe"))
		}
	})
}

// Prefs pass through as they come; a Resync asks clients to re-read every
// preference, then re-reads the trees whose version moved.
func TestFollowFeedPrefAndResync(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		s := newFakeStore()
		mustProject(t, s, listed("o", "t", "x")...)
		ch := NewFollowFeed(s, s, realClock{}, DefaultCoalesce).Watch(t.Context(), alice)
		greeted(t, ch)
		s.sigs <- Signal{Kind: SignalPref, Topic: "agent.presets"}
		if p := recv(t, ch).PrefChanged; p == nil || p.Topic != "agent.presets" || p.Owner != "o" {
			t.Fatalf("pref %+v", p)
		}
		quiet(t, ch)
		mustProject(t, s, domain.TitleSet{Branch: "x", Title: "2"})
		s.sigs <- Signal{Kind: SignalResync}
		if p := recv(t, ch).PrefChanged; p == nil || p.Topic != PrefTopicAll {
			t.Fatalf("resync first frame %+v", p)
		}
		if ts := recv(t, ch).Trees; len(ts) != 1 || ts[0].Items[0].Title != "2" {
			t.Fatalf("resync trees %+v", ts)
		}
		s.sigs <- Signal{Kind: SignalChanged, Trees: []kernel.TreeID{"t"}}
		quiet(t, ch) // up to date: no frame
	})
}

// A failed read ends the feed and closes every client, which reconnect.
func TestFollowFeedReadErrorClosesClients(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		s := newFakeStore()
		mustProject(t, s, listed("o", "t", "x")...)
		ff := NewFollowFeed(s, s, realClock{}, DefaultCoalesce)
		a, b := ff.Watch(t.Context(), alice), ff.Watch(t.Context(), alice)
		greeted(t, a)
		greeted(t, b)
		s.mu.Lock()
		s.readErr = errors.New("db down")
		s.mu.Unlock()
		s.sigs <- Signal{Kind: SignalChanged, Trees: []kernel.TreeID{"t"}}
		closed(t, a)
		closed(t, b)
	})
}

// A client that stops reading is dropped once its buffer fills; the others
// keep their stream.
func TestFollowFeedDropsAStalledClient(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		s := newFakeStore()
		mustProject(t, s, listed("o", "t", "x")...)
		ff := NewFollowFeed(s, s, realClock{}, DefaultCoalesce)
		stalled, live := ff.Watch(t.Context(), alice), ff.Watch(t.Context(), alice)
		greeted(t, live)
		for i := range clientBuffer {
			s.sigs <- Signal{Kind: SignalPref, Topic: fmt.Sprint(i)}
			recv(t, live)
		}
		for range clientBuffer {
			<-stalled
		}
		closed(t, stalled)
		s.sigs <- Signal{Kind: SignalPref, Topic: "after"}
		if p := recv(t, live).PrefChanged; p == nil || p.Topic != "after" {
			t.Fatalf("live client after the drop: %+v", p)
		}
	})
}

// realClock is the wall clock (synctest's inside a bubble); tests of this
// layer may not import kernel/wallclock.
type realClock struct{}

func (realClock) Now() time.Time { return time.Now() }

func (realClock) NewTimer(d time.Duration) kernel.Timer { return timer{time.NewTimer(d)} }

type timer struct{ t *time.Timer }

func (t timer) C() <-chan time.Time { return t.t.C }
func (t timer) Stop() bool          { return t.t.Stop() }
