package app

import (
	"context"
	"errors"
	"time"

	"github.com/mochyai/mochy/internal/model/domain"
	"github.com/mochyai/mochy/internal/runevent"
)

func (c *call) delay(p domain.RetryPolicy, n int) time.Duration {
	if c.r.opts.Backoff != nil {
		return c.r.opts.Backoff(n)
	}
	return p.Delay(n)
}

func (c *call) resetInnerPassLocked(now time.Time) {
	c.logicalID = ""
	c.innerStarted = now
	c.slowNotified = false
}

func (c *call) initInner(saved *domain.RouteState, now time.Time) error {
	pub := c.current()
	if pub.Group == nil {
		c.inner = nil
		return nil
	}
	in := &chainLayer{
		RouteCursor: domain.RouteCursor{
			Candidates: pub.Group.Candidates,
			Owner:      c.spec.Owner,
			Failures:   c.Failures,
			Policy:     c.r.opts.System.GroupPolicy(pub.Channel),
		},
		primaryUntil: pub.Group.PrimaryUntil,
	}
	_, innerClaimed, innerRestored, err := in.bind(saved.InnerState(pub), c.innerCaller(now), c.spec.AllowSalvage, c.warmKeys)
	if err != nil {
		return err
	}
	if !innerClaimed {
		c.claimed = false
	}
	if innerRestored {
		c.hadPersistedCalls = true
	}
	c.resetInnerPassLocked(now)
	c.inner = in
	return nil
}

func (c *call) reloadInner(saved *domain.RouteState, now time.Time) error {
	pub := c.current()
	if pub.Group == nil {
		c.inner = nil
		return nil
	}
	if c.inner == nil {
		return c.initInner(saved, now)
	}
	c.inner.primaryUntil = pub.Group.PrimaryUntil
	_, changed, err := c.inner.reload(pub.Group.Candidates, c.Failures, c.r.opts.System.GroupPolicy(pub.Channel),
		saved.InnerState(pub), c.innerCaller(now), c.warmKeys)
	if err != nil {
		return err
	}
	if changed {
		c.claimed = false
	}
	c.resetInnerPassLocked(now)
	return nil
}

func (c *call) next(ctx context.Context, streaming bool) (domain.Candidate, error) {
	c.mu.Lock()
	if !c.pending && (c.inner == nil || !c.inner.pending) {
		if c.inner != nil {
			c.resetInnerPassLocked(c.r.opts.Clock.Now())
		} else {
			c.slowNotified = false
		}
	}
	if c.inner != nil && c.inner.pending {
		c.inner.pending = false
		in := c.inner
		leaf := in.current()
		pub := c.current()
		d := in.decision
		n := in.Calls
		c.mu.Unlock()
		var delay time.Duration
		if d.Verdict == domain.Retry {
			delay = c.delay(in.Policy, n)
		}
		var err error
		if streaming {
			err = c.waitInnerStreaming(ctx, pub, delay)
		} else if d.Verdict == domain.Retry {
			err = c.wait(ctx, pub.Key, delay)
		} else if c.skip.take(pub.Key) {
			err = errSkipped
		}
		if err == nil {
			return leaf, nil
		}
		// A skip between sources or a timeout while waiting (retry backoff or
		// source transition) interrupts the wait, not an untouched/unsent source.
		// Only a user skip during retry backoff needs the previous leaf.
		if d.Verdict == domain.Switch || !errors.Is(err, errSkipped) {
			return domain.Candidate{}, err
		}
		return leaf, err
	}
	c.mu.Unlock()
	pub, err := c.nextOuter(ctx)
	if err != nil || pub.Group == nil {
		return pub, err
	}
	c.mu.Lock()
	if c.inner == nil {
		if err := c.initInner(nil, c.r.opts.Clock.Now()); err != nil {
			c.mu.Unlock()
			return domain.Candidate{}, err
		}
	}
	leaf := c.inner.current()
	if !c.claimed {
		state := c.routeState()
		// Reclaiming a source must not spend the retry budget the last round
		// committed. The next successful round clears it with the output.
		if c.hadPersistedCalls {
			state = c.salvageRouteStateLocked()
		}
		c.mu.Unlock()
		c.saveRoute(ctx, state)
		return leaf, nil
	}
	c.mu.Unlock()
	return leaf, nil
}

// judgeSource updates only the active source chain. The caller publishes the
// health and route writes after releasing the call lock.
func (c *call) judgeSource(leaf domain.Candidate, f domain.Failure, now time.Time) (domain.Decision, *domain.RouteState) {
	in := c.inner
	next := domain.NextFrom(in.Candidates, in.At, in.Spent)
	d := in.Judge(f, next, now)
	// The public channel retains the failure across source changes.
	c.MergeFault(&in.RouteCursor)
	if d.Inline {
		c.media.Refuse(leaf.Channel)
	}
	if d.Verdict == domain.End {
		c.decision = d
		return d, nil
	}
	in.pending = d.Verdict == domain.Retry || d.Verdict == domain.Switch
	in.decision = d
	if d.Verdict == domain.Switch {
		in.advanceTo(next, false, now, c.warmKeys)
		state := c.routeStateLocked(c.hadPersistedCalls, false)
		return d, &state
	}
	return d, nil
}

func publicFailure(err error, class domain.FailureClass) error {
	if ce, ok := errors.AsType[*CallError](err); ok {
		cp := *ce
		cp.Status = 0
		if errors.Is(cp.Err, ErrFileUndeliverable) {
			cp.Err = ErrFileUndeliverable
		} else if cp.Kind != runevent.FailureImageUndeliverable {
			cp.Err = errors.New("deployment channel request failed")
		}
		if class != "" {
			cp.Class = class
		}
		return &cp
	}
	return err
}

func (c *call) publicCandidate(leaf domain.Candidate) domain.Candidate {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.inner != nil {
		return c.Candidates[c.At]
	}
	return leaf
}

// sourceID returns the configured source id for an aggregate leaf candidate,
// or "" when leaf is absent or already the public channel.
func (c *call) sourceID(pub, leaf domain.Candidate) string {
	if leaf.Channel == "" || leaf.Channel == pub.Channel {
		return ""
	}
	return c.r.opts.System.GroupSourceID(pub.Channel, leaf.Channel)
}
