package app

import (
	"context"
	"crypto/sha256"
	"testing"
	"testing/synctest"
	"time"

	"github.com/mochyai/mochy/internal/identity"
	"github.com/mochyai/mochy/internal/identity/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/store"
)

func closed(ch <-chan struct{}) bool {
	select {
	case <-ch:
		return true
	default:
		return false
	}
}

// waitClosed fails unless ch is closed once every goroutine of the bubble
// is blocked: nothing is left that could still close it.
func waitClosed(t *testing.T, ch <-chan struct{}, what string) {
	t.Helper()
	synctest.Wait()
	if !closed(ch) {
		t.Fatalf("%s: not closed", what)
	}
}

// startRevocations runs WatchRevocations until the test ends.
func startRevocations(t *testing.T, e env) {
	ctx, cancel := context.WithCancel(context.Background())
	stopped := make(chan struct{})
	go func() { e.svc.WatchRevocations(ctx); close(stopped) }()
	if got := <-e.feed.topics; len(got) != 1 || got[0] != identity.RevokedHint {
		t.Fatalf("subscribed to %v", got)
	}
	synctest.Wait()
	t.Cleanup(func() { cancel(); <-stopped })
}

func TestWatchSessionRevocation(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		e := newEnv()
		startRevocations(t, e)
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel() // the connections nobody revokes end with the test
		far := e.clock.Now().Add(24 * time.Hour)
		a1 := e.svc.WatchSession(ctx, "s1", far)
		a2 := e.svc.WatchSession(ctx, "s1", far)
		b := e.svc.WatchSession(ctx, "s2", far)
		none := e.svc.WatchSession(ctx, "", far)
		probe := e.svc.WatchSession(ctx, "probe", far)

		e.feed.in <- store.Hint{Topic: identity.RevokedHint, Payload: []byte("s1")}
		waitClosed(t, a1, "first s1 connection")
		waitClosed(t, a2, "second s1 connection")

		e.feed.in <- store.Hint{Topic: identity.RevokedHint, Payload: []byte("s1")} // repeated Hint is harmless
		e.feed.in <- store.Hint{Topic: identity.RevokedHint, Payload: []byte("")}
		e.feed.in <- store.Hint{Topic: identity.RevokedHint, Payload: []byte("probe")}
		waitClosed(t, probe, "probe")
		if closed(b) || closed(none) {
			t.Fatalf("unrelated connections closed: s2 %v, no-session %v", closed(b), closed(none))
		}
	})
}

func TestWatchSessionDeadline(t *testing.T) {
	cases := []struct {
		name    string
		expires time.Duration // from now; 0 means no session expiry
	}{
		{"short session expiry", 10 * time.Minute},
		{"hour session expiry exceeds old 15m cap", time.Hour},
		{"far session expiry", 30 * 24 * time.Hour},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				e := newEnv()
				now := e.clock.Now()
				exp := now.Add(c.expires)
				done := e.svc.WatchSession(context.Background(), "s1", exp)
				synctest.Wait() // the watcher is waiting on its timer
				deadline, ok := e.clock.NextDeadline()
				if !ok || !deadline.Equal(exp) {
					t.Fatalf("deadline %v (armed %v), want now+%v", deadline.Sub(now), ok, c.expires)
				}
				e.clock.AdvanceTo(deadline.Add(-time.Nanosecond))
				synctest.Wait()
				if closed(done) {
					t.Fatal("closed before deadline")
				}
				e.clock.AdvanceTo(deadline)
				waitClosed(t, done, "at deadline")
			})
		})
	}

	t.Run("no session expiry arms no timer", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			e := newEnv()
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			done := e.svc.WatchSession(ctx, "s1", time.Time{})
			synctest.Wait()
			if deadline, ok := e.clock.NextDeadline(); ok {
				t.Fatalf("zero session expiry armed timer at %v", deadline)
			}
			e.clock.AdvanceTo(e.clock.Now().Add(24 * time.Hour))
			synctest.Wait()
			if closed(done) {
				t.Fatal("zero-expiry watcher closed on clock advance")
			}
			// Empty sessionID + zero expiry returns ctx.Done() directly.
			if direct := e.svc.WatchSession(ctx, "", time.Time{}); direct != ctx.Done() {
				t.Fatal("empty sessionID + zero expiry did not return ctx.Done() directly")
			}
			cancel()
			waitClosed(t, done, "cancelled zero-expiry watcher")
		})
	})
}

// On store.ResyncTopic, WatchRevocations checks all watched sessions against
// SessionStore.Live and revokes missing/expired ones while keeping live ones.
// A transient store error leaves healthy streams open and retries with
// kernel.ReadRetryDelay backoff until the check succeeds.
func TestWatchRevocationsResyncReconcilesAndRetries(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		e := newEnv()
		startRevocations(t, e)

		now := e.clock.Now()
		ref, _ := domain.NewSubjectRef(idp, "u1")
		liveHash := sha256.Sum256([]byte("live-token"))
		liveSess, _ := domain.NewSession(ref, now)
		_ = e.sessions.Create(context.Background(), liveHash, liveSess)

		revokedHash := sha256.Sum256([]byte("revoked-token"))
		revokedSess, _ := domain.NewSession(ref, now)
		_ = e.sessions.Create(context.Background(), revokedHash, revokedSess)

		expiredHash := sha256.Sum256([]byte("expired-token"))
		expiredSess, _ := domain.NewSession(ref, now.Add(-domain.SessionIdle-time.Minute))
		_ = e.sessions.Create(context.Background(), expiredHash, expiredSess)

		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		far := now.Add(24 * time.Hour)
		liveDone := e.svc.WatchSession(ctx, SessionID(liveHash), far)
		revokedDone := e.svc.WatchSession(ctx, SessionID(revokedHash), far)
		expiredDone := e.svc.WatchSession(ctx, SessionID(expiredHash), far)
		noneDone := e.svc.WatchSession(ctx, "", time.Time{})

		// Delete revokedHash directly without sending a RevokedHint, simulating a dropped hint.
		_ = e.sessions.Delete(context.Background(), revokedHash)

		// First two attempts hit transient store errors: streams stay open and backoff grows.
		e.sessions.fail = errDown
		e.feed.in <- store.Hint{Topic: store.ResyncTopic}
		synctest.Wait()
		if closed(liveDone) || closed(revokedDone) || closed(expiredDone) || closed(noneDone) {
			t.Fatal("transient Resync error closed streams prematurely")
		}
		e.clock.AdvanceTo(e.clock.Now().Add(kernel.ReadRetryDelay(1)))
		synctest.Wait()
		if closed(revokedDone) {
			t.Fatal("revoked stream closed while store still failing")
		}

		// Store recovers; advancing by second backoff step retries and revokes dead sessions.
		e.sessions.fail = nil
		e.clock.AdvanceTo(e.clock.Now().Add(kernel.ReadRetryDelay(2)))
		waitClosed(t, revokedDone, "deleted session after retry")
		waitClosed(t, expiredDone, "expired session after retry")
		if closed(liveDone) || closed(noneDone) {
			t.Fatalf("healthy streams closed on Resync: live=%v none=%v", closed(liveDone), closed(noneDone))
		}
	})
}

func TestWatchSessionAlreadyExpired(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		e := newEnv()
		done := e.svc.WatchSession(context.Background(), "s1", e.clock.Now())
		waitClosed(t, done, "expired session")
	})
}

// A connection that ended on its own leaves no trace a later revocation
// trips over: revoking its session afterwards neither blocks nor panics,
// and another connection of the same session is still revoked.
func TestWatchSessionCtxEnd(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		e := newEnv()
		startRevocations(t, e)
		ctx, cancel := context.WithCancel(context.Background())
		gone := e.svc.WatchSession(ctx, "s1", time.Time{})
		stays := e.svc.WatchSession(context.Background(), "s1", time.Time{})
		cancel()
		waitClosed(t, gone, "cancelled ctx")
		if closed(stays) {
			t.Fatal("ending one connection ended the other")
		}
		e.feed.in <- store.Hint{Topic: identity.RevokedHint, Payload: []byte("s1")}
		waitClosed(t, stays, "revoked after the first connection ended")
		e.feed.in <- store.Hint{Topic: identity.RevokedHint, Payload: []byte("s1")}
		synctest.Wait()
	})
}

// Watchers registered between HTTP startup and WatchRevocations's Subscribe
// are reconciled immediately once the subscription is established.
func TestWatchRevocationsStartupReconcile(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		e := newEnv()
		now := e.clock.Now()
		ref, _ := domain.NewSubjectRef(idp, "u-startup")

		liveHash := sha256.Sum256([]byte("startup-live"))
		liveSess, _ := domain.NewSession(ref, now)
		_ = e.sessions.Create(context.Background(), liveHash, liveSess)

		goneHash := sha256.Sum256([]byte("startup-gone"))
		goneSess, _ := domain.NewSession(ref, now)
		_ = e.sessions.Create(context.Background(), goneHash, goneSess)

		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		far := now.Add(24 * time.Hour)
		liveDone := e.svc.WatchSession(ctx, SessionID(liveHash), far)
		goneDone := e.svc.WatchSession(ctx, SessionID(goneHash), far)

		// Delete before WatchRevocations starts; no RevokedHint can be delivered.
		_ = e.sessions.Delete(context.Background(), goneHash)

		startRevocations(t, e)
		waitClosed(t, goneDone, "pre-subscribe deleted session")
		if closed(liveDone) {
			t.Fatal("live session closed by startup reconcile")
		}
	})
}

// Periodic sweep catches out-of-band session deletions (e.g. admin SQL DELETE
// without RevokedHint or Resync) while keeping healthy live sessions open
// across multiple sweep intervals.
func TestWatchRevocationsPeriodicSweep(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		e := newEnv()
		startRevocations(t, e)

		now := e.clock.Now()
		ref, _ := domain.NewSubjectRef(idp, "u-sweep")

		liveHash := sha256.Sum256([]byte("sweep-live"))
		liveSess, _ := domain.NewSession(ref, now)
		_ = e.sessions.Create(context.Background(), liveHash, liveSess)

		delHash := sha256.Sum256([]byte("sweep-del"))
		delSess, _ := domain.NewSession(ref, now)
		_ = e.sessions.Create(context.Background(), delHash, delSess)

		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		far := now.Add(24 * time.Hour)
		liveDone := e.svc.WatchSession(ctx, SessionID(liveHash), far)
		delDone := e.svc.WatchSession(ctx, SessionID(delHash), far)

		// First sweep: both sessions live -> neither closes.
		e.clock.AdvanceTo(e.clock.Now().Add(sweepInterval))
		synctest.Wait()
		if closed(liveDone) || closed(delDone) {
			t.Fatalf("healthy sessions closed on first sweep: live=%v del=%v", closed(liveDone), closed(delDone))
		}

		// Out-of-band row deletion (no RevokedHint, no ResyncTopic).
		_ = e.sessions.Delete(context.Background(), delHash)
		e.clock.AdvanceTo(e.clock.Now().Add(sweepInterval))
		waitClosed(t, delDone, "out-of-band deleted session on periodic sweep")
		if closed(liveDone) {
			t.Fatal("live session closed on second sweep")
		}

		// A third sweep still leaves the live session open.
		e.clock.AdvanceTo(e.clock.Now().Add(sweepInterval))
		synctest.Wait()
		if closed(liveDone) {
			t.Fatal("live session closed on third sweep")
		}
	})
}
