package app

import (
	"context"
	"errors"
	"maps"
	"slices"
	"time"

	"github.com/mochyai/mochy/internal/llm"
	"github.com/mochyai/mochy/internal/model/domain"
)

func sameChannel(r domain.ChannelRef, c domain.Candidate) bool {
	return c.Matches(r)
}

func (c *call) isNonPrimaryLocked() bool {
	return c.At > 0 || c.higherHopSkipped
}

// place starts the chain on the candidates from state s: Bind's recorded
// one, or a later round's own chain. Caller holds mu, or owns the call alone.
func (c *call) place(s *domain.RouteState) (domain.Start, error) {
	st, err := domain.StartChain(c.Candidates, s, domain.Caller{Run: c.spec.Run, Admit: c.spec.Admit, Model: c.model,
		Manual: c.Manual, Now: c.r.opts.Clock.Now()})
	if err != nil {
		return domain.Start{}, err
	}
	c.At, c.Spent, c.Chosen = st.At, st.Failed, st.Chosen
	if c.Failures == nil {
		c.Failures = map[string]time.Time{}
	}
	return st, nil
}

// Entering a new public candidate also clears its last user-facing error and
// path failure memory.
func (c *call) enter(now time.Time) {
	c.RouteCursor.Enter(now, !c.warmLocked(c.Candidates[c.At], now))
	c.lastErr = nil
	c.lastPath = ""
	c.slowNotified = false
	c.quiet = false
	c.retryBudget = 0
	c.awaitingReconnect = false
	c.innerUpstreamFail = false
}

func (c *call) isAwaitingReconnect() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.awaitingReconnect
}

// next is the candidate of this attempt: the same one after a retry, which
// waits out its backoff first; the one a switch moved to; or, for a round
// after the first, the current one again unless it can no longer serve.
func (c *call) nextOuter(ctx context.Context) (domain.Candidate, error) {
	c.mu.Lock()
	if c.pending {
		c.pending = false
		cand, wait := c.Candidates[c.At], c.Calls > 0
		c.mu.Unlock()
		if wait {
			return cand, c.before(ctx, cand)
		}
		return cand, nil
	}
	fresh := c.fresh
	c.fresh = false
	c.mu.Unlock()
	if !fresh {
		if err := c.reload(ctx); err != nil {
			return domain.Candidate{}, err
		}
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.Candidates[c.At], nil
}

// reload resolves the route again for a round after the first, so a
// channel disabled meanwhile applies at once (D-model-app-28), and places
// the round on the chain.
func (c *call) reload(ctx context.Context) error {
	route, in, _, bundle, acc, err := c.r.resolve(ctx, c.spec.Owner, c.model, "", c.spec.Thinking, c.spec.Search != nil)
	err = searchRouteErr(c.spec, in, err)
	if errors.Is(err, domain.ErrNoCandidate) || errors.Is(err, domain.ErrNoReadyCandidate) {
		return noChannel(err)
	}
	if err != nil {
		return err
	}
	c.mu.Lock()
	if in.Model != nil {
		c.caps = in.Model.EffectiveCapabilities(bundle)
		c.modelKey = in.Model.ClientKey()
	}
	prev := c.Candidates[c.At]
	st := c.routeState()
	c.Candidates, c.Manual, c.Failures = route.Candidates, in.Manual, in.Failures
	c.higherHopSkipped = higherHopSkipped(route.Hops)
	placed, err := c.place(&st)
	if err != nil {
		c.mu.Unlock()
		var goneErr *domain.ChannelGoneError
		if errors.As(err, &goneErr) && c.r.opts.System.ChannelHidden(acc, goneErr.Channel.ID) {
			return noChannel(domain.ErrNoCandidate)
		}
		return startError(err)
	}
	var fb *Fallback
	if !sameChannel(prev.Ref(), c.Candidates[c.At]) {
		c.claimed = false
		c.servedAt = time.Time{}
		c.savedServedAt = time.Time{}
		c.warmAt = time.Time{}
		c.savedWarmAt = time.Time{}
		if placed.Gone != nil && !c.r.opts.System.ChannelHidden(acc, placed.Gone.ID) {
			fb = &Fallback{From: *placed.Gone, To: c.Candidates[c.At].Ref(), Reason: domain.ReasonChannelUnavailable,
				Attempt: c.At, Err: &domain.ChannelGoneError{Channel: *placed.Gone}}
		}
	}
	c.enter(c.r.opts.Clock.Now())
	err = c.restoreInner(&st)
	c.mu.Unlock()
	if fb != nil {
		c.notifySwitch(*fb)
	}
	return err
}

// before announces a retry on cand and waits out its backoff; a switch the
// user asks for from this channel during the wait ends it with errSkipped.
// Ordinary retries in a quiet mode (suspect probing, cold start, or refusal
// fast-fail) skip the retry notice so the client does not flash transient
// errors before moving on.
func (c *call) before(ctx context.Context, cand domain.Candidate) error {
	c.mu.Lock()
	phase := ""
	reason := RetryRequestFailed
	delay := c.delay(c.Policy, c.Calls)
	silent := c.quiet && !c.machineRetry
	if c.machineRetry {
		reason = RetryMachineDisconnected
		phase = "waiting"
		delay = 0
		c.machineRetry = false
		c.machineRecovering = true
		c.awaitingReconnect = true
	}
	maxRetries := c.retryBudget
	if maxRetries == 0 {
		maxRetries = c.Budget
	}
	r := Retry{Reason: reason, Phase: phase, Attempt: c.Calls, MaxRetries: maxRetries, Channel: cand.Ref(),
		Switchable: c.switchableLocked(), Err: c.lastErr, Delay: delay}
	c.mu.Unlock()
	if !silent {
		c.notifyRetry(r)
	}
	if phase != "" {
		c.notifyRetry(Retry{Reason: RetryMachineDisconnected, Phase: "retrying", Attempt: r.Attempt,
			MaxRetries: r.MaxRetries, Channel: r.Channel, Switchable: r.Switchable, Err: r.Err})
		return nil
	}
	return c.wait(ctx, cand.Key, r.Delay)
}

func (c *call) wait(ctx context.Context, key string, delay time.Duration) error {
	t := c.r.opts.Clock.NewTimer(delay)
	defer t.Stop()
	for {
		select {
		case <-t.C():
			return nil
		case <-ctx.Done():
			return context.Cause(ctx)
		case <-c.skip.ch:
			if c.skip.applies(key) {
				return errSkipped
			}
		}
	}
}

// switchableLocked: the user may switch now, a call on a branch with
// another channel left.
func (c *call) switchableLocked() bool {
	return c.spec.Branch != "" && domain.NextFrom(c.Candidates, c.At, c.Spent) >= 0
}

// destLocked is where giving the current channel up moves the call: the
// provider a switch named, else the next channel from the top not spent
// nor in gone; -1 when none is left. Caller holds mu.
func (c *call) destLocked(skipped bool, gone map[string]bool) (int, bool) {
	if skipped {
		if to := c.skip.target(); to != "" {
			i := slices.IndexFunc(c.Candidates, func(cd domain.Candidate) bool { return cd.Key == to })
			if i >= 0 && i != c.At {
				return i, true
			}
		}
	}
	spent := c.Spent
	if len(gone) > 0 {
		spent = maps.Clone(c.Spent)
		maps.Copy(spent, gone)
	}
	return domain.NextFrom(c.Candidates, c.At, spent), false
}

func (c *call) clearSalvage() {
	c.mu.Lock()
	c.salvage = nil
	c.pendingRouteClear = nil
	c.mu.Unlock()
}

func (c *call) takeSalvage() *Salvage {
	c.mu.Lock()
	s := c.salvage
	c.salvage = nil
	c.mu.Unlock()
	return s
}

func (c *call) consumeRouteClearLocked() *domain.RouteState {
	s := c.pendingRouteClear
	c.pendingRouteClear = nil
	if s != nil {
		c.hadPersistedCalls = false
		c.claimed = true
		if sameChannel(s.Channel, c.Candidates[c.At]) {
			c.savedServedAt = s.ServedAt
			c.savedWarmAt = s.WarmAt
		}
	}
	return s
}

func (c *call) takeRouteClear() *domain.RouteState {
	c.mu.Lock()
	s := c.consumeRouteClearLocked()
	c.mu.Unlock()
	return s
}

func withCallStop(err error, f domain.Failure, kind domain.StopKind, cand domain.Candidate, at time.Time) *CallError {
	stop := &CallStop{Kind: kind, Channel: cand.Ref(), At: at}
	var ce *CallError
	if errors.As(err, &ce) {
		cp := *ce
		cp.Stop = stop
		return &cp
	}
	return &CallError{Class: f.Class, Kind: pathKind(f), Err: err, Stop: stop}
}

func hasOutput(m *llm.Message) bool {
	return m != nil && (m.Content != "" || m.ReasoningContent != "" || len(m.ToolCalls) > 0 ||
		len(m.AssistantGenMultiContent) > 0)
}

func failoverAction(v domain.Verdict) string {
	switch v {
	case domain.Retry:
		return "retry"
	case domain.Switch:
		return "switch"
	case domain.Stop:
		return "stop"
	default:
		return ""
	}
}

func failoverReason(d domain.Decision, f domain.Failure) string {
	if d.Reason != "" {
		return string(d.Reason)
	}
	switch {
	case f.LinkRefused:
		return "link_refused"
	case f.Path != "":
		return string(f.Path)
	default:
		return string(f.Class)
	}
}
