package app

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"testing"
	"testing/synctest"
	"time"

	"github.com/mochyai/mochy/internal/egress"
	"github.com/mochyai/mochy/internal/model/domain"
	"github.com/mochyai/mochy/internal/testkit/logicalclock"
)

// A request that loses the user's computer twice and then gets through is
// retried on the same channel, gives no fallback and no health mark, and a
// retry notice is switchable only when another channel exists (v1-gaps
// memory-1#47 asks for this test; main-0fe2cfe#8/9 for the switchable flag).
func TestComputerLostTwiceThenServes(t *testing.T) {
	t.Parallel()
	for _, channels := range [][]domain.ChannelID{{"a"}, {"a", "b"}} {
		for _, stream := range []bool{false, true} {
			t.Run(fmt.Sprintf("channels=%d/stream=%v", len(channels), stream), func(t *testing.T) {
				e := newBindEnv(t, channels...)
				e.onMachine("machine", "a")
				lost := &egress.Error{Kind: egress.KindInterrupted, MaybeSent: true, Reason: egress.ReasonExecutorLost}
				e.sender.script["a"] = []reply{{sendErr: lost}, {sendErr: lost}}
				var notices noticeLog
				got, err := e.run(t, &notices, stream)
				retries, fallbacks := notices.snapshot()
				if err != nil || got != "ok" || !slices.Equal(e.sender.channels(), []string{"a", "a", "a"}) {
					t.Fatalf("reply=%q err=%v sends=%v", got, err, e.sender.channels())
				}
				if len(retries) != 5 || len(fallbacks) != 0 || len(e.states.markLog()) != 0 {
					t.Fatalf("retries=%+v fallbacks=%+v health=%v", retries, fallbacks, e.states.markLog())
				}
				for i, r := range retries {
					wantSwitchable := r.Phase != "recovered" && len(channels) > 1
					if r.Switchable != wantSwitchable {
						t.Fatalf("retry switchable=%v, channels=%d", r.Switchable, len(channels))
					}
					if got, want := r.Reason, RetryMachineDisconnected; got != want {
						t.Fatalf("retry %d reason=%q, want %q", i, got, want)
					}
				}
				if got := []string{retries[0].Phase, retries[1].Phase, retries[2].Phase, retries[3].Phase, retries[4].Phase}; !slices.Equal(got, []string{"waiting", "retrying", "waiting", "retrying", "recovered"}) {
					t.Fatalf("phases=%v", got)
				}
			})
		}
	}
}

// A stop during a long backoff ends the call at once as a stop, not as a
// model failure: no further send, no health mark, and no new usage row.
func TestStopDuringBackoffEndsAsStop(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		e := newBindEnv(t, "a", "b")
		e.warm("a")
		e.router.opts.Backoff = func(int) time.Duration { return time.Hour }
		e.sender.script["a"] = failing(1, 503, overloaded)
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		retries := make(chan struct{})
		e.spec.Notices = &noticeLog{onRetry: func(Retry) { close(retries) }}
		b, err := e.router.Bind(ctx, e.spec)
		if err != nil {
			t.Fatal(err)
		}
		defer b.Release()
		_, err = b.Model.Generate(ctx, nil)
		if !b.Failover.ShouldFailover(ctx, nil, err) {
			t.Fatalf("first failure=%v", err)
		}
		next, err := b.Failover.Next(ctx, 1, err)
		if err != nil {
			t.Fatal(err)
		}
		done := make(chan error, 1)
		go func() { _, err := next.Generate(ctx, nil); done <- err }()
		<-retries
		synctest.Wait()
		cancel()
		stopped := time.Now()
		err = <-done
		// The hour-long wait is in virtual time: the clock only moves when
		// every goroutine is blocked, so a wait that outlives the stop shows.
		if waited := time.Since(stopped); waited != 0 {
			t.Fatalf("the stop waited %v of the backoff", waited)
		}
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("backoff ended as %v", err)
		}
		if _, ok := errors.AsType[*CallError](err); ok {
			t.Fatalf("stop became model error: %v", err)
		}
		if e.sender.count("a") != 1 || e.sender.count("b") != 0 || len(e.states.markLog()) != 0 {
			t.Fatalf("sends=%v marks=%v", e.sender.channels(), e.states.markLog())
		}
		// The failed request was already settled; canceling its backoff opens no new row.
		if !slices.Equal(e.usage.events, []string{"begin:a", "finish:a:failed"}) {
			t.Fatalf("usage=%v", e.usage.events)
		}
	})
}

// The window in which a failed channel is retried briefly is measured from
// the failure time: a clock that jumps back, or stays within the window, keeps
// it short, and one past the window restores the full retries. A jump never
// shortens the window past its bound or leaves the channel suspect forever.
func TestSuspectWindowUnderClockJumps(t *testing.T) {
	t.Parallel()
	failed := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	for _, tc := range []struct {
		name  string
		shift time.Duration
		calls int
	}{
		{"backward", -time.Hour, 2}, {"inside", 29 * time.Minute, 2}, {"expired", 31 * time.Minute, 11},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newBindEnv(t, "a", "b")
			e.router.opts.Clock = logicalclock.New(failed.Add(tc.shift))
			e.warm("a")
			e.states.seedFailure(domain.OwnerScope(owner), hk("a"), failed)
			e.sender.script["a"] = failing(11, 503, overloaded)
			if got, err := e.run(t, nil, false); err != nil || got != "ok" {
				t.Fatalf("reply=%q err=%v", got, err)
			}
			if n := e.sender.count("a"); n != tc.calls {
				t.Fatalf("calls=%d, want %d", n, tc.calls)
			}
		})
	}
}
