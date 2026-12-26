package app

import (
	"context"
	"errors"
	"slices"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/testkit/logicalclock"
	"github.com/mochyai/mochy/internal/work/domain"
)

// runLoop runs p's claim loop. Inside a synctest bubble a goroutine left
// behind fails the test, so the loop is stopped and awaited at cleanup;
// stop and done let a test do that earlier.
func runLoop(t *testing.T, e *env, p *Process) (stop func(), done <-chan struct{}) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	d := make(chan struct{})
	go func() { defer close(d); e.loop(p).Run(ctx) }()
	t.Cleanup(func() { cancel(); <-d })
	return cancel, d
}

func TestClaimLoopRunsDueItems(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		e := newEnv(t, noop, 2)
		ids := []domain.ItemID{e.enqueue(t, ""), e.enqueue(t, ""), e.enqueue(t, "")}
		runLoop(t, e, e.process("h1"))
		synctest.Wait()
		for _, id := range ids {
			if s := e.items.item(id); s.State != domain.Succeeded {
				t.Fatalf("item %s is %v, want Succeeded", id, s.State)
			}
		}
	})
}

// TestClaimLoopWaitsForDue: an item due later is not claimed, and costs
// no read, before its Due; the first moment the clock reaches it, it runs.
func TestClaimLoopWaitsForDue(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		e := newEnv(t, noop, 1)
		due := testStart.Add(time.Minute)
		id, _, _ := e.queue().EnqueueTx(context.Background(), nil, EnqueueReq{Kind: "k", Payload: []byte("p"), Due: due})
		runLoop(t, e, e.process("h1"))
		synctest.Wait()
		first := e.reads()
		e.idle(time.Minute - time.Nanosecond)
		if s := e.items.item(id); s.State != domain.Scheduled || e.reads() != first {
			t.Fatalf("a nanosecond before Due: state %v, %d reads after %d", s.State, e.reads(), first)
		}
		e.clock.AdvanceTo(due)
		synctest.Wait()
		if s := e.items.item(id); s.State != domain.Succeeded {
			t.Fatalf("at Due: state %v, want Succeeded", s.State)
		}
	})
}

// timerLog is a Clock that records the duration of every timer armed on it.
type timerLog struct {
	*logicalclock.Clock
	mu   sync.Mutex
	arms []time.Duration
}

func (c *timerLog) NewTimer(d time.Duration) kernel.Timer {
	c.mu.Lock()
	c.arms = append(c.arms, d)
	c.mu.Unlock()
	return c.Clock.NewTimer(d)
}

func (c *timerLog) longest() time.Duration {
	c.mu.Lock()
	defer c.mu.Unlock()
	return slices.Max(c.arms)
}

// TestClaimLoopBoundsEachWait: a wait for a distant Due arms no timer
// longer than a minute and looks again when it fires, so a machine that
// slept past the Due is late by at most a minute, not by the whole sleep.
func TestClaimLoopBoundsEachWait(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		e := newEnv(t, noop, 1)
		due := testStart.Add(time.Hour)
		id, _, _ := e.queue().EnqueueTx(context.Background(), nil, EnqueueReq{Kind: "k", Payload: []byte("p"), Due: due})
		clock := &timerLog{Clock: e.clock}
		l := e.loop(e.process("h1"))
		l.Clock = clock
		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan struct{})
		go func() { defer close(done); l.Run(ctx) }()
		t.Cleanup(func() { cancel(); <-done })
		synctest.Wait()
		first := e.reads()
		e.idle(time.Minute)
		if got := e.reads(); got <= first {
			t.Fatalf("a minute into a wait for a Due an hour away: %d reads after %d, want another look", got, first)
		}
		if got := clock.longest(); got > time.Minute {
			t.Fatalf("armed a %v timer, want at most a minute", got)
		}
		e.clock.AdvanceTo(due)
		synctest.Wait()
		if s := e.items.item(id); s.State != domain.Succeeded {
			t.Fatalf("at Due: state %v, want Succeeded", s.State)
		}
	})
}

// A holder whose process died is taken over: gen moves on by one, the old
// attempt is recorded Abandoned, and the old holder's End fails.
func TestTakeOverMovesGen(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		e := newEnv(t, noop, 1)
		id := e.enqueue(t, "")
		old := e.claimAs(t, "crashed", id)
		e.items.kill("crashed")
		runLoop(t, e, e.process("h2"))
		synctest.Wait()
		if s := e.items.item(id); s.State != domain.Succeeded {
			t.Fatalf("state %v, want Succeeded after the takeover", s.State)
		}
		_, recs, _ := e.items.Get(context.Background(), RefID(id))
		if len(recs) != 2 || recs[0].Outcome.Kind != domain.OutcomeAbandoned || recs[0].LeaseGen != old.Lease.Gen {
			t.Fatalf("records %+v", recs)
		}
		if recs[1].LeaseGen != old.Lease.Gen+1 || recs[1].Holder != "h2" || recs[1].No != 2 {
			t.Fatalf("new attempt %+v", recs[1])
		}
		_, err := e.items.End(context.Background(), old.No, old.Lease, domain.Outcome{Kind: domain.OutcomeSucceeded}, e.clock.Now(), testKindSpec())
		if !errors.Is(err, ErrLeaseLost) {
			t.Fatalf("zombie End: %v, want ErrLeaseLost as the store's fenced End", err)
		}
	})
}

// Drain closes Yield; a handler yielding in time is ended Yielded by
// itself, and no item is claimed afterwards.
func TestDrainStopsClaiming(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		started := make(chan domain.ItemID, 4)
		e := newEnv(t, handlerFunc(func(_ context.Context, in AttemptInput) domain.Outcome {
			started <- in.ItemID
			<-in.Yield
			return domain.Outcome{Kind: domain.OutcomeYielded}
		}), 1)
		p := e.process("h1")
		first := e.enqueue(t, "")
		_, done := runLoop(t, e, p)
		<-started
		second := e.enqueue(t, "")
		if forced := (Drain{Process: p}).Do(context.Background(), time.Second); forced != 0 {
			t.Fatalf("forced %d", forced)
		}
		<-done
		if s := e.items.item(first); s.State != domain.Scheduled || s.Failures != 0 {
			t.Fatalf("first: %v failures %d", s.State, s.Failures)
		}
		if s := e.items.item(second); s.No != 0 {
			t.Fatalf("second claimed after drain: No %d", s.No)
		}
		if !p.Draining() {
			t.Fatal("not draining")
		}
	})
}

// TestAbandonCancelsInFlightCommit: a handler ignoring Yield is abandoned
// when grace runs out: cancelled with ErrDraining, End is never called and
// the item stays Running; once the host Retires the process, the next
// claim takes it over and counts a retry as after a crash.
func TestAbandonCancelsInFlightCommit(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		started, cause := make(chan struct{}), make(chan error, 1)
		h := handlerFunc(func(ctx context.Context, in AttemptInput) domain.Outcome {
			close(started)
			<-ctx.Done()
			cause <- context.Cause(ctx)
			return domain.Outcome{Kind: domain.OutcomeYielded}
		})
		e := newEnv(t, h, 1)
		p := e.process("h1")
		id := e.enqueue(t, "")
		in, done := e.start(t, p, id)
		<-started
		if forced := (Drain{Process: p}).Do(context.Background(), 10*time.Millisecond); forced != 1 {
			t.Fatalf("forced %d", forced)
		}
		if got := <-cause; !errors.Is(got, ErrDraining) {
			t.Fatalf("cause %v, want ErrDraining", got)
		}
		<-done
		if ends := e.items.endCalls(); len(ends) != 0 {
			t.Fatalf("End calls %+v, want none on a forced drain", ends)
		}
		s := e.items.item(id)
		if s.State != domain.Running {
			t.Fatalf("state %v, want Running until the process is retired", s.State)
		}
		e.items.kill("h1")
		next := e.claimAs(t, "h2", id)
		if s := e.items.item(id); s.Failures != 1 || next.No != in.No+1 {
			t.Fatalf("takeover: failures %d no %d; want a counted retry of attempt %d", s.Failures, next.No, in.No)
		}
	})
}

// An attempt that yields within grace (docs-3#44) ends Yielded under its
// own lease: the item is rescheduled with no retry counted, and the next
// claim takes attempt No+1 without a takeover.
func TestDrainInBudgetCountsNoRetry(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := handlerFunc(func(_ context.Context, in AttemptInput) domain.Outcome {
			<-in.Yield
			return domain.Outcome{Kind: domain.OutcomeYielded}
		})
		e := newEnv(t, h, 1)
		p := e.process("h1")
		id := e.enqueue(t, "")
		_, done := e.start(t, p, id)
		if forced := (Drain{Process: p}).Do(context.Background(), time.Second); forced != 0 {
			t.Fatalf("forced %d, want the attempt to yield in budget", forced)
		}
		<-done
		if s := e.items.item(id); s.State != domain.Scheduled || s.Failures != 0 {
			t.Fatalf("state %v failures %d; want Scheduled with no retry", s.State, s.Failures)
		}
	})
}

// orphan makes id a Running item of "h1" that no attempt runs and whose
// key the store has let go, as after an end whose redo ran out.
func (e *env) orphan(t *testing.T, id domain.ItemID) {
	t.Helper()
	old := e.claimAs(t, "h1", id)
	e.items.mu.Lock()
	e.items.leases[old.Lease.Key].held = false
	e.items.orphanOf = "h1"
	e.items.mu.Unlock()
}

// TestResyncTakesOverOrphans: on a Resync the claim round takes over a
// Running item of this identity that no local attempt runs (an end whose
// redo ran out, its key since let go by the store).
func TestResyncTakesOverOrphans(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		e := newEnv(t, noop, 1)
		p := e.process("h1")
		id := e.enqueue(t, "")
		e.orphan(t, id)
		runLoop(t, e, p)
		synctest.Wait()
		if s := e.items.item(id); s.State != domain.Running {
			t.Fatalf("state %v before any Resync; an orphan is read only on one", s.State)
		}
		e.hints.resync()
		synctest.Wait()
		if s := e.items.item(id); s.State != domain.Succeeded {
			t.Fatalf("orphan state %v after the Resync, want Succeeded", s.State)
		}
		_, recs, _ := e.items.Get(context.Background(), RefID(id))
		if len(recs) != 2 || recs[0].Outcome.Kind != domain.OutcomeAbandoned {
			t.Fatalf("records %+v; want the orphaned attempt Abandoned, then a new one", recs)
		}
	})
}

// TestIdleLoopReadsNothing: with nothing due and no Hint, a waiting loop
// reads nothing at all, however long it waits: nothing polls.
func TestIdleLoopReadsNothing(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		e := newEnv(t, noop, 1)
		runLoop(t, e, e.process("h1"))
		synctest.Wait()
		before := e.reads()
		e.idle(24 * time.Hour)
		if got := e.reads(); got != before {
			t.Fatalf("an idle loop read %d times in a day", got-before)
		}
	})
}

// TestWakeReadsOnce: a wake that finds nothing to claim costs one read,
// the round's: its NextDue arms the timer, so the wait reads nothing.
func TestWakeReadsOnce(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		e := newEnv(t, noop, 1)
		due := testStart.Add(time.Minute)
		id, _, _ := e.queue().EnqueueTx(context.Background(), nil, EnqueueReq{Kind: "k", Payload: []byte("p"), Due: due})
		runLoop(t, e, e.process("h1"))
		synctest.Wait()
		before := e.reads()
		e.hints.ready(due)
		synctest.Wait()
		e.idle(30 * time.Second)
		if got := e.reads() - before; got != 1 {
			t.Fatalf("a wake with nothing due read %d times, want 1", got)
		}
		e.clock.AdvanceTo(due)
		synctest.Wait()
		if s := e.items.item(id); s.State != domain.Succeeded {
			t.Fatalf("state %v, want the timer armed by the round's NextDue to claim it", s.State)
		}
	})
}

// TestLostReadyHintCaughtByResync: an item whose ready Hint was lost stays
// unclaimed (nothing polls) until the Resync the store sends for a lost
// Hint, whose round claims it.
func TestLostReadyHintCaughtByResync(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		e := newEnv(t, noop, 1)
		runLoop(t, e, e.process("h1"))
		synctest.Wait()
		id := e.enqueue(t, "") // the fake publishes no Hint: it is lost
		e.idle(time.Hour)
		if s := e.items.item(id).State; s != domain.Scheduled {
			t.Fatalf("claimed without a Hint or Resync: %v", s)
		}
		e.hints.resync()
		synctest.Wait()
		if s := e.items.item(id).State; s != domain.Succeeded {
			t.Fatalf("state %v after the Resync, want Succeeded", s)
		}
	})
}

// TestResyncWhileBusyKeepsOrphans: a Resync that arrives while every slot
// is busy is kept until a slot frees, and that round takes the orphan over.
func TestResyncWhileBusyKeepsOrphans(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		gate := make(chan struct{})
		var blocker domain.ItemID
		e := newEnv(t, handlerFunc(func(_ context.Context, in AttemptInput) domain.Outcome {
			if in.ItemID == blocker {
				<-gate
			}
			return domain.Outcome{Kind: domain.OutcomeSucceeded}
		}), 1)
		orphan := e.enqueue(t, "")
		e.orphan(t, orphan)
		blocker = e.enqueue(t, "")
		runLoop(t, e, e.process("h1"))
		synctest.Wait()
		if s := e.items.item(blocker).State; s != domain.Running {
			t.Fatalf("blocker state %v, want Running", s)
		}
		e.hints.resync()
		e.idle(time.Minute)
		if s := e.items.item(orphan).State; s != domain.Running {
			t.Fatalf("orphan state %v while every slot is busy; want Running", s)
		}
		close(gate)
		synctest.Wait()
		if s := e.items.item(orphan).State; s != domain.Succeeded {
			t.Fatalf("orphan state %v once the slot freed, want Succeeded", s)
		}
	})
}

// TestBlockedClaimDoesNotSpin: returning a slot after a failed Acquire does
// not self-wake ClaimLoop into re-reading the same blocked candidate; a
// key held by a live peer is that peer's to free, with a Hint.
func TestBlockedClaimDoesNotSpin(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		e := newEnv(t, noop, 1)
		id := e.enqueue(t, "")
		e.items.leases[e.items.fence(id)] = &fakeLease{holder: "peer", gen: 1, held: true}
		runLoop(t, e, e.process("self"))
		synctest.Wait()
		before := e.reads()
		if before == 0 {
			t.Fatal("the loop never read its candidates")
		}
		e.idle(time.Minute)
		if got := e.reads() - before; got != 0 {
			t.Fatalf("blocked on a live peer's key: %d extra candidate reads without a Hint", got)
		}
		if s := e.items.item(id).State; s != domain.Scheduled {
			t.Fatalf("state %v, want Scheduled behind the peer's key", s)
		}
	})
}

// TestFullBatchClaimsAgainAtOnce: a backlog larger than one claim batch is
// claimed in full on one wake, the round that filled a batch starting the
// next without waiting for a Hint (old system: TestFullBatchClaimsAgainAtOnce).
// The handlers hold their slots, so no freed slot wakes the loop either.
func TestFullBatchClaimsAgainAtOnce(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		gate := make(chan struct{})
		defer close(gate)
		e := newEnv(t, handlerFunc(func(context.Context, AttemptInput) domain.Outcome {
			<-gate
			return domain.Outcome{Kind: domain.OutcomeSucceeded}
		}), 10)
		opts := testOpts()
		opts.ClaimBatch = 2
		p := NewProcess(newFakeLive("h1"), opts)
		runLoop(t, e, p)
		synctest.Wait()
		var ids []domain.ItemID
		for range 5 {
			ids = append(ids, e.enqueue(t, ""))
		}
		e.hints.ready(testStart)
		synctest.Wait()
		for _, id := range ids {
			if s := e.items.item(id).State; s != domain.Running {
				t.Fatalf("item %s is %v after one wake for a backlog of %d with batches of %d; want every one claimed", id, s, len(ids), opts.ClaimBatch)
			}
		}
	})
}

// TestContendedFullBatchReReadsBehindPeers: if a full candidate batch claims
// zero items because a peer took those items/fence keys between Candidates and
// Acquire, the loop re-reads once to claim free due items behind the batch
// instead of parking until a later Hint.
func TestContendedFullBatchReReadsBehindPeers(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		spec := testKindSpec()
		spec.FenceKey = func(_ domain.ItemID, payload []byte) string { return string(payload) }
		e := &env{clock: logicalclock.New(testStart.Add(time.Millisecond)), kinds: NewRegistry(), hints: newFakeHints()}
		if err := e.kinds.Register(KindReg{Name: "k", Spec: spec, Handler: noop, MaxConcurrent: 4}); err != nil {
			t.Fatal(err)
		}
		e.items = newFakeItems(e.kinds.Spec, e.clock)
		q := e.queue()
		first, _, _ := q.EnqueueTx(context.Background(), nil, EnqueueReq{Kind: "k", Payload: []byte("shared"), Due: testStart})
		second, _, _ := q.EnqueueTx(context.Background(), nil, EnqueueReq{Kind: "k", Payload: []byte("shared"), Due: testStart.Add(time.Microsecond)})
		behind, _, _ := q.EnqueueTx(context.Background(), nil, EnqueueReq{Kind: "k", Payload: []byte("free"), Due: testStart.Add(2 * time.Microsecond)})

		// Simulate a peer claiming the first item on "shared" right after our
		// Candidates read returned [first, second] (full batch of 2) and before
		// our first Acquire runs.
		raced := false
		items := &hookItems{
			Items: e.items,
			onAcquire: func(id domain.ItemID) {
				if raced {
					return
				}
				raced = true
				e.claimAs(t, "peer", first)
			},
		}
		opts := testOpts()
		opts.ClaimBatch = 2
		p := NewProcess(newFakeLive("h1"), opts)
		l := e.loop(p)
		l.Items = items
		l.Attempt.Items = items
		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan struct{})
		go func() { defer close(done); l.Run(ctx) }()
		t.Cleanup(func() { cancel(); <-done })
		synctest.Wait()

		if s := e.items.item(behind).State; s != domain.Succeeded {
			t.Fatalf("item %s behind contended batch is %v, want Succeeded", behind, s)
		}
		if s := e.items.item(second).State; s != domain.Scheduled {
			t.Fatalf("item %s on peer's key is %v, want Scheduled", second, s)
		}
	})
}

// TestOscillatingPersistentlyBlockedBatchParks: if Candidates returns
// oscillating subsets of persistently blocked due items (for example {A, B}
// then {B, C} then {A, B} when >limit items share a Due timestamp), the loop
// must stop re-reading once no unseen IDs appear and park in wait instead of
// busy-spinning.
func TestOscillatingPersistentlyBlockedBatchParks(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		spec := testKindSpec()
		spec.FenceKey = func(_ domain.ItemID, payload []byte) string { return string(payload) }
		e := &env{clock: logicalclock.New(testStart.Add(time.Millisecond)), kinds: NewRegistry(), hints: newFakeHints()}
		if err := e.kinds.Register(KindReg{Name: "k", Spec: spec, Handler: noop, MaxConcurrent: 4}); err != nil {
			t.Fatal(err)
		}
		e.items = newFakeItems(e.kinds.Spec, e.clock)
		q := e.queue()
		// A non-work lease (simulated via another item on the same fence key)
		// keeps all three due items persistently unclaimable with ErrLeaseHeld.
		holder, _, _ := q.EnqueueTx(context.Background(), nil, EnqueueReq{Kind: "k", Payload: []byte("blocked"), Due: testStart})
		e.claimAs(t, "peer", holder)
		a, _, _ := q.EnqueueTx(context.Background(), nil, EnqueueReq{Kind: "k", Payload: []byte("blocked"), Due: testStart})
		b, _, _ := q.EnqueueTx(context.Background(), nil, EnqueueReq{Kind: "k", Payload: []byte("blocked"), Due: testStart})
		c, _, _ := q.EnqueueTx(context.Background(), nil, EnqueueReq{Kind: "k", Payload: []byte("blocked"), Due: testStart})

		viewOf := func(id domain.ItemID) domain.ClaimableView {
			return domain.ClaimableView{ID: id, Kind: "k", Due: testStart, FenceKey: "blocked"}
		}
		var calls int
		items := &hookItems{
			Items: e.items,
			onCandidates: func() (Round, error) {
				calls++
				if calls%2 == 1 {
					return Round{Due: []domain.ClaimableView{viewOf(a), viewOf(b)}}, nil
				}
				return Round{Due: []domain.ClaimableView{viewOf(b), viewOf(c)}}, nil
			},
		}
		opts := testOpts()
		opts.ClaimBatch = 2
		p := NewProcess(newFakeLive("h1"), opts)
		l := e.loop(p)
		l.Items = items
		l.Attempt.Items = items
		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan struct{})
		go func() { defer close(done); l.Run(ctx) }()
		t.Cleanup(func() { cancel(); <-done })

		// synctest.Wait returns only once ClaimLoop parks in u.wait.
		synctest.Wait()
		// Round 1 sees {a, b} (unseen), round 2 sees {b, c} (c unseen),
		// round 3 sees {a, b} (all already seen) and parks.
		if calls != 3 {
			t.Fatalf("Candidates called %d times, want 3 before parking", calls)
		}
	})
}

type hookItems struct {
	Items
	onCandidates func() (Round, error)
	onAcquire    func(domain.ItemID)
	onAcquireErr func(domain.ItemID) error
	onOrphans    func(kinds []domain.KindName, exclude []domain.ItemID, after OrphanCursor, limit int) (OrphanPage, error)
}

func (h *hookItems) Candidates(ctx context.Context, kinds []domain.KindName, now time.Time, limit int) (Round, error) {
	if h.onCandidates != nil {
		return h.onCandidates()
	}
	return h.Items.Candidates(ctx, kinds, now, limit)
}

func (h *hookItems) Acquire(ctx context.Context, id domain.ItemID, now time.Time, spec domain.KindSpec) (AttemptInput, error) {
	if h.onAcquire != nil {
		h.onAcquire(id)
	}
	if h.onAcquireErr != nil {
		if err := h.onAcquireErr(id); err != nil {
			return AttemptInput{}, err
		}
	}
	return h.Items.Acquire(ctx, id, now, spec)
}

func (h *hookItems) Orphans(ctx context.Context, kinds []domain.KindName, exclude []domain.ItemID, after OrphanCursor, limit int) (OrphanPage, error) {
	if h.onOrphans != nil {
		return h.onOrphans(kinds, exclude, after, limit)
	}
	return h.Items.Orphans(ctx, kinds, exclude, after, limit)
}

// TestOrphansCursorAdvancesPastBlockedPagesWithoutSpinning verifies that when
// the first pages of an orphan pass contain only ErrLeaseHeld orphans (claimed
// == 0), ClaimLoop persists its keyset cursor across rounds without requiring
// another Resync, claims trailing claimable orphans on later pages, and parks
// cleanly once the full pass finishes (zero busy-spin).
func TestOrphansCursorAdvancesPastBlockedPagesWithoutSpinning(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		e := newEnv(t, noop, 4)
		opts := testOpts()
		opts.ClaimBatch = 2
		p := NewProcess(newFakeLive("h1"), opts)

		// Seed 5 orphans: first 4 still hold their lease (Acquire -> ErrLeaseHeld),
		// 5th has its lease released (claimable!). With ClaimBatch=2, pages 1 & 2
		// claim 0 items, yet the cursor must advance to page 3 and claim #5, then
		// stop cleanly without spinning on the 4 ErrLeaseHeld items.
		var blocked []domain.ItemID
		for range 4 {
			e.clock.AdvanceTo(e.clock.Now().Add(time.Millisecond))
			id := e.enqueue(t, "")
			e.claimAs(t, "h1", id) // lease stays held -> ErrLeaseHeld
			blocked = append(blocked, id)
		}
		e.clock.AdvanceTo(e.clock.Now().Add(time.Millisecond))
		claimable := e.enqueue(t, "")
		e.orphan(t, claimable) // lease released -> claimable

		var orphanCalls int
		items := &hookItems{
			Items: e.items,
			onOrphans: func(kinds []domain.KindName, exclude []domain.ItemID, after OrphanCursor, limit int) (OrphanPage, error) {
				orphanCalls++
				return e.items.Orphans(context.Background(), kinds, exclude, after, limit)
			},
		}
		l := e.loop(p)
		l.Items = items
		l.Attempt.Items = items
		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan struct{})
		go func() { defer close(done); l.Run(ctx) }()
		t.Cleanup(func() { cancel(); <-done })
		synctest.Wait()

		e.hints.resync()
		synctest.Wait()

		if s := e.items.item(claimable).State; s != domain.Succeeded {
			t.Fatalf("trailing claimable orphan = %v, want Succeeded", s)
		}
		for _, id := range blocked {
			if s := e.items.item(id).State; s != domain.Running {
				t.Fatalf("held orphan %s = %v, want Running", id, s)
			}
		}
		// Must have taken 3 bounded pages (2 + 2 + 1) and then parked cleanly.
		if orphanCalls != 3 {
			t.Fatalf("Orphans called %d times, want 3 (bounded pass, zero spin)", orphanCalls)
		}
		e.idle(time.Minute)
		if orphanCalls != 3 {
			t.Fatalf("Orphans spun after pass completed: %d calls", orphanCalls)
		}
	})
}

// TestOrphansAdvancesAcrossRoundPageBudget verifies that even when >maxOrphanPagesPerRound
// pages of active items precede a real orphan (simulated by ignoring exclude in
// the hook so Go-side activeMask filters them out), ClaimLoop persists its
// cursor across rounds and still finds the trailing orphan without another Resync.
func TestOrphansAdvancesAcrossRoundPageBudget(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		gate := make(chan struct{})
		defer close(gate)
		const activeCount = maxOrphanPagesPerRound*2 + 3
		e := newEnv(t, handlerFunc(func(_ context.Context, in AttemptInput) domain.Outcome {
			if string(in.Payload) == "hold" {
				<-gate
			}
			return domain.Outcome{Kind: domain.OutcomeSucceeded}
		}), activeCount+2)
		opts := testOpts()
		opts.ClaimBatch = 2
		p := NewProcess(newFakeLive("h1"), opts)

		// Enqueue activeCount healthy items that stay running, then 1 orphan behind them.
		for range activeCount {
			e.clock.AdvanceTo(e.clock.Now().Add(time.Millisecond))
			_, _, _ = e.queue().EnqueueTx(context.Background(), nil, EnqueueReq{Kind: "k", Payload: []byte("hold"), Due: e.clock.Now()})
		}
		// Force fakeItems.Orphans to ignore exclude so Go-side filtering must
		// walk through all active items page by page across >maxOrphanPagesPerRound.
		items := &hookItems{
			Items: e.items,
			onOrphans: func(kinds []domain.KindName, _ []domain.ItemID, after OrphanCursor, limit int) (OrphanPage, error) {
				return e.items.Orphans(context.Background(), kinds, nil, after, limit)
			},
		}
		l := e.loop(p)
		l.Items = items
		l.Attempt.Items = items
		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan struct{})
		go func() { defer close(done); l.Run(ctx) }()
		t.Cleanup(func() { cancel(); <-done })
		synctest.Wait()

		e.clock.AdvanceTo(e.clock.Now().Add(time.Millisecond))
		orphanID := e.enqueue(t, "")
		e.orphan(t, orphanID)
		e.hints.resync()
		synctest.Wait()

		if s := e.items.item(orphanID).State; s != domain.Succeeded {
			t.Fatalf("trailing orphan behind >maxOrphanPagesPerRound active items = %v, want Succeeded", s)
		}
	})
}

// TestOrphansBusyKindDoesNotStarveFreeKind verifies that when kind "busy" has
// zero free slots and pending orphans, kind "free"'s orphans are still scanned
// and claimed immediately, and "busy"'s orphans are claimed as soon as its slot
// frees.
func TestOrphansBusyKindDoesNotStarveFreeKind(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		gate := make(chan struct{})
		var blocker domain.ItemID
		e := &env{clock: logicalclock.New(testStart), kinds: NewRegistry(), hints: newFakeHints()}
		if err := e.kinds.Register(KindReg{
			Name: "busy", Spec: testKindSpec(), MaxConcurrent: 1,
			Handler: handlerFunc(func(_ context.Context, in AttemptInput) domain.Outcome {
				if in.ItemID == blocker {
					<-gate
				}
				return domain.Outcome{Kind: domain.OutcomeSucceeded}
			}),
		}); err != nil {
			t.Fatal(err)
		}
		if err := e.kinds.Register(KindReg{Name: "free", Spec: testKindSpec(), MaxConcurrent: 2, Handler: noop}); err != nil {
			t.Fatal(err)
		}
		e.items = newFakeItems(e.kinds.Spec, e.clock)
		q := e.queue()
		p := e.process("h1")

		busyOrphan, _, _ := q.EnqueueTx(context.Background(), nil, EnqueueReq{Kind: "busy", Payload: []byte("p")})
		e.orphan(t, busyOrphan)
		freeOrphan, _, _ := q.EnqueueTx(context.Background(), nil, EnqueueReq{Kind: "free", Payload: []byte("p")})
		e.orphan(t, freeOrphan)
		blocker, _, _ = q.EnqueueTx(context.Background(), nil, EnqueueReq{Kind: "busy", Payload: []byte("p")})

		runLoop(t, e, p)
		synctest.Wait()
		if s := e.items.item(blocker).State; s != domain.Running {
			t.Fatalf("blocker = %v, want Running", s)
		}

		e.hints.resync()
		synctest.Wait()
		if s := e.items.item(freeOrphan).State; s != domain.Succeeded {
			t.Fatalf("free kind orphan = %v while busy kind saturated, want Succeeded", s)
		}
		if s := e.items.item(busyOrphan).State; s != domain.Running {
			t.Fatalf("busy kind orphan = %v while busy kind saturated, want Running", s)
		}

		close(gate)
		synctest.Wait()
		if s := e.items.item(busyOrphan).State; s != domain.Succeeded {
			t.Fatalf("busy kind orphan = %v after slot freed, want Succeeded", s)
		}
	})
}

// TestOrphansExcludesClaimingItems verifies that items currently in p.claiming
// (between ClaimLocal/ClaimLoop take and RunAttempt register) are included in
// activeForKind and activeMask so they are never treated as orphans.
func TestOrphansExcludesClaimingItems(t *testing.T) {
	e := newEnv(t, noop, 2)
	p := e.process("h1")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	p.start(ctx, e.kinds)
	id := e.enqueue(t, "")
	if _, ok := p.take("k", id); !ok {
		t.Fatal("take = false")
	}
	defer func() {
		p.untake("k", id)
		p.close()
	}()
	if got := p.activeForKind("k", 10); !slices.Contains(got, id) {
		t.Fatalf("activeForKind = %v, want %s", got, id)
	}
	mask := p.activeMask([]domain.ClaimableView{{ID: id, Kind: "k", State: domain.Running}})
	if len(mask) != 1 || !mask[0] {
		t.Fatalf("activeMask = %v, want [true]", mask)
	}
}

// TestOrphansAcquireErrorBacksOffAndAdvancesCursor verifies two invariants when
// an orphan on page 1 fails Acquire with a non-skippable error:
//  1. ClaimLoop backs off via ReadRetryDelay instead of tight-looping.
//  2. The cursor advances past the failing item on the next round so trailing
//     claimable orphans are never starved, and only after the pass finishes is
//     the kind re-armed from cursor zero to retry the failed item.
func TestOrphansAcquireErrorBacksOffAndAdvancesCursor(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		goodStarted := make(chan struct{}, 1)
		goodGate := make(chan struct{})
		releaseGood := sync.OnceFunc(func() { close(goodGate) })
		defer releaseGood()
		var good domain.ItemID
		e := newEnv(t, handlerFunc(func(_ context.Context, in AttemptInput) domain.Outcome {
			if in.ItemID == good {
				select {
				case goodStarted <- struct{}{}:
				default:
				}
				<-goodGate
			}
			return domain.Outcome{Kind: domain.OutcomeSucceeded}
		}), 4)
		opts := testOpts()
		opts.ClaimBatch = 1
		p := NewProcess(newFakeLive("h1"), opts)

		e.clock.AdvanceTo(e.clock.Now().Add(time.Millisecond))
		bad := e.enqueue(t, "")
		e.orphan(t, bad)
		e.clock.AdvanceTo(e.clock.Now().Add(time.Millisecond))
		good = e.enqueue(t, "")
		e.orphan(t, good)

		var mu sync.Mutex
		failBad := true
		badTries, orphanCalls := 0, 0
		items := &hookItems{
			Items: e.items,
			onOrphans: func(kinds []domain.KindName, exclude []domain.ItemID, after OrphanCursor, limit int) (OrphanPage, error) {
				mu.Lock()
				orphanCalls++
				mu.Unlock()
				return e.items.Orphans(context.Background(), kinds, exclude, after, limit)
			},
			onAcquireErr: func(id domain.ItemID) error {
				mu.Lock()
				defer mu.Unlock()
				if id == bad {
					badTries++
					if failBad {
						return errors.New("transient acquire error")
					}
				}
				return nil
			},
		}
		l := e.loop(p)
		l.Items = items
		l.Attempt.Items = items
		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan struct{})
		go func() { defer close(done); l.Run(ctx) }()
		t.Cleanup(func() { cancel(); <-done })
		synctest.Wait()

		// Resync triggers page 1 (bad). Acquire fails -> must back off via
		// ReadRetryDelay(1), NOT tight-loop.
		e.hints.resync()
		synctest.Wait()
		mu.Lock()
		gotBadTries, gotCalls := badTries, orphanCalls
		mu.Unlock()
		if gotBadTries != 1 || gotCalls != 1 {
			t.Fatalf("after first Acquire failure: badTries=%d orphanCalls=%d, want 1, 1 (must back off)", gotBadTries, gotCalls)
		}
		select {
		case <-goodStarted:
			t.Fatal("good started before ReadRetryDelay(1)")
		default:
		}

		// After ReadRetryDelay(1), round 2 must advance the cursor past bad and
		// start good (zero starvation), keeping bad re-armed behind ReadRetryDelay(2).
		e.idle(kernel.ReadRetryDelay(1))
		select {
		case <-goodStarted:
		default:
			t.Fatal("good did not start after cursor advance (starved by failing bad)")
		}
		mu.Lock()
		gotBadTries = badTries
		mu.Unlock()
		if gotBadTries != 1 {
			t.Fatalf("badTries during page 2 advance = %d, want 1", gotBadTries)
		}

		// After ReadRetryDelay(2), the fresh pass retries bad (still failing ->
		// backs off again to ReadRetryDelay(3)).
		e.idle(kernel.ReadRetryDelay(2))
		mu.Lock()
		gotBadTries = badTries
		mu.Unlock()
		if gotBadTries != 2 {
			t.Fatalf("badTries after re-armed pass = %d, want 2", gotBadTries)
		}

		// Clear the fault and advance ReadRetryDelay(3): bad now succeeds, then
		// release good and confirm the loop parks cleanly with zero further spin.
		mu.Lock()
		failBad = false
		mu.Unlock()
		e.idle(kernel.ReadRetryDelay(3))
		if s := e.items.item(bad).State; s != domain.Succeeded {
			t.Fatalf("bad after recovery = %v, want Succeeded", s)
		}
		releaseGood()
		synctest.Wait()
		if s := e.items.item(good).State; s != domain.Succeeded {
			t.Fatalf("good after gate release = %v, want Succeeded", s)
		}
		mu.Lock()
		callsAfterRecovery := orphanCalls
		mu.Unlock()
		e.idle(time.Minute)
		mu.Lock()
		callsAfterIdle := orphanCalls
		mu.Unlock()
		if callsAfterIdle != callsAfterRecovery {
			t.Fatalf("Orphans spun after recovery: %d -> %d", callsAfterRecovery, callsAfterIdle)
		}
	})
}

// TestActiveForKindMarksClaimingBeyondSlotCap verifies that even when the
// number of running slots and claiming entries exceeds activeForKind's SQL
// exclusion cap, every claiming entry of that kind is still marked
// orphanSkipped so releaseUncommitted re-arms an orphan scan.
func TestActiveForKindMarksClaimingBeyondSlotCap(t *testing.T) {
	e := newEnv(t, noop, 8)
	p := e.process("h1")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	p.start(ctx, e.kinds)
	defer p.close()

	// Fill 3 running slots and 2 in-flight claiming entries.
	var slotIDs []domain.ItemID
	var slots []*slot
	for range 3 {
		id := e.enqueue(t, "")
		if _, ok := p.take("k", id); !ok {
			t.Fatal("take slot = false")
		}
		s, ok := p.register(id, "k", kernel.LeaseRef{}, func(error) {})
		if !ok {
			t.Fatal("register = false")
		}
		slotIDs = append(slotIDs, id)
		slots = append(slots, s)
	}
	c1 := e.enqueue(t, "")
	c2 := e.enqueue(t, "")
	if _, ok := p.take("k", c1); !ok {
		t.Fatal("take c1 = false")
	}
	if _, ok := p.take("k", c2); !ok {
		t.Fatal("take c2 = false")
	}
	defer func() {
		for i, id := range slotIDs {
			p.unregister(id, slots[i])
			p.untake("k", id)
		}
	}()

	// Call activeForKind with cap=1 (smaller than both len(slots)=3 and len(claiming)=2).
	if got := p.activeForKind("k", 1); len(got) != 1 {
		t.Fatalf("activeForKind(cap=1) returned %d IDs, want 1", len(got))
	}
	// Both c1 and c2 must have orphanSkipped=true, so releasing either triggers
	// takeOrphanNotices for kind "k".
	p.releaseUncommitted("k", c1)
	if got := p.takeOrphanNotices(); !slices.Equal(got, []domain.KindName{"k"}) {
		t.Fatalf("takeOrphanNotices after c1 release = %v, want [k]", got)
	}
	p.releaseUncommitted("k", c2)
	if got := p.takeOrphanNotices(); !slices.Equal(got, []domain.KindName{"k"}) {
		t.Fatalf("takeOrphanNotices after c2 release = %v, want [k]", got)
	}
}
