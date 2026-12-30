package app

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/egress"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/model/domain"
	"github.com/mochyai/mochy/internal/runevent"
	"github.com/mochyai/mochy/internal/testkit/logicalclock"
)

// The channel chain across calls and runs: always from the top, no going
// back within a failure chain, the suspect window, the user's choice and
// continuing, ported from the old internal/biz/model_retry_internal_test.go,
// chat_provider_fallback_test.go and internal/service/start_run_test.go.

func hk(id string) string { return id + "|up-" + id }

// turn runs one more turn on b.
func turn(t *testing.T, b Bound) (string, error) {
	t.Helper()
	n := 0
	return agentRun(t, b, true, &n)
}

// Old TestSeriesRetriesTheTopAfterAServedCall: after a served call the chain
// looks for a channel from the top again, and a channel spent within the
// window gets one retry, not ten.
func TestChainRetriesTheTopAfterAServedCall(t *testing.T) {
	t.Parallel()
	e := newBindEnv(t, "a", "b", "c")
	e.sender.script["a"] = failing(13, 503, overloaded)
	e.sender.script["b"] = append([]reply{{status: 200, body: []string{"ok"}}}, failing(11, 503, overloaded)...)
	b, err := e.router.Bind(context.Background(), e.spec)
	if err != nil {
		t.Fatal(err)
	}
	defer b.Release()
	// Cold primary A fails fast (3 calls) before falling back to B.
	if reply, err := turn(t, b); err != nil || reply != "ok" || e.sender.count("a") != domain.FastRetries+1 || e.sender.count("b") != 1 {
		t.Fatalf("first turn: %q %v, calls %d/%d", reply, err, e.sender.count("a"), e.sender.count("b"))
	}
	// B is now warm in-run so it gets full retries (11) before failing over:
	// A, suspect, is probed briefly (2), then C, which A's chain never reached.
	if reply, err := turn(t, b); err != nil || reply != "ok" {
		t.Fatalf("second turn: %q %v", reply, err)
	}
	if a, bb, c := e.sender.count("a"), e.sender.count("b"), e.sender.count("c"); a != 5 || bb != 12 || c != 1 {
		t.Fatalf("calls %d/%d/%d", a, bb, c)
	}
	if got := e.states.markLog(); !slices.Equal(got, []string{"failed " + hk("a"), "failed " + hk("b"), "failed " + hk("a")}) {
		t.Fatalf("health %v", got)
	}
	if s := e.states.route("b1"); s.Channel.ID != "c" || len(s.Failed) != 0 {
		t.Fatalf("a served call keeps %+v", s)
	}
}

// Old TestSeriesDoesNotGoBackWithinAFailureChain and
// TestAllSuspectChainGetsFullRetries: channels spent one after another,
// with no call served between, are not tried again. Cold channels with a
// healthy alternative fast-forward (3 calls) to the last resort (11 calls),
// while an all-suspect chain gives every channel its full 11 calls.
func TestChainDoesNotGoBack(t *testing.T) {
	t.Parallel()
	for _, suspect := range []bool{false, true} {
		e := newBindEnv(t, "a", "b", "c")
		if suspect {
			for _, id := range []string{"a", "b", "c"} {
				e.states.seedFailure(domain.OwnerScope(owner), hk(id), time.Now())
			}
		}
		for _, id := range []string{"a", "b", "c"} {
			e.sender.script[id] = failing(11, 503, overloaded)
		}
		_, err := e.run(t, nil, true)
		var ce *CallError
		if !errors.As(err, &ce) || ce.Stop == nil || ce.Stop.Kind != domain.StopAllChannels {
			t.Fatalf("suspect=%v: %v", suspect, err)
		}
		want := map[string]int{"a": domain.FastRetries + 1, "b": domain.FastRetries + 1, "c": domain.MaxRetries + 1}
		if suspect {
			want = map[string]int{"a": domain.MaxRetries + 1, "b": domain.MaxRetries + 1, "c": domain.MaxRetries + 1}
		}
		for _, id := range []string{"a", "b", "c"} {
			if n := e.sender.count(id); n != want[id] {
				t.Fatalf("suspect=%v: %s called %d times, want %d", suspect, id, n, want[id])
			}
		}
	}
}

// Old TestSuspectShortenedOnlyWithSomewhereBetter: a suspect channel is
// tried briefly only while a channel neither spent nor suspect is left to
// go to; otherwise it gets its full retries.
func TestSuspectShortenedOnlyWithSomewhereBetter(t *testing.T) {
	t.Parallel()
	recent := time.Now().Add(-time.Minute)
	for _, c := range []struct {
		name    string
		chans   []domain.ChannelID
		suspect []string
		spent   []string
		window  time.Duration
		warmA   bool
		want    int
	}{
		{"healthy channel left", []domain.ChannelID{"a", "b", "c"}, []string{"a"}, nil, 0, false, 2},
		{"only channel", []domain.ChannelID{"a"}, []string{"a"}, nil, 0, false, 11},
		{"every other channel suspect", []domain.ChannelID{"a", "b", "c"}, []string{"a", "b", "c"}, nil, 0, false, 11},
		{"every other channel spent", []domain.ChannelID{"a", "b", "c"}, []string{"a"}, []string{"b", "c"}, 0, false, 11},
		{"the healthy one spent", []domain.ChannelID{"a", "b", "c"}, []string{"a", "b"}, []string{"c"}, 0, false, 11},
		{"marked past the window cold", []domain.ChannelID{"a", "b"}, []string{"a"}, nil, domain.SuspectWindow, false, 3},
		{"marked past the window warm", []domain.ChannelID{"a", "b"}, []string{"a"}, nil, domain.SuspectWindow, true, 11},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := newBindEnv(t, c.chans...)
			for _, id := range c.suspect {
				e.states.seedFailure(domain.OwnerScope(owner), hk(id), recent.Add(-c.window))
			}
			if c.warmA {
				e.warm("a")
			}
			if c.spent != nil {
				var keys []string
				for _, id := range c.spent {
					keys = append(keys, hk(id))
				}
				e.states.routes["b1"] = domain.RouteState{Model: "m1", Run: "run-1", Channel: ref("a"), Failed: keys}
			}
			for _, id := range c.chans {
				e.sender.script[string(id)] = failing(11, 503, overloaded)
			}
			_, _ = e.run(t, nil, true)
			if n := e.sender.count("a"); n != c.want {
				t.Fatalf("a called %d times, want %d", n, c.want)
			}
		})
	}
}

// Old TestChosenChannelGetsFullRetries: the channel a user chose gets its
// full retries whatever its mark says, and the mark stays until an outcome
// changes it; starting on it unchosen, it is suspect again.
func TestChosenChannelGetsFullRetries(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name   string
		state  domain.RouteState
		manual bool
		want   int
	}{
		{"continue by hand on the run's channel", domain.RouteState{Model: "m1", Run: "run-0", Admit: "k1", Channel: ref("a"),
			Chosen: true}, true, 11},
		{"continue on a channel", *(&domain.RouteState{Model: "m1", Run: "run-0", Channel: ref("b")}).Switched("k1", "a"), false, 11},
		{"a new message on it", domain.RouteState{Model: "m1", Run: "run-0", Channel: ref("a")}, true, 2},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := newBindEnv(t, "a", "b", "c")
			if c.manual {
				e.manual()
			}
			e.spec.Admit = "k1"
			e.states.seedFailure(domain.OwnerScope(owner), hk("a"), time.Now())
			e.states.routes["b1"] = c.state
			e.sender.script["a"] = failing(11, 503, overloaded)
			_, _ = e.run(t, nil, true)
			if n := e.sender.count("a"); n != c.want {
				t.Fatalf("a called %d times, want %d", n, c.want)
			}
		})
	}
}

// Old TestManualSwitchContinuesOnAnotherChannel: with switching by hand a
// run ends on its channel; continuing with a switch runs on another
// channel and never calls the one it left; a new message stays on the
// channel the conversation last used.
func TestManualSwitchContinuesOnAnotherChannel(t *testing.T) {
	t.Parallel()
	e := newBindEnv(t, "a", "b")
	e.manual()
	e.sender.script["a"] = failing(30, 503, overloaded)
	if _, err := e.run(t, nil, true); err == nil || e.sender.count("a") != 11 || e.sender.count("b") != 0 {
		t.Fatalf("run on the failing channel: %v, calls %d/%d", err, e.sender.count("a"), e.sender.count("b"))
	}
	if err := e.router.ContinueIn(context.Background(), nil, owner, "b1", "k2", true, ""); err != nil {
		t.Fatal(err)
	}
	e.spec.Run, e.spec.Admit = "run-2", "k2"
	if reply, err := e.run(t, nil, true); err != nil || reply != "ok" || e.sender.count("a") != 11 || e.sender.count("b") != 1 {
		t.Fatalf("continue with a switch: %q %v, calls %d/%d", reply, err, e.sender.count("a"), e.sender.count("b"))
	}
	e.spec.Run, e.spec.Admit = "run-3", "k3"
	if reply, err := e.run(t, nil, true); err != nil || reply != "ok" || e.sender.count("a") != 11 || e.sender.count("b") != 2 {
		t.Fatalf("next message: %q %v, calls %d/%d", reply, err, e.sender.count("a"), e.sender.count("b"))
	}
}

// Old TestManualContinueStaysOrGoesWhereAsked and
// TestManualStopWithChannelsLeftResumesTheChannel: by hand, a plain
// continue after the run stopped with channels left retries the same
// channel in full and does not switch; continuing on a named channel runs
// there.
func TestManualContinueStaysOrGoesWhereAsked(t *testing.T) {
	t.Parallel()
	e := newBindEnv(t, "a", "b", "c")
	e.manual()
	e.sender.script["a"] = failing(30, 503, overloaded)
	e.sender.script["b"] = failing(30, 503, overloaded)
	_, _ = e.run(t, nil, true)
	if err := e.router.ContinueIn(context.Background(), nil, owner, "b1", "k2", false, ""); err != nil {
		t.Fatal(err)
	}
	e.spec.Run, e.spec.Admit = "run-2", "k2"
	if _, err := e.run(t, nil, true); err == nil || e.sender.count("a") != 22 || e.sender.count("b")+e.sender.count("c") != 0 {
		t.Fatalf("plain continue: %v, calls %d/%d/%d", err, e.sender.count("a"), e.sender.count("b"), e.sender.count("c"))
	}
	if err := e.router.ContinueIn(context.Background(), nil, owner, "b1", "k3", true, "c"); err != nil {
		t.Fatal(err)
	}
	e.spec.Run, e.spec.Admit = "run-3", "k3"
	if reply, err := e.run(t, nil, true); err != nil || reply != "ok" || e.sender.count("c") != 1 || e.sender.count("b") != 0 {
		t.Fatalf("continue on c: %q %v, calls %d/%d", reply, err, e.sender.count("b"), e.sender.count("c"))
	}
}

// Old TestContinueAfterEveryChannelFailedStartsOver: a run that ends with
// no channel left records its channel among the spent ones; continuing
// starts over from the top with none left out.
func TestContinueAfterEveryChannelFailedStartsOver(t *testing.T) {
	t.Parallel()
	e := newBindEnv(t, "a", "b")
	e.sender.script["a"] = failing(11, 503, overloaded)
	e.sender.script["b"] = failing(11, 503, overloaded)
	_, err := e.run(t, nil, true)
	var ce *CallError
	if !errors.As(err, &ce) || ce.Stop == nil || ce.Stop.Kind != domain.StopAllChannels {
		t.Fatalf("every channel failed: %v", err)
	}
	if s := e.states.route("b1"); s.Channel.ID != "b" || !slices.Equal(s.Failed, []string{hk("a"), hk("b")}) {
		t.Fatalf("end recorded %+v", s)
	}
	// Continued by hand, the recorded chain is taken up: with every
	// channel spent it starts over from the top, A in full (3 cold + 11 chosen = 14).
	e.manual()
	if err := e.router.ContinueIn(context.Background(), nil, owner, "b1", "k2", false, ""); err != nil {
		t.Fatal(err)
	}
	e.spec.Run, e.spec.Admit = "run-2", "k2"
	e.sender.script["a"] = failing(10, 503, overloaded)
	if reply, err := e.run(t, nil, true); err != nil || reply != "ok" || e.sender.count("a") != 14 {
		t.Fatalf("continue: %q %v, a called %d times", reply, err, e.sender.count("a"))
	}
}

// Continue records where a continue starts only when it changes anything,
// and once per admit key.
func TestContinueRecordsTheSwitch(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	e := newBindEnv(t, "a", "b")
	if err := e.router.ContinueIn(ctx, nil, owner, "b1", "k1", false, ""); err != nil || e.states.saves != 0 {
		t.Fatalf("auto, no switch: %v saves %d", err, e.states.saves)
	}
	if err := e.router.ContinueIn(ctx, nil, owner, "b1", "k1", true, ""); err != nil || e.states.saves != 0 {
		t.Fatalf("switch with nothing recorded: %v saves %d", err, e.states.saves)
	}
	e.states.routes["b1"] = domain.RouteState{Model: "m1", Run: "run-0", Channel: ref("a")}
	if err := e.router.ContinueIn(ctx, nil, owner, "b1", "k2", true, "b"); err != nil {
		t.Fatal(err)
	}
	s := e.states.route("b1")
	if !s.Switch || s.Target != "b" || s.Admit != "k2" || !slices.Equal(s.Failed, []string{hk("a")}) {
		t.Fatalf("switch recorded %+v", s)
	}
	if err := e.router.ContinueIn(ctx, nil, owner, "b1", "k2", true, "b"); err != nil || e.states.saves != 1 {
		t.Fatalf("the same admit again: %v saves %d", err, e.states.saves)
	}
	e.manual()
	e.states.routes["b1"] = domain.RouteState{Model: "m1", Run: "run-0", Channel: ref("a")}
	if err := e.router.ContinueIn(ctx, nil, owner, "b1", "k3", false, ""); err != nil {
		t.Fatal(err)
	}
	if s := e.states.route("b1"); s.Admit != "k3" || !s.Chosen || s.Switch {
		t.Fatalf("plain continue by hand %+v", s)
	}
}

// Old channelChoice: a run switching by itself starts from the top of the
// candidates, whichever channel the branch's last run ended on; the chain
// it records then serves its takeover and a continue by hand.
func TestAutomaticNewRunStartsFromTheTop(t *testing.T) {
	t.Parallel()
	e := newBindEnv(t, "a", "b")
	e.states.routes["b1"] = domain.RouteState{Model: "m1", Run: "run-0", Channel: ref("b"), Failed: []string{hk("a")}}
	if _, err := e.run(t, nil, true); err != nil {
		t.Fatal(err)
	}
	if got := e.sender.channels(); !slices.Equal(got, []string{"a"}) {
		t.Fatalf("sent to %v, want a", got)
	}
	if s := e.states.route("b1"); s.Run != "run-1" || s.Channel.ID != "a" || len(s.Failed) != 0 {
		t.Fatalf("recorded %+v", s)
	}
}

// Old TestChatRunChannelIsTriedFirst and TestChatRunChannelGoneFallsBack:
// a run's recorded channel is tried first, not re-routed; one that can no
// longer serve is announced as left (channel_unavailable) and the call
// goes on from the top, the gone channel making no usage row.
func TestRunChannelTriedFirstOrGone(t *testing.T) {
	t.Parallel()
	e := newBindEnv(t, "a", "b")
	e.states.routes["b1"] = domain.RouteState{Model: "m1", Run: "run-1", Channel: ref("b")}
	if _, err := e.run(t, nil, true); err != nil || !slices.Equal(e.sender.channels(), []string{"b"}) {
		t.Fatalf("recorded channel: %v sent %v", err, e.sender.channels())
	}
	e = newBindEnv(t, "a", "b")
	e.routes.setState("b", domain.StateDisabled)
	e.states.routes["b1"] = domain.RouteState{Model: "m1", Run: "run-1", Channel: ref("b")}
	var log noticeLog
	if _, err := e.run(t, &log, true); err != nil {
		t.Fatal(err)
	}
	_, fallbacks := log.snapshot()
	var gone *domain.ChannelGoneError
	if len(fallbacks) != 1 || fallbacks[0].From != ref("b") || fallbacks[0].To != ref("a") ||
		fallbacks[0].Reason != domain.ReasonChannelUnavailable || !errors.As(fallbacks[0].Err, &gone) {
		t.Fatalf("fallbacks %+v", fallbacks)
	}
	if !slices.Equal(e.usage.events, []string{"begin:a", "finish:a:ok"}) {
		t.Fatalf("usage %v", e.usage.events)
	}
}

// Old TestChatRunChannelGoneWithoutCandidates: with nothing else to call,
// the gone channel is its own failure, not the no-channel one.
func TestRunChannelGoneWithoutCandidates(t *testing.T) {
	t.Parallel()
	e := newBindEnv(t, "a")
	e.routes.setState("a", domain.StateDisabled)
	e.states.routes["b1"] = domain.RouteState{Model: "m1", Run: "run-1", Channel: ref("a")}
	_, err := e.router.Bind(context.Background(), e.spec)
	var ce *CallError
	if !errors.As(err, &ce) || ce.Kind != "" || ce.Class != domain.FailUnavailable ||
		err.Error() != "model call failed (unavailable): provider channel a is no longer available" {
		t.Fatalf("err = %v", err)
	}
}

// A round after the first resolves again, so a channel disabled meanwhile
// is left at once, from the top; the chain stays put otherwise.
func TestBindReresolves(t *testing.T) {
	t.Parallel()
	e := newBindEnv(t, "a", "b", "c")
	e.states.routes["b1"] = domain.RouteState{Model: "m1", Run: "run-1", Channel: ref("b")}
	b, err := e.router.Bind(context.Background(), e.spec)
	if err != nil {
		t.Fatal(err)
	}
	defer b.Release()
	ctx := context.Background()
	for range 2 {
		if _, err := b.Model.Generate(ctx, nil); err != nil {
			t.Fatal(err)
		}
	}
	if e.routes.loads != 2 {
		t.Fatalf("loads = %d, want a fresh resolution per round", e.routes.loads)
	}
	e.routes.setState("b", domain.StateDisabled)
	if _, err := b.Model.Generate(ctx, nil); err != nil {
		t.Fatal(err)
	}
	if got := e.sender.channels(); !slices.Equal(got, []string{"b", "b", "a"}) {
		t.Fatalf("sent to %v", got)
	}
}

// A call outside a run's branch keeps its chain in memory only.
func TestBindOutsideARunRecordsNothing(t *testing.T) {
	t.Parallel()
	e := newBindEnv(t, "a", "b")
	e.spec.Run, e.spec.Branch = "", ""
	e.sender.script["a"] = failing(11, 503, overloaded)
	if _, err := e.run(t, nil, true); err != nil {
		t.Fatal(err)
	}
	if e.states.saves != 0 || e.sender.count("b") != 1 {
		t.Fatalf("saves %d, b called %d", e.states.saves, e.sender.count("b"))
	}
	if got := e.states.markLog(); !slices.Equal(got, []string{"failed " + hk("a")}) {
		t.Fatalf("health %v", got)
	}
}

func TestBindBeginFailure(t *testing.T) {
	t.Parallel()
	e := newBindEnv(t, "a", "b")
	e.usage.beginErr = errors.New("lease lost")
	if _, err := e.run(t, nil, true); err == nil || err.Error() == "" || len(e.sender.sent) != 0 {
		t.Fatalf("err = %v, sent %d", err, len(e.sender.sent))
	}
}

func TestBindErrors(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	e := newBindEnv(t, "a")
	spec := e.spec
	spec.Thinking = kernel.ThinkingHigh
	if _, err := e.router.Bind(ctx, spec); err != nil {
		t.Fatalf("a level on a model of no ladder sends nothing: %v", err)
	}
	e.routes.setState("a", domain.StateDisabled)
	_, err := e.router.Bind(ctx, e.spec)
	if !errors.Is(err, domain.ErrNoReadyCandidate) {
		t.Fatalf("no ready: %v", err)
	}
	wantNoChannel(t, err)
	empty := newBindEnv(t)
	_, err = empty.router.Bind(ctx, empty.spec)
	if !errors.Is(err, domain.ErrNoCandidate) {
		t.Fatalf("no candidate: %v", err)
	}
	wantNoChannel(t, err)
}

// wantNoChannel: a route with nothing to call is a final model failure of
// kind no_model_channel (code:chat#6), not a retryable error.
func wantNoChannel(t *testing.T, err error) {
	t.Helper()
	var ce *CallError
	if !errors.As(err, &ce) || ce.FailureKind() != runevent.FailureNoModelChannel || ce.Retryable() {
		t.Fatalf("err = %#v, want a CallError of kind no_model_channel", err)
	}
}

func TestStickyFallbackWithinTTLSlidingAndExpiry(t *testing.T) {
	t.Parallel()
	t0 := time.Date(2026, 6, 1, 10, 0, 0, 0, time.UTC)
	clock := logicalclock.New(t0)
	e := newBindEnv(t, "a", "b")
	e.router.opts.Clock = clock
	e.sender.script["a"] = failing(domain.FastRetries+1, 503, overloaded)

	// Run 1 falls back from a to b and records ServedAt = t0.
	if _, err := e.run(t, nil, true); err != nil {
		t.Fatal(err)
	}
	if s := e.states.route("b1"); s == nil || s.Channel.ID != "b" || !s.ServedAt.Equal(t0) {
		t.Fatalf("after fallback run 1: route = %+v, want b at %v", s, t0)
	}

	// Run 2 at t0+4m (< 5m TTL): sticks to b without calling a, refreshes ServedAt.
	t1 := t0.Add(4 * time.Minute)
	clock.AdvanceTo(t1)
	e.spec.Run, e.spec.Admit = "run-2", "k2"
	beforeA := e.sender.count("a")
	if _, err := e.run(t, nil, true); err != nil {
		t.Fatal(err)
	}
	if e.sender.count("a") != beforeA || e.sender.count("b") != 2 {
		t.Fatalf("run 2 counts a=%d (before %d) b=%d", e.sender.count("a"), beforeA, e.sender.count("b"))
	}
	if s := e.states.route("b1"); s == nil || s.Channel.ID != "b" || !s.ServedAt.Equal(t1) {
		t.Fatalf("after sticky run 2: route = %+v, want b at %v", s, t1)
	}

	// Run 3 at t0+8m (4m after Run 2): sliding window keeps b sticky.
	t2 := t0.Add(8 * time.Minute)
	clock.AdvanceTo(t2)
	e.spec.Run, e.spec.Admit = "run-3", "k3"
	if _, err := e.run(t, nil, false); err != nil {
		t.Fatal(err)
	}
	if e.sender.count("a") != beforeA || e.sender.count("b") != 3 {
		t.Fatalf("run 3 counts a=%d (before %d) b=%d", e.sender.count("a"), beforeA, e.sender.count("b"))
	}

	// Run 4 at t2+5m (expired): returns to primary a and clears ServedAt.
	clock.AdvanceTo(t2.Add(5 * time.Minute))
	e.spec.Run, e.spec.Admit = "run-4", "k4"
	if _, err := e.run(t, nil, true); err != nil {
		t.Fatal(err)
	}
	if e.sender.count("a") != beforeA+1 {
		t.Fatalf("expired run 4 did not return to a: count=%d", e.sender.count("a"))
	}
	if s := e.states.route("b1"); s == nil || s.Channel.ID != "a" || !s.ServedAt.IsZero() {
		t.Fatalf("after primary run 4: route = %+v, want a with zero ServedAt", s)
	}
}

func TestStickyPrimaryZeroExtraWritesAndRespectsReorder(t *testing.T) {
	t.Parallel()
	t0 := time.Date(2026, 6, 1, 10, 0, 0, 0, time.UTC)
	clock := logicalclock.New(t0)
	e := newBindEnv(t, "a", "b")
	e.router.opts.Clock = clock

	// Multi-round run on healthy primary writes SaveRoute once on round 1 and 0 times later.
	b, err := e.router.Bind(context.Background(), e.spec)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := turn(t, b); err != nil {
		t.Fatal(err)
	}
	if e.states.saves != 1 {
		t.Fatalf("round 1 saves = %d, want 1", e.states.saves)
	}
	if s := e.states.route("b1"); s == nil || !s.ServedAt.IsZero() {
		t.Fatalf("primary route must have zero ServedAt: %+v", s)
	}
	clock.AdvanceTo(t0.Add(time.Minute))
	if _, err := turn(t, b); err != nil {
		t.Fatal(err)
	}
	b.Release()
	if e.states.saves != 1 {
		t.Fatalf("round 2 on primary added writes: saves = %d, want 1", e.states.saves)
	}

	// Reordering to [b, a] immediately routes the next run to b.
	e.routes.order = []domain.ChannelID{"b", "a"}
	e.spec.Run, e.spec.Admit = "run-2", "k2"
	if _, err := e.run(t, nil, true); err != nil {
		t.Fatal(err)
	}
	if e.sender.count("b") != 1 {
		t.Fatalf("after reorder b count = %d, want 1", e.sender.count("b"))
	}

	// Promoting a previously-sticky channel to #1 clears its stale ServedAt on serve.
	e.states.routes["b1"] = domain.RouteState{Model: "m1", Run: "run-2", Channel: ref("b"), ServedAt: t0.Add(time.Minute)}
	clock.AdvanceTo(t0.Add(2 * time.Minute))
	e.spec.Run, e.spec.Admit = "run-3", "k3"
	if _, err := e.run(t, nil, true); err != nil {
		t.Fatal(err)
	}
	if s := e.states.route("b1"); s == nil || s.Channel.ID != "b" || !s.ServedAt.IsZero() {
		t.Fatalf("promoted primary must clear ServedAt: %+v", s)
	}
	e.routes.order = []domain.ChannelID{"a", "b"}
	e.spec.Run, e.spec.Admit = "run-4", "k4"
	if _, err := e.run(t, nil, true); err != nil {
		t.Fatal(err)
	}
	if got := e.sender.channels(); got[len(got)-1] != "a" {
		t.Fatalf("after demoting b back, last channel = %s, want a", got[len(got)-1])
	}
}

func TestStickyOfflineMachineSkipRefreshesEveryRound(t *testing.T) {
	t.Parallel()
	t0 := time.Date(2026, 6, 1, 10, 0, 0, 0, time.UTC)
	clock := logicalclock.New(t0)
	e := newBindEnv(t, "pc", "srv")
	e.router.opts.Clock = clock
	e.routes.policy = &domain.RoutingPolicy{StickyTTL: 30 * time.Second}
	e.onMachine("m-1", "pc")
	e.sender.notOK = map[egress.Location]bool{egress.LocationMachine: true}

	b, err := e.router.Bind(context.Background(), e.spec)
	if err != nil {
		t.Fatal(err)
	}
	// Round 1 at t0: pc skipped (higherHopSkipped), srv at At=0 writes ServedAt=t0.
	if _, err := turn(t, b); err != nil {
		t.Fatal(err)
	}
	if s := e.states.route("b1"); s == nil || s.Channel.ID != "srv" || !s.ServedAt.Equal(t0) || e.states.saves != 1 {
		t.Fatalf("round 1: route=%+v saves=%d", s, e.states.saves)
	}

	// Round 2 at t0+10s: refreshes ServedAt immediately (no premature expiry with a 30s TTL).
	t2 := t0.Add(10 * time.Second)
	clock.AdvanceTo(t2)
	if _, err := turn(t, b); err != nil {
		t.Fatal(err)
	}
	if e.states.saves != 2 || !e.states.route("b1").ServedAt.Equal(t2) {
		t.Fatalf("round 2 should refresh immediately: route=%+v saves=%d", e.states.route("b1"), e.states.saves)
	}

	// Round 3 at t0+25s: slides ServedAt forward to t0+25s.
	t3 := t0.Add(25 * time.Second)
	clock.AdvanceTo(t3)
	if _, err := turn(t, b); err != nil {
		t.Fatal(err)
	}
	b.Release()
	if e.states.saves != 3 || !e.states.route("b1").ServedAt.Equal(t3) {
		t.Fatalf("round 3 should refresh: route=%+v saves=%d", e.states.route("b1"), e.states.saves)
	}

	// Machine returns online; Run 2 at t0+40s (15s after Round 3, >30s after Round 1) sticks to srv.
	e.sender.notOK[egress.LocationMachine] = false
	clock.AdvanceTo(t0.Add(40 * time.Second))
	e.spec.Run, e.spec.Admit = "run-2", "k2"
	if _, err := e.run(t, nil, true); err != nil {
		t.Fatal(err)
	}
	if e.sender.count("pc") != 0 || e.sender.count("srv") != 4 {
		t.Fatalf("run 2 after machine online: pc=%d srv=%d, want 0 and 4", e.sender.count("pc"), e.sender.count("srv"))
	}
}

func TestStickyFallbackMultiRoundRefreshesShortTTL(t *testing.T) {
	t.Parallel()
	t0 := time.Date(2026, 6, 1, 10, 0, 0, 0, time.UTC)
	clock := logicalclock.New(t0)
	e := newBindEnv(t, "a", "b")
	e.router.opts.Clock = clock
	e.routes.policy = &domain.RoutingPolicy{StickyTTL: 30 * time.Second}
	e.sender.script["a"] = failing(11, 503, overloaded)

	b, err := e.router.Bind(context.Background(), e.spec)
	if err != nil {
		t.Fatal(err)
	}
	// Round 1 at t0 falls back from a to b and records ServedAt=t0.
	if _, err := turn(t, b); err != nil {
		t.Fatal(err)
	}
	savesAfterR1 := e.states.saves
	if s := e.states.route("b1"); s == nil || s.Channel.ID != "b" || !s.ServedAt.Equal(t0) {
		t.Fatalf("round 1: route=%+v", s)
	}

	// Round 2 at t0+10s on fallback channel b immediately refreshes ServedAt to t0+10s.
	t2 := t0.Add(10 * time.Second)
	clock.AdvanceTo(t2)
	if _, err := turn(t, b); err != nil {
		t.Fatal(err)
	}
	b.Release()
	if e.states.saves != savesAfterR1+1 || !e.states.route("b1").ServedAt.Equal(t2) {
		t.Fatalf("round 2: route=%+v saves=%d (after R1 %d)", e.states.route("b1"), e.states.saves, savesAfterR1)
	}

	// Run 2 at t0+35s (25s after Round 2, past t0+30s) still sticks to b without calling a.
	clock.AdvanceTo(t0.Add(35 * time.Second))
	e.spec.Run, e.spec.Admit = "run-2", "k2"
	beforeA := e.sender.count("a")
	if _, err := e.run(t, nil, true); err != nil {
		t.Fatal(err)
	}
	if e.sender.count("a") != beforeA || e.sender.count("b") != 3 {
		t.Fatalf("run 2: a=%d (before %d) b=%d", e.sender.count("a"), beforeA, e.sender.count("b"))
	}
}

func TestStickyUnboundMachineDoesNotMakeNextNonPrimary(t *testing.T) {
	t.Parallel()
	t0 := time.Date(2026, 6, 1, 10, 0, 0, 0, time.UTC)
	clock := logicalclock.New(t0)
	e := newBindEnv(t, "pc", "srv")
	e.router.opts.Clock = clock
	e.onMachine("", "pc") // permanently unbound machine channel

	b, err := e.router.Bind(context.Background(), e.spec)
	if err != nil {
		t.Fatal(err)
	}
	defer b.Release()
	if _, err := turn(t, b); err != nil {
		t.Fatal(err)
	}
	if s := e.states.route("b1"); s == nil || s.Channel.ID != "srv" || !s.ServedAt.IsZero() || e.states.saves != 1 {
		t.Fatalf("unbound machine must not make srv non-primary: route=%+v saves=%d", s, e.states.saves)
	}
	clock.AdvanceTo(t0.Add(time.Minute))
	if _, err := turn(t, b); err != nil {
		t.Fatal(err)
	}
	if e.states.saves != 1 {
		t.Fatalf("round 2 after unbound machine wrote again: saves=%d", e.states.saves)
	}
}

// A client (browser) channel never becomes ready on the server, so the
// channel serving below it is primary: no ServedAt is kept, and later rounds
// write no route.
func TestStickyClientChannelDoesNotMakeNextNonPrimary(t *testing.T) {
	t.Parallel()
	t0 := time.Date(2026, 6, 1, 10, 0, 0, 0, time.UTC)
	clock := logicalclock.New(t0)
	e := newBindEnv(t, "tc", "srv")
	e.router.opts.Clock = clock
	e.sender.notOK = map[egress.Location]bool{egress.LocationBrowser: true}
	s := e.routes.chans["tc"]
	s.Location = domain.Location{Kind: egress.LocationBrowser}
	e.routes.chans["tc"] = s

	b, err := e.router.Bind(context.Background(), e.spec)
	if err != nil {
		t.Fatal(err)
	}
	defer b.Release()
	for round := range 3 {
		clock.AdvanceTo(t0.Add(time.Duration(round) * time.Minute))
		if _, err := turn(t, b); err != nil {
			t.Fatal(err)
		}
		if s := e.states.route("b1"); s == nil || s.Channel.ID != "srv" || !s.ServedAt.IsZero() || e.states.saves != 1 {
			t.Fatalf("round %d: client channel must not make srv non-primary: route=%+v saves=%d", round+1, s, e.states.saves)
		}
	}
}

func TestStickyFailureStopClearsStickiness(t *testing.T) {
	t.Parallel()
	t0 := time.Date(2026, 6, 1, 10, 0, 0, 0, time.UTC)
	clock := logicalclock.New(t0)
	e := newBindEnv(t, "a", "b")
	e.router.opts.Clock = clock
	e.sender.script["a"] = failing(11, 503, overloaded)
	e.sender.script["b"] = append([]reply{{status: 200, body: []string{"ok"}}}, failing(11, 503, overloaded)...)

	b, err := e.router.Bind(context.Background(), e.spec)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := turn(t, b); err != nil {
		t.Fatal(err)
	}
	if s := e.states.route("b1"); s == nil || s.ServedAt.IsZero() {
		t.Fatalf("round 1 route = %+v, want non-zero ServedAt", s)
	}
	// Round 2: b fails, a is also failing -> StopAllChannels clears ServedAt.
	e.sender.script["a"] = failing(11, 503, overloaded)
	if _, err := turn(t, b); err == nil {
		t.Fatal("round 2 expected failure")
	}
	b.Release()
	if s := e.states.route("b1"); s == nil || !s.ServedAt.IsZero() {
		t.Fatalf("after stop on failure, route = %+v, want zero ServedAt", s)
	}

	// Next automatic run starts from a (not stuck on b).
	clock.AdvanceTo(t0.Add(time.Second))
	e.sender.script["a"] = nil
	e.sender.script["b"] = nil
	e.spec.Run, e.spec.Admit = "run-2", "k2"
	beforeA, beforeB := e.sender.count("a"), e.sender.count("b")
	if _, err := e.run(t, nil, true); err != nil {
		t.Fatal(err)
	}
	if e.sender.count("a") != beforeA+1 || e.sender.count("b") != beforeB {
		t.Fatalf("run 2 went to a=%d b=%d (before a=%d b=%d)", e.sender.count("a"), e.sender.count("b"), beforeA, beforeB)
	}
}

func TestStickyUnavailableSilentlyFallsBackAndFailureReturnsToTop(t *testing.T) {
	t.Parallel()
	t0 := time.Date(2026, 6, 1, 10, 0, 0, 0, time.UTC)

	t.Run("disabled sticky channel falls back silently without channel_unavailable", func(t *testing.T) {
		e := newBindEnv(t, "a", "b")
		e.router.opts.Clock = logicalclock.New(t0.Add(time.Minute))
		e.routes.setState("b", domain.StateDisabled)
		e.states.routes["b1"] = domain.RouteState{Model: "m1", Run: "run-0", Channel: ref("b"), ServedAt: t0}
		var log noticeLog
		if _, err := e.run(t, &log, true); err != nil {
			t.Fatal(err)
		}
		_, fallbacks := log.snapshot()
		if len(fallbacks) != 0 || !slices.Equal(e.sender.channels(), []string{"a"}) {
			t.Fatalf("fallbacks=%+v sent=%v, want silent fallback to a", fallbacks, e.sender.channels())
		}
	})

	t.Run("sticky channel failing returns to top candidate first", func(t *testing.T) {
		e := newBindEnv(t, "a", "b", "c")
		e.router.opts.Clock = logicalclock.New(t0.Add(time.Minute))
		e.states.routes["b1"] = domain.RouteState{Model: "m1", Run: "run-0", Channel: ref("b"), ServedAt: t0}
		e.sender.script["b"] = failing(11, 503, overloaded)
		if _, err := e.run(t, nil, true); err != nil {
			t.Fatal(err)
		}
		if e.sender.count("b") != 11 || e.sender.count("a") != 1 || e.sender.count("c") != 0 {
			t.Fatalf("counts a=%d b=%d c=%d, want 1/11/0", e.sender.count("a"), e.sender.count("b"), e.sender.count("c"))
		}
	})
}

func TestStickyAggregatePreClaimAndReloadPreserveServedAt(t *testing.T) {
	t.Parallel()
	t0 := time.Date(2026, 6, 1, 10, 0, 0, 0, time.UTC)
	newGroupEnv := func(t *testing.T, clock *logicalclock.Clock) (*bindEnv, []string) {
		t.Helper()
		e := newBindEnv(t, "own")
		list := []SystemListing{{Model: "m1"}}
		ch := SystemChannel{ID: "public", Models: list, Retry: &domain.RetryPolicy{MaxRetries: 0}}
		for _, id := range []string{"s1", "s2"} {
			ch.Sources = append(ch.Sources, SystemChannel{ID: id, Format: domain.FormatOpenAI,
				BaseURL: "https://" + id + ".example", Key: kernel.NewSecret(id), Models: list})
		}
		sys, err := NewSystemChannels([]SystemChannel{ch}, nil)
		if err != nil {
			t.Fatal(err)
		}
		e.router = NewRouter(e.routes, e.states, e.sender, e.chats, e.creds, e.images, e.usage.log(), true,
			WithSystem(sys), WithClock(clock), noBackoff)
		e.routes.order = []domain.ChannelID{"own", "managed:public"}
		return e, firstGroupSourceKeys(sys)
	}

	t.Run("aborted aggregate sticky run preserves ServedAt after pre-claim", func(t *testing.T) {
		clock := logicalclock.New(t0)
		e, keys := newGroupEnv(t, clock)
		e.sender.script["own"] = failing(11, 503, overloaded)
		if _, err := e.run(t, nil, true); err != nil {
			t.Fatal(err)
		}
		if s := e.states.route("b1"); s == nil || s.Channel.ID != "managed:public" || !s.ServedAt.Equal(t0) {
			t.Fatalf("after run 1: route=%+v", s)
		}

		// Run 2 sticks to managed:public, pre-claims in next(), then cancels before serving.
		clock.AdvanceTo(t0.Add(10 * time.Second))
		e.spec.Run, e.spec.Admit = "run-2", "k2"
		e.sender.hung = make(chan string, 1)
		e.sender.script[keys[0]] = []reply{{hang: true}}
		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan error, 1)
		go func() {
			b, err := e.router.Bind(ctx, e.spec)
			if err != nil {
				done <- err
				return
			}
			defer b.Release()
			_, err = b.Model.Stream(ctx, nil)
			done <- err
		}()
		<-e.sender.hung
		cancel()
		<-done
		if s := e.states.route("b1"); s == nil || s.Channel.ID != "managed:public" || !s.ServedAt.Equal(t0) {
			t.Fatalf("aborted pre-claim wiped ServedAt: route=%+v, want %v", s, t0)
		}
	})

	t.Run("reload on same aggregate channel keeps ServedAt across inner switch and offline-machine first round", func(t *testing.T) {
		clock := logicalclock.New(t0)
		e, keys := newGroupEnv(t, clock)
		e.onMachine("m-1", "own")
		e.sender.notOK = map[egress.Location]bool{egress.LocationMachine: true}

		b, err := e.router.Bind(context.Background(), e.spec)
		if err != nil {
			t.Fatal(err)
		}
		defer b.Release()
		// Round 1 at At=0 with higherHopSkipped=true: pre-claim writes ServedAt=0, served() still persists t0.
		if _, err := turn(t, b); err != nil {
			t.Fatal(err)
		}
		if s := e.states.route("b1"); s == nil || s.Channel.ID != "managed:public" || !s.ServedAt.Equal(t0) {
			t.Fatalf("offline-skip aggregate round 1 route=%+v, want ServedAt=%v", s, t0)
		}

		// Round 2 at t0+40s: reload stays on managed:public, s1 fails -> inner switch saves route (must keep t0),
		// then s2 serves -> updates ServedAt to t0+40s.
		t2 := t0.Add(40 * time.Second)
		clock.AdvanceTo(t2)
		e.sender.script[keys[0]] = failing(1, 503, overloaded)
		var sawDuringSwitch time.Time
		e.sender.onSend = func() {
			if e.sender.count(keys[1]) == 1 && sawDuringSwitch.IsZero() {
				if s := e.states.route("b1"); s != nil {
					sawDuringSwitch = s.ServedAt
				}
			}
		}
		if _, err := turn(t, b); err != nil {
			t.Fatal(err)
		}
		if !sawDuringSwitch.Equal(t0) {
			t.Fatalf("inner source switch wiped ServedAt: got %v, want %v", sawDuringSwitch, t0)
		}
		if s := e.states.route("b1"); s == nil || !s.ServedAt.Equal(t2) {
			t.Fatalf("after round 2 served: route=%+v, want ServedAt=%v", s, t2)
		}
	})
}

func TestSilentSuspectProbeSuppressesRetryNotices(t *testing.T) {
	t.Parallel()
	t.Run("manual skip after a failure marks suspect and next run probes silently before switching", func(t *testing.T) {
		e := newBindEnv(t, "a", "b")
		e.sender.hung = make(chan string, 1)
		e.sender.script["a"] = append(failing(1, 503, overloaded), reply{hang: true})
		go func() {
			<-e.sender.hung
			if err := e.router.SwitchNow(context.Background(), owner, e.spec.Branch, e.spec.Model, "a", ""); err != nil {
				t.Error(err)
			}
		}()
		if reply, err := e.run(t, nil, true); err != nil || reply != "ok" {
			t.Fatalf("run 1: reply=%q err=%v", reply, err)
		}
		if marks := e.states.markLog(); !slices.Equal(marks, []string{"failed " + hk("a")}) {
			t.Fatalf("run 1 marks = %v, want [failed %s]", marks, hk("a"))
		}

		// New run past sticky TTL: probes suspect a twice with 0 run_retry notices, then switches to b.
		e.states.routes = map[kernel.BranchID]domain.RouteState{}
		e.spec.Run, e.spec.Admit = "run-2", "k2"
		e.sender.sent = nil
		e.sender.script["a"] = failing(5, 503, overloaded)
		var log noticeLog
		if reply, err := e.run(t, &log, true); err != nil || reply != "ok" {
			t.Fatalf("run 2: reply=%q err=%v", reply, err)
		}
		retries, fallbacks := log.snapshot()
		if len(retries) != 0 {
			t.Fatalf("silent probe emitted retries: %+v", retries)
		}
		if len(fallbacks) != 1 || fallbacks[0].From != ref("a") || fallbacks[0].To != ref("b") ||
			fallbacks[0].Reason != domain.ReasonRetriesExhausted || fallbacks[0].Err == nil {
			t.Fatalf("fallbacks = %+v", fallbacks)
		}
		if e.sender.count("a") != 2 || e.sender.count("b") != 1 {
			t.Fatalf("counts a=%d b=%d, want 2/1", e.sender.count("a"), e.sender.count("b"))
		}
	})

	t.Run("silent probe recovering on second attempt emits no notices and clears suspect", func(t *testing.T) {
		e := newBindEnv(t, "a", "b")
		e.states.seedFailure(domain.OwnerScope(owner), hk("a"), time.Now())
		e.sender.script["a"] = failing(1, 503, overloaded)
		var log noticeLog
		if reply, err := e.run(t, &log, true); err != nil || reply != "ok" {
			t.Fatalf("reply=%q err=%v", reply, err)
		}
		retries, fallbacks := log.snapshot()
		if len(retries) != 0 || len(fallbacks) != 0 {
			t.Fatalf("retries=%+v fallbacks=%+v, want none", retries, fallbacks)
		}
		if e.sender.count("a") != 2 || e.sender.count("b") != 0 {
			t.Fatalf("counts a=%d b=%d, want 2/0", e.sender.count("a"), e.sender.count("b"))
		}
		if _, stillSuspect := e.states.failing()[hk("a")]; stillSuspect {
			t.Fatalf("suspect mark was not cleared: %v", e.states.failing())
		}
	})

	t.Run("no healthy alternative or user-chosen channel still emits normal retries", func(t *testing.T) {
		for _, tc := range []struct {
			name   string
			chans  []domain.ChannelID
			chosen bool
		}{
			{"only channel suspect", []domain.ChannelID{"a"}, false},
			{"explicitly chosen suspect", []domain.ChannelID{"a", "b"}, true},
		} {
			t.Run(tc.name, func(t *testing.T) {
				e := newBindEnv(t, tc.chans...)
				e.states.seedFailure(domain.OwnerScope(owner), hk("a"), time.Now())
				if tc.chosen {
					e.spec.Admit = "k1"
					e.states.routes["b1"] = *(&domain.RouteState{Model: "m1", Run: "run-0", Channel: ref("b")}).Switched("k1", "a")
				}
				e.sender.script["a"] = failing(2, 503, overloaded)
				var log noticeLog
				if reply, err := e.run(t, &log, true); err != nil || reply != "ok" {
					t.Fatalf("reply=%q err=%v", reply, err)
				}
				retries, _ := log.snapshot()
				if len(retries) != 2 {
					t.Fatalf("retries = %d, want 2 visible retries", len(retries))
				}
			})
		}
	})

	t.Run("manual mode suspect probe suppresses retry notice then stops with channel_failed", func(t *testing.T) {
		e := newBindEnv(t, "a", "b")
		e.manual()
		e.states.seedFailure(domain.OwnerScope(owner), hk("a"), time.Now())
		e.sender.script["a"] = failing(5, 503, overloaded)
		var log noticeLog
		_, err := e.run(t, &log, true)
		var ce *CallError
		if !errors.As(err, &ce) || ce.Stop == nil || ce.Stop.Kind != domain.StopChannelFailed {
			t.Fatalf("err = %v, want StopChannelFailed", err)
		}
		retries, fallbacks := log.snapshot()
		if len(retries) != 0 || len(fallbacks) != 0 || e.sender.count("a") != 2 {
			t.Fatalf("retries=%+v fallbacks=%+v calls=%d", retries, fallbacks, e.sender.count("a"))
		}
	})
}
