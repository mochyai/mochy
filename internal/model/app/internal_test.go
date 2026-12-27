package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/mochyai/mochy/internal/llm"
	"github.com/mochyai/mochy/internal/model/domain"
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
		got, err := e.router.RunInternal(context.Background(), []*llm.Message{llm.UserMessage("x")},
			InternalRun{Spec: e.spec, Direct: direct})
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

type recordTool struct {
	name string
	run  func(ctx context.Context, args string) (string, error)
}

func (r recordTool) Info(context.Context) (*llm.ToolInfo, error) {
	return &llm.ToolInfo{Name: r.name, Desc: r.name}, nil
}

func (r recordTool) InvokableRun(ctx context.Context, args string, _ ...llm.ToolOption) (string, error) {
	if r.run != nil {
		return r.run(ctx, args)
	}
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
	orig := []*llm.Message{llm.UserMessage("in")}
	if _, err := e.router.RunInternal(context.Background(), orig,
		InternalRun{Spec: spec, Instruction: "only this", Direct: true}); err != nil {
		t.Fatal(err)
	}
	if len(orig) != 1 || orig[0].Role != llm.User || orig[0].Content != "in" {
		t.Fatalf("caller slice mutated: %+v", orig)
	}
	in := e.chats.inputs[0]
	if e.chats.tools != 0 || len(in) != 2 || in[0].Role != llm.System || in[0].Content != "only this" {
		t.Fatalf("tools bound %d, input %+v", e.chats.tools, in)
	}
	if c := e.chats.configs[0]; c.Effort != "low" || c.Output == nil || c.Output.Name != "codex_output_schema" {
		t.Fatalf("config %+v", c)
	}
	e = newBindEnv(t, "a")
	if _, err := e.router.RunInternal(context.Background(), []*llm.Message{llm.UserMessage("in")},
		InternalRun{Spec: e.spec, Tools: []llm.BaseTool{recordTool{name: "memories_read"}, recordTool{name: "write_file"}}}); err != nil {
		t.Fatal(err)
	}
	if e.chats.tools != 1 {
		t.Fatalf("WithTools calls = %d, want 1", e.chats.tools)
	}
	for _, m := range e.chats.inputs[0] {
		if m.Role == llm.System {
			t.Fatal("an agent run without an instruction sent a system message", m.Content)
		}
	}
}

// A direct call is one model call: it takes no tools.
func TestInternalRunRejectsDirectWithTools(t *testing.T) {
	t.Parallel()
	e := newBindEnv(t, "a")
	_, err := e.router.RunInternal(context.Background(), nil, InternalRun{Spec: e.spec, Direct: true, Tools: []llm.BaseTool{recordTool{name: "x"}}})
	if !errors.Is(err, ErrDirectWithTools) || len(e.sender.channels()) != 0 {
		t.Fatal(err)
	}
}

// A completed request is charged although a later one is cancelled: its
// usage row is finished before the run returns.
func TestInternalRunUsageSurvivesLaterCancellation(t *testing.T) {
	t.Parallel()
	e := newBindEnv(t, "a")
	if _, err := e.router.RunInternal(context.Background(), []*llm.Message{llm.UserMessage("x")}, InternalRun{Spec: e.spec, Direct: true}); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := e.router.RunInternal(ctx, []*llm.Message{llm.UserMessage("y")}, InternalRun{Spec: e.spec, Direct: true}); err == nil {
		t.Fatal("a cancelled run succeeded")
	}
	if ev := e.usage.events; len(ev) < 2 || ev[0] != "begin:a" || ev[1] != "finish:a:ok" {
		t.Fatalf("usage %v", ev)
	}
}

// Router.RunInternal enforces the 200-round limit on non-direct runs and stops
// before executing dead-end tools on the 200th round.
func TestInternalRunMaxIterationsBound(t *testing.T) {
	t.Parallel()
	var toolCalls atomic.Int32
	e := newBindEnv(t, "a")
	e.chats.toolCalls = []llm.ToolCall{{
		ID:       "tc",
		Type:     "function",
		Function: llm.FunctionCall{Name: "step", Arguments: `{}`},
	}}
	e.chats.toolCallLimit = 205
	_, err := e.router.RunInternal(context.Background(), []*llm.Message{llm.UserMessage("go")}, InternalRun{
		Spec: e.spec,
		Tools: []llm.BaseTool{recordTool{name: "step", run: func(context.Context, string) (string, error) {
			toolCalls.Add(1)
			return "ok", nil
		}}},
	})
	if !errors.Is(err, ErrExceedMaxIterations) || len(e.chats.inputs) != 200 {
		t.Fatalf("RunInternal err = %v after %d calls, want ErrExceedMaxIterations at 200",
			err, len(e.chats.inputs))
	}
	if got := toolCalls.Load(); got != 199 {
		t.Fatalf("tool calls = %d, want 199 (must not run dead-end round-200 tools)", got)
	}
}

type scriptChatAdapter struct {
	fakeChats
	replies []*llm.Message
	idx     atomic.Int32
	tools   atomic.Int32
}

func (c *scriptChatAdapter) New(_ context.Context, _ domain.Format, _ ModelConfig, _ http.RoundTripper) (llm.ToolCallingChatModel, error) {
	return c, nil
}

func (c *scriptChatAdapter) WithTools(tools []*llm.ToolInfo) (llm.ToolCallingChatModel, error) {
	c.tools.Store(int32(len(tools)))
	return c, nil
}

func (c *scriptChatAdapter) Generate(_ context.Context, in []*llm.Message, _ ...llm.ModelOption) (*llm.Message, error) {
	i := int(c.idx.Add(1) - 1)
	c.mu.Lock()
	c.inputs = append(c.inputs, slices.Clone(in))
	c.mu.Unlock()
	if i >= len(c.replies) {
		return nil, fmt.Errorf("unexpected model call %d", i)
	}
	return c.replies[i], nil
}

func (c *scriptChatAdapter) Stream(context.Context, []*llm.Message, ...llm.ModelOption) (*llm.StreamReader[*llm.Message], error) {
	return nil, errors.New("not used")
}

func newScriptBindEnv(t *testing.T, replies []*llm.Message) (*bindEnv, *scriptChatAdapter) {
	t.Helper()
	e := newBindEnv(t, "a")
	sc := &scriptChatAdapter{replies: replies}
	e.router = NewRouter(e.routes, e.states, e.sender, sc, e.creds, e.images, e.usage.log(), true, noBackoff)
	return e, sc
}

func TestInternalRunMultiRoundToolsAndLifecycle(t *testing.T) {
	t.Parallel()
	t.Run("multi-round tools finish sequentially before return and do not mutate caller slice", func(t *testing.T) {
		var inFlight, maxInFlight atomic.Int32
		var finished atomic.Int32
		var order []string
		replies := []*llm.Message{
			llm.AssistantMessage("", []llm.ToolCall{
				{ID: "c1", Type: "function", Function: llm.FunctionCall{Name: "t1", Arguments: `{"n":1}`}},
				{ID: "c2", Type: "function", Function: llm.FunctionCall{Name: "t2", Arguments: `{"n":2}`}},
			}),
			llm.AssistantMessage("all done", nil),
		}
		e, sc := newScriptBindEnv(t, replies)
		orig := []*llm.Message{llm.UserMessage("start")}
		makeTool := func(name string) llm.BaseTool {
			return recordTool{name: name, run: func(_ context.Context, args string) (string, error) {
				if n := inFlight.Add(1); n > maxInFlight.Load() {
					maxInFlight.Store(n)
				}
				order = append(order, name+":"+args)
				inFlight.Add(-1)
				finished.Add(1)
				return "res:" + name, nil
			}}
		}
		out, err := e.router.RunInternal(context.Background(), orig, InternalRun{
			Spec:  e.spec,
			Tools: []llm.BaseTool{makeTool("t1"), makeTool("t2")},
		})
		if err != nil {
			t.Fatal(err)
		}
		if len(orig) != 1 || orig[0].Content != "start" {
			t.Fatalf("caller slice mutated: %+v", orig)
		}
		if maxInFlight.Load() != 1 || inFlight.Load() != 0 || finished.Load() != 2 {
			t.Fatalf("inFlight=%d maxInFlight=%d finished=%d", inFlight.Load(), maxInFlight.Load(), finished.Load())
		}
		if !slices.Equal(order, []string{`t1:{"n":1}`, `t2:{"n":2}`}) {
			t.Fatalf("order = %v", order)
		}
		if len(out) != 4 || out[1].Role != llm.Tool || out[1].Content != "res:t1" || out[1].ToolCallID != "c1" ||
			out[2].Role != llm.Tool || out[2].Content != "res:t2" || out[2].ToolCallID != "c2" ||
			out[3].Role != llm.Assistant || out[3].Content != "all done" {
			t.Fatalf("out = %+v", out)
		}
		if len(sc.inputs) != 2 || len(sc.inputs[1]) != 4 {
			t.Fatalf("round 2 input len = %d", len(sc.inputs[1]))
		}
	})

	t.Run("tool error stops run", func(t *testing.T) {
		boom := errors.New("tool boom")
		e, _ := newScriptBindEnv(t, []*llm.Message{
			llm.AssistantMessage("", []llm.ToolCall{{ID: "c1", Type: "function", Function: llm.FunctionCall{Name: "t1", Arguments: `{}`}}}),
		})
		_, err := e.router.RunInternal(context.Background(), []*llm.Message{llm.UserMessage("go")}, InternalRun{
			Spec: e.spec,
			Tools: []llm.BaseTool{recordTool{name: "t1", run: func(context.Context, string) (string, error) {
				return "", boom
			}}},
		})
		if !errors.Is(err, boom) {
			t.Fatalf("err = %v, want %v", err, boom)
		}
	})

	t.Run("tool panic recovers to error", func(t *testing.T) {
		e, _ := newScriptBindEnv(t, []*llm.Message{
			llm.AssistantMessage("", []llm.ToolCall{{ID: "c1", Type: "function", Function: llm.FunctionCall{Name: "t1", Arguments: `{}`}}}),
		})
		_, err := e.router.RunInternal(context.Background(), []*llm.Message{llm.UserMessage("go")}, InternalRun{
			Spec: e.spec,
			Tools: []llm.BaseTool{recordTool{name: "t1", run: func(context.Context, string) (string, error) {
				panic("bad tool")
			}}},
		})
		if err == nil || !strings.Contains(err.Error(), "bad tool") {
			t.Fatalf("err = %v, want panic message", err)
		}
	})

	t.Run("nil reply returns error", func(t *testing.T) {
		e, _ := newScriptBindEnv(t, []*llm.Message{nil})
		_, err := e.router.RunInternal(context.Background(), []*llm.Message{llm.UserMessage("go")}, InternalRun{
			Spec:   e.spec,
			Direct: true,
		})
		if err == nil || !strings.Contains(err.Error(), "no reply") {
			t.Fatalf("err = %v, want no reply error", err)
		}
	})

	t.Run("empty direct reply succeeds", func(t *testing.T) {
		e, _ := newScriptBindEnv(t, []*llm.Message{llm.AssistantMessage("", nil)})
		out, err := e.router.RunInternal(context.Background(), []*llm.Message{llm.UserMessage("go")}, InternalRun{
			Spec:   e.spec,
			Direct: true,
		})
		if err != nil || len(out) != 1 || out[0].Content != "" {
			t.Fatalf("out=%+v err=%v, want single empty assistant reply", out, err)
		}
	})

	t.Run("adapter panic recovers to error and stops wait timers", func(t *testing.T) {
		e := newBindEnv(t, "a")
		e.router = NewRouter(e.routes, e.states, e.sender, &panickingChats{fakeChats: &fakeChats{}}, e.creds, e.images, e.usage.log(), true, noBackoff)
		_, err := e.router.RunInternal(context.Background(), []*llm.Message{llm.UserMessage("go")}, InternalRun{
			Spec:   e.spec,
			Direct: true,
		})
		if err == nil || !strings.Contains(err.Error(), "adapter boom") {
			t.Fatalf("err = %v, want recovered adapter panic", err)
		}
	})
}

type panickingChats struct {
	*fakeChats
}

func (p *panickingChats) New(_ context.Context, _ domain.Format, _ ModelConfig, _ http.RoundTripper) (llm.ToolCallingChatModel, error) {
	return p, nil
}

func (p *panickingChats) WithTools([]*llm.ToolInfo) (llm.ToolCallingChatModel, error) {
	return p, nil
}

func (*panickingChats) Generate(context.Context, []*llm.Message, ...llm.ModelOption) (*llm.Message, error) {
	panic("adapter boom")
}

func (*panickingChats) Stream(context.Context, []*llm.Message, ...llm.ModelOption) (*llm.StreamReader[*llm.Message], error) {
	panic("adapter boom")
}
