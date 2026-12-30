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
	chainLayer
	tries             int
	lastErr           error
	lastPath          domain.FallbackReason // the current candidate's last non-skipped path failure reason
	logicalID         string
	sequence          int
	inner             *chainLayer
	innerStarted      time.Time
	innerUpstreamFail bool
	fresh             bool
	dest              int
	destUser          bool // dest is the provider a switch named
	hiddenSwitch      bool // current switch originated from a hidden-channel denial
	claimed           bool // the branch's row holds this run's chain
	warmKeys          map[string]bool
	quiet             bool
	retryBudget       int
	slowNotified      bool // slow-TTFT notice already emitted for the current aggregate pass
	machineRetry      bool // a computer path failed and the next retry announces its reconnect phases
	machineRecovering bool
	awaitingReconnect bool // true only for the immediate retry attempt following ExecutorLost
	tools             []*llm.ToolInfo
	salvage           *Salvage
	hadPersistedCalls bool
	pendingRouteClear *domain.RouteState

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
	now := r.opts.Clock.Now()
	c := &call{r: r, spec: spec, model: model, modelKey: modelKey, caps: effCaps, skip: newSkip(), fresh: true,
		chainLayer: chainLayer{
			RouteCursor:      domain.RouteCursor{Candidates: route.Candidates, Owner: spec.Owner, Manual: in.Manual, Failures: in.Failures, Policy: r.opts.Policy},
			higherHopSkipped: higherHopSkipped(route.Hops),
		}}
	st, claimed, restoredCalls, serr := c.bind(in.Route, c.outerCaller(now), spec.AllowSalvage, c.warmKeys)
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
	c.claimed = claimed
	c.hadPersistedCalls = restoredCalls
	c.resetAttemptStateLocked()
	if err := c.initInner(in.Route, now); err != nil {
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
	var skippedLeafScope domain.Scope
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
				defer c.markFailed(ctx, d.BlameScope, cand, now)
			}
			if d.Verdict != domain.Stop {
				if action := failoverAction(d.Verdict); action != "" {
					c.r.opts.Metrics.IncModelFailover(action, failoverReason(d, f))
				}
				if canSalvage && (d.Verdict == domain.Retry || d.Verdict == domain.Switch) {
					c.inner.pending = false
					c.inner.decision = domain.Decision{}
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
				// retry a send-stalled aggregate channel; AggregatePass lets
				// the outer cursor inherit only the source faults already
				// merged during the pass without changing outer retry budgets
				// or the masked FailUnavailable error class.
				f = domain.Failure{
					Class:         domain.FailUnavailable,
					AggregatePass: true,
					SendTimeout:   f.SendTimeout,
					NonIdempotent: f.NonIdempotent,
				}
			}
		case f.Skipped:
			if cand.Channel != "" && cand.Channel != public.Channel {
				if fault, scope := f.HealthBlame(cand.Scope, c.spec.Owner); sourceFailure && fault {
					c.inner.RecordFault(scope)
				}
				c.MergeFault(&c.inner.RouteCursor)
				if c.inner.HadFailure {
					leaf := cand
					skippedLeaf = &leaf
					skippedLeafScope = c.inner.BlameScope()
				}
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
	c.decision, c.dest, c.destUser, c.hiddenSwitch, c.quiet, c.retryBudget = d, dest, user, errors.Is(logErr, errChannelHidden), d.Quiet, d.Budget
	if d.Inline {
		c.media.Refuse(cand.Channel)
	}
	giveUp := d.Verdict == domain.Switch || d.Verdict == domain.Stop
	if giveUp && d.Blame && skippedLeaf != nil {
		c.Failures.Set(skippedLeafScope, skippedLeaf.HealthKey(), now)
	}
	if d.Path && !user {
		maps.Copy(c.Spent, path)
	}
	var save *domain.RouteState
	hiddenStop := errors.Is(logErr, errChannelHidden)
	if canSalvage && (d.Verdict == domain.Retry || d.Verdict == domain.Switch || d.Verdict == domain.Stop) {
		c.decision = domain.Decision{}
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
		c.markFailed(ctx, d.BlameScope, cand, now)
		if skippedLeaf != nil {
			c.markFailed(ctx, skippedLeafScope, *skippedLeaf, now)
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
	v := c.decision.Verdict
	if c.inner != nil && c.inner.pending {
		v = c.inner.decision.Verdict
	}
	return ctx.Err() == nil && (v == domain.Retry || v == domain.Switch)
}

// failoverModel is the same candidate again for a retry, the next one for a
// switch (announced and recorded). It takes the decision: it is for the
// failure that produced it, not for a later error.
func (c *call) failoverModel(ctx context.Context, _ uint, _ error) (llm.BaseChatModel, error) {
	c.mu.Lock()
	if c.inner != nil && c.inner.pending {
		tools := c.tools
		c.mu.Unlock()
		return &candidateModel{c: c, tools: tools}, nil
	}
	d := c.decision
	if d.Verdict != domain.Retry && d.Verdict != domain.Switch {
		c.mu.Unlock()
		return nil, errNoNextCandidate
	}
	c.decision = domain.Decision{}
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
	fb := Fallback{From: c.current().Ref(), To: c.Candidates[c.dest].Ref(), Reason: d.Reason, Attempt: c.dest}
	if d.Reason != domain.ReasonSkipped {
		fb.Err = c.lastErr
	}
	if c.destUser {
		delete(c.Spent, c.Candidates[c.dest].HealthKey())
	}
	c.advanceTo(c.dest, c.destUser, c.r.opts.Clock.Now(), c.warmKeys)
	c.resetAttemptStateLocked()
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
	if c.warmKeys == nil {
		c.warmKeys = map[string]bool{}
	}
	var innerMarks []domain.HealthMark
	var innerWrite bool
	leaf := cand
	if in := c.inner; in != nil {
		innerMarks, innerWrite = in.recordServe(attemptStart, c.warmKeys)
		cand = c.current()
	}
	marks, outerWrite := c.recordServe(attemptStart, c.warmKeys)
	c.lastErr = nil
	c.lastPath = ""
	c.quiet = false
	c.retryBudget = 0
	c.skip.take("")
	recovered := c.machineRecovering
	c.machineRecovering = false
	c.awaitingReconnect = false
	c.innerUpstreamFail = false
	write := !c.claimed || outerWrite || innerWrite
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
	if len(innerMarks) > 0 {
		c.markServed(ctx, leaf, innerMarks)
	}
	if recovered {
		c.notifyRetry(Retry{Reason: RetryMachineDisconnected, Phase: "recovered", Attempt: 1, Channel: cand.Ref()})
	}
	if write && c.saveRoute(ctx, s) {
		c.mu.Lock()
		c.markRouteSavedLocked(s)
		c.mu.Unlock()
	}
	if len(marks) > 0 {
		c.markServed(ctx, cand, marks)
	}
	return false
}
