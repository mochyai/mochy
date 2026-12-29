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

	"github.com/mochyai/mochy/internal/egress"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/llm"
	"github.com/mochyai/mochy/internal/model/domain"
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
	msg   *llm.Message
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
	llm.ToolCallingChatModel, error) {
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

func (c *scriptedStreamClient) WithTools(tools []*llm.ToolInfo) (llm.ToolCallingChatModel, error) {
	next, err := c.base.WithTools(tools)
	if err != nil {
		return nil, err
	}
	return &scriptedStreamClient{base: next.(*fakeClient), s: c.s, ch: c.ch}, nil
}

func (c *scriptedStreamClient) Generate(ctx context.Context, input []*llm.Message, opts ...llm.ModelOption) (
	*llm.Message, error) {
	c.s.mu.Lock()
	d := c.s.genWait[c.ch]
	c.s.mu.Unlock()
	if err := waitVirtual(ctx, d); err != nil {
		return nil, err
	}
	return c.base.Generate(ctx, input, opts...)
}

func (c *scriptedStreamClient) Stream(ctx context.Context, input []*llm.Message, opts ...llm.ModelOption) (
	*llm.StreamReader[*llm.Message], error) {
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
	out, w := llm.Pipe[*llm.Message](1)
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
// hooks without finalizers (which would close synctest channels from
// runtime.runFinalizers outside the bubble).
func runFailover(t *testing.T, e *bindEnv, notices Notices, stream bool) (string, error) {
	t.Helper()
	e.spec.Notices = notices
	ctx := t.Context()
	b, err := e.router.Bind(ctx, e.spec)
	if err != nil {
		return "", err
	}
	defer b.Release()
	in := []*llm.Message{llm.UserMessage("hi")}
	var cur llm.BaseChatModel = b.Model
	for {
		if !stream {
			m, err := cur.Generate(ctx, in)
			if err == nil {
				return m.Content, nil
			}
			if !b.Failover.ShouldFailover(ctx, nil, err) {
				return "", err
			}
			next, ferr := b.Failover.Next(ctx, 1, err)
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
		next, ferr := b.Failover.Next(ctx, 1, err)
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
			{after: 30 * time.Second, msg: &llm.Message{Role: llm.Assistant, Content: "late-hello"}},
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
					{after: 30 * time.Second, msg: &llm.Message{Role: llm.Assistant, Content: "eventually"}},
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
				{after: 5 * time.Second, msg: &llm.Message{Role: llm.Assistant}},
				{after: 5 * time.Second, msg: &llm.Message{Role: llm.Assistant,
					ResponseMeta: &llm.ResponseMeta{Usage: tokens(100, 60, 10, 0)}}},
				{after: 5 * time.Second, msg: &llm.Message{Role: llm.Assistant,
					Extra:        map[string]any{"lead_key": "keep"},
					ResponseMeta: &llm.ResponseMeta{Usage: tokens(100, 60, 10, 0)}}},
				{after: 5 * time.Second, msg: &llm.Message{Role: llm.Assistant}},
				{after: 5 * time.Second, msg: &llm.Message{Role: llm.Assistant, Content: "hello"}},
				{after: time.Second, msg: &llm.Message{Role: llm.Assistant,
					ResponseMeta: &llm.ResponseMeta{Usage: tokens(100, 60, 10, 8)}}},
			}
			e.router = NewRouter(e.routes, e.states, e.sender, chats, e.creds, e.images, u.log(), true, noBackoff)

			var log noticeLog
			e.spec.Notices = &log
			b, err := e.router.Bind(t.Context(), e.spec)
			if err != nil {
				t.Fatal(err)
			}
			defer b.Release()
			sr, err := b.Model.Stream(t.Context(), []*llm.Message{llm.UserMessage("hi")})
			if err != nil {
				t.Fatal(err)
			}
			defer sr.Close()

			var frames []*llm.Message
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
				{after: time.Second, msg: &llm.Message{Role: llm.Assistant,
					ResponseMeta: &llm.ResponseMeta{Usage: tokens(250, 100, 20, 0)}}},
			}
			for range 10 {
				steps = append(steps, streamStep{after: 5 * time.Second, msg: &llm.Message{Role: llm.Assistant}})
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
				{after: time.Second, msg: &llm.Message{Role: llm.Assistant,
					ResponseMeta: &llm.ResponseMeta{FinishReason: "content_filter", Usage: tokens(40, 0, 0, 0)}}},
			}
			e.router = NewRouter(e.routes, e.states, e.sender, chats, e.creds, e.images, e.usage.log(), true, noBackoff)
			b, err := e.router.Bind(t.Context(), e.spec)
			if err != nil {
				t.Fatal(err)
			}
			defer b.Release()
			sr, err := b.Model.Stream(t.Context(), []*llm.Message{llm.UserMessage("hi")})
			if err != nil {
				t.Fatal(err)
			}
			defer sr.Close()
			var gotFinish string
			var gotUsage *llm.TokenUsage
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
			_, err := b.Model.Stream(ctx, []*llm.Message{llm.UserMessage("hi")})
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
				{after: time.Second, msg: &llm.Message{Role: llm.Assistant,
					ResponseMeta: &llm.ResponseMeta{Usage: tokens(120, 40, 0, 0)}}},
				{after: 5 * time.Minute, msg: &llm.Message{Role: llm.Assistant, Content: "too-late"}},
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
				{after: 2 * time.Second, msg: &llm.Message{Role: llm.Assistant}},
				{after: 2 * time.Minute, msg: &llm.Message{Role: llm.Assistant, Content: "too-late"}},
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

func TestIdleTimeoutInheritsFirstFrameTimeout(t *testing.T) {
	t.Parallel()

	t.Run("mid-stream stall aborts after FirstFrameTimeout when IdleTimeout is zero", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			e := newBindEnv(t, "a")
			e.setPolicy(domain.RoutingPolicy{FirstFrameTimeout: 30 * time.Second})
			chats := newScriptedStreamChats()
			chats.scripts["a"] = []streamStep{
				{after: 5 * time.Second, msg: &llm.Message{Role: llm.Assistant, Content: "part1"}},
				{after: 5 * time.Minute, msg: &llm.Message{Role: llm.Assistant, Content: "too-late"}},
			}
			e.router = NewRouter(e.routes, e.states, e.sender, chats, e.creds, e.images, e.usage.log(), true, noBackoff)

			start := time.Now()
			b, err := e.router.Bind(t.Context(), e.spec)
			if err != nil {
				t.Fatal(err)
			}
			defer b.Release()
			sr, err := b.Model.Stream(t.Context(), []*llm.Message{llm.UserMessage("hi")})
			if err != nil {
				t.Fatal(err)
			}
			defer sr.Close()

			msg, err := sr.Recv()
			if err != nil || msg.Content != "part1" {
				t.Fatalf("first recv = %+v, %v", msg, err)
			}
			_, err = sr.Recv()
			elapsed := time.Since(start)
			if !errors.Is(err, errResponseTimeout) || elapsed != 35*time.Second {
				t.Fatalf("second recv err=%v elapsed=%v, want errResponseTimeout at 35s", err, elapsed)
			}
		})
	})

	t.Run("active stream resets inherited idle timer on every chunk", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			e := newBindEnv(t, "a")
			e.setPolicy(domain.RoutingPolicy{FirstFrameTimeout: 30 * time.Second})
			chats := newScriptedStreamChats()
			steps := make([]streamStep, 5)
			for i := range steps {
				steps[i] = streamStep{after: 20 * time.Second, msg: &llm.Message{Role: llm.Assistant, Content: "x"}}
			}
			chats.scripts["a"] = steps
			e.router = NewRouter(e.routes, e.states, e.sender, chats, e.creds, e.images, e.usage.log(), true, noBackoff)

			got, err := runFailover(t, e, new(noticeLog), true)
			if err != nil || got != "xxxxx" {
				t.Fatalf("reply=%q err=%v, want xxxxx", got, err)
			}
		})
	})

	t.Run("disabling FirstFrameTimeout also disables inherited idle timeout", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			e := newBindEnv(t, "a")
			e.setPolicy(domain.RoutingPolicy{FirstFrameTimeout: 0})
			chats := newScriptedStreamChats()
			chats.scripts["a"] = []streamStep{
				{after: time.Second, msg: &llm.Message{Role: llm.Assistant, Content: "part1"}},
				{after: 10 * time.Minute, msg: &llm.Message{Role: llm.Assistant, Content: "part2"}},
			}
			e.router = NewRouter(e.routes, e.states, e.sender, chats, e.creds, e.images, e.usage.log(), true, noBackoff)

			got, err := runFailover(t, e, new(noticeLog), true)
			if err != nil || got != "part1part2" {
				t.Fatalf("reply=%q err=%v, want part1part2", got, err)
			}
		})
	})

	t.Run("image output enforces imageTimeFloor on inherited mid-stream idle timer", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			e := newBindEnv(t, "a")
			e.routes.model.ClientKey = "gpt-image-2.6-sunburst"
			e.routes.model.Caps = domain.EmbeddedModelBundle().EffectiveCapabilities("gpt-image-2.6-sunburst", domain.Capabilities{
				Limits: domain.Limits{ContextWindow: 65536, MaxOutput: 8192},
			})
			e.setPolicy(domain.RoutingPolicy{FirstFrameTimeout: 30 * time.Second})
			chats := newScriptedStreamChats()
			chats.scripts["a"] = []streamStep{
				{after: time.Second, msg: &llm.Message{Role: llm.Assistant, Content: "start"}},
				{after: 120 * time.Second, msg: &llm.Message{Role: llm.Assistant, Content: "mid"}},
				{after: 5 * time.Minute, msg: &llm.Message{Role: llm.Assistant, Content: "late"}},
			}
			e.router = NewRouter(e.routes, e.states, e.sender, chats, e.creds, e.images, e.usage.log(), true, noBackoff)

			start := time.Now()
			b, err := e.router.Bind(t.Context(), e.spec)
			if err != nil {
				t.Fatal(err)
			}
			defer b.Release()
			sr, err := b.Model.Stream(t.Context(), []*llm.Message{llm.UserMessage("render")})
			if err != nil {
				t.Fatal(err)
			}
			defer sr.Close()

			if m, err := sr.Recv(); err != nil || m.Content != "start" {
				t.Fatalf("first = %+v, %v", m, err)
			}
			if m, err := sr.Recv(); err != nil || m.Content != "mid" {
				t.Fatalf("second = %+v, %v", m, err)
			}
			_, err = sr.Recv()
			elapsed := time.Since(start)
			if !errors.Is(err, errResponseTimeout) || elapsed != 121*time.Second+imageTimeFloor {
				t.Fatalf("third recv err=%v elapsed=%v, want errResponseTimeout at %v", err, elapsed, 121*time.Second+imageTimeFloor)
			}
		})
	})
}
