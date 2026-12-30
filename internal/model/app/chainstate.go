package app

import (
	"context"
	"log/slog"
	"slices"
	"time"

	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/model/domain"
)

// The chain's writes and its notices: what the branch records, channel
// health, and what the caller hears.

// higherHopSkipped reports whether any hop ahead of the first available
// candidate was skipped because its bound computer is unavailable: that hop
// may come back, so the channel serving meanwhile is non-primary. Hops that
// cannot become ready here (client channels, unbound machine channels) and
// disabled/keyless channels do not make the next channel non-primary.
func higherHopSkipped(hops []domain.Hop) bool {
	for _, h := range hops {
		if h.Available {
			return false
		}
		if h.Reason == domain.SkipMachineUnavailable && !h.Location.Unbound() {
			return true
		}
	}
	return false
}

// chainLayer holds the runtime cursor, cache stickiness/warmth timestamps, and
// persisted salvage counter state for one routing layer (either the outer
// public channel chain or an aggregate channel's inner source chain).
type chainLayer struct {
	domain.RouteCursor
	higherHopSkipped bool
	primaryUntil     time.Time
	pending          bool
	decision         domain.Decision
	servedAt         time.Time
	savedServedAt    time.Time
	warmAt           time.Time
	savedWarmAt      time.Time
	preservedCalls   int
	preservedChan    domain.ChannelRef
}

func (l *chainLayer) current() domain.Candidate { return l.Candidates[l.At] }

// isNonPrimary reports whether the serving candidate holds #1 only transiently
// (past index 0, promoted while a higher machine hop is offline, or scheduled
// to yield #1 within its cache StickyTTL), so serving records ServedAt to
// preserve warm prompt cache across transitions.
func (l *chainLayer) isNonPrimary(at time.Time, ttl time.Duration) bool {
	return l.At > 0 || l.higherHopSkipped ||
		(!l.primaryUntil.IsZero() && ttl > 0 && !l.primaryUntil.After(at.Add(ttl)))
}

// warm reports whether cand has warm prompt cache for this branch: either
// served earlier in the same call (surviving reload) or within cand's
// StickyTTL from the branch's last serve on cand.
// Invariant: !l.servedAt.After(l.warmAt), so l.warmAt always reflects the
// latest served timestamp.
func (l *chainLayer) warm(cand domain.Candidate, now time.Time, warmKeys map[string]bool) bool {
	if warmKeys[cand.HealthKey()] {
		return true
	}
	if cand.Policy.StickyTTL <= 0 || l.warmAt.IsZero() {
		return false
	}
	return !now.Before(l.warmAt) && now.Sub(l.warmAt) < cand.Policy.StickyTTL
}

func (l *chainLayer) resetTimestamps() {
	l.servedAt = time.Time{}
	l.savedServedAt = time.Time{}
	l.warmAt = time.Time{}
	l.savedWarmAt = time.Time{}
}

// bind places the layer from persisted store state, restores stickiness and
// warmth timestamps, enters the cursor, and restores persisted salvage retry
// counters (after Enter resets RouteCursor.Calls).
func (l *chainLayer) bind(saved *domain.RouteState, caller domain.Caller, allowSalvage bool, warmKeys map[string]bool) (st domain.Start, claimed, restoredCalls bool, err error) {
	st, err = l.place(saved, caller)
	if err != nil {
		return domain.Start{}, false, false, err
	}
	claimed = l.restoreTimestamps(saved, st, caller)
	l.enterCursor(caller.Now, warmKeys)
	restoredCalls = l.restoreCalls(saved, caller.Run, allowSalvage)
	return st, claimed, restoredCalls, nil
}

// reload refreshes a live layer against updated candidates, failures, and
// retry policy while preserving disk-synced savedWarmAt/savedServedAt when the
// layer remains on the same candidate.
func (l *chainLayer) reload(candidates []domain.Candidate, failures domain.HealthMap, policy domain.RetryPolicy,
	saved *domain.RouteState, caller domain.Caller, warmKeys map[string]bool) (st domain.Start, changed bool, err error) {
	prev := l.current()
	l.Candidates, l.Failures, l.Policy = candidates, failures, policy
	st, err = l.place(saved, caller)
	if err != nil {
		return domain.Start{}, false, err
	}
	changed = !sameChannel(prev.Ref(), l.current())
	if changed {
		l.resetTimestamps()
	}
	l.enterCursor(caller.Now, warmKeys)
	return st, changed, nil
}

func (l *chainLayer) place(saved *domain.RouteState, caller domain.Caller) (domain.Start, error) {
	st, err := domain.StartChain(l.Candidates, saved, caller)
	if err != nil {
		return domain.Start{}, err
	}
	l.At, l.Spent, l.Chosen = st.At, st.Failed, st.Chosen
	if l.Failures == nil {
		l.Failures = domain.HealthMap{}
	}
	return st, nil
}

func (l *chainLayer) restoreTimestamps(saved *domain.RouteState, st domain.Start, caller domain.Caller) (claimed bool) {
	if saved != nil && sameChannel(saved.Channel, l.current()) {
		claimed = saved.Run == caller.Run && saved.Admit == caller.Admit && !saved.Switch
		if !saved.Switch && saved.Model == caller.Model {
			if !saved.ServedAt.IsZero() && (st.Sticky || claimed || l.Manual) {
				l.servedAt = saved.ServedAt
				l.savedServedAt = saved.ServedAt
			}
			w := saved.WarmAt
			if saved.ServedAt.After(w) {
				w = saved.ServedAt
			}
			if !w.IsZero() {
				l.warmAt = w
				l.savedWarmAt = w
			}
		}
	} else {
		l.resetTimestamps()
	}
	return claimed
}

func (l *chainLayer) restoreCalls(saved *domain.RouteState, run kernel.RunID, allowSalvage bool) bool {
	if run == "" || saved == nil || saved.Run != run || saved.Switch {
		return false
	}
	if allowSalvage {
		if sameChannel(saved.Channel, l.current()) && saved.Calls > 0 {
			l.Calls = saved.Calls
			return true
		}
	} else if saved.Calls > 0 {
		l.preservedCalls = saved.Calls
		l.preservedChan = saved.Channel
	}
	return false
}

func (l *chainLayer) enterCursor(now time.Time, warmKeys map[string]bool) {
	l.RouteCursor.Enter(now, !l.warm(l.current(), now, warmKeys))
}

func (l *chainLayer) advanceTo(dest int, chosen bool, now time.Time, warmKeys map[string]bool) {
	l.At, l.Chosen = dest, chosen
	l.resetTimestamps()
	l.enterCursor(now, warmKeys)
}

func (l *chainLayer) recordServe(attemptStart time.Time, warmKeys map[string]bool) (marks []domain.HealthMark, write bool) {
	cand := l.current()
	var cleared bool
	marks, cleared = l.RouteCursor.Served()
	warmKeys[cand.HealthKey()] = true
	l.warmAt = attemptStart
	nonPrimary := l.isNonPrimary(attemptStart, cand.Policy.StickyTTL)
	if nonPrimary {
		l.servedAt = attemptStart
	} else {
		l.servedAt = time.Time{}
	}
	warmRefresh := cand.Policy.StickyTTL > 0 && (l.savedWarmAt.IsZero() || attemptStart.Sub(l.savedWarmAt) >= cand.Policy.StickyTTL/2)
	write = cleared || warmRefresh ||
		(nonPrimary && (l.savedServedAt.IsZero() || !attemptStart.Equal(l.savedServedAt))) ||
		(!nonPrimary && !l.savedServedAt.IsZero())
	return marks, write
}

func (l *chainLayer) markSaved(ch domain.ChannelRef, servedAt, warmAt time.Time) {
	if sameChannel(ch, l.current()) {
		l.savedServedAt = servedAt
		l.savedWarmAt = warmAt
	}
}

func (c *call) markRouteSavedLocked(s domain.RouteState) {
	c.markSaved(s.Channel, s.ServedAt, s.WarmAt)
	if c.inner != nil && s.Inner != nil {
		c.inner.markSaved(s.Inner.Channel, s.Inner.ServedAt, s.Inner.WarmAt)
	}
}

func (l *chainLayer) snapshotCalls(allowSalvage bool) int {
	if !allowSalvage && l.preservedCalls > 0 && sameChannel(l.preservedChan, l.current()) {
		return l.preservedCalls
	}
	return 0
}

func (c *call) outerCaller(now time.Time) domain.Caller {
	return domain.Caller{Run: c.spec.Run, Admit: c.spec.Admit, Model: c.model, Manual: c.Manual, Now: now}
}

func (c *call) innerCaller(now time.Time) domain.Caller {
	return domain.Caller{Run: c.spec.Run, Admit: c.spec.Admit, Model: c.model, Now: now}
}

func (l *chainLayer) snapshot(allowSalvage, keepLiveCalls bool) domain.LayerState {
	calls := l.snapshotCalls(allowSalvage)
	if keepLiveCalls {
		calls = l.Calls
	}
	return domain.LayerState{
		Channel:  l.current().Ref(),
		Failed:   domain.SortedKeys(l.Spent),
		ServedAt: l.servedAt,
		WarmAt:   l.warmAt,
		Calls:    calls,
	}
}

// routeStateLocked snapshots the current chain without marking it as saved.
// Caller holds mu.
func (c *call) routeStateLocked(keepOuterCalls, keepInnerCalls bool) domain.RouteState {
	var inner *domain.InnerRoute
	if c.inner != nil {
		inner = &domain.InnerRoute{
			Model:      c.current().Group.Model,
			LayerState: c.inner.snapshot(c.spec.AllowSalvage, keepInnerCalls),
		}
	}
	s := domain.RouteState{
		Inner:  inner,
		Model:  c.model,
		Run:    c.spec.Run,
		Admit:  c.spec.Admit,
		Chosen: c.Chosen,
	}
	s.SetLayer(c.snapshot(c.spec.AllowSalvage, keepOuterCalls))
	return s
}

func (c *call) routeState() domain.RouteState {
	return c.routeStateLocked(false, false)
}

// salvageRouteStateLocked snapshots the chain for a salvage Retry, preserving
// the consecutive salvage failure counts on both outer and aggregate inner
// cursors so the next round honors the retry budget. Caller holds mu.
func (c *call) salvageRouteStateLocked() domain.RouteState {
	return c.routeStateLocked(true, true)
}

// stopRouteStateLocked snapshots the chain for a Stop verdict, clearing
// stickiness and warmth and keeping a manually-stopped channel out of Failed
// so continue stays on it. Caller holds mu (and c.inner is already nil).
func (c *call) stopRouteStateLocked(d domain.Decision, cand domain.Candidate, stop *domain.RouteStop) domain.RouteState {
	c.resetTimestamps()
	s := c.routeState()
	if d.Stop == domain.StopChannelFailed {
		s.Failed = slices.DeleteFunc(s.Failed, func(k string) bool { return k == cand.HealthKey() })
	}
	s.Stopped = stop
	return s
}

// saveRoute records the chain for the branch under the call's lease; a
// call outside a run's branch keeps it in memory only. A failed write is
// logged: the chain goes on, and a takeover starts from the row as it was.
// So is one the fence refused: the row is a newer attempt's. It reports
// whether the write succeeded.
func (c *call) saveRoute(ctx context.Context, s domain.RouteState) (saved bool) {
	defer func() {
		c.mu.Lock()
		c.claimed = saved
		c.mu.Unlock()
	}()
	if c.spec.Branch == "" || c.spec.Run == "" {
		return false
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), stateWrite)
	defer cancel()
	lease, err := c.currentLease(ctx)
	if err != nil {
		slog.WarnContext(ctx, "model: save route", "branch", c.spec.Branch, "err", err)
		return false
	}
	if err := c.r.states.SaveRoute(ctx, c.spec.Owner, c.spec.Branch, s, &lease); err != nil {
		slog.WarnContext(ctx, "model: save route", "branch", c.spec.Branch, "err", err)
		return false
	}
	return true
}

func (c *call) markFailed(ctx context.Context, scope domain.Scope, cand domain.Candidate, at time.Time) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), stateWrite)
	defer cancel()
	if err := c.r.states.MarkFailed(ctx, scope, cand.HealthKey(), at); err != nil {
		slog.WarnContext(ctx, "model: record channel health", "channel", cand.Channel, "err", err)
	}
}

func (c *call) markServed(ctx context.Context, cand domain.Candidate, marks []domain.HealthMark) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), stateWrite)
	defer cancel()
	for _, m := range marks {
		if err := c.r.states.MarkServed(ctx, m.Scope, cand.HealthKey(), m.At); err != nil {
			slog.WarnContext(ctx, "model: record channel health", "channel", cand.Channel, "err", err)
		}
	}
}

func (c *call) notifyRetry(r Retry) {
	if c.spec.Notices != nil {
		c.spec.Notices.Retried(r)
	}
}

func (c *call) notifySwitch(f Fallback) {
	if c.spec.Notices != nil {
		c.spec.Notices.Switched(f)
	}
}
