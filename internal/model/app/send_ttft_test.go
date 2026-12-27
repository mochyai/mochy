package app

import (
	"context"
	"errors"
	"log/slog"
	"slices"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/mochyai/mochy/internal/egress"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/kernel/wallclock"
	"github.com/mochyai/mochy/internal/llm"
	"github.com/mochyai/mochy/internal/model/app/control"
	"github.com/mochyai/mochy/internal/model/domain"
)

// A slow request upload does not consume the channel's SlowTTFT or
// FirstFrameTimeout budgets: Stage 2 starts only once obs.Wrote() closes.
func TestSlowUploadDoesNotTriggerSlowTTFTOrFirstFrameTimeout(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		e := newBindEnv(t, "a", "b")
		e.setPolicy(domain.RoutingPolicy{
			SlowTTFT:          20 * time.Second,
			SlowTTFTAuto:      true,
			FirstFrameTimeout: 60 * time.Second,
		})
		sender := newCustomSender(e.sender)
		sender.handlers["a"] = func(ctx context.Context, _ egress.Request) (*egress.Response, error) {
			if err := waitVirtual(ctx, 50*time.Second); err != nil {
				return nil, err
			}
			egress.ObservationFrom(ctx).RecordWrote(time.Now())
			if err := waitVirtual(ctx, 15*time.Second); err != nil {
				return nil, err
			}
			return &egress.Response{Status: 200, Body: func(yield func([]byte, error) bool) {
				yield([]byte("ok"), nil)
			}}, nil
		}
		e.router = NewRouter(e.routes, e.states, sender, e.chats, e.creds, e.images, e.usage.log(), true, noBackoff)

		start := time.Now()
		var log noticeLog
		got, err := runFailover(t, e, &log, true)
		elapsed := time.Since(start)
		retries, fallbacks := log.snapshot()
		if err != nil || got != "ok" || elapsed != 65*time.Second {
			t.Fatalf("reply=%q err=%v elapsed=%v, want ok at 65s", got, err, elapsed)
		}
		if !slices.Equal(e.sender.channels(), []string{"a"}) || len(retries) != 0 || len(fallbacks) != 0 || len(e.states.markLog()) != 0 {
			t.Fatalf("sends=%v retries=%+v fallbacks=%+v marks=%v", e.sender.channels(), retries, fallbacks, e.states.markLog())
		}
	})
}

// Stage-1 send-protection timeout (send_timeout) never triggers SlowTTFT,
// switches away unblamed without skipping sibling server channels, stops
// cleanly with no backup or in manual mode, stays disabled when all limits are
// zero, and ends non-idempotent sent image requests without double billing.
func TestSendTimeoutBlamelessSwitchAndStop(t *testing.T) {
	t.Run("server channel switches unblamed to sibling server channel", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			e := newBindEnv(t, "a", "b")
			e.setPolicy(domain.RoutingPolicy{
				SlowTTFT:          10 * time.Second,
				SlowTTFTAuto:      true,
				FirstFrameTimeout: 30 * time.Second,
			})
			sender := newCustomSender(e.sender)
			sender.handlers["a"] = func(ctx context.Context, _ egress.Request) (*egress.Response, error) {
				<-ctx.Done()
				return nil, &egress.Error{Kind: egress.KindInterrupted, MaybeSent: true, Err: context.Cause(ctx)}
			}
			e.router = NewRouter(e.routes, e.states, sender, e.chats, e.creds, e.images, e.usage.log(), true, noBackoff)

			start := time.Now()
			var log noticeLog
			got, err := runFailover(t, e, &log, true)
			retries, fallbacks := log.snapshot()
			if err != nil || got != "ok" || time.Since(start) != 30*time.Second {
				t.Fatalf("reply=%q err=%v elapsed=%v, want ok at 30s", got, err, time.Since(start))
			}
			if !slices.Equal(e.sender.channels(), []string{"a", "b"}) || len(retries) != 0 {
				t.Fatalf("sends=%v retries=%+v, want [a b] with no SlowTTFT or retries", e.sender.channels(), retries)
			}
			if len(fallbacks) != 1 || fallbacks[0].Reason != domain.ReasonSendTimeout || !errors.Is(fallbacks[0].Err, errSendTimeout) {
				t.Fatalf("fallbacks = %+v, want ReasonSendTimeout", fallbacks)
			}
			if marks := e.states.markLog(); len(marks) != 0 {
				t.Fatalf("marks = %v, want unblamed", marks)
			}
		})
	})

	t.Run("no backup stops unblamed", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			e := newBindEnv(t, "a")
			e.setPolicy(domain.RoutingPolicy{FirstFrameTimeout: 30 * time.Second})
			sender := newCustomSender(e.sender)
			sender.handlers["a"] = func(ctx context.Context, _ egress.Request) (*egress.Response, error) {
				<-ctx.Done()
				return nil, &egress.Error{Kind: egress.KindInterrupted, MaybeSent: true, Err: context.Cause(ctx)}
			}
			e.router = NewRouter(e.routes, e.states, sender, e.chats, e.creds, e.images, e.usage.log(), true, noBackoff)

			_, err := runFailover(t, e, nil, true)
			var ce *CallError
			if !errors.As(err, &ce) || !errors.Is(err, errSendTimeout) || ce.Stop == nil || ce.Stop.Kind != domain.StopAllChannels {
				t.Fatalf("err = %v, want StopAllChannels errSendTimeout", err)
			}
			if len(e.states.markLog()) != 0 {
				t.Fatalf("marks = %v, want unblamed", e.states.markLog())
			}
		})
	})

	t.Run("manual mode stops with StopChannelFailed unblamed", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			e := newBindEnv(t, "a", "b")
			e.manual()
			e.setPolicy(domain.RoutingPolicy{FirstFrameTimeout: 30 * time.Second})
			sender := newCustomSender(e.sender)
			sender.handlers["a"] = func(ctx context.Context, _ egress.Request) (*egress.Response, error) {
				<-ctx.Done()
				return nil, &egress.Error{Kind: egress.KindInterrupted, MaybeSent: true, Err: context.Cause(ctx)}
			}
			e.router = NewRouter(e.routes, e.states, sender, e.chats, e.creds, e.images, e.usage.log(), true, noBackoff)

			_, err := runFailover(t, e, nil, true)
			var ce *CallError
			if !errors.As(err, &ce) || !errors.Is(err, errSendTimeout) || ce.Stop == nil || ce.Stop.Kind != domain.StopChannelFailed {
				t.Fatalf("err = %v, want StopChannelFailed errSendTimeout", err)
			}
			if len(e.states.markLog()) != 0 {
				t.Fatalf("marks = %v, want unblamed", e.states.markLog())
			}
		})
	})

	t.Run("zero applicable limits disable send protection", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			e := newBindEnv(t, "a")
			e.setPolicy(domain.RoutingPolicy{FirstFrameTimeout: 0})
			sender := newCustomSender(e.sender)
			sender.handlers["a"] = func(ctx context.Context, _ egress.Request) (*egress.Response, error) {
				if err := waitVirtual(ctx, 300*time.Second); err != nil {
					return nil, err
				}
				return &egress.Response{Status: 200, Body: func(yield func([]byte, error) bool) {
					yield([]byte("ok"), nil)
				}}, nil
			}
			e.router = NewRouter(e.routes, e.states, sender, e.chats, e.creds, e.images, e.usage.log(), true, noBackoff)

			start := time.Now()
			got, err := runFailover(t, e, nil, true)
			if err != nil || got != "ok" || time.Since(start) != 300*time.Second {
				t.Fatalf("reply=%q err=%v elapsed=%v, want ok at 300s", got, err, time.Since(start))
			}
		})
	})

	t.Run("non-idempotent image generation with Sent=true ends on send_timeout", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			e := newBindEnv(t, "a", "b")
			e.routes.model.Caps = domain.Capabilities{
				Modalities: domain.Modalities{Out: []domain.Modality{domain.ModalityImage}},
				Limits:     domain.Limits{ContextWindow: 65536, MaxOutput: 8192},
			}
			e.setPolicy(domain.RoutingPolicy{FirstFrameTimeout: 60 * time.Second})
			sender := newCustomSender(e.sender)
			sender.handlers["a"] = func(ctx context.Context, _ egress.Request) (*egress.Response, error) {
				<-ctx.Done()
				return nil, &egress.Error{Kind: egress.KindInterrupted, MaybeSent: true, Err: context.Cause(ctx)}
			}
			e.router = NewRouter(e.routes, e.states, sender, e.chats, e.creds, e.images, e.usage.log(), true, noBackoff)

			start := time.Now()
			_, err := runFailover(t, e, nil, true)
			if !errors.Is(err, errSendTimeout) || time.Since(start) != imageTimeFloor {
				t.Fatalf("err=%v elapsed=%v, want errSendTimeout at %v", err, time.Since(start), imageTimeFloor)
			}
			if !slices.Equal(e.sender.channels(), []string{"a"}) || len(e.states.markLog()) != 0 {
				t.Fatalf("sends=%v marks=%v, want End on a without double billing", e.sender.channels(), e.states.markLog())
			}
		})
	})

	t.Run("non-idempotent image generation with MaybeSent=false switches on send_timeout", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			e := newBindEnv(t, "a", "b")
			e.routes.model.Caps = domain.Capabilities{
				Modalities: domain.Modalities{Out: []domain.Modality{domain.ModalityImage}},
				Limits:     domain.Limits{ContextWindow: 65536, MaxOutput: 8192},
			}
			e.setPolicy(domain.RoutingPolicy{FirstFrameTimeout: 60 * time.Second})
			sender := newCustomSender(e.sender)
			sender.handlers["a"] = func(ctx context.Context, _ egress.Request) (*egress.Response, error) {
				<-ctx.Done()
				return nil, &egress.Error{Kind: egress.KindUnreachable, MaybeSent: false, Err: context.Cause(ctx)}
			}
			e.router = NewRouter(e.routes, e.states, sender, e.chats, e.creds, e.images, e.usage.log(), true, noBackoff)

			var log noticeLog
			got, err := runFailover(t, e, &log, true)
			_, fallbacks := log.snapshot()
			if err != nil || got != "ok" || !slices.Equal(e.sender.channels(), []string{"a", "b"}) {
				t.Fatalf("reply=%q err=%v sends=%v, want failover to b", got, err, e.sender.channels())
			}
			if len(fallbacks) != 1 || fallbacks[0].Reason != domain.ReasonSendTimeout || len(e.states.markLog()) != 0 {
				t.Fatalf("fallbacks=%+v marks=%v", fallbacks, e.states.markLog())
			}
		})
	})
}

// beginTimeoutError anchors tie arbitration to responseWaitStart rather than
// attempt start, so slow uploads do not falsely upgrade a shorter deployment
// response timeout into a blamed routing first-frame redline.
func TestBeginTimeoutErrorAnchoredToResponseWaitStart(t *testing.T) {
	t.Run("shorter deployment response timeout after slow upload stays errResponseTimeout", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			e := newBindEnv(t, "a", "b")
			e.setPolicy(domain.RoutingPolicy{FirstFrameTimeout: 60 * time.Second})
			sender := newCustomSender(e.sender)
			sender.handlers["a"] = func(ctx context.Context, _ egress.Request) (*egress.Response, error) {
				if err := waitVirtual(ctx, 15*time.Second); err != nil {
					return nil, err
				}
				egress.ObservationFrom(ctx).RecordWrote(time.Now())
				<-ctx.Done()
				return nil, &egress.Error{Kind: egress.KindInterrupted, MaybeSent: true, Err: context.Cause(ctx)}
			}
			rp := domain.RetryPolicy{AttemptLimits: domain.AttemptLimits{FirstFrameTimeout: 20 * time.Second}, MaxRetries: 0}
			e.router = NewRouter(e.routes, e.states, sender, e.chats, e.creds, e.images, e.usage.log(), true, WithRetryPolicy(rp), noBackoff)

			start := time.Now()
			var log noticeLog
			got, err := runFailover(t, e, &log, true)
			_, fallbacks := log.snapshot()
			// Upload 15s + deployment post-write wait 20s = 35s; route redline is 60s post-write.
			if err != nil || got != "ok" || time.Since(start) != 35*time.Second {
				t.Fatalf("reply=%q err=%v elapsed=%v, want ok at 35s", got, err, time.Since(start))
			}
			if len(fallbacks) != 1 || !errors.Is(fallbacks[0].Err, errResponseTimeout) {
				t.Fatalf("fallbacks = %+v, want errResponseTimeout", fallbacks)
			}
		})
	})

	t.Run("equal limits after slow upload resolve deterministically to errFirstFrameTimeout", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			e := newBindEnv(t, "a", "b")
			e.setPolicy(domain.RoutingPolicy{FirstFrameTimeout: 20 * time.Second})
			sender := newCustomSender(e.sender)
			sender.handlers["a"] = func(ctx context.Context, _ egress.Request) (*egress.Response, error) {
				if err := waitVirtual(ctx, 15*time.Second); err != nil {
					return nil, err
				}
				egress.ObservationFrom(ctx).RecordWrote(time.Now())
				<-ctx.Done()
				return nil, &egress.Error{Kind: egress.KindInterrupted, MaybeSent: true, Err: context.Cause(ctx)}
			}
			rp := domain.RetryPolicy{AttemptLimits: domain.AttemptLimits{FirstFrameTimeout: 20 * time.Second}, MaxRetries: 2}
			e.router = NewRouter(e.routes, e.states, sender, e.chats, e.creds, e.images, e.usage.log(), true, WithRetryPolicy(rp), noBackoff)

			start := time.Now()
			var log noticeLog
			got, err := runFailover(t, e, &log, true)
			_, fallbacks := log.snapshot()
			if err != nil || got != "ok" || time.Since(start) != 35*time.Second {
				t.Fatalf("reply=%q err=%v elapsed=%v, want ok at 35s", got, err, time.Since(start))
			}
			if len(fallbacks) != 1 || fallbacks[0].Reason != domain.ReasonFirstFrameTimeout || !errors.Is(fallbacks[0].Err, errFirstFrameTimeout) {
				t.Fatalf("fallbacks = %+v, want ReasonFirstFrameTimeout", fallbacks)
			}
		})
	})
}

// Registering the unified two-stage stop in untilResult before entering the
// SDK ensures resultInHand stops both stages before image URL download starts,
// even when upload completed shortly before resultInHand.
func TestImageOutputResultInHandStopsUnifiedLifecycle(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		e := newBindEnv(t, "a")
		e.routes.model.Caps = domain.Capabilities{
			Modalities: domain.Modalities{Out: []domain.Modality{domain.ModalityImage}},
			Limits:     domain.Limits{ContextWindow: 65536, MaxOutput: 8192},
		}
		e.setPolicy(domain.RoutingPolicy{FirstFrameTimeout: 60 * time.Second})
		rp := domain.RetryPolicy{AttemptLimits: domain.AttemptLimits{FirstFrameTimeout: 60 * time.Second}}
		// Reply takes 170s after write (under 180s imageTimeFloor), then
		// FetchImage downloads for 30s (total 200s > 180s, under the 60s
		// download timeout): resultInHand must stop Stage 2 before 180s.
		e.router = NewRouter(e.routes, e.states, imageUpstream(e, 170*time.Second, 30*time.Second), &imageChats{}, e.creds, e.images,
			e.usage.log(), true, WithRetryPolicy(rp), noBackoff)

		start := time.Now()
		b, err := e.router.Bind(t.Context(), e.spec)
		if err != nil {
			t.Fatal(err)
		}
		defer b.Release()
		out, err := b.Model.Generate(t.Context(), []*llm.Message{llm.UserMessage("draw")})
		if err != nil || out == nil || time.Since(start) != 200*time.Second {
			t.Fatalf("out=%v err=%v elapsed=%v, want success at 200s", out, err, time.Since(start))
		}
	})
}

// Aggregate channels exclude Stage-1 send duration from c.innerStarted across
// failure and success exits, and preserve send_timeout when every inner source
// stalls during sending so the outer chain neither retries nor blames it.
func TestAggregateChannelSendShiftAndSendTimeout(t *testing.T) {
	newAgg := func(t *testing.T, sources []SystemChannel, inner domain.RetryPolicy) (*bindEnv, []string) {
		t.Helper()
		e := newBindEnv(t, "own")
		s, err := NewSystemChannels([]SystemChannel{{
			ID: "public", Models: []SystemListing{{Model: "m1"}}, Retry: &inner, Sources: sources,
		}}, nil)
		if err != nil {
			t.Fatal(err)
		}
		e.routes.order = []domain.ChannelID{"managed:public", "own"}
		return e, firstGroupSourceKeys(s)
	}

	t.Run("failed source send duration shifts innerStarted so next source keeps full TTFT budget", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			list := []SystemListing{{Model: "m1"}}
			sources := []SystemChannel{
				{ID: "s1", Format: domain.FormatOpenAI, BaseURL: "https://one.example", Key: kernel.NewSecret("one"), Models: list},
				{ID: "s2", Format: domain.FormatOpenAI, BaseURL: "https://two.example", Key: kernel.NewSecret("two"), Models: list},
			}
			inner := domain.RetryPolicy{AttemptLimits: domain.AttemptLimits{FirstFrameTimeout: 30 * time.Second}, MaxRetries: 0}
			e, keys := newAgg(t, sources, inner)
			sys, err := NewSystemChannels([]SystemChannel{{ID: "public", Models: list, Retry: &inner, Sources: sources}}, nil)
			if err != nil {
				t.Fatal(err)
			}
			sender := newCustomSender(e.sender)
			sender.handlers[keys[0]] = func(ctx context.Context, _ egress.Request) (*egress.Response, error) {
				if err := waitVirtual(ctx, 25*time.Second); err != nil {
					return nil, err
				}
				return nil, &egress.Error{Kind: egress.KindUnreachable, MaybeSent: false, Err: errors.New("dial reset")}
			}
			sender.handlers[keys[1]] = func(ctx context.Context, _ egress.Request) (*egress.Response, error) {
				if err := waitVirtual(ctx, 25*time.Second); err != nil {
					return nil, err
				}
				egress.ObservationFrom(ctx).RecordWrote(time.Now())
				if err := waitVirtual(ctx, 15*time.Second); err != nil {
					return nil, err
				}
				return &egress.Response{Status: 200, Body: func(yield func([]byte, error) bool) {
					yield([]byte("from-s2"), nil)
				}}, nil
			}
			e.setPolicy(domain.RoutingPolicy{SlowTTFT: 20 * time.Second, FirstFrameTimeout: 40 * time.Second})
			e.router = NewRouter(e.routes, e.states, sender, e.chats, e.creds, e.images, e.usage.log(), true, WithSystem(sys), noBackoff)

			start := time.Now()
			var log noticeLog
			got, err := runFailover(t, e, &log, true)
			retries, fallbacks := log.snapshot()
			if err != nil || got != "from-s2" || time.Since(start) != 65*time.Second {
				t.Fatalf("reply=%q err=%v elapsed=%v, want from-s2 at 65s", got, err, time.Since(start))
			}
			if len(retries) != 0 || len(fallbacks) != 0 {
				t.Fatalf("retries=%+v fallbacks=%+v, want no SlowTTFT or outer fallback", retries, fallbacks)
			}
		})
	})

	t.Run("all-sources send_timeout switches outer channel unblamed without retries", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			list := []SystemListing{{Model: "m1"}}
			sources := []SystemChannel{
				{ID: "s1", Format: domain.FormatOpenAI, BaseURL: "https://one.example", Key: kernel.NewSecret("one"), Models: list},
			}
			inner := domain.RetryPolicy{AttemptLimits: domain.AttemptLimits{FirstFrameTimeout: 30 * time.Second}, MaxRetries: 2}
			e, keys := newAgg(t, sources, inner)
			sys, err := NewSystemChannels([]SystemChannel{{ID: "public", Models: list, Retry: &inner, Sources: sources}}, nil)
			if err != nil {
				t.Fatal(err)
			}
			sender := newCustomSender(e.sender)
			sender.handlers[keys[0]] = func(ctx context.Context, _ egress.Request) (*egress.Response, error) {
				<-ctx.Done()
				return nil, &egress.Error{Kind: egress.KindInterrupted, MaybeSent: true, Err: context.Cause(ctx)}
			}
			e.setPolicy(domain.RoutingPolicy{FirstFrameTimeout: 60 * time.Second})
			e.router = NewRouter(e.routes, e.states, sender, e.chats, e.creds, e.images, e.usage.log(), true,
				WithSystem(sys), WithRetryPolicy(domain.RetryPolicy{MaxRetries: 2}), noBackoff)

			start := time.Now()
			var log noticeLog
			got, err := runFailover(t, e, &log, true)
			retries, fallbacks := log.snapshot()
			if err != nil || got != "ok" || time.Since(start) != 30*time.Second {
				t.Fatalf("reply=%q err=%v elapsed=%v, want ok at 30s", got, err, time.Since(start))
			}
			if !slices.Equal(e.sender.channels(), []string{keys[0], "own"}) || len(retries) != 0 {
				t.Fatalf("sends=%v retries=%+v", e.sender.channels(), retries)
			}
			if len(fallbacks) != 1 || fallbacks[0].Reason != domain.ReasonSendTimeout || !errors.Is(fallbacks[0].Err, errSendTimeout) {
				t.Fatalf("fallbacks = %+v, want ReasonSendTimeout", fallbacks)
			}
			if len(e.states.markLog()) != 0 {
				t.Fatalf("marks = %v, want unblamed", e.states.markLog())
			}
		})
	})

	t.Run("slow ttft during inner backoff emits structured backoff log", func(t *testing.T) {
		h := &captureLogHandler{}
		prev := slog.Default()
		slog.SetDefault(slog.New(h))
		t.Cleanup(func() { slog.SetDefault(prev) })

		synctest.Test(t, func(t *testing.T) {
			list := []SystemListing{{Model: "m1"}}
			sources := []SystemChannel{
				{ID: "s1", Format: domain.FormatOpenAI, BaseURL: "https://one.example", Key: kernel.NewSecret("one"), Models: list},
			}
			inner := domain.RetryPolicy{
				MaxRetries:   2,
				InitialDelay: 15 * time.Second,
				MaxDelay:     15 * time.Second,
			}
			e, keys := newAgg(t, sources, inner)
			sys, err := NewSystemChannels([]SystemChannel{{ID: "public", Models: list, Retry: &inner, Sources: sources}}, nil)
			if err != nil {
				t.Fatal(err)
			}
			sender := newCustomSender(e.sender)
			sender.handlers[keys[0]] = func(ctx context.Context, _ egress.Request) (*egress.Response, error) {
				egress.ObservationFrom(ctx).RecordWrote(time.Now())
				return &egress.Response{Status: 503, Body: func(yield func([]byte, error) bool) {
					yield([]byte("busy"), nil)
				}}, nil
			}
			e.setPolicy(domain.RoutingPolicy{SlowTTFT: 10 * time.Second, SlowTTFTAuto: true, FirstFrameTimeout: 60 * time.Second})
			e.router = NewRouter(e.routes, e.states, sender, e.chats, e.creds, e.images, e.usage.log(), true,
				WithSystem(sys), WithClock(wallclock.Clock{}), WithBackoff(func(int) time.Duration { return 15 * time.Second }))

			got, err := runFailover(t, e, nil, true)
			if err != nil || got != "ok" {
				t.Fatalf("reply=%q err=%v, want ok on backup after backoff slow ttft", got, err)
			}
			rec, ok := h.find("model slow ttft")
			if !ok {
				t.Fatal("missing structured 'model slow ttft' log during inner backoff")
			}
			if rec.attrs["phase"] != "backoff" || rec.attrs["auto_switch"] != true ||
				rec.attrs["req_bytes"] != int64(0) || rec.attrs["conn_ms"] != int64(-1) ||
				rec.attrs["wrote_ms"] != int64(-1) || rec.attrs["head_ms"] != int64(-1) ||
				rec.attrs["elapsed_ms"] != int64(10000) || rec.attrs["conn_reused"] != false {
				t.Fatalf("unexpected backoff slow ttft log attrs: %+v", rec.attrs)
			}
		})
	})
}

type capturedRecord struct {
	msg   string
	attrs map[string]any
}

type captureLogHandler struct {
	mu      sync.Mutex
	records []capturedRecord
}

func (h *captureLogHandler) Enabled(context.Context, slog.Level) bool { return true }
func (h *captureLogHandler) Handle(_ context.Context, r slog.Record) error {
	m := map[string]any{}
	r.Attrs(func(a slog.Attr) bool {
		m[a.Key] = a.Value.Any()
		return true
	})
	h.mu.Lock()
	h.records = append(h.records, capturedRecord{msg: r.Message, attrs: m})
	h.mu.Unlock()
	return nil
}
func (h *captureLogHandler) WithAttrs([]slog.Attr) slog.Handler { return h }
func (h *captureLogHandler) WithGroup(string) slog.Handler      { return h }

func (h *captureLogHandler) find(msg string) (capturedRecord, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, r := range h.records {
		if r.msg == msg {
			return r, true
		}
	}
	return capturedRecord{}, false
}

// Structured logs on SlowTTFT and failure include staged transport timing
// fields and flag wrote_unobserved=true when a response head arrived without
// observing write completion (such as a protocol 1.3 daemon).
func TestStructuredTimingLogsOnFailureAndSlowTTFT(t *testing.T) {
	h := &captureLogHandler{}
	prev := slog.Default()
	slog.SetDefault(slog.New(h))
	t.Cleanup(func() { slog.SetDefault(prev) })

	synctest.Test(t, func(t *testing.T) {
		e := newBindEnv(t, "a", "b")
		e.setPolicy(domain.RoutingPolicy{SlowTTFT: 10 * time.Second, FirstFrameTimeout: 25 * time.Second})
		sender := newCustomSender(e.sender)
		sender.handlers["a"] = func(ctx context.Context, _ egress.Request) (*egress.Response, error) {
			obs := egress.ObservationFrom(ctx)
			obs.RecordStart(time.Now())
			if err := waitVirtual(ctx, 2*time.Second); err != nil {
				return nil, err
			}
			obs.RecordConn(time.Now(), true)
			if err := waitVirtual(ctx, 3*time.Second); err != nil {
				return nil, err
			}
			// Simulate protocol 1.3 daemon: unobserved single-stage fallback, then head at 5s.
			obs.MarkWroteUnobserved()
			obs.RecordHead(time.Now())
			return &egress.Response{Status: 200, Body: func(yield func([]byte, error) bool) {
				<-ctx.Done()
				yield(nil, context.Cause(ctx))
			}}, nil
		}
		e.router = NewRouter(e.routes, e.states, sender, e.chats, e.creds, e.images, e.usage.log(), true, noBackoff)

		start := time.Now()
		got, err := runFailover(t, e, nil, true)
		if err != nil || got != "ok" || time.Since(start) != 25*time.Second {
			t.Fatalf("reply=%q err=%v elapsed=%v, want single-stage ok at 25s", got, err, time.Since(start))
		}
	})

	for _, msg := range []string{"model slow ttft", "model call failed"} {
		rec, ok := h.find(msg)
		if !ok {
			t.Fatalf("missing log record %q", msg)
		}
		for _, key := range []string{"req_bytes", "phase", "conn_ms", "wrote_ms", "head_ms", "elapsed_ms", "conn_reused", "wrote_unobserved"} {
			if _, ok := rec.attrs[key]; !ok {
				t.Errorf("%q missing attr %q in %+v", msg, key, rec.attrs)
			}
		}
		if rec.attrs["phase"] != "head" || rec.attrs["wrote_ms"] != int64(-1) || rec.attrs["wrote_unobserved"] != true || rec.attrs["conn_reused"] != true {
			t.Errorf("%q unexpected attrs: %+v", msg, rec.attrs)
		}
	}
}

// A protocol < 1.4 daemon that cannot emit write progress falls back to
// single-stage timing anchored to attempt start: SlowTTFT and blamed
// FirstFrameTimeout fire on schedule even on a pre-head stall (never
// send_timeout), slow unobserved headers do not double-count timeouts, and
// logs report wrote_unobserved=true without fabricating WroteAt.
func TestProto13UnobservedFallbackUsesSingleStageTiming(t *testing.T) {
	t.Run("pre-head stall triggers SlowTTFT and blamed FirstFrameTimeout with wrote_unobserved", func(t *testing.T) {
		h := &captureLogHandler{}
		prev := slog.Default()
		slog.SetDefault(slog.New(h))
		t.Cleanup(func() { slog.SetDefault(prev) })

		synctest.Test(t, func(t *testing.T) {
			e := newBindEnv(t, "a", "b")
			e.onMachine("m1", "a")
			e.setPolicy(domain.RoutingPolicy{SlowTTFT: 10 * time.Second, FirstFrameTimeout: 25 * time.Second})
			sender := newCustomSender(e.sender)
			var gotTiming egress.ObservationTiming
			sender.handlers["a"] = func(ctx context.Context, _ egress.Request) (*egress.Response, error) {
				obs := egress.ObservationFrom(ctx)
				obs.RecordStart(time.Now())
				// MachineSender signals unobserved fallback immediately for protocol < 1.4.
				obs.MarkWroteUnobserved()
				<-ctx.Done()
				gotTiming = obs.Timing()
				return nil, &egress.Error{Kind: egress.KindInterrupted, MaybeSent: true, Err: context.Cause(ctx)}
			}
			e.router = NewRouter(e.routes, e.states, sender, e.chats, e.creds, e.images, e.usage.log(), true, noBackoff)

			start := time.Now()
			var log noticeLog
			got, err := runFailover(t, e, &log, true)
			elapsed := time.Since(start)
			retries, fallbacks := log.snapshot()
			if err != nil || got != "ok" || elapsed != 25*time.Second {
				t.Fatalf("reply=%q err=%v elapsed=%v, want ok at 25s", got, err, elapsed)
			}
			if len(retries) != 1 || retries[0].Reason != RetrySlowTTFT {
				t.Fatalf("retries = %+v, want one RetrySlowTTFT", retries)
			}
			if len(fallbacks) != 1 || fallbacks[0].Reason != domain.ReasonFirstFrameTimeout || !errors.Is(fallbacks[0].Err, errFirstFrameTimeout) {
				t.Fatalf("fallbacks = %+v, want ReasonFirstFrameTimeout", fallbacks)
			}
			if marks := e.states.markLog(); !slices.Equal(marks, []string{"failed a|up-a"}) {
				t.Fatalf("marks = %v, want blame on a", marks)
			}
			if !gotTiming.WroteUnobserved || !gotTiming.WroteAt.IsZero() {
				t.Fatalf("timing = %+v, want WroteUnobserved=true WroteAt=zero", gotTiming)
			}
		})

		for _, msg := range []string{"model slow ttft", "model call failed"} {
			rec, ok := h.find(msg)
			if !ok {
				t.Fatalf("missing log record %q", msg)
			}
			if rec.attrs["wrote_unobserved"] != true || rec.attrs["wrote_ms"] != int64(-1) {
				t.Errorf("%q attrs = %+v, want wrote_unobserved=true wrote_ms=-1", msg, rec.attrs)
			}
		}
	})

	t.Run("slow unobserved head subtracts prior wait from deployment response limit too", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			e := newBindEnv(t, "a", "b")
			e.setPolicy(domain.RoutingPolicy{SlowTTFT: 10 * time.Second, FirstFrameTimeout: 25 * time.Second})
			sender := newCustomSender(e.sender)
			sender.handlers["a"] = func(ctx context.Context, _ egress.Request) (*egress.Response, error) {
				if err := waitVirtual(ctx, 8*time.Second); err != nil {
					return nil, err
				}
				return &egress.Response{Status: 200, Body: func(yield func([]byte, error) bool) {
					<-ctx.Done()
					yield(nil, context.Cause(ctx))
				}}, nil
			}
			rp := domain.RetryPolicy{AttemptLimits: domain.AttemptLimits{FirstFrameTimeout: 15 * time.Second}, MaxRetries: 0}
			e.router = NewRouter(e.routes, e.states, sender, e.chats, e.creds, e.images, e.usage.log(), true, WithRetryPolicy(rp), noBackoff)

			start := time.Now()
			var log noticeLog
			got, err := runFailover(t, e, &log, true)
			elapsed := time.Since(start)
			retries, fallbacks := log.snapshot()
			if err != nil || got != "ok" || elapsed != 15*time.Second {
				t.Fatalf("reply=%q err=%v elapsed=%v, want single-stage ok at 15s", got, err, elapsed)
			}
			if len(retries) != 1 || retries[0].Reason != RetrySlowTTFT {
				t.Fatalf("retries = %+v, want one RetrySlowTTFT at 10s", retries)
			}
			if len(fallbacks) != 1 || !errors.Is(fallbacks[0].Err, errResponseTimeout) {
				t.Fatalf("fallbacks = %+v, want errResponseTimeout", fallbacks)
			}
		})
	})
}

// A Stage-1 dial or upload error occurring after SlowTTFT (with SlowTTFTAuto
// enabled) must never wake Stage 2 or overwrite the real transport error with
// errSlowTTFT, and an early response head (such as HTTP 413) after a slow
// upload anchors Stage 2 to head arrival rather than request start.
func TestStage1ErrorAndEarly413DoNotFalselyTriggerSlowTTFT(t *testing.T) {
	t.Run("Stage-1 transport error after SlowTTFT preserves real error without SlowTTFT", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			e := newBindEnv(t, "a", "b")
			e.setPolicy(domain.RoutingPolicy{
				SlowTTFT:          20 * time.Second,
				SlowTTFTAuto:      true,
				FirstFrameTimeout: 60 * time.Second,
			})
			dialErr := errors.New("dial tcp: connection reset during upload")
			sender := newCustomSender(e.sender)
			sender.handlers["a"] = func(ctx context.Context, _ egress.Request) (*egress.Response, error) {
				if err := waitVirtual(ctx, 25*time.Second); err != nil {
					return nil, err
				}
				return nil, &egress.Error{Kind: egress.KindUnreachable, MaybeSent: false, Err: dialErr}
			}
			rp := domain.RetryPolicy{MaxRetries: 0}
			e.router = NewRouter(e.routes, e.states, sender, e.chats, e.creds, e.images, e.usage.log(), true, WithRetryPolicy(rp), noBackoff)

			start := time.Now()
			var log noticeLog
			got, err := runFailover(t, e, &log, true)
			retries, fallbacks := log.snapshot()
			if err != nil || got != "ok" || time.Since(start) != 25*time.Second {
				t.Fatalf("reply=%q err=%v elapsed=%v, want ok at 25s", got, err, time.Since(start))
			}
			if len(retries) != 0 {
				t.Fatalf("retries = %+v, want no SlowTTFT notice", retries)
			}
			if len(fallbacks) != 1 || fallbacks[0].Reason != domain.ReasonRetriesExhausted || !errors.Is(fallbacks[0].Err, dialErr) {
				t.Fatalf("fallbacks = %+v, want ReasonRetriesExhausted wrapping dialErr (not SlowTTFT)", fallbacks)
			}
		})
	})

	t.Run("early 413 response head after slow upload anchors Stage 2 to head arrival", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			e := newBindEnv(t, "a", "b")
			e.setPolicy(domain.RoutingPolicy{
				SlowTTFT:          20 * time.Second,
				SlowTTFTAuto:      true,
				FirstFrameTimeout: 60 * time.Second,
			})
			sender := newCustomSender(e.sender)
			sender.handlers["a"] = func(ctx context.Context, _ egress.Request) (*egress.Response, error) {
				if err := waitVirtual(ctx, 25*time.Second); err != nil {
					return nil, err
				}
				// Early 413 calls RecordHead without RecordWrote.
				egress.ObservationFrom(ctx).RecordHead(time.Now())
				return &egress.Response{Status: 413, Body: func(yield func([]byte, error) bool) {
					yield([]byte("payload too large"), nil)
				}}, nil
			}
			rp := domain.RetryPolicy{MaxRetries: 0}
			e.router = NewRouter(e.routes, e.states, sender, e.chats, e.creds, e.images, e.usage.log(), true, WithRetryPolicy(rp), noBackoff)

			var log noticeLog
			_, err := runFailover(t, e, &log, true)
			retries, fallbacks := log.snapshot()
			if errors.Is(err, errSlowTTFT) || len(retries) != 0 {
				t.Fatalf("err=%v retries=%+v, early 413 must not trigger SlowTTFT", err, retries)
			}
			for _, fb := range fallbacks {
				if fb.Reason == domain.ReasonSlowTTFT {
					t.Fatalf("fallbacks = %+v, early 413 must not switch on ReasonSlowTTFT", fallbacks)
				}
			}
		})
	})
}

// A Stage-1 send_timeout caused by a mid-flight machine disconnect retries on
// the same computer first even when a backup exists, recovering if the
// computer reconnects and immediately failing over (skipping same-computer
// siblings with zero extra backoff) once reconnect grace expires.
func TestStage1SendTimeoutExecutorLostReconnectAndGraceExpiry(t *testing.T) {
	lostErr := &egress.Error{Kind: egress.KindInterrupted, MaybeSent: true, Reason: egress.ReasonExecutorLost}
	offlineErr := &egress.Error{Kind: egress.KindNotReady, MaybeSent: false, Reason: egress.ReasonMachineOffline}
	policy := domain.RoutingPolicy{SlowTTFT: 20 * time.Second, FirstFrameTimeout: 60 * time.Second}
	hourBackoff := Option(func(o *control.Config) {
		o.Backoff = func(int) time.Duration { return time.Hour }
		if o.Clock == nil {
			o.Clock = wallclock.Clock{}
		}
	})

	t.Run("recovers on reconnect within grace without touching backup", func(t *testing.T) {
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
					// No RecordWrote: hits Stage-1 errSendTimeout at 60s.
					<-ctx.Done()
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
			if err != nil || got != "ok" || time.Since(start) != 60*time.Second {
				t.Fatalf("reply=%q err=%v elapsed=%v, want ok at 60s", got, err, time.Since(start))
			}
			if !slices.Equal(e.sender.channels(), []string{"a", "a"}) || len(fallbacks) != 0 || len(e.states.markLog()) != 0 {
				t.Fatalf("sends=%v fallbacks=%+v marks=%v", e.sender.channels(), fallbacks, e.states.markLog())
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

	t.Run("fails over immediately to backup skipping sibling once grace expires", func(t *testing.T) {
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
					// No RecordWrote: hits Stage-1 errSendTimeout at 60s.
					<-ctx.Done()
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
				t.Fatalf("reply=%q err=%v elapsed=%v, want immediate failover at 60s", got, err, time.Since(start))
			}
			if !slices.Equal(e.sender.channels(), []string{"a", "a", "b"}) {
				t.Fatalf("sends = %v, want [a a b]", e.sender.channels())
			}
			if len(fallbacks) != 1 || fallbacks[0].From != ref("a") || fallbacks[0].To != ref("b") ||
				fallbacks[0].Reason != domain.ReasonMachineUnavailable || len(e.states.markLog()) != 0 {
				t.Fatalf("fallbacks=%+v marks=%v", fallbacks, e.states.markLog())
			}
		})
	})
}
