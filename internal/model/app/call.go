package app

import (
	"context"
	"errors"
	"log/slog"
	"maps"
	"math"
	"slices"
	"sync"
	"time"

	"github.com/cloudwego/eino/adk"
	einomodel "github.com/cloudwego/eino/components/model"
	"github.com/cloudwego/eino/schema"

	"github.com/mochyai/mochy/internal/model/domain"
)

// failoverAttempts bounds eino's failover far above any call's retries and
// switches: a user may switch back to a spent channel, so no count of the
// channels bounds a chain; Decide ends it when no channel is left. Retries
// and switches both go through GetFailoverModel: the same candidate again
// is a retry, another one a switch.
const failoverAttempts = math.MaxInt

// stateWrite bounds a health or route write, which outlives the call.
const stateWrite = 5 * time.Second

var (
	errNoNextCandidate = errors.New("model: no next candidate")
	// errSkipped is a retry wait or a call the user cut short to switch.
	errSkipped = errors.New("channel skipped by the user")
)

// call is the channel chain of one Bound: every wrapper and the failover
// config share it. ADK calls the wrapper to start a round and again after
// GetFailoverModel for each retry and switch; pending tells them apart.
type call struct {
	r        *Router
	spec     CallSpec
	model    domain.ModelID
	modelKey string
	caps     domain.Capabilities
	skip     *skip

	mu sync.Mutex
	domain.RouteCursor
	tries               int
	lastErr             error
	lastPath            domain.FallbackReason // the current candidate's last non-skipped path failure reason
	logicalID           string
	sequence            int
	inner               *domain.RouteCursor
	innerStarted        time.Time
	innerPending        bool
	innerDecision       domain.Decision
	innerUpstreamFail   bool
	fresh               bool
	pending             bool
	verdict             domain.Decision
	dest                int
	destUser            bool // dest is the provider a switch named
	claimed             bool // the branch's row holds this run's chain
	higherHopSkipped    bool // a bound machine hop ahead of Candidates[0] was skipped
	servedAt            time.Time
	savedServedAt       time.Time
	warmAt              time.Time
	savedWarmAt         time.Time
	warmKeys            map[string]bool
	quiet               bool
	retryBudget         int
	slowNotified        bool // slow-TTFT notice already emitted for the current aggregate pass
	machineRetry        bool // a computer path failed and the next retry announces its reconnect phases
	machineRecovering   bool
	awaitingReconnect   bool // true only for the immediate retry attempt following ExecutorLost
	tools               []*schema.ToolInfo
	salvage             *Salvage
	hadPersistedCalls   bool
	pendingRouteClear   *domain.RouteState
	preservedCalls      int
	preservedCallsChan  domain.ChannelRef
	preservedInnerCalls int
	preservedInnerChan  domain.ChannelRef

	media mediaState // has its own lock: media I/O runs outside mu
}

// Bind resolves the route and starts the chain once (domain.StartChain),
// and returns the current candidate's wrapper with a failover config
// sharing the chain; Release forgets the call for SwitchNow. Besides store
// errors it returns a CallError: of kind no_model_channel when nothing can
// be called, unknown_channel or no_other_channel when a continue's switch
// cannot start, unavailable when the branch's channel is gone with nothing
// else to call.
func (r *Router) Bind(ctx context.Context, spec CallSpec) (Bound, error) {
	route, in, model, bundle, err := r.resolve(ctx, spec.Owner, spec.Model, spec.Branch, spec.Thinking, spec.Search != nil)
	err = searchRouteErr(spec, in, err)
	if err != nil && !errors.Is(err, domain.ErrNoCandidate) && !errors.Is(err, domain.ErrNoReadyCandidate) {
		return Bound{}, err
	}
	if spec.Run != "" && in.Route != nil && in.Route.Run == spec.Run && in.Route.Stopped != nil {
		return Bound{}, routeStopToCallError(in.Route.Stopped)
	}
	var effCaps domain.Capabilities
	var modelKey string
	if in.Model != nil {
		effCaps = in.Model.EffectiveCapabilities(bundle)
		modelKey = in.Model.ClientKey()
		if verr := domain.ValidateImageParams(spec.ImageParams, effCaps.Image); verr != nil {
			return Bound{}, verr
		}
	}
	c := &call{r: r, spec: spec, model: model, modelKey: modelKey, caps: effCaps, skip: newSkip(), fresh: true, higherHopSkipped: higherHopSkipped(route.Hops),
		RouteCursor: domain.RouteCursor{Candidates: route.Candidates, Manual: in.Manual, Failures: in.Failures, Policy: r.opts.policy}}
	st, serr := c.place(in.Route)
	var goneErr *domain.ChannelGoneError
	switch {
	case errors.As(serr, &goneErr) || serr != nil && err == nil:
		return Bound{}, startError(serr)
	case err != nil:
		return Bound{}, noChannel(err)
	}
	if prev := in.Route; prev != nil && sameChannel(prev.Channel, c.Candidates[c.At]) {
		c.claimed = prev.Run == spec.Run && prev.Admit == spec.Admit && !prev.Switch
		if !prev.Switch && prev.Model == c.model {
			if !prev.ServedAt.IsZero() && (st.Sticky || c.claimed || c.Manual) {
				c.servedAt = prev.ServedAt
				c.savedServedAt = prev.ServedAt
			}
			w := prev.WarmAt
			if prev.ServedAt.After(w) {
				w = prev.ServedAt
			}
			if !w.IsZero() {
				c.warmAt = w
				c.savedWarmAt = w
			}
		}
	}
	c.enter(c.r.opts.clock.Now())
	if spec.Run != "" && in.Route != nil && in.Route.Run == spec.Run && !in.Route.Switch {
		if spec.AllowSalvage {
			if sameChannel(in.Route.Channel, c.Candidates[c.At]) && in.Route.Calls > 0 {
				c.Calls = in.Route.Calls
				c.hadPersistedCalls = true
			}
		} else {
			if in.Route.Calls > 0 {
				c.preservedCalls = in.Route.Calls
				c.preservedCallsChan = in.Route.Channel
			}
			if in.Route.Inner != nil && in.Route.Inner.Calls > 0 {
				c.preservedInnerCalls = in.Route.Inner.Calls
				c.preservedInnerChan = in.Route.Inner.Channel
			}
		}
	}
	if err := c.restoreInner(in.Route); err != nil {
		return Bound{}, err
	}
	if st.Gone != nil {
		c.notifySwitch(Fallback{From: *st.Gone, To: c.Candidates[c.At].Ref(), Reason: domain.ReasonChannelUnavailable,
			Attempt: c.At, Err: &domain.ChannelGoneError{Channel: *st.Gone}})
	}
	return Bound{Model: &candidateModel{c: c}, Release: r.live.add(spec, c),
		TakeSalvage: c.takeSalvage, TakeRouteClear: c.takeRouteClear,
		LinksImages: !slices.ContainsFunc(c.Candidates, func(cand domain.Candidate) bool { return !r.linksImages(cand) }),
		Failover: &adk.ModelFailoverConfig[*schema.Message]{MaxRetries: failoverAttempts,
			ShouldFailover: c.shouldFailover, GetFailoverModel: c.failoverModel}}, nil
}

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
		Manual: c.Manual, Now: c.r.opts.clock.Now()})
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
	route, in, _, bundle, err := c.r.resolve(ctx, c.spec.Owner, c.model, "", c.spec.Thinking, c.spec.Search != nil)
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
		return startError(err)
	}
	var fb *Fallback
	if !sameChannel(prev.Ref(), c.Candidates[c.At]) {
		c.claimed = false
		c.servedAt = time.Time{}
		c.savedServedAt = time.Time{}
		c.warmAt = time.Time{}
		c.savedWarmAt = time.Time{}
		if placed.Gone != nil {
			fb = &Fallback{From: *placed.Gone, To: c.Candidates[c.At].Ref(), Reason: domain.ReasonChannelUnavailable,
				Attempt: c.At, Err: &domain.ChannelGoneError{Channel: *placed.Gone}}
		}
	}
	c.enter(c.r.opts.clock.Now())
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
	t := c.r.opts.clock.NewTimer(delay)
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

func (c *call) failed(ctx context.Context, cand domain.Candidate, f domain.Failure, err error) error {
	return c.failedSplit(ctx, cand, f, err, nil, nil)
}

// failedSplit judges a failed attempt on cand once (domain.Decide) and keeps
// the decision for ShouldFailover and GetFailoverModel, which never judge
// it apart. When AllowSalvage is set and split holds at least one complete
// tool call under a Retry/Switch/Stop verdict, the decision is recorded on
// c.salvage so CommitRound persists both Keep and NextRoute atomically.
func (c *call) failedSplit(ctx context.Context, cand domain.Candidate, f domain.Failure, err error, split *StreamSplit, logAttrs []any) error {
	now := c.r.opts.clock.Now()
	c.mu.Lock()
	c.awaitingReconnect = false
	public := c.Candidates[c.At]
	publicModelKey := public.ModelKey
	if publicModelKey == "" {
		publicModelKey = c.modelKey
	}
	if !f.Skipped && c.skip.take(public.Key) {
		f.FaultBeforeSkip = f.ChannelFault()
		f.Skipped = true
	}
	logErr := err
	var failedSource, failedUpstream string
	canSalvage := c.spec.AllowSalvage && split != nil && split.Keep != nil && len(split.Keep.ToolCalls) > 0 &&
		!f.Skipped && ctx.Err() == nil && f.Class != domain.FailContentFiltered && f.Class != domain.FailCanceled
	var skippedLeaf *domain.Candidate
	var fromInnerStop, innerUpstreamFail bool
	if c.inner != nil {
		sourceFailure := !f.SlowTTFT && !f.HardTimeout && f.Setup != domain.ReasonCreditsExhausted
		switch {
		case !f.Skipped && sourceFailure:
			src := c.sourceID(public, cand)
			slog.WarnContext(ctx, "model source failed", append([]any{"channel", public.Channel, "source", src, "upstream", cand.Upstream, "err", err}, logAttrs...)...)
			upstreamFail := isUpstreamHealthFailure(f)
			if upstreamFail {
				c.innerUpstreamFail = true
			}
			d, state := c.judgeSource(cand, f, now)
			if d.Blame {
				defer c.markFailed(ctx, cand, now)
			}
			if d.Verdict != domain.Stop {
				if action := failoverAction(d.Verdict); action != "" {
					c.r.opts.metrics.IncModelFailover(action, failoverReason(d, f))
				}
				if canSalvage && (d.Verdict == domain.Retry || d.Verdict == domain.Switch) {
					c.innerPending = false
					c.innerDecision = domain.Decision{}
					if d.Verdict == domain.Retry {
						s := c.salvageRouteStateLocked()
						state = &s
					}
					c.salvage = &Salvage{Split: split, NextRoute: state}
					c.mu.Unlock()
					return publicFailure(err, f.Class)
				}
				recordEndFail := d.Verdict == domain.End && upstreamFail
				c.mu.Unlock()
				if recordEndFail {
					c.r.opts.system.RecordFailure(public.Channel, publicModelKey, now)
				}
				if state != nil {
					c.saveRoute(ctx, *state)
				}
				return publicFailure(err, f.Class)
			}
			fromInnerStop = true
			innerUpstreamFail = c.innerUpstreamFail
			failedSource, failedUpstream = src, cand.Upstream
			if !f.Infra && !f.Local && f.Class != domain.FailContextOverflow && f.Setup != domain.ReasonFileUnsupported {
				// Inner judgeSource only reaches Stop when every tried source
				// failed without risking double billing (End already returned
				// above). Clear Sent so the outer channel chain can fail over,
				// preserving SendTimeout so the outer chain does not blame or
				// retry a send-stalled aggregate channel.
				f = domain.Failure{Class: domain.FailUnavailable, SendTimeout: f.SendTimeout, NonIdempotent: f.NonIdempotent}
			}
		case f.Skipped:
			if cand.Channel != "" && cand.Channel != public.Channel &&
				(c.inner.HadFailure || sourceFailure && f.ChannelFault()) {
				leaf := cand
				skippedLeaf = &leaf
			}
		case f.SlowTTFT || f.HardTimeout:
			if src := c.sourceID(public, cand); src != "" {
				failedSource, failedUpstream = src, cand.Upstream
			}
		}
		if f.SlowTTFT || f.HardTimeout || f.SendTimeout {
			if ce, ok := errors.AsType[*CallError](err); ok {
				cp := *ce
				cp.Status = 0
				err = &cp
			}
		} else {
			err = publicFailure(err, f.Class)
		}
		cand = public
		c.inner = nil
		c.innerUpstreamFail = false
		c.claimed = false
	}

	switch {
	case f.Skipped:
		if c.lastErr != nil {
			err = c.lastErr
		}
		if f.Path == "" {
			f.Path = c.lastPath
		}
	default:
		c.lastErr = err
		c.lastPath = f.Path
		if failedSource != "" {
			slog.WarnContext(ctx, "model call failed", append([]any{"channel", cand.Channel, "upstream", cand.Upstream,
				"source", failedSource, "source_upstream", failedUpstream, "err", logErr}, logAttrs...)...)
		} else {
			slog.WarnContext(ctx, "model call failed", append([]any{"channel", cand.Channel, "upstream", cand.Upstream, "err", logErr}, logAttrs...)...)
		}
	}
	// A failed path takes every channel sent from it along: the next one
	// is sent from elsewhere (destLocked/advanceLocked still honor an explicit target).
	var path map[string]bool
	if f.Path != "" {
		path = domain.SentFrom(c.Candidates, cand.Location)
	}
	dest, user := c.destLocked(f.Skipped, path)
	d := c.Judge(f, dest, now)
	if action := failoverAction(d.Verdict); action != "" {
		c.r.opts.metrics.IncModelFailover(action, failoverReason(d, f))
	}
	if d.Verdict == domain.Retry {
		if f.ExecutorLost || f.InGrace {
			c.machineRetry = true
		}
	} else {
		c.machineRetry = false
		c.machineRecovering = false
	}
	c.verdict, c.dest, c.destUser, c.quiet, c.retryBudget = d, dest, user, d.Quiet, d.Budget
	if d.Inline {
		c.media.refuse(cand.Channel)
	}
	giveUp := d.Verdict == domain.Switch || d.Verdict == domain.Stop
	if giveUp && d.Blame && skippedLeaf != nil {
		c.Failures[skippedLeaf.HealthKey()] = now
	}
	if d.Path && !user {
		maps.Copy(c.Spent, path)
	}
	var save *domain.RouteState
	if canSalvage && (d.Verdict == domain.Retry || d.Verdict == domain.Switch || d.Verdict == domain.Stop) {
		c.verdict = domain.Decision{}
		switch d.Verdict {
		case domain.Retry:
			s := c.salvageRouteStateLocked()
			c.salvage = &Salvage{Split: split, NextRoute: &s}
		case domain.Switch:
			fb := c.advanceLocked(d)
			s := c.routeState()
			c.salvage = &Salvage{Split: split, NextRoute: &s, Fallback: &fb}
		case domain.Stop:
			stopCE := withCallStop(err, f, d.Stop, cand, now)
			s := c.stopRouteStateLocked(d, cand, callErrorToRouteStop(stopCE))
			c.salvage = &Salvage{Split: split, NextRoute: &s, StopErr: stopCE}
			err = stopCE
		}
	} else if d.Verdict == domain.Stop {
		// A run that stops on failure must not stay sticky to the failed
		// channel on the next automatic run. With no channel left the channel
		// joins the spent, and continuing starts over from the top; stopped
		// by hand with channels left it does not, and continuing stays on it.
		s := c.stopRouteStateLocked(d, cand, nil)
		save = &s
		var ce *CallError
		if errors.As(err, &ce) {
			cp := *ce
			cp.Stop = &CallStop{Kind: d.Stop, Channel: cand.Ref(), At: now}
			err = &cp
		}
	}
	recordFail := (giveUp || d.Verdict == domain.End) &&
		((!fromInnerStop && isUpstreamHealthFailure(f)) ||
			(fromInnerStop && innerUpstreamFail && !f.Skipped && !f.SendTimeout && !f.SlowTTFT))
	c.mu.Unlock()
	if recordFail {
		c.r.opts.system.RecordFailure(public.Channel, publicModelKey, now)
	}
	if giveUp && d.Blame {
		c.markFailed(ctx, cand, now)
		if skippedLeaf != nil {
			c.markFailed(ctx, *skippedLeaf, now)
		}
	}
	if save != nil {
		c.saveRoute(ctx, *save)
	}
	return err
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

// shouldFailover follows the failed attempt's decision.
func (c *call) shouldFailover(ctx context.Context, _ *schema.Message, _ error) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.salvage != nil {
		return false
	}
	v := c.verdict.Verdict
	if c.innerPending {
		v = c.innerDecision.Verdict
	}
	return ctx.Err() == nil && (v == domain.Retry || v == domain.Switch)
}

// failoverModel is the same candidate again for a retry, the next one for a
// switch (announced and recorded). It takes the decision: it is for the
// failure that produced it, not for a later error.
func (c *call) failoverModel(ctx context.Context, _ *adk.FailoverContext[*schema.Message]) (
	einomodel.BaseChatModel, []*schema.Message, error) {
	c.mu.Lock()
	if c.innerPending {
		tools := c.tools
		c.mu.Unlock()
		return &candidateModel{c: c, tools: tools}, nil, nil
	}
	d := c.verdict
	if d.Verdict != domain.Retry && d.Verdict != domain.Switch {
		c.mu.Unlock()
		return nil, nil, errNoNextCandidate
	}
	c.verdict = domain.Decision{}
	var fb *Fallback
	var save domain.RouteState
	if d.Verdict == domain.Switch {
		f := c.advanceLocked(d)
		fb, save = &f, c.routeState()
	}
	c.pending = true
	tools := c.tools
	c.mu.Unlock()
	if fb != nil {
		c.notifySwitch(*fb)
		c.saveRoute(ctx, save)
	}
	return &candidateModel{c: c, tools: tools}, nil, nil
}

// advanceLocked moves the call to its destination after giving a channel
// up with d and returns the move's announcement. A provider the user named
// is their choice, spent or not. Caller holds mu.
func (c *call) advanceLocked(d domain.Decision) Fallback {
	fb := Fallback{From: c.Candidates[c.At].Ref(), To: c.Candidates[c.dest].Ref(), Reason: d.Reason, Attempt: c.dest}
	if d.Reason != domain.ReasonSkipped {
		fb.Err = c.lastErr
	}
	if c.destUser {
		delete(c.Spent, c.Candidates[c.dest].HealthKey())
	}
	c.At, c.Chosen = c.dest, c.destUser
	c.servedAt = time.Time{}
	c.savedServedAt = time.Time{}
	c.warmAt = time.Time{}
	c.savedWarmAt = time.Time{}
	c.enter(c.r.opts.clock.Now())
	return fb
}

// servedOrSkipped atomically decides under c.mu whether a pending user skip
// intercepts a salvageable length reply or whether cand served the attempt.
// Checking skip.take(public.Key) and clearing skip under one lock closes the
// window where SwitchNow arriving between a skip check and served() could be
// swallowed by skip.take("").
func (c *call) servedOrSkipped(ctx context.Context, cand, public domain.Candidate, attemptStart time.Time,
	split *StreamSplit, keepUsage *schema.TokenUsage, ended bool) bool {
	c.mu.Lock()
	hasSalvageSplit := c.spec.AllowSalvage && split != nil && split.Keep != nil && len(split.Keep.ToolCalls) > 0
	if hasSalvageSplit && (ended || c.skip.take(public.Key)) {
		c.mu.Unlock()
		return true
	}
	var innerMark time.Time
	leaf := cand
	if in := c.inner; in != nil {
		var changed bool
		innerMark, changed = in.Served()
		if changed {
			c.claimed = false
		}
		cand = c.Candidates[c.At]
	}
	mark, cleared := c.RouteCursor.Served()
	c.lastErr = nil
	c.lastPath = ""
	c.quiet = false
	c.retryBudget = 0
	c.skip.take("")
	recovered := c.machineRecovering
	c.machineRecovering = false
	c.awaitingReconnect = false
	c.innerUpstreamFail = false
	if c.warmKeys == nil {
		c.warmKeys = map[string]bool{}
	}
	c.warmKeys[cand.HealthKey()] = true
	c.warmAt = attemptStart
	nonPrimary := c.isNonPrimaryLocked()
	if nonPrimary {
		c.servedAt = attemptStart
	} else {
		c.servedAt = time.Time{}
	}
	warmRefresh := cand.Policy.StickyTTL > 0 && (c.savedWarmAt.IsZero() || attemptStart.Sub(c.savedWarmAt) >= cand.Policy.StickyTTL/2)
	write := cleared || !c.claimed || warmRefresh ||
		(nonPrimary && (c.savedServedAt.IsZero() || !attemptStart.Equal(c.savedServedAt))) ||
		(!nonPrimary && !c.savedServedAt.IsZero())
	var s domain.RouteState
	if c.hadPersistedCalls && c.spec.AllowSalvage {
		// Defer clearing persisted Calls to CommitRound so model_routes only
		// resets atomically when the successful or length-salvaged round lands.
		s = c.routeState()
		c.pendingRouteClear = &s
		write = false
	} else if write {
		s = c.routeState()
	}
	if hasSalvageSplit {
		if keepUsage != nil {
			split = attachKeepUsage(split, *keepUsage)
		}
		c.salvage = &Salvage{Split: split, NextRoute: c.consumeRouteClearLocked()}
	}
	c.mu.Unlock()
	if !innerMark.IsZero() {
		c.markServed(ctx, leaf, innerMark)
	}
	if recovered {
		c.notifyRetry(Retry{Reason: RetryMachineDisconnected, Phase: "recovered", Attempt: 1, Channel: cand.Ref()})
	}
	if write && c.saveRoute(ctx, s) {
		c.mu.Lock()
		if sameChannel(s.Channel, c.Candidates[c.At]) {
			c.savedServedAt = s.ServedAt
			c.savedWarmAt = s.WarmAt
		}
		c.mu.Unlock()
	}
	if !mark.IsZero() {
		c.markServed(ctx, cand, mark)
	}
	return false
}

func hasOutput(m *schema.Message) bool {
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
