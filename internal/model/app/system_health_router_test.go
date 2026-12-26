package app

import (
	"context"
	"errors"
	"net/http"
	"testing"
	"time"

	einomodel "github.com/cloudwego/eino/components/model"
	"github.com/cloudwego/eino/schema"

	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/model/domain"
	"github.com/mochyai/mochy/internal/testkit/logicalclock"
	usagedomain "github.com/mochyai/mochy/internal/usage/domain"
)

type staticHealthSettingsRepo struct{ SettingsRepo }

func (staticHealthSettingsRepo) ChannelOrder(_ context.Context, _ kernel.OwnerID, system []string) ([]string, error) {
	return system, nil
}

func healthSnapshot(t *testing.T, sys *SystemChannels, chKey, modelKey string, clk kernel.Clock) OfficialModelHealth {
	t.Helper()
	chans, err := NewSettings(staticHealthSettingsRepo{}, WithSystem(sys), WithClock(clk)).OfficialChannels(t.Context(), owner)
	if err != nil {
		t.Fatal(err)
	}
	for _, ch := range chans {
		if ch.Key != chKey {
			continue
		}
		for _, m := range ch.ModelDetails {
			if m.ID == modelKey {
				return m.Health
			}
		}
	}
	t.Fatalf("healthSnapshot: (%q, %q) not present in OfficialChannels", chKey, modelKey)
	return OfficialModelHealth{}
}

type advancingChats struct {
	fakeChats
	clock       *logicalclock.Clock
	genAdvance  time.Duration
	ttftStep    time.Duration
	releaseTail <-chan struct{}
}

func (a *advancingChats) New(ctx context.Context, f domain.Format, cfg ModelConfig, rt http.RoundTripper) (einomodel.ToolCallingChatModel, error) {
	inner, err := a.fakeChats.New(ctx, f, cfg, rt)
	if err != nil {
		return nil, err
	}
	return &advancingClient{inner: inner, clock: a.clock, genAdvance: a.genAdvance, ttftStep: a.ttftStep, releaseTail: a.releaseTail}, nil
}

type advancingClient struct {
	inner       einomodel.ToolCallingChatModel
	clock       *logicalclock.Clock
	genAdvance  time.Duration
	ttftStep    time.Duration
	releaseTail <-chan struct{}
}

func (c *advancingClient) WithTools(tools []*schema.ToolInfo) (einomodel.ToolCallingChatModel, error) {
	w, err := c.inner.WithTools(tools)
	if err != nil {
		return nil, err
	}
	return &advancingClient{inner: w, clock: c.clock, genAdvance: c.genAdvance, ttftStep: c.ttftStep, releaseTail: c.releaseTail}, nil
}

func (c *advancingClient) Generate(ctx context.Context, input []*schema.Message, opts ...einomodel.Option) (*schema.Message, error) {
	if c.genAdvance > 0 {
		c.clock.AdvanceTo(c.clock.Now().Add(c.genAdvance))
	}
	return c.inner.Generate(ctx, input, opts...)
}

func (c *advancingClient) Stream(ctx context.Context, input []*schema.Message, opts ...einomodel.Option) (*schema.StreamReader[*schema.Message], error) {
	in, err := c.inner.Stream(ctx, input, opts...)
	if err != nil {
		return nil, err
	}
	out, w := schema.Pipe[*schema.Message](0)
	go func() {
		defer in.Close()
		defer w.Close()
		first := true
		for {
			m, rerr := in.Recv()
			if rerr != nil {
				if !errors.Is(rerr, context.Canceled) && rerr.Error() != "EOF" {
					w.Send(nil, rerr)
				}
				return
			}
			if first {
				if c.ttftStep > 0 {
					c.clock.AdvanceTo(c.clock.Now().Add(c.ttftStep))
				}
				first = false
			} else if c.releaseTail != nil {
				<-c.releaseTail
			}
			if w.Send(m, nil) {
				return
			}
		}
	}()
	return out, nil
}

func TestRouterTelemetryStreamAndGenerate(t *testing.T) {
	t.Parallel()
	t0 := time.Date(2026, 7, 1, 10, 0, 0, 0, time.UTC)
	clock := logicalclock.New(t0)

	e := newBindEnv(t)
	sys, err := NewSystemChannels([]SystemChannel{{
		ID: "official", Format: domain.FormatOpenAI, BaseURL: "https://official.test",
		Key: kernel.NewSecret("k"), Models: []SystemListing{{Model: "m1", Upstream: "up-m1"}},
	}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	releaseTail := make(chan struct{})
	chats := &advancingChats{clock: clock, genAdvance: 420 * time.Millisecond, ttftStep: 180 * time.Millisecond, releaseTail: releaseTail}
	e.router = NewRouter(e.routes, e.states, e.sender, chats, sys, e.images, e.usage.log(), true,
		WithSystem(sys), WithClock(clock), noBackoff)

	// Stream: TTFT is captured on first substantial chunk (180ms), not total stream duration (1080ms).
	e.sender.script["managed:official"] = []reply{{status: 200, body: []string{"hel", "lo"}}}
	b, err := e.router.Bind(t.Context(), e.spec)
	if err != nil {
		t.Fatal(err)
	}
	sr, err := b.Model.Stream(t.Context(), []*schema.Message{schema.UserMessage("hi")})
	if err != nil {
		t.Fatal(err)
	}
	// First chunk already observed in begin(); advance clock by 900ms before releasing the rest.
	if _, err := sr.Recv(); err != nil {
		t.Fatal(err)
	}
	clock.AdvanceTo(clock.Now().Add(900 * time.Millisecond))
	close(releaseTail)
	for {
		if _, err := sr.Recv(); err != nil {
			break
		}
	}
	sr.Close()
	b.Release()

	got := healthSnapshot(t, sys, "managed:official", "m1", clock)
	if got.Status != "healthy" || got.Total != 1 || got.Succeeded != 1 || got.Failed != 0 || got.MedianTTFTMs == nil || *got.MedianTTFTMs != 180 {
		t.Fatalf("after stream = %+v (median=%v), want 180ms", got, got.MedianTTFTMs)
	}

	// Generate: duration is 420ms; median of [180, 420] = 300ms.
	e.sender.script["managed:official"] = []reply{{status: 200, body: []string{"ok"}}}
	b, err = e.router.Bind(t.Context(), e.spec)
	if err != nil {
		t.Fatal(err)
	}
	var sw int
	if _, err := agentRun(t, b, false, &sw); err != nil {
		t.Fatal(err)
	}
	b.Release()

	got = healthSnapshot(t, sys, "managed:official", "m1", clock)
	if got.Status != "healthy" || got.Total != 2 || got.Succeeded != 2 || got.Failed != 0 || got.MedianTTFTMs == nil || *got.MedianTTFTMs != 300 {
		t.Fatalf("after generate = %+v (median=%v), want 300ms", got, got.MedianTTFTMs)
	}
}

func TestRouterTelemetryAggregateInnerFailoverAndOuterFailure(t *testing.T) {
	t.Parallel()
	t0 := time.Date(2026, 7, 1, 10, 0, 0, 0, time.UTC)
	clock := logicalclock.New(t0)

	e := newBindEnv(t, "own")
	p := domain.DefaultRetryPolicy()
	p.MaxRetries = 0
	group := SystemChannel{
		ID: "official", Retry: &p,
		Models: []SystemListing{
			{Model: "m1", Upstream: "inner-model", Price: Price{Input: 1.5, Output: 4.5}},
			{Model: "inner-model", Upstream: "inner-model"},
		},
		Sources: []SystemChannel{
			{ID: "s1", Format: domain.FormatOpenAI, BaseURL: "https://s1.test", Key: kernel.NewSecret("k1"), Models: []SystemListing{{Model: "inner-model", Upstream: "up-1"}}},
			{ID: "s2", Format: domain.FormatOpenAI, BaseURL: "https://s2.test", Key: kernel.NewSecret("k2"), Models: []SystemListing{{Model: "inner-model", Upstream: "up-2"}}},
		},
	}
	sys, err := NewSystemChannels([]SystemChannel{group}, nil)
	if err != nil {
		t.Fatal(err)
	}
	e.routes.order = []domain.ChannelID{"managed:official", "own"}
	e.router = NewRouter(e.routes, e.states, e.sender, e.chats, e.creds, e.images, e.usage.log(), true,
		WithSystem(sys), WithClock(clock), WithRetryPolicy(p), noBackoff)

	keys := firstGroupSourceKeys(sys)

	// Case 1: s1 fails 503, inner switches to s2 which succeeds => 0 failures, 1 success under (managed:official, m1).
	e.sender.script[keys[0]] = []reply{{status: 503, body: []string{"upstream down"}}}
	e.sender.script[keys[1]] = []reply{{status: 200, body: []string{"ok"}}}
	b, err := e.router.Bind(t.Context(), e.spec)
	if err != nil {
		t.Fatal(err)
	}
	var sw int
	if _, err := agentRun(t, b, true, &sw); err != nil {
		t.Fatal(err)
	}
	b.Release()

	got := healthSnapshot(t, sys, "managed:official", "m1", clock)
	if got.Status != "healthy" || got.Total != 1 || got.Succeeded != 1 || got.Failed != 0 {
		t.Fatalf("inner failover succeeded = %+v, want 1 success 0 failures", got)
	}
	// Must not record under inner model key or source channel key.
	if inner := healthSnapshot(t, sys, "managed:official", "inner-model", clock); inner.Total != 0 {
		t.Fatalf("unexpected inner model telemetry: %+v", inner)
	}

	// Case 2: both s1 and s2 fail 503, outer fails over to owner channel => 1 failure for managed:official, owner success ignored.
	e.sender.script[keys[0]] = []reply{{status: 503, body: []string{"down 1"}}}
	e.sender.script[keys[1]] = []reply{{status: 503, body: []string{"down 2"}}}
	e.sender.script["own"] = []reply{{status: 200, body: []string{"fallback ok"}}}
	b, err = e.router.Bind(t.Context(), e.spec)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := agentRun(t, b, false, &sw); err != nil {
		t.Fatal(err)
	}
	b.Release()

	got = healthSnapshot(t, sys, "managed:official", "m1", clock)
	if got.Status != "degraded" || got.Total != 2 || got.Succeeded != 1 || got.Failed != 1 {
		t.Fatalf("after outer failover = %+v, want 1 success 1 failure", got)
	}
	// inner-model remains untouched across outer failover, and owner channel "own"
	// is never promoted into OfficialChannels telemetry.
	if inner := healthSnapshot(t, sys, "managed:official", "inner-model", clock); inner.Total != 0 {
		t.Fatalf("unexpected inner model telemetry after outer failover: %+v", inner)
	}
	chans, err := NewSettings(staticHealthSettingsRepo{}, WithSystem(sys), WithClock(clock)).OfficialChannels(t.Context(), owner)
	if err != nil {
		t.Fatal(err)
	}
	for _, ch := range chans {
		if ch.Key == "own" {
			t.Fatalf("owner channel leaked into OfficialChannels: %+v", ch)
		}
	}
}

func TestRouterTelemetryFailureClassesAndExclusions(t *testing.T) {
	t.Parallel()
	t0 := time.Date(2026, 7, 1, 10, 0, 0, 0, time.UTC)

	t.Run("upstream failure classes recorded", func(t *testing.T) {
		for _, tc := range []struct {
			name   string
			status int
			body   string
		}{
			{"unavailable_503", 503, "service unavailable"},
			{"rate_limited_429", 429, "rate limit exceeded"},
			{"auth_401", 401, "invalid_api_key"},
			{"quota_402", 402, "insufficient_quota"},
		} {
			t.Run(tc.name, func(t *testing.T) {
				clock := logicalclock.New(t0)
				e := newBindEnv(t)
				p := domain.DefaultRetryPolicy()
				p.MaxRetries = 0
				sys, err := NewSystemChannels([]SystemChannel{{
					ID: "official", Format: domain.FormatOpenAI, BaseURL: "https://official.test",
					Key: kernel.NewSecret("k"), Models: []SystemListing{{Model: "m1"}},
				}}, nil)
				if err != nil {
					t.Fatal(err)
				}
				e.router = NewRouter(e.routes, e.states, e.sender, e.chats, sys, e.images, e.usage.log(), true,
					WithSystem(sys), WithClock(clock), WithRetryPolicy(p), noBackoff)
				e.sender.script["managed:official"] = []reply{{status: tc.status, body: []string{tc.body}}}
				b, err := e.router.Bind(t.Context(), e.spec)
				if err != nil {
					t.Fatal(err)
				}
				var sw int
				if _, err := agentRun(t, b, false, &sw); err == nil {
					t.Fatal("expected failure")
				}
				b.Release()
				got := healthSnapshot(t, sys, "managed:official", "m1", clock)
				if got.Total != 1 || got.Failed != 1 || got.Succeeded != 0 || got.Status != "degraded" {
					t.Fatalf("%s snapshot = %+v, want 1 failure", tc.name, got)
				}
			})
		}
	})

	t.Run("ignored failure classes not recorded", func(t *testing.T) {
		clock := logicalclock.New(t0)
		e := newBindEnv(t)
		p := domain.DefaultRetryPolicy()
		p.MaxRetries = 0
		sys, err := NewSystemChannels([]SystemChannel{{
			ID: "official", Format: domain.FormatOpenAI, BaseURL: "https://official.test",
			Key: kernel.NewSecret("k"), Models: []SystemListing{{Model: "m1"}},
		}}, nil)
		if err != nil {
			t.Fatal(err)
		}
		e.router = NewRouter(e.routes, e.states, e.sender, e.chats, sys, e.images, e.usage.log(), true,
			WithSystem(sys), WithClock(clock), WithRetryPolicy(p), noBackoff)

		// 1) FailBadRequest (400).
		e.sender.script["managed:official"] = []reply{{status: 400, body: []string{"bad request payload"}}}
		b, err := e.router.Bind(t.Context(), e.spec)
		if err != nil {
			t.Fatal(err)
		}
		var sw int
		if _, err := agentRun(t, b, false, &sw); err == nil {
			t.Fatal("expected 400 error")
		}
		b.Release()

		// 2) FailInterrupted (stream breaks after 200 head).
		e.sender.script["managed:official"] = []reply{{status: 200, body: []string{"partial"}}}
		e.chats.streamErr = errors.New("connection reset")
		b, err = e.router.Bind(t.Context(), e.spec)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := agentRun(t, b, true, &sw); err == nil {
			t.Fatal("expected stream error")
		}
		b.Release()
		e.chats.streamErr = nil

		// 3) FailCanceled (canceled context).
		e.sender.script["managed:official"] = []reply{{status: 200, body: []string{"ok"}}}
		b, err = e.router.Bind(t.Context(), e.spec)
		if err != nil {
			t.Fatal(err)
		}
		cctx, cancel := context.WithCancel(t.Context())
		cancel()
		if _, err := b.Model.Generate(cctx, []*schema.Message{schema.UserMessage("hi")}); err == nil {
			t.Fatal("expected cancel error")
		}
		b.Release()

		// 4) Owner credits exhausted (ReasonCreditsExhausted).
		e.usage.beginErr = usagedomain.ErrCreditsExhausted
		b, err = e.router.Bind(t.Context(), e.spec)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := agentRun(t, b, false, &sw); err == nil {
			t.Fatal("expected credits exhausted error")
		}
		b.Release()
		e.usage.beginErr = nil

		if got := healthSnapshot(t, sys, "managed:official", "m1", clock); got.Total != 0 || got.Status != "idle" {
			t.Fatalf("ignored failures should not record, got %+v", got)
		}
	})

	t.Run("aggregate bad request across all sources is not recorded", func(t *testing.T) {
		clock := logicalclock.New(t0)
		e := newBindEnv(t)
		p := domain.DefaultRetryPolicy()
		p.MaxRetries = 0
		group := SystemChannel{
			ID: "official", Retry: &p,
			Models: []SystemListing{{Model: "m1"}},
			Sources: []SystemChannel{
				{ID: "s1", Format: domain.FormatOpenAI, BaseURL: "https://s1.test", Key: kernel.NewSecret("k1"), Models: []SystemListing{{Model: "m1"}}},
				{ID: "s2", Format: domain.FormatOpenAI, BaseURL: "https://s2.test", Key: kernel.NewSecret("k2"), Models: []SystemListing{{Model: "m1"}}},
			},
		}
		sys, err := NewSystemChannels([]SystemChannel{group}, nil)
		if err != nil {
			t.Fatal(err)
		}
		e.router = NewRouter(e.routes, e.states, e.sender, e.chats, sys, e.images, e.usage.log(), true,
			WithSystem(sys), WithClock(clock), WithRetryPolicy(p), noBackoff)
		keys := firstGroupSourceKeys(sys)
		e.sender.script[keys[0]] = []reply{{status: 400, body: []string{"invalid parameter"}}}
		e.sender.script[keys[1]] = []reply{{status: 400, body: []string{"invalid parameter"}}}
		b, err := e.router.Bind(t.Context(), e.spec)
		if err != nil {
			t.Fatal(err)
		}
		var sw int
		if _, err := agentRun(t, b, false, &sw); err == nil {
			t.Fatal("expected error")
		}
		b.Release()
		if got := healthSnapshot(t, sys, "managed:official", "m1", clock); got.Total != 0 || got.Status != "idle" {
			t.Fatalf("aggregate 400 should not record, got %+v", got)
		}
	})
}
