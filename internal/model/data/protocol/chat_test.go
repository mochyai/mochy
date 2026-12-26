package protocol_test

import (
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/cloudwego/eino/components/model"
	"github.com/cloudwego/eino/schema"

	"github.com/mochyai/mochy/internal/model/app"
	"github.com/mochyai/mochy/internal/model/data/protocol"
	"github.com/mochyai/mochy/internal/model/domain"
)

func chatSSE(events ...string) wireReply {
	var b strings.Builder
	for _, e := range events {
		b.WriteString("data: " + e + "\n\n")
	}
	return wireReply{Type: "text/event-stream", Body: b.String()}
}

func chatJSON(body string) wireReply { return wireReply{Type: "application/json", Body: body} }

const chatOK = `{"id":"r1","choices":[{"index":0,"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}],` +
	`"usage":{"prompt_tokens":5,"completion_tokens":2,"total_tokens":7}}`

var chatFormats = []domain.Format{domain.FormatOpenAI, domain.FormatOpenRouter}

// An HTTP failure shows the upstream's message, or its body, on both
// entries of both rows, with no prefix of the client's.
func TestChatHTTPFailureText(t *testing.T) {
	t.Parallel()
	for _, f := range chatFormats {
		for _, stream := range []bool{false, true} {
			up := newNative(t, wireReply{Status: 429, Type: "application/json", Body: `{"error":{"message":"slow down","type":"rate_limit"}}`})
			_, err := call(t, up.attempt(f, app.ModelConfig{Upstream: "m"}), stream, hi())
			if err == nil || err.Error() != "error, status code: 429, status: 429 Too Many Requests, message: slow down" {
				t.Fatalf("%s stream=%v: %v", f, stream, err)
			}
			up = newNative(t, wireReply{Status: 502, Type: "text/plain", Body: "bad gateway"})
			_, err = call(t, up.attempt(f, app.ModelConfig{Upstream: "m"}), stream, hi())
			if err == nil || err.Error() != "error, status code: 502, status: 502 Bad Gateway, body: bad gateway" {
				t.Fatalf("%s stream=%v: %v", f, stream, err)
			}
		}
	}
}

// A non-streamed reply that fails after its usage was read reports the
// usage with the error; a reply without usage still has a usage, of zero.
func TestChatGenerateFailures(t *testing.T) {
	t.Parallel()
	usage := `"usage":{"prompt_tokens":9,"completion_tokens":4,"total_tokens":13}`
	for _, body := range []string{
		`{"error":{"code":"server_error","message":"boom"},` + usage + `}`,
		`{"id":"r","choices":[],` + usage + `}`,
		`{"id":"r","choices":[{"index":1,"message":{"content":"x"}}],` + usage + `}`,
		`{"id":"r","choices":[{"index":0,"message":{"content":"x"},"finish_reason":"error"}],` + usage + `}`,
		`{"id":"r","choices":[{"index":0,"message":{"content":{"a":1}}}],` + usage + `}`,
	} {
		up := newNative(t, chatJSON(body))
		_, err := call(t, up.attempt(domain.FormatOpenAI, app.ModelConfig{Upstream: "m"}), false, hi())
		var billed *app.UsageError
		if !errors.As(err, &billed) || billed.Usage.TotalTokens != 13 {
			t.Fatalf("%s: err %v", body, err)
		}
	}
	up := newNative(t, chatJSON(`{"id":"r","choices":[{"index":0,"message":{"content":"ok"}}]}`))
	out, err := call(t, up.attempt(domain.FormatOpenAI, app.ModelConfig{Upstream: "m"}), false, hi())
	if err != nil || out.Content != "ok" || out.ResponseMeta == nil || out.ResponseMeta.Usage == nil {
		t.Fatalf("no usage: %+v, %v", out, err)
	}
	up = newNative(t, wireReply{Type: "text/plain", Body: chatOK + "\ntrailing"})
	if out, err := call(t, up.attempt(domain.FormatOpenAI, app.ModelConfig{Upstream: "m"}), false, hi()); err != nil || out.Content != "ok" {
		t.Fatalf("JSON under another type: %+v, %v", out, err)
	}
}

// A non-streamed reply's calls keep their order, and the index an
// upstream gave them.
func TestChatGenerateCalls(t *testing.T) {
	t.Parallel()
	up := newNative(t, chatJSON(`{"id":"r","choices":[{"index":0,"message":{"tool_calls":[`+
		`{"id":"b","type":"function","index":7,"function":{"name":"B","arguments":"{}"}},`+
		`{"id":"a","type":"function","function":{"name":"A","arguments":"{}"}}]},"finish_reason":"tool_calls"}]}`))
	out, err := call(t, up.attempt(domain.FormatOpenAI, app.ModelConfig{Upstream: "m"}), false, hi())
	if err != nil || len(out.ToolCalls) != 2 {
		t.Fatalf("%+v, %v", out, err)
	}
	if b, a := out.ToolCalls[0], out.ToolCalls[1]; b.ID != "b" || b.Index == nil || *b.Index != 7 || a.ID != "a" || a.Index != nil {
		t.Fatalf("calls %+v", out.ToolCalls)
	}
}

// A streamed request asks for the stream and its usage, and channel Params
// cannot overwrite protocol-managed fields such as stream, model, messages,
// tools, tool_choice, or stream_options.
func TestChatStreamFlag(t *testing.T) {
	t.Parallel()
	for _, k := range []string{"model", "messages", "tools", "tool_choice", "stream", "stream_options"} {
		if _, err := (protocol.Models{}).New(t.Context(), domain.FormatOpenAI,
			app.ModelConfig{Upstream: "m", Params: domain.DialectParams{k: "x"}}, nil); err == nil {
			t.Fatalf("chat param %q was not refused", k)
		}
	}
	up := newNative(t, chatSSE(`{"id":"r","choices":[{"index":0,"delta":{"content":"ok"},"finish_reason":"stop"}]}`, "[DONE]"))
	cfg := app.ModelConfig{Upstream: "m"}
	if _, err := call(t, up.attempt(domain.FormatOpenAI, cfg), true, hi()); err != nil {
		t.Fatal(err)
	}
	req := up.requests()[0]
	if req.Body["stream"] != true || req.Body["stream_options"].(map[string]any)["include_usage"] != true ||
		req.Header.Get("Accept") != "text/event-stream" {
		t.Fatalf("stream request %s, Accept %q", req.Raw, req.Header.Get("Accept"))
	}
	up = newNative(t, chatJSON(chatOK))
	if _, err := call(t, up.attempt(domain.FormatOpenAI, cfg), false, hi()); err != nil {
		t.Fatal(err)
	}
	if req := up.requests()[0]; req.Body["stream"] != nil || req.Body["stream_options"] != nil {
		t.Fatalf("generate request %s", req.Raw)
	}
}

// The history's calls go without the index the stream gave them and
// without their empty fields; a tool result of text parts is a list.
func TestChatHistoryShapes(t *testing.T) {
	t.Parallel()
	idx := 4
	msgs := []*schema.Message{
		{Role: schema.System},
		{Role: schema.User, Content: "hi"},
		{Role: schema.Assistant, ToolCalls: []schema.ToolCall{{Index: &idx, ID: "c1", Function: schema.FunctionCall{Name: "read"}}}},
		{Role: schema.Tool, ToolCallID: "c1", UserInputMultiContent: []schema.MessageInputPart{{Type: schema.ChatMessagePartTypeText, Text: "could not be loaded"}}},
		{Role: schema.Tool, ToolCallID: "c2"},
	}
	up := newNative(t, chatJSON(chatOK))
	if _, err := call(t, up.attempt(domain.FormatOpenAI, app.ModelConfig{Upstream: "m"}), false, msgs); err != nil {
		t.Fatal(err)
	}
	var body struct {
		Messages []map[string]json.RawMessage `json:"messages"`
	}
	if err := json.Unmarshal(up.requests()[0].Raw, &body); err != nil {
		t.Fatal(err)
	}
	m := body.Messages
	if _, ok := m[0]["content"]; ok {
		t.Fatalf("empty system content sent: %s", m[0]["content"])
	}
	if got := string(m[2]["tool_calls"]); got != `[{"id":"c1","function":{"name":"read"},"type":"function"}]` {
		t.Fatalf("calls %s", got)
	}
	if got := string(m[3]["content"]); got != `[{"text":"could not be loaded","type":"text"}]` {
		t.Fatalf("tool parts %s", got)
	}
	if got := string(m[4]["content"]); got != `""` {
		t.Fatalf("empty tool result %s", got)
	}
}

// On OpenRouter the reasoning object a level asks for wins over a channel
// param of that name, and a search's web plugin over one too; on Chat
// Completions the channel's reasoning_effort wins.
func TestChatParamsPrecedence(t *testing.T) {
	t.Parallel()
	cfg := claudeCfg("anthropic/claude-opus-5-5", "high", false)
	cfg.Params = domain.DialectParams{"reasoning": "P", "plugins": "none"}
	cfg.Search = &app.SearchRequest{}
	up := newNative(t, chatJSON(chatOK))
	if _, err := call(t, up.attempt(domain.FormatOpenRouter, cfg), false, hi()); err != nil {
		t.Fatal(err)
	}
	body := up.requests()[0].Body
	if r, ok := body["reasoning"].(map[string]any); !ok || r["effort"] == nil {
		t.Fatalf("reasoning %v", body["reasoning"])
	}
	if p, ok := body["plugins"].([]any); !ok || len(p) != 1 {
		t.Fatalf("plugins %v", body["plugins"])
	}
	cfg = claudeCfg("gpt-6-luna", "high", false)
	cfg.Params = domain.DialectParams{"reasoning_effort": "low"}
	up = newNative(t, chatJSON(chatOK))
	if _, err := call(t, up.attempt(domain.FormatOpenAI, cfg), false, hi()); err != nil {
		t.Fatal(err)
	}
	if got := up.requests()[0].Body["reasoning_effort"]; got != "low" {
		t.Fatalf("reasoning_effort %v", got)
	}
}

// An OpenRouter reply's reasoning details go back on the next request as
// they were kept, whole.
func TestOpenRouterDetailsReplayed(t *testing.T) {
	t.Parallel()
	details := json.RawMessage(`[{"type":"reasoning.text","text":"t","signature":"s","id":"x","index":0}]`)
	up := newNative(t, chatJSON(chatOK))
	a := up.attempt(domain.FormatOpenRouter, app.ModelConfig{Upstream: "m", Origin: "c/o"})
	reply := &schema.Message{Role: schema.Assistant, Content: "a", Extra: map[string]any{
		"openrouter_reasoning_details": details, "mochy.origin": "c/o"}}
	if _, err := call(t, a, false, []*schema.Message{schema.UserMessage("q"), reply, schema.UserMessage("next")}); err != nil {
		t.Fatal(err)
	}
	var body struct {
		Messages []map[string]json.RawMessage `json:"messages"`
	}
	if err := json.Unmarshal(up.requests()[0].Raw, &body); err != nil {
		t.Fatal(err)
	}
	if got := string(body.Messages[1]["reasoning_details"]); got != string(details) {
		t.Fatalf("details %s", got)
	}
}

// On both entries, a reply whose text holds NUL, which history replaces,
// keeps no reasoning details, as the upstream signed the reply as sent; an
// escaped backslash before u0000 is no NUL.
func TestOpenRouterNULKeepsNoDetails(t *testing.T) {
	t.Parallel()
	details := `"reasoning_details":[{"type":"reasoning.text","text":"t","signature":"s"}]`
	for _, c := range []struct {
		content string
		kept    bool
	}{{`"a\u0000b"`, false}, {`"a\\u0000b"`, true}} {
		for _, stream := range []bool{false, true} {
			reply := chatJSON(`{"id":"r","choices":[{"index":0,"message":{"content":` + c.content + `,` + details + `},"finish_reason":"stop"}]}`)
			if stream {
				reply = chatSSE(`{"id":"r","choices":[{"index":0,"delta":{"content":`+c.content+`,`+details+`},"finish_reason":"stop"}]}`, "[DONE]")
			}
			out, err := call(t, newNative(t, reply).attempt(domain.FormatOpenRouter, app.ModelConfig{Upstream: "m"}), stream, hi())
			if err != nil || (out.Extra["openrouter_reasoning_details"] != nil) != c.kept {
				t.Fatalf("%s stream=%v: extra %v, %v", c.content, stream, out.Extra, err)
			}
		}
	}
}

// A count that cannot be billed fails a non-streamed reply with the
// reply's data.
func TestChatGenerateUsageErrorQuotesReply(t *testing.T) {
	t.Parallel()
	body := `{"id":"r","choices":[{"index":0,"message":{"content":"x"}}],"usage":{"prompt_tokens":1.5}}`
	_, err := call(t, newNative(t, chatJSON(body)).attempt(domain.FormatOpenAI, app.ModelConfig{Upstream: "m"}), false, hi())
	if err == nil || !strings.Contains(err.Error(), `"usage":{"prompt_tokens":1.5}`) {
		t.Fatalf("bad count: %v", err)
	}
}

// Binding a nil tool fails when it is bound.
func TestChatWithNilTool(t *testing.T) {
	t.Parallel()
	up := newNative(t, chatJSON(chatOK))
	if _, err := up.attempt(domain.FormatOpenAI, app.ModelConfig{Upstream: "m"}).client.WithTools([]*schema.ToolInfo{nil}); err == nil {
		t.Fatal("a nil tool was bound")
	}
}

// Output parts go only on an assistant message; a forbidden tool choice
// names no tools to check.
func TestChatRequestRules(t *testing.T) {
	t.Parallel()
	up := newNative(t, chatJSON(chatOK))
	a := up.attempt(domain.FormatOpenAI, app.ModelConfig{Upstream: "m"})
	bad := &schema.Message{Role: schema.User, AssistantGenMultiContent: []schema.MessageOutputPart{{Type: schema.ChatMessagePartTypeText, Text: "x"}}}
	if _, err := call(t, a, false, []*schema.Message{bad}); err == nil {
		t.Fatal("output parts on a user message passed")
	}
	tools := []*schema.ToolInfo{{Name: "read", Desc: "r"}}
	_, err := a.client.Generate(t.Context(), hi(), model.WithTools(tools), model.WithToolChoice(schema.ToolChoiceForbidden, "nope"))
	if err != nil || up.requests()[0].Body["tool_choice"] != "none" {
		t.Fatalf("forbidden: %v, %v", up.requests(), err)
	}
}

// A non-streamed call's null index is no index.
func TestChatGenerateNullCallIndex(t *testing.T) {
	t.Parallel()
	up := newNative(t, chatJSON(`{"id":"r","choices":[{"index":0,"message":{"tool_calls":[`+
		`{"id":"a","type":"function","index":null,"function":{"name":"A","arguments":"{}"}}]},"finish_reason":"tool_calls"}]}`))
	out, err := call(t, up.attempt(domain.FormatOpenAI, app.ModelConfig{Upstream: "m"}), false, hi())
	if err != nil || len(out.ToolCalls) != 1 || out.ToolCalls[0].Index != nil {
		t.Fatalf("%+v, %v", out, err)
	}
}

// A call's tool choice goes on the wire as the API takes it: allowed is
// auto, or the named tools with auto; forced is the tool named, or the only
// one there is, the named tools with required, or required. No choice, or
// no tools, sends none; a name outside the request's tools fails the call.
func TestChatToolChoice(t *testing.T) {
	t.Parallel()
	two := []*schema.ToolInfo{{Name: "read", Desc: "r"}, {Name: "write", Desc: "w"}}
	named := func(n string) string { return `{"type":"function","function":{"name":"` + n + `"}}` }
	listed := func(mode string, names ...string) string {
		tools := make([]string, len(names))
		for i, n := range names {
			tools[i] = named(n)
		}
		return `{"type":"allowed_tools","allowed_tools":{"mode":"` + mode + `","tools":[` + strings.Join(tools, ",") + `]}}`
	}
	allowed, forced := schema.ToolChoiceAllowed, schema.ToolChoiceForced
	for _, c := range []struct {
		name   string
		tools  []*schema.ToolInfo
		choice *schema.ToolChoice
		names  []string
		want   string
		fails  bool
	}{
		{name: "no choice", tools: two},
		{name: "no tools", choice: &forced},
		{name: "allowed", tools: two, choice: &allowed, want: `"auto"`},
		{name: "allowed named", tools: two, choice: &allowed, names: []string{"read"}, want: listed("auto", "read")},
		{name: "forced only tool", tools: two[:1], choice: &forced, want: named("read")},
		{name: "forced named", tools: two, choice: &forced, names: []string{"write"}, want: named("write")},
		{name: "forced two named", tools: two, choice: &forced, names: []string{"read", "write"}, want: listed("required", "read", "write")},
		{name: "forced any", tools: two, choice: &forced, want: `"required"`},
		{name: "allowed unknown", tools: two, choice: &allowed, names: []string{"nope"}, fails: true},
		{name: "forced unknown", tools: two, choice: &forced, names: []string{"nope"}, fails: true},
	} {
		up := newNative(t, chatJSON(chatOK))
		opts := []model.Option{model.WithTools(c.tools)}
		if c.choice != nil {
			opts = append(opts, model.WithToolChoice(*c.choice, c.names...))
		}
		_, err := up.attempt(domain.FormatOpenAI, app.ModelConfig{Upstream: "m"}).client.Generate(t.Context(), hi(), opts...)
		if c.fails {
			if err == nil || len(up.requests()) != 0 {
				t.Errorf("%s: sent, %v", c.name, err)
			}
			continue
		}
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		var body map[string]json.RawMessage
		if err := json.Unmarshal(up.requests()[0].Raw, &body); err != nil {
			t.Fatal(err)
		}
		if !sameJSON(t, body["tool_choice"], c.want) {
			t.Errorf("%s: tool_choice %s, want %s", c.name, body["tool_choice"], c.want)
		}
	}
}

// sameJSON reports got and want as the same JSON value, both absent alike.
func sameJSON(t *testing.T, got json.RawMessage, want string) bool {
	t.Helper()
	if len(got) == 0 || want == "" {
		return len(got) == 0 && want == ""
	}
	var g, w any
	if err := json.Unmarshal(got, &g); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal([]byte(want), &w); err != nil {
		t.Fatal(err)
	}
	return reflect.DeepEqual(g, w)
}

func TestChatPreservesMultiPartReasoning(t *testing.T) {
	t.Parallel()
	multi := &schema.Message{
		Role: schema.Assistant,
		AssistantGenMultiContent: []schema.MessageOutputPart{
			{Type: schema.ChatMessagePartTypeReasoning, Reasoning: &schema.MessageOutputReasoning{Text: "step 1"}},
			{Type: schema.ChatMessagePartTypeReasoning, Reasoning: &schema.MessageOutputReasoning{Text: "step 2"}},
			{Type: schema.ChatMessagePartTypeText, Text: "final text"},
		},
	}
	for _, f := range chatFormats {
		t.Run(string(f), func(t *testing.T) {
			up := newNative(t, chatJSON(chatOK))
			if _, err := call(t, up.attempt(f, app.ModelConfig{Origin: "ch/chat"}), false,
				[]*schema.Message{schema.UserMessage("hi"), multi, schema.UserMessage("more")}); err != nil {
				t.Fatal(err)
			}
			msgs := up.requests()[0].Body["messages"].([]any)
			asst := msgs[1].(map[string]any)
			if asst["reasoning_content"] != "step 1\n\nstep 2" {
				t.Fatalf("reasoning_content = %v, want %q", asst["reasoning_content"], "step 1\n\nstep 2")
			}
		})
	}
}
