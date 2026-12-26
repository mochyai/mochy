package app

import (
	"context"
	"errors"
	"math/rand/v2"
	"slices"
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
	// orphanKinds tracks kinds needing an orphan scan (armed on Resync or
	// uncommitted ClaimLocal cleanup) and orphanCursors persists each kind's
	// (started_at, id) keyset position across rounds until its pass completes;
	// failures counts the rounds in a row that failed; zeroClaimSeen accumulates
	// candidate IDs across consecutive contended zero-claim full batches so
	// we keep re-reading while new due items surface behind peers without
	// spinning on fixed or oscillating persistently blocked subsets.
	orphanKinds := map[domain.KindName]struct{}{}
	orphanCursors := map[domain.KindName]OrphanCursor{}
	// orphanRearm records kinds where an orphan failed take or Acquire mid-pass
	// (value true for non-skippable Acquire errors). The current pass keeps
	// advancing its cursor so a failing item never starves later pages, then
	// re-arms from cursor zero once !kindMore finishes the pass.
	orphanRearm := map[domain.KindName]bool{}
	orphanRR, failures := 0, 0
	var zeroClaimSeen map[domain.ItemID]struct{}
	for ctx.Err() == nil && !u.Process.Draining() {
		for _, k := range u.Process.takeOrphanNotices() {
			orphanKinds[k] = struct{}{}
			delete(orphanCursors, k)
			delete(orphanRearm, k)
		}
		r := u.round(ctx, orphanKinds, orphanCursors, orphanRearm, &orphanRR)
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
		if resync {
			for _, k := range u.Kinds.Names() {
				orphanKinds[k] = struct{}{}
			}
			clear(orphanCursors)
			clear(orphanRearm)
		}
	}
}

// roundResult is what one claim round found: more is a full batch claimed or
// remaining orphan scan work, so another round should start at once; next is
// the first future Due of the kinds with a free slot (zero for none); failed,
// that a read or an Acquire failed, so the round has to be tried again;
// contended holds the candidate IDs of a full batch that claimed zero items
// solely because of concurrent peer claims/leases.
type roundResult struct {
	more, failed bool
	next         time.Time
	contended    []domain.ItemID
}

// round claims one batch, with this identity's orphans first when any free
// kind is pending an orphan pass. A kind with no free slot waits for a freed
// slot, not for a time. Each candidate is checked and marked under the Process
// lock first, so an item ClaimLocal is claiming, or that runs here, is skipped
// unread. An Acquire that a live holder's key refuses is not a failure: that
// key's commit hints ready when it frees.
func (u ClaimLoop) round(ctx context.Context, orphanKinds map[domain.KindName]struct{}, orphanCursors map[domain.KindName]OrphanCursor, orphanRearm map[domain.KindName]bool, orphanRR *int) roundResult {
	m := u.Process.opts.Metrics
	kinds, slots := u.Process.hasFree()
	if len(kinds) == 0 {
		m.ObserveWorkSchedulerRound("no_slots", u.Clock.Now())
		return roundResult{}
	}
	limit := min(slots, u.Process.opts.ClaimBatch)
	r, err := u.Items.Candidates(ctx, kinds, u.Clock.Now(), limit)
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

	var pendingFree []domain.KindName
	for _, k := range kinds {
		if _, ok := orphanKinds[k]; ok {
			pendingFree = append(pendingFree, k)
		}
	}
	slices.Sort(pendingFree)

	var (
		own          []domain.ClaimableView
		orphanKind   domain.KindName
		kindMore     bool
		orphanFailed bool
		rearmed      bool
		rearmedErr   bool
	)
	if len(pendingFree) > 0 {
		orphanKind = pendingFree[*orphanRR%len(pendingFree)]
		*orphanRR++
		want := min(limit, u.Process.freeForKind(orphanKind))
		if want > 0 {
			var nextCursor OrphanCursor
			own, nextCursor, kindMore, orphanFailed = u.orphansForKind(ctx, orphanKind, orphanCursors[orphanKind], want)
			if orphanFailed {
				res.failed = true
				orphanCursors[orphanKind] = nextCursor
			} else if kindMore {
				orphanCursors[orphanKind] = nextCursor
			} else {
				delete(orphanCursors, orphanKind)
				if failedEarlier, ok := orphanRearm[orphanKind]; ok {
					delete(orphanRearm, orphanKind)
					rearmed = true
					rearmedErr = failedEarlier
				} else {
					delete(orphanKinds, orphanKind)
				}
			}
			views = append(own, views...)
		}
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
				if kindMore || orphanFailed {
					// Keep advancing the cursor through the current pass so a
					// skipped orphan never starves later pages; re-arm from
					// zero once the pass completes.
					if _, exists := orphanRearm[v.Kind]; !exists {
						orphanRearm[v.Kind] = false
					}
				} else {
					orphanKinds[v.Kind] = struct{}{}
				}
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
			res.failed = true
			if i < len(own) {
				if kindMore || orphanFailed {
					orphanRearm[v.Kind] = true
				} else {
					orphanKinds[v.Kind] = struct{}{}
				}
			}
		case !errors.Is(err, store.ErrProcessStopped):
			if i >= len(own) {
				contended++
			}
		}
	}
	if rearmedErr {
		res.failed = true
	}
	fullBatch := len(views)-len(own) == limit
	// Advance orphan pagination independently of claimed > 0 so a page of
	// ErrLeaseHeld or capped active items never stalls discovery of claimable
	// orphans behind it; gate on !res.failed so any read or Acquire failure
	// backs off via ReadRetryDelay instead of tight-looping.
	orphanProgress := !res.failed && (((kindMore || rearmed) && u.Process.freeForKind(orphanKind) > 0) || len(pendingFree) > 1)
	res.more = (claimed > 0 && fullBatch) || orphanProgress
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

const (
	// maxOrphanSQLExclude caps the active-ID slice sent to SQL per orphan page;
	// beyond this bound the keyset cursor loop still filters in Go cleanly.
	maxOrphanSQLExclude = 2048
	// maxOrphanPagesPerRound bounds the number of DB pages scanned for orphans
	// inside one claim round before yielding to the next round with the saved
	// cursor.
	maxOrphanPagesPerRound = 8
	// orphanScanPageSize is the minimum page size when scanning past
	// un-excluded active items so progress stays fast while bounded.
	orphanScanPageSize = 64
)

// orphansForKind scans up to maxOrphanPagesPerRound bounded pages of Running
// items held by this identity for kind starting after after, returning up to
// want inactive orphans (an end Tx whose redo ran out, a claim whose commit
// outcome was unknown), the cursor of the last actually inspected row, whether
// more rows remain in this pass, and whether a read failed.
func (u ClaimLoop) orphansForKind(ctx context.Context, kind domain.KindName, after OrphanCursor, want int) (out []domain.ClaimableView, next OrphanCursor, more bool, failed bool) {
	next = after
	if want <= 0 {
		return nil, next, true, false
	}
	exclude := u.Process.activeForKind(kind, maxOrphanSQLExclude)
	sqlCapped := len(exclude) >= maxOrphanSQLExclude
	for range maxOrphanPagesPerRound {
		if len(out) >= want {
			return out, next, true, false
		}
		pageLimit := want - len(out)
		if sqlCapped && pageLimit < orphanScanPageSize {
			pageLimit = orphanScanPageSize
		}
		page, err := u.Items.Orphans(ctx, []domain.KindName{kind}, exclude, next, pageLimit)
		if err != nil {
			u.Process.opts.Logger.Warn("work: orphans failed", "kind", kind, "err", err)
			return out, next, true, true
		}
		if len(page.Views) == 0 {
			return out, OrphanCursor{}, false, false
		}
		active := u.Process.activeMask(page.Views)
		for i, v := range page.Views {
			next = OrphanCursor{StartedAt: v.StartedAt, ID: v.ID}
			if active[i] {
				continue
			}
			out = append(out, v)
			if len(out) >= want {
				return out, next, page.More || i+1 < len(page.Views), false
			}
		}
		if !page.More {
			return out, OrphanCursor{}, false, false
		}
	}
	return out, next, true, false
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
