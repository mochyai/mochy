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

func (c *call) restoreInner(saved *domain.RouteState) error {
	pub := c.Candidates[c.At]
	if pub.Group == nil {
		c.inner = nil
		return nil
	}
	in := &domain.RouteCursor{Candidates: pub.Group.Candidates, Failures: c.Failures, Policy: c.r.opts.System.GroupPolicy(pub.Channel)}
	var state *domain.RouteState
	if saved != nil && !saved.Switch && pub.Matches(saved.Channel) && saved.Inner != nil && saved.Inner.Model == pub.Group.Model {
		state = &domain.RouteState{Model: saved.Model, Run: saved.Run, Admit: saved.Admit, Channel: saved.Inner.Channel, Failed: saved.Inner.Failed}
	}
	start, err := domain.StartChain(pub.Group.Candidates, state, domain.Caller{Model: c.model, Run: c.spec.Run, Admit: c.spec.Admit})
	if err != nil {
		return err
	}
	in.At, in.Spent = start.At, start.Failed
	if state == nil || !in.Candidates[in.At].Matches(state.Channel) {
		c.claimed = false
	}
	now := c.r.opts.Clock.Now()
	in.Enter(now, false)
	if c.spec.AllowSalvage && c.spec.Run != "" && saved != nil && saved.Run == c.spec.Run && !saved.Switch && pub.Matches(saved.Channel) &&
		saved.Inner != nil && saved.Inner.Model == pub.Group.Model &&
		in.Candidates[in.At].Matches(saved.Inner.Channel) && saved.Inner.Calls > 0 {
		in.Calls = saved.Inner.Calls
		c.hadPersistedCalls = true
	}
	c.logicalID = ""
	c.innerStarted = now
	c.slowNotified = false
	c.inner = in
	return nil
}

func (c *call) next(ctx context.Context, streaming bool) (domain.Candidate, error) {
	c.mu.Lock()
	if !c.pending && !c.innerPending {
		c.slowNotified = false
		if c.inner != nil {
			c.logicalID = ""
			c.innerStarted = c.r.opts.Clock.Now()
		}
	}
	if c.innerPending {
		c.innerPending = false
		in := c.inner
		leaf := in.Candidates[in.At]
		pub := c.Candidates[c.At]
		d := c.innerDecision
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
		if err := c.restoreInner(nil); err != nil {
			c.mu.Unlock()
			return domain.Candidate{}, err
		}
	}
	leaf := c.inner.Candidates[c.inner.At]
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
	c.HadFailure = c.HadFailure || in.HadFailure
	if d.Inline {
		c.media.Refuse(leaf.Channel)
	}
	if d.Verdict == domain.End {
		c.verdict = d
		return d, nil
	}
	c.innerPending = d.Verdict == domain.Retry || d.Verdict == domain.Switch
	c.innerDecision = d
	if d.Verdict == domain.Switch {
		in.At = next
		in.Enter(now, false)
		state := c.routeState()
		if c.hadPersistedCalls {
			state.Calls = c.Calls
		}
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
