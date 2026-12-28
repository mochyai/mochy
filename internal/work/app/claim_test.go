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
	"github.com/mochyai/mochy/internal/store"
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
	onOrphans    func(kinds []domain.KindName) ([]domain.ClaimableView, error)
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

func (h *hookItems) Orphans(ctx context.Context, kinds []domain.KindName) ([]domain.ClaimableView, error) {
	if h.onOrphans != nil {
		return h.onOrphans(kinds)
	}
	return h.Items.Orphans(ctx, kinds)
}

// TestOrphansAbove256RecoveredInOnePass verifies that >256 orphans are all
// recovered in a single unpaged Resync pass without a 256-item cap.
func TestOrphansAbove256RecoveredInOnePass(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const total = 300
		gate := make(chan struct{})
		releaseGate := sync.OnceFunc(func() { close(gate) })
		e := newEnv(t, handlerFunc(func(context.Context, AttemptInput) domain.Outcome {
			<-gate
			return domain.Outcome{Kind: domain.OutcomeSucceeded}
		}), total)
		p := e.process("h1")
		ids := make([]domain.ItemID, 0, total)
		for range total {
			id := e.enqueue(t, "")
			e.orphan(t, id)
			ids = append(ids, id)
		}
		runLoop(t, e, p)
		t.Cleanup(releaseGate)
		synctest.Wait()

		e.hints.resync()
		synctest.Wait()
		for _, id := range ids {
			if s := e.items.item(id); s.State != domain.Running || s.No != 2 {
				t.Fatalf("orphan %s = (%v, no=%d), want (Running, no=2) in one pass", id, s.State, s.No)
			}
		}
		releaseGate()
		synctest.Wait()
		for _, id := range ids {
			if s := e.items.item(id); s.State != domain.Succeeded {
				t.Fatalf("orphan %s after release = %v, want Succeeded", id, s.State)
			}
		}
	})
}

// TestOrphansActiveBeyond256DoNotHideOrphan verifies that >256 healthy running
// slots plus >256 in-flight claiming items do not hide a trailing orphan.
func TestOrphansActiveBeyond256DoNotHideOrphan(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const (
			runningCount  = 260
			claimingCount = 260
		)
		gate := make(chan struct{})
		defer close(gate)
		e := newEnv(t, handlerFunc(func(_ context.Context, in AttemptInput) domain.Outcome {
			if string(in.Payload) == "hold" {
				<-gate
			}
			return domain.Outcome{Kind: domain.OutcomeSucceeded}
		}), runningCount+claimingCount+2)
		opts := testOpts()
		opts.ClaimBatch = runningCount
		p := NewProcess(newFakeLive("h1"), opts)

		runningIDs := make([]domain.ItemID, 0, runningCount)
		for range runningCount {
			id, _, _ := e.queue().EnqueueTx(context.Background(), nil, EnqueueReq{Kind: "k", Payload: []byte("hold"), Due: e.clock.Now()})
			runningIDs = append(runningIDs, id)
		}
		runLoop(t, e, p)
		synctest.Wait()

		claimingIDs := make([]domain.ItemID, 0, claimingCount)
		for range claimingCount {
			e.clock.AdvanceTo(e.clock.Now().Add(time.Microsecond))
			id := e.enqueue(t, "")
			e.claimAs(t, "h1", id)
			if _, ok := p.take("k", id); !ok {
				t.Fatal("take claiming = false")
			}
			claimingIDs = append(claimingIDs, id)
		}
		defer func() {
			for _, id := range claimingIDs {
				p.untake("k", id)
			}
		}()

		e.clock.AdvanceTo(e.clock.Now().Add(time.Microsecond))
		orphanID := e.enqueue(t, "")
		e.orphan(t, orphanID)
		if got, failed := e.loop(p).orphans(context.Background(), []domain.KindName{"k"}); failed || len(got) != 1 || got[0].ID != orphanID {
			t.Fatalf("orphans() = (%v, %v), want single trailing orphan %s", got, failed, orphanID)
		}
		e.hints.resync()
		synctest.Wait()

		if s := e.items.item(orphanID); s.State != domain.Succeeded || s.No != 2 {
			t.Fatalf("trailing orphan = (%v, no=%d), want (Succeeded, no=2)", s.State, s.No)
		}
		for _, id := range runningIDs {
			if s := e.items.item(id); s.State != domain.Running || s.No != 1 {
				t.Fatalf("running item %s = (%v, no=%d), want untouched (Running, no=1)", id, s.State, s.No)
			}
		}
		for _, id := range claimingIDs {
			if s := e.items.item(id); s.State != domain.Running || s.No != 1 {
				t.Fatalf("claiming item %s = (%v, no=%d), want untouched (Running, no=1)", id, s.State, s.No)
			}
		}
	})
}

// TestOrphansSharedFenceLeaseHeldRecoversOnReadyWithoutSpinning verifies that:
//  1. >256 ErrLeaseHeld orphans do not hide a trailing claimable orphan and do
//     not spin when idle.
//  2. When a shared-fence orphan hits ErrLeaseHeld because another live item
//     temporarily holds that FenceKey, releasing that peer item (which only
//     publishes TopicReady, not Resync) immediately recovers the orphan.
func TestOrphansSharedFenceLeaseHeldRecoversOnReadyWithoutSpinning(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const blockedCount = 260
		gate := make(chan struct{})
		releaseGate := sync.OnceFunc(func() { close(gate) })
		defer releaseGate()
		e := newEnv(t, handlerFunc(func(_ context.Context, in AttemptInput) domain.Outcome {
			if string(in.Payload) == "hold" {
				<-gate
			}
			return domain.Outcome{Kind: domain.OutcomeSucceeded}
		}), 4)
		p := e.process("h1")

		var blocked []domain.ItemID
		for range blockedCount {
			e.clock.AdvanceTo(e.clock.Now().Add(time.Microsecond))
			id := e.enqueue(t, "")
			e.claimAs(t, "h1", id) // lease stays held -> ErrLeaseHeld
			blocked = append(blocked, id)
		}
		e.clock.AdvanceTo(e.clock.Now().Add(time.Microsecond))
		claimable, _, _ := e.queue().EnqueueTx(context.Background(), nil, EnqueueReq{Kind: "k", Payload: []byte("hold"), Due: e.clock.Now()})
		e.orphan(t, claimable)

		var orphanCalls int
		items := &hookItems{
			Items: e.items,
			onOrphans: func(kinds []domain.KindName) ([]domain.ClaimableView, error) {
				orphanCalls++
				return e.items.Orphans(context.Background(), kinds)
			},
		}
		l := e.loop(p)
		l.Items = items
		l.Attempt.Items = items
		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan struct{})
		go func() { defer close(done); l.Run(ctx) }()
		t.Cleanup(func() { releaseGate(); cancel(); <-done })
		synctest.Wait()

		e.hints.resync()
		synctest.Wait()

		if s := e.items.item(claimable); s.State != domain.Running || s.No != 2 {
			t.Fatalf("trailing claimable orphan = (%v, no=%d), want (Running, no=2)", s.State, s.No)
		}
		if orphanCalls != 1 {
			t.Fatalf("Orphans called %d times, want 1 (zero spin)", orphanCalls)
		}
		// Must park cleanly when idle despite deferred ErrLeaseHeld orphans.
		e.idle(time.Minute)
		if orphanCalls != 1 {
			t.Fatalf("Orphans spun while idle: %d calls", orphanCalls)
		}

		// Simulate peer releasing the shared FenceKey of blocked[0] via normal
		// End, which only publishes TopicReady (not Resync).
		blockedKey := e.items.fence(blocked[0])
		e.items.mu.Lock()
		e.items.leases[blockedKey].held = false
		e.items.mu.Unlock()
		e.hints.ready(e.clock.Now())
		synctest.Wait()

		if s := e.items.item(blocked[0]).State; s != domain.Succeeded {
			t.Fatalf("shared-fence orphan after TopicReady = %v, want Succeeded", s)
		}
		releaseGate()
		synctest.Wait()
		if s := e.items.item(claimable).State; s != domain.Succeeded {
			t.Fatalf("claimable after gate release = %v, want Succeeded", s)
		}
	})
}

// TestOrphansBusyKindDoesNotStarveFreeKind verifies per-kind orphan tracking:
// while "busy" is saturated, "free" recovers immediately and subsequent wakes
// of "free" do not re-query Orphans until "busy" releases its slot, at which
// point "busy" recovers automatically without another Resync.
func TestOrphansBusyKindDoesNotStarveFreeKind(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		gate := make(chan struct{})
		releaseGate := sync.OnceFunc(func() { close(gate) })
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

		var scanned [][]domain.KindName
		items := &hookItems{
			Items: e.items,
			onOrphans: func(kinds []domain.KindName) ([]domain.ClaimableView, error) {
				scanned = append(scanned, slices.Clone(kinds))
				return e.items.Orphans(context.Background(), kinds)
			},
		}
		l := e.loop(p)
		l.Items = items
		l.Attempt.Items = items
		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan struct{})
		go func() { defer close(done); l.Run(ctx) }()
		t.Cleanup(func() { releaseGate(); cancel(); <-done })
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
		if len(scanned) != 1 || !slices.Equal(scanned[0], []domain.KindName{"free"}) {
			t.Fatalf("first Orphans scan = %v, want [[free]]", scanned)
		}

		// Waking "free" with normal work while "busy" is still saturated must
		// NOT trigger any extra Orphans read.
		normal, _, _ := q.EnqueueTx(context.Background(), nil, EnqueueReq{Kind: "free", Payload: []byte("p")})
		e.hints.ready(e.clock.Now())
		synctest.Wait()
		if s := e.items.item(normal).State; s != domain.Succeeded {
			t.Fatalf("normal free item = %v, want Succeeded", s)
		}
		if len(scanned) != 1 {
			t.Fatalf("Orphans called again while busy still full: %v", scanned)
		}

		// Releasing "busy"'s slot recovers busyOrphan automatically with no new Resync.
		releaseGate()
		synctest.Wait()
		if s := e.items.item(busyOrphan).State; s != domain.Succeeded {
			t.Fatalf("busy kind orphan = %v after slot freed, want Succeeded", s)
		}
		if len(scanned) != 2 || !slices.Equal(scanned[1], []domain.KindName{"busy"}) {
			t.Fatalf("second Orphans scan = %v, want [[free] [busy]]", scanned)
		}
	})
}

// TestOrphansAcquireErrorClaimsSiblingAndEnforcesBackoff verifies two invariants:
//  1. When orphan #1 fails Acquire with a non-skippable error, orphan #2 of the
//     same kind is still claimed in the VERY SAME round (no starvation).
//  2. The retry of orphan #1 strictly waits out ReadRetryDelay even if orphan #2
//     finishes (signaling p.released) or a TopicReady hint arrives during backoff.
func TestOrphansAcquireErrorClaimsSiblingAndEnforcesBackoff(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		e := newEnv(t, noop, 4)
		p := e.process("h1")

		e.clock.AdvanceTo(e.clock.Now().Add(time.Millisecond))
		bad := e.enqueue(t, "")
		e.orphan(t, bad)
		e.clock.AdvanceTo(e.clock.Now().Add(time.Millisecond))
		good := e.enqueue(t, "")
		e.orphan(t, good)

		var mu sync.Mutex
		failBad := true
		badTries, orphanCalls := 0, 0
		items := &hookItems{
			Items: e.items,
			onOrphans: func(kinds []domain.KindName) ([]domain.ClaimableView, error) {
				mu.Lock()
				orphanCalls++
				mu.Unlock()
				return e.items.Orphans(context.Background(), kinds)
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

		// Resync fails bad, immediately claims & finishes good (which signals
		// p.released!), and must NOT bypass ReadRetryDelay(1) even if a ready
		// hint also arrives before the backoff timer fires.
		e.hints.resync()
		synctest.Wait()
		if s := e.items.item(good).State; s != domain.Succeeded {
			t.Fatalf("good = %v, want Succeeded in the same round as failing bad", s)
		}
		e.hints.ready(e.clock.Now())
		synctest.Wait()
		mu.Lock()
		gotBadTries, gotCalls := badTries, orphanCalls
		mu.Unlock()
		if gotBadTries != 1 || gotCalls != 1 {
			t.Fatalf("during backoff after good finished + TopicReady: badTries=%d orphanCalls=%d, want 1, 1", gotBadTries, gotCalls)
		}

		// After ReadRetryDelay(1), round 2 retries bad (still failing -> backoff ReadRetryDelay(2)).
		e.idle(kernel.ReadRetryDelay(1))
		mu.Lock()
		gotBadTries = badTries
		mu.Unlock()
		if gotBadTries != 2 {
			t.Fatalf("badTries after ReadRetryDelay(1) = %d, want 2", gotBadTries)
		}

		// Clear fault and advance ReadRetryDelay(2): bad recovers and loop parks.
		mu.Lock()
		failBad = false
		mu.Unlock()
		e.idle(kernel.ReadRetryDelay(2))
		if s := e.items.item(bad).State; s != domain.Succeeded {
			t.Fatalf("bad after recovery = %v, want Succeeded", s)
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

// TestResyncDrainedDuringMultiBatchBurst verifies that a Resync published while
// ClaimLoop is busy draining a multi-batch r.more candidate burst is consumed
// between rounds (acquiring the orphan before the 3rd ordinary scheduled item)
// rather than starved until the burst ends.
func TestResyncDrainedDuringMultiBatchBurst(t *testing.T) {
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

		orphanID := e.enqueue(t, "")
		e.orphan(t, orphanID)
		for range 5 {
			e.enqueue(t, "")
		}

		var mu sync.Mutex
		var order []domain.ItemID
		sentResync := false
		items := &hookItems{
			Items: e.items,
			onAcquire: func(id domain.ItemID) {
				mu.Lock()
				order = append(order, id)
				first := !sentResync
				sentResync = true
				mu.Unlock()
				if first {
					e.hints.resync()
				}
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

		if s := e.items.item(orphanID); s.State != domain.Running || s.No != 2 {
			t.Fatalf("orphan during r.more burst = (%v, no=%d), want (Running, no=2)", s.State, s.No)
		}
		mu.Lock()
		idx := slices.Index(order, orphanID)
		mu.Unlock()
		// Round 1 acquires 2 scheduled items; drainHints consumes Resync before
		// round 2, which prepends orphanID ahead of the 3rd scheduled item.
		if idx < 0 || idx > 2 {
			t.Fatalf("orphan acquired at index %d of %v, want <= 2 (before 3rd scheduled item)", idx, order)
		}
	})
}

// TestDeferredSharedFenceOrphanNotLostWhenDrainHintsConsumesReady verifies that
// when an orphan enters deferred (ErrLeaseHeld) during a burst and a peer
// releases the shared fence (publishing TopicReady) before the next burst round,
// drainHints promotes deferred so the orphan is recovered instead of stranded.
func TestDeferredSharedFenceOrphanNotLostWhenDrainHintsConsumesReady(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		gate := make(chan struct{})
		releaseGate := sync.OnceFunc(func() { close(gate) })
		defer releaseGate()
		e := newEnv(t, handlerFunc(func(_ context.Context, in AttemptInput) domain.Outcome {
			if string(in.Payload) == "hold" {
				<-gate
			}
			return domain.Outcome{Kind: domain.OutcomeSucceeded}
		}), 10)
		opts := testOpts()
		opts.ClaimBatch = 2
		p := NewProcess(newFakeLive("h1"), opts)

		var orphanID domain.ItemID
		var orphanKey string
		var sched []domain.ItemID
		released := false
		items := &hookItems{
			Items: e.items,
			onAcquire: func(id domain.ItemID) {
				// While round 1 is claiming its scheduled batch (after orphanID
				// already hit ErrLeaseHeld and entered deferred), simulate peer
				// releasing orphanID's fence and publishing TopicReady.
				if !released && slices.Contains(sched, id) {
					released = true
					e.items.mu.Lock()
					e.items.leases[orphanKey].held = false
					e.items.mu.Unlock()
					e.hints.ready(e.clock.Now())
				}
			},
		}
		l := e.loop(p)
		l.Items = items
		l.Attempt.Items = items
		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan struct{})
		go func() { defer close(done); l.Run(ctx) }()
		t.Cleanup(func() { releaseGate(); cancel(); <-done })
		synctest.Wait()

		// Orphan whose fence is initially held by a peer.
		orphanID = e.enqueue(t, "")
		e.claimAs(t, "h1", orphanID)
		orphanKey = e.items.fence(orphanID)
		e.items.mu.Lock()
		e.items.orphanOf = "h1"
		e.items.mu.Unlock()

		// Enqueue 3 scheduled items so round 1 is a full batch (ClaimBatch=2)
		// that sets r.more=true and enters round 2 without calling wait().
		for range 3 {
			id, _, _ := e.queue().EnqueueTx(context.Background(), nil, EnqueueReq{Kind: "k", Payload: []byte("hold"), Due: e.clock.Now()})
			sched = append(sched, id)
		}

		e.hints.resync()
		synctest.Wait()

		if s := e.items.item(orphanID); s.State != domain.Succeeded || s.No != 2 {
			t.Fatalf("deferred shared-fence orphan after burst TopicReady = (%v, no=%d), want (Succeeded, no=2)", s.State, s.No)
		}
	})
}

// TestOrphanMixedFailureAndDeferralRespectsBackoff verifies that when one kind
// hits BOTH a non-skippable Acquire error (orphan A) and ErrLeaseHeld deferral
// (orphan B) in the same round, failure takes precedence over deferral so a
// subsequent TopicReady cannot bypass ReadRetryDelay backoff.
func TestOrphanMixedFailureAndDeferralRespectsBackoff(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		e := newEnv(t, noop, 4)
		p := e.process("h1")

		e.clock.AdvanceTo(e.clock.Now().Add(time.Millisecond))
		bad := e.enqueue(t, "")
		e.orphan(t, bad)
		e.clock.AdvanceTo(e.clock.Now().Add(time.Millisecond))
		held := e.enqueue(t, "")
		e.claimAs(t, "h1", held) // stays held -> ErrLeaseHeld -> deferred

		var mu sync.Mutex
		failBad := true
		badTries := 0
		items := &hookItems{
			Items: e.items,
			onAcquireErr: func(id domain.ItemID) error {
				mu.Lock()
				defer mu.Unlock()
				if id == bad {
					badTries++
					if failBad {
						return errors.New("transient db error")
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

		e.hints.resync()
		synctest.Wait()
		// An ordinary TopicReady during cooldown must NOT bypass ReadRetryDelay(1).
		e.hints.ready(e.clock.Now())
		synctest.Wait()
		mu.Lock()
		got := badTries
		mu.Unlock()
		if got != 1 {
			t.Fatalf("badTries after TopicReady during mixed failure+deferral cooldown = %d, want 1", got)
		}

		// Once ReadRetryDelay(1) elapses, bad retries and recovers.
		mu.Lock()
		failBad = false
		mu.Unlock()
		e.idle(kernel.ReadRetryDelay(1))
		if s := e.items.item(bad).State; s != domain.Succeeded {
			t.Fatalf("bad after cooldown = %v, want Succeeded", s)
		}
	})
}

// TestRegisterDrainClearsClaimingAndFinishPreservesNewClaim verifies:
//  1. p.register clears p.claiming[id] even when rejecting due to p.draining.
//  2. finishAttempt does not delete a newer p.claiming[id] taken after
//     unregister removed the older attempt's slot.
func TestRegisterDrainClearsClaimingAndFinishPreservesNewClaim(t *testing.T) {
	e := newEnv(t, noop, 2)
	p := e.process("h1")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	p.start(ctx, e.kinds)
	defer p.close()

	id := e.enqueue(t, "")
	taken := 0
	defer func() {
		for range taken {
			p.finishAttempt("k")
		}
	}()
	if _, ok := p.take("k", id); !ok {
		t.Fatal("first take = false")
	}
	taken++
	s, ok := p.register(id, "k", kernel.LeaseRef{}, func(error) {})
	if !ok {
		t.Fatal("register = false")
	}
	// Old attempt unregisters its slot; a newer claim takes id while another
	// slot is free; then the old attempt's finishAttempt runs.
	p.unregister(id, s)
	if _, ok := p.take("k", id); !ok {
		t.Fatal("second take after unregister = false")
	}
	taken++
	p.finishAttempt("k")
	taken--
	if _, stillActive := p.active()[id]; !stillActive {
		t.Fatal("finishAttempt erased newer claiming marker")
	}

	// Drain rejection inside register must still clear p.claiming[id].
	p.beginDrain()
	if _, ok := p.register(id, "k", kernel.LeaseRef{}, func(error) {}); ok {
		t.Fatal("register while draining = true, want false")
	}
	if _, leaked := p.active()[id]; leaked {
		t.Fatal("register rejection during Drain leaked claiming marker")
	}
	p.finishAttempt("k")
	taken--
}

// TestOrphansSecondFailureAfterHealthyCandidateUsesSecondBackoff verifies that
// a healthy Candidates round between two orphan failures does not cause the
// second orphan failure to wake prematurely at ReadRetryDelay(1).
func TestOrphansSecondFailureAfterHealthyCandidateUsesSecondBackoff(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		e := newEnv(t, noop, 4)
		p := e.process("h1")
		bad := e.enqueue(t, "")
		e.orphan(t, bad)

		var mu sync.Mutex
		failBad := true
		badTries := 0
		items := &hookItems{
			Items: e.items,
			onAcquireErr: func(id domain.ItemID) error {
				mu.Lock()
				defer mu.Unlock()
				if id == bad && failBad {
					badTries++
					return errors.New("db hiccup")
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

		// 1st orphan failure arms ReadRetryDelay(1).
		e.hints.resync()
		synctest.Wait()

		// Healthy scheduled item runs during cooldown without touching orphan backoff.
		healthy := e.enqueue(t, "")
		e.hints.ready(e.clock.Now())
		synctest.Wait()
		if s := e.items.item(healthy).State; s != domain.Succeeded {
			t.Fatalf("healthy item during orphan cooldown = %v, want Succeeded", s)
		}

		// 2nd orphan failure at ReadRetryDelay(1) must arm ReadRetryDelay(2),
		// with zero premature wakeup at ReadRetryDelay(1).
		e.idle(kernel.ReadRetryDelay(1))
		readsAfterSecondFail := e.reads()
		e.idle(kernel.ReadRetryDelay(1))
		if got := e.reads(); got != readsAfterSecondFail {
			t.Fatalf("Candidates woke prematurely at ReadRetryDelay(1) after 2nd orphan failure: %d -> %d reads", readsAfterSecondFail, got)
		}

		mu.Lock()
		failBad = false
		mu.Unlock()
		e.idle(kernel.ReadRetryDelay(2) - kernel.ReadRetryDelay(1))
		if s := e.items.item(bad).State; s != domain.Succeeded {
			t.Fatalf("bad after ReadRetryDelay(2) = %v, want Succeeded", s)
		}
	})
}

// TestDrainHintsConsumesUnbufferedChannel verifies drainHints handles both a
// ready sender and a closed unbuffered channel (len == 0).
func TestDrainHintsConsumesUnbufferedChannel(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ch := make(chan store.Hint)
		go func() { ch <- store.Hint{Topic: store.ResyncTopic} }()
		synctest.Wait()
		got, sawReady, sawResync := drainHints(ch)
		if got == nil || sawReady || !sawResync {
			t.Fatalf("drainHints(unbuffered resync) = (%v, %v, %v), want (non-nil, false, true)", got != nil, sawReady, sawResync)
		}
		close(ch)
		got, sawReady, sawResync = drainHints(ch)
		if got != nil || sawReady || sawResync {
			t.Fatalf("drainHints(closed unbuffered) = (%v, %v, %v), want (nil, false, false)", got != nil, sawReady, sawResync)
		}
	})
}
