package app

import (
	"context"
	"maps"
	"slices"

	"github.com/mochyai/mochy/internal/activity/domain"
	"github.com/mochyai/mochy/internal/kernel"
)

// wake is a gathered burst: the trees and preference topics named, or a Resync.
type wake struct {
	trees  map[kernel.TreeID]bool
	topics map[string][]string
	resync bool
}

func (w *wake) add(sig Signal) {
	if sig.Resync {
		w.resync = true
		w.topics = nil
		return
	}
	if w.resync {
		return
	}
	for _, t := range sig.Trees {
		w.trees[t] = true
	}
	if len(sig.Topics) > 0 {
		w.topics = MergeTopicScopes(w.topics, sig.Topics)
	}
}

// run is the feed's single reader goroutine: subscribe first, seed seen via
// Stamps, greet waiting clients with their initial page, then handle joins
// and wakes in sequence. A failed read ends the feed and closes its clients.
func (s *FollowFeed) run(ctx context.Context, o kernel.OwnerID, f *ownerFeed) {
	sigs := s.subs.Subscribe(ctx, o)
	if !s.start(ctx, f) {
		return
	}
	ok := s.drainJoins(ctx, f)
	for ok {
		select {
		case <-ctx.Done():
			return
		case <-f.wakeJoin:
			ok = s.drainJoins(ctx, f)
		case sig, open := <-sigs:
			if !open {
				s.fail(f)
				return
			}
			w := wake{
				trees: map[kernel.TreeID]bool{},
			}
			w.add(sig)
			if !s.gather(ctx, sigs, &w) {
				s.fail(f)
				return
			}
			if ctx.Err() != nil {
				return
			}
			s.emitTopics(f, w)
			if w.resync || len(w.trees) > 0 {
				ok = s.reread(ctx, f, w)
			}
		}
	}
}

// gather waits the coalescing window for more wakes; it is false when the
// subscription closed.
func (s *FollowFeed) gather(ctx context.Context, sigs <-chan Signal, w *wake) bool {
	t := s.clock.NewTimer(s.coalesce)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return true
		case <-t.C():
			return true
		case sig, open := <-sigs:
			if !open {
				return false
			}
			w.add(sig)
		}
	}
}

func (s *FollowFeed) emitTopics(f *ownerFeed, w wake) {
	if _, all := w.topics[PrefTopicAll]; w.resync || all {
		s.broadcast(f, prefAll(f.owner))
		return
	}
	for _, topic := range slices.Sorted(maps.Keys(w.topics)) {
		s.broadcast(f, Frame{PrefChanged: &domain.PrefChanged{
			Owner: f.owner,
			Topic: topic,
			Paths: w.topics[topic],
		}})
	}
}

// start seeds seen with every tree's current version after Subscribe without
// loading a full snapshot.
func (s *FollowFeed) start(ctx context.Context, f *ownerFeed) bool {
	stamps, err := s.view.Stamps(ctx, f.owner)
	if err != nil {
		s.fail(f)
		return false
	}
	f.seen = make(map[kernel.TreeID]kernel.Seq, len(stamps))
	for _, st := range stamps {
		f.seen[st.Tree] = st.Version
	}
	return true
}

// drainJoins greets each waiting client one by one inside the reader goroutine
// so every client's initial page is strictly ordered before subsequent Trees
// deltas and seen stays monotonic across all clients.
func (s *FollowFeed) drainJoins(ctx context.Context, f *ownerFeed) bool {
	for {
		s.mu.Lock()
		reqs := f.waiting
		f.waiting = nil
		s.mu.Unlock()
		if len(reqs) == 0 {
			return true
		}
		for _, req := range reqs {
			s.mu.Lock()
			waiting := f.waitSet[req.ch]
			s.mu.Unlock()
			if !waiting {
				continue
			}
			if !s.greetClient(ctx, f, req) {
				return false
			}
		}
	}
}

func (s *FollowFeed) greetClient(ctx context.Context, f *ownerFeed, req joinReq) bool {
	var (
		snap domain.Snapshot
		err  error
	)
	if req.opts.Limit > 0 {
		snap, err = s.view.Page(ctx, f.owner, nil, req.opts.Limit)
	} else {
		snap, err = s.view.All(ctx, f.owner)
	}
	if err != nil {
		s.fail(f)
		return false
	}

	// Any tree whose version is already ahead of f.seen committed before its
	// wake was processed: advance f.seen and deliver it to existing active
	// clients now so the later wake will not resend the same version to the
	// newly greeted client.
	var ahead []domain.TreeView
	for _, v := range snap.Trees {
		if v.Version > f.seen[v.Tree] {
			f.seen[v.Tree] = v.Version
			ahead = append(ahead, v)
		}
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	if ctx.Err() != nil {
		return false
	}
	if len(ahead) > 0 && len(f.clients) > 0 {
		domain.SortTrees(ahead)
		s.send(f, Frame{Trees: ahead})
	}
	if !f.waitSet[req.ch] {
		return true
	}
	delete(f.waitSet, req.ch)
	f.clients[req.ch] = true
	s.sendOne(f, req.ch, Frame{Snapshot: &snap})
	s.sendOne(f, req.ch, prefAll(f.owner))
	return true
}

// reread reads the woken trees, or on Resync compares Stamps against seen and
// reads only changed trees, broadcasting updates and deletions to all active
// clients. ok is false when a read failed and the feed ended.
func (s *FollowFeed) reread(ctx context.Context, f *ownerFeed, w wake) bool {
	toRead := slices.Sorted(maps.Keys(w.trees))
	names := toRead
	if w.resync {
		stamps, err := s.view.Stamps(ctx, f.owner)
		if err != nil {
			s.fail(f)
			return false
		}
		changed, removed := domain.Diff(f.seen, stamps)
		toRead = changed
		names = slices.Compact(slices.Sorted(slices.Values(append(slices.Clone(changed), removed...))))
	}
	if len(names) == 0 {
		return true
	}
	var views []domain.TreeView
	if len(toRead) > 0 {
		var err error
		views, err = s.view.Trees(ctx, f.owner, toRead)
		if err != nil {
			s.fail(f)
			return false
		}
	}
	if ctx.Err() != nil {
		return false
	}
	if out := f.fold(names, views); len(out) > 0 {
		s.broadcast(f, Frame{Trees: out})
	}
	return true
}

// fold records the trees read for names into f.seen and returns the ones to
// send: a tree at or below f.seen is not resent; a seen tree that is gone is
// sent Deleted at seen[t]+1 so clients accept it monotonically.
func (f *ownerFeed) fold(names []kernel.TreeID, views []domain.TreeView) []domain.TreeView {
	read := make(map[kernel.TreeID]domain.TreeView, len(views))
	for _, v := range views {
		read[v.Tree] = v
	}
	var out []domain.TreeView
	for _, t := range names {
		v, ok := read[t]
		old, seen := f.seen[t]
		switch {
		case !ok && seen:
			delete(f.seen, t)
			out = append(out, domain.TreeView{Tree: t, Version: old + 1, Deleted: true, Items: []domain.ListItem{}})
		case !ok, seen && v.Version <= old:
		default:
			f.seen[t] = v.Version
			out = append(out, v)
		}
	}
	return out
}
