package app_test

import (
	"errors"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	relayapp "github.com/mochyai/mochy/internal/relay/app"
	"github.com/mochyai/mochy/internal/testkit/logicalclock"
)

func TestCoalescerFirstImmediateWindowAndThresholds(t *testing.T) {
	t.Parallel()
	t0 := time.Unix(1000, 0)
	clk := newTimerHookClock(t0)

	batches := make(chan []string, 16)
	c := relayapp.NewCoalescer(clk, 15*time.Millisecond, 3, 10, func(s string) int64 {
		return int64(len(s))
	}, func(items []string) error {
		batches <- slices.Clone(items)
		return nil
	})

	// First item flushes immediately without waiting for the window.
	if err := c.Submit("a", false); err != nil {
		t.Fatal(err)
	}
	if got := <-batches; !slices.Equal(got, []string{"a"}) {
		t.Fatalf("batch 1 = %v, want [a]", got)
	}

	// Subsequent items coalesce until the window expires.
	if err := c.Submit("b", false); err != nil {
		t.Fatal(err)
	}
	if d := <-clk.timers; d != 15*time.Millisecond {
		t.Fatalf("window timer = %v, want 15ms", d)
	}
	if err := c.Submit("c", false); err != nil {
		t.Fatal(err)
	}
	select {
	case got := <-batches:
		t.Fatalf("flushed before window: %v", got)
	default:
	}
	clk.AdvanceTo(t0.Add(15 * time.Millisecond))
	if got := <-batches; !slices.Equal(got, []string{"b", "c"}) {
		t.Fatalf("batch 2 = %v, want [b c]", got)
	}

	// immediate=true flushes queued items without advancing the clock.
	if err := c.Submit("d", false); err != nil {
		t.Fatal(err)
	}
	<-clk.timers
	if err := c.Submit("e", true); err != nil {
		t.Fatal(err)
	}
	if got := <-batches; !slices.Equal(got, []string{"d", "e"}) {
		t.Fatalf("batch 3 = %v, want [d e]", got)
	}

	// Reaching maxItems (3) flushes immediately.
	for _, s := range []string{"1", "2", "3"} {
		if err := c.Submit(s, false); err != nil {
			t.Fatal(err)
		}
	}
	if got := <-batches; !slices.Equal(got, []string{"1", "2", "3"}) {
		t.Fatalf("batch 4 = %v, want [1 2 3]", got)
	}

	// Reaching maxBytes (10) flushes immediately.
	if err := c.Submit("123456", false); err != nil {
		t.Fatal(err)
	}
	if err := c.Submit("7890", false); err != nil {
		t.Fatal(err)
	}
	if got := <-batches; !slices.Equal(got, []string{"123456", "7890"}) {
		t.Fatalf("batch 5 = %v, want [123456 7890]", got)
	}

	// A single item exceeding maxBytes still flushes cleanly without deadlocking.
	if err := c.Submit("0123456789abcdef", false); err != nil {
		t.Fatal(err)
	}
	if got := <-batches; !slices.Equal(got, []string{"0123456789abcdef"}) {
		t.Fatalf("batch 6 = %v, want oversized single item", got)
	}

	// Remaining item flushes on Close.
	if err := c.Submit("tail", false); err != nil {
		t.Fatal(err)
	}
	if err := c.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if got := <-batches; !slices.Equal(got, []string{"tail"}) {
		t.Fatalf("batch 7 = %v, want [tail]", got)
	}
	if err := c.Submit("after-close", false); !errors.Is(err, relayapp.ErrCoalescerClosed) {
		t.Fatalf("Submit after Close = %v, want ErrCoalescerClosed", err)
	}
	if err := c.Close(); err != nil {
		t.Fatalf("second Close = %v, want nil", err)
	}
}

func TestCoalescerFailClosedAndBackpressure(t *testing.T) {
	t.Parallel()
	clk := logicalclock.New(time.Unix(1000, 0))

	boom := errors.New("write failed")
	inFlush := make(chan struct{})
	releaseFlush := make(chan struct{})
	var calls atomic.Int32

	c := relayapp.NewCoalescer(clk, 0, 2, 100, func(s string) int64 {
		return int64(len(s))
	}, func(_ []string) error {
		if calls.Add(1) == 1 {
			close(inFlush)
			<-releaseFlush
			return boom
		}
		return nil
	})

	// Item 1 enters the blocked first flush.
	if err := c.Submit("first", false); err != nil {
		t.Fatal(err)
	}
	<-inFlush

	// Fill bounded pending queue (queueMaxItems = maxItems*2 = 4).
	for range 4 {
		if err := c.Submit("x", false); err != nil {
			t.Fatal(err)
		}
	}

	// Next Submit blocks until the failing flush unblocks it with the latched error.
	blockedErr := make(chan error, 1)
	go func() {
		blockedErr <- c.Submit("blocked", false)
	}()

	close(releaseFlush)
	if err := <-blockedErr; !errors.Is(err, boom) {
		t.Fatalf("blocked Submit err = %v, want boom", err)
	}
	if err := c.Close(); !errors.Is(err, boom) {
		t.Fatalf("Close err = %v, want boom", err)
	}
	if err := c.Err(); !errors.Is(err, boom) {
		t.Fatalf("Err() = %v, want boom", err)
	}
	if err := c.Submit("after-err", true); !errors.Is(err, boom) {
		t.Fatalf("Submit after fail = %v, want boom", err)
	}
	if got := calls.Load(); got != 1 {
		t.Fatalf("flush calls = %d, want 1 (fail-closed must discard queued items)", got)
	}
}

func TestCoalescerPreservesOrder(t *testing.T) {
	t.Parallel()
	clk := logicalclock.New(time.Unix(1000, 0))
	var (
		mu  sync.Mutex
		got []int
	)
	c := relayapp.NewCoalescer(clk, 0, 8, 0, nil, func(items []int) error {
		mu.Lock()
		got = append(got, items...)
		mu.Unlock()
		return nil
	})

	const total = 200
	for i := range total {
		if err := c.Submit(i, false); err != nil {
			t.Fatal(err)
		}
	}
	if err := c.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if len(got) != total {
		t.Fatalf("len(got) = %d, want %d", len(got), total)
	}
	for i := range total {
		if got[i] != i {
			t.Fatalf("got[%d] = %d, want %d", i, got[i], i)
		}
	}
}

func TestCoalescerSubmitAndWaitFailsWithoutDeadlockOnPriorBatchError(t *testing.T) {
	t.Parallel()
	clk := logicalclock.New(time.Unix(1000, 0))

	boom := errors.New("prior batch failed")
	inFlush := make(chan struct{})
	releaseFlush := make(chan struct{})
	var calls atomic.Int32

	c := relayapp.NewCoalescer(clk, 0, 2, 100, func(s string) int64 {
		return int64(len(s))
	}, func(_ []string) error {
		if calls.Add(1) == 1 {
			close(inFlush)
			<-releaseFlush
			return boom
		}
		return nil
	})

	// Item 1 enters the blocked first flush.
	if err := c.Submit("first", false); err != nil {
		t.Fatal(err)
	}
	<-inFlush

	// Enqueue a waiting caller while batch 1 is still in flight.
	waitDone := make(chan error, 1)
	go func() {
		waitDone <- c.SubmitAndWait("second")
	}()
	// Ensure a second waiter queued behind it also unblocks cleanly.
	waitDone2 := make(chan error, 1)
	go func() {
		waitDone2 <- c.SubmitAndWait("third")
	}()

	close(releaseFlush)

	for i, ch := range []chan error{waitDone, waitDone2} {
		if err := <-ch; !errors.Is(err, boom) {
			t.Fatalf("waiter %d err = %v, want boom", i+1, err)
		}
	}
	if err := c.SubmitAndWait("after-err"); !errors.Is(err, boom) {
		t.Fatalf("SubmitAndWait after error = %v, want boom", err)
	}
	if err := c.Close(); !errors.Is(err, boom) {
		t.Fatalf("Close = %v, want boom", err)
	}
	if got := calls.Load(); got != 1 {
		t.Fatalf("flush calls = %d, want 1", got)
	}
}

func TestCoalescerWindowAccountsForTimeSpentInPriorFlush(t *testing.T) {
	t.Parallel()
	t0 := time.Unix(2000, 0)
	clk := newTimerHookClock(t0)

	inFirstFlush := make(chan struct{})
	releaseFirstFlush := make(chan struct{})
	batches := make(chan []string, 4)
	var calls atomic.Int32

	c := relayapp.NewCoalescer(clk, 15*time.Millisecond, 4, 100, func(s string) int64 {
		return int64(len(s))
	}, func(items []string) error {
		if calls.Add(1) == 1 {
			close(inFirstFlush)
			<-releaseFirstFlush
		}
		batches <- slices.Clone(items)
		return nil
	})
	defer func() {
		if err := c.Close(); err != nil {
			t.Errorf("Close: %v", err)
		}
	}()

	if err := c.Submit("first", false); err != nil {
		t.Fatal(err)
	}
	<-inFirstFlush

	// Item 2 is queued at t0 while batch 1 is flushing; batch 1 takes 10ms.
	if err := c.Submit("second", false); err != nil {
		t.Fatal(err)
	}
	clk.AdvanceTo(t0.Add(10 * time.Millisecond))
	close(releaseFirstFlush)
	<-batches

	// Remaining window for item 2 must be only 5ms (15ms - 10ms), not a fresh 15ms.
	if d := <-clk.timers; d != 5*time.Millisecond {
		t.Fatalf("armed window timer = %v, want 5ms", d)
	}
	clk.AdvanceTo(t0.Add(15 * time.Millisecond))
	if got := <-batches; !slices.Equal(got, []string{"second"}) {
		t.Fatalf("batch 2 = %v, want [second]", got)
	}
}
