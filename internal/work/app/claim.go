package app

import (
	"context"
	"errors"
	"math/rand/v2"
	"time"

	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/work/domain"
)

// TopicReady is work's Hint topic; it carries the due time of the item a
// commit made claimable (EncodeReady).
const TopicReady = "work.ready"

// EncodeReady is the ready Hint's payload: due as RFC 3339 in UTC, at the
// store's microsecond precision. A woken loop's round re-reads NextDue and
// arms its timer, so a Hint due later is enough to claim the item on time.
func EncodeReady(due time.Time) []byte {
	return []byte(due.UTC().Truncate(time.Microsecond).Format(time.RFC3339Nano))
}

// DecodeReady reads a ready Hint's due time.
func DecodeReady(b []byte) (time.Time, error) { return time.Parse(time.RFC3339Nano, string(b)) }

// ClaimLoop claims due items of every registered kind while this process
// has free slots, and runs each through RunAttempt. Each claim Holds the
// FenceKey before its Tx and calls done once the attempt returned. It
// waits on a ready Hint, a freed slot or a Clock timer to the next future
// Due the round read, and re-judges with Now() on waking; nothing polls:
// a lost Hint comes back as a Resync, whose round also takes over this
// identity's orphans and the items of holders that died. The one wake-up
// no Hint brings is the retry of a round whose read or Acquire failed: the
// loop arms a Clock timer for it, kernel.ReadRetryDelay after the
// failure, and stops retrying at the first round that succeeds. It stops
// claiming when Drain begins and returns after every attempt it started
// has returned.
type ClaimLoop struct {
	Items   Items
	Hints   Hints
	Clock   kernel.Clock
	Kinds   *Registry
	Process *Process
	Attempt RunAttempt
}

// orphanState tracks one kind's pending orphan recovery state inside ClaimLoop.
// Presence in the map means the kind needs an orphan pass: deferred pauses
// re-scanning within a multi-round burst after ErrLeaseHeld until the next
// wakeup; retryAt/failures enforce per-kind ReadRetryDelay cooldown after a
// non-skippable orphan read or Acquire error.
type orphanState struct {
	deferred bool
	retryAt  time.Time
	failures int
}

func (u ClaimLoop) Run(ctx context.Context) {
	m := u.Process.opts.Metrics
	m.SetWorkSchedulerRunning(true)
	defer m.SetWorkSchedulerRunning(false)
	ready := u.Hints.Subscribe(ctx, TopicReady)
	u.Process.start(ctx, u.Kinds)
	defer u.Process.close()
	// orphans tracks kinds needing an orphan pass (armed on Resync); failures
	// counts consecutive Candidates / scheduled-Acquire error rounds;
	// zeroClaimSeen accumulates candidate IDs across consecutive contended
	// zero-claim full batches.
	orphans := map[domain.KindName]orphanState{}
	failures := 0
	markAllOrphans := func() {
		for _, k := range u.Kinds.Names() {
			st := orphans[k]
			st.deferred = false
			orphans[k] = st
		}
	}
	promoteDeferred := func() {
		for k, st := range orphans {
			if st.deferred {
				st.deferred = false
				orphans[k] = st
			}
		}
	}
	var zeroClaimSeen map[domain.ItemID]struct{}
	for ctx.Err() == nil && !u.Process.Draining() {
		var drainedReady, drainedResync bool
		ready, drainedReady, drainedResync = drainHints(ready)
		if drainedResync {
			markAllOrphans()
		} else if drainedReady {
			promoteDeferred()
		}
		r := u.round(ctx, orphans)
		if r.failed {
			failures++
		} else {
			failures = 0
		}
		if r.more {
			zeroClaimSeen = nil
			continue
		}
		if len(r.contended) > 0 && recordUnseenIDs(&zeroClaimSeen, r.contended) {
			continue
		}
		zeroClaimSeen = nil
		promoteDeferred()
		now := u.Clock.Now()
		next := r.next
		if r.failed {
			retry := now.Add(kernel.ReadRetryDelay(failures))
			if next.IsZero() || retry.Before(next) {
				next = retry
			}
		}
		for _, st := range orphans {
			if st.retryAt.After(now) && (next.IsZero() || st.retryAt.Before(next)) {
				next = st.retryAt
			}
		}
		var resync bool
		ready, resync = u.wait(ctx, ready, next)
		if resync {
			markAllOrphans()
		}
	}
}

// roundResult is what one claim round found: more is a full candidate batch
// claimed without error, so another round should start at once; next is
// the first future Due of the kinds with a free slot (zero for none); failed,
// that Candidates or a scheduled/takeover Acquire failed; orphanFailed, that
// an orphan read or orphan Acquire failed (tracked separately via per-kind
// orphanState); contended holds the candidate IDs of a full batch that
// claimed zero items solely because of concurrent peer claims/leases.
type roundResult struct {
	more, failed, orphanFailed bool
	next                       time.Time
	contended                  []domain.ItemID
}

// round claims one batch, with this identity's orphans first when any free
// kind is pending an orphan pass. A kind with no free slot waits for a freed
// slot, not for a time. Each candidate is checked and marked under the Process
// lock first, so an item ClaimLocal is claiming, or that runs here, is skipped
// unread. An Acquire that a live holder's key refuses is not a failure: that
// key's commit hints ready when it frees.
func (u ClaimLoop) round(ctx context.Context, orphans map[domain.KindName]orphanState) roundResult {
	m := u.Process.opts.Metrics
	kinds, slots := u.Process.hasFree()
	if len(kinds) == 0 {
		m.ObserveWorkSchedulerRound("no_slots", u.Clock.Now())
		return roundResult{}
	}
	now := u.Clock.Now()
	limit := min(slots, u.Process.opts.ClaimBatch)
	r, err := u.Items.Candidates(ctx, kinds, now, limit)
	if err != nil {
		u.Process.opts.Logger.Warn("work: candidates failed", "err", err)
		m.ObserveWorkSchedulerRound("error", u.Clock.Now())
		return roundResult{failed: true}
	}
	var res roundResult
	if r.HasNext {
		res.next = r.NextDue
	}
	views := append(r.Takeovers, r.Due...)
	rand.Shuffle(len(views), func(i, j int) { views[i], views[j] = views[j], views[i] })

	var scan []domain.KindName
	for _, k := range kinds {
		if st, ok := orphans[k]; ok && !st.deferred && !now.Before(st.retryAt) {
			scan = append(scan, k)
		}
	}
	var own []domain.ClaimableView
	orphanReadOK := false
	if len(scan) > 0 {
		var failed bool
		own, failed = u.orphans(ctx, scan)
		if failed {
			res.orphanFailed = true
			failAt := u.Clock.Now()
			for _, k := range scan {
				f := orphans[k].failures + 1
				orphans[k] = orphanState{failures: f, retryAt: failAt.Add(kernel.ReadRetryDelay(f))}
			}
		} else {
			orphanReadOK = true
			views = append(own, views...)
		}
	}

	var failedKind, needRetry, deferredKind map[domain.KindName]bool
	markKind := func(dst *map[domain.KindName]bool, k domain.KindName) {
		if *dst == nil {
			*dst = map[domain.KindName]bool{}
		}
		(*dst)[k] = true
	}

	claimed, contended := 0, 0
	for i, v := range views {
		reg, err := u.Kinds.Lookup(v.Kind)
		if err != nil {
			continue
		}
		run, ok := u.Process.take(v.Kind, v.ID)
		if !ok {
			if i < len(own) {
				// Full-slot (or locally active) kind stays ready in orphans;
				// hasFree() already excludes full kinds until a slot returns.
				markKind(&needRetry, v.Kind)
			}
			continue
		}
		mode := "scheduled"
		if i < len(own) {
			mode = "orphan"
		} else if v.TakeOver() {
			mode = "takeover"
		}
		switch err := u.claim(run, v.ID, v.FenceKey, reg, mode, v.Due); {
		case err == nil:
			claimed++
		case !skippable(err):
			if i < len(own) {
				res.orphanFailed = true
				markKind(&failedKind, v.Kind)
			} else {
				res.failed = true
			}
		case i < len(own) && errors.Is(err, store.ErrLeaseHeld):
			// Another item sharing this FenceKey may currently hold it and
			// will only publish work.ready (not Resync) on normal End; defer
			// within the current burst and revisit on the next wakeup.
			markKind(&deferredKind, v.Kind)
		case !errors.Is(err, store.ErrProcessStopped):
			if i >= len(own) {
				contended++
			}
		}
	}
	if orphanReadOK {
		failAt := u.Clock.Now()
		for _, k := range scan {
			switch {
			case failedKind[k]:
				f := orphans[k].failures + 1
				orphans[k] = orphanState{failures: f, retryAt: failAt.Add(kernel.ReadRetryDelay(f))}
			case needRetry[k]:
				orphans[k] = orphanState{}
			case deferredKind[k]:
				orphans[k] = orphanState{deferred: true}
			default:
				delete(orphans, k)
			}
		}
	}

	fullBatch := len(views)-len(own) == limit
	res.more = !res.failed && claimed > 0 && fullBatch
	if claimed == 0 && !res.failed && fullBatch && contended > 0 {
		ids := make([]domain.ItemID, 0, len(views)-len(own))
		for _, v := range views[len(own):] {
			ids = append(ids, v.ID)
		}
		res.contended = ids
	}
	if res.failed || res.orphanFailed {
		m.ObserveWorkSchedulerRound("error", u.Clock.Now())
	} else {
		m.ObserveWorkSchedulerRound("ok", u.Clock.Now())
	}
	return res
}

func recordUnseenIDs(seen *map[domain.ItemID]struct{}, ids []domain.ItemID) bool {
	if *seen == nil {
		*seen = make(map[domain.ItemID]struct{}, len(ids))
	}
	unseen := false
	for _, id := range ids {
		if _, ok := (*seen)[id]; !ok {
			(*seen)[id] = struct{}{}
			unseen = true
		}
	}
	return unseen
}

// claim Holds fenceKey on the run ctx, Acquires id and runs its attempt
// in the background, for a take that marked id; a failed claim gives the
// take back and returns why.
func (u ClaimLoop) claim(run context.Context, id domain.ItemID, fenceKey string, reg KindReg, mode string, due time.Time) error {
	held, done := u.Process.live.Hold(run, fenceKey)
	acqAt := u.Clock.Now()
	in, err := u.Items.Acquire(held, id, acqAt, reg.Spec)
	if err != nil {
		u.Process.cancelClaim(reg.Name, id, done, false)
		if !skippable(err) {
			u.Process.opts.Logger.Warn("work: acquire failed", "item", id, "err", err)
		}
		return err
	}
	m := u.Process.opts.Metrics
	m.IncWorkClaim(string(reg.Name), mode)
	if mode == "scheduled" && !due.IsZero() {
		m.ObserveWorkClaimWait(string(reg.Name), max(acqAt.Sub(due), 0))
	}
	go func() {
		defer u.Process.finishAttempt(reg.Name)
		defer done()
		u.Attempt.Do(held, in, reg)
	}()
	return nil
}

// orphans reads all Running items of kinds held by this identity and filters
// out items currently running or being claimed in this process.
func (u ClaimLoop) orphans(ctx context.Context, kinds []domain.KindName) (views []domain.ClaimableView, failed bool) {
	views, err := u.Items.Orphans(ctx, kinds)
	if err != nil {
		u.Process.opts.Logger.Warn("work: orphans failed", "err", err)
		return nil, true
	}
	active := u.Process.active()
	out := views[:0]
	for _, v := range views {
		if _, ok := active[v.ID]; !ok {
			out = append(out, v)
		}
	}
	return out, false
}

// drainHints non-blockingly consumes up to max(len(ready), 1) hints so
// neither Resync nor TopicReady wakeups are lost or starved during multi-round
// bursts (on both buffered and unbuffered channels), while bounding work
// against continuous producers.
func drainHints(ready <-chan store.Hint) (<-chan store.Hint, bool, bool) {
	if ready == nil {
		return nil, false, false
	}
	sawReady, resync := false, false
	for range max(len(ready), 1) {
		select {
		case h, ok := <-ready:
			if !ok {
				return nil, sawReady, resync
			}
			if h.IsResync() {
				resync = true
			} else {
				sawReady = true
			}
		default:
			return ready, sawReady, resync
		}
	}
	return ready, sawReady, resync
}

// maxWait bounds one timed wait. Due is a persisted wall time, and the wall
// Clock's timers count awake time only, so a machine that sleeps through a
// Due would otherwise wake the loop the whole sleep late (kernel.Clock).
const maxWait = time.Minute

// wait blocks until something may be claimable and reports a Resync. A
// non-zero next, the round's first Due after its now, arms a Clock timer of
// at most maxWait; a wait that ends before next is just another round.
// An item already due that the round left is waiting for its FenceKey:
// the commit that frees the key hints ready, and a holder that dies brings
// a Resync.
func (u ClaimLoop) wait(ctx context.Context, ready <-chan store.Hint, next time.Time) (<-chan store.Hint, bool) {
	var due <-chan time.Time
	if !next.IsZero() {
		t := u.Clock.NewTimer(min(next.Sub(u.Clock.Now()), maxWait))
		defer t.Stop()
		due = t.C()
	}
	select {
	case <-ctx.Done():
	case <-u.Process.yield:
	case <-due:
	case <-u.Process.released:
	case h, ok := <-ready:
		if !ok {
			return nil, false
		}
		return ready, h.IsResync()
	}
	return ready, false
}

func skippable(err error) bool {
	return errors.Is(err, domain.ErrNotClaimable) || errors.Is(err, domain.ErrStaleAttempt) ||
		errors.Is(err, store.ErrLeaseHeld) || errors.Is(err, domain.ErrNotDue) ||
		errors.Is(err, domain.ErrTerminal) || errors.Is(err, ErrNotFound) ||
		errors.Is(err, store.ErrProcessStopped)
}
