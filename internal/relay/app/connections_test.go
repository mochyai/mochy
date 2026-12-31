package app_test

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/kernel"
	relayapp "github.com/mochyai/mochy/internal/relay/app"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/testkit/logicalclock"
)

type timerHookClock struct {
	*logicalclock.Clock
	timers chan time.Duration
}

func newTimerHookClock(start time.Time) *timerHookClock {
	return &timerHookClock{
		Clock:  logicalclock.New(start),
		timers: make(chan time.Duration, 32),
	}
}

func (c *timerHookClock) NewTimer(d time.Duration) kernel.Timer {
	t := c.Clock.NewTimer(d)
	select {
	case c.timers <- d:
	default:
	}
	return t
}

func TestTablePutSupersedeStaleDropAndDrain(t *testing.T) {
	t.Parallel()
	tbl := relayapp.NewTable[string, string]()

	var rel1, rel2, relStale atomic.Int32
	held1, cancel1 := context.WithCancel(t.Context())
	defer cancel1()
	wake1 := make(chan struct{}, 1)

	installed, evicted, hasEvicted := tbl.Put("m1", 2, "conn-2", held1, wake1, func() { rel1.Add(1) })
	if !installed || hasEvicted || evicted != "" {
		t.Fatalf("first Put = (%v, %q, %v), want (true, \"\", false)", installed, evicted, hasEvicted)
	}
	if got := tbl.Count(); got != 1 {
		t.Fatalf("Count = %d, want 1", got)
	}
	conn, epoch, ok := tbl.Get("m1")
	if !ok || conn != "conn-2" || epoch != 2 {
		t.Fatalf("Get = (%q, %d, %v), want (conn-2, 2, true)", conn, epoch, ok)
	}
	derived1, gotWake, ok := tbl.HeldCtx("m1", 2)
	if !ok || derived1.Err() != nil || gotWake != wake1 {
		t.Fatalf("HeldCtx(m1, 2) unexpected: ok=%v err=%v", ok, derived1.Err())
	}
	if _, _, ok := tbl.HeldCtx("m1", 1); ok {
		t.Fatal("HeldCtx matched wrong epoch")
	}

	// Stale epoch is rejected: incoming release runs and installed is false.
	heldStale, cancelStale := context.WithCancel(t.Context())
	defer cancelStale()
	installed, evicted, hasEvicted = tbl.Put("m1", 1, "conn-1", heldStale, nil, func() { relStale.Add(1) })
	if installed || hasEvicted || evicted != "" {
		t.Fatalf("stale Put = (%v, %q, %v), want (false, \"\", false)", installed, evicted, hasEvicted)
	}
	if relStale.Load() != 1 {
		t.Fatalf("stale release count = %d, want 1", relStale.Load())
	}
	if rel1.Load() != 0 || derived1.Err() != nil {
		t.Fatalf("existing entry disturbed by stale Put: rel1=%d err=%v", rel1.Load(), derived1.Err())
	}

	// Newer epoch supersedes existing entry: old held is canceled with ErrLeaseLost and released once.
	held2, cancel2 := context.WithCancel(t.Context())
	defer cancel2()
	installed, evicted, hasEvicted = tbl.Put("m1", 3, "conn-3", held2, nil, func() { rel2.Add(1) })
	if !installed || !hasEvicted || evicted != "conn-2" {
		t.Fatalf("supersede Put = (%v, %q, %v), want (true, conn-2, true)", installed, evicted, hasEvicted)
	}
	if rel1.Load() != 1 {
		t.Fatalf("old release count = %d, want 1", rel1.Load())
	}
	if !errors.Is(context.Cause(derived1), store.ErrLeaseLost) {
		t.Fatalf("old held cause = %v, want ErrLeaseLost", context.Cause(derived1))
	}

	// All and Held reflect current state.
	if heldMap := tbl.Held(); len(heldMap) != 1 || heldMap["m1"] != 3 {
		t.Fatalf("Held = %v, want map[m1:3]", heldMap)
	}
	all := tbl.All()
	if len(all) != 1 || all[0] != (relayapp.HeldEntry[string, string]{ID: "m1", Epoch: 3, Conn: "conn-3"}) {
		t.Fatalf("All = %+v, want single m1@3", all)
	}

	// Drop ignores wrong epoch, drops matching epoch and releases once.
	if _, ok := tbl.Drop("m1", 2); ok {
		t.Fatal("Drop matched wrong epoch")
	}
	dropped, ok := tbl.Drop("m1", 3)
	if !ok || dropped != "conn-3" {
		t.Fatalf("Drop(m1, 3) = (%q, %v), want (conn-3, true)", dropped, ok)
	}
	if rel2.Load() != 1 || tbl.Count() != 0 {
		t.Fatalf("after Drop: rel2=%d count=%d", rel2.Load(), tbl.Count())
	}

	// PutIfOpen admits before StartDrain, rejects atomically after StartDrain.
	if tbl.Draining() {
		t.Fatal("Draining should start false")
	}
	var relOpen, relDrain atomic.Int32
	installed, _, hasEvicted, draining := tbl.PutIfOpen("m2", 1, "conn-open", t.Context(), nil, func() { relOpen.Add(1) })
	if !installed || hasEvicted || draining || tbl.Count() != 1 {
		t.Fatalf("PutIfOpen before drain = (%v, %v, %v) count=%d", installed, hasEvicted, draining, tbl.Count())
	}
	tbl.StartDrain()
	if !tbl.Draining() {
		t.Fatal("Draining should be true after StartDrain")
	}
	installed, evicted, hasEvicted, draining = tbl.PutIfOpen("m3", 1, "conn-drain", t.Context(), nil, func() { relDrain.Add(1) })
	if installed || !draining || hasEvicted || evicted != "" {
		t.Fatalf("PutIfOpen during drain = (%v, %q, %v, %v), want (false, \"\", false, true)", installed, evicted, hasEvicted, draining)
	}
	if relDrain.Load() != 1 || tbl.Count() != 1 {
		t.Fatalf("PutIfOpen during drain: relDrain=%d count=%d", relDrain.Load(), tbl.Count())
	}
	tbl.Drop("m2", 1)
	if relOpen.Load() != 1 {
		t.Fatalf("relOpen = %d, want 1", relOpen.Load())
	}
}

func TestTableParentHeldCancelRunsReleaseOnce(t *testing.T) {
	t.Parallel()
	tbl := relayapp.NewTable[string, int]()
	released := make(chan struct{}, 1)
	var count atomic.Int32
	parent, cancel := context.WithCancelCause(t.Context())

	tbl.Put("k1", 1, 42, parent, nil, func() {
		count.Add(1)
		select {
		case released <- struct{}{}:
		default:
		}
	})
	cancel(store.ErrProcessStopped)
	<-released

	// Dropping afterwards must not call release a second time.
	if _, ok := tbl.Drop("k1", 1); !ok {
		t.Fatal("expected Drop to find k1")
	}
	if count.Load() != 1 {
		t.Fatalf("release count = %d, want 1", count.Load())
	}
}

func TestTableRunHoldLoop(t *testing.T) {
	t.Parallel()
	t0 := time.Unix(1000, 0)

	t.Run("missing entry returns lost", func(t *testing.T) {
		tbl := relayapp.NewTable[string, int]()
		clk := logicalclock.New(t0)
		lost, err := tbl.RunHoldLoop(t.Context(), clk, "missing", 1, time.Second, nil)
		if !lost || !errors.Is(err, store.ErrLeaseLost) {
			t.Fatalf("got (%v, %v), want (true, ErrLeaseLost)", lost, err)
		}
	})

	t.Run("wake and resync drive ticks until drop", func(t *testing.T) {
		tbl := relayapp.NewTable[string, int]()
		clk := newTimerHookClock(t0)
		wake := make(chan struct{}, 1)
		tbl.Put("id1", 5, 1, t.Context(), wake, nil)

		ticks := make(chan int, 4)
		var n atomic.Int32
		done := make(chan struct{})
		var gotLost bool
		var gotErr error
		go func() {
			defer close(done)
			gotLost, gotErr = tbl.RunHoldLoop(t.Context(), clk, "id1", 5, 10*time.Second, func(context.Context) error {
				ticks <- int(n.Add(1))
				return nil
			})
		}()

		<-clk.timers // first resync timer armed
		wake <- struct{}{}
		if got := <-ticks; got != 1 {
			t.Fatalf("first tick = %d, want 1", got)
		}

		<-clk.timers // second resync timer armed
		clk.AdvanceTo(t0.Add(10 * time.Second))
		if got := <-ticks; got != 2 {
			t.Fatalf("second tick = %d, want 2", got)
		}

		<-clk.timers // third resync timer armed
		tbl.Drop("id1", 5)
		<-done
		if !gotLost || !errors.Is(gotErr, store.ErrLeaseLost) {
			t.Fatalf("after Drop: got (%v, %v), want (true, ErrLeaseLost)", gotLost, gotErr)
		}
	})

	t.Run("process stop wraps cause with ErrLeaseLost", func(t *testing.T) {
		tbl := relayapp.NewTable[string, int]()
		clk := newTimerHookClock(t0)
		parent, cancel := context.WithCancelCause(t.Context())
		tbl.Put("id2", 1, 1, parent, nil, nil)

		done := make(chan struct{})
		var gotLost bool
		var gotErr error
		go func() {
			defer close(done)
			gotLost, gotErr = tbl.RunHoldLoop(t.Context(), clk, "id2", 1, time.Minute, nil)
		}()

		<-clk.timers
		cancel(store.ErrProcessStopped)
		<-done
		if !gotLost || !errors.Is(gotErr, store.ErrLeaseLost) || !errors.Is(gotErr, store.ErrProcessStopped) {
			t.Fatalf("got (%v, %v), want lost wrapping ErrLeaseLost and ErrProcessStopped", gotLost, gotErr)
		}
	})

	t.Run("ctx cancel returns not lost", func(t *testing.T) {
		tbl := relayapp.NewTable[string, int]()
		clk := newTimerHookClock(t0)
		tbl.Put("id3", 1, 1, t.Context(), nil, nil)
		ctx, cancel := context.WithCancel(t.Context())

		done := make(chan struct{})
		var gotLost bool
		var gotErr error
		go func() {
			defer close(done)
			gotLost, gotErr = tbl.RunHoldLoop(ctx, clk, "id3", 1, time.Minute, nil)
		}()

		<-clk.timers
		cancel()
		<-done
		if gotLost || !errors.Is(gotErr, context.Canceled) {
			t.Fatalf("got (%v, %v), want (false, context.Canceled)", gotLost, gotErr)
		}
	})

	t.Run("closed wake does not spin and onTick error exits", func(t *testing.T) {
		tbl := relayapp.NewTable[string, int]()
		clk := newTimerHookClock(t0)
		wake := make(chan struct{})
		close(wake)
		tbl.Put("id4", 1, 1, t.Context(), wake, nil)

		boom := errors.New("tick failed")
		done := make(chan struct{})
		var gotLost bool
		var gotErr error
		go func() {
			defer close(done)
			gotLost, gotErr = tbl.RunHoldLoop(t.Context(), clk, "id4", 1, 5*time.Second, func(context.Context) error {
				return boom
			})
		}()

		<-clk.timers
		<-clk.timers // re-armed after closed wake was cleared
		clk.AdvanceTo(t0.Add(5 * time.Second))
		<-done
		if gotLost || !errors.Is(gotErr, boom) {
			t.Fatalf("got (%v, %v), want (false, boom)", gotLost, gotErr)
		}
	})
}
