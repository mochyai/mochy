package app

import (
	"context"
	"errors"
	"slices"
	"testing"
	"testing/synctest"
	"time"

	"github.com/cloudwego/eino/schema"

	"github.com/mochyai/mochy/internal/egress"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/model/domain"
	"github.com/mochyai/mochy/internal/runevent"
	usagedomain "github.com/mochyai/mochy/internal/usage/domain"
)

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
		return e, firstGroupSourceKeys(s)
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
			e.router.opts.Backoff = func(int) time.Duration { return 60 * time.Second }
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
			e.router.opts.Backoff = func(int) time.Duration { return 60 * time.Second }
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
			e.router.opts.Backoff = func(int) time.Duration { return 20 * time.Second }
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
					keys := firstGroupSourceKeys(s)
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
