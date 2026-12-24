package app

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"slices"
	"sync/atomic"
	"testing"

	"github.com/cloudwego/eino/adk"
	einomodel "github.com/cloudwego/eino/components/model"
	einotool "github.com/cloudwego/eino/components/tool"
	"github.com/cloudwego/eino/schema"
)

// An internal run retries and fails over like a run's call, in both
// modes: a channel whose retries all fail hands over to the next. Every
// request has its own usage row under the run's purpose.
func TestInternalRunKeepsProviderFallback(t *testing.T) {
	t.Parallel()
	for _, direct := range []bool{true, false} {
		e := newBindEnv(t, "a", "b")
		e.sender.script["a"] = failing(11, 503, overloaded)
		e.spec.Purpose = "memory_stage1"
		got, err := e.router.RunInternal(context.Background(), []*schema.Message{schema.UserMessage("x")},
			InternalRun{Spec: e.spec, Name: "memory_stage1", Direct: direct})
		if err != nil || len(got) == 0 {
			t.Fatalf("direct=%v: %v", direct, err)
		}
		if ch := e.sender.channels(); ch[len(ch)-1] != "b" || !slices.Contains(ch, "a") {
			t.Fatalf("direct=%v sent %v; want a's retries, then b", direct, ch)
		}
		if ev := e.usage.events; ev[len(ev)-1] != "finish:b:ok" || !slices.Contains(ev, "begin:a") {
			t.Fatalf("direct=%v usage %v", direct, ev)
		}
	}
}

type recordTool struct{ name string }

func (r recordTool) Info(context.Context) (*schema.ToolInfo, error) {
	return &schema.ToolInfo{Name: r.name, Desc: r.name}, nil
}
func (r recordTool) InvokableRun(context.Context, string, ...einotool.Option) (string, error) {
	return "", nil
}

// An internal run sees only what it is given: a direct call binds no tools
// and sends its instruction as the only system message; an agent run binds
// exactly its own tools. The request parameters reach the client.
func TestInternalRunUsesOnlyItsOwnConfiguration(t *testing.T) {
	t.Parallel()
	e := newBindEnv(t, "a")
	spec := e.spec
	spec.Effort, spec.Output = "low", &OutputSchema{Name: "codex_output_schema", Schema: json.RawMessage(`{"type":"object"}`)}
	if _, err := e.router.RunInternal(context.Background(), []*schema.Message{schema.UserMessage("in")},
		InternalRun{Spec: spec, Name: "memory_stage1", Instruction: "only this", Direct: true}); err != nil {
		t.Fatal(err)
	}
	in := e.chats.inputs[0]
	if e.chats.tools != 0 || len(in) != 2 || in[0].Role != schema.System || in[0].Content != "only this" {
		t.Fatalf("tools bound %d, input %+v", e.chats.tools, in)
	}
	if c := e.chats.configs[0]; c.Effort != "low" || c.Output == nil || c.Output.Name != "codex_output_schema" {
		t.Fatalf("config %+v", c)
	}
	e = newBindEnv(t, "a")
	if _, err := e.router.RunInternal(context.Background(), []*schema.Message{schema.UserMessage("in")},
		InternalRun{Spec: e.spec, Name: "memory_consolidation", Tools: []einotool.BaseTool{recordTool{"memories_read"}, recordTool{"write_file"}}}); err != nil {
		t.Fatal(err)
	}
	for _, m := range e.chats.inputs[0] {
		if m.Role == schema.System {
			t.Fatal("an agent run without an instruction sent a system message", m.Content)
		}
	}
}

// A direct call is one model call: it takes no tools.
func TestInternalRunRejectsDirectWithTools(t *testing.T) {
	t.Parallel()
	e := newBindEnv(t, "a")
	_, err := e.router.RunInternal(context.Background(), nil, InternalRun{Spec: e.spec, Direct: true, Tools: []einotool.BaseTool{recordTool{"x"}}})
	if !errors.Is(err, ErrDirectWithTools) || len(e.sender.channels()) != 0 {
		t.Fatal(err)
	}
}

// A completed request is charged although a later one is cancelled: its
// usage row is finished before the run returns.
func TestInternalRunUsageSurvivesLaterCancellation(t *testing.T) {
	t.Parallel()
	e := newBindEnv(t, "a")
	if _, err := e.router.RunInternal(context.Background(), []*schema.Message{schema.UserMessage("x")}, InternalRun{Spec: e.spec, Direct: true}); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := e.router.RunInternal(ctx, []*schema.Message{schema.UserMessage("y")}, InternalRun{Spec: e.spec, Direct: true}); err == nil {
		t.Fatal("a cancelled run succeeded")
	}
	if ev := e.usage.events; len(ev) < 2 || ev[0] != "begin:a" || ev[1] != "finish:a:ok" {
		t.Fatalf("usage %v", ev)
	}
}

type loopStubModel struct {
	limit int32
	calls atomic.Int32
}

func (m *loopStubModel) Generate(context.Context, []*schema.Message, ...einomodel.Option) (*schema.Message, error) {
	n := m.calls.Add(1)
	if n <= m.limit {
		return schema.AssistantMessage("", []schema.ToolCall{{
			ID:       "tc",
			Type:     "function",
			Function: schema.FunctionCall{Name: "step", Arguments: `{}`},
		}}), nil
	}
	return schema.AssistantMessage("done", nil), nil
}

func (m *loopStubModel) Stream(ctx context.Context, in []*schema.Message, opts ...einomodel.Option) (*schema.StreamReader[*schema.Message], error) {
	msg, err := m.Generate(ctx, in, opts...)
	if err != nil {
		return nil, err
	}
	return schema.StreamReaderFromArray([]*schema.Message{msg}), nil
}

func (m *loopStubModel) WithTools([]*schema.ToolInfo) (einomodel.ToolCallingChatModel, error) {
	return m, nil
}

// ADKMaxIterations maps non-positive limits to math.MaxInt so eino ADK never
// falls back to its 20-round default, while InternalMaxIterations remains 200.
func TestADKMaxIterationsAndInternalBound(t *testing.T) {
	t.Parallel()
	if got := ADKMaxIterations(0); got != math.MaxInt {
		t.Fatalf("ADKMaxIterations(0) = %d, want math.MaxInt", got)
	}
	if got := ADKMaxIterations(-3); got != math.MaxInt {
		t.Fatalf("ADKMaxIterations(-3) = %d, want math.MaxInt", got)
	}
	if got := ADKMaxIterations(1); got != 1 {
		t.Fatalf("ADKMaxIterations(1) = %d, want 1", got)
	}
	if got := ADKMaxIterations(InternalMaxIterations); got != 200 {
		t.Fatalf("ADKMaxIterations(InternalMaxIterations) = %d, want 200", got)
	}

	// Unbounded (0 -> math.MaxInt) runs well past eino's 20-round zero fallback.
	ctx := context.Background()
	unboundedModel := &loopStubModel{limit: 25}
	cfg := &adk.ChatModelAgentConfig{
		Name:          "unbounded",
		Description:   "unbounded",
		Model:         unboundedModel,
		MaxIterations: ADKMaxIterations(0),
	}
	cfg.ToolsConfig.Tools = []einotool.BaseTool{recordTool{"step"}}
	ag, err := adk.NewChatModelAgent(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	it := adk.NewRunner(ctx, adk.RunnerConfig{Agent: ag}).Run(ctx, []*schema.Message{schema.UserMessage("go")})
	var last *schema.Message
	for {
		ev, ok := it.Next()
		if !ok {
			break
		}
		if ev.Err != nil {
			t.Fatalf("unbounded agent failed at call %d: %v", unboundedModel.calls.Load(), ev.Err)
		}
		if ev.Output != nil && ev.Output.MessageOutput != nil {
			m, err := ev.Output.MessageOutput.GetMessage()
			if err != nil {
				t.Fatal(err)
			}
			last = m
		}
	}
	if unboundedModel.calls.Load() != 26 || last == nil || last.Content != "done" {
		t.Fatalf("calls = %d, last = %+v; want 26 calls ending with done", unboundedModel.calls.Load(), last)
	}

	// Router.RunInternal enforces InternalMaxIterations = 200 on non-direct runs.
	e := newBindEnv(t, "a")
	e.chats.toolCalls = []schema.ToolCall{{
		ID:       "tc",
		Type:     "function",
		Function: schema.FunctionCall{Name: "step", Arguments: `{}`},
	}}
	e.chats.toolCallLimit = InternalMaxIterations + 5
	_, err = e.router.RunInternal(ctx, []*schema.Message{schema.UserMessage("go")}, InternalRun{
		Spec:  e.spec,
		Name:  "internal_loop",
		Tools: []einotool.BaseTool{recordTool{"step"}},
	})
	if !errors.Is(err, adk.ErrExceedMaxIterations) || len(e.chats.inputs) != InternalMaxIterations {
		t.Fatalf("RunInternal err = %v after %d calls, want ErrExceedMaxIterations at %d",
			err, len(e.chats.inputs), InternalMaxIterations)
	}
}
