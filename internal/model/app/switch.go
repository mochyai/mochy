package app

import (
	"context"
	"errors"
	"slices"
	"sync"

	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/model/domain"
	"github.com/mochyai/mochy/internal/store"
)

// skip carries the user's latest switch-now: from the channel they saw the
// call on (a client key, "" for any) to a provider's channel (a client
// key, "" for the next). One signal is pending at most.
type skip struct {
	ch       chan struct{}
	mu       sync.Mutex
	from, to string
}

func newSkip() *skip { return &skip{ch: make(chan struct{}, 1)} }

func (k *skip) request(from, to string) {
	k.mu.Lock()
	k.from, k.to = from, to
	k.mu.Unlock()
	k.signal()
}

func (k *skip) signal() {
	select {
	case k.ch <- struct{}{}:
	default:
	}
}

// applies reports whether the latest request is for the channel of key: a
// request made from a channel the call already left is dropped, so a
// second click cannot cancel the channel the first one moved to.
func (k *skip) applies(key string) bool {
	k.mu.Lock()
	defer k.mu.Unlock()
	return k.from == "" || k.from == key
}

func (k *skip) target() string {
	k.mu.Lock()
	defer k.mu.Unlock()
	return k.to
}

// take consumes a pending signal and reports whether it applies to key; ""
// only drains it.
func (k *skip) take(key string) bool {
	select {
	case <-k.ch:
		return key != "" && k.applies(key)
	default:
		return false
	}
}

// watch is the context of one attempt on key: a switch the user asks for
// from it while the attempt runs ends it. end stops watching and reports
// whether the user did; a request the watch takes after the end is left
// for whatever reads next.
func (k *skip) watch(ctx context.Context, key string) (context.Context, func() bool) {
	ctx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	watchDone := make(chan struct{})
	var mu sync.Mutex
	var ended, skipped bool
	go func() {
		defer close(watchDone)
		for {
			select {
			case <-k.ch:
				mu.Lock()
				if ended {
					mu.Unlock()
					k.signal()
					return
				}
				if !k.applies(key) {
					mu.Unlock()
					continue
				}
				skipped = true
				mu.Unlock()
				cancel()
			case <-done:
			case <-ctx.Done():
			}
			return
		}
	}()
	return ctx, func() bool {
		mu.Lock()
		if !ended {
			ended = true
			close(done)
			cancel()
		}
		mu.Unlock()
		<-watchDone
		mu.Lock()
		s := skipped
		mu.Unlock()
		return s
	}
}

// liveCalls are the bound calls of this process by branch, the latest
// Bind of each.
type liveCalls struct {
	mu    sync.Mutex
	calls map[kernel.BranchID]*call
}

// add registers c for its branch and returns its release; a call outside a
// branch is not registered.
func (l *liveCalls) add(spec CallSpec, c *call) func() {
	if spec.Branch == "" {
		return func() {}
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.calls == nil {
		l.calls = map[kernel.BranchID]*call{}
	}
	l.calls[spec.Branch] = c
	return func() {
		l.mu.Lock()
		defer l.mu.Unlock()
		if l.calls[spec.Branch] == c {
			delete(l.calls, spec.Branch)
		}
	}
}

func (l *liveCalls) get(b kernel.BranchID) *call {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.calls[b]
}

// SwitchNow asks the owner's call on branch, a call of model, to stop
// retrying its channel and switch, wherever it runs: to the provider of
// client key to, or to the next channel when to is "". It cuts the wait
// before a retry and a call in flight short. from is the client key of the
// channel the user saw the call on: a call already off it drops the
// request; "" applies to any. A provider with no channel for the model is
// domain.ErrUnknownChannel. A call this process does not hold gets the
// request through the store's Hints (old channel_skip): lost, it only
// loses its haste, as the retries go on; with no call anywhere it reaches
// none.
func (r *Router) SwitchNow(ctx context.Context, owner kernel.OwnerID, branch kernel.BranchID, model domain.ModelID,
	from, to string) error {
	if c := r.live.get(branch); c != nil {
		if c.spec.Owner != owner {
			return nil
		}
		if to != "" {
			c.mu.Lock()
			ok := slices.ContainsFunc(c.Candidates, func(cd domain.Candidate) bool { return cd.Key == to })
			c.mu.Unlock()
			if !ok {
				return domain.ErrUnknownChannel
			}
			if r.opts.System.HasChannel(domain.ChannelID(to)) {
				allowed, err := r.opts.System.Allows(ctx, owner, to)
				if err != nil {
					return err
				}
				if !allowed {
					return domain.ErrUnknownChannel
				}
			}
		}
		c.skip.request(from, to)
		return nil
	}
	route, _, _, _, _, err := r.resolve(ctx, owner, model, "", "", false)
	if err != nil && !errors.Is(err, domain.ErrNoCandidate) && !errors.Is(err, domain.ErrNoReadyCandidate) {
		return err
	}
	h := SwitchHint{Owner: owner, Branch: branch}
	if to != "" {
		i := slices.IndexFunc(route.Candidates, func(cd domain.Candidate) bool { return cd.Key == to })
		if i < 0 {
			return domain.ErrUnknownChannel
		}
		h.To = route.Candidates[i].Channel
	}
	if from != "" {
		hops := route.Hops
		var unavailable *domain.NoReadyError
		if errors.As(err, &unavailable) {
			hops = unavailable.Hops
		}
		for _, hop := range hops {
			if hop.Key == from {
				h.From = hop.Channel
			}
		}
		if h.From == "" {
			// No channel of the model has that key: no call is on it.
			return nil
		}
	}
	return r.states.PublishSwitch(ctx, h)
}

// WatchSwitches subscribes, before it returns, to the switch-nows other
// processes publish (SwitchNow) and hands each to this process's call on
// its branch, until ctx ends. The holder checks the caller owns the call,
// including when both owners use the same deployment channels.
// A channel the call has no candidate of is the next one for to
// and drops the request for from.
func (r *Router) WatchSwitches(ctx context.Context) {
	hints := r.states.Switches(ctx)
	go func() {
		for h := range hints {
			c := r.live.get(h.Branch)
			if c == nil || c.spec.Owner != h.Owner {
				continue
			}
			from, ok := c.keyOf(h.From)
			if h.From != "" && !ok {
				continue
			}
			to, _ := c.keyOf(h.To)
			c.skip.request(from, to)
		}
	}()
}

// keyOf is the client key of the call's candidate on channel id.
func (c *call) keyOf(id domain.ChannelID) (string, bool) {
	if id == "" {
		return "", false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	i := slices.IndexFunc(c.Candidates, func(cd domain.Candidate) bool { return cd.Channel == id })
	if i < 0 {
		return "", false
	}
	return c.Candidates[i].Key, true
}

// ContinueIn records where a continue admitted under admit on the owner's
// branch starts, in its admission transaction after it claimed the branch. Switching by hand, a plain
// continue stays on the branch's channel, the user's choice; a switch
// starts past it and the channels its chain spent, or on the provider of
// client key target (domain.RouteState.Switched). A switch with nothing
// recorded starts on target, or from the top. A continue switching by
// itself and not switching records nothing: it starts from the top. The
// same admit again records nothing more.
func (r *Router) ContinueIn(ctx context.Context, tx store.Tx, owner kernel.OwnerID, branch kernel.BranchID, admit string,
	switchChannel bool, target string) error {
	s, manual, err := r.states.RouteIn(ctx, tx, owner, branch)
	if err != nil || s != nil && s.Admit == admit || !switchChannel && !manual {
		return err
	}
	var next *domain.RouteState
	switch {
	case switchChannel && s == nil && target == "":
		return nil
	case switchChannel && s == nil:
		next = (&domain.RouteState{}).Switched(admit, target)
	case switchChannel:
		next = s.Switched(admit, target)
	case s == nil:
		return nil
	default:
		cp := *s
		cp.Admit, cp.Chosen = admit, true
		next = &cp
	}
	return r.states.SaveRouteIn(ctx, tx, owner, branch, *next)
}
