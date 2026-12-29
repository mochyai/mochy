package app

import (
	"context"
	"errors"
	"log/slog"
	"maps"
	"slices"
	"sync"
	"time"

	"github.com/mochyai/mochy/internal/llm"
	"github.com/mochyai/mochy/internal/model/app/control"
	"github.com/mochyai/mochy/internal/model/app/media"
	"github.com/mochyai/mochy/internal/model/domain"
)

// stateWrite bounds a health or route write, which outlives the call.
const stateWrite = 5 * time.Second

var (
	errNoNextCandidate = errors.New("model: no next candidate")
	// errSkipped is a retry wait or a call the user cut short to switch.
	errSkipped = errors.New("channel skipped by the user")
	// errChannelHidden marks a mid-run denial by the deployment channel gate so
	// failover suppresses user-facing notices naming the hidden channel.
	errChannelHidden = errors.New("model: channel hidden")
)

// call is the channel chain of one Bound: every wrapper and the failover
// hooks share it. Callers invoke the wrapper to start a round and again
// after Failover.Next for each retry and switch; pending tells them apart.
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
	hiddenSwitch        bool // current switch originated from a hidden-channel denial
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
	tools               []*llm.ToolInfo
	salvage             *Salvage
	hadPersistedCalls   bool
	pendingRouteClear   *domain.RouteState
	preservedCalls      int
	preservedCallsChan  domain.ChannelRef
	preservedInnerCalls int
	preservedInnerChan  domain.ChannelRef

	media media.State // has its own lock: media I/O runs outside mu
}

func (c *call) mediaCtx() media.CallContext {
	return media.CallContext{
		Images:             c.r.images,
		PublicURLs:         c.r.publicURL,
		Owner:              c.spec.Owner,
		Caps:               c.caps,
		AttachmentPullHint: c.spec.AttachmentPullHint,
		SuppressImageNotes: c.spec.SuppressImageNotes,
	}
}

// Bind resolves the route and starts the chain once (domain.StartChain),
// and returns the current candidate's wrapper with a failover config
// sharing the chain; Release forgets the call for SwitchNow. Besides store
// errors it returns a CallError: of kind no_model_channel when nothing can
// be called, unknown_channel or no_other_channel when a continue's switch
// cannot start, unavailable when the branch's channel is gone with nothing
// else to call.
func (r *Router) Bind(ctx context.Context, spec CallSpec) (Bound, error) {
	route, in, model, bundle, acc, err := r.resolve(ctx, spec.Owner, spec.Model, spec.Branch, spec.Thinking, spec.Search != nil)
	err = searchRouteErr(spec, in, err)
	if err != nil && !errors.Is(err, domain.ErrNoCandidate) && !errors.Is(err, domain.ErrNoReadyCandidate) {
		return Bound{}, err
	}
	if spec.Run != "" && in.Route != nil && in.Route.Run == spec.Run && in.Route.Stopped != nil {
		if r.opts.System.ChannelHidden(acc, in.Route.Stopped.Channel.ID) {
			return Bound{}, noChannel(domain.ErrNoReadyCandidate)
		}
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
		RouteCursor: domain.RouteCursor{Candidates: route.Candidates, Manual: in.Manual, Failures: in.Failures, Policy: r.opts.Policy}}
	st, serr := c.place(in.Route)
	var goneErr *domain.ChannelGoneError
	switch {
	case errors.As(serr, &goneErr):
		if r.opts.System.ChannelHidden(acc, goneErr.Channel.ID) {
			if err != nil {
				return Bound{}, noChannel(err)
			}
			return Bound{}, noChannel(domain.ErrNoCandidate)
		}
		return Bound{}, startError(serr)
	case serr != nil && err == nil:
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
	c.enter(c.r.opts.Clock.Now())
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
	if st.Gone != nil && !r.opts.System.ChannelHidden(acc, st.Gone.ID) {
		c.notifySwitch(Fallback{From: *st.Gone, To: c.Candidates[c.At].Ref(), Reason: domain.ReasonChannelUnavailable,
			Attempt: c.At, Err: &domain.ChannelGoneError{Channel: *st.Gone}})
	}
	return Bound{Model: &candidateModel{c: c}, Release: r.live.add(spec, c),
		TakeSalvage: c.takeSalvage, TakeRouteClear: c.takeRouteClear,
		LinksImages: !slices.ContainsFunc(c.Candidates, func(cand domain.Candidate) bool { return !media.LinksImages(r.publicURL, cand) }),
		Failover:    &ModelFailover{ShouldFailover: c.shouldFailover, Next: c.failoverModel}}, nil
}

func (c *call) failed(ctx context.Context, cand domain.Candidate, f domain.Failure, err error) error {
	return c.failedSplit(ctx, cand, f, err, nil, nil)
}

// failedSplit judges a failed attempt on cand once (domain.Decide) and keeps
// the decision for ShouldFailover and Next, which never judge it apart. When AllowSalvage is set and split holds at least one complete
// tool call under a Retry/Switch/Stop verdict, the decision is recorded on
// c.salvage so CommitRound persists both Keep and NextRoute atomically.
func (c *call) failedSplit(ctx context.Context, cand domain.Candidate, f domain.Failure, err error, split *StreamSplit, logAttrs []any) error {
	now := c.r.opts.Clock.Now()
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
		sourceFailure := !f.SlowTTFT && !f.HardTimeout && f.Setup != domain.ReasonCreditsExhausted && f.Setup != domain.ReasonChannelUnavailable
		switch {
		case !f.Skipped && sourceFailure:
			src := c.sourceID(public, cand)
			slog.WarnContext(ctx, "model source failed", append([]any{"channel", public.Channel, "source", src, "upstream", cand.Upstream, "err", err}, logAttrs...)...)
			upstreamFail := control.IsUpstreamHealthFailure(f)
			if upstreamFail {
				c.innerUpstreamFail = true
			}
			d, state := c.judgeSource(cand, f, now)
			if d.Blame {
				defer c.markFailed(ctx, cand, now)
			}
			if d.Verdict != domain.Stop {
				if action := failoverAction(d.Verdict); action != "" {
					c.r.opts.Metrics.IncModelFailover(action, failoverReason(d, f))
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
					c.r.opts.System.RecordFailure(public.Channel, publicModelKey, now)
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
		c.r.opts.Metrics.IncModelFailover(action, failoverReason(d, f))
	}
	if d.Verdict == domain.Retry {
		if f.ExecutorLost || f.InGrace {
			c.machineRetry = true
		}
	} else {
		c.machineRetry = false
		c.machineRecovering = false
	}
	c.verdict, c.dest, c.destUser, c.hiddenSwitch, c.quiet, c.retryBudget = d, dest, user, errors.Is(logErr, errChannelHidden), d.Quiet, d.Budget
	if d.Inline {
		c.media.Refuse(cand.Channel)
	}
	giveUp := d.Verdict == domain.Switch || d.Verdict == domain.Stop
	if giveUp && d.Blame && skippedLeaf != nil {
		c.Failures[skippedLeaf.HealthKey()] = now
	}
	if d.Path && !user {
		maps.Copy(c.Spent, path)
	}
	var save *domain.RouteState
	hiddenStop := errors.Is(logErr, errChannelHidden)
	if canSalvage && (d.Verdict == domain.Retry || d.Verdict == domain.Switch || d.Verdict == domain.Stop) {
		c.verdict = domain.Decision{}
		switch d.Verdict {
		case domain.Retry:
			s := c.salvageRouteStateLocked()
			c.salvage = &Salvage{Split: split, NextRoute: &s}
		case domain.Switch:
			fb := c.advanceLocked(d)
			s := c.routeState()
			var fbPtr *Fallback
			if !hiddenStop {
				fbPtr = &fb
			}
			c.salvage = &Salvage{Split: split, NextRoute: &s, Fallback: fbPtr}
		case domain.Stop:
			if hiddenStop {
				stopCE := noChannel(domain.ErrNoReadyCandidate)
				s := c.stopRouteStateLocked(d, cand, nil)
				c.salvage = &Salvage{Split: split, NextRoute: &s, StopErr: stopCE}
				err = stopCE
			} else {
				stopCE := withCallStop(err, f, d.Stop, cand, now)
				s := c.stopRouteStateLocked(d, cand, callErrorToRouteStop(stopCE))
				c.salvage = &Salvage{Split: split, NextRoute: &s, StopErr: stopCE}
				err = stopCE
			}
		}
	} else if d.Verdict == domain.Stop {
		// A run that stops on failure must not stay sticky to the failed
		// channel on the next automatic run. With no channel left the channel
		// joins the spent, and continuing starts over from the top; stopped
		// by hand with channels left it does not, and continuing stays on it.
		s := c.stopRouteStateLocked(d, cand, nil)
		save = &s
		if hiddenStop {
			err = noChannel(domain.ErrNoReadyCandidate)
		} else {
			var ce *CallError
			if errors.As(err, &ce) {
				cp := *ce
				cp.Stop = &CallStop{Kind: d.Stop, Channel: cand.Ref(), At: now}
				err = &cp
			}
		}
	}
	recordFail := (giveUp || d.Verdict == domain.End) &&
		((!fromInnerStop && control.IsUpstreamHealthFailure(f)) ||
			(fromInnerStop && innerUpstreamFail && !f.Skipped && !f.SendTimeout && !f.SlowTTFT))
	c.mu.Unlock()
	if recordFail {
		c.r.opts.System.RecordFailure(public.Channel, publicModelKey, now)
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

// shouldFailover follows the failed attempt's decision.
func (c *call) shouldFailover(ctx context.Context, _ *llm.Message, _ error) bool {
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
func (c *call) failoverModel(ctx context.Context, _ uint, _ error) (llm.BaseChatModel, error) {
	c.mu.Lock()
	if c.innerPending {
		tools := c.tools
		c.mu.Unlock()
		return &candidateModel{c: c, tools: tools}, nil
	}
	d := c.verdict
	if d.Verdict != domain.Retry && d.Verdict != domain.Switch {
		c.mu.Unlock()
		return nil, errNoNextCandidate
	}
	c.verdict = domain.Decision{}
	var fb *Fallback
	var save domain.RouteState
	var switched bool
	if d.Verdict == domain.Switch {
		hidden := c.hiddenSwitch
		c.hiddenSwitch = false
		f := c.advanceLocked(d)
		save, switched = c.routeState(), true
		if !hidden {
			fb = &f
		}
	}
	c.pending = true
	tools := c.tools
	c.mu.Unlock()
	if fb != nil {
		c.notifySwitch(*fb)
	}
	if switched {
		c.saveRoute(ctx, save)
	}
	return &candidateModel{c: c, tools: tools}, nil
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
	c.enter(c.r.opts.Clock.Now())
	return fb
}

// servedOrSkipped atomically decides under c.mu whether a pending user skip
// intercepts a salvageable length reply or whether cand served the attempt.
// Checking skip.take(public.Key) and clearing skip under one lock closes the
// window where SwitchNow arriving between a skip check and served() could be
// swallowed by skip.take("").
func (c *call) servedOrSkipped(ctx context.Context, cand, public domain.Candidate, attemptStart time.Time,
	split *StreamSplit, keepUsage *llm.TokenUsage, ended bool) bool {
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
