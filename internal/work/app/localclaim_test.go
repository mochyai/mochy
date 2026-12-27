package app

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"
	"time"

	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/work/domain"
)

func (e *env) local(p *Process) ClaimLocal {
	return ClaimLocal{Items: e.items, Clock: e.clock, Kinds: e.kinds, Process: p,
		Attempt: RunAttempt{Items: e.items, Clock: e.clock, Process: p}}
}

func localOf(e *env, id domain.ItemID) LocalClaim {
	return LocalClaim{Kind: "k", ItemID: id, FenceKey: e.items.item(id).FenceKey}
}

// gated is a handler that holds each attempt until release closes, and
// reports which holder ran it.
func gated(release <-chan struct{}, ran chan<- domain.HolderID) Handler {
	return handlerFunc(func(ctx context.Context, in AttemptInput) domain.Outcome {
		ran <- holderOf(ctx)
		<-release
		return domain.Outcome{Kind: domain.OutcomeSucceeded}
	})
}

// TestClaimLocalRunsHere: with a free slot the admitting process claims
// the item at once and runs it under its own identity; the fake publishes
// no ready Hint, so no claim loop could have taken it.
func TestClaimLocalRunsHere(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		release, ran := make(chan struct{}), make(chan domain.HolderID, 1)
		e := newEnv(t, gated(release, ran), 1)
		p := e.process("h1")
		runLoop(t, e, p)
		synctest.Wait()
		id := e.enqueue(t, "")
		if !claimNow(e, p, id) {
			t.Fatal("ClaimLocal with a free slot = false")
		}
		if h := <-ran; h != "h1" {
			t.Fatalf("ran on %q, want h1", h)
		}
		close(release)
		synctest.Wait()
		if s := e.items.item(id).State; s != domain.Succeeded {
			t.Fatalf("state %v, want Succeeded", s)
		}
	})
}

// TestClaimLocalFallsBack: no free slot (the slot ClaimLoop counts), a
// draining process, a claim lost to another holder, and a process whose
// loop is not running all refuse the claim and leave the item to ClaimLoop.
func TestClaimLocalFallsBack(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		release, ran := make(chan struct{}), make(chan domain.HolderID, 4)
		e := newEnv(t, gated(release, ran), 1)
		p := e.process("h1")
		busy := e.enqueue(t, "busy")
		if claimNow(e, p, busy) {
			t.Fatal("ClaimLocal before the process's loop runs = true")
		}
		runLoop(t, e, p)
		// The item left Scheduled is due: the loop's first round claims it and
		// takes the only slot.
		if h := <-ran; h != "h1" {
			t.Fatalf("ran on %q, want h1", h)
		}
		full := e.enqueue(t, "full")
		if claimNow(e, p, full) {
			t.Fatal("ClaimLocal with no free slot = true")
		}
		if s := e.items.item(full); s.State != domain.Scheduled {
			t.Fatalf("item left on no slot is %v, want Scheduled", s.State)
		}
		lost := e.enqueue(t, "lost")
		e.claimAs(t, "other", lost)
		close(release)
		synctest.Wait()
		if s := e.items.item(busy).State; s != domain.Succeeded {
			t.Fatalf("busy state %v once released, want Succeeded", s)
		}
		if claimNow(e, p, lost) {
			t.Fatal("ClaimLocal on an item another holder took = true")
		}
		if forced := (Drain{Process: p}).Do(context.Background(), time.Second); forced != 0 {
			t.Fatalf("forced %d", forced)
		}
		if claimNow(e, p, e.enqueue(t, "drain")) {
			t.Fatal("ClaimLocal while draining = true")
		}
	})
}

// TestClaimLocalSharesSlotsWithLoop: a local claim takes the slot the
// loop counts, so with one slot the loop claims nothing more until the
// local attempt returns; then it claims the item left waiting.
func TestClaimLocalSharesSlotsWithLoop(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		release, ran := make(chan struct{}), make(chan domain.HolderID, 4)
		e := newEnv(t, gated(release, ran), 1)
		p := e.process("h1")
		runLoop(t, e, p)
		synctest.Wait()
		first := e.enqueue(t, "a")
		if !claimNow(e, p, first) {
			t.Fatal("ClaimLocal = false")
		}
		<-ran
		second := e.enqueue(t, "b")
		e.hints.resync()
		synctest.Wait()
		if s := e.items.item(second).State; s != domain.Scheduled {
			t.Fatalf("the loop claimed past the shared slot: %v", s)
		}
		close(release)
		synctest.Wait()
		if s := e.items.item(second).State; s != domain.Succeeded {
			t.Fatalf("state %v once the local attempt returned, want the loop to have claimed it", s)
		}
	})
}

// TestClaimMarkSkipsLocalItem: an item ClaimLocal is claiming is skipped
// by the loop's check (no Hold, no Acquire), and a second ClaimLocal of
// it is refused, until its attempt registered.
func TestClaimMarkSkipsLocalItem(t *testing.T) {
	e := newEnv(t, noop, 2)
	p := e.process("h1")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	p.start(ctx, e.kinds)
	id := e.enqueue(t, "")
	if _, ok := p.take("k", id); !ok {
		t.Fatal("first take = false")
	}
	if _, ok := p.take("k", id); ok {
		t.Fatal("a second take of an item being claimed = true")
	}
	p.untake("k", id)
	if _, ok := p.take("k", id); !ok {
		t.Fatal("take after untake = false")
	}
	p.untake("k", id)
	p.close()
}

// TestDrainWaitsForLocalAttempt: Drain closes Yield for a locally claimed
// attempt too, and the loop returns only after it ended.
func TestDrainWaitsForLocalAttempt(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		started := make(chan struct{})
		e := newEnv(t, handlerFunc(func(_ context.Context, in AttemptInput) domain.Outcome {
			close(started)
			<-in.Yield
			return domain.Outcome{Kind: domain.OutcomeYielded}
		}), 1)
		p := e.process("h1")
		_, done := runLoop(t, e, p)
		synctest.Wait()
		id := e.enqueue(t, "")
		if !claimNow(e, p, id) {
			t.Fatal("ClaimLocal = false")
		}
		<-started
		if forced := (Drain{Process: p}).Do(context.Background(), time.Second); forced != 0 {
			t.Fatalf("forced %d", forced)
		}
		<-done
		if s := e.items.item(id); s.State != domain.Scheduled || s.Failures != 0 {
			t.Fatalf("state %v failures %d; want Scheduled with no retry", s.State, s.Failures)
		}
	})
}

// claimNow claims id with In in a Tx that commits at once; false when In
// refused it.
func claimNow(e *env, p *Process, id domain.ItemID) bool {
	tx := newClaimTx()
	err := e.local(p).In(tx, localOf(e, id))
	tx.end(err == nil)
	return err == nil
}

// claimTx is a Tx that commits or rolls back when the test says.
type claimTx struct {
	store.TxSeal
	commits []func()
	done    chan struct{}
}

func newClaimTx() *claimTx { return &claimTx{done: make(chan struct{})} }

func (x *claimTx) OnCommit(fn func())    { x.commits = append(x.commits, fn) }
func (x *claimTx) Done() <-chan struct{} { return x.done }

// end ends the Tx, running its OnCommit callbacks first when it commits.
func (x *claimTx) end(commit bool) {
	if commit {
		for _, fn := range x.commits {
			fn()
		}
	}
	close(x.done)
}

// TestClaimLocalInClaimsInTheTx: In claims the item in the caller's Tx,
// so it is Running under this process before anything is committed, and
// its attempt runs here only once the Tx commits.
func TestClaimLocalInClaimsInTheTx(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		release, ran := make(chan struct{}), make(chan domain.HolderID, 1)
		e := newEnv(t, gated(release, ran), 1)
		p := e.process("h1")
		runLoop(t, e, p)
		synctest.Wait()
		id := e.enqueue(t, "")
		tx := newClaimTx()
		if err := e.local(p).In(tx, localOf(e, id)); err != nil {
			t.Fatal(err)
		}
		if s := e.items.item(id); s.State != domain.Running || s.Attempt.Holder != "h1" {
			t.Fatalf("item %v held by %q, want Running by h1 in the Tx", s.State, s.Attempt.Holder)
		}
		synctest.Wait()
		select {
		case h := <-ran:
			t.Fatalf("attempt ran on %q before the commit", h)
		default:
		}
		tx.end(true)
		if h := <-ran; h != "h1" {
			t.Fatalf("ran on %q, want h1", h)
		}
		close(release)
		synctest.Wait()
		if s := e.items.item(id).State; s != domain.Succeeded {
			t.Fatalf("state %v, want Succeeded", s)
		}
	})
}

// TestClaimLocalInGivesBackOnRollback: a Tx that ends without commit runs
// nothing and frees the slot it took.
func TestClaimLocalInGivesBackOnRollback(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		e := newEnv(t, noop, 1)
		p := e.process("h1")
		runLoop(t, e, p)
		synctest.Wait()
		tx := newClaimTx()
		if err := e.local(p).In(tx, localOf(e, e.enqueue(t, "a"))); err != nil {
			t.Fatal(err)
		}
		tx.end(false)
		synctest.Wait()
		other := e.enqueue(t, "b")
		if _, ok := p.take("k", other); !ok {
			t.Fatal("the slot did not come back after the rollback")
		}
		p.untake("k", other)
	})
}

// TestClaimLocalUncommittedClearsClaimingBeforeHoldRelease verifies that when
// ClaimLocal.In ends without OnCommit (rollback or ErrCommitUnknown whose
// commit landed), cancelClaim removes the item from p.claiming BEFORE calling
// Hold's done() — so any subsequent store renewal that observes the released
// Hold, frees the lease, and publishes Resync sees the item already inactive
// and recovers it immediately.
func TestClaimLocalUncommittedClearsClaimingBeforeHoldRelease(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		e := newEnv(t, noop, 2)
		var id domain.ItemID
		var p *Process
		sawActiveOnRelease := false
		live := &hookHoldLive{
			Liveness: newFakeLive("h1"),
			onDone: func() {
				if _, active := p.active()[id]; active {
					sawActiveOnRelease = true
				}
				// Simulate store.renew() running immediately upon Hold release:
				// it lets go of the lease and publishes Resync.
				fenceKey := e.items.fence(id)
				e.items.mu.Lock()
				e.items.leases[fenceKey].held = false
				e.items.orphanOf = "h1"
				e.items.mu.Unlock()
				e.hints.resync()
			},
		}
		p = NewProcess(live, testOpts())
		runLoop(t, e, p)
		synctest.Wait()

		id = e.enqueue(t, "")
		tx := newClaimTx()
		if err := e.local(p).In(tx, localOf(e, id)); err != nil {
			t.Fatal(err)
		}
		tx.end(false)
		synctest.Wait()

		if sawActiveOnRelease {
			t.Fatal("item was still in p.claiming when Hold done() ran")
		}
		if s := e.items.item(id).State; s != domain.Succeeded {
			t.Fatalf("item state = %v after uncommitted ClaimLocal Done, want Succeeded via renew Resync", s)
		}
	})
}

type hookHoldLive struct {
	Liveness
	onDone func()
}

func (h *hookHoldLive) Hold(ctx context.Context, key string) (context.Context, func()) {
	held, done := h.Liveness.Hold(ctx, key)
	return held, func() {
		done()
		if h.onDone != nil {
			h.onDone()
		}
	}
}

// TestClaimLocalInRefused: a process that drains, or has no free slot,
// claims nothing and fails the Tx with ErrNoLocalSlot.
func TestClaimLocalInRefused(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		release, ran := make(chan struct{}), make(chan domain.HolderID, 1)
		e := newEnv(t, gated(release, ran), 1)
		p := e.process("h1")
		_, done := runLoop(t, e, p)
		synctest.Wait()
		busy := e.enqueue(t, "busy")
		if !claimNow(e, p, busy) {
			t.Fatal("ClaimLocal = false")
		}
		<-ran
		full := e.enqueue(t, "full")
		if err := e.local(p).In(newClaimTx(), localOf(e, full)); !errors.Is(err, ErrNoLocalSlot) {
			t.Fatalf("In with no free slot = %v, want ErrNoLocalSlot", err)
		}
		close(release)
		synctest.Wait()
		if s := e.items.item(busy).State; s != domain.Succeeded {
			t.Fatalf("busy state %v once released, want Succeeded", s)
		}
		if forced := (Drain{Process: p}).Do(context.Background(), time.Second); forced != 0 {
			t.Fatalf("forced %d", forced)
		}
		<-done
		drained := e.enqueue(t, "drained")
		if err := e.local(p).In(newClaimTx(), localOf(e, drained)); !errors.Is(err, ErrNoLocalSlot) {
			t.Fatalf("In while draining = %v, want ErrNoLocalSlot", err)
		}
		if s := e.items.item(drained); s.State != domain.Scheduled {
			t.Fatalf("a refused claim left %v, want Scheduled", s.State)
		}
	})
}
