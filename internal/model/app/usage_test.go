package app

import (
	"context"
	"errors"
	"io"
	"net/http"
	"testing"

	einomodel "github.com/cloudwego/eino/components/model"
	"github.com/cloudwego/eino/schema"

	"github.com/mochyai/mochy/internal/egress"
	"github.com/mochyai/mochy/internal/model/domain"
	usagedomain "github.com/mochyai/mochy/internal/usage/domain"
)

func tokens(prompt, cached, written, completion int) *schema.TokenUsage {
	return &schema.TokenUsage{PromptTokens: prompt, CompletionTokens: completion, TotalTokens: prompt + completion,
		PromptTokenDetails: schema.PromptTokenDetails{CachedTokens: cached, CacheWriteTokens: written}}
}

// usageCases are stream frames as upstreams send them: snapshots, not
// deltas, not always consistent with each other.
var usageCases = []struct {
	name   string
	frames []*schema.TokenUsage
	want   schema.TokenUsage
}{
	{"same split on start and delta",
		[]*schema.TokenUsage{tokens(4213, 4206, 0, 1), tokens(4213, 4206, 0, 10)},
		*tokens(4213, 4206, 0, 10)},
	{"later frame revises the prompt side", // an early estimate, then the real split
		[]*schema.TokenUsage{tokens(7219, 0, 0, 1), tokens(5211, 5178, 0, 64)},
		*tokens(5211, 5178, 0, 64)},
	{"usage only on the last frame",
		[]*schema.TokenUsage{{}, tokens(8179, 7808, 0, 64)},
		*tokens(8179, 7808, 0, 64)},
	{"last frame reports output only", // keeps the earlier prompt side
		[]*schema.TokenUsage{tokens(350, 300, 40, 0), {CompletionTokens: 12, TotalTokens: 350}},
		*tokens(350, 300, 40, 12)},
	{"a total above prompt plus output is kept",
		[]*schema.TokenUsage{{PromptTokens: 100, CompletionTokens: 20, TotalTokens: 150}},
		schema.TokenUsage{PromptTokens: 100, CompletionTokens: 20, TotalTokens: 150}},
	{"a negative prompt report is not taken", // it would fail the whole Finish
		[]*schema.TokenUsage{tokens(40, 30, 0, 2), tokens(-5, 0, 0, 3)},
		*tokens(40, 30, 0, 3)},
	{"later frame revises reasoning down",
		[]*schema.TokenUsage{
			{CompletionTokens: 5, CompletionTokensDetails: schema.CompletionTokensDetails{ReasoningTokens: 4}},
			{PromptTokens: 10, CompletionTokens: 9, TotalTokens: 19, CompletionTokensDetails: schema.CompletionTokensDetails{ReasoningTokens: 3}}},
		schema.TokenUsage{PromptTokens: 10, CompletionTokens: 9, TotalTokens: 19,
			CompletionTokensDetails: schema.CompletionTokensDetails{ReasoningTokens: 3}}},
	{"later frame revises output and reasoning down",
		[]*schema.TokenUsage{
			{PromptTokens: 8, TotalTokens: 8},
			{PromptTokens: 8, CompletionTokens: 1120, TotalTokens: 1128,
				CompletionTokensDetails: schema.CompletionTokensDetails{ReasoningTokens: 1120}},
			{PromptTokens: 8, CompletionTokens: 1947, TotalTokens: 1955,
				CompletionTokensDetails: schema.CompletionTokensDetails{ReasoningTokens: 1626}},
			{PromptTokens: 8, CompletionTokens: 768, TotalTokens: 776,
				CompletionTokensDetails: schema.CompletionTokensDetails{ReasoningTokens: 447}}},
		schema.TokenUsage{PromptTokens: 8, CompletionTokens: 768, TotalTokens: 776,
			CompletionTokensDetails: schema.CompletionTokensDetails{ReasoningTokens: 447}}},
	{"later frame clears reasoning to zero",
		[]*schema.TokenUsage{
			{PromptTokens: 8, CompletionTokens: 1120, TotalTokens: 1128,
				CompletionTokensDetails: schema.CompletionTokensDetails{ReasoningTokens: 1120}},
			{PromptTokens: 8, CompletionTokens: 321, TotalTokens: 329}},
		schema.TokenUsage{PromptTokens: 8, CompletionTokens: 321, TotalTokens: 329}},
	{"output-only downward revision drops stale total",
		[]*schema.TokenUsage{
			{PromptTokens: 100, CompletionTokens: 1000, TotalTokens: 1100,
				CompletionTokensDetails: schema.CompletionTokensDetails{ReasoningTokens: 800}},
			{CompletionTokens: 400, CompletionTokensDetails: schema.CompletionTokensDetails{ReasoningTokens: 200}}},
		schema.TokenUsage{PromptTokens: 100, CompletionTokens: 400, TotalTokens: 500,
			CompletionTokensDetails: schema.CompletionTokensDetails{ReasoningTokens: 200}}},
	{"output-only downward revision ignores repeated stale total",
		[]*schema.TokenUsage{
			{PromptTokens: 100, CompletionTokens: 1000, TotalTokens: 1100,
				CompletionTokensDetails: schema.CompletionTokensDetails{ReasoningTokens: 800}},
			{CompletionTokens: 400, TotalTokens: 1100,
				CompletionTokensDetails: schema.CompletionTokensDetails{ReasoningTokens: 200}}},
		schema.TokenUsage{PromptTokens: 100, CompletionTokens: 400, TotalTokens: 500,
			CompletionTokensDetails: schema.CompletionTokensDetails{ReasoningTokens: 200}}},
	{"trailing empty frame keeps merged usage",
		[]*schema.TokenUsage{
			{PromptTokens: 100, CompletionTokens: 25, TotalTokens: 125,
				PromptTokenDetails:      schema.PromptTokenDetails{CachedTokens: 80},
				CompletionTokensDetails: schema.CompletionTokensDetails{ReasoningTokens: 10}},
			{}},
		schema.TokenUsage{PromptTokens: 100, CompletionTokens: 25, TotalTokens: 125,
			PromptTokenDetails:      schema.PromptTokenDetails{CachedTokens: 80},
			CompletionTokensDetails: schema.CompletionTokensDetails{ReasoningTokens: 10}}},
	{"trailing prompt-only cache revision keeps output",
		[]*schema.TokenUsage{
			{PromptTokens: 100, CompletionTokens: 25, TotalTokens: 125,
				CompletionTokensDetails: schema.CompletionTokensDetails{ReasoningTokens: 10}},
			{PromptTokens: 100, TotalTokens: 100,
				PromptTokenDetails: schema.PromptTokenDetails{CachedTokens: 80}}},
		schema.TokenUsage{PromptTokens: 100, CompletionTokens: 25, TotalTokens: 125,
			PromptTokenDetails:      schema.PromptTokenDetails{CachedTokens: 80},
			CompletionTokensDetails: schema.CompletionTokensDetails{ReasoningTokens: 10}}},
	{"a negative output report is not taken",
		[]*schema.TokenUsage{
			{PromptTokens: 40, CompletionTokens: 2, TotalTokens: 42,
				PromptTokenDetails:      schema.PromptTokenDetails{CachedTokens: 30},
				CompletionTokensDetails: schema.CompletionTokensDetails{ReasoningTokens: 1}},
			{PromptTokens: 40, CompletionTokens: -3, TotalTokens: 37,
				PromptTokenDetails: schema.PromptTokenDetails{CachedTokens: 30}}},
		schema.TokenUsage{PromptTokens: 40, CompletionTokens: 2, TotalTokens: 42,
			PromptTokenDetails:      schema.PromptTokenDetails{CachedTokens: 30},
			CompletionTokensDetails: schema.CompletionTokensDetails{ReasoningTokens: 1}}},
}

func TestMergeUsage(t *testing.T) {
	t.Parallel()
	for _, c := range usageCases {
		t.Run(c.name, func(t *testing.T) {
			var got schema.TokenUsage
			for _, f := range c.frames {
				MergeUsage(&got, f)
			}
			if got != c.want {
				t.Fatalf("got %+v, want %+v", got, c.want)
			}
		})
	}
}

// The usage a streamed call records, and the usage the concatenated
// response carries, are the merged value.
func TestStreamReportsMergedUsage(t *testing.T) {
	t.Parallel()
	for _, c := range usageCases {
		t.Run(c.name, func(t *testing.T) {
			e := newBindEnv(t, "a")
			e.chats.frames = c.frames
			got, err := streamAll(t, e)
			if err != nil {
				t.Fatal(err)
			}
			if got.ResponseMeta == nil || got.ResponseMeta.Usage == nil || *got.ResponseMeta.Usage != c.want {
				t.Fatalf("response usage = %+v, want %+v", got.ResponseMeta, c.want)
			}
			want := usagedomain.TokenUsage{Known: true, Input: int64(c.want.PromptTokens),
				CachedInput: int64(c.want.PromptTokenDetails.CachedTokens), CacheWrite: int64(c.want.PromptTokenDetails.CacheWriteTokens),
				Output: int64(c.want.CompletionTokens), Reasoning: int64(c.want.CompletionTokensDetails.ReasoningTokens)}
			if len(e.usage.finished) != 1 || e.usage.finished[0] != want {
				t.Fatalf("recorded %+v, want [%+v]", e.usage.finished, want)
			}
		})
	}
}

// A stream that reports no usage records none and carries none.
func TestStreamWithoutUsage(t *testing.T) {
	t.Parallel()
	e := newBindEnv(t, "a")
	got, err := streamAll(t, e)
	if err != nil {
		t.Fatal(err)
	}
	if got.Content != "ok" || (got.ResponseMeta != nil && got.ResponseMeta.Usage != nil) {
		t.Fatalf("response = %+v", got)
	}
	if len(e.usage.finished) != 1 || e.usage.finished[0] != (usagedomain.TokenUsage{Known: true}) {
		t.Fatalf("recorded %+v", e.usage.finished)
	}
}

func streamAll(t *testing.T, e *bindEnv) (*schema.Message, error) {
	t.Helper()
	b, err := e.router.Bind(context.Background(), e.spec)
	if err != nil {
		t.Fatal(err)
	}
	sr, err := b.Model.Stream(context.Background(), []*schema.Message{schema.UserMessage("hi")})
	if err != nil {
		return nil, err
	}
	defer sr.Close()
	var chunks []*schema.Message
	for {
		m, err := sr.Recv()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, err
		}
		chunks = append(chunks, m)
	}
	return schema.ConcatMessages(chunks)
}

func reasoned(prompt, completion, total, reasoning int) schema.TokenUsage {
	return schema.TokenUsage{PromptTokens: prompt, CompletionTokens: completion, TotalTokens: total,
		CompletionTokensDetails: schema.CompletionTokensDetails{ReasoningTokens: reasoning}}
}

// billableCases are usage reports of thinking models as each protocol's
// client hands them over, and the billable usage: reasoning in the
// output, once.
var billableCases = []struct {
	name     string
	reported schema.TokenUsage
	want     schema.TokenUsage
}{
	// completion_tokens includes reasoning_tokens; total is prompt + completion.
	{"chat completions, reasoning inside", reasoned(75, 1186, 1261, 1024), reasoned(75, 1186, 1261, 1024)},
	{"chat completions, all output is reasoning", reasoned(132, 400, 532, 400), reasoned(132, 400, 532, 400)},
	{"chat completions, no total", reasoned(10, 300, 0, 280), reasoned(10, 300, 310, 280)},
	// xAI: reasoning_tokens beside completion_tokens, summed in the total.
	{"reasoning beside the output", reasoned(663, 50, 837, 124), reasoned(663, 174, 837, 124)},
	{"reasoning above the output, no total", reasoned(32, 9, 0, 110), reasoned(32, 119, 151, 110)},
	// Anthropic: output_tokens includes thinking; the client's total is prompt + output.
	{"anthropic, thinking inside", reasoned(1200, 520, 1720, 480), reasoned(1200, 520, 1720, 480)},
	// Gemini: the client adds thoughts to the candidates; totalTokenCount matches.
	{"gemini, thoughts added by the client", reasoned(100, 25, 125, 20), reasoned(100, 25, 125, 20)},
	{"no reasoning, total above prompt plus output", reasoned(100, 20, 150, 0), reasoned(100, 20, 150, 0)},
	{"no reasoning", reasoned(5, 1, 6, 0), reasoned(5, 1, 6, 0)},
	{"nothing reported", schema.TokenUsage{}, schema.TokenUsage{}},
}

func TestBillable(t *testing.T) {
	t.Parallel()
	for _, c := range billableCases {
		if got := billable(c.reported); got != c.want {
			t.Errorf("%s: billable(%+v) = %+v, want %+v", c.name, c.reported, got, c.want)
		}
	}
}

// recorded is the usage a successful call hands usage for reported u.
func recorded(u schema.TokenUsage) usagedomain.TokenUsage {
	return usagedomain.TokenUsage{Known: true, Input: int64(u.PromptTokens), CachedInput: int64(u.PromptTokenDetails.CachedTokens),
		CacheWrite: int64(u.PromptTokenDetails.CacheWriteTokens), Output: int64(u.CompletionTokens),
		Reasoning: int64(u.CompletionTokensDetails.ReasoningTokens)}
}

// A call records the billable usage and hands it on, streamed (merged
// first, from frames that report reasoning before the output) or not.
func TestCallsRecordBillableUsage(t *testing.T) {
	t.Parallel()
	for _, c := range billableCases {
		t.Run(c.name, func(t *testing.T) {
			for _, stream := range []bool{true, false} {
				e := newBindEnv(t, "a")
				r := c.reported
				e.chats.frames = []*schema.TokenUsage{
					{CompletionTokensDetails: schema.CompletionTokensDetails{ReasoningTokens: r.CompletionTokensDetails.ReasoningTokens}}, &r}
				var got *schema.Message
				var err error
				if stream {
					got, err = streamAll(t, e)
				} else {
					got, err = generate(t, e)
				}
				if err != nil {
					t.Fatal(err)
				}
				if got.ResponseMeta == nil || got.ResponseMeta.Usage == nil || *got.ResponseMeta.Usage != c.want {
					t.Fatalf("stream %v: response usage = %+v, want %+v", stream, got.ResponseMeta, c.want)
				}
				if len(e.usage.finished) != 1 || e.usage.finished[0] != recorded(c.want) {
					t.Fatalf("stream %v: recorded %+v, want [%+v]", stream, e.usage.finished, recorded(c.want))
				}
			}
		})
	}
}

func generate(t *testing.T, e *bindEnv) (*schema.Message, error) {
	t.Helper()
	b, err := e.router.Bind(context.Background(), e.spec)
	if err != nil {
		t.Fatal(err)
	}
	return b.Model.Generate(context.Background(), []*schema.Message{schema.UserMessage("hi")})
}

type blockingStreamChats struct {
	fakeChats
	first *schema.Message
	ready chan struct{}
}

func (b *blockingStreamChats) New(_ context.Context, _ domain.Format, _ ModelConfig, _ http.RoundTripper) (
	einomodel.ToolCallingChatModel, error) {
	return &blockingStreamClient{b: b}, nil
}

type blockingStreamClient struct {
	einomodel.ToolCallingChatModel
	b *blockingStreamChats
}

func (c *blockingStreamClient) Stream(ctx context.Context, _ []*schema.Message, _ ...einomodel.Option) (
	*schema.StreamReader[*schema.Message], error) {
	sr, sw := schema.Pipe[*schema.Message](2)
	sw.Send(c.b.first, nil)
	go func() {
		defer sw.Close()
		close(c.b.ready)
		<-ctx.Done()
		sw.Send(nil, ctx.Err())
	}()
	return sr, nil
}

func TestStreamFailureAndCancelSettleReportedUsage(t *testing.T) {
	t.Parallel()
	t.Run("upstream disconnect keeps reported usage", func(t *testing.T) {
		e := newBindEnv(t, "a")
		u := &usageInputs{}
		e.router.usage = u.log()
		r := reasoned(663, 50, 837, 124)
		e.chats.frames = []*schema.TokenUsage{tokens(350, 300, 40, 12), &r}
		e.chats.streamErr = errors.New("upstream stream disconnected")
		if _, err := streamAll(t, e); err == nil {
			t.Fatal("expected stream error")
		}
		if len(u.finishes) != 1 || u.finishes[0].Failure == nil || u.finishes[0].Failure.Cancelled {
			t.Fatalf("finishes = %+v", u.finishes)
		}
		want := usagedomain.TokenUsage{Known: true, Input: 663, Output: 174, Reasoning: 124}
		if u.finishes[0].Usage != want {
			t.Fatalf("usage = %+v, want %+v", u.finishes[0].Usage, want)
		}
	})

	t.Run("caller cancellation keeps partial usage", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		u := &usageInputs{}
		a := &attempt{id: "req-cancel", obs: &egress.Observation{}, c: &call{r: &Router{usage: u.log()}}}
		in, iw := schema.Pipe[*schema.Message](1)
		out, ow := schema.Pipe[*schema.Message](1)
		defer out.Close()
		firstUsage := tokens(350, 300, 40, 12)
		first := &schema.Message{Role: schema.Assistant, Content: "partial",
			ResponseMeta: &schema.ResponseMeta{Usage: firstUsage}}
		go a.pump(ctx, in, head{msg: first, usage: *firstUsage, reported: true}, ow)
		if _, err := out.Recv(); err != nil {
			t.Fatal(err)
		}
		cancel()
		iw.Send(nil, context.Canceled)
		iw.Close()
		if _, err := out.Recv(); !errors.Is(err, context.Canceled) {
			t.Fatalf("err = %v, want context.Canceled", err)
		}
		if len(u.finishes) != 1 || u.finishes[0].Failure == nil || !u.finishes[0].Failure.Cancelled {
			t.Fatalf("finishes = %+v", u.finishes)
		}
		want := usagedomain.TokenUsage{Known: true, Input: 350, CachedInput: 300, CacheWrite: 40, Output: 12}
		if u.finishes[0].Usage != want {
			t.Fatalf("usage = %+v, want %+v", u.finishes[0].Usage, want)
		}
	})

	t.Run("user switch mid-stream settles partial usage once", func(t *testing.T) {
		e := newBindEnv(t, "a", "b")
		u := &usageInputs{}
		chats := &blockingStreamChats{
			first: &schema.Message{Role: schema.Assistant, ResponseMeta: &schema.ResponseMeta{Usage: tokens(120, 80, 10, 15)}},
			ready: make(chan struct{}),
		}
		e.router = NewRouter(e.routes, e.states, e.sender, chats, e.creds, e.images, u.log(), true, noBackoff)
		b, err := e.router.Bind(t.Context(), e.spec)
		if err != nil {
			t.Fatal(err)
		}
		defer b.Release()
		switched := make(chan error, 1)
		go func() {
			<-chats.ready
			switched <- e.router.SwitchNow(t.Context(), owner, e.spec.Branch, e.spec.Model, "", "")
		}()
		sr, err := b.Model.Stream(t.Context(), []*schema.Message{schema.UserMessage("hi")})
		if serr := <-switched; serr != nil {
			t.Fatal(serr)
		}
		if err == nil {
			defer sr.Close()
			for {
				if _, err = sr.Recv(); err != nil {
					if errors.Is(err, io.EOF) {
						t.Fatal("expected interrupted stream on switch")
					}
					break
				}
			}
		}
		if len(u.finishes) != 1 || u.finishes[0].Failure == nil || u.finishes[0].Failure.Cancelled {
			t.Fatalf("finishes = %+v", u.finishes)
		}
		want := usagedomain.TokenUsage{Known: true, Input: 120, CachedInput: 80, CacheWrite: 10, Output: 15}
		if u.finishes[0].Usage != want {
			t.Fatalf("usage = %+v, want %+v", u.finishes[0].Usage, want)
		}
		if !b.Failover.ShouldFailover(t.Context(), nil, errors.New("switched")) {
			t.Fatal("expected failover to next channel after switch before visible output")
		}
	})

	t.Run("failure or early close without usage stays unknown", func(t *testing.T) {
		e := newBindEnv(t, "a")
		u := &usageInputs{}
		e.router.usage = u.log()
		e.chats.streamErr = errors.New("broken stream")
		if _, err := streamAll(t, e); err == nil {
			t.Fatal("expected stream error")
		}
		if len(u.finishes) != 1 || u.finishes[0].Usage.Known || u.finishes[0].Usage != (usagedomain.TokenUsage{}) {
			t.Fatalf("failure finishes = %+v", u.finishes)
		}

		u2 := &usageInputs{}
		a := &attempt{id: "req-close", obs: &egress.Observation{}, c: &call{r: &Router{usage: u2.log()}}}
		in, iw := schema.Pipe[*schema.Message](1)
		defer iw.Close()
		out, ow := schema.Pipe[*schema.Message](1)
		out.Close()
		a.pump(t.Context(), in, head{msg: &schema.Message{Role: schema.Assistant, Content: "hi"}}, ow)
		if len(u2.finishes) != 1 || u2.finishes[0].Usage.Known || u2.finishes[0].Usage != (usagedomain.TokenUsage{}) {
			t.Fatalf("early-close finishes = %+v", u2.finishes)
		}
	})

	t.Run("upstream disconnect after downward revision keeps revised usage", func(t *testing.T) {
		e := newBindEnv(t, "a")
		u := &usageInputs{}
		e.router.usage = u.log()
		peak := reasoned(8, 1947, 1955, 1626)
		revised := reasoned(8, 768, 776, 447)
		e.chats.frames = []*schema.TokenUsage{&peak, &revised}
		e.chats.streamErr = errors.New("upstream stream disconnected")
		if _, err := streamAll(t, e); err == nil {
			t.Fatal("expected stream error")
		}
		if len(u.finishes) != 1 || u.finishes[0].Failure == nil || u.finishes[0].Failure.Cancelled {
			t.Fatalf("finishes = %+v", u.finishes)
		}
		want := usagedomain.TokenUsage{Known: true, Input: 8, Output: 768, Reasoning: 447}
		if u.finishes[0].Usage != want {
			t.Fatalf("usage = %+v, want %+v", u.finishes[0].Usage, want)
		}
	})
}

// Falling and split-reasoning stream frames settle to the billable output
// both on clean completion and when the stream disconnects after the last
// frame: non-falling output-only continuations keep an earlier total above
// prompt plus output, while downward revisions and reasoning-only frames
// replace the output side whole.
func TestMergeUsageAndBillableFalling(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name   string
		frames []*schema.TokenUsage
		merged schema.TokenUsage
		billed schema.TokenUsage
	}{
		{"reasoning beside output keeps total on non-falling output-only frame without total",
			[]*schema.TokenUsage{
				{PromptTokens: 100, CompletionTokens: 50, TotalTokens: 170,
					CompletionTokensDetails: schema.CompletionTokensDetails{ReasoningTokens: 20}},
				{CompletionTokens: 50, CompletionTokensDetails: schema.CompletionTokensDetails{ReasoningTokens: 20}}},
			reasoned(100, 50, 170, 20), reasoned(100, 70, 170, 20)},
		{"reasoning beside output keeps total on non-falling output-only frame with subtotal",
			[]*schema.TokenUsage{
				{PromptTokens: 100, CompletionTokens: 50, TotalTokens: 170,
					CompletionTokensDetails: schema.CompletionTokensDetails{ReasoningTokens: 20}},
				{CompletionTokens: 50, TotalTokens: 70,
					CompletionTokensDetails: schema.CompletionTokensDetails{ReasoningTokens: 20}}},
			reasoned(100, 50, 170, 20), reasoned(100, 70, 170, 20)},
		{"reasoning beside output keeps total on non-falling output subtotal",
			[]*schema.TokenUsage{
				{PromptTokens: 663, CompletionTokens: 200, TotalTokens: 987,
					CompletionTokensDetails: schema.CompletionTokensDetails{ReasoningTokens: 124}},
				{CompletionTokens: 200, TotalTokens: 324,
					CompletionTokensDetails: schema.CompletionTokensDetails{ReasoningTokens: 124}}},
			reasoned(663, 200, 987, 124), reasoned(663, 324, 987, 124)},
		{"reasoning-only phase revises down",
			[]*schema.TokenUsage{
				{PromptTokens: 100, TotalTokens: 200,
					CompletionTokensDetails: schema.CompletionTokensDetails{ReasoningTokens: 100}},
				{PromptTokens: 100, TotalTokens: 160,
					CompletionTokensDetails: schema.CompletionTokensDetails{ReasoningTokens: 60}}},
			reasoned(100, 0, 160, 60), reasoned(100, 60, 160, 60)},
		{"reasoning beside output revises down",
			[]*schema.TokenUsage{
				{PromptTokens: 663, CompletionTokens: 50, TotalTokens: 837,
					CompletionTokensDetails: schema.CompletionTokensDetails{ReasoningTokens: 124}},
				{PromptTokens: 663, CompletionTokens: 40, TotalTokens: 783,
					CompletionTokensDetails: schema.CompletionTokensDetails{ReasoningTokens: 80}}},
			reasoned(663, 40, 783, 80), reasoned(663, 120, 783, 80)},
		{"reasoning-only frame replaces output side whole",
			[]*schema.TokenUsage{
				{PromptTokens: 100, CompletionTokens: 50, TotalTokens: 150,
					CompletionTokensDetails: schema.CompletionTokensDetails{ReasoningTokens: 20}},
				{CompletionTokensDetails: schema.CompletionTokensDetails{ReasoningTokens: 60}}},
			reasoned(100, 0, 100, 60), reasoned(100, 60, 160, 60)},
		{"output-only reasoning drop clears prior total",
			[]*schema.TokenUsage{
				{PromptTokens: 100, CompletionTokens: 50, TotalTokens: 170,
					CompletionTokensDetails: schema.CompletionTokensDetails{ReasoningTokens: 20}},
				{CompletionTokens: 50,
					CompletionTokensDetails: schema.CompletionTokensDetails{ReasoningTokens: 10}}},
			reasoned(100, 50, 150, 10), reasoned(100, 50, 150, 10)},
	} {
		t.Run(c.name, func(t *testing.T) {
			var got schema.TokenUsage
			for _, f := range c.frames {
				MergeUsage(&got, f)
			}
			if got != c.merged {
				t.Fatalf("merged = %+v, want %+v", got, c.merged)
			}
			if b := billable(got); b != c.billed {
				t.Fatalf("billable = %+v, want %+v", b, c.billed)
			}

			e := newBindEnv(t, "a")
			e.chats.frames = c.frames
			msg, err := streamAll(t, e)
			if err != nil {
				t.Fatal(err)
			}
			if msg.ResponseMeta == nil || msg.ResponseMeta.Usage == nil || *msg.ResponseMeta.Usage != c.billed {
				t.Fatalf("stream response usage = %+v, want %+v", msg.ResponseMeta, c.billed)
			}
			if len(e.usage.finished) != 1 || e.usage.finished[0] != recorded(c.billed) {
				t.Fatalf("stream recorded = %+v, want [%+v]", e.usage.finished, recorded(c.billed))
			}

			e2 := newBindEnv(t, "a")
			u2 := &usageInputs{}
			e2.router.usage = u2.log()
			e2.chats.frames = c.frames
			e2.chats.streamErr = errors.New("upstream stream disconnected")
			if _, err := streamAll(t, e2); err == nil {
				t.Fatal("expected stream error")
			}
			if len(u2.finishes) != 1 || u2.finishes[0].Failure == nil || u2.finishes[0].Usage != recorded(c.billed) {
				t.Fatalf("disconnect finishes = %+v, want [%+v]", u2.finishes, recorded(c.billed))
			}
		})
	}
}
