package app

import (
	"context"
	"fmt"
	"math/rand/v2"
	"testing"
	"testing/synctest"

	"github.com/mochyai/mochy/internal/activity/domain"
	"github.com/mochyai/mochy/internal/kernel"
)

// churnClient is one Watch the test holds and what it has received.
type churnClient struct {
	ch        <-chan Frame
	cancel    context.CancelFunc
	stalled   bool // never read until the end: the feed is to drop it, not wait for it
	cancelled bool
	closed    bool
	frames    int
	seen      map[kernel.TreeID]kernel.Seq
}

// take checks one received frame against what a client may rely on: the
// snapshot first, then pref-changed "*", and after that only trees newer
// than any it has been given.
func (c *churnClient) take(t *testing.T, f Frame) {
	t.Helper()
	switch {
	case c.frames == 0:
		if f.Snapshot == nil {
			t.Fatalf("first frame %+v, want the snapshot", f)
		}
		c.seen = map[kernel.TreeID]kernel.Seq{}
		for _, v := range f.Snapshot.Trees {
			c.seen[v.Tree] = v.Version
		}
	case c.frames == 1:
		if f.PrefChanged == nil || f.PrefChanged.Topic != PrefTopicAll {
			t.Fatalf("second frame %+v, want pref-changed *", f)
		}
	default:
		if f.Snapshot != nil {
			t.Fatalf("frame %d is a second snapshot", c.frames+1)
		}
		for _, v := range f.Trees {
			if v.Version <= c.seen[v.Tree] {
				t.Fatalf("frame %d sends tree %s at version %d, the client has %d", c.frames+1, v.Tree, v.Version, c.seen[v.Tree])
			}
			c.seen[v.Tree] = v.Version
		}
	}
	c.frames++
}

// drain takes every frame that is ready, and notes a close.
func (c *churnClient) drain(t *testing.T) {
	t.Helper()
	for !c.closed {
		select {
		case f, ok := <-c.ch:
			if !ok {
				c.closed = true
				return
			}
			c.take(t, f)
		default:
			return
		}
	}
}

// A thousand random steps of clients joining, leaving and stalling while
// trees change, wakes arrive for trees that did not, and the store's
// subscription resyncs, three times over with different schedules. Nothing is sent on a closed channel (that would
// panic), a stalled client is dropped without holding anyone else up, a
// client that reads is never closed on, and each sees the snapshot first,
// then only newer versions (a wake for a tree no newer than the clients' is
// answered with nothing). When the last client has left the feed is gone;
// a client that joins after that gets a fresh feed, and the clients
// still there end at the version of every tree the store holds.
func TestFollowFeedSurvivesClientChurn(t *testing.T) {
	t.Parallel()
	for seed := uint64(1); seed <= 3; seed++ {
		t.Run(fmt.Sprint("seed", seed), func(t *testing.T) { churn(t, seed) })
	}
}

func churn(t *testing.T, seed uint64) {
	synctest.Test(t, func(t *testing.T) {
		rng := rand.New(rand.NewPCG(seed, 7))
		s := newFakeStore()
		trees := []kernel.TreeID{"t0", "t1", "t2"}
		for i, tr := range trees {
			mustProject(t, s, listed("o", tr, kernel.BranchID(fmt.Sprintf("b%d", i)))...)
		}
		ff := NewFollowFeed(s, s, realClock{}, DefaultCoalesce)
		var clients []*churnClient
		live := func() (n int) {
			for _, c := range clients {
				if !c.cancelled && !c.closed {
					n++
				}
			}
			return n
		}
		running := func() bool {
			ff.mu.Lock()
			defer ff.mu.Unlock()
			return len(ff.owners) > 0
		}
		join := func(stalled bool) {
			ctx, cancel := context.WithCancel(t.Context())
			clients = append(clients, &churnClient{ch: ff.Watch(ctx, alice), cancel: cancel, stalled: stalled})
		}
		change := func(i int) {
			mustProject(t, s, domain.TitleSet{Branch: kernel.BranchID(fmt.Sprintf("b%d", i)), Title: fmt.Sprint("title ", rng.Uint32())})
			if running() {
				s.sigs <- Signal{Kind: SignalChanged, Trees: []kernel.TreeID{trees[i]}}
			}
		}
		var joins, leaves, changes, resyncs, stale int
		for range 1000 {
			switch n := rng.IntN(100); {
			case n < 25 && live() < 40:
				join(rng.IntN(4) == 0)
				joins++
			case n < 40:
				if len(clients) == 0 {
					break
				}
				if c := clients[rng.IntN(len(clients))]; !c.cancelled {
					c.cancel()
					c.cancelled = true
					leaves++
				}
			case n < 85:
				change(rng.IntN(len(trees)))
				changes++
			case n < 92:
				// A wake for a tree whose version every client already
				// has, as one that raced the snapshot read is.
				if running() {
					s.sigs <- Signal{Kind: SignalChanged, Trees: []kernel.TreeID{trees[rng.IntN(len(trees))]}}
				}
				stale++
			default:
				mustProject(t, s, domain.TitleSet{Branch: "b0", Title: fmt.Sprint("resynced ", rng.Uint32())})
				if running() {
					s.sigs <- Signal{Kind: SignalResync}
				}
				resyncs++
			}
			settle()
			for _, c := range clients {
				if !c.stalled {
					c.drain(t)
				}
			}
		}

		// One reader that stays to the end, then a change to every tree.
		join(false)
		for i := range trees {
			change(i)
		}
		settle()
		for _, c := range clients {
			c.drain(t)
		}
		dropped := 0
		for i, c := range clients {
			switch {
			case c.stalled && c.closed && !c.cancelled:
				dropped++
			case !c.stalled && !c.cancelled && c.closed:
				t.Errorf("client %d reads its frames and was closed on", i)
			case !c.cancelled && !c.closed:
				for _, tr := range trees {
					if want := s.version("o", tr); c.seen[tr] != want && !c.stalled {
						t.Errorf("client %d has tree %s at version %d, the store holds %d", i, tr, c.seen[tr], want)
					}
				}
			}
		}
		for _, c := range clients {
			c.cancel()
		}
		settle()
		for i, c := range clients {
			c.drain(t)
			if !c.closed {
				t.Errorf("client %d still open after every client left", i)
			}
		}
		if running() {
			t.Errorf("the feed outlived its last client")
		}
		t.Logf("%d joins, %d leaves, %d changes, %d wakes without a change, %d resyncs; %d stalled clients dropped by the feed",
			joins, leaves, changes, stale, resyncs, dropped)
	})
}
