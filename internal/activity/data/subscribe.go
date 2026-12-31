package data

import (
	"context"
	"encoding/json"
	"slices"
	"sync"

	"github.com/mochyai/mochy/internal/activity/app"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/store"
)

// subHub routes one shared store.Hints subscription across active owners so
// each hint is decoded once and delivered only to the matching owner's
// subscribers (O(1) per hint instead of O(N_owners * E)).
type subHub struct {
	mu     sync.Mutex
	subs   map[kernel.OwnerID]map[*ownerSub]struct{}
	count  int
	stop   context.CancelFunc
	closed chan struct{}
}

type ownerSub struct {
	owner kernel.OwnerID
	hub   *subHub
	out   chan app.Signal
	wake  chan struct{}

	mu   sync.Mutex
	next app.Signal
	has  bool
}

func (sub *ownerSub) push(sig app.Signal) {
	sub.mu.Lock()
	sub.next, sub.has = merge(sub.next, sub.has, sig), true
	sub.mu.Unlock()
	select {
	case sub.wake <- struct{}{}:
	default:
	}
}

func (sub *ownerSub) take() (app.Signal, bool) {
	sub.mu.Lock()
	defer sub.mu.Unlock()
	if !sub.has {
		return app.Signal{}, false
	}
	sig := sub.next
	sub.next, sub.has = app.Signal{}, false
	return sig, true
}

// Subscribe turns the tree and pref Hints of owner o into Signals. One
// signal waits at a time; later ones merge into it: tree IDs and pref topics
// merge independently without degrading into Resync, PrefTopicAll collapses
// Topics to ["*"], and any Resync supersedes everything. The channel closes
// when ctx ends or the store subscription does. activity/app's FollowFeed
// calls it once per owner, so every client of an owner shares this
// subscription, and all owners share one underlying hint-bus subscription.
func (s *Store) Subscribe(ctx context.Context, o kernel.OwnerID) <-chan app.Signal {
	out := make(chan app.Signal)
	if ctx.Err() != nil {
		close(out)
		return out
	}
	sub := &ownerSub{
		owner: o,
		out:   out,
		wake:  make(chan struct{}, 1),
	}
	hub := s.addSub(sub)
	sub.hub = hub
	go s.deliverSub(ctx, sub)
	return out
}

func (s *Store) addSub(sub *ownerSub) *subHub {
	s.subMu.Lock()
	defer s.subMu.Unlock()
	h := s.hub
	if h == nil {
		hubCtx, cancel := context.WithCancel(context.Background())
		h = &subHub{
			subs:   make(map[kernel.OwnerID]map[*ownerSub]struct{}),
			stop:   cancel,
			closed: make(chan struct{}),
		}
		s.hub = h
		hints := s.db.Hints().Subscribe(hubCtx, TreeTopic, kernel.PrefTopic)
		go s.runSubHub(h, hints)
	}
	h.mu.Lock()
	set := h.subs[sub.owner]
	if set == nil {
		set = make(map[*ownerSub]struct{})
		h.subs[sub.owner] = set
	}
	set[sub] = struct{}{}
	h.count++
	h.mu.Unlock()
	return h
}

func (s *Store) removeSub(sub *ownerSub) {
	s.subMu.Lock()
	defer s.subMu.Unlock()
	h := sub.hub
	if h == nil {
		return
	}
	h.mu.Lock()
	if set := h.subs[sub.owner]; set != nil {
		if _, ok := set[sub]; ok {
			delete(set, sub)
			h.count--
			if len(set) == 0 {
				delete(h.subs, sub.owner)
			}
		}
	}
	empty := h.count == 0
	h.mu.Unlock()
	if empty && s.hub == h {
		s.hub = nil
		h.stop()
	}
}

func (s *Store) runSubHub(h *subHub, hints <-chan store.Hint) {
	defer func() {
		s.subMu.Lock()
		if s.hub == h {
			s.hub = nil
		}
		s.subMu.Unlock()
		h.stop()
		close(h.closed)
	}()
	for hint := range hints {
		owner, sig, broadcast, ok := decodeHint(hint)
		if !ok {
			continue
		}
		h.mu.Lock()
		if broadcast {
			for _, set := range h.subs {
				for sub := range set {
					sub.push(sig)
				}
			}
		} else {
			for sub := range h.subs[owner] {
				sub.push(sig)
			}
		}
		h.mu.Unlock()
	}
}

func (s *Store) deliverSub(ctx context.Context, sub *ownerSub) {
	defer func() {
		s.removeSub(sub)
		close(sub.out)
	}()
	var (
		next app.Signal
		has  bool
	)
	for {
		if !has {
			next, has = sub.take()
		}
		send := sub.out
		if !has {
			send = nil
		}
		select {
		case <-ctx.Done():
			return
		case <-sub.hub.closed:
			return
		case <-sub.wake:
			if sig, ok := sub.take(); ok {
				next, has = merge(next, has, sig), true
			}
		case send <- next:
			has = false
		}
	}
}

func decodeHint(h store.Hint) (owner kernel.OwnerID, sig app.Signal, broadcast, ok bool) {
	switch {
	case h.IsResync():
		return "", app.Signal{Resync: true}, true, true
	case h.Topic == TreeTopic:
		var th treeHint
		if json.Unmarshal(h.Payload, &th) != nil || th.Owner == "" {
			return "", app.Signal{}, false, false
		}
		return th.Owner, app.Signal{Trees: []kernel.TreeID{th.Tree}}, false, true
	case h.Topic == kernel.PrefTopic:
		ph, err := kernel.DecodePrefHint(h.Payload)
		if err != nil || ph.Owner == "" {
			return "", app.Signal{}, false, false
		}
		return ph.Owner, app.Signal{Topics: []string{ph.Topic}}, false, true
	}
	return "", app.Signal{}, false, false
}

func merge(cur app.Signal, has bool, sig app.Signal) app.Signal {
	if sig.Resync || (has && cur.Resync) {
		return app.Signal{Resync: true}
	}
	if !has {
		cur = app.Signal{}
	}
	for _, t := range sig.Trees {
		if !slices.Contains(cur.Trees, t) {
			cur.Trees = append(cur.Trees, t)
		}
	}
	cur.Topics = mergeTopics(cur.Topics, sig.Topics)
	return cur
}

func mergeTopics(cur, add []string) []string {
	if len(add) == 0 {
		return cur
	}
	if slices.Contains(cur, app.PrefTopicAll) {
		if len(cur) == 1 {
			return cur
		}
		return []string{app.PrefTopicAll}
	}
	for _, topic := range add {
		if topic == app.PrefTopicAll {
			return []string{app.PrefTopicAll}
		}
		if !slices.Contains(cur, topic) {
			cur = append(cur, topic)
		}
	}
	return cur
}
