package app

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"sync"
	"testing"
	"time"

	einomodel "github.com/cloudwego/eino/components/model"
	"github.com/cloudwego/eino/schema"

	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/model/domain"
	"github.com/mochyai/mochy/internal/testkit/logicalclock"
	usagedomain "github.com/mochyai/mochy/internal/usage/domain"
)

func TestSystemHealthNilAndZeroValueSafe(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 7, 1, 12, 0, 0, 0, time.UTC)
	ttft := int64(120)

	var nilSys *SystemChannels
	nilSys.RecordSuccess("managed:official", "m1", now, &ttft)
	nilSys.RecordFailure("managed:official", "m1", now)

	var zeroSys SystemChannels
	zeroSys.RecordSuccess("managed:official", "m1", now, &ttft)
	zeroSys.RecordFailure("managed:official", "m1", now)

	var nilHealth *systemHealth
	if got := nilHealth.Snapshot("managed:official", "m1", now); got.Status != "idle" || got.Total != 0 || got.MedianTTFTMs != nil {
		t.Fatalf("nil health snapshot = %+v, want idle", got)
	}
}

func TestSystemHealthIgnoresNonDeploymentChannel(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 7, 1, 12, 0, 0, 0, time.UTC)
	sys, err := NewSystemChannels([]SystemChannel{{
		ID: "official", Format: domain.FormatOpenAI, BaseURL: "https://official.test",
		Key: kernel.NewSecret("k"), Models: []SystemListing{{Model: "m1"}},
	}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	ttft := int64(250)
	sys.RecordSuccess("owner-chan", "m1", now, &ttft)
	sys.RecordFailure("owner-chan", "m1", now)
	if got := sys.health.Snapshot("owner-chan", "m1", now); got.Status != "idle" || got.Total != 0 {
		t.Fatalf("non-deployment channel recorded: %+v", got)
	}
}

func TestSystemHealthStatusThresholdsAndWindow(t *testing.T) {
	t.Parallel()
	t0 := time.Date(2026, 7, 1, 12, 0, 0, 0, time.UTC)
	newSys := func(t *testing.T) *SystemChannels {
		t.Helper()
		s, err := NewSystemChannels([]SystemChannel{{
			ID: "official", Format: domain.FormatOpenAI, BaseURL: "https://official.test",
			Key: kernel.NewSecret("k"), Models: []SystemListing{{Model: "m1"}},
		}}, nil)
		if err != nil {
			t.Fatal(err)
		}
		return s
	}

	t.Run("idle when empty or expired", func(t *testing.T) {
		s := newSys(t)
		if got := s.health.Snapshot("managed:official", "m1", t0); got.Status != "idle" || got.Total != 0 || got.MedianTTFTMs != nil {
			t.Fatalf("empty = %+v", got)
		}
		ms := int64(150)
		s.RecordSuccess("managed:official", "m1", t0, &ms)
		// Exactly 1 hour later is still inside [!at.Before(now.Add(-time.Hour))].
		if got := s.health.Snapshot("managed:official", "m1", t0.Add(time.Hour)); got.Status != "healthy" || got.Total != 1 {
			t.Fatalf("at boundary = %+v", got)
		}
		// 1ns past 1 hour expires the sample.
		if got := s.health.Snapshot("managed:official", "m1", t0.Add(time.Hour+time.Nanosecond)); got.Status != "idle" || got.Total != 0 || got.MedianTTFTMs != nil {
			t.Fatalf("past boundary = %+v", got)
		}
	})

	t.Run("single failure is degraded, two consecutive failures is unavailable", func(t *testing.T) {
		s := newSys(t)
		s.RecordFailure("managed:official", "m1", t0)
		got := s.health.Snapshot("managed:official", "m1", t0)
		if got.Status != "degraded" || got.Total != 1 || got.Failed != 1 || got.Succeeded != 0 || got.MedianTTFTMs != nil {
			t.Fatalf("one failure = %+v", got)
		}
		s.RecordFailure("managed:official", "m1", t0.Add(time.Second))
		got = s.health.Snapshot("managed:official", "m1", t0.Add(time.Second))
		if got.Status != "unavailable" || got.Total != 2 || got.Failed != 2 {
			t.Fatalf("two failures = %+v", got)
		}
	})

	t.Run("three trailing failures after successes is unavailable", func(t *testing.T) {
		s := newSys(t)
		for i := range 10 {
			ms := int64(100 + i*10)
			s.RecordSuccess("managed:official", "m1", t0.Add(time.Duration(i)*time.Second), &ms)
		}
		for i := range 3 {
			s.RecordFailure("managed:official", "m1", t0.Add(time.Duration(20+i)*time.Second))
		}
		got := s.health.Snapshot("managed:official", "m1", t0.Add(time.Minute))
		if got.Status != "unavailable" || got.Total != 13 || got.Succeeded != 10 || got.Failed != 3 {
			t.Fatalf("three trailing failures = %+v", got)
		}
	})

	t.Run("rate below 50 percent with at least 4 samples is unavailable", func(t *testing.T) {
		s := newSys(t)
		ms := int64(200)
		s.RecordSuccess("managed:official", "m1", t0, &ms)
		s.RecordFailure("managed:official", "m1", t0.Add(time.Second))
		s.RecordFailure("managed:official", "m1", t0.Add(2*time.Second))
		s.RecordFailure("managed:official", "m1", t0.Add(3*time.Second))
		s.RecordSuccess("managed:official", "m1", t0.Add(4*time.Second), &ms)
		got := s.health.Snapshot("managed:official", "m1", t0.Add(5*time.Second))
		if got.Status != "unavailable" || got.Total != 5 || got.Succeeded != 2 || got.Failed != 3 {
			t.Fatalf("rate < 0.5 = %+v", got)
		}
	})

	t.Run("degraded vs healthy at 95 percent and trailing failure", func(t *testing.T) {
		s := newSys(t)
		ms := int64(300)
		// 1 failure followed by 19 successes => rate = 0.95, last succeeded => healthy.
		s.RecordFailure("managed:official", "m1", t0)
		for i := range 19 {
			s.RecordSuccess("managed:official", "m1", t0.Add(time.Duration(i+1)*time.Second), &ms)
		}
		got := s.health.Snapshot("managed:official", "m1", t0.Add(time.Minute))
		if got.Status != "healthy" || got.Total != 20 || got.Succeeded != 19 || got.Failed != 1 {
			t.Fatalf("19/20 ending healthy = %+v", got)
		}

		// Trailing failure with high rate (>= 0.95) => degraded because !lastSucceeded.
		s2 := newSys(t)
		for i := range 20 {
			s2.RecordSuccess("managed:official", "m1", t0.Add(time.Duration(i)*time.Second), &ms)
		}
		s2.RecordFailure("managed:official", "m1", t0.Add(21*time.Second))
		got = s2.health.Snapshot("managed:official", "m1", t0.Add(time.Minute))
		if got.Status != "degraded" || got.Total != 21 || got.Succeeded != 20 || got.Failed != 1 {
			t.Fatalf("20/21 trailing failure = %+v", got)
		}
	})

	t.Run("ring capacity evicts oldest beyond 64 samples", func(t *testing.T) {
		s := newSys(t)
		for i := range 10 {
			s.RecordFailure("managed:official", "m1", t0.Add(time.Duration(i)*time.Second))
		}
		for i := range 64 {
			ms := int64(100 + i)
			s.RecordSuccess("managed:official", "m1", t0.Add(time.Duration(10+i)*time.Second), &ms)
		}
		got := s.health.Snapshot("managed:official", "m1", t0.Add(5*time.Minute))
		if got.Status != "healthy" || got.Total != 64 || got.Succeeded != 64 || got.Failed != 0 {
			t.Fatalf("ring overflow = %+v", got)
		}
	})

	t.Run("median TTFT odd even nil and clamped", func(t *testing.T) {
		s := newSys(t)
		neg := int64(-25)
		s.RecordSuccess("managed:official", "m1", t0, nil)
		if got := s.health.Snapshot("managed:official", "m1", t0); got.MedianTTFTMs != nil {
			t.Fatalf("nil ttft got %v", *got.MedianTTFTMs)
		}
		v1, v2, v3, v4 := int64(500), int64(100), int64(200), int64(900)
		s.RecordSuccess("managed:official", "m1", t0.Add(time.Second), &v1)
		s.RecordSuccess("managed:official", "m1", t0.Add(2*time.Second), &v2)
		s.RecordSuccess("managed:official", "m1", t0.Add(3*time.Second), &v3)
		got := s.health.Snapshot("managed:official", "m1", t0.Add(4*time.Second))
		if got.MedianTTFTMs == nil || *got.MedianTTFTMs != 200 {
			t.Fatalf("odd median = %+v, want 200", got.MedianTTFTMs)
		}
		s.RecordSuccess("managed:official", "m1", t0.Add(4*time.Second), &v4)
		got = s.health.Snapshot("managed:official", "m1", t0.Add(5*time.Second))
		if got.MedianTTFTMs == nil || *got.MedianTTFTMs != 350 {
			t.Fatalf("even median = %+v, want 350", got.MedianTTFTMs)
		}
		sNeg := newSys(t)
		sNeg.RecordSuccess("managed:official", "m1", t0, &neg)
		got = sNeg.health.Snapshot("managed:official", "m1", t0)
		if got.MedianTTFTMs == nil || *got.MedianTTFTMs != 0 {
			t.Fatalf("clamped negative ttft = %+v, want 0", got.MedianTTFTMs)
		}
	})
}

func TestSystemHealthConcurrentAccess(t *testing.T) {
	t.Parallel()
	t0 := time.Date(2026, 7, 1, 12, 0, 0, 0, time.UTC)
	sys, err := NewSystemChannels([]SystemChannel{{
		ID: "official", Format: domain.FormatOpenAI, BaseURL: "https://official.test",
		Key: kernel.NewSecret("k"), Models: []SystemListing{{Model: "m1"}},
	}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	for g := range 8 {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for i := range 100 {
				now := t0.Add(time.Duration(i) * time.Millisecond)
				if (id+i)%3 == 0 {
					sys.RecordFailure("managed:official", "m1", now)
				} else {
					ms := int64(50 + i)
					sys.RecordSuccess("managed:official", "m1", now, &ms)
				}
				_ = sys.health.Snapshot("managed:official", "m1", now)
			}
		}(g)
	}
	wg.Wait()
	got := sys.health.Snapshot("managed:official", "m1", t0.Add(time.Second))
	if got.Total != systemHealthCapacity {
		t.Fatalf("total = %d, want %d", got.Total, systemHealthCapacity)
	}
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

	got := sys.health.Snapshot("managed:official", "m1", clock.Now())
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

	got = sys.health.Snapshot("managed:official", "m1", clock.Now())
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
		Models: []SystemListing{{Model: "m1", Upstream: "inner-model", Price: Price{Input: 1.5, Output: 4.5}}},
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

	keys := sys.entries[0].group.sources.Keys()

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

	got := sys.health.Snapshot("managed:official", "m1", clock.Now())
	if got.Status != "healthy" || got.Total != 1 || got.Succeeded != 1 || got.Failed != 0 {
		t.Fatalf("inner failover succeeded = %+v, want 1 success 0 failures", got)
	}
	// Must not record under inner model key or source channel key.
	if inner := sys.health.Snapshot("managed:official", "inner-model", clock.Now()); inner.Total != 0 {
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

	got = sys.health.Snapshot("managed:official", "m1", clock.Now())
	if got.Status != "degraded" || got.Total != 2 || got.Succeeded != 1 || got.Failed != 1 {
		t.Fatalf("after outer failover = %+v, want 1 success 1 failure", got)
	}
	if ownHealth := sys.health.Snapshot("own", "m1", clock.Now()); ownHealth.Total != 0 {
		t.Fatalf("owner channel telemetry should be ignored: %+v", ownHealth)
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
				got := sys.health.Snapshot("managed:official", "m1", clock.Now())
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

		if got := sys.health.Snapshot("managed:official", "m1", clock.Now()); got.Total != 0 || got.Status != "idle" {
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
		keys := sys.entries[0].group.sources.Keys()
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
		if got := sys.health.Snapshot("managed:official", "m1", clock.Now()); got.Total != 0 || got.Status != "idle" {
			t.Fatalf("aggregate 400 should not record, got %+v", got)
		}
	})
}

func TestOfficialChannelsModelDetailsDeduplicationAndHealth(t *testing.T) {
	t.Parallel()
	t0 := time.Date(2026, 7, 1, 10, 0, 0, 0, time.UTC)
	sys, err := NewSystemChannels([]SystemChannel{{
		ID: "official", Name: "Official", Label: "Built-in",
		Format: domain.FormatOpenAI, BaseURL: "https://official.test", Key: kernel.NewSecret("k"),
		Models: []SystemListing{
			{Model: "m-alpha", Upstream: "up-alpha-1", Price: Price{Input: 1.25, Cached: 0.25, CacheWrite: 1.5, Output: 5.0}},
			{Model: "m-alpha", Upstream: "up-alpha-2", Price: Price{Input: 9.99, Output: 9.99}},
			{Model: "m-beta", Upstream: "up-beta", Price: Price{Input: 0.5, Cached: 0.1, Output: 2.0}},
		},
	}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	ttft := int64(210)
	sys.RecordSuccess("managed:official", "m-alpha", t0.Add(-5*time.Minute), &ttft)

	got := sys.officials(nil, t0)
	if len(got) != 1 {
		t.Fatalf("channels = %+v", got)
	}
	ch := got[0]
	if !slices.Equal(ch.Models, []string{"m-alpha", "m-alpha", "m-beta"}) {
		t.Fatalf("Models = %v, want preserved listing order", ch.Models)
	}
	if len(ch.ModelDetails) != 2 {
		t.Fatalf("ModelDetails len = %d, want 2: %+v", len(ch.ModelDetails), ch.ModelDetails)
	}
	d0, d1 := ch.ModelDetails[0], ch.ModelDetails[1]
	if d0.ID != "m-alpha" || d0.Price != (OfficialModelPrice{Input: 1.25, Cached: 0.25, CacheWrite: 1.5, Output: 5.0}) {
		t.Fatalf("first detail = %+v", d0)
	}
	if d0.Health.Status != "healthy" || d0.Health.Total != 1 || d0.Health.Succeeded != 1 || d0.Health.MedianTTFTMs == nil || *d0.Health.MedianTTFTMs != 210 {
		t.Fatalf("first health = %+v", d0.Health)
	}
	if d1.ID != "m-beta" || d1.Price != (OfficialModelPrice{Input: 0.5, Cached: 0.1, Output: 2.0}) || d1.Health.Status != "idle" || d1.Health.MedianTTFTMs != nil {
		t.Fatalf("second detail = %+v", d1)
	}
}

func TestSystemHealthHourlyBuckets(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 7, 2, 12, 30, 0, 0, time.UTC)
	sys, err := NewSystemChannels([]SystemChannel{{
		ID: "official", Format: domain.FormatOpenAI, BaseURL: "https://official.test",
		Key: kernel.NewSecret("k"), Models: []SystemListing{{Model: "m1"}},
	}}, nil)
	if err != nil {
		t.Fatal(err)
	}

	// Empty model omits buckets.
	if got := sys.health.Snapshot("managed:official", "m1", now); got.Buckets != nil {
		t.Fatalf("empty model buckets = %+v, want nil", got.Buckets)
	}

	// Stale sample older than 24h must not surface.
	sys.RecordSuccess("managed:official", "m1", now.Add(-25*time.Hour), nil)
	if got := sys.health.Snapshot("managed:official", "m1", now); got.Buckets != nil {
		t.Fatalf("25h old sample should not surface in 24h buckets: %+v", got.Buckets)
	}

	// Populate distinct hourly buckets inside [now-23h .. now]:
	// -23h (index 0): 19 successes + 1 failure (95%) -> healthy (aligned with rolling 95% threshold)
	for i := range 19 {
		sys.RecordSuccess("managed:official", "m1", now.Add(-23*time.Hour+time.Duration(i)*time.Second), nil)
	}
	sys.RecordFailure("managed:official", "m1", now.Add(-23*time.Hour+20*time.Second))
	// -5h (index 18): 2 successes + 1 failure (66.7%) -> degraded
	sys.RecordSuccess("managed:official", "m1", now.Add(-5*time.Hour), nil)
	sys.RecordSuccess("managed:official", "m1", now.Add(-5*time.Hour+time.Minute), nil)
	sys.RecordFailure("managed:official", "m1", now.Add(-5*time.Hour+2*time.Minute))
	// -2h (index 21): 2 failures -> unavailable
	sys.RecordFailure("managed:official", "m1", now.Add(-2*time.Hour))
	sys.RecordFailure("managed:official", "m1", now.Add(-2*time.Hour+time.Minute))
	// current hour (index 23): 1 success -> healthy
	ms := int64(240)
	sys.RecordSuccess("managed:official", "m1", now.Add(-5*time.Minute), &ms)

	got := sys.health.Snapshot("managed:official", "m1", now)
	if len(got.Buckets) != systemHealthBucketCount {
		t.Fatalf("len(Buckets) = %d, want %d", len(got.Buckets), systemHealthBucketCount)
	}
	if b := got.Buckets[0]; b.Status != "healthy" || b.Total != 20 || b.Succeeded != 19 || b.Failed != 1 {
		t.Fatalf("bucket[0] = %+v, want healthy 19/20", b)
	}
	if b := got.Buckets[1]; b.Status != "idle" || b.Total != 0 {
		t.Fatalf("bucket[1] = %+v, want idle", b)
	}
	if b := got.Buckets[18]; b.Status != "degraded" || b.Total != 3 || b.Succeeded != 2 || b.Failed != 1 {
		t.Fatalf("bucket[18] = %+v, want degraded 2/3", b)
	}
	if b := got.Buckets[21]; b.Status != "unavailable" || b.Total != 2 || b.Succeeded != 0 || b.Failed != 2 {
		t.Fatalf("bucket[21] = %+v, want unavailable 0/2", b)
	}
	if b := got.Buckets[23]; b.Status != "healthy" || b.Total != 1 || b.Succeeded != 1 || b.Failed != 0 {
		t.Fatalf("bucket[23] = %+v, want healthy 1/1", b)
	}

	// Advancing 24 hours evicts all previous slots.
	if later := sys.health.Snapshot("managed:official", "m1", now.Add(24*time.Hour)); later.Buckets != nil {
		t.Fatalf("after 24h idle buckets = %+v, want nil", later.Buckets)
	}
}
