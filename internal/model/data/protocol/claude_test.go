package protocol_test

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/cloudwego/eino/schema"

	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/model/app"
	"github.com/mochyai/mochy/internal/model/data/protocol"
	"github.com/mochyai/mochy/internal/model/domain"
	"github.com/mochyai/mochy/internal/msg"
	msgwire "github.com/mochyai/mochy/internal/msg/wire"
)

// claudeEvents is an Anthropic event stream of the given data lines.
func claudeEvents(data ...string) wireReply {
	var b strings.Builder
	for _, d := range data {
		typ := d[strings.Index(d, `"type":"`)+8:]
		typ = typ[:strings.Index(typ, `"`)]
		fmt.Fprintf(&b, "event: %s\ndata: %s\n\n", typ, d)
	}
	return wireReply{Type: "text/event-stream", Body: b.String()}
}

const claudeStart = `{"type":"message_start","message":{"id":"msg_test","type":"message","role":"assistant",` +
	`"model":"claude-test","content":[],"usage":{"input_tokens":1,"output_tokens":0}}}`

// claudeText is a streamed reply of one text block.
func claudeText(text string) wireReply {
	return claudeEvents(claudeStart,
		`{"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}`,
		`{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"`+text+`"}}`,
		`{"type":"content_block_stop","index":0}`,
		`{"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"output_tokens":1}}`,
		`{"type":"message_stop"}`)
}

// claudeLimit is the Messages API rejection of input plus max_tokens.
func claudeLimit(input int) wireReply {
	return wireReply{Status: 400, Type: "application/json", Body: `{"type":"error","error":{"type":"invalid_request_error",` +
		`"message":"input length and ` + "`max_tokens`" + ` exceed context limit: ` + strconv.Itoa(input) +
		` + 128000 > 200000, decrease input length or ` + "`max_tokens`" + ` and try again"}}`}
}

// claudeCfg is the client of catalog model id at level, sent as upstream.
func claudeCfg(id string, level kernel.ThinkingLevel, custom bool) app.ModelConfig {
	fam, _ := domain.EmbeddedModelBundle().FamilyOf(id)
	return app.ModelConfig{Upstream: id, Thinking: level, Family: fam, CustomThinking: custom}
}

// call runs one request of a, streamed or not.
func call(t *testing.T, a *attempt, stream bool, msgs []*schema.Message) (*schema.Message, error) {
	t.Helper()
	if !stream {
		return a.client.Generate(context.Background(), msgs)
	}
	sr, err := a.client.Stream(context.Background(), msgs)
	if err != nil {
		return nil, err
	}
	return concat(sr)
}

func hi() []*schema.Message { return []*schema.Message{schema.UserMessage("hi")} }

// Old TestClaudeShrinksOutputToWindow modes, TestClaudeHaikuOffSaysDisabled,
// TestClaudeProtocolOtherModelIsASwitch, TestClaudeProtocolFamilyEffort and
// the anthropic rows of TestUserLadderEncodingPerProtocol,
// TestFamilyLadderAcrossProtocols and TestAutoPerFamily (code:model#50,
// commits-3#23): every level is adaptive thinking shown summarized, its
// effort in output_config; off is disabled only where the family's own
// ladder can stop thinking (of Claude, Haiku), else the lightest effort;
// unset is adaptive with no effort. Nothing ever asks for a budget, which
// Haiku 5.5 rejects.
func TestClaudeThinkingPerLevel(t *testing.T) {
	t.Parallel()
	type row struct {
		id         string
		level      kernel.ThinkingLevel
		custom     bool
		wantType   string
		wantEffort string // "" is absent
	}
	rows := []row{
		{"claude-opus-5-5", kernel.ThinkingAuto, false, "adaptive", ""},
		{"claude-opus-5-5", kernel.ThinkingAuto, true, "adaptive", ""},
		{"minimax-m3", kernel.ThinkingAuto, false, "adaptive", ""},
		{"minimax-m3", kernel.ThinkingAuto, true, "adaptive", ""},
		{"claude-opus-4-6", "", false, "adaptive", ""},
		{"claude-opus-4-6", kernel.ThinkingOff, false, "adaptive", "low"},
		{"claude-haiku-5-5", kernel.ThinkingOff, false, "disabled", ""},
		{"claude-haiku-5-5", "", false, "adaptive", ""},
		{"qwen3.8-max", kernel.ThinkingOff, false, "disabled", ""},
		{"qwen3.8-max", kernel.ThinkingLow, false, "adaptive", ""},
		{"qwen3.8-max", kernel.ThinkingMax, false, "adaptive", ""},
		{"qwen3.8-max", "", false, "adaptive", ""},
		{"glm-5.3", kernel.ThinkingOff, false, "adaptive", "low"},
		{"glm-5.3", kernel.ThinkingMedium, false, "adaptive", "high"},
		{"glm-5.3", "", false, "adaptive", ""},
		{"deepseek-v4-pro", kernel.ThinkingOff, false, "disabled", ""},
		{"deepseek-v4-pro", kernel.ThinkingMax, false, "adaptive", "max"},
		{"kimi-k3", kernel.ThinkingLow, false, "adaptive", "low"},
		{"gpt-6.1-sol", kernel.ThinkingOff, false, "adaptive", "low"},
		{"gpt-6-luna", kernel.ThinkingOff, false, "disabled", ""},
		{"minimax-m3", "", false, "adaptive", ""},
		{"ernie-5", kernel.ThinkingOff, false, "adaptive", ""},
		{"ernie-5", kernel.ThinkingMax, false, "adaptive", ""},
		{"ernie-5", "deep", true, "adaptive", "deep"},
		{"ernie-5", kernel.ThinkingOff, true, "disabled", ""},
		{"claude-opus-5-5", kernel.ThinkingOff, true, "disabled", ""},
	}
	for _, l := range []kernel.ThinkingLevel{kernel.ThinkingLow, kernel.ThinkingMedium, kernel.ThinkingHigh,
		kernel.ThinkingXhigh, kernel.ThinkingMax} {
		rows = append(rows, row{"claude-opus-4-6", l, false, "adaptive", string(l)},
			row{"claude-haiku-5-5", l, false, "adaptive", string(l)})
	}
	for _, r := range rows {
		name := fmt.Sprintf("%s/%q/custom=%t", r.id, r.level, r.custom)
		t.Run(name, func(t *testing.T) {
			n := newNative(t, claudeText("ok"))
			if _, err := call(t, n.attempt(domain.FormatAnthropic, claudeCfg(r.id, r.level, r.custom)), false, hi()); err != nil {
				t.Fatal(err)
			}
			body := n.requests()[0].Body
			var effort any
			if r.wantEffort != "" {
				effort = r.wantEffort
			}
			var display any
			if r.wantType == "adaptive" {
				display = "summarized"
			}
			check(t, body, []field{{[]string{"thinking", "type"}, r.wantType},
				{[]string{"thinking", "display"}, display}, {[]string{"thinking", "budget_tokens"}, nil},
				{[]string{"output_config", "effort"}, effort}})
		})
	}
}

// Old TestClaudeStreamCarriesEffort (code:model#52): the stream path sends
// the effort too, as Generate does.
func TestClaudeStreamCarriesEffort(t *testing.T) {
	t.Parallel()
	for _, stream := range []bool{false, true} {
		n := newNative(t, claudeText("ok"))
		if _, err := call(t, n.attempt(domain.FormatAnthropic, claudeCfg("claude-opus-5-5", kernel.ThinkingMedium, false)),
			stream, hi()); err != nil {
			t.Fatal(err)
		}
		if got := at(n.requests()[0].Body, "output_config", "effort"); got != "medium" {
			t.Fatalf("stream=%t: effort %v", stream, got)
		}
	}
}

// Old TestClaudeEffortKeepsTools: a client bound to tools keeps its effort,
// and a request at an effort keeps the tools.
func TestClaudeEffortKeepsTools(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		level kernel.ThinkingLevel
		want  any
	}{{kernel.ThinkingMax, "max"}, {"", nil}} {
		n := newNative(t, claudeText("ok"))
		a := n.attempt(domain.FormatAnthropic, claudeCfg("claude-opus-5-5", tt.level, false))
		bound, err := a.client.WithTools([]*schema.ToolInfo{weatherTool})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := bound.Generate(context.Background(), hi()); err != nil {
			t.Fatal(err)
		}
		body := n.requests()[0].Body
		tools, _ := body["tools"].([]any)
		if len(tools) != 1 || at(tools[0].(map[string]any), "name") != "get_weather" {
			t.Fatalf("tools %v", body["tools"])
		}
		check(t, body, []field{{[]string{"output_config", "effort"}, tt.want}})
	}
}

// Old TestClaudeWireRequestMergesParallelToolResults (commits-2#13, #14):
// the results of one round go in one user message, in call order.
func TestClaudeWireRequestMergesParallelToolResults(t *testing.T) {
	t.Parallel()
	n := newNative(t, claudeText("ok"))
	assistant := &schema.Message{Role: schema.Assistant, ToolCalls: []schema.ToolCall{
		{ID: "exec", Function: schema.FunctionCall{Name: "exec_command", Arguments: `{}`}},
		{ID: "query", Function: schema.FunctionCall{Name: "query_environments", Arguments: `{}`}},
	}}
	msgs := []*schema.Message{schema.UserMessage("run tools"), assistant,
		{Role: schema.Tool, ToolCallID: "exec", ToolName: "exec_command", Content: "exec result"},
		{Role: schema.Tool, ToolCallID: "query", ToolName: "query_environments", Content: "query result"}}
	if _, err := call(t, n.attempt(domain.FormatAnthropic, claudeCfg("claude-opus-5-5", "", false)), false, msgs); err != nil {
		t.Fatal(err)
	}
	sent, _ := n.requests()[0].Body["messages"].([]any)
	if len(sent) != 3 {
		t.Fatalf("%d messages, want the results merged into one: %s", len(sent), n.requests()[0].Raw)
	}
	results := sent[2].(map[string]any)
	blocks, _ := results["content"].([]any)
	if results["role"] != "user" || len(blocks) != 2 {
		t.Fatalf("results message %v", results)
	}
	for i, id := range []string{"exec", "query"} {
		b := blocks[i].(map[string]any)
		if b["type"] != "tool_result" || b["tool_use_id"] != id {
			t.Fatalf("block %d = %v, want the tool_result of %s", i, b, id)
		}
	}
}

// Old TestClaudeWireRequestMarksCacheBreakpoints (code:model#54): every
// request marks the system prompt and its last message, at most four
// breakpoints, and the reply's cache reads and writes count in its input.
func TestClaudeWireRequestMarksCacheBreakpoints(t *testing.T) {
	t.Parallel()
	n := newNative(t, claudeEvents(
		`{"type":"message_start","message":{"id":"msg_test","type":"message","role":"assistant","model":"claude-test",`+
			`"content":[],"stop_reason":null,"usage":{"input_tokens":10,"output_tokens":0,"cache_read_input_tokens":300,`+
			`"cache_creation_input_tokens":40}}}`,
		`{"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}`,
		`{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"ok"}}`,
		`{"type":"content_block_stop","index":0}`,
		`{"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"output_tokens":2}}`,
		`{"type":"message_stop"}`))
	msgs := []*schema.Message{schema.SystemMessage("system prompt"), schema.UserMessage("first"),
		{Role: schema.Assistant, ToolCalls: []schema.ToolCall{{ID: "t1", Function: schema.FunctionCall{Name: "exec_command", Arguments: `{}`}}}},
		{Role: schema.Tool, ToolCallID: "t1", ToolName: "exec_command", Content: "tool output"}}
	reply, err := call(t, n.attempt(domain.FormatAnthropic, claudeCfg("claude-opus-5-5", "", false)), true, msgs)
	if err != nil {
		t.Fatal(err)
	}
	req := n.requests()[0]
	marked := func(b any) bool { return at(b.(map[string]any), "cache_control", "type") == "ephemeral" }
	system, _ := req.Body["system"].([]any)
	if len(system) == 0 || !marked(system[len(system)-1]) {
		t.Fatalf("system prompt not marked: %s", req.Raw)
	}
	sent, _ := req.Body["messages"].([]any)
	last, _ := sent[len(sent)-1].(map[string]any)["content"].([]any)
	if len(last) == 0 || !marked(last[len(last)-1]) {
		t.Fatalf("last message not marked: %s", req.Raw)
	}
	if n := strings.Count(string(req.Raw), `"cache_control"`); n > 4 {
		t.Fatalf("%d cache breakpoints, the API allows 4", n)
	}
	u := reply.ResponseMeta.Usage
	if u.PromptTokenDetails.CachedTokens != 300 || u.PromptTokenDetails.CacheWriteTokens != 40 || u.PromptTokens != 350 {
		t.Fatalf("usage = %+v", u)
	}
}

// The first message's last block is the fourth breakpoint, so the head every
// request of an epoch shares (the context snapshot) stays cached: it is
// marked when the request has more than one message and the block takes a
// breakpoint, which an empty text block does not; image blocks need no
// text. The system prompt and the last client tool keep theirs, and a
// request never marks more than four.
func TestClaudeMarksTheFirstMessage(t *testing.T) {
	t.Parallel()
	png := "aGk="
	image := &schema.Message{Role: schema.User, UserInputMultiContent: []schema.MessageInputPart{
		{Type: schema.ChatMessagePartTypeText, Text: "see"},
		{Type: schema.ChatMessagePartTypeImageURL, Image: &schema.MessageInputImage{
			MessagePartCommon: schema.MessagePartCommon{Base64Data: &png, MIMEType: "image/png"}}},
	}}
	for _, tc := range []struct {
		name        string
		msgs        []*schema.Message
		tools       bool
		firstMarked bool
		breakpoints int
	}{
		{"system, tools and a conversation", []*schema.Message{schema.SystemMessage("prompt"),
			schema.UserMessage("snapshot"), schema.UserMessage("hello")}, true, true, 4},
		{"no system, no tools", []*schema.Message{schema.UserMessage("snapshot"), schema.UserMessage("hello")}, false, true, 2},
		{"tools, no system", []*schema.Message{schema.UserMessage("snapshot"), schema.UserMessage("hello")}, true, true, 3},
		{"one message", []*schema.Message{schema.SystemMessage("prompt"), schema.UserMessage("hello")}, true, false, 3},
		{"empty first text", []*schema.Message{schema.UserMessage(""), schema.UserMessage("hello")}, false, false, 1},
		{"first ends in an image", []*schema.Message{image, schema.UserMessage("hello")}, false, true, 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			n := newNative(t, claudeText("ok"))
			a := n.attempt(domain.FormatAnthropic, claudeCfg("claude-opus-5-5", "", false))
			if tc.tools {
				c, err := a.client.WithTools([]*schema.ToolInfo{weatherTool})
				if err != nil {
					t.Fatal(err)
				}
				a.client = c
			}
			if _, err := call(t, a, false, tc.msgs); err != nil {
				t.Fatal(err)
			}
			req := n.requests()[0]
			sent, _ := req.Body["messages"].([]any)
			first, _ := sent[0].(map[string]any)["content"].([]any)
			marked := at(first[len(first)-1].(map[string]any), "cache_control", "type") == "ephemeral"
			if len(sent) > 1 && marked != tc.firstMarked {
				t.Fatalf("first message marked = %t, want %t: %s", marked, tc.firstMarked, req.Raw)
			}
			if got := strings.Count(string(req.Raw), `"cache_control"`); got != tc.breakpoints {
				t.Fatalf("%d cache breakpoints, want %d: %s", got, tc.breakpoints, req.Raw)
			}
		})
	}
}

// Old TestClaudeShrinksOutputToWindow (code:model#53, commits-2#45): the
// first request asks for the model's output ceiling; the window rejection
// names what fits, which the call's next attempt asks for, at the same
// thinking, on both paths.
func TestClaudeShrinksOutputToWindow(t *testing.T) {
	t.Parallel()
	for _, stream := range []bool{false, true} {
		for _, level := range []kernel.ThinkingLevel{"", kernel.ThinkingOff, kernel.ThinkingHigh} {
			n := newNative(t, claudeLimit(188240), claudeText("ok"))
			cfg := claudeCfg("claude-opus-4-6", level, false)
			_, err := call(t, n.attempt(domain.FormatAnthropic, cfg), stream, hi())
			var fit *app.OutputTooLong
			if !errors.As(err, &fit) || fit.MaxOutput != 200000-188240-1000 {
				t.Fatalf("stream=%t %q: err %v, want OutputTooLong at %d", stream, level, err, 200000-188240-1000)
			}
			cfg.MaxOutput = fit.MaxOutput
			reply, err := call(t, n.attempt(domain.FormatAnthropic, cfg), stream, hi())
			if err != nil || reply.Content != "ok" {
				t.Fatalf("retry: %v %+v", err, reply)
			}
			first, retry := n.requests()[0].Body, n.requests()[1].Body
			if first["max_tokens"] != float64(128_000) || retry["max_tokens"] != float64(10760) {
				t.Fatalf("max_tokens first=%v retry=%v", first["max_tokens"], retry["max_tokens"])
			}
			for _, k := range [][]string{{"thinking"}, {"output_config"}} {
				if fmt.Sprint(at(first, k...)) != fmt.Sprint(at(retry, k...)) {
					t.Fatalf("%v differs: %v vs %v", k, at(first, k...), at(retry, k...))
				}
			}
		}
	}
}

// Old TestClaudeOutputFloorIsOverflow: too little room left is the
// context overflow compaction handles, after one request.
func TestClaudeOutputFloorIsOverflow(t *testing.T) {
	t.Parallel()
	for _, stream := range []bool{false, true} {
		n := newNative(t, claudeLimit(196500))
		a := n.attempt(domain.FormatAnthropic, claudeCfg("claude-opus-4-6", "", false))
		_, err := call(t, a, stream, hi())
		var fit *app.OutputTooLong
		if err == nil || errors.As(err, &fit) {
			t.Fatalf("stream=%t: err %v", stream, err)
		}
		if got := domain.ClassifyHTTP(a.obs.Status, a.obs.RetryAfter, a.obs.ErrBody, !a.obs.Sent); got != domain.FailContextOverflow {
			t.Fatalf("stream=%t: class %s", stream, got)
		}
		if len(n.requests()) != 1 {
			t.Fatalf("stream=%t: %d requests", stream, len(n.requests()))
		}
	}
}

// Old TestClaudeOtherRejectionUnchanged.
func TestClaudeOtherRejectionUnchanged(t *testing.T) {
	t.Parallel()
	n := newNative(t, wireReply{Status: 400, Type: "application/json",
		Body: `{"type":"error","error":{"type":"invalid_request_error","message":"messages: roles must alternate"}}`})
	a := n.attempt(domain.FormatAnthropic, claudeCfg("claude-opus-4-6", "", false))
	_, err := call(t, a, true, hi())
	var fit *app.OutputTooLong
	if err == nil || errors.As(err, &fit) || len(n.requests()) != 1 || n.requests()[0].Body["max_tokens"] != float64(128_000) {
		t.Fatalf("err %v requests %d", err, len(n.requests()))
	}
	if got := domain.ClassifyHTTP(a.obs.Status, a.obs.RetryAfter, a.obs.ErrBody, !a.obs.Sent); got != domain.FailBadRequest {
		t.Fatalf("class %s", got)
	}
}

// memory-1#55: a signature streamed in pieces is stored whole, and the next
// request sends the thinking back with it.
func TestClaudeThinkingSignatureSurvivesHistory(t *testing.T) {
	t.Parallel()
	n := newNative(t, claudeEvents(claudeStart,
		`{"type":"content_block_start","index":0,"content_block":{"type":"thinking","thinking":"","signature":""}}`,
		`{"type":"content_block_delta","index":0,"delta":{"type":"thinking_delta","thinking":"let me think"}}`,
		`{"type":"content_block_delta","index":0,"delta":{"type":"signature_delta","signature":"AAA"}}`,
		`{"type":"content_block_delta","index":0,"delta":{"type":"signature_delta","signature":"BBB"}}`,
		`{"type":"content_block_delta","index":0,"delta":{"type":"signature_delta","signature":"CCC"}}`,
		`{"type":"content_block_stop","index":0}`,
		`{"type":"content_block_start","index":1,"content_block":{"type":"text","text":""}}`,
		`{"type":"content_block_delta","index":1,"delta":{"type":"text_delta","text":"ok"}}`,
		`{"type":"content_block_stop","index":1}`,
		`{"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"output_tokens":1}}`,
		`{"type":"message_stop"}`), claudeText("again"))
	cfg := claudeCfg("claude-opus-5-5", "", false)
	cfg.Origin = "ch-1/claude-opus-5-5"
	reply, err := call(t, n.attempt(domain.FormatAnthropic, cfg), true, hi())
	if err != nil {
		t.Fatal(err)
	}
	r := msgwire.NewRegistry()
	if err := protocol.RegisterExtras(r); err != nil {
		t.Fatal(err)
	}
	stored, err := msg.ToWire(r, msg.Node{ID: "a1", Msg: reply})
	if err != nil {
		t.Fatal(err)
	}
	back, err := msg.FromWire(r, stored)
	if err != nil {
		t.Fatal(err)
	}
	next := append(hi(), back.Msg, schema.UserMessage("more"))
	if _, err := call(t, n.attempt(domain.FormatAnthropic, cfg), true, next); err != nil {
		t.Fatal(err)
	}
	sent, _ := n.requests()[1].Body["messages"].([]any)
	blocks, _ := sent[1].(map[string]any)["content"].([]any)
	if len(blocks) == 0 {
		t.Fatalf("assistant sent without content: %s", n.requests()[1].Raw)
	}
	check(t, blocks[0].(map[string]any), []field{{[]string{"type"}, "thinking"},
		{[]string{"thinking"}, "let me think"}, {[]string{"signature"}, "AAABBBCCC"}})
}

// The key travels in Anthropic's header only; the SDK never sees it.
func TestClaudeKeyInItsHeader(t *testing.T) {
	t.Parallel()
	n := newNative(t, claudeText("ok"))
	a := n.attempt(domain.FormatAnthropic, claudeCfg("claude-opus-5-5", "", false))
	if _, err := call(t, a, true, hi()); err != nil {
		t.Fatal(err)
	}
	h := n.requests()[0].Header
	if h.Get("X-Api-Key") != realKey || h.Get("Authorization") != "" || h.Get("Anthropic-Version") == "" {
		t.Fatalf("headers %v", h)
	}
	if n.requests()[0].Path != "/v1/messages" {
		t.Fatalf("path %s", n.requests()[0].Path)
	}
}

// The anthropic rows of old TestEndpointAddressPerProtocol: base URL plus
// the SDK's path, or the full endpoint as written.
func TestClaudeEndpointAddress(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct{ base, endpoint, want string }{
		{"/claude", "", "/claude/v1/messages"},
		{"/unused", "{srv}/api/claude/messages", "/api/claude/messages"},
	} {
		n := newNative(t, claudeText("ok"))
		cfg := claudeCfg("claude-opus-5-5", "", false)
		cfg.BaseURL = n.srv.URL + tt.base
		cfg.Endpoint = strings.ReplaceAll(tt.endpoint, "{srv}", n.srv.URL)
		if _, err := call(t, n.attempt(domain.FormatAnthropic, cfg), false, hi()); err != nil {
			t.Fatal(err)
		}
		if got := n.requests()[0].Path; got != tt.want {
			t.Fatalf("reached %s, want %s", got, tt.want)
		}
	}
}

// When message_start reports an initial input token estimate and message_delta
// revises the prompt side with the final input and cache split, Generate and
// Stream report the same revised usage rather than taking per-field maxima.
func TestClaudeGenerateUsesFinalPromptUsage(t *testing.T) {
	t.Parallel()
	reply := claudeEvents(
		`{"type":"message_start","message":{"id":"m","type":"message","role":"assistant","model":"claude-test","content":[],"usage":{"input_tokens":7219,"output_tokens":0}}}`,
		`{"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}`,
		`{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"ok"}}`,
		`{"type":"content_block_stop","index":0}`,
		`{"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"input_tokens":33,"cache_read_input_tokens":5178,"output_tokens":64}}`,
		`{"type":"message_stop"}`)
	n := newNative(t, reply, reply)
	cfg := claudeCfg("claude-opus-5-5", "", false)
	gen, err := call(t, n.attempt(domain.FormatAnthropic, cfg), false, hi())
	if err != nil {
		t.Fatal(err)
	}
	streamed, err := call(t, n.attempt(domain.FormatAnthropic, cfg), true, hi())
	if err != nil {
		t.Fatal(err)
	}
	want := schema.TokenUsage{
		PromptTokens:       5211,
		CompletionTokens:   64,
		TotalTokens:        5275,
		PromptTokenDetails: schema.PromptTokenDetails{CachedTokens: 5178},
	}
	if gen.ResponseMeta == nil || gen.ResponseMeta.Usage == nil || *gen.ResponseMeta.Usage != want {
		t.Fatalf("Generate usage = %+v, want %+v", gen.ResponseMeta, want)
	}
	if streamed.ResponseMeta == nil || streamed.ResponseMeta.Usage == nil || *streamed.ResponseMeta.Usage != *gen.ResponseMeta.Usage {
		t.Fatalf("Stream usage = %+v, Generate usage = %+v", streamed.ResponseMeta, gen.ResponseMeta)
	}
}

var claudeUserIDPattern = regexp.MustCompile(`^user_[0-9a-f]{32}_session_[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`)

func TestClaudeMetadataUserID(t *testing.T) {
	t.Parallel()
	n := newNative(t, claudeText("ok"), claudeText("ok"), claudeText("ok"), claudeText("ok"))

	a1 := claudeCfg("claude-sonnet-5-5", "", false)
	a1.UserID = "0123456789abcdef0123456789abcdef"
	if _, err := call(t, n.attempt(domain.FormatAnthropic, a1), true, hi()); err != nil {
		t.Fatal(err)
	}
	if _, err := call(t, n.attempt(domain.FormatAnthropic, a1), true, hi()); err != nil {
		t.Fatal(err)
	}

	b := claudeCfg("claude-sonnet-5-5", "", false)
	b.UserID = "fedcba9876543210fedcba9876543210"
	if _, err := call(t, n.attempt(domain.FormatAnthropic, b), true, hi()); err != nil {
		t.Fatal(err)
	}

	withoutID := claudeCfg("claude-sonnet-5-5", "", false)
	if _, err := call(t, n.attempt(domain.FormatAnthropic, withoutID), true, hi()); err != nil {
		t.Fatal(err)
	}

	reqs := n.requests()
	meta1, _ := reqs[0].Body["metadata"].(map[string]any)
	meta2, _ := reqs[1].Body["metadata"].(map[string]any)
	meta3, _ := reqs[2].Body["metadata"].(map[string]any)
	uid1, _ := meta1["user_id"].(string)
	uid2, _ := meta2["user_id"].(string)
	uid3, _ := meta3["user_id"].(string)
	if !claudeUserIDPattern.MatchString(uid1) || len(uid1) > 256 {
		t.Fatalf("metadata.user_id = %q, want user_<32hex>_session_<uuidv4>", uid1)
	}
	if !strings.HasPrefix(uid1, "user_"+a1.UserID+"_session_") {
		t.Fatalf("metadata.user_id = %q, want prefix for %s", uid1, a1.UserID)
	}
	if uid1 != uid2 {
		t.Fatalf("metadata.user_id not deterministic: %q vs %q", uid1, uid2)
	}
	if uid1 == uid3 {
		t.Fatalf("distinct users collided: %q", uid1)
	}
	if _, ok := reqs[3].Body["metadata"]; ok {
		t.Fatalf("unexpected metadata when UserID is empty: %v", reqs[3].Body["metadata"])
	}
}
