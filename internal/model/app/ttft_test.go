package app

import (
	"context"
	"errors"
	"io"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	einomodel "github.com/cloudwego/eino/components/model"
	"github.com/cloudwego/eino/schema"

	"github.com/mochyai/mochy/internal/egress"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/model/domain"
	"github.com/mochyai/mochy/internal/runevent"
	usagedomain "github.com/mochyai/mochy/internal/usage/domain"
)

// waitVirtual blocks for d or until ctx ends, using a timer so synctest
// advances virtual time cleanly without time.Sleep.
func waitVirtual(ctx context.Context, d time.Duration) error {
	if d <= 0 {
		return ctx.Err()
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C:
		return nil
	case <-ctx.Done():
		return context.Cause(ctx)
	}
}

// customSender wraps fakeSender so specific channels can script virtual delays
// or custom cancellation errors (such as queued machine reconnect-grace timeouts).
type customSender struct {
	*fakeSender
	mu       sync.Mutex
	handlers map[string]func(ctx context.Context, r egress.Request) (*egress.Response, error)
}

func newCustomSender(base *fakeSender) *customSender {
	return &customSender{fakeSender: base, handlers: map[string]func(context.Context, egress.Request) (*egress.Response, error){}}
}

func (s *customSender) Send(ctx context.Context, t egress.Target, r egress.Request) (*egress.Response, error) {
	s.mu.Lock()
	fn := s.handlers[r.Attempt.ChannelID]
	s.mu.Unlock()
	if fn != nil {
		s.fakeSender.mu.Lock()
		s.fakeSender.sent = append(s.fakeSender.sent, r)
		s.fakeSender.mu.Unlock()
		return fn(ctx, r)
	}
	return s.fakeSender.Send(ctx, t, r)
}

type streamStep struct {
	after time.Duration
	msg   *schema.Message
	err   error
}

// scriptedStreamChats opens an HTTP 200 via rt (populating Observation as a
// real SSE stream does) and then emits scripted frames on virtual timers.
type scriptedStreamChats struct {
	fakeChats
	mu      sync.Mutex
	scripts map[string][]streamStep
	genWait map[string]time.Duration
}

func newScriptedStreamChats() *scriptedStreamChats {
	return &scriptedStreamChats{
		scripts: map[string][]streamStep{},
		genWait: map[string]time.Duration{},
	}
}

func (s *scriptedStreamChats) New(ctx context.Context, f domain.Format, cfg ModelConfig, rt http.RoundTripper) (
	einomodel.ToolCallingChatModel, error) {
	base, err := s.fakeChats.New(ctx, f, cfg, rt)
	if err != nil {
		return nil, err
	}
	ch := strings.SplitN(cfg.Origin, "/", 2)[0]
	s.mu.Lock()
	_, byOrigin := s.scripts[ch]
	_, byBase := s.scripts[cfg.BaseURL]
	s.mu.Unlock()
	if !byOrigin && byBase {
		ch = cfg.BaseURL
	}
	return &scriptedStreamClient{base: base.(*fakeClient), s: s, ch: ch}, nil
}

type scriptedStreamClient struct {
	base *fakeClient
	s    *scriptedStreamChats
	ch   string
}

func (c *scriptedStreamClient) WithTools(tools []*schema.ToolInfo) (einomodel.ToolCallingChatModel, error) {
	next, err := c.base.WithTools(tools)
	if err != nil {
		return nil, err
	}
	return &scriptedStreamClient{base: next.(*fakeClient), s: c.s, ch: c.ch}, nil
}

func (c *scriptedStreamClient) Generate(ctx context.Context, input []*schema.Message, opts ...einomodel.Option) (
	*schema.Message, error) {
	c.s.mu.Lock()
	d := c.s.genWait[c.ch]
	c.s.mu.Unlock()
	if err := waitVirtual(ctx, d); err != nil {
		return nil, err
	}
	return c.base.Generate(ctx, input, opts...)
}

func (c *scriptedStreamClient) Stream(ctx context.Context, input []*schema.Message, opts ...einomodel.Option) (
	*schema.StreamReader[*schema.Message], error) {
	c.s.mu.Lock()
	steps, ok := c.s.scripts[c.ch]
	c.s.mu.Unlock()
	if !ok {
		return c.base.Stream(ctx, input, opts...)
	}
	resp, err := c.base.do(ctx, input)
	if err != nil {
		return nil, err
	}
	out, w := schema.Pipe[*schema.Message](1)
	go func() {
		defer w.Close()
		defer resp.Body.Close()
		for _, st := range steps {
			if err := waitVirtual(ctx, st.after); err != nil {
				w.Send(nil, err)
				return
			}
			if st.err != nil {
				w.Send(nil, st.err)
				return
			}
			if w.Send(st.msg, nil) {
				return
			}
		}
	}()
	return out, nil
}

func (e *bindEnv) setPolicy(p domain.RoutingPolicy) {
	e.routes.mu.Lock()
	e.routes.policy = &p
	e.routes.mu.Unlock()
}

// runFailover drives Bound directly through Stream/Generate and its Failover
// hooks without adk.Runner's SetAutomaticClose finalizers (which would close
// synctest channels from runtime.runFinalizers outside the bubble).
func runFailover(t *testing.T, e *bindEnv, notices Notices, stream bool) (string, error) {
	t.Helper()
	e.spec.Notices = notices
	ctx := t.Context()
	b, err := e.router.Bind(ctx, e.spec)
	if err != nil {
		return "", err
	}
	defer b.Release()
	in := []*schema.Message{schema.UserMessage("hi")}
	var cur einomodel.BaseChatModel = b.Model
	for {
		if !stream {
			m, err := cur.Generate(ctx, in)
			if err == nil {
				return m.Content, nil
			}
			if !b.Failover.ShouldFailover(ctx, nil, err) {
				return "", err
			}
			next, _, ferr := b.Failover.GetFailoverModel(ctx, nil)
			if ferr != nil {
				return "", ferr
			}
			cur = next
			continue
		}
		sr, err := cur.Stream(ctx, in)
		if err == nil {
			var content strings.Builder
			for {
				m, rerr := sr.Recv()
				if errors.Is(rerr, io.EOF) {
					sr.Close()
					return content.String(), nil
				}
				if rerr != nil {
					sr.Close()
					err = rerr
					break
				}
				if m != nil {
					content.WriteString(m.Content)
				}
			}
		}
		if !b.Failover.ShouldFailover(ctx, nil, err) {
			return "", err
		}
		next, _, ferr := b.Failover.GetFailoverModel(ctx, nil)
		if ferr != nil {
			return "", ferr
		}
		cur = next
	}
}

// Manual slow-TTFT emits RetrySlowTTFT once when the threshold elapses without
// cancelling the attempt; when the first output token arrives later, the same
// channel completes cleanly with no fallback and no health mark.
func TestSlowTTFTManualNoticeAndFirstTokenRecovery(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		e := newBindEnv(t, "a", "b")
		e.setPolicy(domain.RoutingPolicy{
			SlowTTFT:          20 * time.Second,
			SlowTTFTAuto:      false,
			FirstFrameTimeout: 120 * time.Second,
		})
		chats := newScriptedStreamChats()
		chats.scripts["a"] = []streamStep{
			{after: 30 * time.Second, msg: &schema.Message{Role: schema.Assistant, Content: "late-hello"}},
		}
		e.router = NewRouter(e.routes, e.states, e.sender, chats, e.creds, e.images, e.usage.log(), true, noBackoff)

		start := time.Now()
		var noticeAt time.Duration
		log := &noticeLog{onRetry: func(r Retry) {
			if r.Reason == RetrySlowTTFT {
				noticeAt = time.Since(start)
			}
		}}
		got, err := runFailover(t, e, log, true)
		elapsed := time.Since(start)
		retries, fallbacks := log.snapshot()
		if err != nil || got != "late-hello" {
			t.Fatalf("reply=%q err=%v", got, err)
		}
		if noticeAt != 20*time.Second || elapsed != 30*time.Second {
			t.Fatalf("noticeAt=%v elapsed=%v, want 20s / 30s", noticeAt, elapsed)
		}
		if len(retries) != 1 || retries[0].Reason != RetrySlowTTFT || !retries[0].Switchable ||
			retries[0].Channel != ref("a") || retries[0].Delay != 20*time.Second {
			t.Fatalf("retries = %+v", retries)
		}
		if len(fallbacks) != 0 || len(e.states.markLog()) != 0 || !slices.Equal(e.sender.channels(), []string{"a"}) {
			t.Fatalf("fallbacks=%+v marks=%v sends=%v", fallbacks, e.states.markLog(), e.sender.channels())
		}
	})
}

// Clicking switch-now after a manual slow-TTFT notice cancels the slow attempt,
// moves to the next channel with ReasonSkipped, and leaves health unchanged.
func TestSlowTTFTManualNoticeUserSwitchPreservesHealth(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		e := newBindEnv(t, "a", "b")
		e.setPolicy(domain.RoutingPolicy{
			SlowTTFT:          20 * time.Second,
			SlowTTFTAuto:      false,
			FirstFrameTimeout: 120 * time.Second,
		})
		e.sender.script["a"] = []reply{{hang: true}}
		log := &noticeLog{onRetry: func(r Retry) {
			if r.Reason == RetrySlowTTFT {
				if err := e.router.SwitchNow(t.Context(), owner, e.spec.Branch, e.spec.Model, r.Channel.Key, ""); err != nil {
					t.Errorf("SwitchNow: %v", err)
				}
			}
		}}
		got, err := runFailover(t, e, log, true)
		retries, fallbacks := log.snapshot()
		if err != nil || got != "ok" || !slices.Equal(e.sender.channels(), []string{"a", "b"}) {
			t.Fatalf("reply=%q err=%v sends=%v", got, err, e.sender.channels())
		}
		if len(retries) != 1 || retries[0].Reason != RetrySlowTTFT || !retries[0].Switchable {
			t.Fatalf("retries = %+v", retries)
		}
		if len(fallbacks) != 1 || fallbacks[0].From != ref("a") || fallbacks[0].To != ref("b") ||
			fallbacks[0].Reason != domain.ReasonSkipped || fallbacks[0].Err != nil {
			t.Fatalf("fallbacks = %+v", fallbacks)
		}
		if marks := e.states.markLog(); len(marks) != 0 {
			t.Fatalf("slow first token alone changed health: %v", marks)
		}
	})
}

// Auto slow-TTFT cancels the hanging attempt at the threshold, switches to the
// next channel with ReasonSlowTTFT without retrying or blaming the slow channel,
// and works even for calls outside a branch.
func TestSlowTTFTAutoSwitchNoBlameAndWithoutBranch(t *testing.T) {
	t.Parallel()
	for _, branch := range []kernel.BranchID{"b1", ""} {
		name := "with branch"
		if branch == "" {
			name = "without branch"
		}
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				e := newBindEnv(t, "a", "b")
				e.spec.Branch = branch
				e.setPolicy(domain.RoutingPolicy{
					SlowTTFT:          20 * time.Second,
					SlowTTFTAuto:      true,
					FirstFrameTimeout: 120 * time.Second,
				})
				e.sender.script["a"] = []reply{{hang: true}}
				start := time.Now()
				var log noticeLog
				got, err := runFailover(t, e, &log, true)
				elapsed := time.Since(start)
				retries, fallbacks := log.snapshot()
				if err != nil || got != "ok" || elapsed != 20*time.Second {
					t.Fatalf("reply=%q err=%v elapsed=%v", got, err, elapsed)
				}
				if !slices.Equal(e.sender.channels(), []string{"a", "b"}) {
					t.Fatalf("sends = %v", e.sender.channels())
				}
				if len(retries) != 0 {
					t.Fatalf("retries = %+v, want none on auto-switch", retries)
				}
				if len(fallbacks) != 1 || fallbacks[0].From != ref("a") || fallbacks[0].To != ref("b") ||
					fallbacks[0].Reason != domain.ReasonSlowTTFT || !errors.Is(fallbacks[0].Err, errSlowTTFT) {
					t.Fatalf("fallbacks = %+v", fallbacks)
				}
				if marks := e.states.markLog(); len(marks) != 0 {
					t.Fatalf("marks = %v, want unblamed", marks)
				}
			})
		})
	}
}

// Auto slow-TTFT degrades to a non-cancelling RetrySlowTTFT notice when global
// manual switching is enabled or no alternative candidate remains.
func TestSlowTTFTAutoDegradesToNoticeWhenManualOrLastChannel(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name           string
		chans          []domain.ChannelID
		manual         bool
		wantSwitchable bool
	}{
		{"global manual mode", []domain.ChannelID{"a", "b"}, true, true},
		{"single channel", []domain.ChannelID{"a"}, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				e := newBindEnv(t, tc.chans...)
				if tc.manual {
					e.manual()
				}
				e.setPolicy(domain.RoutingPolicy{
					SlowTTFT:          20 * time.Second,
					SlowTTFTAuto:      true,
					FirstFrameTimeout: 120 * time.Second,
				})
				chats := newScriptedStreamChats()
				chats.scripts["a"] = []streamStep{
					{after: 30 * time.Second, msg: &schema.Message{Role: schema.Assistant, Content: "eventually"}},
				}
				e.router = NewRouter(e.routes, e.states, e.sender, chats, e.creds, e.images, e.usage.log(), true, noBackoff)

				var log noticeLog
				got, err := runFailover(t, e, &log, true)
				retries, fallbacks := log.snapshot()
				if err != nil || got != "eventually" || !slices.Equal(e.sender.channels(), []string{"a"}) {
					t.Fatalf("reply=%q err=%v sends=%v", got, err, e.sender.channels())
				}
				if len(retries) != 1 || retries[0].Reason != RetrySlowTTFT || retries[0].Switchable != tc.wantSwitchable {
					t.Fatalf("retries = %+v, want single RetrySlowTTFT switchable=%v", retries, tc.wantSwitchable)
				}
				if len(fallbacks) != 0 || len(e.states.markLog()) != 0 {
					t.Fatalf("fallbacks=%+v marks=%v", fallbacks, e.states.markLog())
				}
			})
		})
	}
}

// Leading empty heartbeats, usage frames, and metadata-only frames do not
// satisfy or reset the first-token timers; leading Extra/FinishReason frames
// replay before the first real output chunk, and leading usage is preserved
// both on success and when begin fails on timeout.
func TestLeadingHeartbeatsDoNotResetTTFTAndPreserveUsageAndMeta(t *testing.T) {
	t.Parallel()
	t.Run("heartbeats and leading meta replay before first output", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			e := newBindEnv(t, "a", "b")
			e.setPolicy(domain.RoutingPolicy{
				SlowTTFT:          20 * time.Second,
				SlowTTFTAuto:      false,
				FirstFrameTimeout: 120 * time.Second,
			})
			u := &usageInputs{}
			chats := newScriptedStreamChats()
			chats.scripts["a"] = []streamStep{
				{after: 5 * time.Second, msg: &schema.Message{Role: schema.Assistant}},
				{after: 5 * time.Second, msg: &schema.Message{Role: schema.Assistant,
					ResponseMeta: &schema.ResponseMeta{Usage: tokens(100, 60, 10, 0)}}},
				{after: 5 * time.Second, msg: &schema.Message{Role: schema.Assistant,
					Extra:        map[string]any{"lead_key": "keep"},
					ResponseMeta: &schema.ResponseMeta{Usage: tokens(100, 60, 10, 0)}}},
				{after: 5 * time.Second, msg: &schema.Message{Role: schema.Assistant}},
				{after: 5 * time.Second, msg: &schema.Message{Role: schema.Assistant, Content: "hello"}},
				{after: time.Second, msg: &schema.Message{Role: schema.Assistant,
					ResponseMeta: &schema.ResponseMeta{Usage: tokens(100, 60, 10, 8)}}},
			}
			e.router = NewRouter(e.routes, e.states, e.sender, chats, e.creds, e.images, u.log(), true, noBackoff)

			var log noticeLog
			e.spec.Notices = &log
			b, err := e.router.Bind(t.Context(), e.spec)
			if err != nil {
				t.Fatal(err)
			}
			defer b.Release()
			sr, err := b.Model.Stream(t.Context(), []*schema.Message{schema.UserMessage("hi")})
			if err != nil {
				t.Fatal(err)
			}
			defer sr.Close()

			var frames []*schema.Message
			for {
				m, err := sr.Recv()
				if errors.Is(err, io.EOF) {
					break
				}
				if err != nil {
					t.Fatal(err)
				}
				frames = append(frames, m)
			}
			retries, fallbacks := log.snapshot()
			if len(retries) != 1 || retries[0].Reason != RetrySlowTTFT || len(fallbacks) != 0 {
				t.Fatalf("retries=%+v fallbacks=%+v, want slow_ttft firing despite heartbeats", retries, fallbacks)
			}
			// Expect: leading Extra frame (without usage), content frame "hello",
			// trailing metadata frame (usage stripped), and final merged usage frame.
			if len(frames) != 4 {
				t.Fatalf("frames = %d (%+v), want 4", len(frames), frames)
			}
			if frames[0].Extra["lead_key"] != "keep" || (frames[0].ResponseMeta != nil && frames[0].ResponseMeta.Usage != nil) {
				t.Fatalf("lead frame = %+v", frames[0])
			}
			if frames[1].Content != "hello" {
				t.Fatalf("content frame = %+v", frames[1])
			}
			last := frames[len(frames)-1]
			if last.ResponseMeta == nil || last.ResponseMeta.Usage == nil ||
				last.ResponseMeta.Usage.PromptTokens != 100 || last.ResponseMeta.Usage.CompletionTokens != 8 {
				t.Fatalf("usage frame = %+v", last)
			}
			wantUsage := usagedomain.TokenUsage{Known: true, Input: 100, CachedInput: 60, CacheWrite: 10, Output: 8}
			if len(u.finishes) != 1 || u.finishes[0].Failure != nil || u.finishes[0].Usage != wantUsage {
				t.Fatalf("finishes = %+v, want %+v", u.finishes, wantUsage)
			}
		})
	})

	t.Run("heartbeats past redline preserve leading usage on failure", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			e := newBindEnv(t, "a", "b")
			e.setPolicy(domain.RoutingPolicy{
				SlowTTFT:          10 * time.Second,
				SlowTTFTAuto:      false,
				FirstFrameTimeout: 30 * time.Second,
			})
			u := &usageInputs{}
			chats := newScriptedStreamChats()
			steps := []streamStep{
				{after: time.Second, msg: &schema.Message{Role: schema.Assistant,
					ResponseMeta: &schema.ResponseMeta{Usage: tokens(250, 100, 20, 0)}}},
			}
			for range 10 {
				steps = append(steps, streamStep{after: 5 * time.Second, msg: &schema.Message{Role: schema.Assistant}})
			}
			chats.scripts["a"] = steps
			e.router = NewRouter(e.routes, e.states, e.sender, chats, e.creds, e.images, u.log(), true, noBackoff)

			var log noticeLog
			got, err := runFailover(t, e, &log, true)
			retries, fallbacks := log.snapshot()
			if err != nil || got != "ok" {
				t.Fatalf("reply=%q err=%v", got, err)
			}
			if len(retries) != 1 || retries[0].Reason != RetrySlowTTFT {
				t.Fatalf("retries = %+v", retries)
			}
			if len(fallbacks) != 1 || fallbacks[0].Reason != domain.ReasonFirstFrameTimeout {
				t.Fatalf("fallbacks = %+v", fallbacks)
			}
			wantPartial := usagedomain.TokenUsage{Known: true, Input: 250, CachedInput: 100, CacheWrite: 20}
			if len(u.finishes) != 2 || u.finishes[0].Failure == nil || u.finishes[0].Usage != wantPartial {
				t.Fatalf("finishes = %+v, want first failure with partial usage %+v", u.finishes, wantPartial)
			}
		})
	})

	t.Run("metadata-only EOF stream replays FinishReason and usage", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			e := newBindEnv(t, "a")
			chats := newScriptedStreamChats()
			chats.scripts["a"] = []streamStep{
				{after: time.Second, msg: &schema.Message{Role: schema.Assistant,
					ResponseMeta: &schema.ResponseMeta{FinishReason: "content_filter", Usage: tokens(40, 0, 0, 0)}}},
			}
			e.router = NewRouter(e.routes, e.states, e.sender, chats, e.creds, e.images, e.usage.log(), true, noBackoff)
			b, err := e.router.Bind(t.Context(), e.spec)
			if err != nil {
				t.Fatal(err)
			}
			defer b.Release()
			sr, err := b.Model.Stream(t.Context(), []*schema.Message{schema.UserMessage("hi")})
			if err != nil {
				t.Fatal(err)
			}
			defer sr.Close()
			var gotFinish string
			var gotUsage *schema.TokenUsage
			for {
				m, err := sr.Recv()
				if errors.Is(err, io.EOF) {
					break
				}
				if err != nil {
					t.Fatal(err)
				}
				if m.ResponseMeta != nil && m.ResponseMeta.FinishReason != "" {
					gotFinish = m.ResponseMeta.FinishReason
				}
				if m.ResponseMeta != nil && m.ResponseMeta.Usage != nil {
					gotUsage = m.ResponseMeta.Usage
				}
			}
			if gotFinish != "content_filter" || gotUsage == nil || gotUsage.PromptTokens != 40 {
				t.Fatalf("finish=%q usage=%+v", gotFinish, gotUsage)
			}
		})
	})
}

// First-frame timeout redline skips retries and blames the hanging channel in
// both automatic mode (switching to the next channel) and manual mode (stopping
// with StopChannelFailed), or stops with StopAllChannels when no channel is left.
func TestFirstFrameTimeoutRedlineBlamesChannel(t *testing.T) {
	t.Parallel()
	t.Run("automatic switches and blames", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			e := newBindEnv(t, "a", "b")
			e.setPolicy(domain.RoutingPolicy{
				SlowTTFT:          20 * time.Second,
				SlowTTFTAuto:      false,
				FirstFrameTimeout: 120 * time.Second,
			})
			e.sender.script["a"] = []reply{{hang: true}}
			start := time.Now()
			var log noticeLog
			got, err := runFailover(t, e, &log, true)
			elapsed := time.Since(start)
			retries, fallbacks := log.snapshot()
			if err != nil || got != "ok" || elapsed != 120*time.Second {
				t.Fatalf("reply=%q err=%v elapsed=%v", got, err, elapsed)
			}
			if !slices.Equal(e.sender.channels(), []string{"a", "b"}) {
				t.Fatalf("sends = %v, want single attempt on a then b", e.sender.channels())
			}
			if len(retries) != 1 || retries[0].Reason != RetrySlowTTFT {
				t.Fatalf("retries = %+v", retries)
			}
			if len(fallbacks) != 1 || fallbacks[0].From != ref("a") || fallbacks[0].To != ref("b") ||
				fallbacks[0].Reason != domain.ReasonFirstFrameTimeout || !errors.Is(fallbacks[0].Err, errFirstFrameTimeout) {
				t.Fatalf("fallbacks = %+v", fallbacks)
			}
			if marks := e.states.markLog(); !slices.Equal(marks, []string{"failed a|up-a"}) {
				t.Fatalf("marks = %v, want blame on a", marks)
			}
		})
	})

	t.Run("manual stops with StopChannelFailed and blames", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			e := newBindEnv(t, "a", "b")
			e.manual()
			e.setPolicy(domain.RoutingPolicy{
				SlowTTFT:          20 * time.Second,
				SlowTTFTAuto:      true,
				FirstFrameTimeout: 120 * time.Second,
			})
			e.sender.script["a"] = []reply{{hang: true}}
			var log noticeLog
			_, err := runFailover(t, e, &log, true)
			var ce *CallError
			if !errors.As(err, &ce) || !errors.Is(err, errFirstFrameTimeout) || ce.Stop == nil ||
				ce.Stop.Kind != domain.StopChannelFailed || ce.Stop.Channel != ref("a") {
				t.Fatalf("err = %v (%+v)", err, ce)
			}
			if !slices.Equal(e.sender.channels(), []string{"a"}) {
				t.Fatalf("sends = %v", e.sender.channels())
			}
			if marks := e.states.markLog(); !slices.Equal(marks, []string{"failed a|up-a"}) {
				t.Fatalf("marks = %v, want blame on a", marks)
			}
		})
	})

	t.Run("last channel stops with StopAllChannels and blames", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			e := newBindEnv(t, "a")
			e.setPolicy(domain.RoutingPolicy{
				SlowTTFT:          0,
				FirstFrameTimeout: 60 * time.Second,
			})
			e.sender.script["a"] = []reply{{hang: true}}
			_, err := runFailover(t, e, nil, true)
			var ce *CallError
			if !errors.As(err, &ce) || !errors.Is(err, errFirstFrameTimeout) || ce.Stop == nil ||
				ce.Stop.Kind != domain.StopAllChannels {
				t.Fatalf("err = %v (%+v)", err, ce)
			}
			if marks := e.states.markLog(); !slices.Equal(marks, []string{"failed a|up-a"}) {
				t.Fatalf("marks = %v", marks)
			}
		})
	})
}

// A hard first-frame timeout while a computer is still in reconnect grace
// (never dispatched: egress returns KindNotReady ReasonMachineOffline) gives up
// immediately without blaming the channel and skips sibling channels on the
// same computer. By contrast, a dispatched upstream hang through that computer
// blames the channel and tries the sibling next.
func TestReconnectGraceHardTimeoutVsDispatchedUpstreamHang(t *testing.T) {
	t.Parallel()
	t.Run("queued reconnect grace timeout is path failure unblamed with SentFrom", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			e := newBindEnv(t, "a", "a2", "b")
			e.onMachine("m1", "a", "a2")
			e.setPolicy(domain.RoutingPolicy{
				SlowTTFT:          20 * time.Second,
				SlowTTFTAuto:      false,
				FirstFrameTimeout: 60 * time.Second,
			})
			sender := newCustomSender(e.sender)
			sender.handlers["a"] = func(ctx context.Context, _ egress.Request) (*egress.Response, error) {
				<-ctx.Done()
				return nil, &egress.Error{Kind: egress.KindNotReady, MaybeSent: false, Reason: egress.ReasonMachineOffline}
			}
			e.router = NewRouter(e.routes, e.states, sender, e.chats, e.creds, e.images, e.usage.log(), true, noBackoff)

			var log noticeLog
			got, err := runFailover(t, e, &log, true)
			_, fallbacks := log.snapshot()
			if err != nil || got != "ok" {
				t.Fatalf("reply=%q err=%v", got, err)
			}
			// Single try on a, skipped sibling a2 on m1, served by server channel b.
			if !slices.Equal(e.sender.channels(), []string{"a", "b"}) {
				t.Fatalf("sends = %v, want [a b]", e.sender.channels())
			}
			if len(fallbacks) != 1 || fallbacks[0].From != ref("a") || fallbacks[0].To != ref("b") ||
				fallbacks[0].Reason != domain.ReasonMachineUnavailable {
				t.Fatalf("fallbacks = %+v", fallbacks)
			}
			if marks := e.states.markLog(); len(marks) != 0 {
				t.Fatalf("marks = %v, want no blame for reconnect-grace timeout", marks)
			}
		})
	})

	t.Run("dispatched upstream hang blames channel and tries sibling", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			e := newBindEnv(t, "a", "a2", "b")
			e.onMachine("m1", "a", "a2")
			e.setPolicy(domain.RoutingPolicy{
				SlowTTFT:          20 * time.Second,
				SlowTTFTAuto:      false,
				FirstFrameTimeout: 60 * time.Second,
			})
			e.sender.script["a"] = []reply{{hang: true}}

			var log noticeLog
			got, err := runFailover(t, e, &log, true)
			_, fallbacks := log.snapshot()
			if err != nil || got != "ok" {
				t.Fatalf("reply=%q err=%v", got, err)
			}
			if !slices.Equal(e.sender.channels(), []string{"a", "a2"}) {
				t.Fatalf("sends = %v, want [a a2]", e.sender.channels())
			}
			if len(fallbacks) != 1 || fallbacks[0].From != ref("a") || fallbacks[0].To != ref("a2") ||
				fallbacks[0].Reason != domain.ReasonFirstFrameTimeout {
				t.Fatalf("fallbacks = %+v", fallbacks)
			}
			if marks := e.states.markLog(); !slices.Equal(marks, []string{"failed a|up-a"}) {
				t.Fatalf("marks = %v, want blame on a", marks)
			}
		})
	})
}

// A real user stop (parent ctx cancel) is never masked as slow_ttft,
// first_frame_timeout, or a machine path failure.
func TestUserCancelNotMaskedByTTFTOrRedline(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		e := newBindEnv(t, "a", "b")
		e.onMachine("m1", "a")
		e.setPolicy(domain.RoutingPolicy{
			SlowTTFT:          20 * time.Second,
			SlowTTFTAuto:      true,
			FirstFrameTimeout: 60 * time.Second,
		})
		sender := newCustomSender(e.sender)
		var sawTimeoutCause error
		sender.handlers["a"] = func(ctx context.Context, _ egress.Request) (*egress.Response, error) {
			<-ctx.Done()
			if ptr := egress.ObservationFrom(ctx).TimeoutCause(); ptr != nil {
				if c := ptr.Load(); c != nil {
					sawTimeoutCause = *c
				}
			}
			// Even if the relay reports Path=true/Sent=false on cancel, parent ctx wins.
			return nil, &egress.Error{Kind: egress.KindNotReady, MaybeSent: false, Reason: egress.ReasonMachineOffline}
		}
		e.router = NewRouter(e.routes, e.states, sender, e.chats, e.creds, e.images, e.usage.log(), true, noBackoff)

		var log noticeLog
		e.spec.Notices = &log
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		b, err := e.router.Bind(ctx, e.spec)
		if err != nil {
			t.Fatal(err)
		}
		defer b.Release()

		done := make(chan error, 1)
		go func() {
			_, err := b.Model.Stream(ctx, []*schema.Message{schema.UserMessage("hi")})
			done <- err
		}()
		if err := waitVirtual(t.Context(), 10*time.Second); err != nil {
			t.Fatal(err)
		}
		cancel()
		err = <-done
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("err = %v, want context.Canceled", err)
		}
		if _, ok := errors.AsType[*CallError](err); ok {
			t.Fatalf("cancel surfaced as CallError: %v", err)
		}
		if b.Failover.ShouldFailover(ctx, nil, err) {
			t.Fatal("cancelled call must not failover")
		}
		if marks := e.states.markLog(); len(marks) != 0 {
			t.Fatalf("marks = %v", marks)
		}
		if sawTimeoutCause != nil {
			t.Fatalf("user cancel must not set TimeoutCause, got %v", sawTimeoutCause)
		}
	})
}

// A non-streamed text call waits for its full response and does not attach
// slow-TTFT notices or the user first-frame timeout redline.
func TestTextGenerateDoesNotAttachSlowTTFTOrUserRedline(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		e := newBindEnv(t, "a", "b")
		e.setPolicy(domain.RoutingPolicy{
			SlowTTFT:          5 * time.Second,
			SlowTTFTAuto:      true,
			FirstFrameTimeout: 10 * time.Second,
		})
		chats := newScriptedStreamChats()
		chats.genWait["a"] = 30 * time.Second
		e.router = NewRouter(e.routes, e.states, e.sender, chats, e.creds, e.images, e.usage.log(), true, noBackoff)

		var log noticeLog
		got, err := runFailover(t, e, &log, false)
		retries, fallbacks := log.snapshot()
		if err != nil || got != "ok" || !slices.Equal(e.sender.channels(), []string{"a"}) {
			t.Fatalf("reply=%q err=%v sends=%v", got, err, e.sender.channels())
		}
		if len(retries) != 0 || len(fallbacks) != 0 || len(e.states.markLog()) != 0 {
			t.Fatalf("retries=%+v fallbacks=%+v marks=%v", retries, fallbacks, e.states.markLog())
		}
	})
}

// Aggregate channels anchor outer slow-TTFT and hard-timeout timers to
// c.innerStarted (fresh per pass), fire slow-TTFT at most once across inner
// sources, and exit c.inner when the outer policy fires.
func TestAggregateChannelTTFTAnchoredToInnerStarted(t *testing.T) {
	t.Parallel()
	newGroupEnv := func(t *testing.T, innerPolicy domain.RetryPolicy, order []domain.ChannelID, chans ...domain.ChannelID) (*bindEnv, []string) {
		t.Helper()
		e := newBindEnv(t, chans...)
		list := []SystemListing{{Model: "m1"}}
		s, err := NewSystemChannels([]SystemChannel{{
			ID:     "public",
			Models: list,
			Retry:  &innerPolicy,
			Sources: []SystemChannel{
				{ID: "s1", Format: domain.FormatOpenAI, BaseURL: "https://one.example", Key: kernel.NewSecret("one"), Models: list},
				{ID: "s2", Format: domain.FormatOpenAI, BaseURL: "https://two.example", Key: kernel.NewSecret("two"), Models: list},
			},
		}}, nil)
		if err != nil {
			t.Fatal(err)
		}
		e.router = NewRouter(e.routes, e.states, e.sender, e.chats, e.creds, e.images, e.usage.log(), true, WithSystem(s), noBackoff)
		e.routes.order = order
		return e, s.entries[0].group.sources.Keys()
	}

	t.Run("fallback into aggregate channel starts with fresh pass budget", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			e, _ := newGroupEnv(t, domain.RetryPolicy{}, []domain.ChannelID{"a", "managed:public"}, "a")
			e.setPolicy(domain.RoutingPolicy{
				SlowTTFT:          20 * time.Second,
				SlowTTFTAuto:      false,
				FirstFrameTimeout: 30 * time.Second,
			})
			// Channel a spends 30s and times out; then managed:public must still get its own 20s/30s budget.
			e.sender.script["a"] = []reply{{hang: true}}
			chats := newScriptedStreamChats()
			chats.scripts["https://one.example"] = []streamStep{
				{after: 25 * time.Second, msg: &schema.Message{Role: schema.Assistant, Content: "from-group"}},
			}
			e.router.models = chats

			start := time.Now()
			var log noticeLog
			got, err := runFailover(t, e, &log, true)
			elapsed := time.Since(start)
			retries, fallbacks := log.snapshot()
			if err != nil || got != "from-group" || elapsed != 55*time.Second {
				t.Fatalf("reply=%q err=%v elapsed=%v, want from-group at 55s", got, err, elapsed)
			}
			// One slow_ttft on a (at 20s) and one slow_ttft on managed:public (at 50s).
			if len(retries) != 2 || retries[0].Channel != ref("a") || retries[1].Channel.ID != "managed:public" {
				t.Fatalf("retries = %+v", retries)
			}
			if len(fallbacks) != 1 || fallbacks[0].Reason != domain.ReasonFirstFrameTimeout {
				t.Fatalf("fallbacks = %+v", fallbacks)
			}
		})
	})

	t.Run("outer slow notice fires once and outer redline caps total inner sources", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			inner := domain.RetryPolicy{
				AttemptLimits: domain.AttemptLimits{FirstFrameTimeout: 15 * time.Second},
				MaxRetries:    0,
			}
			e, keys := newGroupEnv(t, inner, []domain.ChannelID{"managed:public", "own"}, "own")
			e.setPolicy(domain.RoutingPolicy{
				SlowTTFT:          20 * time.Second,
				SlowTTFTAuto:      false,
				FirstFrameTimeout: 25 * time.Second,
			})
			e.sender.script[keys[0]] = []reply{{hang: true}}
			e.sender.script[keys[1]] = []reply{{hang: true}}

			start := time.Now()
			var log noticeLog
			got, err := runFailover(t, e, &log, true)
			elapsed := time.Since(start)
			retries, fallbacks := log.snapshot()
			if err != nil || got != "ok" || elapsed != 25*time.Second {
				t.Fatalf("reply=%q err=%v elapsed=%v, want ok at 25s", got, err, elapsed)
			}
			// s1 hit inner 15s timeout -> s2 hit outer 20s slow notice then outer 25s redline -> own served.
			if !slices.Equal(e.sender.channels(), []string{keys[0], keys[1], "own"}) {
				t.Fatalf("sends = %v", e.sender.channels())
			}
			if len(retries) != 1 || retries[0].Reason != RetrySlowTTFT || retries[0].Channel.ID != "managed:public" {
				t.Fatalf("retries = %+v", retries)
			}
			if len(fallbacks) != 1 || fallbacks[0].From.ID != "managed:public" || fallbacks[0].To != ref("own") ||
				fallbacks[0].Reason != domain.ReasonFirstFrameTimeout || !errors.Is(fallbacks[0].Err, errFirstFrameTimeout) {
				t.Fatalf("fallbacks = %+v", fallbacks)
			}
			// s1 was blamed by its inner timeout; outer redline blamed managed:public (not s2).
			if marks := e.states.markLog(); !slices.Contains(marks, "failed managed:public|m1") || slices.Contains(marks, "failed "+keys[1]+"|m1") {
				t.Fatalf("marks = %v", marks)
			}
		})
	})

	t.Run("outer auto slow-TTFT exits inner chain without blaming", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			e, keys := newGroupEnv(t, domain.RetryPolicy{}, []domain.ChannelID{"managed:public", "own"}, "own")
			e.setPolicy(domain.RoutingPolicy{
				SlowTTFT:          20 * time.Second,
				SlowTTFTAuto:      true,
				FirstFrameTimeout: 120 * time.Second,
			})
			e.sender.script[keys[0]] = []reply{{hang: true}}

			start := time.Now()
			var log noticeLog
			got, err := runFailover(t, e, &log, true)
			elapsed := time.Since(start)
			retries, fallbacks := log.snapshot()
			if err != nil || got != "ok" || elapsed != 20*time.Second {
				t.Fatalf("reply=%q err=%v elapsed=%v", got, err, elapsed)
			}
			if !slices.Equal(e.sender.channels(), []string{keys[0], "own"}) {
				t.Fatalf("sends = %v", e.sender.channels())
			}
			if len(retries) != 0 || len(fallbacks) != 1 || fallbacks[0].Reason != domain.ReasonSlowTTFT {
				t.Fatalf("retries=%+v fallbacks=%+v", retries, fallbacks)
			}
			if marks := e.states.markLog(); len(marks) != 0 {
				t.Fatalf("marks = %v, want no blame", marks)
			}
		})
	})

	t.Run("inner retry backoff capped by outer redline and emits slow notice once", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			inner := domain.RetryPolicy{MaxRetries: 2}
			e, keys := newGroupEnv(t, inner, []domain.ChannelID{"managed:public", "own"}, "own")
			e.router.opts.backoff = func(int) time.Duration { return 60 * time.Second }
			e.setPolicy(domain.RoutingPolicy{
				SlowTTFT:          15 * time.Second,
				SlowTTFTAuto:      false,
				FirstFrameTimeout: 25 * time.Second,
			})
			e.sender.script[keys[0]] = failing(2, 503, overloaded)

			start := time.Now()
			var noticeAt time.Duration
			log := &noticeLog{onRetry: func(r Retry) {
				if r.Reason == RetrySlowTTFT {
					noticeAt = time.Since(start)
				}
			}}
			got, err := runFailover(t, e, log, true)
			elapsed := time.Since(start)
			retries, fallbacks := log.snapshot()
			if err != nil || got != "ok" || elapsed != 25*time.Second || noticeAt != 15*time.Second {
				t.Fatalf("reply=%q err=%v elapsed=%v noticeAt=%v, want ok at 25s (notice 15s)", got, err, elapsed, noticeAt)
			}
			// Inner backoff never finished to send a second request to s1.
			if !slices.Equal(e.sender.channels(), []string{keys[0], "own"}) {
				t.Fatalf("sends = %v, want [%s own]", e.sender.channels(), keys[0])
			}
			if len(retries) != 1 || retries[0].Reason != RetrySlowTTFT || retries[0].Channel.ID != "managed:public" {
				t.Fatalf("retries = %+v", retries)
			}
			if len(fallbacks) != 1 || fallbacks[0].From.ID != "managed:public" || fallbacks[0].To != ref("own") ||
				fallbacks[0].Reason != domain.ReasonFirstFrameTimeout || !errors.Is(fallbacks[0].Err, errFirstFrameTimeout) {
				t.Fatalf("fallbacks = %+v", fallbacks)
			}
			if marks := e.states.markLog(); !slices.Equal(marks, []string{"failed managed:public|m1"}) {
				t.Fatalf("marks = %v, want blame on managed:public only", marks)
			}
		})
	})

	t.Run("outer auto slow-TTFT cancels inner retry backoff without blame", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			inner := domain.RetryPolicy{MaxRetries: 2}
			e, keys := newGroupEnv(t, inner, []domain.ChannelID{"managed:public", "own"}, "own")
			e.router.opts.backoff = func(int) time.Duration { return 60 * time.Second }
			e.setPolicy(domain.RoutingPolicy{
				SlowTTFT:          15 * time.Second,
				SlowTTFTAuto:      true,
				FirstFrameTimeout: 60 * time.Second,
			})
			e.sender.script[keys[0]] = failing(2, 503, overloaded)

			start := time.Now()
			var log noticeLog
			got, err := runFailover(t, e, &log, true)
			elapsed := time.Since(start)
			retries, fallbacks := log.snapshot()
			if err != nil || got != "ok" || elapsed != 15*time.Second {
				t.Fatalf("reply=%q err=%v elapsed=%v, want ok at 15s", got, err, elapsed)
			}
			if !slices.Equal(e.sender.channels(), []string{keys[0], "own"}) {
				t.Fatalf("sends = %v, want [%s own]", e.sender.channels(), keys[0])
			}
			if len(retries) != 0 || len(fallbacks) != 1 || fallbacks[0].From.ID != "managed:public" ||
				fallbacks[0].To != ref("own") || fallbacks[0].Reason != domain.ReasonSlowTTFT ||
				!errors.Is(fallbacks[0].Err, errSlowTTFT) {
				t.Fatalf("retries=%+v fallbacks=%+v", retries, fallbacks)
			}
			if marks := e.states.markLog(); len(marks) != 0 {
				t.Fatalf("marks = %v, want no blame", marks)
			}
		})
	})

	t.Run("inner retry backoff remaining redline accounts for prior inner attempt time", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			inner := domain.RetryPolicy{MaxRetries: 2}
			e, keys := newGroupEnv(t, inner, []domain.ChannelID{"managed:public", "own"}, "own")
			e.router.opts.backoff = func(int) time.Duration { return 20 * time.Second }
			e.setPolicy(domain.RoutingPolicy{
				SlowTTFT:          0,
				FirstFrameTimeout: 25 * time.Second,
			})
			sender := newCustomSender(e.sender)
			sender.handlers[keys[0]] = func(ctx context.Context, _ egress.Request) (*egress.Response, error) {
				if err := waitVirtual(ctx, 20*time.Second); err != nil {
					return nil, err
				}
				return &egress.Response{Status: 503, Body: func(yield func([]byte, error) bool) {
					yield([]byte(overloaded), nil)
				}}, nil
			}
			e.router.sender = sender

			start := time.Now()
			var log noticeLog
			got, err := runFailover(t, e, &log, true)
			elapsed := time.Since(start)
			_, fallbacks := log.snapshot()
			if err != nil || got != "ok" || elapsed != 25*time.Second {
				t.Fatalf("reply=%q err=%v elapsed=%v, want ok at 25s", got, err, elapsed)
			}
			if !slices.Equal(e.sender.channels(), []string{keys[0], "own"}) {
				t.Fatalf("sends = %v, want [%s own]", e.sender.channels(), keys[0])
			}
			if len(fallbacks) != 1 || fallbacks[0].Reason != domain.ReasonFirstFrameTimeout || !errors.Is(fallbacks[0].Err, errFirstFrameTimeout) {
				t.Fatalf("fallbacks = %+v", fallbacks)
			}
			if marks := e.states.markLog(); !slices.Equal(marks, []string{"failed managed:public|m1"}) {
				t.Fatalf("marks = %v, want blame on managed:public only", marks)
			}
		})
	})
}

// After receiving a leading metadata or heartbeat frame in begin(), subsequent
// reads before the first substantial output token remain protected by
// IdleTimeout even when FirstFrameTimeout is disabled or longer.
func TestBeginLeadingMetadataStallTriggersIdleTimeout(t *testing.T) {
	t.Parallel()
	t.Run("FirstFrameTimeout disabled still enforces IdleTimeout after leading metadata", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			e := newBindEnv(t, "a", "b")
			e.setPolicy(domain.RoutingPolicy{
				SlowTTFT:          0,
				FirstFrameTimeout: 0,
			})
			u := &usageInputs{}
			chats := newScriptedStreamChats()
			chats.scripts["a"] = []streamStep{
				{after: time.Second, msg: &schema.Message{Role: schema.Assistant,
					ResponseMeta: &schema.ResponseMeta{Usage: tokens(120, 40, 0, 0)}}},
				{after: 5 * time.Minute, msg: &schema.Message{Role: schema.Assistant, Content: "too-late"}},
			}
			rp := domain.RetryPolicy{
				AttemptLimits: domain.AttemptLimits{IdleTimeout: 10 * time.Second},
				MaxRetries:    0,
			}
			e.router = NewRouter(e.routes, e.states, e.sender, chats, e.creds, e.images, u.log(), true, WithRetryPolicy(rp), noBackoff)

			start := time.Now()
			var log noticeLog
			got, err := runFailover(t, e, &log, true)
			elapsed := time.Since(start)
			_, fallbacks := log.snapshot()
			if err != nil || got != "ok" || elapsed != 11*time.Second {
				t.Fatalf("reply=%q err=%v elapsed=%v, want ok at 11s", got, err, elapsed)
			}
			if !slices.Equal(e.sender.channels(), []string{"a", "b"}) {
				t.Fatalf("sends = %v, want [a b]", e.sender.channels())
			}
			if len(fallbacks) != 1 || !errors.Is(fallbacks[0].Err, errResponseTimeout) {
				t.Fatalf("fallbacks = %+v, want errResponseTimeout", fallbacks)
			}
			wantPartial := usagedomain.TokenUsage{Known: true, Input: 120, CachedInput: 40}
			if len(u.finishes) != 2 || u.finishes[0].Failure == nil || u.finishes[0].Usage != wantPartial {
				t.Fatalf("finishes = %+v, want first failure with partial usage %+v", u.finishes, wantPartial)
			}
		})
	})

	t.Run("IdleTimeout shorter than FirstFrameTimeout aborts idle stall after leading heartbeat", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			e := newBindEnv(t, "a", "b")
			e.setPolicy(domain.RoutingPolicy{
				SlowTTFT:          30 * time.Second,
				SlowTTFTAuto:      false,
				FirstFrameTimeout: 120 * time.Second,
			})
			chats := newScriptedStreamChats()
			chats.scripts["a"] = []streamStep{
				{after: 2 * time.Second, msg: &schema.Message{Role: schema.Assistant}},
				{after: 2 * time.Minute, msg: &schema.Message{Role: schema.Assistant, Content: "too-late"}},
			}
			rp := domain.RetryPolicy{
				AttemptLimits: domain.AttemptLimits{IdleTimeout: 10 * time.Second},
				MaxRetries:    0,
			}
			e.router = NewRouter(e.routes, e.states, e.sender, chats, e.creds, e.images, e.usage.log(), true, WithRetryPolicy(rp), noBackoff)

			start := time.Now()
			var log noticeLog
			got, err := runFailover(t, e, &log, true)
			elapsed := time.Since(start)
			retries, fallbacks := log.snapshot()
			if err != nil || got != "ok" || elapsed != 12*time.Second {
				t.Fatalf("reply=%q err=%v elapsed=%v, want ok at 12s", got, err, elapsed)
			}
			if len(retries) != 0 {
				t.Fatalf("retries = %+v, want none before SlowTTFT", retries)
			}
			if len(fallbacks) != 1 || !errors.Is(fallbacks[0].Err, errResponseTimeout) {
				t.Fatalf("fallbacks = %+v, want errResponseTimeout", fallbacks)
			}
		})
	})
}

// The deployment's per-request first-frame limit bounds opening the stream and
// its first frame of any kind, as documented for AttemptLimits: a leading
// usage frame ends it, and the wait for the first output token after that is
// bounded only by the idle limit per receive and the routing policy's
// redline, which counts to the first output token.
func TestDeployFirstFrameLimitEndsAtFirstFrame(t *testing.T) {
	t.Parallel()
	deploy := domain.RetryPolicy{
		AttemptLimits: domain.AttemptLimits{FirstFrameTimeout: 8 * time.Second, IdleTimeout: 20 * time.Second},
	}
	usage := func() *schema.Message {
		return &schema.Message{Role: schema.Assistant, ResponseMeta: &schema.ResponseMeta{Usage: tokens(100, 0, 0, 0)}}
	}
	content := &schema.Message{Role: schema.Assistant, Content: "from-a"}
	type result struct {
		got       string
		err       error
		elapsed   time.Duration
		sends     []string
		fallbacks []Fallback
		marks     []string
	}
	run := func(t *testing.T, policy domain.RoutingPolicy, steps []streamStep) result {
		e := newBindEnv(t, "a", "b")
		e.setPolicy(policy)
		chats := newScriptedStreamChats()
		chats.scripts["a"] = steps
		e.router = NewRouter(e.routes, e.states, e.sender, chats, e.creds, e.images, e.usage.log(), true, WithRetryPolicy(deploy), noBackoff)
		start := time.Now()
		var log noticeLog
		got, err := runFailover(t, e, &log, true)
		_, fallbacks := log.snapshot()
		return result{got: got, err: err, elapsed: time.Since(start), sends: e.sender.channels(), fallbacks: fallbacks, marks: e.states.markLog()}
	}

	t.Run("a leading usage frame ends the limit", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			r := run(t, domain.RoutingPolicy{}, []streamStep{
				{after: time.Second, msg: usage()},
				{after: 11 * time.Second, msg: content},
			})
			if r.err != nil || r.got != "from-a" || r.elapsed != 12*time.Second {
				t.Fatalf("reply=%q err=%v elapsed=%v, want from-a at 12s", r.got, r.err, r.elapsed)
			}
			if !slices.Equal(r.sends, []string{"a"}) || len(r.fallbacks) != 0 || slices.Contains(r.marks, "failed a|up-a") {
				t.Fatalf("sends=%v fallbacks=%+v marks=%v, want a alone, unblamed", r.sends, r.fallbacks, r.marks)
			}
		})
	})

	t.Run("no frame within the limit fails the attempt", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			r := run(t, domain.RoutingPolicy{}, []streamStep{{after: 9 * time.Second, msg: content}})
			if r.err != nil || r.got != "ok" || r.elapsed != 8*time.Second {
				t.Fatalf("reply=%q err=%v elapsed=%v, want b at 8s", r.got, r.err, r.elapsed)
			}
			if !slices.Equal(r.sends, []string{"a", "b"}) || len(r.fallbacks) != 1 || !errors.Is(r.fallbacks[0].Err, errResponseTimeout) {
				t.Fatalf("sends=%v fallbacks=%+v, want a then b on errResponseTimeout", r.sends, r.fallbacks)
			}
		})
	})

	t.Run("the redline still counts to the first output token", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			steps := []streamStep{{after: time.Second, msg: usage()}}
			for range 8 {
				steps = append(steps, streamStep{after: 5 * time.Second, msg: &schema.Message{Role: schema.Assistant}})
			}
			steps = append(steps, streamStep{after: 5 * time.Second, msg: content})
			r := run(t, domain.RoutingPolicy{FirstFrameTimeout: 30 * time.Second}, steps)
			if r.err != nil || r.got != "ok" || r.elapsed != 30*time.Second {
				t.Fatalf("reply=%q err=%v elapsed=%v, want b at 30s", r.got, r.err, r.elapsed)
			}
			if !slices.Equal(r.sends, []string{"a", "b"}) || len(r.fallbacks) != 1 ||
				r.fallbacks[0].Reason != domain.ReasonFirstFrameTimeout || !errors.Is(r.fallbacks[0].Err, errFirstFrameTimeout) {
				t.Fatalf("sends=%v fallbacks=%+v, want a then b on the redline", r.sends, r.fallbacks)
			}
			if !slices.Equal(r.marks, []string{"failed a|up-a"}) {
				t.Fatalf("marks = %v, want blame on a", r.marks)
			}
		})
	})
}

// When per-request attempt limits expire at the same instant as the routing
// policy's first-frame redline or auto-switch slow-TTFT threshold, the policy
// decision wins deterministically without retrying the hung channel or emitting
// duplicate manual slow-TTFT notices.
func TestFirstFrameTimeoutArbitration(t *testing.T) {
	t.Parallel()
	t.Run("direct equal limits win over retries", func(t *testing.T) {
		for _, tc := range []struct {
			name       string
			policy     domain.RoutingPolicy
			wantReason domain.FallbackReason
			wantErr    error
			wantMarks  []string
		}{
			{"first-frame redline", domain.RoutingPolicy{FirstFrameTimeout: 15 * time.Second}, domain.ReasonFirstFrameTimeout, errFirstFrameTimeout, []string{"failed a|up-a"}},
			{"auto slow-TTFT", domain.RoutingPolicy{SlowTTFT: 15 * time.Second, SlowTTFTAuto: true, FirstFrameTimeout: 60 * time.Second}, domain.ReasonSlowTTFT, errSlowTTFT, nil},
		} {
			t.Run(tc.name, func(t *testing.T) {
				synctest.Test(t, func(t *testing.T) {
					e := newBindEnv(t, "a", "b")
					e.setPolicy(tc.policy)
					e.sender.script["a"] = []reply{{hang: true}}
					rp := domain.RetryPolicy{AttemptLimits: domain.AttemptLimits{FirstFrameTimeout: 15 * time.Second}, MaxRetries: 2}
					e.router = NewRouter(e.routes, e.states, e.sender, e.chats, e.creds, e.images, e.usage.log(), true, WithRetryPolicy(rp), noBackoff)

					start := time.Now()
					var log noticeLog
					got, err := runFailover(t, e, &log, true)
					retries, fallbacks := log.snapshot()
					if err != nil || got != "ok" || time.Since(start) != 15*time.Second {
						t.Fatalf("reply=%q err=%v elapsed=%v, want ok at 15s", got, err, time.Since(start))
					}
					if !slices.Equal(e.sender.channels(), []string{"a", "b"}) || len(retries) != 0 {
						t.Fatalf("sends=%v retries=%+v, want [a b] with no retries", e.sender.channels(), retries)
					}
					if len(fallbacks) != 1 || fallbacks[0].Reason != tc.wantReason || !errors.Is(fallbacks[0].Err, tc.wantErr) {
						t.Fatalf("fallbacks = %+v", fallbacks)
					}
					if marks := e.states.markLog(); !slices.Equal(marks, tc.wantMarks) {
						t.Fatalf("marks = %v, want %v", marks, tc.wantMarks)
					}
				})
			})
		}
	})

	t.Run("direct idle timeout tying redline after heartbeat blames and skips retries", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			e := newBindEnv(t, "a", "b")
			e.setPolicy(domain.RoutingPolicy{FirstFrameTimeout: 15 * time.Second})
			chats := newScriptedStreamChats()
			chats.scripts["a"] = []streamStep{
				{after: 5 * time.Second, msg: &schema.Message{Role: schema.Assistant}},
				{after: time.Minute, msg: &schema.Message{Role: schema.Assistant, Content: "late"}},
			}
			rp := domain.RetryPolicy{AttemptLimits: domain.AttemptLimits{IdleTimeout: 10 * time.Second}, MaxRetries: 2}
			e.router = NewRouter(e.routes, e.states, e.sender, chats, e.creds, e.images, e.usage.log(), true, WithRetryPolicy(rp), noBackoff)

			var log noticeLog
			got, err := runFailover(t, e, &log, true)
			retries, fallbacks := log.snapshot()
			if err != nil || got != "ok" || !slices.Equal(e.sender.channels(), []string{"a", "b"}) || len(retries) != 0 {
				t.Fatalf("reply=%q err=%v sends=%v retries=%+v", got, err, e.sender.channels(), retries)
			}
			if len(fallbacks) != 1 || fallbacks[0].Reason != domain.ReasonFirstFrameTimeout || !errors.Is(fallbacks[0].Err, errFirstFrameTimeout) {
				t.Fatalf("fallbacks = %+v", fallbacks)
			}
		})
	})

	t.Run("non-auto or degraded slow-TTFT does not re-emit notice on response timeout", func(t *testing.T) {
		for _, tc := range []struct {
			name   string
			auto   bool
			manual bool
		}{
			{"manual policy", false, false},
			{"auto degraded under manual switching", true, true},
		} {
			t.Run(tc.name, func(t *testing.T) {
				synctest.Test(t, func(t *testing.T) {
					e := newBindEnv(t, "a", "b")
					if tc.manual {
						e.manual()
					}
					e.setPolicy(domain.RoutingPolicy{SlowTTFT: 10 * time.Second, SlowTTFTAuto: tc.auto, FirstFrameTimeout: 60 * time.Second})
					e.sender.script["a"] = []reply{{hang: true}}
					rp := domain.RetryPolicy{AttemptLimits: domain.AttemptLimits{FirstFrameTimeout: 20 * time.Second}, MaxRetries: 0}
					e.router = NewRouter(e.routes, e.states, e.sender, e.chats, e.creds, e.images, e.usage.log(), true, WithRetryPolicy(rp), noBackoff)

					var log noticeLog
					_, err := runFailover(t, e, &log, true)
					retries, fallbacks := log.snapshot()
					if len(retries) != 1 || retries[0].Reason != RetrySlowTTFT {
						t.Fatalf("retries = %+v, want exactly one RetrySlowTTFT", retries)
					}
					if tc.manual {
						if !errors.Is(err, errResponseTimeout) {
							t.Fatalf("err = %v, want errResponseTimeout", err)
						}
					} else if err != nil || len(fallbacks) != 1 || !errors.Is(fallbacks[0].Err, errResponseTimeout) {
						t.Fatalf("err=%v fallbacks=%+v, want fallback on errResponseTimeout", err, fallbacks)
					}
				})
			})
		}
	})

	t.Run("aggregate inner attempt limit tying outer redline or auto slow-TTFT", func(t *testing.T) {
		for _, tc := range []struct {
			name       string
			innerLimit time.Duration
			policy     domain.RoutingPolicy
			wantTime   time.Duration
			wantInner  int
			wantReason domain.FallbackReason
			wantErr    error
			wantBlame  bool
		}{
			{"outer redline at retry boundary", 10 * time.Second, domain.RoutingPolicy{FirstFrameTimeout: 20 * time.Second}, 20 * time.Second, 2, domain.ReasonFirstFrameTimeout, errFirstFrameTimeout, true},
			{"outer auto slow-TTFT at first source boundary", 15 * time.Second, domain.RoutingPolicy{SlowTTFT: 15 * time.Second, SlowTTFTAuto: true, FirstFrameTimeout: 60 * time.Second}, 15 * time.Second, 1, domain.ReasonSlowTTFT, errSlowTTFT, false},
		} {
			t.Run(tc.name, func(t *testing.T) {
				synctest.Test(t, func(t *testing.T) {
					e := newBindEnv(t, "own")
					list := []SystemListing{{Model: "m1"}}
					inner := domain.RetryPolicy{AttemptLimits: domain.AttemptLimits{FirstFrameTimeout: tc.innerLimit}, MaxRetries: 2}
					s, err := NewSystemChannels([]SystemChannel{{
						ID: "public", Models: list, Retry: &inner,
						Sources: []SystemChannel{
							{ID: "s1", Format: domain.FormatOpenAI, BaseURL: "https://one.example", Key: kernel.NewSecret("one"), Models: list},
							{ID: "s2", Format: domain.FormatOpenAI, BaseURL: "https://two.example", Key: kernel.NewSecret("two"), Models: list},
						},
					}}, nil)
					if err != nil {
						t.Fatal(err)
					}
					outer := domain.RetryPolicy{MaxRetries: 2}
					e.router = NewRouter(e.routes, e.states, e.sender, e.chats, e.creds, e.images, e.usage.log(), true, WithSystem(s), WithRetryPolicy(outer), noBackoff)
					e.routes.order = []domain.ChannelID{"managed:public", "own"}
					e.setPolicy(tc.policy)
					keys := s.entries[0].group.sources.Keys()
					e.sender.script[keys[0]] = []reply{{hang: true}, {hang: true}, {hang: true}}

					start := time.Now()
					var log noticeLog
					got, err := runFailover(t, e, &log, true)
					retries, fallbacks := log.snapshot()
					if err != nil || got != "ok" || time.Since(start) != tc.wantTime {
						t.Fatalf("reply=%q err=%v elapsed=%v, want ok at %v", got, err, time.Since(start), tc.wantTime)
					}
					wantCh := append(slices.Repeat([]string{keys[0]}, tc.wantInner), "own")
					if !slices.Equal(e.sender.channels(), wantCh) || len(retries) != 0 {
						t.Fatalf("sends=%v want=%v retries=%+v", e.sender.channels(), wantCh, retries)
					}
					if len(fallbacks) != 1 || fallbacks[0].Reason != tc.wantReason || !errors.Is(fallbacks[0].Err, tc.wantErr) {
						t.Fatalf("fallbacks = %+v", fallbacks)
					}
					if blamed := slices.Contains(e.states.markLog(), "failed managed:public|m1"); blamed != tc.wantBlame {
						t.Fatalf("marks = %v, want managed:public blamed=%v", e.states.markLog(), tc.wantBlame)
					}
				})
			})
		}
	})
}

// Mid-flight machine disconnects that collide with the first-frame timeout
// redline set the internal-timeout marker, preserve ReasonExecutorLost without
// blaming the channel, retry for reconnect first (with or without a backup),
// immediately switch (skipping same-computer siblings) or stop with zero extra
// backoff once reconnect grace expires, and end immediately for non-idempotent
// image generation or caller-lease loss.
func TestMidFlightMachineDisconnectOnFirstFrameTimeout(t *testing.T) {
	t.Parallel()
	lostErr := &egress.Error{Kind: egress.KindInterrupted, MaybeSent: true, Reason: egress.ReasonExecutorLost}
	offlineErr := &egress.Error{Kind: egress.KindNotReady, MaybeSent: false, Reason: egress.ReasonMachineOffline}
	policy := domain.RoutingPolicy{SlowTTFT: 20 * time.Second, FirstFrameTimeout: 60 * time.Second, StickyTTL: time.Hour}
	hourBackoff := WithBackoff(func(int) time.Duration { return time.Hour })

	t.Run("with backup retries reconnect and recovers on same channel", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			e := newBindEnv(t, "a", "a2", "b")
			e.warm("a")
			e.onMachine("m1", "a", "a2")
			e.setPolicy(policy)
			sender := newCustomSender(e.sender)
			var sawCause error
			tries := 0
			sender.handlers["a"] = func(ctx context.Context, _ egress.Request) (*egress.Response, error) {
				tries++
				if tries == 1 {
					egress.ObservationFrom(ctx).RecordWrote(time.Now())
					<-ctx.Done()
					if ptr := egress.ObservationFrom(ctx).TimeoutCause(); ptr != nil {
						if c := ptr.Load(); c != nil {
							sawCause = *c
						}
					}
					return nil, lostErr
				}
				return &egress.Response{Status: 200, Body: func(yield func([]byte, error) bool) {
					yield([]byte("ok"), nil)
				}}, nil
			}
			e.router = NewRouter(e.routes, e.states, sender, e.chats, e.creds, e.images, e.usage.log(), true, hourBackoff)

			start := time.Now()
			var log noticeLog
			got, err := runFailover(t, e, &log, true)
			retries, fallbacks := log.snapshot()
			if err != nil || got != "ok" || !errors.Is(sawCause, errFirstFrameTimeout) || time.Since(start) != 60*time.Second {
				t.Fatalf("reply=%q err=%v sawCause=%v elapsed=%v", got, err, sawCause, time.Since(start))
			}
			if !slices.Equal(e.sender.channels(), []string{"a", "a"}) || len(fallbacks) != 0 || len(e.states.markLog()) != 0 {
				t.Fatalf("sends=%v fallbacks=%+v marks=%v", e.sender.channels(), fallbacks, e.states.markLog())
			}
			var phases []string
			for _, r := range retries {
				if r.Reason == RetryMachineDisconnected {
					phases = append(phases, r.Phase)
					if (r.Phase == "waiting" || r.Phase == "retrying") && !r.Switchable {
						t.Fatalf("machine retry %+v must be Switchable when backup exists", r)
					}
				}
			}
			if !slices.Equal(phases, []string{"waiting", "retrying", "recovered"}) {
				t.Fatalf("machine retry phases = %v, want [waiting retrying recovered]", phases)
			}
		})
	})

	for _, viaReady := range []bool{false, true} {
		name := "with backup switches immediately to backup when grace expires in Send"
		if viaReady {
			name = "with backup switches immediately to backup when grace expires before Ready"
		}
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				e := newBindEnv(t, "a", "a2", "b")
				e.warm("a")
				e.onMachine("m1", "a", "a2")
				e.setPolicy(policy)
				sender := newCustomSender(e.sender)
				tries := 0
				sender.handlers["a"] = func(ctx context.Context, _ egress.Request) (*egress.Response, error) {
					tries++
					if tries == 1 {
						egress.ObservationFrom(ctx).RecordWrote(time.Now())
						<-ctx.Done()
						if viaReady {
							e.sender.notOK = map[egress.Location]bool{egress.LocationMachine: true}
						}
						return nil, lostErr
					}
					return nil, offlineErr
				}
				e.router = NewRouter(e.routes, e.states, sender, e.chats, e.creds, e.images, e.usage.log(), true, hourBackoff)

				start := time.Now()
				var log noticeLog
				got, err := runFailover(t, e, &log, true)
				_, fallbacks := log.snapshot()
				if err != nil || got != "ok" || time.Since(start) != 60*time.Second {
					t.Fatalf("reply=%q err=%v elapsed=%v, want immediate switch at 60s without 1h backoff", got, err, time.Since(start))
				}
				wantSends := []string{"a", "a", "b"}
				if viaReady {
					wantSends = []string{"a", "b"}
				}
				if !slices.Equal(e.sender.channels(), wantSends) {
					t.Fatalf("sends = %v, want %v (sibling a2 skipped)", e.sender.channels(), wantSends)
				}
				if len(fallbacks) != 1 || fallbacks[0].From != ref("a") || fallbacks[0].To != ref("b") ||
					fallbacks[0].Reason != domain.ReasonMachineUnavailable || len(e.states.markLog()) != 0 {
					t.Fatalf("fallbacks=%+v marks=%v", fallbacks, e.states.markLog())
				}
			})
		})
	}

	t.Run("body-phase disconnect after 200 head retries then switches on grace expiry", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			e := newBindEnv(t, "a", "a2", "b")
			e.warm("a")
			e.onMachine("m1", "a", "a2")
			e.setPolicy(policy)
			sender := newCustomSender(e.sender)
			tries := 0
			sender.handlers["a"] = func(ctx context.Context, _ egress.Request) (*egress.Response, error) {
				tries++
				if tries == 1 {
					return &egress.Response{Status: 200, Body: func(yield func([]byte, error) bool) {
						<-ctx.Done()
						yield(nil, lostErr)
					}}, nil
				}
				return nil, offlineErr
			}
			e.router = NewRouter(e.routes, e.states, sender, e.chats, e.creds, e.images, e.usage.log(), true, hourBackoff)

			start := time.Now()
			var log noticeLog
			got, err := runFailover(t, e, &log, true)
			_, fallbacks := log.snapshot()
			if err != nil || got != "ok" || time.Since(start) != 60*time.Second || !slices.Equal(e.sender.channels(), []string{"a", "a", "b"}) {
				t.Fatalf("reply=%q err=%v elapsed=%v sends=%v", got, err, time.Since(start), e.sender.channels())
			}
			if len(fallbacks) != 1 || fallbacks[0].Reason != domain.ReasonMachineUnavailable || len(e.states.markLog()) != 0 {
				t.Fatalf("fallbacks=%+v marks=%v", fallbacks, e.states.markLog())
			}
		})
	})

	t.Run("no backup retries reconnect and recovers", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			e := newBindEnv(t, "a")
			e.warm("a")
			e.onMachine("m1", "a")
			e.setPolicy(policy)
			sender := newCustomSender(e.sender)
			tries := 0
			sender.handlers["a"] = func(ctx context.Context, _ egress.Request) (*egress.Response, error) {
				tries++
				if tries == 1 {
					egress.ObservationFrom(ctx).RecordWrote(time.Now())
					<-ctx.Done()
					return nil, lostErr
				}
				return &egress.Response{Status: 200, Body: func(yield func([]byte, error) bool) {
					yield([]byte("ok"), nil)
				}}, nil
			}
			e.router = NewRouter(e.routes, e.states, sender, e.chats, e.creds, e.images, e.usage.log(), true, hourBackoff)

			var log noticeLog
			got, err := runFailover(t, e, &log, true)
			retries, fallbacks := log.snapshot()
			if err != nil || got != "ok" || tries != 2 || len(fallbacks) != 0 || len(e.states.markLog()) != 0 {
				t.Fatalf("reply=%q err=%v tries=%d fallbacks=%+v marks=%v", got, err, tries, fallbacks, e.states.markLog())
			}
			var phases []string
			for _, r := range retries {
				if r.Reason == RetryMachineDisconnected {
					phases = append(phases, r.Phase)
				}
			}
			if !slices.Equal(phases, []string{"waiting", "retrying", "recovered"}) {
				t.Fatalf("machine retry phases = %v, want [waiting retrying recovered]", phases)
			}
		})
	})

	t.Run("no backup stops immediately with zero extra backoff when grace expires", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			e := newBindEnv(t, "a", "a2")
			e.warm("a")
			e.onMachine("m1", "a", "a2")
			e.setPolicy(policy)
			sender := newCustomSender(e.sender)
			sender.handlers["a"] = func(ctx context.Context, _ egress.Request) (*egress.Response, error) {
				egress.ObservationFrom(ctx).RecordWrote(time.Now())
				<-ctx.Done()
				e.sender.notOK = map[egress.Location]bool{egress.LocationMachine: true}
				return nil, lostErr
			}
			e.router = NewRouter(e.routes, e.states, sender, e.chats, e.creds, e.images, e.usage.log(), true, hourBackoff)

			start := time.Now()
			var log noticeLog
			_, err := runFailover(t, e, &log, true)
			var ce *CallError
			if !errors.As(err, &ce) || ce.FailureKind() != runevent.FailureMachineUnavailable || ce.Stop == nil ||
				ce.Stop.Kind != domain.StopAllChannels || time.Since(start) != 60*time.Second {
				t.Fatalf("err = %v elapsed=%v, want immediate StopAllChannels FailureMachineUnavailable at 60s", err, time.Since(start))
			}
			if !slices.Equal(e.sender.channels(), []string{"a"}) || len(e.states.markLog()) != 0 {
				t.Fatalf("sends=%v marks=%v", e.sender.channels(), e.states.markLog())
			}
		})
	})

	t.Run("reconnect retry hitting machine busy is not treated as expired grace", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			e := newBindEnv(t, "a", "b")
			e.warm("a")
			e.onMachine("m1", "a")
			e.setPolicy(policy)
			sender := newCustomSender(e.sender)
			busyErr := &egress.Error{Kind: egress.KindNotReady, Reason: egress.ReasonMachineBusy}
			tries := 0
			sender.handlers["a"] = func(ctx context.Context, _ egress.Request) (*egress.Response, error) {
				tries++
				switch tries {
				case 1:
					egress.ObservationFrom(ctx).RecordWrote(time.Now())
					<-ctx.Done()
					return nil, lostErr
				case 2:
					return nil, busyErr
				default:
					return &egress.Response{Status: 200, Body: func(yield func([]byte, error) bool) {
						yield([]byte("ok"), nil)
					}}, nil
				}
			}
			e.router = NewRouter(e.routes, e.states, sender, e.chats, e.creds, e.images, e.usage.log(), true, hourBackoff)

			start := time.Now()
			var log noticeLog
			got, err := runFailover(t, e, &log, true)
			_, fallbacks := log.snapshot()
			if err != nil || got != "ok" || time.Since(start) != 60*time.Second+time.Hour {
				t.Fatalf("reply=%q err=%v elapsed=%v, want retry after 1h backoff and recovery on a", got, err, time.Since(start))
			}
			if !slices.Equal(e.sender.channels(), []string{"a", "a", "a"}) || len(fallbacks) != 0 || len(e.states.markLog()) != 0 {
				t.Fatalf("sends=%v fallbacks=%+v marks=%v", e.sender.channels(), fallbacks, e.states.markLog())
			}
		})
	})

	t.Run("reconnect retry hitting upstream 503 clears awaitingReconnect before later offline check", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			e := newBindEnv(t, "a", "b")
			e.warm("a")
			e.onMachine("m1", "a")
			e.setPolicy(policy)
			sender := newCustomSender(e.sender)
			tries := 0
			sender.handlers["a"] = func(ctx context.Context, _ egress.Request) (*egress.Response, error) {
				tries++
				switch tries {
				case 1:
					egress.ObservationFrom(ctx).RecordWrote(time.Now())
					<-ctx.Done()
					return nil, lostErr
				case 2:
					// Machine reconnected and reached upstream, which returned 503.
					// Mark machine offline before the next Ready check: because
					// awaitingReconnect was cleared on attempt 2, attempt 3 must use
					// normal backoff rather than failing over immediately as GraceExpired.
					e.sender.notOK = map[egress.Location]bool{egress.LocationMachine: true}
					return &egress.Response{Status: 503, Body: func(yield func([]byte, error) bool) {
						yield([]byte("upstream busy"), nil)
					}}, nil
				default:
					return &egress.Response{Status: 200, Body: func(yield func([]byte, error) bool) {
						yield([]byte("ok"), nil)
					}}, nil
				}
			}
			offlineChecks := 0
			e.sender.onReady = func() {
				if e.sender.notOK[egress.LocationMachine] {
					offlineChecks++
					if offlineChecks == 2 {
						// Back online on the retry after normal backoff.
						e.sender.notOK[egress.LocationMachine] = false
					}
				}
			}
			e.router = NewRouter(e.routes, e.states, sender, e.chats, e.creds, e.images, e.usage.log(), true, hourBackoff)

			start := time.Now()
			var log noticeLog
			got, err := runFailover(t, e, &log, true)
			_, fallbacks := log.snapshot()
			if err != nil || got != "ok" || offlineChecks != 2 || time.Since(start) != 60*time.Second+2*time.Hour {
				t.Fatalf("reply=%q err=%v offlineChecks=%d elapsed=%v, want normal backoff after 503 and offline check then recovery on a", got, err, offlineChecks, time.Since(start))
			}
			if !slices.Equal(e.sender.channels(), []string{"a", "a", "a"}) || len(fallbacks) != 0 || len(e.states.markLog()) != 0 {
				t.Fatalf("sends=%v fallbacks=%+v marks=%v", e.sender.channels(), fallbacks, e.states.markLog())
			}
		})
	})

	t.Run("multiple short timeout slices stay on channel until grace expires or reconnects", func(t *testing.T) {
		inGraceErr := &egress.Error{Kind: egress.KindNotReady, Reason: egress.ReasonDispatchTimeout}
		for _, reconnects := range []bool{true, false} {
			name := "recovers at 150s before 170s grace expiry"
			if !reconnects {
				name = "switches to backup at 170s when grace expires"
			}
			t.Run(name, func(t *testing.T) {
				synctest.Test(t, func(t *testing.T) {
					e := newBindEnv(t, "a", "a2", "b")
					e.onMachine("m1", "a", "a2")
					e.setPolicy(policy) // cold channel (FastRetries=2) + FirstFrameTimeout=60s < Grace=120s
					sender := newCustomSender(e.sender)
					start := time.Now()
					tries := 0
					sender.handlers["a"] = func(ctx context.Context, _ egress.Request) (*egress.Response, error) {
						tries++
						switch tries {
						case 1:
							// Attempt 1: disconnects at 50s, hits 60s timeout -> ExecutorLost.
							egress.ObservationFrom(ctx).RecordWrote(time.Now())
							<-ctx.Done()
							return nil, lostErr
						case 2:
							// Attempt 2 (60s..120s): still in StateGrace (GraceUntil=170s) -> ReasonDispatchTimeout.
							<-ctx.Done()
							return nil, inGraceErr
						default:
							// Attempt 3 (120s..): reconnects at 150s, or Grace expires at 170s.
							if reconnects {
								if err := waitVirtual(ctx, 30*time.Second); err != nil {
									return nil, err
								}
								return &egress.Response{Status: 200, Body: func(yield func([]byte, error) bool) {
									yield([]byte("ok"), nil)
								}}, nil
							}
							if err := waitVirtual(ctx, 50*time.Second); err != nil {
								return nil, err
							}
							return nil, offlineErr
						}
					}
					e.router = NewRouter(e.routes, e.states, sender, e.chats, e.creds, e.images, e.usage.log(), true, hourBackoff)

					var log noticeLog
					got, err := runFailover(t, e, &log, true)
					_, fallbacks := log.snapshot()
					if reconnects {
						if err != nil || got != "ok" || time.Since(start) != 150*time.Second {
							t.Fatalf("reply=%q err=%v elapsed=%v, want recovery at 150s", got, err, time.Since(start))
						}
						if !slices.Equal(e.sender.channels(), []string{"a", "a", "a"}) || len(fallbacks) != 0 || len(e.states.markLog()) != 0 {
							t.Fatalf("sends=%v fallbacks=%+v marks=%v", e.sender.channels(), fallbacks, e.states.markLog())
						}
					} else {
						if err != nil || got != "ok" || time.Since(start) != 170*time.Second {
							t.Fatalf("reply=%q err=%v elapsed=%v, want switch at 170s", got, err, time.Since(start))
						}
						if !slices.Equal(e.sender.channels(), []string{"a", "a", "a", "b"}) || len(fallbacks) != 1 ||
							fallbacks[0].To != ref("b") || fallbacks[0].Reason != domain.ReasonMachineUnavailable || len(e.states.markLog()) != 0 {
							t.Fatalf("sends=%v fallbacks=%+v marks=%v", e.sender.channels(), fallbacks, e.states.markLog())
						}
					}
				})
			})
		}
	})

	t.Run("cold channel after prior 503s still enters reconnect retry on mid-flight disconnect timeout", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			e := newBindEnv(t, "a", "b")
			e.onMachine("m1", "a")
			e.setPolicy(domain.RoutingPolicy{SlowTTFT: 20 * time.Second, FirstFrameTimeout: 60 * time.Second})
			sender := newCustomSender(e.sender)
			tries := 0
			sender.handlers["a"] = func(ctx context.Context, _ egress.Request) (*egress.Response, error) {
				tries++
				switch {
				case tries <= domain.FastRetries:
					return &egress.Response{Status: 503, Body: func(yield func([]byte, error) bool) {
						yield([]byte("busy"), nil)
					}}, nil
				case tries == domain.FastRetries+1:
					egress.ObservationFrom(ctx).RecordWrote(time.Now())
					<-ctx.Done()
					return nil, lostErr
				default:
					return &egress.Response{Status: 200, Body: func(yield func([]byte, error) bool) {
						yield([]byte("ok"), nil)
					}}, nil
				}
			}
			e.router = NewRouter(e.routes, e.states, sender, e.chats, e.creds, e.images, e.usage.log(), true, noBackoff)

			var log noticeLog
			got, err := runFailover(t, e, &log, true)
			_, fallbacks := log.snapshot()
			if err != nil || got != "ok" || tries != domain.FastRetries+2 || len(fallbacks) != 0 || len(e.states.markLog()) != 0 {
				t.Fatalf("reply=%q err=%v tries=%d fallbacks=%+v marks=%v", got, err, tries, fallbacks, e.states.markLog())
			}
		})
	})

	t.Run("non-idempotent image generation ends without retry or switch", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			e := newBindEnv(t, "a", "b")
			e.onMachine("m1", "a")
			e.routes.model.Caps = domain.Capabilities{
				Modalities: domain.Modalities{Out: []domain.Modality{domain.ModalityImage}},
				Limits:     domain.Limits{ContextWindow: 65536, MaxOutput: 8192},
			}
			e.setPolicy(policy)
			sender := newCustomSender(e.sender)
			sender.handlers["a"] = func(ctx context.Context, _ egress.Request) (*egress.Response, error) {
				egress.ObservationFrom(ctx).RecordWrote(time.Now())
				<-ctx.Done()
				return nil, lostErr
			}
			e.router = NewRouter(e.routes, e.states, sender, e.chats, e.creds, e.images, e.usage.log(), true, noBackoff)

			_, err := runFailover(t, e, nil, true)
			if !errors.Is(err, errFirstFrameTimeout) || !slices.Equal(e.sender.channels(), []string{"a"}) || len(e.states.markLog()) != 0 {
				t.Fatalf("err=%v sends=%v marks=%v, want End on a without billing twice", err, e.sender.channels(), e.states.markLog())
			}
		})
	})

	t.Run("caller lease lost ends immediately without retry or switch", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			e := newBindEnv(t, "a", "b")
			e.onMachine("m1", "a")
			e.setPolicy(policy)
			sender := newCustomSender(e.sender)
			sender.handlers["a"] = func(ctx context.Context, _ egress.Request) (*egress.Response, error) {
				egress.ObservationFrom(ctx).RecordWrote(time.Now())
				<-ctx.Done()
				return nil, &egress.Error{Kind: egress.KindInterrupted, MaybeSent: true, Reason: egress.ReasonCallerLost}
			}
			e.router = NewRouter(e.routes, e.states, sender, e.chats, e.creds, e.images, e.usage.log(), true, noBackoff)

			_, err := runFailover(t, e, nil, true)
			if !errors.Is(err, errFirstFrameTimeout) || !slices.Equal(e.sender.channels(), []string{"a"}) || len(e.states.markLog()) != 0 {
				t.Fatalf("err=%v sends=%v marks=%v, want End without failover", err, e.sender.channels(), e.states.markLog())
			}
		})
	})
}
