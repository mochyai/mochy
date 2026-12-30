package app

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/mochyai/mochy/internal/egress"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/kernel/wallclock"
	"github.com/mochyai/mochy/internal/llm"
	"github.com/mochyai/mochy/internal/model/domain"
	"github.com/mochyai/mochy/internal/runevent"
	usageapp "github.com/mochyai/mochy/internal/usage/app"
	usagedomain "github.com/mochyai/mochy/internal/usage/domain"
)

func TestGroupIsOnePublicAttempt(t *testing.T) {
	for _, tc := range []struct {
		name                    string
		manual, exhaust, stream bool
	}{
		{"manual switches sources", true, false, true}, {"each exhausted pass costs one outer try", false, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newBindEnv(t, "own")
			e.routes.manual = tc.manual
			p := domain.DefaultRetryPolicy()
			p.MaxRetries = 1
			group := SystemChannel{ID: "public", Grant: new(100.0), Retry: &p, Models: []SystemListing{{Model: "m1", Upstream: "gpt-6.1-sol", Price: officialPrice}}}
			for _, id := range []string{"c", "d", "e"} {
				group.Sources = append(group.Sources, SystemChannel{ID: id, Format: domain.FormatOpenAI, BaseURL: "https://" + id + ".test", Key: kernel.NewSecret(id), Models: []SystemListing{{Model: "gpt-6.1-sol", Upstream: "private-" + id}}})
			}
			s, err := NewSystemChannels([]SystemChannel{group}, nil)
			if err != nil {
				t.Fatal(err)
			}
			ledger := newFakeLedger()
			e.router = NewRouter(e.routes, e.states, e.sender, e.chats, e.creds, e.images, ledger.log(), true, WithSystem(s), WithRetryPolicy(p), noBackoff)
			e.routes.order = []domain.ChannelID{"managed:public", "own"}
			view, err := e.router.Preview(t.Context(), owner, "m1", "", "")
			if err != nil || len(view.Hops) != 2 || view.Hops[0].Key != "managed:public" || view.Hops[0].Upstream != "m1" || len(view.Candidates) != 2 || view.Candidates[0].Format != "" {
				t.Fatalf("preview %+v %v", view, err)
			}
			route, _, _, _, _, err := e.router.resolve(t.Context(), owner, "m1", "", "", false)
			if err != nil {
				t.Fatal(err)
			}
			public := route.Candidates[0]
			leaf := public.Group.Candidates[0]
			if public.ModelKey != "m1" || leaf.ModelKey != "gpt-6.1-sol" || leaf.Family.Name != "gpt-6.1-sol" {
				t.Fatalf("public model %s, physical model %s, family %s", public.ModelKey, leaf.ModelKey, leaf.Family.Name)
			}
			keys := firstGroupSourceKeys(s)
			for i, key := range keys {
				if tc.exhaust || i == 0 {
					e.sender.script[key] = failing(12, 503, "hidden error")
				}
			}
			notices := new(noticeLog)
			if _, err = e.run(t, notices, tc.stream); err != nil {
				t.Fatal(err)
			}
			got := e.sender.channels()
			want := []string{keys[0], keys[0], keys[1]}
			if tc.exhaust {
				pass := []string{keys[0], keys[0], keys[1], keys[1], keys[2], keys[2]}
				want = append(append(slices.Clone(pass), pass...), "own")
			}
			if !slices.Equal(got, want) {
				t.Fatalf("requests %v, want %v", got, want)
			}
			if !tc.exhaust && (len(notices.retries) != 0 || len(notices.fallbacks) != 0) {
				t.Fatalf("inner notice exposed: %+v", notices)
			}
			for i, b := range ledger.begins() {
				a := b.Attribution
				if a.ChannelID == "own" {
					continue
				}
				if a.ChannelID != "managed:public" || a.UpstreamModel != "m1" || !a.Price.Equal(officialPrice.Usage()) || a.LogicalID == "" || a.SourceAttempt != i%6+1 {
					t.Fatalf("attempt %d: %+v", i, a)
				}
			}
		})
	}
}

func TestGroupAttemptLimits(t *testing.T) {
	for _, tc := range []struct {
		name   string
		limits domain.AttemptLimits
		stall  bool
	}{
		{"source waits for first frame", domain.AttemptLimits{FirstFrameTimeout: time.Second}, false},
		{"source stalls mid-stream", domain.AttemptLimits{IdleTimeout: time.Second}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				e := newBindEnv(t, "other")
				p := domain.RetryPolicy{AttemptLimits: tc.limits}
				list := []SystemListing{{Model: "m1"}}
				s, err := NewSystemChannels([]SystemChannel{{ID: "public", Models: list, Retry: &p, Sources: []SystemChannel{
					{ID: "s1", Format: domain.FormatOpenAI, BaseURL: "https://one.example", Key: kernel.NewSecret("one"), Models: list},
					{ID: "s2", Format: domain.FormatOpenAI, BaseURL: "https://two.example", Key: kernel.NewSecret("two"), Models: list},
				}}}, nil)
				if err != nil {
					t.Fatal(err)
				}
				keys := firstGroupSourceKeys(s)
				var chats ChatModels = e.chats
				if tc.stall {
					sc := newScriptedStreamChats()
					stall := []streamStep{
						{after: 100 * time.Millisecond, msg: &llm.Message{Role: llm.Assistant, Content: "partial"}},
						{after: time.Minute, msg: &llm.Message{Role: llm.Assistant, Content: "late"}},
					}
					sc.scripts["https://one.example"] = stall
					sc.scripts["https://two.example"] = stall
					chats = sc
				} else {
					for _, key := range keys {
						e.sender.script[key] = []reply{{hang: true}}
					}
				}
				e.router = NewRouter(e.routes, e.states, e.sender, chats, e.creds, e.images, e.usage.log(), true,
					WithSystem(s), WithRetryPolicy(domain.RetryPolicy{}), WithClock(wallclock.Clock{}))
				e.routes.order = []domain.ChannelID{"managed:public", "other"}
				got, err := runFailover(t, e, new(noticeLog), true)
				wantSends := []string{keys[0], keys[1], "other"}
				if err != nil || got != "ok" || !slices.Equal(e.sender.channels(), wantSends) {
					t.Fatalf("response %q, err %v, sends %v, want %v", got, err, e.sender.channels(), wantSends)
				}
			})
		})
	}
}

func TestLongHealthyStreamNotCutByTotalDuration(t *testing.T) {
	const chunks = 20
	const gap = 10 * time.Second
	steps := make([]streamStep, chunks)
	for i := range steps {
		steps[i] = streamStep{
			after: gap,
			msg:   &llm.Message{Role: llm.Assistant, Content: "x"},
		}
	}
	want := strings.Repeat("x", chunks)
	limits := domain.AttemptLimits{
		FirstFrameTimeout: 15 * time.Second,
		IdleTimeout:       15 * time.Second,
	}

	for _, tc := range []struct {
		name      string
		aggregate bool
	}{
		{"direct channel", false},
		{"aggregate channel", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				chats := newScriptedStreamChats()
				var e *bindEnv
				var wantSend string
				if tc.aggregate {
					e = newBindEnv(t, "other")
					list := []SystemListing{{Model: "m1"}}
					inner := domain.RetryPolicy{AttemptLimits: limits, MaxRetries: 2}
					s, err := NewSystemChannels([]SystemChannel{{ID: "public", Models: list, Retry: &inner, Sources: []SystemChannel{
						{ID: "s1", Format: domain.FormatOpenAI, BaseURL: "https://one.example", Key: kernel.NewSecret("one"), Models: list},
						{ID: "s2", Format: domain.FormatOpenAI, BaseURL: "https://two.example", Key: kernel.NewSecret("two"), Models: list},
					}}}, nil)
					if err != nil {
						t.Fatal(err)
					}
					chats.scripts["https://one.example"] = steps
					wantSend = firstGroupSourceKeys(s)[0]
					e.router = NewRouter(e.routes, e.states, e.sender, chats, e.creds, e.images, e.usage.log(), true,
						WithSystem(s), WithRetryPolicy(domain.RetryPolicy{AttemptLimits: limits, MaxRetries: 2}), noBackoff)
					e.routes.order = []domain.ChannelID{"managed:public", "other"}
				} else {
					e = newBindEnv(t, "a", "b")
					chats.scripts["a"] = steps
					wantSend = "a"
					e.router = NewRouter(e.routes, e.states, e.sender, chats, e.creds, e.images, e.usage.log(), true,
						WithRetryPolicy(domain.RetryPolicy{AttemptLimits: limits, MaxRetries: 2}), noBackoff)
				}
				e.setPolicy(domain.RoutingPolicy{
					SlowTTFT:          12 * time.Second,
					FirstFrameTimeout: 30 * time.Second,
				})

				start := time.Now()
				var notices noticeLog
				got, err := runFailover(t, e, &notices, true)
				elapsed := time.Since(start)
				retries, fallbacks := notices.snapshot()
				if err != nil || got != want || elapsed != chunks*gap {
					t.Fatalf("reply=%q err=%v elapsed=%v, want %d chars in %v", got, err, elapsed, chunks, chunks*gap)
				}
				if !slices.Equal(e.sender.channels(), []string{wantSend}) || len(retries) != 0 || len(fallbacks) != 0 || len(e.states.markLog()) != 0 {
					t.Fatalf("sends=%v retries=%+v fallbacks=%+v marks=%v", e.sender.channels(), retries, fallbacks, e.states.markLog())
				}
			})
		})
	}
}

func TestGroupResumeAndExplicitSwitch(t *testing.T) {
	for _, tc := range []struct {
		name                        string
		sameRun, upgrade, skipBegin bool
		want                        string
	}{
		{"takeover keeps selected source", true, false, false, "two"},
		{"manual new run starts inner chain from top", false, false, false, "one"},
		{"upgrade retains selected public channel", true, true, false, "one"},
		{"skip while opening usage exits public channel", true, false, true, "own"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newBindEnv(t, "own")
			e.routes.manual = true
			list := []SystemListing{{Model: "m1"}}
			ch := SystemChannel{ID: "public", Models: list}
			for _, id := range []string{"one", "two"} {
				ch.Sources = append(ch.Sources, SystemChannel{ID: id, Format: domain.FormatOpenAI, BaseURL: "https://" + id + ".example", Key: kernel.NewSecret(id), Models: list})
			}
			s, err := NewSystemChannels([]SystemChannel{ch}, nil)
			if err != nil {
				t.Fatal(err)
			}
			keys := firstGroupSourceKeys(s)
			st := domain.RouteState{Model: "m1", Channel: domain.ChannelRef{ID: "managed:public", Upstream: "m1"}, Run: "previous",
				Inner: &domain.InnerRoute{Model: "m1", LayerState: domain.LayerState{Channel: domain.ChannelRef{ID: domain.ChannelID(keys[1]), Upstream: "m1"}}}}
			if tc.sameRun {
				st.Run = e.spec.Run
			}
			if tc.upgrade {
				st.Channel.Upstream = "legacy-model"
				st.Inner = nil
			}
			e.states.routes[e.spec.Branch] = st
			e.routes.order = []domain.ChannelID{"own", "managed:public"}
			u := e.usage.log()
			if tc.skipBegin {
				u.Begin = beginFunc(func(ctx context.Context, b usageapp.BeginInput) error {
					if b.Attribution.ChannelID != "managed:public" {
						return nil
					}
					if err := e.router.SwitchNow(t.Context(), owner, e.spec.Branch, e.spec.Model, "managed:public", "own"); err != nil {
						return err
					}
					<-ctx.Done()
					return ctx.Err()
				})
			}
			e.router = NewRouter(e.routes, e.states, e.sender, e.chats, e.creds, e.images, u, true, WithSystem(s), noBackoff)
			got, err := e.run(t, new(noticeLog), true)
			if err != nil || got != "ok" {
				t.Fatalf("response %q: %v", got, err)
			}
			want := map[string]string{"one": keys[0], "two": keys[1], "own": "own"}[tc.want]
			if !slices.Equal(e.sender.channels(), []string{want}) {
				t.Fatalf("sent %v, want %s", e.sender.channels(), want)
			}
		})
	}
}

// The run's salvage retry counters on an aggregate channel and its source
// survive reclaiming a source. Only the round commit clears them.
func TestGroupKeepsSalvageCountersUntilTheRoundCommits(t *testing.T) {
	e := newBindEnv(t, "own")
	list := []SystemListing{{Model: "m1"}}
	ch := SystemChannel{ID: "public", Models: list}
	for _, id := range []string{"one", "two"} {
		ch.Sources = append(ch.Sources, SystemChannel{ID: id, Format: domain.FormatOpenAI, BaseURL: "https://" + id + ".example", Key: kernel.NewSecret(id), Models: list})
	}
	s, err := NewSystemChannels([]SystemChannel{ch}, nil)
	if err != nil {
		t.Fatal(err)
	}
	e.routes.order = []domain.ChannelID{"managed:public", "own"}
	e.router = NewRouter(e.routes, e.states, e.sender, e.chats, e.creds, e.images, e.usage.log(), true, WithSystem(s), noBackoff)
	route, _, _, _, _, err := e.router.resolve(t.Context(), owner, "m1", "", "", false)
	if err != nil {
		t.Fatal(err)
	}
	public := route.Candidates[0]
	e.states.routes[e.spec.Branch] = domain.RouteState{Model: "m1", Run: e.spec.Run, Channel: public.Ref(), Calls: 1,
		Inner: &domain.InnerRoute{Model: public.Group.Model, LayerState: domain.LayerState{Channel: public.Group.Candidates[0].Ref(), Calls: 1}}}
	// The same run reclaims a row whose saved admit key is absent.
	e.spec.Admit = "current"
	e.spec.AllowSalvage = true
	b, err := e.router.Bind(t.Context(), e.spec)
	if err != nil {
		t.Fatal(err)
	}
	defer b.Release()
	n := 0
	if got, err := agentRun(t, b, true, &n); err != nil || got != "ok" {
		t.Fatalf("response %q: %v", got, err)
	}
	if st := e.states.route(e.spec.Branch); e.states.saves != 1 || st.Admit != e.spec.Admit || st.Calls != 1 || st.Inner == nil || st.Inner.Calls != 1 {
		t.Fatalf("before the commit: %d writes, route %+v", e.states.saves, st)
	}
	clear := b.TakeRouteClear()
	if clear == nil || clear.Calls != 0 || clear.Inner == nil || clear.Inner.Calls != 0 || clear.Inner.Channel != public.Group.Candidates[0].Ref() {
		t.Fatalf("route clear %+v", clear)
	}
}

func TestGroupRetryRecordsSourceBeforeSendAndRefreshesHealth(t *testing.T) {
	e := newBindEnv(t)
	list := []SystemListing{{Model: "m1"}}
	ch := SystemChannel{ID: "public", Models: list, Retry: &domain.RetryPolicy{MaxRetries: 2, SuspectWindow: time.Hour}}
	for _, id := range []string{"a", "b"} {
		ch.Sources = append(ch.Sources, SystemChannel{ID: id, Format: domain.FormatOpenAI, BaseURL: "https://" + id + ".example", Key: kernel.NewSecret(id), Models: list})
	}
	s, err := NewSystemChannels([]SystemChannel{ch}, nil)
	if err != nil {
		t.Fatal(err)
	}
	keys := firstGroupSourceKeys(s)
	for _, k := range keys {
		e.sender.script[k] = failing(3, 503, "busy")
	}
	u := e.usage.log()
	n := 0
	var newer time.Time
	u.Begin = beginFunc(func(ctx context.Context, b usageapp.BeginInput) error {
		n++
		if n == 7 {
			st := e.states.route(e.spec.Branch)
			if st == nil || st.Inner == nil || string(st.Inner.Channel.ID) != keys[0] || len(st.Inner.Failed) != 0 {
				return fmt.Errorf("before sending the new pass, route = %+v", st)
			}
			newer = time.Now()
			return e.states.MarkFailed(ctx, domain.SystemScope(), keys[0]+"|m1", newer)
		}
		return nil
	})
	e.router = NewRouter(e.routes, e.states, e.sender, e.chats, e.creds, e.images, u, true, WithSystem(s), noBackoff)
	b, err := e.router.Bind(t.Context(), e.spec)
	if err != nil {
		t.Fatal(err)
	}
	defer b.Release()
	switches := 0
	if _, err = agentRun(t, b, false, &switches); err != nil {
		t.Fatal(err)
	}
	st := e.states.route(e.spec.Branch)
	if n != 7 || st.Inner == nil || string(st.Inner.Channel.ID) != keys[0] || len(st.Inner.Failed) != 0 || !e.states.failing()[keys[0]+"|m1"].Equal(newer) {
		t.Fatalf("served at attempt %d, route %+v, health %v", n, st, e.states.failing())
	}
	// Another round on the same bound model reads current health before retrying:
	// the suspect source gets fixed 2-request silent probing before switching to b.
	e.states.clearFailure(domain.SystemScope(), keys[1]+"|m1")
	e.sender.script[keys[0]] = failing(3, 503, "busy")
	if _, err = agentRun(t, b, false, &switches); err != nil {
		t.Fatal(err)
	}
	if got := e.sender.channels(); !slices.Equal(got, []string{keys[0], keys[0], keys[0], keys[1], keys[1], keys[1], keys[0], keys[0], keys[0], keys[1]}) {
		t.Fatalf("round sends = %v", got)
	}
}

func TestGroupAndPublicRetriesKeepSeparateSchedules(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		e := newBindEnv(t, "own")
		list := []SystemListing{{Model: "m1"}}
		inner := domain.RetryPolicy{MaxRetries: 1, InitialDelay: time.Second, MaxDelay: time.Second}
		outer := domain.RetryPolicy{MaxRetries: 2, InitialDelay: 3 * time.Second, MaxDelay: 6 * time.Second}
		s, err := NewSystemChannels([]SystemChannel{{ID: "public", Models: list, Retry: &inner, Sources: []SystemChannel{
			{ID: "a", Format: domain.FormatOpenAI, BaseURL: "https://a.example", Key: kernel.NewSecret("a"), Models: list},
			{ID: "b", Format: domain.FormatOpenAI, BaseURL: "https://b.example", Key: kernel.NewSecret("b"), Models: list},
		}}}, nil)
		if err != nil {
			t.Fatal(err)
		}
		keys := firstGroupSourceKeys(s)
		for _, key := range keys {
			e.sender.script[key] = failing(6, 503, "busy")
		}
		start := time.Now()
		var sends []time.Duration
		u := e.usage.log()
		u.Begin = beginFunc(func(context.Context, usageapp.BeginInput) error {
			sends = append(sends, time.Since(start))
			return nil
		})
		e.router = NewRouter(e.routes, e.states, e.sender, e.chats, e.creds, e.images, u, true, WithSystem(s), WithRetryPolicy(outer), WithClock(wallclock.Clock{}))
		e.routes.order = []domain.ChannelID{"managed:public", "own"}
		notices := new(noticeLog)
		if _, err = e.run(t, notices, false); err != nil {
			t.Fatal(err)
		}
		wantTimes := []time.Duration{0, 1, 1, 2, 5, 6, 6, 7, 13, 14, 14, 15, 15}
		for i := range wantTimes {
			wantTimes[i] *= time.Second
		}
		pass := []string{keys[0], keys[0], keys[1], keys[1]}
		wantChannels := append(slices.Repeat(pass, 3), "own")
		if !slices.Equal(sends, wantTimes) || !slices.Equal(e.sender.channels(), wantChannels) || len(notices.retries) != 0 {
			t.Fatalf("sends %v at %v, public retries %v", e.sender.channels(), sends, notices.retries)
		}
	})
}

func TestSourceErrorKeepsStreamStateAndHidesUpstreamStatus(t *testing.T) {
	for _, status := range []int{401, 429} {
		err := publicFailure(&CallError{Class: domain.FailUnavailable, Status: status, MidStream: true, Err: fmt.Errorf("private upstream details")}, domain.FailUnavailable)
		ce, ok := errors.AsType[*CallError](err)
		if !ok || ce.Status != 0 || !ce.MidStream || ce.Err.Error() != "deployment channel request failed" {
			t.Fatalf("public failure %+v", ce)
		}
	}
}

func TestSourceIDRequiredBeforeNamespacing(t *testing.T) {
	_, err := NewSystemChannels([]SystemChannel{{ID: "group", Sources: []SystemChannel{{Format: domain.FormatOpenAI, BaseURL: "https://a.example"}}}}, nil)
	if err == nil {
		t.Fatal("empty source ID accepted")
	}
}

func TestGroupManualSwitchBlamesPublicAndSourceAndProbesSilently(t *testing.T) {
	e := newBindEnv(t, "own")
	list := []SystemListing{{Model: "m1"}}
	inner := domain.RetryPolicy{MaxRetries: 4, SuspectWindow: time.Hour}
	outer := domain.RetryPolicy{MaxRetries: 4, SuspectWindow: time.Hour}
	ch := SystemChannel{ID: "public", Models: list, Retry: &inner}
	for _, id := range []string{"s1", "s2"} {
		ch.Sources = append(ch.Sources, SystemChannel{ID: id, Format: domain.FormatOpenAI, BaseURL: "https://" + id + ".example", Key: kernel.NewSecret(id), Models: list})
	}
	s, err := NewSystemChannels([]SystemChannel{ch}, nil)
	if err != nil {
		t.Fatal(err)
	}
	keys := firstGroupSourceKeys(s)
	e.router = NewRouter(e.routes, e.states, e.sender, e.chats, e.creds, e.images, e.usage.log(), true,
		WithSystem(s), WithRetryPolicy(outer), noBackoff)
	e.routes.order = []domain.ChannelID{"managed:public", "own"}

	// Run 1: user skips managed:public while s1 is retrying -> both public and s1 become suspect.
	e.sender.hung = make(chan string, 1)
	e.sender.script[keys[0]] = append(failing(1, 503, overloaded), reply{hang: true})
	go func() {
		<-e.sender.hung
		if err := e.router.SwitchNow(context.Background(), owner, e.spec.Branch, e.spec.Model, "managed:public", ""); err != nil {
			t.Error(err)
		}
	}()
	var log1 noticeLog
	if reply, err := e.run(t, &log1, true); err != nil || reply != "ok" {
		t.Fatalf("run 1: reply=%q err=%v", reply, err)
	}
	marks := e.states.markLog()
	if !slices.Contains(marks, "failed managed:public|m1") || !slices.Contains(marks, "failed "+keys[0]+"|m1") {
		t.Fatalf("run 1 marks = %v, want both public and active source blamed", marks)
	}

	// Run 2 (new run past sticky TTL): s1 probes silently with 2 requests (not 5),
	// s2 fails all 5; outer public is also under silent probe (2 passes, 0 run_retry),
	// then switches to healthy own with provider_fallback only.
	e.states.routes = map[kernel.BranchID]domain.RouteState{}
	e.spec.Run, e.spec.Admit = "run-2", "k2"
	e.sender.sent = nil
	e.sender.script[keys[0]] = failing(10, 503, "busy")
	e.sender.script[keys[1]] = failing(10, 503, "busy")
	var log2 noticeLog
	if reply, err := e.run(t, &log2, true); err != nil || reply != "ok" {
		t.Fatalf("run 2: reply=%q err=%v", reply, err)
	}
	retries, fallbacks := log2.snapshot()
	if len(retries) != 0 {
		t.Fatalf("silent probe emitted retries: %+v", retries)
	}
	if len(fallbacks) != 1 || fallbacks[0].From.ID != "managed:public" || fallbacks[0].To.ID != "own" {
		t.Fatalf("fallbacks = %+v", fallbacks)
	}
	// Pass 1: s1 (suspect -> 2), s2 (healthy -> 5). Pass 2: both suspect (no healthy source left -> 5 each).
	if got0, got1, gotOwn := e.sender.count(keys[0]), e.sender.count(keys[1]), e.sender.count("own"); got0 != 7 || got1 != 10 || gotOwn != 1 {
		t.Fatalf("run 2 counts s1=%d s2=%d own=%d, want 7/10/1", got0, got1, gotOwn)
	}
}

// Skipping an aggregate channel during a usage-store failure backoff on an
// inner source moves the call on without blaming either the public channel or
// the inner source.
func TestGroupSwitchNowDuringInfraBackoffDoesNotBlamePublicOrSource(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		e := newBindEnv(t, "own")
		list := []SystemListing{{Model: "m1"}}
		inner := domain.RetryPolicy{MaxRetries: 2, InitialDelay: time.Hour, MaxDelay: time.Hour, SuspectWindow: time.Hour}
		outer := domain.RetryPolicy{MaxRetries: 2, SuspectWindow: time.Hour}
		s, err := NewSystemChannels([]SystemChannel{{ID: "public", Models: list, Retry: &inner, Sources: []SystemChannel{
			{ID: "s1", Format: domain.FormatOpenAI, BaseURL: "https://s1.example", Key: kernel.NewSecret("s1"), Models: list},
			{ID: "s2", Format: domain.FormatOpenAI, BaseURL: "https://s2.example", Key: kernel.NewSecret("s2"), Models: list},
		}}}, nil)
		if err != nil {
			t.Fatal(err)
		}
		e.usage.beginErr = errors.New("db unavailable")
		e.usage.beginFailures = 1
		e.router = NewRouter(e.routes, e.states, e.sender, e.chats, e.creds, e.images, e.usage.log(), true,
			WithSystem(s), WithRetryPolicy(outer), WithClock(wallclock.Clock{}))
		e.routes.order = []domain.ChannelID{"managed:public", "own"}

		type result struct {
			reply string
			err   error
		}
		done := make(chan result, 1)
		var log noticeLog
		go func() {
			reply, err := e.run(t, &log, true)
			done <- result{reply: reply, err: err}
		}()
		synctest.Wait()
		if err := e.router.SwitchNow(t.Context(), owner, e.spec.Branch, e.spec.Model, "managed:public", ""); err != nil {
			t.Fatal(err)
		}
		res := <-done
		if res.err != nil || res.reply != "ok" {
			t.Fatalf("reply=%q err=%v", res.reply, res.err)
		}
		if !slices.Equal(e.sender.channels(), []string{"own"}) {
			t.Fatalf("sent = %v, want [own]", e.sender.channels())
		}
		if marks := e.states.markLog(); len(marks) != 0 {
			t.Fatalf("infra-backoff group switch must not blame public or source: marks = %v", marks)
		}
	})
}

// A manual switch that arrives in the transition after source s1 has been
// switched to untouched source s2 blames public (and s1 via its own exhaustion)
// without blaming untouched s2.
func TestGroupSwitchNowBetweenSourcesDoesNotBlameUntouchedNextSource(t *testing.T) {
	e := newBindEnv(t, "own")
	list := []SystemListing{{Model: "m1"}}
	inner := domain.RetryPolicy{MaxRetries: 0, SuspectWindow: time.Hour}
	outer := domain.RetryPolicy{MaxRetries: 2, SuspectWindow: time.Hour}
	s, err := NewSystemChannels([]SystemChannel{{ID: "public", Models: list, Retry: &inner, Sources: []SystemChannel{
		{ID: "s1", Format: domain.FormatOpenAI, BaseURL: "https://s1.example", Key: kernel.NewSecret("s1"), Models: list},
		{ID: "s2", Format: domain.FormatOpenAI, BaseURL: "https://s2.example", Key: kernel.NewSecret("s2"), Models: list},
	}}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	keys := firstGroupSourceKeys(s)
	e.sender.script[keys[0]] = failing(1, 503, "busy")
	e.router = NewRouter(e.routes, e.states, e.sender, e.chats, e.creds, e.images, e.usage.log(), true,
		WithSystem(s), WithRetryPolicy(outer), noBackoff)
	e.routes.order = []domain.ChannelID{"managed:public", "own"}

	switched := false
	e.states.onSave = func(st domain.RouteState) {
		if !switched && st.Inner != nil && string(st.Inner.Channel.ID) == keys[1] {
			switched = true
			if err := e.router.SwitchNow(context.Background(), owner, e.spec.Branch, e.spec.Model, "managed:public", ""); err != nil {
				t.Errorf("SwitchNow: %v", err)
			}
		}
	}

	var log noticeLog
	if reply, err := e.run(t, &log, true); err != nil || reply != "ok" {
		t.Fatalf("reply=%q err=%v", reply, err)
	}
	if !switched {
		t.Fatal("never hit s1->s2 transition save")
	}
	if !slices.Equal(e.sender.channels(), []string{keys[0], "own"}) {
		t.Fatalf("sent = %v, want [%s own]", e.sender.channels(), keys[0])
	}
	marks := e.states.markLog()
	if !slices.Contains(marks, "failed managed:public|m1") || !slices.Contains(marks, "failed "+keys[0]+"|m1") {
		t.Fatalf("marks = %v, want public and s1 blamed", marks)
	}
	if slices.Contains(marks, "failed "+keys[1]+"|m1") {
		t.Fatalf("untouched s2 must not be blamed: marks = %v", marks)
	}
}

type lockedBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *lockedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

func captureWarnLogs(t *testing.T) *lockedBuffer {
	t.Helper()
	buf := &lockedBuffer{}
	prev := slog.Default()
	prevOut, prevFlags := log.Writer(), log.Flags()
	slog.SetDefault(slog.New(slog.NewTextHandler(buf, &slog.HandlerOptions{Level: slog.LevelWarn})))
	t.Cleanup(func() {
		slog.SetDefault(prev)
		log.SetOutput(prevOut)
		log.SetFlags(prevFlags)
	})
	return buf
}

func logLines(logs, msg string) []string {
	var out []string
	want := fmt.Sprintf("msg=%q", msg)
	for line := range strings.SplitSeq(logs, "\n") {
		if strings.Contains(line, want) {
			out = append(out, line)
		}
	}
	return out
}

func assertPublicMasked(t *testing.T, label string, err error, wantClass domain.FailureClass, wantKind runevent.FailureKind, wantMidStream bool, forbidden ...string) {
	t.Helper()
	ce, ok := errors.AsType[*CallError](err)
	if !ok {
		t.Fatalf("%s: got %T (%v), want *CallError", label, err, err)
	}
	if ce.Status != 0 || ce.Class != wantClass || ce.Kind != wantKind || ce.MidStream != wantMidStream {
		t.Fatalf("%s: CallError = %+v, want status=0 class=%q kind=%q midStream=%v", label, ce, wantClass, wantKind, wantMidStream)
	}
	if ce.Err == nil || ce.Err.Error() != "deployment channel request failed" {
		t.Fatalf("%s: ce.Err = %v, want masked text", label, ce.Err)
	}
	text := err.Error()
	for _, secret := range forbidden {
		if strings.Contains(text, secret) {
			t.Fatalf("%s: public error %q leaked %q", label, text, secret)
		}
	}
}

func newLoggedGroupEnv(t *testing.T, inner, outer domain.RetryPolicy, sources []SystemChannel, userChans ...domain.ChannelID) (*bindEnv, []string) {
	t.Helper()
	e := newBindEnv(t, userChans...)
	s, err := NewSystemChannels([]SystemChannel{{
		ID:      "public",
		Models:  []SystemListing{{Model: "m1"}},
		Retry:   &inner,
		Sources: sources,
	}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	e.router = NewRouter(e.routes, e.states, e.sender, e.chats, e.creds, e.images, e.usage.log(), true,
		WithSystem(s), WithRetryPolicy(outer), noBackoff)
	order := append([]domain.ChannelID{"managed:public"}, userChans...)
	e.routes.order = order
	return e, firstGroupSourceKeys(s)
}

func TestGroupFailureLogsRealCauseAndMasksPublicErrors(t *testing.T) {
	sources := []SystemChannel{
		{ID: "s1", Format: domain.FormatOpenAI, BaseURL: "https://one.example", Key: kernel.NewSecret("k1"), Models: []SystemListing{{Model: "m1", Upstream: "private-s1"}}},
		{ID: "s2", Format: domain.FormatOpenAI, BaseURL: "https://two.example", Key: kernel.NewSecret("k2"), Models: []SystemListing{{Model: "m1", Upstream: "private-s2"}}},
	}
	forbidden := []string{"s1", "s2", "private-", "429", "503", "rate limit", "overloaded", "source:"}

	t.Run("outer retry and fallback keep notices masked while logging real causes", func(t *testing.T) {
		logs := captureWarnLogs(t)
		e, keys := newLoggedGroupEnv(t, domain.RetryPolicy{MaxRetries: 0}, domain.RetryPolicy{MaxRetries: 1}, sources, "own")
		e.states.routes[e.spec.Branch] = domain.RouteState{
			Model:   e.spec.Model,
			Run:     "run-warm",
			Channel: domain.ChannelRef{ID: "managed:public", Upstream: "m1"},
			WarmAt:  e.router.opts.Clock.Now(),
		}
		e.sender.script[keys[0]] = failing(4, 429, "rate limit exceeded")
		e.sender.script[keys[1]] = failing(4, 503, "upstream backend overloaded")

		notices := new(noticeLog)
		got, err := runFailover(t, e, notices, false)
		if err != nil || got != "ok" {
			t.Fatalf("reply=%q err=%v", got, err)
		}
		retries, fallbacks := notices.snapshot()
		if len(retries) != 1 {
			t.Fatalf("retries = %+v, want 1", retries)
		}
		assertPublicMasked(t, "retry", retries[0].Err, domain.FailUnavailable, "", false, forbidden...)
		if len(fallbacks) != 1 {
			t.Fatalf("fallbacks = %+v, want 1", fallbacks)
		}
		assertPublicMasked(t, "fallback", fallbacks[0].Err, domain.FailUnavailable, "", false, forbidden...)

		out := logs.String()
		srcLines := logLines(out, "model source failed")
		if len(srcLines) != 4 {
			t.Fatalf("model source failed lines = %d, want 4:\n%s", len(srcLines), out)
		}
		for i, line := range srcLines {
			if strings.Contains(line, "source=source:") {
				t.Fatalf("source line %d logged hashed id: %s", i, line)
			}
			wantSrc, wantUp, wantCause := "source=s1", "upstream=private-s1", "rate limit exceeded"
			if i%2 == 1 {
				wantSrc, wantUp, wantCause = "source=s2", "upstream=private-s2", "upstream backend overloaded"
			}
			for _, want := range []string{"channel=managed:public", wantSrc, wantUp, wantCause} {
				if !strings.Contains(line, want) {
					t.Fatalf("source line %d missing %q: %s", i, want, line)
				}
			}
		}

		callLines := logLines(out, "model call failed")
		if len(callLines) != 2 {
			t.Fatalf("model call failed lines = %d, want 2:\n%s", len(callLines), out)
		}
		for i, line := range callLines {
			for _, want := range []string{"channel=managed:public", "upstream=m1", "source=s2", "source_upstream=private-s2", "status 503", "upstream backend overloaded"} {
				if !strings.Contains(line, want) {
					t.Fatalf("call line %d missing %q: %s", i, want, line)
				}
			}
			if strings.Contains(line, "deployment channel request failed") {
				t.Fatalf("call line %d logged masked text: %s", i, line)
			}
		}
	})

	t.Run("terminal failure without fallback masks returned error and logs real cause", func(t *testing.T) {
		logs := captureWarnLogs(t)
		e, keys := newLoggedGroupEnv(t, domain.RetryPolicy{MaxRetries: 0}, domain.RetryPolicy{MaxRetries: 0}, sources)
		e.sender.script[keys[0]] = failing(2, 429, "rate limit exceeded")
		e.sender.script[keys[1]] = failing(2, 503, "upstream backend overloaded")

		_, err := runFailover(t, e, new(noticeLog), false)
		assertPublicMasked(t, "terminal", err, domain.FailUnavailable, "", false, forbidden...)
		ce, _ := errors.AsType[*CallError](err)
		if ce.Stop == nil || ce.Stop.Kind != domain.StopAllChannels {
			t.Fatalf("terminal Stop = %+v, want StopAllChannels", ce.Stop)
		}
		callLines := logLines(logs.String(), "model call failed")
		if len(callLines) != 1 || !strings.Contains(callLines[0], "status 503") || !strings.Contains(callLines[0], "upstream backend overloaded") ||
			!strings.Contains(callLines[0], "source=s2") || !strings.Contains(callLines[0], "source_upstream=private-s2") {
			t.Fatalf("call lines = %v", callLines)
		}
	})
}

func TestGroupFailureLogsRedactSourceKey(t *testing.T) {
	const secret = "sk-source-canary-secret"
	sources := []SystemChannel{
		{ID: "s1", Format: domain.FormatOpenAI, BaseURL: "https://one.example", Key: kernel.NewSecret(secret), Models: []SystemListing{{Model: "m1", Upstream: "private-s1"}}},
	}

	t.Run("pre-stream upstream error", func(t *testing.T) {
		logs := captureWarnLogs(t)
		e, keys := newLoggedGroupEnv(t, domain.RetryPolicy{MaxRetries: 0}, domain.RetryPolicy{MaxRetries: 0}, sources)
		e.sender.script[keys[0]] = failing(1, 500, "upstream rejected "+secret)

		_, err := runFailover(t, e, new(noticeLog), false)
		assertPublicMasked(t, "pre-stream", err, domain.FailUnavailable, "", false, secret, "500", "rejected")

		out := logs.String()
		if strings.Contains(out, secret) {
			t.Fatalf("logs leaked secret:\n%s", out)
		}
		for _, msg := range []string{"model source failed", "model call failed"} {
			lines := logLines(out, msg)
			if len(lines) != 1 || !strings.Contains(lines[0], "status 500") || !strings.Contains(lines[0], "upstream rejected [REDACTED]") {
				t.Fatalf("%s lines = %v", msg, lines)
			}
		}
	})

	t.Run("mid-stream failure preserves MidStream and redacts key", func(t *testing.T) {
		logs := captureWarnLogs(t)
		e, keys := newLoggedGroupEnv(t, domain.RetryPolicy{MaxRetries: 0}, domain.RetryPolicy{MaxRetries: 0}, sources)
		e.sender.script[keys[0]] = []reply{{status: 200, body: []string{"partial"}, tailErr: errors.New("stream broke with " + secret)}}

		_, err := runFailover(t, e, new(noticeLog), true)
		assertPublicMasked(t, "mid-stream", err, domain.FailUnavailable, "", true, secret, "stream broke")

		out := logs.String()
		if strings.Contains(out, secret) {
			t.Fatalf("logs leaked secret:\n%s", out)
		}
		for _, msg := range []string{"model source failed", "model call failed"} {
			lines := logLines(out, msg)
			if len(lines) != 1 || !strings.Contains(lines[0], "stream broke with [REDACTED]") {
				t.Fatalf("%s lines = %v", msg, lines)
			}
		}
	})

	t.Run("retryable search failure redacts echoed source key", func(t *testing.T) {
		logs := captureWarnLogs(t)
		searchSources := []SystemChannel{
			{ID: "s1", Format: domain.FormatAnthropic, BaseURL: "https://one.example", Key: kernel.NewSecret(secret), Models: []SystemListing{{Model: "m1", Upstream: "private-s1"}}},
		}
		e, _ := newLoggedGroupEnv(t, domain.RetryPolicy{MaxRetries: 0}, domain.RetryPolicy{MaxRetries: 0}, searchSources)
		e.spec.Search = &SearchRequest{}
		e.chats.found = &SearchFound{Failure: "unavailable, leaked " + secret, FailureClass: domain.FailUnavailable}

		_, err := runFailover(t, e, new(noticeLog), false)
		assertPublicMasked(t, "search", err, domain.FailUnavailable, "", false, secret, "leaked")

		out := logs.String()
		if strings.Contains(out, secret) {
			t.Fatalf("logs leaked secret:\n%s", out)
		}
		for _, msg := range []string{"model source failed", "model call failed"} {
			lines := logLines(out, msg)
			if len(lines) != 1 || !strings.Contains(lines[0], "unavailable, leaked [REDACTED]") {
				t.Fatalf("%s lines = %v", msg, lines)
			}
		}
	})
}

func TestGroupSpecialFailuresLogRealCauseAndMaskPublic(t *testing.T) {
	sources := []SystemChannel{
		{ID: "s1", Format: domain.FormatOpenAI, BaseURL: "https://one.example", Key: kernel.NewSecret("k1"), Models: []SystemListing{{Model: "m1", Upstream: "private-s1"}}},
		{ID: "s2", Format: domain.FormatOpenAI, BaseURL: "https://two.example", Key: kernel.NewSecret("k2"), Models: []SystemListing{{Model: "m1", Upstream: "private-s2"}}},
	}

	t.Run("credits exhausted logs real cause without source attribution", func(t *testing.T) {
		logs := captureWarnLogs(t)
		e, _ := newLoggedGroupEnv(t, domain.RetryPolicy{MaxRetries: 0}, domain.RetryPolicy{MaxRetries: 0}, sources)
		e.usage.beginErr = usagedomain.ErrCreditsExhausted

		_, err := runFailover(t, e, new(noticeLog), false)
		assertPublicMasked(t, "credits", err, domain.FailUnavailable, runevent.FailureCreditsExhausted, false, usagedomain.ErrCreditsExhausted.Error())

		out := logs.String()
		if srcLines := logLines(out, "model source failed"); len(srcLines) != 0 {
			t.Fatalf("unexpected source lines: %v", srcLines)
		}
		callLines := logLines(out, "model call failed")
		if len(callLines) != 1 || !strings.Contains(callLines[0], "channel=managed:public") ||
			!strings.Contains(callLines[0], usagedomain.ErrCreditsExhausted.Error()) ||
			strings.Contains(callLines[0], "source=") {
			t.Fatalf("call lines = %v", callLines)
		}
	})

	t.Run("context overflow logs channel and source while masking returned error", func(t *testing.T) {
		logs := captureWarnLogs(t)
		e, keys := newLoggedGroupEnv(t, domain.RetryPolicy{MaxRetries: 0}, domain.RetryPolicy{MaxRetries: 0}, sources)
		e.sender.script[keys[0]] = failing(1, 400, "context_length_exceeded: max 128000 tokens")

		_, err := runFailover(t, e, new(noticeLog), false)
		assertPublicMasked(t, "overflow", err, domain.FailContextOverflow, "", false, "context_length_exceeded", "400", "private-s1")

		out := logs.String()
		srcLines := logLines(out, "model source failed")
		if len(srcLines) != 1 || !strings.Contains(srcLines[0], "channel=managed:public") ||
			!strings.Contains(srcLines[0], "source=s1") || !strings.Contains(srcLines[0], "upstream=private-s1") ||
			!strings.Contains(srcLines[0], "context_length_exceeded") {
			t.Fatalf("source lines = %v", srcLines)
		}
		if callLines := logLines(out, "model call failed"); len(callLines) != 0 {
			t.Fatalf("unexpected call lines on inner End: %v", callLines)
		}
	})

	t.Run("source client setup failure logs readable source and masks public error", func(t *testing.T) {
		logs := captureWarnLogs(t)
		e, _ := newLoggedGroupEnv(t, domain.RetryPolicy{MaxRetries: 0}, domain.RetryPolicy{MaxRetries: 0}, sources[:1])
		e.chats.newErr = errors.New("bad endpoint config")

		_, err := runFailover(t, e, new(noticeLog), false)
		assertPublicMasked(t, "setup", err, domain.FailUnavailable, "", false, "bad endpoint config", "source:", "s1")

		out := logs.String()
		for _, msg := range []string{"model source failed", "model call failed"} {
			lines := logLines(out, msg)
			if len(lines) != 1 || !strings.Contains(lines[0], "source=s1") || !strings.Contains(lines[0], "bad endpoint config") ||
				strings.Contains(lines[0], "source=source:") {
				t.Fatalf("%s lines = %v", msg, lines)
			}
		}
	})

	t.Run("first-frame timeout after 200 headers logs status and source while external zeros status", func(t *testing.T) {
		logs := captureWarnLogs(t)
		synctest.Test(t, func(t *testing.T) {
			e, _ := newLoggedGroupEnv(t, domain.RetryPolicy{MaxRetries: 0}, domain.RetryPolicy{MaxRetries: 0}, sources, "own")
			e.setPolicy(domain.RoutingPolicy{FirstFrameTimeout: 25 * time.Second})
			chats := newScriptedStreamChats()
			chats.scripts["https://one.example"] = []streamStep{
				{after: time.Minute, msg: &llm.Message{Role: llm.Assistant, Content: "too-late"}},
			}
			e.router.models = chats

			notices := new(noticeLog)
			got, err := runFailover(t, e, notices, true)
			if err != nil || got != "ok" {
				t.Fatalf("reply=%q err=%v", got, err)
			}
			_, fallbacks := notices.snapshot()
			if len(fallbacks) != 1 || !errors.Is(fallbacks[0].Err, errFirstFrameTimeout) {
				t.Fatalf("fallbacks = %+v", fallbacks)
			}
			ce, ok := errors.AsType[*CallError](fallbacks[0].Err)
			if !ok || ce.Status != 0 || strings.Contains(fallbacks[0].Err.Error(), "status 200") {
				t.Fatalf("external fallback err = %+v", fallbacks[0].Err)
			}
			callLines := logLines(logs.String(), "model call failed")
			if len(callLines) != 1 {
				t.Fatalf("call lines = %v", callLines)
			}
			for _, want := range []string{"channel=managed:public", "upstream=m1", "source=s1", "source_upstream=private-s1", "status 200", errFirstFrameTimeout.Error()} {
				if !strings.Contains(callLines[0], want) {
					t.Fatalf("call line missing %q: %s", want, callLines[0])
				}
			}
		})
	})

	t.Run("auto slow-TTFT after 200 headers logs status and source while external zeros status", func(t *testing.T) {
		logs := captureWarnLogs(t)
		synctest.Test(t, func(t *testing.T) {
			e, _ := newLoggedGroupEnv(t, domain.RetryPolicy{MaxRetries: 0}, domain.RetryPolicy{MaxRetries: 0}, sources, "own")
			e.setPolicy(domain.RoutingPolicy{SlowTTFT: 15 * time.Second, SlowTTFTAuto: true, FirstFrameTimeout: 60 * time.Second})
			chats := newScriptedStreamChats()
			chats.scripts["https://one.example"] = []streamStep{
				{after: time.Minute, msg: &llm.Message{Role: llm.Assistant, Content: "too-late"}},
			}
			e.router.models = chats

			notices := new(noticeLog)
			got, err := runFailover(t, e, notices, true)
			if err != nil || got != "ok" {
				t.Fatalf("reply=%q err=%v", got, err)
			}
			_, fallbacks := notices.snapshot()
			if len(fallbacks) != 1 || !errors.Is(fallbacks[0].Err, errSlowTTFT) {
				t.Fatalf("fallbacks = %+v", fallbacks)
			}
			ce, ok := errors.AsType[*CallError](fallbacks[0].Err)
			if !ok || ce.Status != 0 {
				t.Fatalf("external fallback err = %+v", fallbacks[0].Err)
			}
			callLines := logLines(logs.String(), "model call failed")
			if len(callLines) != 1 || !strings.Contains(callLines[0], "source=s1") ||
				!strings.Contains(callLines[0], "status 200") || !strings.Contains(callLines[0], errSlowTTFT.Error()) {
				t.Fatalf("call lines = %v", callLines)
			}
		})
	})

	t.Run("first-frame timeout during retry backoff omits source attribution", func(t *testing.T) {
		logs := captureWarnLogs(t)
		synctest.Test(t, func(t *testing.T) {
			e, keys := newLoggedGroupEnv(t, domain.RetryPolicy{MaxRetries: 2}, domain.RetryPolicy{MaxRetries: 0}, sources, "own")
			e.router.opts.Backoff = func(int) time.Duration { return time.Minute }
			e.setPolicy(domain.RoutingPolicy{FirstFrameTimeout: 25 * time.Second})
			e.sender.script[keys[0]] = failing(2, 503, "first attempt busy")

			notices := new(noticeLog)
			got, err := runFailover(t, e, notices, true)
			if err != nil || got != "ok" {
				t.Fatalf("reply=%q err=%v", got, err)
			}
			_, fallbacks := notices.snapshot()
			if len(fallbacks) != 1 || fallbacks[0].Reason != domain.ReasonFirstFrameTimeout || !errors.Is(fallbacks[0].Err, errFirstFrameTimeout) {
				t.Fatalf("fallbacks = %+v", fallbacks)
			}
			callLines := logLines(logs.String(), "model call failed")
			if len(callLines) != 1 || !strings.Contains(callLines[0], "channel=managed:public") ||
				!strings.Contains(callLines[0], errFirstFrameTimeout.Error()) || strings.Contains(callLines[0], "source=") {
				t.Fatalf("call lines = %v", callLines)
			}
		})
	})

	t.Run("first-frame timeout during switch transition omits source attribution", func(t *testing.T) {
		logs := captureWarnLogs(t)
		synctest.Test(t, func(t *testing.T) {
			e, keys := newLoggedGroupEnv(t, domain.RetryPolicy{MaxRetries: 0}, domain.RetryPolicy{MaxRetries: 0}, sources, "own")
			e.setPolicy(domain.RoutingPolicy{FirstFrameTimeout: 20 * time.Second})
			sender := newCustomSender(e.sender)
			sender.handlers[keys[0]] = func(ctx context.Context, _ egress.Request) (*egress.Response, error) {
				if err := waitVirtual(ctx, 19*time.Second); err != nil {
					return nil, err
				}
				return &egress.Response{Status: 503, Body: func(yield func([]byte, error) bool) {
					yield([]byte("slow 503"), nil)
				}}, nil
			}
			u := e.usage.log()
			u.Finish = finishFunc(func(ctx context.Context, _ usageapp.FinishInput) error {
				return waitVirtual(ctx, 2*time.Second)
			})
			e.router.sender = sender
			e.router.usage = u

			notices := new(noticeLog)
			got, err := runFailover(t, e, notices, true)
			if err != nil || got != "ok" {
				t.Fatalf("reply=%q err=%v", got, err)
			}
			_, fallbacks := notices.snapshot()
			if len(fallbacks) != 1 || fallbacks[0].Reason != domain.ReasonFirstFrameTimeout || !errors.Is(fallbacks[0].Err, errFirstFrameTimeout) {
				t.Fatalf("fallbacks = %+v", fallbacks)
			}
			callLines := logLines(logs.String(), "model call failed")
			if len(callLines) != 1 || !strings.Contains(callLines[0], "channel=managed:public") ||
				!strings.Contains(callLines[0], errFirstFrameTimeout.Error()) || strings.Contains(callLines[0], "source=") {
				t.Fatalf("call lines = %v", callLines)
			}
		})
	})

	t.Run("skipped aggregate channel does not log model call failed or leak raw error", func(t *testing.T) {
		logs := captureWarnLogs(t)
		e, keys := newLoggedGroupEnv(t, domain.RetryPolicy{MaxRetries: 0}, domain.RetryPolicy{MaxRetries: 1}, sources[:1], "own")
		e.sender.hung = make(chan string, 1)
		e.sender.script[keys[0]] = []reply{{hang: true}}
		go func() {
			<-e.sender.hung
			if err := e.router.SwitchNow(context.Background(), owner, e.spec.Branch, e.spec.Model, "managed:public", ""); err != nil {
				t.Error(err)
			}
		}()
		notices := new(noticeLog)
		got, err := runFailover(t, e, notices, true)
		if err != nil || got != "ok" {
			t.Fatalf("reply=%q err=%v", got, err)
		}
		_, fallbacks := notices.snapshot()
		if len(fallbacks) != 1 || fallbacks[0].Reason != domain.ReasonSkipped || fallbacks[0].Err != nil {
			t.Fatalf("fallbacks = %+v", fallbacks)
		}
		if marks := e.states.markLog(); len(marks) != 0 {
			t.Fatalf("unfailed group changed health: %v", marks)
		}
		if callLines := logLines(logs.String(), "model call failed"); len(callLines) != 0 {
			t.Fatalf("unexpected call lines on skip: %v", callLines)
		}
	})

	for _, tc := range []struct {
		name        string
		response    reply
		blameSource bool
	}{
		{"source error", reply{status: 503}, true},
		{"public timeout", reply{hang: true}, false},
	} {
		t.Run("switch during settlement after "+tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				e, keys := newLoggedGroupEnv(t, domain.DefaultRetryPolicy(), domain.DefaultRetryPolicy(), sources, "own")
				e.setPolicy(domain.RoutingPolicy{FirstFrameTimeout: 25 * time.Second})
				e.sender.script[keys[0]] = []reply{tc.response}
				e.router.usage.Finish = finishFunc(func(ctx context.Context, in usageapp.FinishInput) error {
					if in.Failure != nil {
						if err := e.router.SwitchNow(t.Context(), owner, e.spec.Branch, e.spec.Model, "managed:public", ""); err != nil {
							t.Error(err)
						}
					}
					return e.usage.finish(ctx, in)
				})
				if reply, err := e.run(t, nil, true); err != nil || reply != "ok" {
					t.Fatalf("reply=%q err=%v", reply, err)
				}
				want := []string{"failed managed:public|m1"}
				if tc.blameSource {
					want = append(want, "failed "+keys[0]+"|private-s1")
				}
				if marks := e.states.markLog(); !slices.Equal(marks, want) {
					t.Fatalf("marks=%v, want %v", marks, want)
				}
			})
		})
	}

	t.Run("skipped aggregate channel after prior pass keeps masked lastErr without extra failure log", func(t *testing.T) {
		logs := captureWarnLogs(t)
		e, keys := newLoggedGroupEnv(t, domain.RetryPolicy{MaxRetries: 0}, domain.RetryPolicy{MaxRetries: 1}, sources[:1])
		e.sender.hung = make(chan string, 1)
		e.sender.script[keys[0]] = []reply{{status: 503, body: []string{"private backend failure"}}, {hang: true}}
		go func() {
			<-e.sender.hung
			if err := e.router.SwitchNow(context.Background(), owner, e.spec.Branch, e.spec.Model, "managed:public", ""); err != nil {
				t.Error(err)
			}
		}()
		_, err := runFailover(t, e, new(noticeLog), true)
		assertPublicMasked(t, "skipped terminal", err, domain.FailUnavailable, "", false, "503", "private backend failure", "s1")
		callLines := logLines(logs.String(), "model call failed")
		if len(callLines) != 1 || !strings.Contains(callLines[0], "private backend failure") {
			t.Fatalf("call lines = %v, want only the pass-1 failure logged", callLines)
		}
	})

	t.Run("direct deployment channel logs real error without source fields and keeps external behavior", func(t *testing.T) {
		logs := captureWarnLogs(t)
		e := newBindEnv(t)
		s, err := NewSystemChannels([]SystemChannel{{
			ID:      "direct",
			Format:  domain.FormatOpenAI,
			BaseURL: "https://direct.example",
			Key:     kernel.NewSecret("k-direct"),
			Models:  []SystemListing{{Model: "m1"}},
		}}, nil)
		if err != nil {
			t.Fatal(err)
		}
		e.router = NewRouter(e.routes, e.states, e.sender, e.chats, NewCredentials(e.creds, nil, s, nil), e.images, e.usage.log(), true,
			WithSystem(s), WithRetryPolicy(domain.RetryPolicy{MaxRetries: 0}), noBackoff)
		e.routes.order = []domain.ChannelID{"managed:direct"}
		e.sender.script["managed:direct"] = failing(1, 503, "direct upstream busy")

		_, err = runFailover(t, e, new(noticeLog), false)
		ce, ok := errors.AsType[*CallError](err)
		if !ok || ce.Status != 503 || !strings.Contains(ce.Error(), "direct upstream busy") {
			t.Fatalf("direct err = %v", err)
		}
		callLines := logLines(logs.String(), "model call failed")
		if len(callLines) != 1 || !strings.Contains(callLines[0], "channel=managed:direct") ||
			!strings.Contains(callLines[0], "status 503") || !strings.Contains(callLines[0], "direct upstream busy") ||
			strings.Contains(callLines[0], "source=") || strings.Contains(callLines[0], "source_upstream=") {
			t.Fatalf("call lines = %v", callLines)
		}
	})
}
