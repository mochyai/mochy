package app

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"testing/synctest"
	"time"

	"github.com/mochyai/mochy/internal/execution/domain"
	"github.com/mochyai/mochy/internal/kernel"
)

// stopsOf returns the cause ctx ended with once every goroutine of the
// bubble is blocked, failing if it has not ended by then.
func stopsOf(t *testing.T, ctx context.Context) error {
	t.Helper()
	synctest.Wait()
	if ctx.Err() == nil {
		t.Fatal("the watched attempt was not stopped")
	}
	return context.Cause(ctx)
}

// stillRunning fails when ctx has ended once every goroutine of the bubble
// is blocked.
func stillRunning(t *testing.T, ctx context.Context) {
	t.Helper()
	synctest.Wait()
	if ctx.Err() != nil {
		t.Fatalf("stopped early: %v", context.Cause(ctx))
	}
}

// markStopping writes the stop the way another process's Tx would, whose
// Hint this process never gets.
func (h *harness) markStopping(t *testing.T, id kernel.ExecID, r domain.CancelReason) {
	t.Helper()
	h.db.view(func(st *fakeState) {
		row := st.execs[id]
		row.snap.State, row.snap.CancelReason = domain.StateStopping, r
		st.execs[id] = row
	})
}

// TestStopWatchResyncAfterLostHint: a stop committed elsewhere whose Hint
// is lost reaches the holder on the next Resync, with the stop's reason.
func TestStopWatchResyncAfterLostHint(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		h := newHarness(t)
		h.startRoot(t, "root")
		h.StopWatch().Start(t.Context())
		actx, release := h.StopWatch().Watch(t.Context(), "root", "o1")
		defer release()

		h.markStopping(t, "root", domain.Deleted)
		stillRunning(t, actx)
		h.hints.resync()
		err := stopsOf(t, actx)
		if !errors.Is(err, domain.ErrStopped) || err.Error() != domain.Stopped(domain.StopDeleted).Error() {
			t.Fatalf("cause %v, want domain.ErrStopped (deleted)", err)
		}
	})
}

// TestStopWatchPaths: a stop from this process reaches its attempt on
// commit, with no Hint; a peer's stop through the Hint naming the
// execution. A Hint for another execution, a released watch and an ended
// execution stop nothing.
func TestStopWatchPaths(t *testing.T) {
	t.Parallel()
	t.Run("local stop needs no hint", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			h := newHarness(t)
			h.startRoot(t, "root")
			// No Start: nothing here listens to Hints.
			actx, release := h.StopWatch().Watch(t.Context(), "root", "o1")
			defer release()
			if _, err := h.Cancel(ctx, CancelCmd{Owner: "o1", ID: "root", Reason: domain.UserStop}); err != nil {
				t.Fatal(err)
			}
			if err := stopsOf(t, actx); !errors.Is(err, domain.ErrStopped) {
				t.Fatalf("cause %v", err)
			}
		})
	})
	t.Run("peer stop through its hint", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			h := newHarness(t)
			h.startRoot(t, "root")
			h.StopWatch().Start(t.Context())
			actx, release := h.StopWatch().Watch(t.Context(), "root", "o1")
			defer release()
			h.markStopping(t, "root", domain.UserStop)
			h.hints.publish(StopTopic, "other")
			stillRunning(t, actx)
			h.hints.publish(StopTopic, "root")
			if err := stopsOf(t, actx); !errors.Is(err, domain.ErrStopped) {
				t.Fatalf("cause %v", err)
			}
		})
	})
	t.Run("released watch is not stopped", func(t *testing.T) {
		h := newHarness(t)
		h.startRoot(t, "root")
		actx, release := h.StopWatch().Watch(t.Context(), "root", "o1")
		release()
		if !errors.Is(context.Cause(actx), context.Canceled) {
			t.Fatalf("released cause %v, want context.Canceled", context.Cause(actx))
		}
		if _, err := h.Cancel(ctx, CancelCmd{Owner: "o1", ID: "root", Reason: domain.UserStop}); err != nil {
			t.Fatal(err)
		}
		if errors.Is(context.Cause(actx), domain.ErrStopped) {
			t.Fatal("a released watch was stopped")
		}
	})
}

// TestStopWatchRecoversFromFailedReread: a stop whose Hint arrived but
// whose reread failed reaches the attempt anyway, with no further Hint or
// Resync: the watcher reads again after kernel.ReadRetryDelay, as often as
// it takes. Once nothing is watched any more it stops reading.
func TestStopWatchRecoversFromFailedReread(t *testing.T) {
	t.Parallel()
	for _, failed := range []int{1, 4} {
		t.Run(fmt.Sprintf("%d failed rereads", failed), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				h := newHarness(t)
				h.startRoot(t, "root")
				h.StopWatch().Start(t.Context())
				actx, release := h.StopWatch().Watch(t.Context(), "root", "o1")
				defer release()

				h.markStopping(t, "root", domain.UserStop)
				h.db.early = failed
				h.hints.publish(StopTopic, "root")
				synctest.Wait()
				if err := context.Cause(actx); err != nil {
					t.Fatalf("stopped before a reread succeeded: %v", err)
				}
				for i := 1; i <= failed; i++ {
					<-time.After(kernel.ReadRetryDelay(i))
					synctest.Wait()
				}
				if err := context.Cause(actx); !errors.Is(err, domain.ErrStopped) {
					t.Fatalf("cause %v after %d retries, want domain.ErrStopped", err, failed)
				}
			})
		})
	}
	t.Run("a failure after a recovery starts the delays over", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			h := newHarness(t)
			h.startRoot(t, "root")
			h.StopWatch().Start(t.Context())
			first, releaseFirst := h.StopWatch().Watch(t.Context(), "root", "o1")
			defer releaseFirst()

			h.markStopping(t, "root", domain.UserStop)
			h.db.early = 3
			h.hints.publish(StopTopic, "root")
			synctest.Wait()
			for i := 1; i <= 3; i++ {
				<-time.After(kernel.ReadRetryDelay(i))
				synctest.Wait()
			}
			if err := context.Cause(first); !errors.Is(err, domain.ErrStopped) {
				t.Fatalf("cause %v after 3 retries, want domain.ErrStopped", err)
			}

			// The reread that succeeded ended the retrying; an attempt that
			// starts under the same stop and meets one failed reread waits the
			// first delay again, not the fourth.
			second, releaseSecond := h.StopWatch().Watch(t.Context(), "root", "o1")
			defer releaseSecond()
			h.db.early = 1
			h.hints.publish(StopTopic, "root")
			synctest.Wait()
			<-time.After(kernel.ReadRetryDelay(1))
			synctest.Wait()
			if err := context.Cause(second); !errors.Is(err, domain.ErrStopped) {
				t.Fatalf("cause %v one first-delay after a failed reread, want domain.ErrStopped", err)
			}
		})
	})
	t.Run("nothing watched, nothing read", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			h := newHarness(t)
			h.startRoot(t, "root")
			h.StopWatch().Start(t.Context())
			_, release := h.StopWatch().Watch(t.Context(), "root", "o1")

			h.db.early = 1
			h.hints.publish(StopTopic, "root")
			synctest.Wait()
			release()
			h.db.early = 1
			<-time.After(kernel.ReadRetryCap)
			synctest.Wait()
			h.db.view(func(*fakeState) {
				if h.db.early != 1 {
					t.Fatal("the watcher read again with no execution watched")
				}
			})
		})
	})
}
