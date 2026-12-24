package app

import (
	"errors"
	"testing"
	"testing/synctest"

	"github.com/mochyai/mochy/internal/kernel"
)

func (s *fakeStore) failReads(err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.readErr = err
}

// A feed whose read failed has no wake left to retry on, so it ends and
// closes its clients; the client that reconnects starts a new feed and is
// greeted with the store's current snapshot. This holds for each of the
// feed's reads: the first snapshot, the trees a wake names, and the stamps a
// Resync compares.
func TestFollowFeedFailedReadEndsFeedAndReconnectIsGreeted(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		// fail runs with the feed up and the store failing; it must leave the
		// first client's channel closed.
		fail func(t *testing.T, s *fakeStore, ch <-chan Frame)
		// failFirst makes the store fail before the first client connects.
		failFirst bool
	}{
		{name: "first snapshot", failFirst: true, fail: func(t *testing.T, _ *fakeStore, ch <-chan Frame) { closed(t, ch) }},
		{name: "trees of a wake", fail: func(t *testing.T, s *fakeStore, ch <-chan Frame) {
			s.sigs <- Signal{Kind: SignalChanged, Trees: []kernel.TreeID{"t"}}
			closed(t, ch)
		}},
		{name: "stamps of a resync", fail: func(t *testing.T, s *fakeStore, ch <-chan Frame) {
			s.sigs <- Signal{Kind: SignalResync}
			if p := recv(t, ch).PrefChanged; p == nil || p.Topic != PrefTopicAll {
				t.Fatalf("resync first frame %+v", p)
			}
			closed(t, ch)
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				s := newFakeStore()
				mustProject(t, s, listed("o", "t", "x")...)
				ff := NewFollowFeed(s, s, realClock{}, DefaultCoalesce)
				if tt.failFirst {
					s.failReads(errors.New("db down"))
				}
				first := ff.Watch(t.Context(), alice)
				if !tt.failFirst {
					greeted(t, first)
					s.failReads(errors.New("db down"))
				}
				tt.fail(t, s, first)

				s.failReads(nil)
				again := ff.Watch(t.Context(), alice)
				if snap := greeted(t, again); len(snap.Trees) != 1 || snap.Trees[0].Tree != "t" {
					t.Fatalf("reconnect snapshot %+v, want tree t", snap)
				}
			})
		})
	}
}
