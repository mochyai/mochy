package protocol_test

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"

	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/llm"
	"github.com/mochyai/mochy/internal/model/app"
	"github.com/mochyai/mochy/internal/model/data/protocol"
	"github.com/mochyai/mochy/internal/model/domain"
)

// claudeSigned is a streamed reply of one signed thinking and text.
func claudeSigned(thought, sig, text string) wireReply {
	return claudeEvents(claudeStart,
		`{"type":"content_block_start","index":0,"content_block":{"type":"thinking","thinking":"","signature":""}}`,
		`{"type":"content_block_delta","index":0,"delta":{"type":"thinking_delta","thinking":"`+thought+`"}}`,
		`{"type":"content_block_delta","index":0,"delta":{"type":"signature_delta","signature":"`+sig+`"}}`,
		`{"type":"content_block_start","index":1,"content_block":{"type":"text","text":""}}`,
		`{"type":"content_block_delta","index":1,"delta":{"type":"text_delta","text":"`+text+`"}}`,
		`{"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"output_tokens":1}}`,
		`{"type":"message_stop"}`)
}

// sentBlocks is the content blocks of message i of request r.
func sentBlocks(t *testing.T, n *native, r, i int) []map[string]any {
	t.Helper()
	msgs, _ := n.requests()[r].Body["messages"].([]any)
	if i >= len(msgs) {
		t.Fatalf("request %d has %d messages: %s", r, len(msgs), n.requests()[r].Raw)
	}
	var out []map[string]any
	for _, b := range msgs[i].(map[string]any)["content"].([]any) {
		out = append(out, b.(map[string]any))
	}
	return out
}

func blockTypes(blocks []map[string]any) string {
	var s []string
	for _, b := range blocks {
		s = append(s, b["type"].(string))
	}
	return strings.Join(s, ",")
}

// reusable is a client of n that takes any number of calls, without the
// one-request binding an attempt's transport holds.
func reusable(t *testing.T, n *native, cfg app.ModelConfig) llm.ToolCallingChatModel {
	t.Helper()
	cfg.BaseURL = n.srv.URL
	c, err := protocol.Models{}.New(context.Background(), domain.FormatAnthropic, cfg, n.srv.Client().Transport)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

// A reply that thought around its calls goes back in its own block order,
// each thinking with its signature (one with no text too), each call with
// the id its result answers, after history stored it.
func TestClaudeThinkingAroundCallsGoesBackInOrder(t *testing.T) {
	reply := claudeEvents(claudeStart,
		`{"type":"content_block_start","index":0,"content_block":{"type":"thinking","thinking":"","signature":""}}`,
		`{"type":"content_block_delta","index":0,"delta":{"type":"thinking_delta","thinking":"plan"}}`,
		`{"type":"content_block_delta","index":0,"delta":{"type":"signature_delta","signature":"s1"}}`,
		`{"type":"content_block_start","index":1,"content_block":{"type":"tool_use","id":"t1","name":"get_weather","input":{}}}`,
		`{"type":"content_block_delta","index":1,"delta":{"type":"input_json_delta","partial_json":"{\"city\":\"Paris\"}"}}`,
		`{"type":"content_block_start","index":2,"content_block":{"type":"thinking","thinking":"","signature":"s2"}}`,
		`{"type":"content_block_start","index":3,"content_block":{"type":"tool_use","id":"t2","name":"get_weather","input":{"city":"Rome"}}}`,
		`{"type":"message_delta","delta":{"stop_reason":"tool_use"},"usage":{"output_tokens":9}}`,
		`{"type":"message_stop"}`)
	n := newNative(t, reply, claudeText("done"))
	cfg := claudeCfg("claude-opus-5-5", "", false)
	cfg.Origin = "ch-1/claude-opus-5-5"
	out, err := call(t, n.attempt(domain.FormatAnthropic, cfg), true, hi())
	if err != nil {
		t.Fatal(err)
	}
	back := committed(t, out)
	next := append(hi(), back,
		&llm.Message{Role: llm.Tool, ToolCallID: "t1", Content: "18C"},
		&llm.Message{Role: llm.Tool, ToolCallID: "t2", Content: "21C"})
	if _, err := call(t, n.attempt(domain.FormatAnthropic, cfg), true, next); err != nil {
		t.Fatal(err)
	}
	blocks := sentBlocks(t, n, 1, 1)
	if got := blockTypes(blocks); got != "thinking,tool_use,thinking,tool_use" {
		t.Fatalf("blocks %s: %s", got, n.requests()[1].Raw)
	}
	check(t, blocks[0], []field{{[]string{"thinking"}, "plan"}, {[]string{"signature"}, "s1"}})
	check(t, blocks[1], []field{{[]string{"id"}, "t1"}, {[]string{"input", "city"}, "Paris"}})
	check(t, blocks[2], []field{{[]string{"thinking"}, ""}, {[]string{"signature"}, "s2"}})
	check(t, blocks[3], []field{{[]string{"id"}, "t2"}, {[]string{"input", "city"}, "Rome"}})
	if strings.Contains(string(n.requests()[1].Raw), "claude_blocks") {
		t.Fatal("the replay state reached the wire")
	}
}

// A reply that thought but cannot go back whole leaves no gap: it and
// every reply before it go without thinking, later replies keep theirs.
// A reply from elsewhere sent no thinking here and breaks nothing.
func TestClaudeLostThinkingLeavesNoGap(t *testing.T) {
	unsigned := claudeEvents(claudeStart,
		`{"type":"content_block_start","index":0,"content_block":{"type":"thinking","thinking":"","signature":""}}`,
		`{"type":"content_block_delta","index":0,"delta":{"type":"thinking_delta","thinking":"b"}}`,
		`{"type":"content_block_start","index":1,"content_block":{"type":"text","text":"rb"}}`,
		`{"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"output_tokens":1}}`)
	for _, tt := range []struct {
		name    string
		bOrigin string
		reply   wireReply
		want    [3]bool // whether A, B, C send thinking
	}{
		{"lost here", "ch-1/claude-opus-5-5", unsigned, [3]bool{false, false, true}},
		{"from another channel", "ch-2/claude-opus-5-5", claudeSigned("b", "sb", "rb"), [3]bool{true, false, true}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			n := newNative(t, claudeSigned("a", "sa", "ra"), tt.reply, claudeSigned("c", "sc", "rc"), claudeText("ok"))
			own := claudeCfg("claude-opus-5-5", "", false)
			own.Origin = "ch-1/claude-opus-5-5"
			other := own
			other.Origin = tt.bOrigin
			history := []*llm.Message{llm.UserMessage("1")}
			for k, cfg := range []app.ModelConfig{own, other, own} {
				out, err := call(t, n.attempt(domain.FormatAnthropic, cfg), true, history)
				if err != nil {
					t.Fatal(err)
				}
				history = append(history, committed(t, out), llm.UserMessage(string(rune('2'+k))))
			}
			if _, err := call(t, n.attempt(domain.FormatAnthropic, own), true, history); err != nil {
				t.Fatal(err)
			}
			for k, i := range []int{1, 3, 5} {
				got := sentBlocks(t, n, 3, i)[0]["type"] == "thinking"
				if got != tt.want[k] {
					t.Fatalf("reply %c sends thinking=%t, want %t: %s", 'A'+k, got, tt.want[k], n.requests()[3].Raw)
				}
			}
		})
	}
}

// A kept block order that no longer matches its reply's calls is not
// sent, and, as a reply that lost its thinking, leaves no gap behind it.
func TestClaudeBrokenSkeletonIsNotSent(t *testing.T) {
	aroundCalls := claudeEvents(claudeStart,
		`{"type":"content_block_start","index":0,"content_block":{"type":"thinking","thinking":"p","signature":"s1"}}`,
		`{"type":"content_block_start","index":1,"content_block":{"type":"tool_use","id":"t1","name":"get_weather","input":{"city":"Paris"}}}`,
		`{"type":"content_block_start","index":2,"content_block":{"type":"thinking","thinking":"q","signature":"s2"}}`,
		`{"type":"content_block_start","index":3,"content_block":{"type":"tool_use","id":"t2","name":"get_weather","input":{"city":"Rome"}}}`,
		`{"type":"message_delta","delta":{"stop_reason":"tool_use"},"usage":{"output_tokens":9}}`)
	n := newNative(t, claudeSigned("a", "sa", "ra"), aroundCalls, claudeSigned("c", "sc", "rc"), claudeText("ok"))
	cfg := claudeCfg("claude-opus-5-5", "", false)
	cfg.Origin = "ch-1/claude-opus-5-5"
	history := []*llm.Message{llm.UserMessage("1")}
	r0, err := call(t, n.attempt(domain.FormatAnthropic, cfg), true, history)
	if err != nil {
		t.Fatal(err)
	}
	history = append(history, committed(t, r0), llm.UserMessage("2"))
	r1, err := call(t, n.attempt(domain.FormatAnthropic, cfg), true, history)
	if err != nil {
		t.Fatal(err)
	}
	broken := committed(t, r1)
	broken.ToolCalls = broken.ToolCalls[:1]
	history = append(history, broken, &llm.Message{Role: llm.Tool, ToolCallID: "t1", Content: "18C"})
	r2, err := call(t, n.attempt(domain.FormatAnthropic, cfg), true, history)
	if err != nil {
		t.Fatal(err)
	}
	history = append(history, committed(t, r2), llm.UserMessage("4"))
	if _, err := call(t, n.attempt(domain.FormatAnthropic, cfg), true, history); err != nil {
		t.Fatal(err)
	}
	for k, i := range []int{1, 3, 5} {
		got := sentBlocks(t, n, 3, i)[0]["type"] == "thinking"
		if want := k == 2; got != want {
			t.Fatalf("reply %c sends thinking=%t, want %t: %s", 'A'+k, got, want, n.requests()[3].Raw)
		}
	}
	if got := blockTypes(sentBlocks(t, n, 3, 3)); got != "tool_use" {
		t.Fatalf("broken reply sent as %s", got)
	}
}

// When the newest reply lost its thinking, no reply sends any.
func TestClaudeNewestLostSendsNoThinking(t *testing.T) {
	unsigned := claudeEvents(claudeStart,
		`{"type":"content_block_start","index":0,"content_block":{"type":"thinking","thinking":"b","signature":""}}`,
		`{"type":"content_block_start","index":1,"content_block":{"type":"text","text":"rb"}}`,
		`{"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"output_tokens":1}}`)
	n := newNative(t, claudeSigned("a", "sa", "ra"), unsigned, claudeText("ok"))
	cfg := claudeCfg("claude-opus-5-5", "", false)
	cfg.Origin = "ch-1/claude-opus-5-5"
	var replies []*llm.Message
	for range 2 {
		out, err := call(t, n.attempt(domain.FormatAnthropic, cfg), true, hi())
		if err != nil {
			t.Fatal(err)
		}
		replies = append(replies, committed(t, out))
	}
	history := []*llm.Message{llm.UserMessage("1"), replies[0], llm.UserMessage("2"), replies[1], llm.UserMessage("3")}
	if _, err := call(t, n.attempt(domain.FormatAnthropic, cfg), true, history); err != nil {
		t.Fatal(err)
	}
	for _, i := range []int{1, 3} {
		if sentBlocks(t, n, 2, i)[0]["type"] == "thinking" {
			t.Fatalf("message %d sends thinking: %s", i, n.requests()[2].Raw)
		}
	}
}

// A result with no output still answers its call: a tool_result without
// content, never an empty text block in its place.
func TestClaudeEmptyToolResult(t *testing.T) {
	n := newNative(t, claudeText("ok"))
	msgs := []*llm.Message{llm.UserMessage("run"),
		{Role: llm.Assistant, ToolCalls: []llm.ToolCall{{ID: "c1", Function: llm.FunctionCall{Name: "exec_command", Arguments: `{}`}}}},
		{Role: llm.Tool, ToolCallID: "c1", ToolName: "exec_command"}}
	if _, err := call(t, n.attempt(domain.FormatAnthropic, claudeCfg("claude-opus-5-5", "", false)), false, msgs); err != nil {
		t.Fatal(err)
	}
	b := sentBlocks(t, n, 0, 2)
	if len(b) != 1 || b[0]["type"] != "tool_result" || b[0]["tool_use_id"] != "c1" || b[0]["is_error"] != false {
		t.Fatalf("result %v", b)
	}
	if _, ok := b[0]["content"]; ok {
		t.Fatalf("result carries content: %v", b[0])
	}
}

// Reasoning parts from another format go nowhere: their signatures are
// bound to no origin. The rest of the message stays; an assistant message left
// with no blocks is skipped instead of emitting an empty text block (which the
// Messages API rejects with 400), without merging adjacent user messages.
func TestClaudeSkipsReasoningParts(t *testing.T) {
	n := newNative(t, claudeText("ok"))
	withText := &llm.Message{Role: llm.Assistant, AssistantGenMultiContent: []llm.MessageOutputPart{
		{Type: llm.ChatMessagePartTypeReasoning, Reasoning: &llm.MessageOutputReasoning{Text: "r", Signature: "foreign"}},
		{Type: llm.ChatMessagePartTypeText, Text: "visible"}}}
	onlyReasoning := &llm.Message{Role: llm.Assistant, AssistantGenMultiContent: []llm.MessageOutputPart{
		{Type: llm.ChatMessagePartTypeReasoning, Reasoning: &llm.MessageOutputReasoning{Text: "r"}}}}
	msgs := []*llm.Message{llm.UserMessage("1"), withText, llm.UserMessage("2"), onlyReasoning, llm.UserMessage("3")}
	if _, err := call(t, n.attempt(domain.FormatAnthropic, claudeCfg("claude-opus-5-5", "", false)), false, msgs); err != nil {
		t.Fatal(err)
	}
	sent, _ := n.requests()[0].Body["messages"].([]any)
	if len(sent) != 4 {
		t.Fatalf("messages count = %d, want 4 (onlyReasoning skipped without merging user messages): %s", len(sent), n.requests()[0].Raw)
	}
	if b := sentBlocks(t, n, 0, 1); len(b) != 1 || b[0]["type"] != "text" || b[0]["text"] != "visible" {
		t.Fatalf("message 1: %v", b)
	}
	if b := sentBlocks(t, n, 0, 2); len(b) != 1 || b[0]["type"] != "text" || b[0]["text"] != "2" {
		t.Fatalf("message 2: %v", b)
	}
	if b := sentBlocks(t, n, 0, 3); len(b) != 1 || b[0]["type"] != "text" || b[0]["text"] != "3" {
		t.Fatalf("message 3: %v", b)
	}
}

// The agent passes its tools on each call and never a choice, so the
// request carries tools and no tool_choice, bound or not; a call that
// names a choice gets it.
func TestClaudeToolChoiceOnlyWhenAsked(t *testing.T) {
	n := newNative(t, claudeText("ok"))
	client := reusable(t, n, claudeCfg("claude-opus-5-5", "", false))
	bound, err := client.WithTools([]*llm.ToolInfo{weatherTool})
	if err != nil {
		t.Fatal(err)
	}
	forced := llm.ToolChoiceForced
	for i, tt := range []struct {
		client llm.ToolCallingChatModel
		opts   []llm.ModelOption
		want   any
	}{
		{client, []llm.ModelOption{withTools([]*llm.ToolInfo{weatherTool})}, nil},
		{bound, nil, nil},
		{bound, []llm.ModelOption{withToolChoice(forced)}, map[string]any{"type": "tool", "name": "get_weather"}},
	} {
		if _, err := tt.client.Generate(context.Background(), hi(), tt.opts...); err != nil {
			t.Fatal(err)
		}
		body := n.requests()[i].Body
		if tools, _ := body["tools"].([]any); len(tools) != 1 {
			t.Fatalf("request %d tools %v", i, body["tools"])
		}
		if got := body["tool_choice"]; (got == nil) != (tt.want == nil) || tt.want != nil && at(body, "tool_choice", "name") != "get_weather" {
			t.Fatalf("request %d tool_choice %v, want %v", i, got, tt.want)
		}
	}
	if _, err := bound.WithTools(nil); err != nil {
		t.Fatalf("binding no tools: %v", err)
	}
}

// A call's options reach the request, but the model is always the
// candidate's (its origin stamps the reply); the router's output budget
// wins over a call's; a tool without parameters takes an empty object schema;
// the channel's params, overlapping keys and all, give the same bytes
// every time, the operator's value winning.
func TestClaudeRequestOptionsAndParams(t *testing.T) {
	n := newNative(t, claudeText("ok"))
	cfg := claudeCfg("claude-opus-5-5", kernel.ThinkingMedium, false)
	cfg.Params = domain.DialectParams{"output_config.effort": "high", "metadata.user_id": "u", "metadata": `{"user_id":"x"}`}
	noParams := &llm.ToolInfo{Name: "ping", Desc: "Ping."}
	client := reusable(t, n, cfg)
	opts := []llm.ModelOption{withTemperature(0), withTopP(0),
		withStop([]string{"END"}), withMaxTokens(77), withTools([]*llm.ToolInfo{noParams})}
	for range 2 {
		if _, err := client.Generate(context.Background(), hi(), opts...); err != nil {
			t.Fatal(err)
		}
	}
	first, second := n.requests()[0], n.requests()[1]
	if string(first.Raw) != string(second.Raw) {
		t.Fatalf("two sends differ:\n%s\n%s", first.Raw, second.Raw)
	}
	check(t, first.Body, []field{{[]string{"model"}, "claude-opus-5-5"}, {[]string{"temperature"}, float64(0)},
		{[]string{"top_p"}, float64(0)}, {[]string{"max_tokens"}, float64(77)}, {[]string{"output_config", "effort"}, "high"},
		{[]string{"metadata", "user_id"}, "u"}})
	if stops, _ := first.Body["stop_sequences"].([]any); len(stops) != 1 || stops[0] != "END" {
		t.Fatalf("stop_sequences %v", first.Body["stop_sequences"])
	}
	tool := first.Body["tools"].([]any)[0].(map[string]any)
	if at(tool, "input_schema", "type") != "object" {
		t.Fatalf("tool %v", tool)
	}
	cfg.MaxOutput = 5000
	if _, err := reusable(t, n, cfg).Generate(context.Background(), hi(), opts...); err != nil {
		t.Fatal(err)
	}
	if got := n.requests()[2].Body["max_tokens"]; got != float64(5000) {
		t.Fatalf("max_tokens %v, want the router's 5000", got)
	}
}

// A reply that fails after it billed reports the usage with its error, for
// the attempt to settle once.
func TestClaudeGenerateFailureKeepsUsage(t *testing.T) {
	n := newNative(t, claudeEvents(
		`{"type":"message_start","message":{"id":"m","type":"message","role":"assistant","model":"c","content":[],"usage":{"input_tokens":40,"cache_read_input_tokens":10,"output_tokens":0}}}`,
		`{"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}`,
		`{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"par"}}`,
		`{"type":"error","error":{"type":"overloaded_error","message":"Overloaded"}}`))
	_, err := call(t, n.attempt(domain.FormatAnthropic, claudeCfg("claude-opus-5-5", "", false)), false, hi())
	var billed *app.UsageError
	if !errors.As(err, &billed) || billed.Usage.PromptTokens != 50 || billed.Usage.PromptTokenDetails.CachedTokens != 10 {
		t.Fatalf("err = %v (%+v)", err, billed)
	}
	if !strings.Contains(err.Error(), "overloaded_error") {
		t.Fatalf("err %v lost the error's type", err)
	}
}

// brokenBody is a stream that delivers its text and then fails with a
// read error that wraps io.EOF.
type brokenBody struct{ r io.Reader }

func (b brokenBody) Read(p []byte) (int, error) {
	n, err := b.r.Read(p)
	if err == io.EOF {
		return n, fmt.Errorf("connection failed: %w", io.EOF)
	}
	return n, err
}
func (brokenBody) Close() error { return nil }

type brokenStream struct{ body string }

func (b brokenStream) RoundTrip(r *http.Request) (*http.Response, error) {
	return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"text/event-stream"}},
		Body: brokenBody{strings.NewReader(b.body)}, Request: r}, nil
}

// A stream broken by a read error is a failed call for Generate too, never
// the reply cut where it broke.
func TestClaudeGenerateBrokenStreamFails(t *testing.T) {
	rt := brokenStream{body: claudeEvents(claudeStart,
		`{"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}`,
		`{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"half"}}`).Body}
	c, err := protocol.Models{}.New(context.Background(), domain.FormatAnthropic, app.ModelConfig{Upstream: "claude-opus-5-5"}, rt)
	if err != nil {
		t.Fatal(err)
	}
	out, err := c.Generate(context.Background(), hi())
	if err == nil || !strings.Contains(err.Error(), "connection failed") {
		t.Fatalf("Generate = %+v, %v; want the read error", out, err)
	}
}

// The client reads nothing from the process environment: an empty base is
// the official API, whatever ANTHROPIC_BASE_URL says.
func TestClaudeIgnoresEnvironment(t *testing.T) {
	t.Setenv("ANTHROPIC_BASE_URL", "http://127.0.0.1:1/elsewhere")
	t.Setenv("ANTHROPIC_MODEL", "claude-from-env")
	rt := &urlSeen{}
	c, err := protocol.Models{}.New(context.Background(), domain.FormatAnthropic, app.ModelConfig{Upstream: "claude-opus-5-5"}, rt)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.Generate(context.Background(), hi()); !errors.Is(err, errStop) {
		t.Fatalf("Generate err = %v, want the transport's error", err)
	}
	if want := "https://api.anthropic.com/v1/messages"; rt.url != want {
		t.Fatalf("request URL = %q, want %q", rt.url, want)
	}
	if _, err := (protocol.Models{}).New(context.Background(), domain.FormatAnthropic, app.ModelConfig{}, rt); err == nil {
		t.Fatal("a client without a model was built from the environment")
	}
}

// One bound client serves calls at once: each request builds its own
// tools and breakpoints.
func TestClaudeConcurrentCalls(t *testing.T) {
	n := newNative(t, claudeText("ok"))
	bound, err := reusable(t, n, claudeCfg("claude-opus-5-5", "", false)).WithTools([]*llm.ToolInfo{weatherTool})
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	for i := range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			var err error
			if i%2 == 0 {
				_, err = bound.Generate(context.Background(), hi())
			} else {
				_, err = call(t, &attempt{client: bound}, true, hi())
			}
			if err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	for _, r := range n.requests() {
		if c := strings.Count(string(r.Raw), `"cache_control"`); c != 2 {
			t.Fatalf("%d breakpoints: %s", c, r.Raw)
		}
	}
}

var _ http.RoundTripper = (*urlSeen)(nil)

// Each failure case fails the call cleanly: a request that cannot be built,
// an HTTP error, a non-SSE reply, or a stream that breaks after it opened.
func TestClaudeFailures(t *testing.T) {
	broken := claudeEvents(claudeStart, `{"type":"error","error":{"type":"overloaded_error","message":"Overloaded"}}`)
	for _, tt := range []struct {
		name  string
		reply wireReply
		input []*llm.Message
		noReq bool
	}{
		{"request not built", claudeText("ok"), []*llm.Message{llm.SystemMessage("only")}, true},
		{"HTTP failure", wireReply{Status: 529, Type: "application/json", Body: `{"type":"error","error":{"type":"overloaded_error","message":"x"}}`}, hi(), false},
		{"not an event stream", wireReply{Type: "application/json", Body: `{"type":"message"}`}, hi(), false},
		{"broken after it opened", broken, hi(), false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			n := newNative(t, tt.reply)
			a := n.attempt(domain.FormatAnthropic, claudeCfg("claude-opus-5-5", "", false))
			if _, err := a.client.Generate(t.Context(), tt.input); err == nil {
				t.Fatal("the call passed")
			}
			if tt.noReq && len(n.requests()) != 0 {
				t.Fatalf("sent %d upstream requests, want 0", len(n.requests()))
			}
		})
	}
}

// A call's tool choice maps as the API takes it.
func TestClaudeToolChoices(t *testing.T) {
	other := &llm.ToolInfo{Name: "other", Desc: "Other."}
	for _, tt := range []struct {
		name    string
		choice  llm.ToolChoice
		allowed []string
		tools   []*llm.ToolInfo
		want    string // the tool_choice type, or "error"
	}{
		{"forbidden", llm.ToolChoiceForbidden, nil, []*llm.ToolInfo{weatherTool}, "none"},
		{"allowed", llm.ToolChoiceAllowed, nil, []*llm.ToolInfo{weatherTool}, "auto"},
		{"allowed with names", llm.ToolChoiceAllowed, []string{"get_weather"}, []*llm.ToolInfo{weatherTool}, "error"},
		{"forced one of many", llm.ToolChoiceForced, nil, []*llm.ToolInfo{weatherTool, other}, "any"},
		{"forced named", llm.ToolChoiceForced, []string{"other"}, []*llm.ToolInfo{weatherTool, other}, "tool"},
		{"forced unknown", llm.ToolChoiceForced, []string{"nope"}, []*llm.ToolInfo{weatherTool}, "error"},
		{"forced two names", llm.ToolChoiceForced, []string{"get_weather", "other"}, []*llm.ToolInfo{weatherTool, other}, "error"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			n := newNative(t, claudeText("ok"))
			opts := []llm.ModelOption{withTools(tt.tools), withToolChoice(tt.choice, tt.allowed...)}
			_, err := reusable(t, n, claudeCfg("claude-opus-5-5", "", false)).Generate(context.Background(), hi(), opts...)
			if tt.want == "error" {
				if err == nil {
					t.Fatal("the request was built")
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if got := at(n.requests()[0].Body, "tool_choice", "type"); got != tt.want {
				t.Fatalf("tool_choice %v, want %s", n.requests()[0].Body["tool_choice"], tt.want)
			}
		})
	}
}

// Interleaved text/tool order survives switching between Claude channels (and
// does not invalidate later same-origin thinking) as well as Responses->Claude.
func TestClaudePreservesInterleavedOrderAcrossChannelsAndResponses(t *testing.T) {
	interleaved := claudeEvents(claudeStart,
		`{"type":"content_block_start","index":0,"content_block":{"type":"thinking","thinking":"p1","signature":"s1"}}`,
		`{"type":"content_block_start","index":1,"content_block":{"type":"text","text":"step 1"}}`,
		`{"type":"content_block_start","index":2,"content_block":{"type":"tool_use","id":"t1","name":"get_weather","input":{"city":"Paris"}}}`,
		`{"type":"content_block_start","index":3,"content_block":{"type":"thinking","thinking":"p2","signature":"s2"}}`,
		`{"type":"content_block_start","index":4,"content_block":{"type":"text","text":"step 2"}}`,
		`{"type":"content_block_start","index":5,"content_block":{"type":"tool_use","id":"t2","name":"get_weather","input":{"city":"Rome"}}}`,
		`{"type":"message_delta","delta":{"stop_reason":"tool_use"},"usage":{"output_tokens":9}}`,
		`{"type":"message_stop"}`)
	cfgA := claudeCfg("claude-opus-5-5", "", false)
	cfgA.Origin = "ch-a/claude-opus-5-5"
	cfgB := claudeCfg("claude-opus-5-5", "", false)
	cfgB.Origin = "ch-b/claude-opus-5-5"

	n := newNative(t, interleaved, claudeText("ok"))
	first, err := call(t, n.attempt(domain.FormatAnthropic, cfgA), true, hi())
	if err != nil {
		t.Fatal(err)
	}
	backA := committed(t, first)
	histAB := []*llm.Message{
		llm.UserMessage("1"),
		backA,
		&llm.Message{Role: llm.Tool, ToolCallID: "t1", Content: "18C"},
		&llm.Message{Role: llm.Tool, ToolCallID: "t2", Content: "21C"},
	}
	// Send on cfgB first (interleaved ch-a reply without signatures).
	if _, err := call(t, n.attempt(domain.FormatAnthropic, cfgB), true, histAB); err != nil {
		t.Fatal(err)
	}
	blocksB := sentBlocks(t, n, 1, 1)
	if got := blockTypes(blocksB); got != "text,tool_use,text,tool_use" {
		t.Fatalf("cross-channel blocks = %s, want text,tool_use,text,tool_use", got)
	}
	if blocksB[0]["text"] != "step 1" || blocksB[1]["id"] != "t1" || blocksB[2]["text"] != "step 2" || blocksB[3]["id"] != "t2" {
		t.Fatalf("cross-channel block payloads = %v", blocksB)
	}
	if raw := string(n.requests()[1].Raw); strings.Contains(raw, "s1") || strings.Contains(raw, "s2") {
		t.Fatalf("foreign signatures leaked: %s", raw)
	}

	// Send A -> B -> A: verify foreign non-thinking skeleton from cfgB neither
	// invalidates earlier same-origin thinking nor triggers claudeLost.
	nABA := newNative(t, claudeSigned("early", "s-early", "ok1"), interleaved, claudeSigned("later", "s-later", "done"), claudeText("ok"))
	signedA1, err := call(t, nABA.attempt(domain.FormatAnthropic, cfgA), true, []*llm.Message{llm.UserMessage("1")})
	if err != nil {
		t.Fatal(err)
	}
	cA1 := committed(t, signedA1)
	replyB, err := call(t, nABA.attempt(domain.FormatAnthropic, cfgB), true, []*llm.Message{llm.UserMessage("1"), cA1, llm.UserMessage("2")})
	if err != nil {
		t.Fatal(err)
	}
	cB := committed(t, replyB)
	histBackToA := []*llm.Message{
		llm.UserMessage("1"),
		cA1,
		llm.UserMessage("2"),
		cB,
		&llm.Message{Role: llm.Tool, ToolCallID: "t1", Content: "18C"},
		&llm.Message{Role: llm.Tool, ToolCallID: "t2", Content: "21C"},
	}
	signedA2, err := call(t, nABA.attempt(domain.FormatAnthropic, cfgA), true, histBackToA)
	if err != nil {
		t.Fatal(err)
	}
	if got := blockTypes(sentBlocks(t, nABA, 2, 1)); got != "thinking,text" {
		t.Fatalf("earlier same-origin reply lost thinking: %s", got)
	}
	if got := blockTypes(sentBlocks(t, nABA, 2, 3)); got != "text,tool_use,text,tool_use" {
		t.Fatalf("foreign skeleton blocks = %s", got)
	}
	histFinal := append(append([]*llm.Message(nil), histBackToA...), committed(t, signedA2), llm.UserMessage("final"))
	if _, err := call(t, nABA.attempt(domain.FormatAnthropic, cfgA), true, histFinal); err != nil {
		t.Fatal(err)
	}
	if got := blockTypes(sentBlocks(t, nABA, 3, 1)); got != "thinking,text" {
		t.Fatalf("earlier same-origin reply lost thinking on next turn: %s", got)
	}
	if got := blockTypes(sentBlocks(t, nABA, 3, 5)); got != "thinking,text" {
		t.Fatalf("newer same-origin reply lost thinking because of foreign skeleton: %s", got)
	}

	// Responses interleaved reply -> Claude preserves text/tool_use order and drops encrypted reasoning.
	r1 := `{"type":"reasoning","id":"rs_1","summary":[{"type":"summary_text","text":"think"}],"encrypted_content":"ENC-R"}`
	m1 := `{"type":"message","id":"msg_1","status":"completed","role":"assistant","phase":"commentary","content":[{"type":"output_text","text":"checking","annotations":[]}]}`
	fc := `{"type":"function_call","id":"fc_1","call_id":"call_r1","name":"get_weather","arguments":"{\"city\":\"Berlin\"}","status":"completed"}`
	m2 := `{"type":"message","id":"msg_2","status":"completed","role":"assistant","phase":"commentary","content":[{"type":"output_text","text":"retrying","annotations":[]}]}`
	fc2 := `{"type":"function_call","id":"fc_2","call_id":"call_r2","name":"get_weather","arguments":"{\"city\":\"Tokyo\"}","status":"completed"}`
	respUp := newNative(t, respEvents(respDone(r1+","+m1+","+fc+","+m2+","+fc2)))
	respOut, err := call(t, respUp.attempt(domain.FormatOpenAIResponses, app.ModelConfig{Origin: "ch-r/gpt"}), true, hi())
	if err != nil {
		t.Fatal(err)
	}
	nResp := newNative(t, claudeText("ok"))
	respHist := []*llm.Message{
		llm.UserMessage("1"),
		committed(t, respOut),
		&llm.Message{Role: llm.Tool, ToolCallID: "call_r1", Content: "15C"},
		&llm.Message{Role: llm.Tool, ToolCallID: "call_r2", Content: "22C"},
	}
	if _, err := call(t, nResp.attempt(domain.FormatAnthropic, cfgA), true, respHist); err != nil {
		t.Fatal(err)
	}
	if raw := string(nResp.requests()[0].Raw); strings.Contains(raw, "ENC-R") || strings.Contains(raw, "rs_1") {
		t.Fatalf("Responses private fields leaked to Claude: %s", raw)
	}
	blocksR := sentBlocks(t, nResp, 0, 1)
	if got := blockTypes(blocksR); got != "text,tool_use,text,tool_use" {
		t.Fatalf("Responses->Claude blocks = %s, want text,tool_use,text,tool_use", got)
	}
	if blocksR[0]["text"] != "checking" || blocksR[1]["id"] != "call_r1" || blocksR[2]["text"] != "retrying" || blocksR[3]["id"] != "call_r2" {
		t.Fatalf("Responses->Claude block payloads = %v", blocksR)
	}
}
