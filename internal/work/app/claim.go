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

func (u ClaimLoop) Run(ctx context.Context) {
	m := u.Process.opts.Metrics
	m.SetWorkSchedulerRunning(true)
	defer m.SetWorkSchedulerRunning(false)
	ready := u.Hints.Subscribe(ctx, TopicReady)
	u.Process.start(ctx, u.Kinds)
	defer u.Process.close()
	// orphans stays set from a Resync until every batch has been read
	// and every kind has had a free slot for recovery. failures counts the
	// rounds in a row that failed; zeroClaimSeen accumulates
	// candidate IDs across consecutive contended zero-claim full batches so
	// we keep re-reading while new due items surface behind peers without
	// spinning on fixed or oscillating persistently blocked subsets.
	orphans, failures := false, 0
	var zeroClaimSeen map[domain.ItemID]struct{}
	for ctx.Err() == nil && !u.Process.Draining() {
		r := u.round(ctx, orphans)
		orphans = r.orphans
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
		next := r.next
		if r.failed {
			retry := u.Clock.Now().Add(kernel.ReadRetryDelay(failures))
			if next.IsZero() || retry.Before(next) {
				next = retry
			}
		}
		var resync bool
		ready, resync = u.wait(ctx, ready, next)
		orphans = orphans || resync
	}
}

// roundResult is what one claim round found: more is a full batch claimed,
// so another round should start at once; orphans, that this identity's
// orphans are still to be taken over; next, the first future Due of the
// kinds with a free slot (zero for none); failed, that a read or an
// Acquire failed, so the round has to be tried again; contended holds the
// candidate IDs of a full batch that claimed zero items solely because of
// concurrent peer claims/leases.
type roundResult struct {
	more, orphans, failed bool
	next                  time.Time
	contended             []domain.ItemID
}

// round claims one batch, with this identity's orphans first when orphans
// is set. A kind with no free slot waits for a freed slot, not for a time.
// Each candidate is checked and marked under the Process lock first, so an
// item ClaimLocal is claiming, or that runs here, is skipped unread. An
// Acquire that a live holder's key refuses is not a failure: that key's
// commit hints ready when it frees.
func (u ClaimLoop) round(ctx context.Context, orphans bool) roundResult {
	m := u.Process.opts.Metrics
	kinds, slots := u.Process.hasFree()
	if len(kinds) == 0 {
		m.ObserveWorkSchedulerRound("no_slots", u.Clock.Now())
		return roundResult{orphans: orphans}
	}
	limit := min(slots, u.Process.opts.ClaimBatch)
	r, err := u.Items.Candidates(ctx, kinds, u.Clock.Now(), limit)
	if err != nil {
		u.Process.opts.Logger.Warn("work: candidates failed", "err", err)
		m.ObserveWorkSchedulerRound("error", u.Clock.Now())
		return roundResult{orphans: orphans, failed: true}
	}
	res := roundResult{orphans: orphans}
	if r.HasNext {
		res.next = r.NextDue
	}
	views := append(r.Takeovers, r.Due...)
	rand.Shuffle(len(views), func(i, j int) { views[i], views[j] = views[j], views[i] })
	var batch OrphanBatch
	if orphans {
		batch, res.failed = u.orphans(ctx, kinds)
		// Busy kinds still need a recovery read once a slot frees.
		res.orphans = res.failed || batch.More || len(kinds) < len(u.Kinds.kinds)
		views = append(batch.Items, views...)
	}
	own := batch.Items
	claimed, contended := 0, 0
	orphanProgress := false
	for i, v := range views {
		reg, err := u.Kinds.Lookup(v.Kind)
		if err != nil {
			continue
		}
		run, ok := u.Process.take(v.Kind, v.ID)
		if !ok {
			if i < len(own) {
				res.orphans = true
			}
			continue
		}
		mode := "scheduled"
		if i < len(own) {
			mode = "orphan"
		} else if v.TakeOver() {
			mode = "takeover"
		}
		err = u.claim(run, v.ID, v.FenceKey, reg, mode, v.Due)
		if i < len(own) {
			// A terminal takeover removes a row without starting a handler.
			orphanProgress = orphanProgress || err == nil || errors.Is(err, domain.ErrTerminal) ||
				errors.Is(err, ErrNotFound) || errors.Is(err, domain.ErrNotClaimable)
		}
		switch {
		case err == nil:
			claimed++
		case !skippable(err):
			res.failed = true
			res.orphans = res.orphans || i < len(own)
		case !errors.Is(err, store.ErrProcessStopped):
			if i >= len(own) {
				contended++
			}
		}
	}
	fullBatch := len(views)-len(own) == limit
	res.more = (claimed > 0 && fullBatch) || (batch.More && orphanProgress)
	if claimed == 0 && !res.failed && fullBatch && contended > 0 {
		ids := make([]domain.ItemID, 0, len(views)-len(own))
		for _, v := range views[len(own):] {
			ids = append(ids, v.ID)
		}
		res.contended = ids
	}
	if res.failed {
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
		done()
		u.Process.giveBack(reg.Name, id, false)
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
		defer u.Process.untake(reg.Name, id)
		defer done()
		u.Attempt.Do(held, in, reg)
	}()
	return nil
}

// orphans are the Running items this identity holds that no local attempt
// runs: an end Tx whose redo ran out, a claim whose commit outcome was
// unknown. Their keys are let go by the store's reconciliation. Only kinds
// with a free slot are read, so a busy kind cannot hide another's orphans.
func (u ClaimLoop) orphans(ctx context.Context, kinds []domain.KindName) (batch OrphanBatch, failed bool) {
	active := u.Process.active()
	batch, err := u.Items.Orphans(ctx, kinds, active)
	if err != nil {
		u.Process.opts.Logger.Warn("work: orphans failed", "err", err)
		return OrphanBatch{}, true
	}
	// An attempt can finish while the snapshot is being read. Keep recovery
	// pending so an End failure cannot strand its still-Running item.
	if u.Process.activeChanged(active) {
		batch.More = true
	}
	return batch, false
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
