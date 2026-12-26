package app

import (
	"bytes"
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/cloudwego/eino/adk"
	einomodel "github.com/cloudwego/eino/components/model"
	"github.com/cloudwego/eino/schema"

	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/model/domain"
	"github.com/mochyai/mochy/internal/obs"
	"github.com/mochyai/mochy/internal/testkit/logicalclock"
	usageapp "github.com/mochyai/mochy/internal/usage/app"
)

func scrapeMetrics(m *obs.Metrics) string {
	var buf bytes.Buffer
	m.WritePrometheus(&buf)
	return buf.String()
}

func assertMetricLine(t *testing.T, prom, want string) {
	t.Helper()
	for line := range strings.SplitSeq(prom, "\n") {
		if line == want {
			return
		}
	}
	t.Fatalf("missing metric line %q\nfull output:\n%s", want, prom)
}

func assertNoMetricPrefix(t *testing.T, prom, prefix string) {
	t.Helper()
	for line := range strings.SplitSeq(prom, "\n") {
		if strings.HasPrefix(line, prefix) {
			t.Fatalf("unexpected metric line %q\nfull output:\n%s", line, prom)
		}
	}
}

func newMetricsEnv(t *testing.T, clock *logicalclock.Clock, m *obs.Metrics, chans ...domain.ChannelID) *bindEnv {
	t.Helper()
	e := newBindEnv(t, chans...)
	e.router = NewRouter(e.routes, e.states, e.sender, e.chats, e.creds, e.images, e.usage.log(), true,
		noBackoff, WithClock(clock), WithMetrics(m))
	return e
}

func TestMetricsStreamSuccess(t *testing.T) {
	t.Parallel()
	t0 := time.Date(2026, 7, 1, 10, 0, 0, 0, time.UTC)
	clock := logicalclock.New(t0)
	m := obs.NewMetrics(obs.Config{Now: clock.Now})
	e := newMetricsEnv(t, clock, m, "chan-alpha")
	e.sender.script["chan-alpha"] = []reply{{status: 200, body: []string{"hel", "lo"}}}
	e.chats.frames = []*schema.TokenUsage{{
		PromptTokens:            120,
		PromptTokenDetails:      schema.PromptTokenDetails{CachedTokens: 30},
		CompletionTokens:        45,
		CompletionTokensDetails: schema.CompletionTokensDetails{ReasoningTokens: 15},
		TotalTokens:             165,
	}}

	var inflightDuringSend string
	e.sender.onSend = func() {
		inflightDuringSend = scrapeMetrics(m)
		clock.AdvanceTo(t0.Add(400 * time.Millisecond))
	}

	b, err := e.router.Bind(context.Background(), e.spec)
	if err != nil {
		t.Fatal(err)
	}
	defer b.Release()

	sr, err := b.Model.Stream(context.Background(), []*schema.Message{schema.UserMessage("hi")})
	if err != nil {
		t.Fatal(err)
	}
	assertMetricLine(t, inflightDuringSend, `mochy_model_inflight_attempts{format="openai",location="server"} 1`)
	assertMetricLine(t, scrapeMetrics(m), `mochy_model_inflight_attempts{format="openai",location="server"} 1`)

	// First chunk already received in begin; advance clock before reading rest to EOF.
	first, err := sr.Recv()
	if err != nil || first.Content != "hel" {
		t.Fatalf("first chunk = (%+v, %v), want hel", first, err)
	}
	clock.AdvanceTo(t0.Add(1500 * time.Millisecond))
	for {
		_, err := sr.Recv()
		if err != nil {
			break
		}
	}
	sr.Close()

	prom := scrapeMetrics(m)
	assertMetricLine(t, prom, `mochy_model_inflight_attempts{format="openai",location="server"} 0`)
	assertMetricLine(t, prom, `mochy_model_ttft_seconds_bucket{format="openai",location="server",le="0.25"} 0`)
	assertMetricLine(t, prom, `mochy_model_ttft_seconds_bucket{format="openai",location="server",le="0.5"} 1`)
	assertMetricLine(t, prom, `mochy_model_ttft_seconds_sum{format="openai",location="server"} 0.4`)
	assertMetricLine(t, prom, `mochy_model_ttft_seconds_count{format="openai",location="server"} 1`)
	assertMetricLine(t, prom, `mochy_model_attempts_total{format="openai",location="server",mode="stream",outcome="succeeded",failure_class=""} 1`)
	assertMetricLine(t, prom, `mochy_model_attempt_duration_seconds_sum{format="openai",location="server",mode="stream",outcome="succeeded"} 1.5`)
	assertMetricLine(t, prom, `mochy_model_attempt_duration_seconds_count{format="openai",location="server",mode="stream",outcome="succeeded"} 1`)
	assertMetricLine(t, prom, `mochy_model_tokens_total{format="openai",direction="input"} 120`)
	assertMetricLine(t, prom, `mochy_model_tokens_total{format="openai",direction="output"} 45`)
	assertMetricLine(t, prom, `mochy_model_tokens_total{format="openai",direction="reasoning"} 15`)
	assertMetricLine(t, prom, `mochy_model_tokens_total{format="openai",direction="cache_read"} 30`)
	if strings.Contains(prom, "chan-alpha") {
		t.Fatalf("metrics leaked channel id:\n%s", prom)
	}
}

func TestMetricsGenerateSuccess(t *testing.T) {
	t.Parallel()
	t0 := time.Date(2026, 7, 1, 10, 0, 0, 0, time.UTC)
	clock := logicalclock.New(t0)
	m := obs.NewMetrics(obs.Config{Now: clock.Now})
	e := newMetricsEnv(t, clock, m, "chan-alpha")
	e.chats.frames = []*schema.TokenUsage{{
		PromptTokens:            80,
		PromptTokenDetails:      schema.PromptTokenDetails{CachedTokens: 20},
		CompletionTokens:        25,
		CompletionTokensDetails: schema.CompletionTokensDetails{ReasoningTokens: 5},
		TotalTokens:             105,
	}}

	var inflightDuringSend string
	e.sender.onSend = func() {
		inflightDuringSend = scrapeMetrics(m)
		clock.AdvanceTo(t0.Add(750 * time.Millisecond))
	}

	b, err := e.router.Bind(context.Background(), e.spec)
	if err != nil {
		t.Fatal(err)
	}
	defer b.Release()

	switches := 0
	got, err := agentRun(t, b, false, &switches)
	if err != nil || got != "ok" {
		t.Fatalf("agentRun = (%q, %v), want ok", got, err)
	}
	assertMetricLine(t, inflightDuringSend, `mochy_model_inflight_attempts{format="openai",location="server"} 1`)

	prom := scrapeMetrics(m)
	assertMetricLine(t, prom, `mochy_model_inflight_attempts{format="openai",location="server"} 0`)
	assertNoMetricPrefix(t, prom, "mochy_model_ttft_seconds")
	assertMetricLine(t, prom, `mochy_model_attempts_total{format="openai",location="server",mode="generate",outcome="succeeded",failure_class=""} 1`)
	assertMetricLine(t, prom, `mochy_model_attempt_duration_seconds_sum{format="openai",location="server",mode="generate",outcome="succeeded"} 0.75`)
	assertMetricLine(t, prom, `mochy_model_attempt_duration_seconds_count{format="openai",location="server",mode="generate",outcome="succeeded"} 1`)
	assertMetricLine(t, prom, `mochy_model_tokens_total{format="openai",direction="input"} 80`)
	assertMetricLine(t, prom, `mochy_model_tokens_total{format="openai",direction="output"} 25`)
	assertMetricLine(t, prom, `mochy_model_tokens_total{format="openai",direction="reasoning"} 5`)
	assertMetricLine(t, prom, `mochy_model_tokens_total{format="openai",direction="cache_read"} 20`)
}

func TestMetricsFailoverUpstreamError(t *testing.T) {
	t.Parallel()
	t0 := time.Date(2026, 7, 1, 10, 0, 0, 0, time.UTC)
	clock := logicalclock.New(t0)
	m := obs.NewMetrics(obs.Config{Now: clock.Now})
	e := newMetricsEnv(t, clock, m, "a", "b")
	// Cold channel "a" with healthy alternative "b" gets fast retries then switches.
	e.sender.script["a"] = failing(4, 500, "upstream down")

	b, err := e.router.Bind(context.Background(), e.spec)
	if err != nil {
		t.Fatal(err)
	}
	defer b.Release()

	switches := 0
	got, err := agentRun(t, b, true, &switches)
	if err != nil || got != "ok" {
		t.Fatalf("agentRun = (%q, %v), want ok after failover", got, err)
	}

	prom := scrapeMetrics(m)
	assertMetricLine(t, prom, `mochy_model_inflight_attempts{format="openai",location="server"} 0`)
	assertMetricLine(t, prom, `mochy_model_attempts_total{format="openai",location="server",mode="stream",outcome="failed",failure_class="unavailable"} 3`)
	assertMetricLine(t, prom, `mochy_model_attempts_total{format="openai",location="server",mode="stream",outcome="succeeded",failure_class=""} 1`)
	assertMetricLine(t, prom, `mochy_model_failovers_total{action="retry",reason="unavailable"} 2`)
	assertMetricLine(t, prom, `mochy_model_failovers_total{action="switch",reason="retries_exhausted"} 1`)
}

func TestMetricsFailoverSlowTTFT(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		t0 := time.Date(2026, 7, 1, 10, 0, 0, 0, time.UTC)
		clock := logicalclock.New(t0)
		m := obs.NewMetrics(obs.Config{Now: clock.Now})
		e := newMetricsEnv(t, clock, m, "a", "b")
		policy := domain.DefaultRoutingPolicy()
		policy.SlowTTFT = 5 * time.Second
		policy.SlowTTFTAuto = true
		policy.FirstFrameTimeout = 30 * time.Second
		e.routes.policy = &policy
		e.sender.hung = make(chan string, 1)
		e.sender.script["a"] = []reply{{hang: true}}

		b, err := e.router.Bind(context.Background(), e.spec)
		if err != nil {
			t.Fatal(err)
		}
		defer b.Release()

		type result struct {
			got string
			err error
		}
		done := make(chan result, 1)
		go func() {
			switches := 0
			got, err := agentRun(t, b, true, &switches)
			done <- result{got: got, err: err}
		}()

		if ch := <-e.sender.hung; ch != "a" {
			t.Fatalf("hung channel = %q, want a", ch)
		}
		// Wait until startWaitTimers has observed RecordWrote and armed slowTimer.
		synctest.Wait()
		assertMetricLine(t, scrapeMetrics(m), `mochy_model_inflight_attempts{format="openai",location="server"} 1`)
		clock.AdvanceTo(t0.Add(6 * time.Second))

		res := <-done
		if res.err != nil || res.got != "ok" {
			t.Fatalf("agentRun = (%q, %v), want ok after slow_ttft switch", res.got, res.err)
		}

		prom := scrapeMetrics(m)
		assertMetricLine(t, prom, `mochy_model_inflight_attempts{format="openai",location="server"} 0`)
		assertMetricLine(t, prom, `mochy_model_attempts_total{format="openai",location="server",mode="stream",outcome="failed",failure_class="unavailable"} 1`)
		assertMetricLine(t, prom, `mochy_model_attempts_total{format="openai",location="server",mode="stream",outcome="succeeded",failure_class=""} 1`)
		assertMetricLine(t, prom, `mochy_model_failovers_total{action="switch",reason="slow_ttft"} 1`)
	})
}

func TestMetricsFitOutputInflightBalanced(t *testing.T) {
	t.Parallel()
	for _, stream := range []bool{false, true} {
		mode := "generate"
		if stream {
			mode = "stream"
		}
		t.Run(mode, func(t *testing.T) {
			t0 := time.Date(2026, 7, 1, 10, 0, 0, 0, time.UTC)
			clock := logicalclock.New(t0)
			m := obs.NewMetrics(obs.Config{Now: clock.Now})
			e := newMetricsEnv(t, clock, m, "a", "b")
			e.chats.fit = 10760
			e.sender.script["a"] = []reply{{status: 400, body: []string{fitRejection}}}

			var inflightSnapshots []string
			e.sender.onSend = func() {
				inflightSnapshots = append(inflightSnapshots, scrapeMetrics(m))
			}

			b, err := e.router.Bind(context.Background(), e.spec)
			if err != nil {
				t.Fatal(err)
			}
			defer b.Release()

			switches := 0
			if _, err := agentRun(t, b, stream, &switches); err != nil {
				t.Fatalf("agentRun: %v", err)
			}
			if len(inflightSnapshots) != 2 {
				t.Fatalf("got %d sends, want 2", len(inflightSnapshots))
			}
			// Both the initial and reopened attempts must observe inflight == 1 (never 2).
			for _, snap := range inflightSnapshots {
				assertMetricLine(t, snap, `mochy_model_inflight_attempts{format="openai",location="server"} 1`)
			}
			prom := scrapeMetrics(m)
			assertMetricLine(t, prom, `mochy_model_inflight_attempts{format="openai",location="server"} 0`)
			assertMetricLine(t, prom, `mochy_model_attempts_total{format="openai",location="server",mode="`+mode+`",outcome="failed",failure_class="context_overflow"} 1`)
			assertMetricLine(t, prom, `mochy_model_attempts_total{format="openai",location="server",mode="`+mode+`",outcome="succeeded",failure_class=""} 1`)
			assertNoMetricPrefix(t, prom, "mochy_model_failovers_total")
		})
	}

	t.Run("stream_partial_tokens", func(t *testing.T) {
		t0 := time.Date(2026, 7, 1, 10, 0, 0, 0, time.UTC)
		clock := logicalclock.New(t0)
		m := obs.NewMetrics(obs.Config{Now: clock.Now})
		e := newMetricsEnv(t, clock, m, "a", "b")
		e.chats.frames = []*schema.TokenUsage{{PromptTokens: 7, CompletionTokens: 1}}
		e.chats.streamErr = &OutputTooLong{MaxOutput: 10760, Err: errors.New(fitRejection)}
		e.sender.script["a"] = []reply{
			{status: 200, body: nil},
			{status: 200, body: []string{"ok"}},
		}

		sends := 0
		e.sender.onSend = func() {
			sends++
			if sends == 2 {
				e.chats.streamErr = nil
				e.chats.frames = []*schema.TokenUsage{{PromptTokens: 10, CompletionTokens: 4}}
			}
		}

		b, err := e.router.Bind(context.Background(), e.spec)
		if err != nil {
			t.Fatal(err)
		}
		defer b.Release()

		switches := 0
		if got, err := agentRun(t, b, true, &switches); err != nil || got != "ok" {
			t.Fatalf("agentRun = (%q, %v), want (\"ok\", nil)", got, err)
		}
		if sends != 2 {
			t.Fatalf("got %d sends, want 2", sends)
		}
		prom := scrapeMetrics(m)
		assertMetricLine(t, prom, `mochy_model_inflight_attempts{format="openai",location="server"} 0`)
		assertMetricLine(t, prom, `mochy_model_attempts_total{format="openai",location="server",mode="stream",outcome="failed",failure_class="context_overflow"} 1`)
		assertMetricLine(t, prom, `mochy_model_attempts_total{format="openai",location="server",mode="stream",outcome="succeeded",failure_class=""} 1`)
		assertMetricLine(t, prom, `mochy_model_tokens_total{format="openai",direction="input"} 17`)
		assertMetricLine(t, prom, `mochy_model_tokens_total{format="openai",direction="output"} 5`)
	})
}

func TestMetricsConsumerCloseRecordsCanceled(t *testing.T) {
	t.Parallel()
	t0 := time.Date(2026, 7, 1, 10, 0, 0, 0, time.UTC)
	clock := logicalclock.New(t0)
	m := obs.NewMetrics(obs.Config{Now: clock.Now})
	e := newBindEnv(t, "a")
	finished := make(chan struct{}, 1)
	uLog := e.usage.log()
	uLog.Finish = finishFunc(func(ctx context.Context, in usageapp.FinishInput) error {
		err := e.usage.finish(ctx, in)
		finished <- struct{}{}
		return err
	})
	e.router = NewRouter(e.routes, e.states, e.sender, e.chats, e.creds, e.images, uLog, true,
		noBackoff, WithClock(clock), WithMetrics(m))
	e.sender.script["a"] = []reply{{status: 200, body: []string{"one", "two", "three"}}}

	b, err := e.router.Bind(context.Background(), e.spec)
	if err != nil {
		t.Fatal(err)
	}
	defer b.Release()

	sr, err := b.Model.Stream(context.Background(), []*schema.Message{schema.UserMessage("hi")})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := sr.Recv(); err != nil {
		t.Fatal(err)
	}
	sr.Close()
	<-finished

	prom := scrapeMetrics(m)
	assertMetricLine(t, prom, `mochy_model_inflight_attempts{format="openai",location="server"} 0`)
	assertMetricLine(t, prom, `mochy_model_attempts_total{format="openai",location="server",mode="stream",outcome="canceled",failure_class="canceled"} 1`)
}

type spanCollector struct {
	mu    sync.Mutex
	spans []obs.SpanData
	ch    chan obs.SpanData
}

func newSpanCollector() *spanCollector {
	return &spanCollector{ch: make(chan obs.SpanData, 16)}
}

func (c *spanCollector) export(s obs.SpanData) {
	c.mu.Lock()
	c.spans = append(c.spans, s)
	c.mu.Unlock()
	select {
	case c.ch <- s:
	default:
	}
}

func (c *spanCollector) snapshot() []obs.SpanData {
	c.mu.Lock()
	defer c.mu.Unlock()
	return slices.Clone(c.spans)
}

func findSpanAttr(t *testing.T, attrs []obs.Attr, key string) (obs.Attr, bool) {
	t.Helper()
	for _, a := range attrs {
		if a.Key == key {
			return a, true
		}
	}
	return obs.Attr{}, false
}

func assertSpanStringAttr(t *testing.T, sp obs.SpanData, key, want string) {
	t.Helper()
	got, ok := findSpanAttr(t, sp.Attrs, key)
	if !ok || got.Kind != obs.AttrString || got.Str != want {
		t.Fatalf("span %q attr %q = (%+v, ok=%v), want string %q", sp.Name, key, got, ok, want)
	}
}

func assertSpanIntAttr(t *testing.T, sp obs.SpanData, key string, want int64) {
	t.Helper()
	got, ok := findSpanAttr(t, sp.Attrs, key)
	if !ok || got.Kind != obs.AttrInt || got.Int != want {
		t.Fatalf("span %q attr %q = (%+v, ok=%v), want int %d", sp.Name, key, got, ok, want)
	}
}

func assertSpanNoForbiddenValues(t *testing.T, sp obs.SpanData, forbidden ...string) {
	t.Helper()
	for _, bad := range forbidden {
		if strings.Contains(sp.Name, bad) || strings.Contains(sp.ErrMsg, bad) {
			t.Fatalf("span %q leaked %q in name/err (%q)", sp.Name, bad, sp.ErrMsg)
		}
		for _, a := range sp.Attrs {
			if a.Kind == obs.AttrString && strings.Contains(a.Str, bad) {
				t.Fatalf("span %q attr %q=%q leaked %q", sp.Name, a.Key, a.Str, bad)
			}
		}
	}
}

func agentRunContext(t *testing.T, ctx context.Context, b Bound, stream bool, switches *int) (string, error) {
	t.Helper()
	cfg := *b.Failover
	inner := cfg.GetFailoverModel
	cfg.GetFailoverModel = func(ctx context.Context, fc *adk.FailoverContext[*schema.Message]) (
		einomodel.BaseChatModel, []*schema.Message, error) {
		*switches++
		return inner(ctx, fc)
	}
	agent, err := adk.NewChatModelAgent(ctx, &adk.ChatModelAgentConfig{Name: "a", Description: "d",
		Model: b.Model, ModelFailoverConfig: &cfg})
	if err != nil {
		t.Fatal(err)
	}
	it := adk.NewRunner(ctx, adk.RunnerConfig{Agent: agent, EnableStreaming: stream}).Run(ctx, []*schema.Message{schema.UserMessage("hi")})
	var content string
	for {
		ev, ok := it.Next()
		if !ok {
			return content, nil
		}
		if ev.Err != nil {
			return content, ev.Err
		}
		if ev.Output != nil && ev.Output.MessageOutput != nil {
			m, err := ev.Output.MessageOutput.GetMessage()
			var again *adk.WillRetryError
			if errors.As(err, &again) {
				continue
			}
			if err != nil {
				return content, err
			}
			content = m.Content
		}
	}
}

func TestTraceStreamSuccess(t *testing.T) {
	t.Parallel()
	t0 := time.Date(2026, 7, 1, 10, 0, 0, 0, time.UTC)
	clock := logicalclock.New(t0)
	col := newSpanCollector()
	tracer := obs.NewTracer(obs.TracerConfig{Now: clock.Now, Export: col.export})

	e := newBindEnv(t, "chan-alpha")
	var beginSC, finishSC obs.SpanContext
	uLog := e.usage.log()
	uLog.Begin = beginFunc(func(ctx context.Context, in usageapp.BeginInput) error {
		beginSC = obs.SpanContextOf(ctx)
		return e.usage.begin(ctx, in)
	})
	uLog.Finish = finishFunc(func(ctx context.Context, in usageapp.FinishInput) error {
		finishSC = obs.SpanContextOf(ctx)
		return e.usage.finish(ctx, in)
	})
	e.router = NewRouter(e.routes, e.states, e.sender, e.chats, e.creds, e.images, uLog, true,
		noBackoff, WithClock(clock), WithTracer(tracer))
	e.sender.script["chan-alpha"] = []reply{{status: 200, body: []string{"hel", "lo"}}}
	e.chats.frames = []*schema.TokenUsage{{
		PromptTokens:     120,
		CompletionTokens: 45,
		TotalTokens:      165,
	}}
	e.sender.onSend = func() {
		clock.AdvanceTo(t0.Add(400 * time.Millisecond))
	}

	b, err := e.router.Bind(context.Background(), e.spec)
	if err != nil {
		t.Fatal(err)
	}
	defer b.Release()

	parentCtx, parentSpan := tracer.Start(context.Background(), "run.turn", obs.SpanKindInternal)
	parentSC := obs.SpanContextOf(parentCtx)

	sr, err := b.Model.Stream(parentCtx, []*schema.Message{schema.UserMessage("secret-prompt")})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := sr.Recv(); err != nil {
		t.Fatal(err)
	}
	clock.AdvanceTo(t0.Add(1500 * time.Millisecond))
	for {
		if _, err := sr.Recv(); err != nil {
			break
		}
	}
	sr.Close()
	parentSpan.End(nil)

	spans := col.snapshot()
	if len(spans) != 2 {
		t.Fatalf("got %d spans, want 2 (attempt + parent): %+v", len(spans), spans)
	}
	sp := spans[0]
	if sp.Name != "model.attempt openai" || sp.Kind != obs.SpanKindClient {
		t.Fatalf("span name/kind = %q/%d, want model.attempt openai / Client", sp.Name, sp.Kind)
	}
	if sp.TraceID != parentSC.TraceID || sp.ParentSpanID != parentSC.SpanID || sp.SpanID == parentSC.SpanID {
		t.Fatalf("span lineage mismatch: got %+v, parent %+v", sp, parentSC)
	}
	if sp.Err {
		t.Fatalf("span unexpectedly marked Err: %q", sp.ErrMsg)
	}
	if !sp.Start.Equal(t0) || !sp.End.Equal(t0.Add(1500*time.Millisecond)) {
		t.Fatalf("span times = [%v, %v], want [%v, %v]", sp.Start, sp.End, t0, t0.Add(1500*time.Millisecond))
	}
	assertSpanStringAttr(t, sp, "gen_ai.system", "openai")
	assertSpanStringAttr(t, sp, "gen_ai.request.model", "m1")
	assertSpanStringAttr(t, sp, "mochy.model.location", "server")
	assertSpanStringAttr(t, sp, "mochy.model.mode", "stream")
	assertSpanStringAttr(t, sp, "mochy.model.channel", "chan-alpha")
	assertSpanIntAttr(t, sp, "mochy.model.try", 1)
	if reqID, ok := findSpanAttr(t, sp.Attrs, "mochy.model.request_id"); !ok || reqID.Kind != obs.AttrString || reqID.Str == "" {
		t.Fatalf("span missing non-empty mochy.model.request_id: %+v", sp.Attrs)
	}
	assertSpanIntAttr(t, sp, "mochy.model.ttft_ms", 400)
	assertSpanStringAttr(t, sp, "mochy.model.outcome", "succeeded")
	assertSpanIntAttr(t, sp, "http.response.status_code", 200)
	assertSpanIntAttr(t, sp, "gen_ai.usage.input_tokens", 120)
	assertSpanIntAttr(t, sp, "gen_ai.usage.output_tokens", 45)
	assertSpanNoForbiddenValues(t, sp, "sk-chan-alpha", "secret-prompt", "hel", "lo")

	if beginSC.TraceID != sp.TraceID || beginSC.SpanID != sp.SpanID {
		t.Fatalf("usage.Begin SpanContext = %+v, want attempt (%s/%s)", beginSC, sp.TraceID, sp.SpanID)
	}
	if finishSC.TraceID != sp.TraceID || finishSC.SpanID != sp.SpanID {
		t.Fatalf("usage.Finish SpanContext = %+v, want attempt (%s/%s)", finishSC, sp.TraceID, sp.SpanID)
	}
	if len(e.sender.sent) != 1 || e.sender.sent[0].Header.Get("Traceparent") != "" {
		t.Fatalf("outbound request leaked traceparent header: %+v", e.sender.sent)
	}
}

func TestTraceFailoverAcrossChannels(t *testing.T) {
	t.Parallel()
	t0 := time.Date(2026, 7, 1, 10, 0, 0, 0, time.UTC)
	clock := logicalclock.New(t0)
	col := newSpanCollector()
	tracer := obs.NewTracer(obs.TracerConfig{Now: clock.Now, Export: col.export})

	e := newBindEnv(t, "chan-one", "chan-two")
	e.router = NewRouter(e.routes, e.states, e.sender, e.chats, e.creds, e.images, e.usage.log(), true,
		noBackoff, WithClock(clock), WithTracer(tracer), WithRetryPolicy(domain.RetryPolicy{MaxRetries: 0}))
	e.sender.script["chan-one"] = failing(1, 500, "upstream down")

	b, err := e.router.Bind(context.Background(), e.spec)
	if err != nil {
		t.Fatal(err)
	}
	defer b.Release()

	parentCtx, parentSpan := tracer.Start(context.Background(), "run.turn", obs.SpanKindInternal)
	parentSC := obs.SpanContextOf(parentCtx)

	switches := 0
	got, err := agentRunContext(t, parentCtx, b, true, &switches)
	if err != nil || got != "ok" {
		t.Fatalf("agentRunContext = (%q, %v), want ok after failover", got, err)
	}
	parentSpan.End(nil)

	spans := col.snapshot()
	if len(spans) != 3 {
		t.Fatalf("got %d spans, want 3 (2 attempts + parent): %+v", len(spans), spans)
	}
	first, second := spans[0], spans[1]
	for i, sp := range []obs.SpanData{first, second} {
		if sp.Kind != obs.SpanKindClient || sp.Name != "model.attempt openai" {
			t.Fatalf("attempt[%d] name/kind = %q/%d", i, sp.Name, sp.Kind)
		}
		if sp.TraceID != parentSC.TraceID || sp.ParentSpanID != parentSC.SpanID {
			t.Fatalf("attempt[%d] lineage = %+v, parent = %+v", i, sp, parentSC)
		}
		assertSpanNoForbiddenValues(t, sp, "sk-")
	}
	if first.SpanID == second.SpanID {
		t.Fatalf("expected distinct sibling span IDs, both = %q", first.SpanID)
	}
	if !first.Err {
		t.Fatalf("first failed attempt span Err = false, want true")
	}
	assertSpanStringAttr(t, first, "mochy.model.channel", "chan-one")
	assertSpanIntAttr(t, first, "mochy.model.try", 1)
	firstReqID, ok := findSpanAttr(t, first.Attrs, "mochy.model.request_id")
	if !ok || firstReqID.Kind != obs.AttrString || firstReqID.Str == "" {
		t.Fatalf("first span missing non-empty mochy.model.request_id: %+v", first.Attrs)
	}
	assertSpanStringAttr(t, first, "mochy.model.outcome", "failed")
	assertSpanStringAttr(t, first, "mochy.model.failure_class", string(domain.FailUnavailable))
	assertSpanIntAttr(t, first, "http.response.status_code", 500)

	if second.Err {
		t.Fatalf("second succeeded attempt span Err = true (%q), want false", second.ErrMsg)
	}
	assertSpanStringAttr(t, second, "mochy.model.channel", "chan-two")
	assertSpanIntAttr(t, second, "mochy.model.try", 2)
	secondReqID, ok := findSpanAttr(t, second.Attrs, "mochy.model.request_id")
	if !ok || secondReqID.Kind != obs.AttrString || secondReqID.Str == "" {
		t.Fatalf("second span missing non-empty mochy.model.request_id: %+v", second.Attrs)
	}
	if firstReqID.Str == secondReqID.Str {
		t.Fatalf("expected distinct mochy.model.request_id across attempts, both = %q", firstReqID.Str)
	}
	assertSpanStringAttr(t, second, "mochy.model.outcome", "succeeded")
	assertSpanIntAttr(t, second, "http.response.status_code", 200)
}

func TestTraceStreamConsumerClose(t *testing.T) {
	t.Parallel()
	t0 := time.Date(2026, 7, 1, 10, 0, 0, 0, time.UTC)
	clock := logicalclock.New(t0)
	col := newSpanCollector()
	tracer := obs.NewTracer(obs.TracerConfig{Now: clock.Now, Export: col.export})

	e := newBindEnv(t, "chan-alpha")
	e.router = NewRouter(e.routes, e.states, e.sender, e.chats, e.creds, e.images, e.usage.log(), true,
		noBackoff, WithClock(clock), WithTracer(tracer))
	e.sender.script["chan-alpha"] = []reply{{status: 200, body: []string{"one", "two", "three"}}}

	b, err := e.router.Bind(context.Background(), e.spec)
	if err != nil {
		t.Fatal(err)
	}
	defer b.Release()

	parentCtx, parentSpan := tracer.Start(context.Background(), "run.turn", obs.SpanKindInternal)
	parentSC := obs.SpanContextOf(parentCtx)

	sr, err := b.Model.Stream(parentCtx, []*schema.Message{schema.UserMessage("hi")})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := sr.Recv(); err != nil {
		t.Fatal(err)
	}
	clock.AdvanceTo(t0.Add(250 * time.Millisecond))
	sr.Close()

	sp := <-col.ch
	parentSpan.End(nil)

	if sp.Kind != obs.SpanKindClient || sp.Name != "model.attempt openai" {
		t.Fatalf("span name/kind = %q/%d", sp.Name, sp.Kind)
	}
	if sp.TraceID != parentSC.TraceID || sp.ParentSpanID != parentSC.SpanID {
		t.Fatalf("span lineage = %+v, parent = %+v", sp, parentSC)
	}
	if sp.Err {
		t.Fatalf("canceled stream span Err = true (%q), want false", sp.ErrMsg)
	}
	if !sp.End.Equal(t0.Add(250 * time.Millisecond)) {
		t.Fatalf("span End = %v, want %v", sp.End, t0.Add(250*time.Millisecond))
	}
	assertSpanStringAttr(t, sp, "mochy.model.channel", "chan-alpha")
	assertSpanIntAttr(t, sp, "mochy.model.try", 1)
	assertSpanStringAttr(t, sp, "mochy.model.outcome", "canceled")
	assertSpanStringAttr(t, sp, "mochy.model.failure_class", string(domain.FailCanceled))
	assertSpanIntAttr(t, sp, "http.response.status_code", 200)
	assertSpanNoForbiddenValues(t, sp, "sk-chan-alpha")
}

func TestMetricsAndTraceEmptyStreamEOFSkipsTTFT(t *testing.T) {
	t.Parallel()
	t0 := time.Date(2026, 7, 1, 10, 0, 0, 0, time.UTC)
	clock := logicalclock.New(t0)
	m := obs.NewMetrics(obs.Config{Now: clock.Now})
	col := newSpanCollector()
	tracer := obs.NewTracer(obs.TracerConfig{Now: clock.Now, Export: col.export})

	e := newBindEnv(t, "chan-alpha")
	e.router = NewRouter(e.routes, e.states, e.sender, e.chats, e.creds, e.images, e.usage.log(), true,
		noBackoff, WithClock(clock), WithMetrics(m), WithTracer(tracer))
	e.sender.script["chan-alpha"] = []reply{{status: 200, body: nil}}
	e.chats.frames = []*schema.TokenUsage{{PromptTokens: 10, CompletionTokens: 0, TotalTokens: 10}}
	e.sender.onSend = func() {
		clock.AdvanceTo(t0.Add(400 * time.Millisecond))
	}

	b, err := e.router.Bind(context.Background(), e.spec)
	if err != nil {
		t.Fatal(err)
	}
	defer b.Release()

	sr, err := b.Model.Stream(context.Background(), []*schema.Message{schema.UserMessage("hi")})
	if err != nil {
		t.Fatal(err)
	}
	for {
		if _, err := sr.Recv(); err != nil {
			break
		}
	}
	sr.Close()

	prom := scrapeMetrics(m)
	assertNoMetricPrefix(t, prom, "mochy_model_ttft_seconds")
	assertMetricLine(t, prom, `mochy_model_inflight_attempts{format="openai",location="server"} 0`)
	assertMetricLine(t, prom, `mochy_model_attempts_total{format="openai",location="server",mode="stream",outcome="succeeded",failure_class=""} 1`)

	sp := <-col.ch
	if attr, ok := findSpanAttr(t, sp.Attrs, "mochy.model.ttft_ms"); ok {
		t.Fatalf("empty stream span unexpectedly recorded mochy.model.ttft_ms=%+v", attr)
	}
	assertSpanStringAttr(t, sp, "mochy.model.outcome", "succeeded")
}

func TestTraceAggregateSourceAttr(t *testing.T) {
	t.Parallel()
	t0 := time.Date(2026, 7, 1, 10, 0, 0, 0, time.UTC)
	clock := logicalclock.New(t0)
	col := newSpanCollector()
	tracer := obs.NewTracer(obs.TracerConfig{Now: clock.Now, Export: col.export})

	e := newBindEnv(t, "own")
	group := SystemChannel{
		ID:     "public",
		Grant:  new(100.0),
		Models: []SystemListing{{Model: "m1", Upstream: "m1-up"}},
		Sources: []SystemChannel{
			{ID: "src-primary", Format: domain.FormatOpenAI, BaseURL: "https://src-primary.test", Key: kernel.NewSecret("sk-src-primary"), Models: []SystemListing{{Model: "m1-up", Upstream: "u1"}}},
		},
	}
	s, err := NewSystemChannels([]SystemChannel{group}, nil)
	if err != nil {
		t.Fatal(err)
	}
	e.router = NewRouter(e.routes, e.states, e.sender, e.chats, e.creds, e.images, e.usage.log(), true,
		WithSystem(s), WithClock(clock), WithTracer(tracer), noBackoff)
	e.routes.order = []domain.ChannelID{"managed:public", "own"}

	b, err := e.router.Bind(context.Background(), e.spec)
	if err != nil {
		t.Fatal(err)
	}
	defer b.Release()

	switches := 0
	if _, err := agentRunContext(t, context.Background(), b, false, &switches); err != nil {
		t.Fatal(err)
	}
	spans := col.snapshot()
	if len(spans) != 1 {
		t.Fatalf("got %d spans, want 1: %+v", len(spans), spans)
	}
	assertSpanStringAttr(t, spans[0], "mochy.model.channel", "managed:public")
	assertSpanStringAttr(t, spans[0], "mochy.model.source", "src-primary")
	assertSpanIntAttr(t, spans[0], "mochy.model.try", 1)
	assertSpanNoForbiddenValues(t, spans[0], "sk-src-primary")
}
