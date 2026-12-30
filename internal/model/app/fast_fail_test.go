package app

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/egress"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/llm"
	"github.com/mochyai/mochy/internal/model/domain"
	"github.com/mochyai/mochy/internal/testkit/logicalclock"
)

func TestColdPrimaryFastFailsSilentlyThenWarmGetsFullVisibleRetries(t *testing.T) {
	t.Parallel()
	t.Run("cold primary 503 does 3 silent attempts then falls back", func(t *testing.T) {
		e := newBindEnv(t, "a", "b")
		e.sender.script["a"] = failing(11, 503, overloaded)
		var log noticeLog
		reply, err := e.run(t, &log, true)
		retries, fallbacks := log.snapshot()
		if err != nil || reply != "ok" {
			t.Fatalf("reply=%q err=%v", reply, err)
		}
		if e.sender.count("a") != domain.FastRetries+1 || e.sender.count("b") != 1 {
			t.Fatalf("calls a=%d b=%d, want 3/1", e.sender.count("a"), e.sender.count("b"))
		}
		if len(retries) != 0 {
			t.Fatalf("cold primary emitted retry notices: %+v", retries)
		}
		if len(fallbacks) != 1 || fallbacks[0].From != ref("a") || fallbacks[0].To != ref("b") ||
			fallbacks[0].Reason != domain.ReasonRetriesExhausted || fallbacks[0].Err == nil {
			t.Fatalf("fallbacks = %+v", fallbacks)
		}
	})

	t.Run("round 2 in same run stays warm even with StickyTTL=0 and gets 10 visible retries", func(t *testing.T) {
		e := newBindEnv(t, "a", "b")
		e.routes.policy = &domain.RoutingPolicy{StickyTTL: 0}
		e.sender.script["a"] = append([]reply{{status: 200, body: []string{"ok"}}}, failing(11, 503, overloaded)...)
		var log noticeLog
		e.spec.Notices = &log
		b, err := e.router.Bind(context.Background(), e.spec)
		if err != nil {
			t.Fatal(err)
		}
		defer b.Release()
		if reply, err := turn(t, b); err != nil || reply != "ok" {
			t.Fatalf("round 1: reply=%q err=%v", reply, err)
		}
		if reply, err := turn(t, b); err != nil || reply != "ok" {
			t.Fatalf("round 2: reply=%q err=%v", reply, err)
		}
		retries, fallbacks := log.snapshot()
		if e.sender.count("a") != 1+domain.MaxRetries+1 || e.sender.count("b") != 1 {
			t.Fatalf("calls a=%d b=%d, want 12/1", e.sender.count("a"), e.sender.count("b"))
		}
		if len(retries) != domain.MaxRetries || len(fallbacks) != 1 {
			t.Fatalf("retries=%d fallbacks=%d, want 10/1", len(retries), len(fallbacks))
		}
	})

	t.Run("next run within StickyTTL on primary gets 10 visible retries; past TTL is cold", func(t *testing.T) {
		t0 := time.Date(2026, 7, 1, 12, 0, 0, 0, time.UTC)
		clock := logicalclock.New(t0)
		e := newBindEnv(t, "a", "b")
		e.router.opts.Clock = clock

		// Run 1 serves on primary a at t0 -> persists WarmAt=t0, ServedAt=0.
		if _, err := e.run(t, nil, true); err != nil {
			t.Fatal(err)
		}
		if s := e.states.route("b1"); s == nil || !s.ServedAt.IsZero() || !s.WarmAt.Equal(t0) {
			t.Fatalf("after run 1: route=%+v, want ServedAt=0 WarmAt=%v", s, t0)
		}

		// Run 2 within StickyTTL (4m < 5m): primary a is warm -> 10 visible retries then fallback.
		clock.AdvanceTo(t0.Add(4 * time.Minute))
		e.spec.Run, e.spec.Admit = "run-2", "k2"
		e.sender.sent = nil
		e.sender.script["a"] = failing(11, 503, overloaded)
		var log2 noticeLog
		if reply, err := e.run(t, &log2, true); err != nil || reply != "ok" {
			t.Fatalf("run 2: reply=%q err=%v", reply, err)
		}
		retries2, fallbacks2 := log2.snapshot()
		if e.sender.count("a") != domain.MaxRetries+1 || e.sender.count("b") != 1 || len(retries2) != domain.MaxRetries || len(fallbacks2) != 1 {
			t.Fatalf("run 2: a=%d b=%d retries=%d fallbacks=%d", e.sender.count("a"), e.sender.count("b"), len(retries2), len(fallbacks2))
		}

		// Re-seed WarmAt=t0 with healthy a and advance past StickyTTL (5m) -> cold (3 silent attempts).
		e.states.clearFailure(domain.OwnerScope(owner), hk("a"))
		e.states.routes["b1"] = domain.RouteState{Model: "m1", Run: "run-1", Channel: ref("a"), WarmAt: t0}
		clock.AdvanceTo(t0.Add(5 * time.Minute))
		e.spec.Run, e.spec.Admit = "run-3", "k3"
		e.sender.sent = nil
		e.sender.script["a"] = failing(11, 503, overloaded)
		var log3 noticeLog
		if reply, err := e.run(t, &log3, true); err != nil || reply != "ok" {
			t.Fatalf("run 3: reply=%q err=%v", reply, err)
		}
		retries3, fallbacks3 := log3.snapshot()
		if e.sender.count("a") != domain.FastRetries+1 || e.sender.count("b") != 1 || len(retries3) != 0 || len(fallbacks3) != 1 {
			t.Fatalf("run 3: a=%d b=%d retries=%d fallbacks=%d", e.sender.count("a"), e.sender.count("b"), len(retries3), len(fallbacks3))
		}
	})

	t.Run("WarmAt does not cause unwanted stickiness on primary reorder or Preview", func(t *testing.T) {
		t0 := time.Date(2026, 7, 1, 12, 0, 0, 0, time.UTC)
		clock := logicalclock.New(t0)
		e := newBindEnv(t, "a", "b")
		e.router.opts.Clock = clock

		if _, err := e.run(t, nil, true); err != nil {
			t.Fatal(err)
		}
		e.routes.order = []domain.ChannelID{"b", "a"}
		clock.AdvanceTo(t0.Add(time.Minute))

		prev, err := e.router.Preview(context.Background(), owner, "m1", "b1", "")
		if err != nil {
			t.Fatal(err)
		}
		if len(prev.Hops) < 2 || prev.Hops[0].Channel != "b" || prev.Hops[0].Sticky {
			t.Fatalf("preview = %+v, want new primary b non-sticky", prev.Hops)
		}

		e.spec.Run, e.spec.Admit = "run-2", "k2"
		if _, err := e.run(t, nil, true); err != nil {
			t.Fatal(err)
		}
		if got := e.sender.channels(); !slices.Equal(got, []string{"a", "b"}) {
			t.Fatalf("sent = %v, want [a b]", got)
		}
	})
}

func TestRefusalClassCapAndMixedSequence(t *testing.T) {
	t.Parallel()
	t.Run("single channel 401 caps at 3 silent attempts then terminal error", func(t *testing.T) {
		e := newBindEnv(t, "a")
		e.sender.script["a"] = failing(11, 401, "invalid_api_key")
		var log noticeLog
		_, err := e.run(t, &log, true)
		var ce *CallError
		if !errors.As(err, &ce) || ce.Class != domain.FailAuth || ce.Stop == nil || ce.Stop.Kind != domain.StopAllChannels {
			t.Fatalf("err = %v, want terminal FailAuth StopAllChannels", err)
		}
		retries, fallbacks := log.snapshot()
		if e.sender.count("a") != domain.FastRetries+1 || len(retries) != 0 || len(fallbacks) != 0 {
			t.Fatalf("a=%d retries=%d fallbacks=%d, want 3/0/0", e.sender.count("a"), len(retries), len(fallbacks))
		}
	})

	t.Run("mixed 401 then 503 on warm channel stays visible with full budget", func(t *testing.T) {
		e := newBindEnv(t, "a", "b")
		e.warm("a")
		e.sender.script["a"] = []reply{
			{status: 401, body: []string{"invalid_api_key"}},
			{status: 503, body: []string{overloaded}},
		}
		var log noticeLog
		reply, err := e.run(t, &log, true)
		retries, fallbacks := log.snapshot()
		if err != nil || reply != "ok" || e.sender.count("a") != 3 || e.sender.count("b") != 0 || len(fallbacks) != 0 {
			t.Fatalf("reply=%q err=%v calls=%d/%d fallbacks=%d", reply, err, e.sender.count("a"), e.sender.count("b"), len(fallbacks))
		}
		if len(retries) != 1 || retries[0].Attempt != 2 || retries[0].MaxRetries != domain.MaxRetries {
			t.Fatalf("retries = %+v, want single visible retry 2/10", retries)
		}
	})

	t.Run("mixed 503, 503, then 401 on warm channel switches immediately on call 3", func(t *testing.T) {
		e := newBindEnv(t, "a", "b")
		e.warm("a")
		e.sender.script["a"] = []reply{
			{status: 503, body: []string{overloaded}},
			{status: 503, body: []string{overloaded}},
			{status: 401, body: []string{"invalid_api_key"}},
		}
		var log noticeLog
		reply, err := e.run(t, &log, true)
		retries, fallbacks := log.snapshot()
		if err != nil || reply != "ok" || e.sender.count("a") != 3 || e.sender.count("b") != 1 {
			t.Fatalf("reply=%q err=%v calls=%d/%d", reply, err, e.sender.count("a"), e.sender.count("b"))
		}
		if len(retries) != 2 || len(fallbacks) != 1 || fallbacks[0].Reason != domain.ReasonRetriesExhausted {
			t.Fatalf("retries=%d fallbacks=%+v, want 2 retries then fallback", len(retries), fallbacks)
		}
	})

	t.Run("aggregate source 401 caps at 3 per source while 503 keeps full inner budget", func(t *testing.T) {
		e := newBindEnv(t)
		list := []SystemListing{{Model: "m1"}}
		innerPolicy := domain.RetryPolicy{MaxRetries: 5}
		ch := SystemChannel{ID: "public", Models: list, Retry: &innerPolicy}
		for _, id := range []string{"s1", "s2"} {
			ch.Sources = append(ch.Sources, SystemChannel{
				ID: id, Format: domain.FormatOpenAI,
				BaseURL: "https://" + id + ".example", Key: kernel.NewSecret(id), Models: list,
			})
		}
		sys, err := NewSystemChannels([]SystemChannel{ch}, nil)
		if err != nil {
			t.Fatal(err)
		}
		keys := firstGroupSourceKeys(sys)
		e.router = NewRouter(e.routes, e.states, e.sender, e.chats, e.creds, e.images, e.usage.log(), true,
			WithSystem(sys), WithRetryPolicy(domain.RetryPolicy{MaxRetries: 0}), noBackoff)
		e.routes.order = []domain.ChannelID{"managed:public"}

		// s1 returns 401 -> capped at 3 attempts; s2 returns 503 five times then ok -> s1 is already spent, so s2 has no healthy alternative and keeps its full 5 retries.
		e.sender.script[keys[0]] = failing(10, 401, "invalid_api_key")
		e.sender.script[keys[1]] = failing(5, 503, overloaded)
		var log noticeLog
		reply, err := e.run(t, &log, true)
		if err != nil || reply != "ok" {
			t.Fatalf("reply=%q err=%v", reply, err)
		}
		if got0, got1 := e.sender.count(keys[0]), e.sender.count(keys[1]); got0 != domain.FastRetries+1 || got1 != 6 {
			t.Fatalf("source calls s1=%d s2=%d, want 3 and 6", got0, got1)
		}
		if retries, fallbacks := log.snapshot(); len(retries) != 0 || len(fallbacks) != 0 {
			t.Fatalf("inner retries leaked: retries=%+v fallbacks=%+v", retries, fallbacks)
		}
	})
}

func TestPrimaryWarmRefreshAheadOnlyPastHalfTTL(t *testing.T) {
	t.Parallel()
	t0 := time.Date(2026, 7, 1, 10, 0, 0, 0, time.UTC)
	clock := logicalclock.New(t0)
	e := newBindEnv(t, "a", "b")
	e.router.opts.Clock = clock
	// Default StickyTTL is 5m -> TTL/2 is 2m30s.

	b, err := e.router.Bind(context.Background(), e.spec)
	if err != nil {
		t.Fatal(err)
	}
	// Round 1 at t0: initial claim writes WarmAt=t0, ServedAt=0.
	if _, err := turn(t, b); err != nil {
		t.Fatal(err)
	}
	if e.states.saves != 1 || !e.states.route("b1").WarmAt.Equal(t0) || !e.states.route("b1").ServedAt.IsZero() {
		t.Fatalf("round 1: saves=%d route=%+v", e.states.saves, e.states.route("b1"))
	}

	// Round 2 at t0+2m29s (< TTL/2): zero extra writes.
	clock.AdvanceTo(t0.Add(2*time.Minute + 29*time.Second))
	if _, err := turn(t, b); err != nil {
		t.Fatal(err)
	}
	if e.states.saves != 1 || !e.states.route("b1").WarmAt.Equal(t0) {
		t.Fatalf("round 2 (< TTL/2): saves=%d route=%+v, want 1 save", e.states.saves, e.states.route("b1"))
	}

	// Round 3 at t0+2m30s (== TTL/2): refresh-ahead fires and updates WarmAt.
	tRefresh := t0.Add(2*time.Minute + 30*time.Second)
	clock.AdvanceTo(tRefresh)
	if _, err := turn(t, b); err != nil {
		t.Fatal(err)
	}
	if e.states.saves != 2 || !e.states.route("b1").WarmAt.Equal(tRefresh) || !e.states.route("b1").ServedAt.IsZero() {
		t.Fatalf("round 3 (== TTL/2): saves=%d route=%+v, want 2 saves and WarmAt=%v", e.states.saves, e.states.route("b1"), tRefresh)
	}

	// Round 4 at t0+4m (1m30s after refresh < TTL/2): zero extra writes.
	clock.AdvanceTo(t0.Add(4 * time.Minute))
	if _, err := turn(t, b); err != nil {
		t.Fatal(err)
	}
	b.Release()
	if e.states.saves != 2 {
		t.Fatalf("round 4: saves=%d, want 2", e.states.saves)
	}

	// Follow-up Run 2 at t0+6m (past t0+5m, but 3m30s < 5m after tRefresh): primary a is still warm!
	clock.AdvanceTo(t0.Add(6 * time.Minute))
	e.spec.Run, e.spec.Admit = "run-2", "k2"
	e.sender.sent = nil
	e.sender.script["a"] = failing(11, 503, overloaded)
	var log noticeLog
	if reply, err := e.run(t, &log, true); err != nil || reply != "ok" {
		t.Fatalf("run 2: reply=%q err=%v", reply, err)
	}
	retries, _ := log.snapshot()
	if e.sender.count("a") != domain.MaxRetries+1 || len(retries) != domain.MaxRetries {
		t.Fatalf("run 2 after refresh-ahead: a=%d retries=%d, want 11/10 (warm)", e.sender.count("a"), len(retries))
	}
}

func TestSalvageTakeoverPreservesWarmth(t *testing.T) {
	t.Parallel()
	t0 := time.Date(2026, 7, 1, 10, 0, 0, 0, time.UTC)
	clock := logicalclock.New(t0)
	e := newBindEnv(t, "a", "b")
	callNum := 0
	sc := &scriptedChats{
		onStream: func(_ context.Context, _ ModelConfig) (*llm.StreamReader[*llm.Message], error) {
			callNum++
			r, w := llm.Pipe[*llm.Message](2)
			switch callNum {
			case 1:
				// Round 1 serves cleanly on primary a -> warms a.
				w.Send(&llm.Message{Role: llm.Assistant, Content: "ok"}, nil)
			case 2:
				// Round 2 cuts mid-stream with salvageable tool calls -> salvage Retry, Calls=1, WarmAt=t0.
				w.Send(&llm.Message{Role: llm.Assistant, Content: "p", Extra: map[string]any{StreamSplitKey: sampleSplit()}}, nil)
				w.Send(nil, errors.New("connection reset by peer"))
			default:
				// Takeover keeps failing on a; once it switches to b, succeed.
				w.Send(nil, errors.New("connection reset by peer"))
			}
			w.Close()
			return r, nil
		},
	}
	e.router = NewRouter(e.routes, e.states, e.sender, sc, e.creds, e.images, e.usage.log(), true,
		WithClock(clock), noBackoff)
	e.spec.AllowSalvage = true
	e.spec.Notices = new(noticeLog)

	b1, err := e.router.Bind(t.Context(), e.spec)
	if err != nil {
		t.Fatal(err)
	}
	// Round 1: serve cleanly.
	sr1, err := b1.Model.Stream(t.Context(), []*llm.Message{llm.UserMessage("hi")})
	if err != nil {
		t.Fatal(err)
	}
	for {
		if _, rerr := sr1.Recv(); rerr != nil {
			break
		}
	}
	sr1.Close()

	// Round 2: salvageable cut at t0+30s.
	clock.AdvanceTo(t0.Add(30 * time.Second))
	sr2, err := b1.Model.Stream(t.Context(), []*llm.Message{llm.UserMessage("hi")})
	if err != nil {
		t.Fatal(err)
	}
	for {
		if _, rerr := sr2.Recv(); rerr != nil {
			break
		}
	}
	sr2.Close()
	b1.Release()

	sal := b1.TakeSalvage()
	if sal == nil || sal.NextRoute == nil || sal.NextRoute.Calls != 1 || !sal.NextRoute.WarmAt.Equal(t0) {
		t.Fatalf("salvage NextRoute = %+v, want Calls=1 WarmAt=%v", sal, t0)
	}
	if err := e.router.SaveRouteIn(t.Context(), nil, owner, e.spec.Branch, *sal.NextRoute); err != nil {
		t.Fatal(err)
	}

	// Takeover of the same run within StickyTTL: stays warm (Budget=10) with restored Calls=1.
	clock.AdvanceTo(t0.Add(time.Minute))
	var log noticeLog
	e.spec.Notices = &log
	sc.onStream = func(_ context.Context, cfg ModelConfig) (*llm.StreamReader[*llm.Message], error) {
		r, w := llm.Pipe[*llm.Message](2)
		if cfg.Upstream == "up-a" {
			w.Send(nil, errors.New("connection reset by peer"))
		} else {
			w.Send(&llm.Message{Role: llm.Assistant, Content: "from-b"}, nil)
		}
		w.Close()
		return r, nil
	}
	e.sender.sent = nil
	b2, err := e.router.Bind(t.Context(), e.spec)
	if err != nil {
		t.Fatal(err)
	}
	defer b2.Release()
	reply, err := turn(t, b2)
	retries, fallbacks := log.snapshot()
	if err != nil || reply != "from-b" {
		t.Fatalf("takeover: reply=%q err=%v", reply, err)
	}
	// Restored Calls=1 out of warm Budget=10 -> 10 attempts in takeover (Calls=2..11), 9 visible retries, then fallback to b.
	if e.sender.count("a") != domain.MaxRetries || e.sender.count("b") != 1 || len(retries) != domain.MaxRetries-1 || len(fallbacks) != 1 {
		t.Fatalf("takeover: a=%d b=%d retries=%d fallbacks=%d, want 10/1/9/1",
			e.sender.count("a"), e.sender.count("b"), len(retries), len(fallbacks))
	}

	// Cold salvage takeover: persisted Calls=2 with zero WarmAt switches on the very next failure.
	e2 := newBindEnv(t, "a", "b")
	e2.spec.AllowSalvage = true
	e2.states.routes[e2.spec.Branch] = domain.RouteState{
		Model:   e2.spec.Model,
		Run:     e2.spec.Run,
		Channel: ref("a"),
		Calls:   domain.FastRetries,
	}
	e2.sender.script["a"] = failing(5, 503, overloaded)
	var logCold noticeLog
	replyCold, err := e2.run(t, &logCold, true)
	retriesCold, fallbacksCold := logCold.snapshot()
	if err != nil || replyCold != "ok" || e2.sender.count("a") != 1 || e2.sender.count("b") != 1 || len(retriesCold) != 0 || len(fallbacksCold) != 1 {
		t.Fatalf("cold salvage takeover: reply=%q err=%v a=%d b=%d retries=%d fallbacks=%d",
			replyCold, err, e2.sender.count("a"), e2.sender.count("b"), len(retriesCold), len(fallbacksCold))
	}
}

func TestNonSwitchableFailuresBypassFastFailAndSilence(t *testing.T) {
	t.Parallel()
	t.Run("cold and probing channels hitting Infra get 10 visible retries with MaxRetries=10", func(t *testing.T) {
		for _, suspect := range []bool{false, true} {
			e := newBindEnv(t, "a", "b")
			if suspect {
				e.states.seedFailure(domain.OwnerScope(owner), hk("a"), time.Now())
			}
			down := errors.New("db unavailable")
			e.usage.beginErr = down
			var log noticeLog
			_, err := e.run(t, &log, true)
			if !errors.Is(err, down) {
				t.Fatalf("suspect=%v: err=%v, want %v", suspect, err, down)
			}
			retries, fallbacks := log.snapshot()
			if len(retries) != domain.MaxRetries || len(fallbacks) != 0 || len(e.sender.sent) != 0 {
				t.Fatalf("suspect=%v: retries=%d fallbacks=%d sent=%d, want 10/0/0", suspect, len(retries), len(fallbacks), len(e.sender.sent))
			}
			for i, r := range retries {
				if r.Attempt != i+1 || r.MaxRetries != domain.MaxRetries {
					t.Fatalf("suspect=%v retry %d = %+v, want attempt %d max %d", suspect, i, r, i+1, domain.MaxRetries)
				}
			}
		}
	})

	t.Run("cold channel whose only remaining sibling shares the failed computer gets 10 visible retries", func(t *testing.T) {
		e := newBindEnv(t, "a", "b")
		e.onMachine("m1", "a", "b")
		var log noticeLog
		e.spec.Notices = &log
		b, err := e.router.Bind(t.Context(), e.spec)
		if err != nil {
			t.Fatal(err)
		}
		defer b.Release()
		e.sender.notOK = map[egress.Location]bool{egress.LocationMachine: true}
		switches := 0
		_, err = agentRun(t, b, true, &switches)
		var ce *CallError
		if !errors.As(err, &ce) || ce.Stop == nil || ce.Stop.Kind != domain.StopAllChannels {
			t.Fatalf("err = %v, want StopAllChannels", err)
		}
		retries, fallbacks := log.snapshot()
		if len(retries) != domain.MaxRetries || len(fallbacks) != 0 {
			t.Fatalf("retries=%d fallbacks=%d, want 10/0", len(retries), len(fallbacks))
		}
		for i, r := range retries {
			if r.Attempt != i+1 || r.MaxRetries != domain.MaxRetries {
				t.Fatalf("retry %d = %+v, want attempt %d max %d", i, r, i+1, domain.MaxRetries)
			}
		}
	})
}
