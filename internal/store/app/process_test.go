package app

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/query"
	"github.com/mochyai/mochy/internal/testkit"
)

// shortConfig renews every 100ms and stops after 200ms of failures.
var shortConfig = Config{MaxTxDuration: 75 * time.Millisecond, LivenessTTL: 300 * time.Millisecond}

func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	testkit.Eventually(t, what, testkit.Patience, cond)
}

func acquireErr(f *fixture, key string) error {
	return f.db.InTx(context.Background(), func(_ context.Context, tx store.Tx) error {
		_, err := f.db.Leases().Acquire(tx, key)
		return err
	})
}

// TestSelfStop: renewals failing past 2/3 TTL, or a renewal finding the
// row dead, end the identity; a new one registers only after every Hold of
// the old one is done, and the old row goes in the same Tx.
func TestSelfStop(t *testing.T) {
	cause := map[string]func(f *fixture, holder string){
		"renewal failing": func(f *fixture, _ string) { f.procs.failRenew(errors.New("connection refused")) },
		"row expired":     func(f *fixture, holder string) { f.procs.kill(holder) },
	}
	for name, stop := range cause {
		t.Run(name, func(t *testing.T) {
			f := newFixtureConfig(t, store.EngineSQLite, shortConfig)
			old := f.db.Process().Holder()
			held, done := f.db.Process().Hold(context.Background(), "k")
			if err := acquireErr(f, "k"); err != nil {
				t.Fatal(err)
			}
			stop(f, old)
			select {
			case <-held.Done():
			case <-time.After(2 * time.Second):
				t.Fatal("the held ctx survived the self-stop")
			}
			if !errors.Is(context.Cause(held), store.ErrProcessStopped) {
				t.Fatalf("cause = %v", context.Cause(held))
			}
			f.procs.failRenew(nil)
			_, done2 := f.db.Process().Hold(context.Background(), "x")
			if err := acquireErr(f, "x"); !errors.Is(err, store.ErrProcessStopped) {
				t.Fatalf("Acquire while stopped = %v", err)
			}
			done2()
			time.Sleep(300 * time.Millisecond)
			if f.procs.alive(f.db.Process().Holder()) {
				t.Fatal("a new identity registered while the old one's Hold was still open")
			}
			// Read before done: done pokes the timer, which can register
			// and Resync before this goroutine runs again.
			before := f.bus.resynced()
			done()
			waitFor(t, "a new identity", func() bool { return f.procs.alive(f.db.Process().Holder()) })
			waitFor(t, "a Resync after re-registering", func() bool { return f.bus.resynced() > before })
			if f.db.Process().Holder() == old {
				t.Fatal("the identity was reused")
			}
			f.procs.mu.Lock()
			_, kept := f.procs.rows[old]
			f.procs.mu.Unlock()
			if kept {
				t.Fatal("the old row was not deleted on re-registering")
			}
		})
	}
}

// TestReconcile: at a renewal, keys this identity holds but no longer
// Holds are let go and a Resync follows; Held keys stay.
func TestReconcile(t *testing.T) {
	f := newFixtureConfig(t, store.EngineSQLite, shortConfig)
	kept := acquireT(t, f, "kept")
	_, done := f.db.Process().Hold(context.Background(), "leaked")
	if err := acquireErr(f, "leaked"); err != nil {
		t.Fatal(err)
	}
	done()
	waitFor(t, "the leaked key let go", func() bool {
		f.leases.mu.Lock()
		defer f.leases.mu.Unlock()
		return f.leases.rows["leaked"].Holder == ""
	})
	waitFor(t, "a Resync", func() bool { return f.bus.resynced() > 0 })
	f.leases.mu.Lock()
	s := f.leases.rows["kept"]
	f.leases.mu.Unlock()
	if s.Gen != kept.Gen || s.Holder != f.db.Process().Holder() {
		t.Fatalf("held key changed: %+v", s)
	}
}

// TestRetire: Retire marks the row dead, publishes the liveness Hint and
// refuses Acquire; the timer does not register again.
func TestRetire(t *testing.T) {
	f := newFixtureConfig(t, store.EngineSQLite, shortConfig)
	h := f.db.Process().Holder()
	held := func() context.Context {
		c, done := f.db.Process().Hold(context.Background(), "k")
		t.Cleanup(done)
		return c
	}()
	if err := f.db.Process().Retire(context.Background()); err != nil {
		t.Fatal(err)
	}
	<-held.Done()
	if f.procs.alive(h) || !errors.Is(context.Cause(held), store.ErrProcessStopped) {
		t.Fatalf("after Retire: alive %v, cause %v", f.procs.alive(h), context.Cause(held))
	}
	if err := acquireErr(f, "k"); !errors.Is(err, store.ErrProcessStopped) {
		t.Fatalf("Acquire after Retire = %v", err)
	}
	f.bus.mu.Lock()
	last := f.bus.published[len(f.bus.published)-1]
	f.bus.mu.Unlock()
	if len(last) != 1 || last[0].Topic != store.LivenessTopic {
		t.Fatalf("published %v, want the liveness Hint", last)
	}
	time.Sleep(300 * time.Millisecond)
	f.procs.mu.Lock()
	n := len(f.procs.rows)
	f.procs.mu.Unlock()
	if n != 1 {
		t.Fatalf("%d liveness rows after Retire, want only the dead one", n)
	}
}

// TestRenewWallClockBudget verifies that p.renewed drops the monotonic clock
// reading so wall-clock passage past 2/3 TTL triggers self-stop immediately on
// a failed renewal instead of relying on a frozen monotonic timer across sleep.
func TestRenewWallClockBudget(t *testing.T) {
	f := newFixtureConfig(t, store.EngineSQLite, testConfig)
	p := f.db.proc
	if strings.Contains(p.renewed.String(), "m=") {
		t.Fatalf("renewed %q kept monotonic reading; want wall-clock only", p.renewed)
	}
	held, done := f.db.Process().Hold(context.Background(), "k")
	defer done()
	// Stop the timer loop first so this test drives renew() deterministically.
	p.renewed = time.Now().Add(-p.ttl * 2 / 3).Round(0)
	f.procs.failRenew(errors.New("network unreachable after wake"))
	p.poke()
	select {
	case <-held.Done():
	case <-time.After(2 * time.Second):
		t.Fatal("failed renewal past wall-clock 2/3 TTL did not self-stop")
	}
	if !errors.Is(context.Cause(held), store.ErrProcessStopped) {
		t.Fatalf("cause = %v, want ErrProcessStopped", context.Cause(held))
	}
}

// TestCloseWakesBlockedRenewImmediately verifies DB.Close cancels p.life
// before waiting on the renewal loop so shutdown does not stall for TTL/3.
func TestCloseWakesBlockedRenewImmediately(t *testing.T) {
	f := newFixtureConfig(t, store.EngineSQLite, Config{MaxTxDuration: 5 * time.Second, LivenessTTL: 30 * time.Second})
	inRenew := make(chan struct{})
	f.procs.mu.Lock()
	f.procs.onRenew = func(q query.Q) error {
		select {
		case <-inRenew:
		default:
			close(inRenew)
		}
		ctx := q.(*tx).ctx
		<-ctx.Done()
		return ctx.Err()
	}
	f.procs.mu.Unlock()
	f.db.proc.poke()
	select {
	case <-inRenew:
	case <-time.After(2 * time.Second):
		t.Fatal("renew never started")
	}
	closed := make(chan error, 1)
	go func() { closed <- f.db.Close() }()
	select {
	case err := <-closed:
		if err != nil {
			t.Fatalf("Close = %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("Close stalled waiting for blocked renew instead of cancelling p.life first")
	}
}

// TestRetireVsInFlightRegister verifies Retire serializes with an in-flight
// re-registration so no live liveness row is left behind after Retire returns,
// even when the in-flight Register finishes writing after Retire cancelled cur.
func TestRetireVsInFlightRegister(t *testing.T) {
	f := newFixtureConfig(t, store.EngineSQLite, shortConfig)
	old := f.db.Process().Holder()
	inRegister := make(chan struct{})
	f.procs.mu.Lock()
	f.procs.onRegister = func(q query.Q) error {
		select {
		case <-inRegister:
		default:
			close(inRegister)
		}
		// Wait until Retire cancels the in-flight registration's ctx, then
		// return nil to simulate a COMMIT that was already on the wire.
		select {
		case <-q.(*tx).ctx.Done():
		case <-time.After(2 * time.Second):
			return errors.New("Retire did not cancel in-flight register")
		}
		return nil
	}
	f.procs.mu.Unlock()
	// Trigger self-stop with no Holds open so the loop immediately attempts
	// re-registration of the new identity.
	f.procs.kill(old)
	f.db.proc.poke()
	select {
	case <-inRegister:
	case <-time.After(2 * time.Second):
		t.Fatal("re-registration never started")
	}
	if err := f.db.Process().Retire(context.Background()); err != nil {
		t.Fatalf("Retire = %v", err)
	}
	if f.db.Process().Alive() {
		t.Fatal("Process.Alive() = true after Retire")
	}
	f.procs.mu.Lock()
	defer f.procs.mu.Unlock()
	for h, alive := range f.procs.rows {
		if alive {
			t.Fatalf("holder %q left alive after Retire raced register", h)
		}
	}
}

// TestRenewPendingResyncAfterAmbiguousLet verifies that when a renewal executes
// Let (releasing an unused lease) and COMMIT fails with ErrCommitUnknown after
// landing on the DB, the next successful renewal (which sees let == 0 because
// Owned no longer lists the released key) still publishes Resync.
func TestRenewPendingResyncAfterAmbiguousLet(t *testing.T) {
	f := newFixtureConfig(t, store.EngineSQLite, Config{MaxTxDuration: 5 * time.Second, LivenessTTL: 30 * time.Second})
	// Seed an unheld lease owned by this process so renew() calls Let.
	holder := f.db.Process().Holder()
	_, err := f.leases.Acquire(nil, "orphan-key", holder, false)
	if err != nil {
		t.Fatal(err)
	}
	f.engine.mu.Lock()
	f.engine.faults = []commitFault{{err: store.ErrCommitUnknown, apply: true}}
	f.engine.mu.Unlock()
	before := f.bus.resynced()
	// First renew attempts Let (which succeeds in memory) then fails COMMIT.
	_ = f.db.proc.renew()
	if f.bus.resynced() != before {
		t.Fatalf("resync published on failed renew commit: %d -> %d", before, f.bus.resynced())
	}
	// Second renew succeeds; Owned is now empty (let == 0), yet pendingResync
	// must still publish Resync.
	_ = f.db.proc.renew()
	if got := f.bus.resynced(); got != before+1 {
		t.Fatalf("resyncs after recovery renew = %d, want %d", got, before+1)
	}
	// Third renew with no new releases publishes no extra Resync.
	_ = f.db.proc.renew()
	if got := f.bus.resynced(); got != before+1 {
		t.Fatalf("spurious resync after pendingResync cleared = %d, want %d", got, before+1)
	}
}

// TestRegisterIdempotentAfterUnknownCommit verifies that retrying register()
// for the same unregistered holder after an ErrCommitUnknown that landed on
// the database succeeds cleanly without failing on a duplicate primary key.
func TestRegisterIdempotentAfterUnknownCommit(t *testing.T) {
	f := newFixtureConfig(t, store.EngineSQLite, Config{MaxTxDuration: 5 * time.Second, LivenessTTL: 30 * time.Second})
	old := f.db.Process().Holder()
	f.db.proc.selfStop(f.db.proc.cur, "test self-stop")
	f.engine.mu.Lock()
	f.engine.faults = []commitFault{{err: store.ErrCommitUnknown, apply: true}}
	f.engine.mu.Unlock()
	if _, err := f.db.proc.register(context.Background()); !errors.Is(err, store.ErrCommitUnknown) {
		t.Fatalf("first register err = %v, want ErrCommitUnknown", err)
	}
	if _, err := f.db.proc.register(context.Background()); err != nil {
		t.Fatalf("retry register after unknown commit = %v, want nil", err)
	}
	if !f.db.Process().Alive() || f.db.Process().Holder() == old {
		t.Fatalf("process after re-register: alive=%v holder=%q (old=%q)", f.db.Process().Alive(), f.db.Process().Holder(), old)
	}
}
