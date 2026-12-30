package app

import (
	"errors"
	"slices"
	"testing"
	"testing/synctest"
	"time"

	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/kernel/wallclock"
	"github.com/mochyai/mochy/internal/model/domain"
	"github.com/mochyai/mochy/internal/testkit/logicalclock"
	usagedomain "github.com/mochyai/mochy/internal/usage/domain"
)

func newTwoSourceGroupEnv(t *testing.T, clock *logicalclock.Clock, innerPolicy, outerPolicy domain.RetryPolicy, userChans ...domain.ChannelID) (*bindEnv, []string) {
	t.Helper()
	e := newBindEnv(t, userChans...)
	list := []SystemListing{{Model: "m1"}}
	ch := SystemChannel{
		ID:     "public",
		Models: list,
		Retry:  &innerPolicy,
		Sources: []SystemChannel{
			{ID: "s1", Format: domain.FormatOpenAI, BaseURL: "https://s1.example", Key: kernel.NewSecret("k1"), Models: list},
			{ID: "s2", Format: domain.FormatOpenAI, BaseURL: "https://s2.example", Key: kernel.NewSecret("k2"), Models: list},
		},
	}
	sys, err := NewSystemChannels([]SystemChannel{ch}, nil)
	if err != nil {
		t.Fatal(err)
	}
	opts := []Option{WithSystem(sys), WithRetryPolicy(outerPolicy), noBackoff}
	if clock != nil {
		opts = append(opts, WithClock(clock))
	}
	e.router = NewRouter(e.routes, e.states, e.sender, e.chats, e.creds, e.images, e.usage.log(), true, opts...)
	e.routes.order = append([]domain.ChannelID{"managed:public"}, userChans...)
	return e, firstGroupSourceKeys(sys)
}

func TestGroupInnerSourceStickinessPreventsCrossRunPingPong(t *testing.T) {
	t.Parallel()
	t0 := time.Date(2026, 7, 1, 12, 0, 0, 0, time.UTC)
	clock := logicalclock.New(t0)
	inner := domain.RetryPolicy{MaxRetries: 5, SuspectWindow: 30 * time.Minute}
	outer := domain.RetryPolicy{MaxRetries: 5, SuspectWindow: 30 * time.Minute}
	e, keys := newTwoSourceGroupEnv(t, clock, inner, outer, "own")

	// Run 1 at t0 (cold): primary s1 fails 503 -> cold fast-fail (FastRetries+1=3 attempts, not 6),
	// then switches silently to backup s2 which serves.
	e.sender.script[keys[0]] = failing(10, 503, overloaded)
	var log1 noticeLog
	if reply, err := e.run(t, &log1, true); err != nil || reply != "ok" {
		t.Fatalf("run 1: reply=%q err=%v", reply, err)
	}
	if got0, got1 := e.sender.count(keys[0]), e.sender.count(keys[1]); got0 != domain.FastRetries+1 || got1 != 1 {
		t.Fatalf("run 1 counts s1=%d s2=%d, want %d/1", got0, got1, domain.FastRetries+1)
	}
	if r, fb := log1.snapshot(); len(r) != 0 || len(fb) != 0 {
		t.Fatalf("run 1 leaked notices: retries=%+v fallbacks=%+v", r, fb)
	}
	st := e.states.route(e.spec.Branch)
	if st == nil || !st.ServedAt.IsZero() || !st.WarmAt.Equal(t0) || st.Inner == nil ||
		string(st.Inner.Channel.ID) != keys[1] || !st.Inner.ServedAt.Equal(t0) || !st.Inner.WarmAt.Equal(t0) {
		t.Fatalf("after run 1: route=%+v (inner=%+v)", st, st.Inner)
	}

	// Route preview still exposes only the public channel without leaking private sources.
	prev, err := e.router.Preview(t.Context(), owner, "m1", e.spec.Branch, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(prev.Hops) != 2 || prev.Hops[0].Key != "managed:public" || prev.Hops[0].Sticky {
		t.Fatalf("preview = %+v, want non-sticky primary managed:public", prev.Hops)
	}

	// Run 2 at t0+1m (within 5m StickyTTL), even with primary s1 healthy again:
	// stays directly on backup s2 with 0 requests to s1 and sliding-refreshes
	// Inner.ServedAt on each consecutive round on the backup source.
	t1 := t0.Add(time.Minute)
	clock.AdvanceTo(t1)
	e.sender.sent = nil
	e.sender.script[keys[0]] = nil
	e.spec.Run, e.spec.Admit = "run-2", "k2"
	savesBeforeRun2 := e.states.saves
	b2, err := e.router.Bind(t.Context(), e.spec)
	if err != nil {
		t.Fatal(err)
	}
	if reply, err := turn(t, b2); err != nil || reply != "ok" {
		b2.Release()
		t.Fatalf("run 2 round 1: reply=%q err=%v", reply, err)
	}
	// Round 1 on a new run performs pre-claim + serve sliding refresh (2 writes).
	if e.states.saves != savesBeforeRun2+2 {
		b2.Release()
		t.Fatalf("run 2 round 1 saves=%d, want %d", e.states.saves, savesBeforeRun2+2)
	}
	t1b := t1.Add(30 * time.Second)
	clock.AdvanceTo(t1b)
	if reply, err := turn(t, b2); err != nil || reply != "ok" {
		b2.Release()
		t.Fatalf("run 2 round 2: reply=%q err=%v", reply, err)
	}
	b2.Release()
	// Consecutive round on a non-primary inner source refreshes Inner.ServedAt (+1 write).
	if e.states.saves != savesBeforeRun2+3 {
		t.Fatalf("run 2 round 2 saves=%d, want %d", e.states.saves, savesBeforeRun2+3)
	}
	if !slices.Equal(e.sender.channels(), []string{keys[1], keys[1]}) {
		t.Fatalf("run 2 sent = %v, want [%s %s] (sticky backup)", e.sender.channels(), keys[1], keys[1])
	}
	st = e.states.route(e.spec.Branch)
	if st == nil || st.Inner == nil || !st.Inner.ServedAt.Equal(t1b) || !st.Inner.WarmAt.Equal(t1b) {
		t.Fatalf("after run 2: route=%+v (inner=%+v), want sliding refresh at %v", st, st.Inner, t1b)
	}

	// Run 3 at t0+5m30s (past t0+5m, but 4m < 5m after t1b sliding refresh):
	// still sticky on warm s2 and receives full MaxRetries=5 (4 transient 503s then ok, not capped at FastRetries=2).
	t2 := t0.Add(5*time.Minute + 30*time.Second)
	clock.AdvanceTo(t2)
	e.states.clearFailure(domain.SystemScope(), keys[0]+"|m1") // primary s1 is healthy so s2 would cold fast-fail if warmth were lost
	e.sender.sent = nil
	e.sender.script[keys[1]] = failing(4, 503, overloaded)
	e.spec.Run, e.spec.Admit = "run-3", "k3"
	if reply, err := e.run(t, nil, true); err != nil || reply != "ok" {
		t.Fatalf("run 3: reply=%q err=%v", reply, err)
	}
	if got0, got1 := e.sender.count(keys[0]), e.sender.count(keys[1]); got0 != 0 || got1 != 5 {
		t.Fatalf("run 3 counts s1=%d s2=%d, want 0/5 (warm full retry budget)", got0, got1)
	}

	// Run 4 past StickyTTL (t2+5m): silently returns to primary s1 with 0 notices.
	clock.AdvanceTo(t2.Add(5 * time.Minute))
	e.sender.sent = nil
	e.sender.script[keys[1]] = nil
	e.spec.Run, e.spec.Admit = "run-4", "k4"
	var log4 noticeLog
	if reply, err := e.run(t, &log4, true); err != nil || reply != "ok" {
		t.Fatalf("run 4: reply=%q err=%v", reply, err)
	}
	if !slices.Equal(e.sender.channels(), []string{keys[0]}) {
		t.Fatalf("run 4 sent = %v, want [%s] (back to primary)", e.sender.channels(), keys[0])
	}
	if r, fb := log4.snapshot(); len(r) != 0 || len(fb) != 0 {
		t.Fatalf("run 4 notices: retries=%+v fallbacks=%+v", r, fb)
	}
	st = e.states.route(e.spec.Branch)
	if st == nil || st.Inner == nil || !st.Inner.ServedAt.IsZero() || !st.Inner.WarmAt.Equal(t2.Add(5*time.Minute)) {
		t.Fatalf("after run 4: inner=%+v, want ServedAt cleared and WarmAt updated", st.Inner)
	}
}

func TestGroupPrimaryInnerSourceWarmRefreshAhead(t *testing.T) {
	t.Parallel()
	t0 := time.Date(2026, 7, 1, 10, 0, 0, 0, time.UTC)
	clock := logicalclock.New(t0)
	inner := domain.RetryPolicy{MaxRetries: 5, SuspectWindow: 30 * time.Minute}
	outer := domain.RetryPolicy{MaxRetries: 5, SuspectWindow: 30 * time.Minute}
	e, keys := newTwoSourceGroupEnv(t, clock, inner, outer)

	b, err := e.router.Bind(t.Context(), e.spec)
	if err != nil {
		t.Fatal(err)
	}
	// Round 1 at t0: pre-claim (WarmAt=0) + serve (WarmAt=t0, Inner.WarmAt=t0, Inner.ServedAt=0).
	if _, err := turn(t, b); err != nil {
		t.Fatal(err)
	}
	savesAfterRound1 := e.states.saves
	st := e.states.route(e.spec.Branch)
	if st == nil || st.Inner == nil || !st.Inner.ServedAt.IsZero() || !st.Inner.WarmAt.Equal(t0) {
		t.Fatalf("round 1: route=%+v (inner=%+v)", st, st.Inner)
	}

	// Round 2 at t0+2m29s (< StickyTTL/2): zero extra SaveRoute writes.
	clock.AdvanceTo(t0.Add(2*time.Minute + 29*time.Second))
	if _, err := turn(t, b); err != nil {
		t.Fatal(err)
	}
	if e.states.saves != savesAfterRound1 {
		t.Fatalf("round 2 (< TTL/2): saves=%d, want %d", e.states.saves, savesAfterRound1)
	}

	// Round 3 at t0+2m30s (== StickyTTL/2, across reload()): refreshes WarmAt on both layers.
	tRefresh := t0.Add(2*time.Minute + 30*time.Second)
	clock.AdvanceTo(tRefresh)
	if _, err := turn(t, b); err != nil {
		t.Fatal(err)
	}
	b.Release()
	if e.states.saves != savesAfterRound1+1 {
		t.Fatalf("round 3 (== TTL/2): saves=%d, want %d", e.states.saves, savesAfterRound1+1)
	}
	st = e.states.route(e.spec.Branch)
	if st == nil || st.Inner == nil || !st.Inner.WarmAt.Equal(tRefresh) || !st.Inner.ServedAt.IsZero() {
		t.Fatalf("round 3: inner=%+v, want WarmAt=%v ServedAt=0", st.Inner, tRefresh)
	}

	// Follow-up Run 2 at t0+6m (past t0+5m, 3m30s < 5m after tRefresh): primary s1 stays warm -> 4 transient 503s recover on s1.
	clock.AdvanceTo(t0.Add(6 * time.Minute))
	e.spec.Run, e.spec.Admit = "run-2", "k2"
	e.sender.sent = nil
	e.sender.script[keys[0]] = failing(4, 503, overloaded)
	if reply, err := e.run(t, nil, true); err != nil || reply != "ok" {
		t.Fatalf("run 2: reply=%q err=%v", reply, err)
	}
	if got0, got1 := e.sender.count(keys[0]), e.sender.count(keys[1]); got0 != 5 || got1 != 0 {
		t.Fatalf("run 2 after refresh-ahead: s1=%d s2=%d, want 5/0 (warm)", got0, got1)
	}
}

func TestSystemChannelHealthSharedAcrossOwnersWhileUserChannelsStayIsolated(t *testing.T) {
	t.Parallel()
	const bob kernel.OwnerID = "bob"

	t.Run("system source failure is shared across owners and cleared globally on serve", func(t *testing.T) {
		t0 := time.Date(2026, 7, 1, 14, 0, 0, 0, time.UTC)
		clock := logicalclock.New(t0)
		inner := domain.RetryPolicy{MaxRetries: 5, SuspectWindow: 30 * time.Minute}
		outer := domain.RetryPolicy{MaxRetries: 5, SuspectWindow: 30 * time.Minute}
		e, keys := newTwoSourceGroupEnv(t, clock, inner, outer)
		// Make catalog model visible to both owners (deployment model).
		e.routes.model.Scope = domain.SystemScope()

		// Alice hits failing primary s1 -> cold fast-fail (3 attempts) and marks s1 under SystemScope.
		e.sender.script[keys[0]] = failing(10, 503, overloaded)
		if reply, err := e.run(t, nil, true); err != nil || reply != "ok" {
			t.Fatalf("alice run 1: reply=%q err=%v", reply, err)
		}
		if got0, got1 := e.sender.count(keys[0]), e.sender.count(keys[1]); got0 != domain.FastRetries+1 || got1 != 1 {
			t.Fatalf("alice run 1: s1=%d s2=%d, want 3/1", got0, got1)
		}

		// Bob runs on a brand-new branch 10s later -> immediately sees s1 as suspect
		// and probes with SuspectRetries=1 (2 attempts, not 3 or 6) before switching to s2.
		clock.AdvanceTo(t0.Add(10 * time.Second))
		e.sender.sent = nil
		bobSpec := e.spec
		bobSpec.Owner = bob
		bobSpec.Branch = "bob-b1"
		bobSpec.Run = "bob-run-1"
		bobSpec.Root = "bob-run-1"
		bobSpec.Admit = "bob-k1"
		b, err := e.router.Bind(t.Context(), bobSpec)
		if err != nil {
			t.Fatal(err)
		}
		var sw int
		if reply, err := agentRun(t, b, true, &sw); err != nil || reply != "ok" {
			b.Release()
			t.Fatalf("bob run 1: reply=%q err=%v", reply, err)
		}
		b.Release()
		if got0, got1 := e.sender.count(keys[0]), e.sender.count(keys[1]); got0 != domain.SuspectRetries+1 || got1 != 1 {
			t.Fatalf("bob run 1 (shared suspect probe): s1=%d s2=%d, want %d/1", got0, got1, domain.SuspectRetries+1)
		}

		// s1 recovers; Bob runs on a fresh branch -> s1 serves and clears the global mark for Alice too.
		clock.AdvanceTo(t0.Add(20 * time.Second))
		e.sender.script[keys[0]] = nil
		e.sender.sent = nil
		bobSpec.Branch = "bob-b2"
		bobSpec.Run = "bob-run-2"
		bobSpec.Root = "bob-run-2"
		bobSpec.Admit = "bob-k2"
		b2, err := e.router.Bind(t.Context(), bobSpec)
		if err != nil {
			t.Fatal(err)
		}
		if reply, err := agentRun(t, b2, true, &sw); err != nil || reply != "ok" {
			b2.Release()
			t.Fatalf("bob run 2: reply=%q err=%v", reply, err)
		}
		b2.Release()
		if got := e.states.failingFor(owner); len(got) != 0 {
			t.Fatalf("alice still sees failures after bob healed s1: %v", got)
		}
	})

	t.Run("caller credits exhausted and bad-request/content-filtered faults do not poison SystemScope health", func(t *testing.T) {
		for _, tc := range []struct {
			name     string
			beginErr error
			status   int
			body     string
		}{
			{"credits exhausted", usagedomain.ErrCreditsExhausted, 0, ""},
			{"bad request 400", nil, 400, "invalid request payload"},
			{"content filtered", nil, 400, "content_filter blocked"},
		} {
			t.Run(tc.name, func(t *testing.T) {
				t0 := time.Date(2026, 7, 1, 15, 0, 0, 0, time.UTC)
				clock := logicalclock.New(t0)
				inner := domain.RetryPolicy{MaxRetries: 5, SuspectWindow: 30 * time.Minute}
				outer := domain.RetryPolicy{MaxRetries: 5, SuspectWindow: 30 * time.Minute}
				e, keys := newTwoSourceGroupEnv(t, clock, inner, outer, "own")
				if tc.beginErr != nil {
					e.usage.beginErr = tc.beginErr
					e.usage.beginFailures = 1
				} else {
					// Fail every inner source so fromInnerStop also runs on the outer public candidate.
					for _, k := range keys {
						e.sender.script[k] = failing(20, tc.status, tc.body)
					}
				}
				if reply, err := e.run(t, nil, true); err != nil || reply != "ok" {
					t.Fatalf("alice run: reply=%q err=%v", reply, err)
				}
				if !slices.Contains(e.sender.channels(), "own") {
					t.Fatalf("expected fallback to own channel, sends = %v", e.sender.channels())
				}
				if bobFailures := e.states.failingFor(bob); len(bobFailures) != 0 {
					t.Fatalf("bob saw poisoned SystemScope failures %v after alice's %s", bobFailures, tc.name)
				}
				if aliceFailures := e.states.failingFor(owner); len(aliceFailures) != 0 {
					t.Fatalf("alice saw unexpected failures %v after %s on system channel", aliceFailures, tc.name)
				}
			})
		}
	})

	t.Run("warm aggregate channel keeps full outer retries and FailUnavailable class on all-source 400 without blaming SystemScope", func(t *testing.T) {
		t0 := time.Date(2026, 7, 1, 15, 30, 0, 0, time.UTC)
		clock := logicalclock.New(t0)
		inner := domain.RetryPolicy{MaxRetries: 0, SuspectWindow: 30 * time.Minute}
		outer := domain.RetryPolicy{MaxRetries: 3, SuspectWindow: 30 * time.Minute}
		e, keys := newTwoSourceGroupEnv(t, clock, inner, outer)
		e.states.routes[e.spec.Branch] = domain.RouteState{
			Model:   e.spec.Model,
			Run:     "run-warm",
			Channel: domain.ChannelRef{ID: "managed:public", Upstream: "m1"},
			WarmAt:  t0,
		}
		for _, k := range keys {
			e.sender.script[k] = failing(20, 400, "invalid request payload")
		}
		_, err := e.run(t, nil, true)
		var ce *CallError
		if !errors.As(err, &ce) || ce.Class != domain.FailUnavailable {
			t.Fatalf("err = %v, want masked FailUnavailable", err)
		}
		// 4 outer passes (MaxRetries=3 + 1), each trying s1 then s2 -> 4 attempts per source.
		if got0, got1 := e.sender.count(keys[0]), e.sender.count(keys[1]); got0 != 4 || got1 != 4 {
			t.Fatalf("warm outer passes: s1=%d s2=%d, want 4/4 (full outer budget preserved)", got0, got1)
		}
		if bobFailures := e.states.failingFor(bob); len(bobFailures) != 0 {
			t.Fatalf("bob saw poisoned SystemScope failures %v", bobFailures)
		}
	})

	t.Run("FirstFrameTimeout on official channel stays owner-scoped (custom and default) and heals without touching SystemScope", func(t *testing.T) {
		for _, tc := range []struct {
			name    string
			timeout time.Duration
		}{
			{"custom 25s", 25 * time.Second},
			{"default 300s", domain.DefaultRoutingPolicy().FirstFrameTimeout},
		} {
			t.Run(tc.name, func(t *testing.T) {
				synctest.Test(t, func(t *testing.T) {
					inner := domain.RetryPolicy{MaxRetries: 0, SuspectWindow: 30 * time.Minute}
					outer := domain.RetryPolicy{MaxRetries: 0, SuspectWindow: 30 * time.Minute}
					e, keys := newTwoSourceGroupEnv(t, nil, inner, outer, "own")
					e.router.opts.Clock = wallclock.Clock{}
					e.setPolicy(domain.RoutingPolicy{FirstFrameTimeout: tc.timeout})
					e.sender.script[keys[0]] = []reply{{hang: true}}

					if reply, err := e.run(t, nil, true); err != nil || reply != "ok" {
						t.Fatalf("alice timeout run: reply=%q err=%v", reply, err)
					}
					if aliceF := e.states.failingFor(owner); len(aliceF) != 1 || aliceF["managed:public|m1"].IsZero() {
						t.Fatalf("alice failures = %v, want managed:public|m1 recorded for alice", aliceF)
					}
					if bobF := e.states.failingFor(bob); len(bobF) != 0 {
						t.Fatalf("bob saw poisoned SystemScope failure from alice's %v timeout: %v", tc.timeout, bobF)
					}

					// Alice later serves on managed:public -> clears Alice's own mark without writing SystemScope healed watermark.
					e.sender.script[keys[0]] = nil
					e.spec.Branch = "alice-heal-branch"
					e.spec.Run, e.spec.Admit = "run-heal", "k-heal"
					if reply, err := e.run(t, nil, true); err != nil || reply != "ok" {
						t.Fatalf("alice heal run: reply=%q err=%v", reply, err)
					}
					if aliceF := e.states.failingFor(owner); len(aliceF) != 0 {
						t.Fatalf("alice failures after serve = %v, want cleared", aliceF)
					}
					if len(e.states.healed[""]) != 0 {
						t.Fatalf("alice personal timeout heal wrote SystemScope watermark: %v", e.states.healed[""])
					}
				})
			})
		}
	})

	t.Run("healing clears each observed scope at its own timestamp without wiping newer cross-scope failures", func(t *testing.T) {
		t1 := time.Date(2026, 7, 1, 10, 0, 0, 0, time.UTC)
		tMid := t1.Add(3 * time.Minute)
		t2 := t1.Add(5 * time.Minute)
		clock := logicalclock.New(t2)
		inner := domain.RetryPolicy{MaxRetries: 2, SuspectWindow: 30 * time.Minute}
		outer := domain.RetryPolicy{MaxRetries: 2, SuspectWindow: 30 * time.Minute}
		e, _ := newTwoSourceGroupEnv(t, clock, inner, outer, "own")
		e.states.seedFailure(domain.SystemScope(), "managed:public|m1", t1)
		e.states.seedFailure(domain.OwnerScope(owner), "managed:public|m1", t2)
		// While Alice's probe is in flight, Bob records a newer SystemScope failure at tMid (10:03 > t1=10:00, < t2=10:05).
		e.sender.onSend = func() {
			if err := e.states.MarkFailed(t.Context(), domain.SystemScope(), "managed:public|m1", tMid); err != nil {
				t.Errorf("MarkFailed mid-flight: %v", err)
			}
		}
		if reply, err := e.run(t, nil, true); err != nil || reply != "ok" {
			t.Fatalf("alice heal run: reply=%q err=%v", reply, err)
		}
		if bobF := e.states.failingFor(bob); !bobF["managed:public|m1"].Equal(tMid) {
			t.Fatalf("bob SystemScope failures = %v, want newer %v preserved", bobF, tMid)
		}
		if aliceF := e.states.failingFor(owner); !aliceF["managed:public|m1"].Equal(tMid) {
			t.Fatalf("alice failures = %v, want OwnerScope(%v) cleared and SystemScope(%v) remaining", aliceF, t2, tMid)
		}
	})

	t.Run("outer retry pass shares inner failure marks when initial Failures map is nil and heals DB on recovery", func(t *testing.T) {
		t0 := time.Date(2026, 7, 1, 11, 0, 0, 0, time.UTC)
		clock := logicalclock.New(t0)
		inner := domain.RetryPolicy{MaxRetries: 0, SuspectWindow: 30 * time.Minute}
		outer := domain.RetryPolicy{MaxRetries: 1, SuspectWindow: 30 * time.Minute}
		e, keys := newTwoSourceGroupEnv(t, clock, inner, outer)
		// Pass 1 fails both s1 and s2 once (503 -> both marked under SystemScope);
		// Pass 2 starts on s1 and succeeds -> must observe s1's Pass-1 mark and heal it.
		e.sender.script[keys[0]] = failing(1, 503, overloaded)
		e.sender.script[keys[1]] = failing(1, 503, overloaded)
		if reply, err := e.run(t, nil, true); err != nil || reply != "ok" {
			t.Fatalf("reply=%q err=%v", reply, err)
		}
		if bobF := e.states.failingFor(bob); !bobF[keys[0]+"|m1"].IsZero() || bobF[keys[1]+"|m1"].IsZero() {
			t.Fatalf("bob failures after Pass 2 recovery on s1 = %v, want s1 healed and s2 still marked", bobF)
		}
	})

	t.Run("user channel failure stays isolated to its owner", func(t *testing.T) {
		e := newBindEnv(t, "a", "b")
		e.sender.script["a"] = failing(10, 503, overloaded)
		if reply, err := e.run(t, nil, true); err != nil || reply != "ok" {
			t.Fatalf("alice run: reply=%q err=%v", reply, err)
		}
		if aliceF := e.states.failingFor(owner); len(aliceF) != 1 {
			t.Fatalf("alice failures = %v, want 1", aliceF)
		}
		if bobF := e.states.failingFor(bob); len(bobF) != 0 {
			t.Fatalf("bob saw alice's personal channel failure: %v", bobF)
		}
	})
}

func TestGroupInnerRespectsUserRoutingPolicyStickyTTL(t *testing.T) {
	t.Parallel()
	t0 := time.Date(2026, 7, 1, 16, 0, 0, 0, time.UTC)
	clock := logicalclock.New(t0)
	inner := domain.RetryPolicy{MaxRetries: 5, SuspectWindow: 30 * time.Minute}
	outer := domain.RetryPolicy{MaxRetries: 5, SuspectWindow: 30 * time.Minute}
	e, keys := newTwoSourceGroupEnv(t, clock, inner, outer)
	// User explicitly disables stickiness (StickyTTL=0): round 2 in same run stays warm via warmKeys,
	// while a new run immediately starts back at primary s1.
	e.routes.policy = &domain.RoutingPolicy{StickyTTL: 0}

	e.sender.script[keys[0]] = failing(5, 503, overloaded)
	if reply, err := e.run(t, nil, true); err != nil || reply != "ok" {
		t.Fatalf("run 1: reply=%q err=%v", reply, err)
	}
	e.sender.script[keys[0]] = nil
	e.sender.sent = nil
	e.spec.Run, e.spec.Admit = "run-2", "k2"
	clock.AdvanceTo(t0.Add(10 * time.Second))
	if reply, err := e.run(t, nil, true); err != nil || reply != "ok" {
		t.Fatalf("run 2: reply=%q err=%v", reply, err)
	}
	if !slices.Equal(e.sender.channels(), []string{keys[0]}) {
		t.Fatalf("run 2 with StickyTTL=0 sent = %v, want primary [%s]", e.sender.channels(), keys[0])
	}
}

func TestGroupSalvagePersistedInnerCallsSurvivesOuterPassRetry(t *testing.T) {
	t.Parallel()
	t0 := time.Date(2026, 7, 1, 17, 0, 0, 0, time.UTC)
	clock := logicalclock.New(t0)
	inner := domain.RetryPolicy{MaxRetries: 1, SuspectWindow: 30 * time.Minute}
	outer := domain.RetryPolicy{MaxRetries: 1, SuspectWindow: 30 * time.Minute}
	e, keys := newTwoSourceGroupEnv(t, clock, inner, outer)

	// Recover from a salvaged round where outer Calls=0 and inner s1 Calls=1.
	e.states.routes[e.spec.Branch] = domain.RouteState{
		Model:   e.spec.Model,
		Run:     e.spec.Run,
		Admit:   "prev",
		Channel: domain.ChannelRef{ID: "managed:public", Upstream: "m1"},
		Calls:   0,
		Inner: &domain.InnerRoute{
			Model: "m1",
			LayerState: domain.LayerState{
				Channel: domain.ChannelRef{ID: domain.ChannelID(keys[0]), Upstream: "m1"},
				Calls:   1,
			},
		},
	}
	e.spec.AllowSalvage = true

	// Pass 1: s1 exhausts on 1st failure (Calls 1->2 > 1 -> Switch to s2),
	// s2 fails twice (Stop -> c.inner=nil, outer Calls 0->1 -> outer Retry);
	// Pass 2 reclaims s1 and serves.
	e.sender.script[keys[0]] = failing(1, 503, overloaded)
	e.sender.script[keys[1]] = failing(2, 503, overloaded)

	var savedStates []domain.RouteState
	e.states.onSave = func(s domain.RouteState) {
		savedStates = append(savedStates, s)
	}
	b, err := e.router.Bind(t.Context(), e.spec)
	if err != nil {
		t.Fatal(err)
	}
	defer b.Release()
	var sw int
	if reply, err := agentRun(t, b, true, &sw); err != nil || reply != "ok" {
		t.Fatalf("reply=%q err=%v", reply, err)
	}
	// The last SaveRoute before CommitRound is Pass 2 reclaiming s1; it must
	// preserve outer Calls=1 rather than overwriting it with 0.
	if len(savedStates) == 0 || savedStates[len(savedStates)-1].Calls != 1 {
		t.Fatalf("saved states = %+v, want final Pass-2 reclaim to preserve outer Calls=1", savedStates)
	}
	// CommitRound consumes TakeRouteClear() which resets Calls to 0 atomically.
	cleared := b.TakeRouteClear()
	if cleared == nil || cleared.Calls != 0 || cleared.Inner == nil || cleared.Inner.Calls != 0 {
		t.Fatalf("TakeRouteClear = %+v, want cleared Calls=0", cleared)
	}
}

func TestGroupDynamicSourceOrderPreservesWarmCacheAndZeroSteadyWrites(t *testing.T) {
	t.Parallel()
	tSteady := time.Date(2026, 12, 29, 2, 0, 0, 0, time.UTC)
	tSwitch := time.Date(2026, 12, 29, 8, 30, 0, 0, time.UTC)
	tSwitch2 := time.Date(2026, 12, 30, 8, 30, 0, 0, time.UTC)
	clock := logicalclock.New(tSteady)
	inner := domain.RetryPolicy{MaxRetries: 3, SuspectWindow: 30 * time.Minute}
	outer := domain.RetryPolicy{MaxRetries: 3, SuspectWindow: 30 * time.Minute}

	e := newBindEnv(t)
	srcList := []SystemListing{{Model: "m1"}}
	ch := SystemChannel{
		ID:    "public",
		Grant: credits(100),
		Retry: &inner,
		Models: []SystemListing{{
			Model:       "m1",
			Price:       Price{Input: 2.0, Cached: 0.2, Output: 10.0},
			SourceOrder: []domain.BindingRef{{Channel: "s1"}, {Channel: "s2"}},
		}},
		Sources: []SystemChannel{
			{ID: "s1", Format: domain.FormatOpenAI, BaseURL: "https://s1.example", Key: kernel.NewSecret("k1"), Models: srcList},
			{ID: "s2", Format: domain.FormatOpenAI, BaseURL: "https://s2.example", Key: kernel.NewSecret("k2"), Models: srcList},
			{ID: "s3", Format: domain.FormatOpenAI, BaseURL: "https://s3.example", Key: kernel.NewSecret("k3"), Disabled: true, Models: srcList},
		},
	}
	sys, err := NewSystemChannels([]SystemChannel{ch}, nil)
	if err != nil {
		t.Fatal(err)
	}
	orderS1First, err := sys.ResolveGroupSourceOrder("managed:public", "m1", []domain.BindingRef{{Channel: "s1"}, {Channel: "s2"}})
	if err != nil {
		t.Fatal(err)
	}
	orderS2First, err := sys.ResolveGroupSourceOrder("managed:public", "m1", []domain.BindingRef{{Channel: "s2"}, {Channel: "s1"}})
	if err != nil {
		t.Fatal(err)
	}
	orderDisabledFirst, err := sys.ResolveGroupSourceOrder("managed:public", "m1", []domain.BindingRef{{Channel: "s3"}, {Channel: "s2"}, {Channel: "s1"}})
	if err != nil {
		t.Fatal(err)
	}
	tNoopChange := time.Date(2026, 12, 29, 8, 28, 0, 0, time.UTC)

	if err := sys.SetListingPolicies(map[ChannelModelBinding]ListingPolicy{
		{Channel: "managed:public", Model: "m1", Upstream: "m1"}: {
			PriceAt: func(now time.Time) Price {
				if now.Before(tSwitch) || (now.After(time.Date(2026, 12, 30, 0, 0, 0, 0, time.UTC)) && now.Before(tSwitch2)) {
					return Price{Input: 1.0, Cached: 0.1, Output: 5.0}
				}
				return Price{Input: 2.0, Cached: 0.2, Output: 10.0}
			},
			SourceOrderAt: func(now time.Time) ([]domain.BindingRef, time.Time) {
				switch {
				case now.Before(tNoopChange):
					// Next configured change at 08:28 promotes disabled s3 ahead of s2;
					// ResolveGroups must skip the no-op transition and find the real #1 change at 08:30.
					return orderS2First, tNoopChange
				case now.Before(tSwitch):
					return orderDisabledFirst, tSwitch
				case now.Before(time.Date(2026, 12, 30, 0, 0, 0, 0, time.UTC)):
					return orderS1First, time.Date(2026, 12, 30, 0, 0, 0, 0, time.UTC)
				case now.Before(tSwitch2):
					return orderS2First, tSwitch2
				default:
					return orderS1First, time.Time{}
				}
			},
		},
	}); err != nil {
		t.Fatal(err)
	}

	ledger := newFakeLedger()
	e.router = NewRouter(e.routes, e.states, e.sender, e.chats, e.creds, e.images, ledger.log(), true,
		WithSystem(sys), WithRetryPolicy(outer), WithClock(clock), noBackoff)
	e.routes.order = []domain.ChannelID{"managed:public"}
	keys := firstGroupSourceKeys(sys) // keys[0] = s1, keys[1] = s2

	// 1. Steady state (02:00 / 02:01, far before 08:30):
	// routes to s2, round 2 does 0 extra SaveRoute writes, Inner.ServedAt stays zero, billed at dynamic 1.0 rate.
	bSteady, err := e.router.Bind(t.Context(), e.spec)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := turn(t, bSteady); err != nil {
		bSteady.Release()
		t.Fatalf("steady round 1: %v", err)
	}
	savesAfterRound1 := e.states.saves
	st := e.states.route(e.spec.Branch)
	if st == nil || st.Inner == nil || string(st.Inner.Channel.ID) != keys[1] || !st.Inner.ServedAt.IsZero() || !st.Inner.WarmAt.Equal(tSteady) {
		bSteady.Release()
		t.Fatalf("steady round 1 state = %+v (inner=%+v), want s2 with zero ServedAt", st, st.Inner)
	}
	clock.AdvanceTo(tSteady.Add(time.Minute))
	if _, err := turn(t, bSteady); err != nil {
		bSteady.Release()
		t.Fatalf("steady round 2: %v", err)
	}
	bSteady.Release()
	if e.states.saves != savesAfterRound1 {
		t.Fatalf("steady round 2 saves = %d, want %d (0 extra writes)", e.states.saves, savesAfterRound1)
	}
	if !slices.Equal(e.sender.channels(), []string{keys[1], keys[1]}) {
		t.Fatalf("steady sent = %v, want [%s %s]", e.sender.channels(), keys[1], keys[1])
	}
	if begins := ledger.begins(); len(begins) != 2 || begins[0].Attribution.Price.Input != usagedomain.ToMicro(1.0) {
		t.Fatalf("steady billing prices = %+v, want 1.0", begins)
	}

	// 2. Pre-transition (08:27, 3m <= 5m StickyTTL before real #1 switch at 08:30;
	// skips the 08:28 disabled-source transition): branch A records Inner.ServedAt = 08:27.
	tPre := time.Date(2026, 12, 29, 8, 27, 0, 0, time.UTC)
	clock.AdvanceTo(tPre)
	e.sender.sent = nil
	e.spec.Branch = "branch-a"
	e.spec.Run, e.spec.Admit = "run-a1", "ka1"
	if reply, err := e.run(t, nil, true); err != nil || reply != "ok" {
		t.Fatalf("branch A pre-transition: reply=%q err=%v", reply, err)
	}
	st = e.states.route("branch-a")
	if st == nil || st.Inner == nil || string(st.Inner.Channel.ID) != keys[1] || !st.Inner.ServedAt.Equal(tPre) {
		t.Fatalf("branch A pre-transition state = %+v (inner=%+v), want s2 with ServedAt=%v", st, st.Inner, tPre)
	}

	// 3. Post-transition (08:31): active branch A stays sticky on s2, slides ServedAt = 08:31,
	// and is billed at current wall-clock rate (2.0).
	tPost := time.Date(2026, 12, 29, 8, 31, 0, 0, time.UTC)
	clock.AdvanceTo(tPost)
	e.sender.sent = nil
	e.spec.Run, e.spec.Admit = "run-a2", "ka2"
	if reply, err := e.run(t, nil, true); err != nil || reply != "ok" {
		t.Fatalf("branch A post-transition: reply=%q err=%v", reply, err)
	}
	if !slices.Equal(e.sender.channels(), []string{keys[1]}) {
		t.Fatalf("branch A post-transition sent = %v, want sticky [%s]", e.sender.channels(), keys[1])
	}
	st = e.states.route("branch-a")
	if st == nil || st.Inner == nil || string(st.Inner.Channel.ID) != keys[1] || !st.Inner.ServedAt.Equal(tPost) {
		t.Fatalf("branch A post-transition state = %+v (inner=%+v), want s2 with ServedAt=%v", st, st.Inner, tPost)
	}
	if got := ledger.begins()[len(ledger.begins())-1].Attribution.Price.Input; got != usagedomain.ToMicro(2.0) {
		t.Fatalf("branch A post-transition price.Input = %d, want 2.0", got)
	}

	// 4. Fresh branch B at 08:31 routes immediately to new primary s1 with zero ServedAt.
	e.sender.sent = nil
	e.spec.Branch = "branch-b"
	e.spec.Run, e.spec.Admit = "run-b1", "kb1"
	if reply, err := e.run(t, nil, true); err != nil || reply != "ok" {
		t.Fatalf("branch B post-transition: reply=%q err=%v", reply, err)
	}
	if !slices.Equal(e.sender.channels(), []string{keys[0]}) {
		t.Fatalf("branch B sent = %v, want new primary [%s]", e.sender.channels(), keys[0])
	}
	st = e.states.route("branch-b")
	if st == nil || st.Inner == nil || string(st.Inner.Channel.ID) != keys[0] || !st.Inner.ServedAt.IsZero() {
		t.Fatalf("branch B state = %+v (inner=%+v), want s1 with zero ServedAt", st, st.Inner)
	}

	// 5. Branch A idles >= 5m (08:37): silently moves to s1 and clears ServedAt.
	tIdle := time.Date(2026, 12, 29, 8, 37, 0, 0, time.UTC)
	clock.AdvanceTo(tIdle)
	e.sender.sent = nil
	e.spec.Branch = "branch-a"
	e.spec.Run, e.spec.Admit = "run-a3", "ka3"
	var notices noticeLog
	if reply, err := e.run(t, &notices, true); err != nil || reply != "ok" {
		t.Fatalf("branch A after idle: reply=%q err=%v", reply, err)
	}
	if !slices.Equal(e.sender.channels(), []string{keys[0]}) {
		t.Fatalf("branch A after idle sent = %v, want [%s]", e.sender.channels(), keys[0])
	}
	if r, fb := notices.snapshot(); len(r) != 0 || len(fb) != 0 {
		t.Fatalf("branch A idle transition leaked notices: retries=%+v fallbacks=%+v", r, fb)
	}
	st = e.states.route("branch-a")
	if st == nil || st.Inner == nil || string(st.Inner.Channel.ID) != keys[0] || !st.Inner.ServedAt.IsZero() {
		t.Fatalf("branch A after idle state = %+v (inner=%+v), want s1 with cleared ServedAt", st, st.Inner)
	}

	// 6. Mid-run reload across 08:30 (next day): round 1 at 08:29, round 2 at 08:31, follow-up run at 08:32.
	tMid1 := time.Date(2026, 12, 30, 8, 29, 0, 0, time.UTC)
	clock.AdvanceTo(tMid1)
	e.sender.sent = nil
	e.spec.Branch = "branch-c"
	e.spec.Run, e.spec.Admit = "run-c1", "kc1"
	bMid, err := e.router.Bind(t.Context(), e.spec)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := turn(t, bMid); err != nil {
		bMid.Release()
		t.Fatalf("mid-run round 1: %v", err)
	}
	tMid2 := time.Date(2026, 12, 30, 8, 31, 0, 0, time.UTC)
	clock.AdvanceTo(tMid2)
	if _, err := turn(t, bMid); err != nil {
		bMid.Release()
		t.Fatalf("mid-run round 2: %v", err)
	}
	bMid.Release()
	if !slices.Equal(e.sender.channels(), []string{keys[1], keys[1]}) {
		t.Fatalf("mid-run sent = %v, want [%s %s]", e.sender.channels(), keys[1], keys[1])
	}
	st = e.states.route("branch-c")
	if st == nil || st.Inner == nil || string(st.Inner.Channel.ID) != keys[1] || !st.Inner.ServedAt.Equal(tMid2) {
		t.Fatalf("mid-run state = %+v (inner=%+v), want s2 with ServedAt=%v", st, st.Inner, tMid2)
	}
	tFollow := time.Date(2026, 12, 30, 8, 32, 0, 0, time.UTC)
	clock.AdvanceTo(tFollow)
	e.sender.sent = nil
	e.spec.Run, e.spec.Admit = "run-c2", "kc2"
	if reply, err := e.run(t, nil, true); err != nil || reply != "ok" {
		t.Fatalf("branch C follow-up: reply=%q err=%v", reply, err)
	}
	if !slices.Equal(e.sender.channels(), []string{keys[1]}) {
		t.Fatalf("branch C follow-up sent = %v, want sticky [%s]", e.sender.channels(), keys[1])
	}
}
