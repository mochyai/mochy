package protocol_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"testing"

	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/llm"
	"github.com/mochyai/mochy/internal/model/app"
	"github.com/mochyai/mochy/internal/model/data/protocol"
	"github.com/mochyai/mochy/internal/model/domain"
	"github.com/mochyai/mochy/internal/testkit/fakeoai"
)

// respEvents is a Responses event stream of the given events.
func respEvents(events ...string) wireReply {
	var b strings.Builder
	for _, d := range events {
		typ := d[strings.Index(d, `"type":"`)+8:]
		fmt.Fprintf(&b, "event: %s\ndata: %s\n\n", typ[:strings.Index(typ, `"`)], d)
	}
	return wireReply{Type: "text/event-stream", Body: b.String()}
}

const respUsage = `"usage":{"input_tokens":5,"output_tokens":2,"total_tokens":7}`

func respDone(output string) string {
	return `{"type":"response.completed","response":{"id":"resp_x","status":"completed","output":[` + output + `],` + respUsage + `}}`
}

func respMessage(text string) string {
	return `{"type":"message","id":"msg_x","status":"completed","role":"assistant","content":[{"type":"output_text","text":"` + text + `","annotations":[]}]}`
}

// respReply is a reply of one message, streamed or as one JSON body.
func respReply(stream bool, text string) wireReply {
	if stream {
		return respText(text)
	}
	return wireReply{Type: "application/json", Body: `{"id":"resp_x","status":"completed","output":[` + respMessage(text) + `],` + respUsage + `}`}
}

// respText is a streamed reply of one message.
func respText(text string) wireReply {
	return respEvents(`{"type":"response.output_text.delta","output_index":0,"content_index":0,"delta":"`+text+`"}`,
		respDone(respMessage(text)))
}

func inputOf(t *testing.T, req wireReq) []map[string]any {
	t.Helper()
	raw, _ := req.Body["input"].([]any)
	out := make([]map[string]any, len(raw))
	for i, v := range raw {
		out[i], _ = v.(map[string]any)
	}
	return out
}

// Every request is stateless: nothing stored, nothing chained, the whole
// history sent, with system messages emitted in place as developer messages.
func TestResponsesRequestIsStateless(t *testing.T) {
	t.Parallel()
	up := newNative(t, respText("ok"))
	a := up.attempt(domain.FormatOpenAIResponses, app.ModelConfig{})
	tool := llm.ToolCall{ID: "call_1", Type: "function", Function: llm.FunctionCall{Name: "read", Arguments: `{"p":1}`}}
	history := []*llm.Message{
		llm.SystemMessage("be brief"), llm.SystemMessage("be kind"),
		llm.UserMessage("hi"),
		{Role: llm.Assistant, Content: "let me look", ToolCalls: []llm.ToolCall{tool}},
		llm.ToolMessage("file body", "call_1"),
		llm.SystemMessage("later note"),
		llm.UserMessage("thanks"),
	}
	out, err := call(t, a, true, history)
	if err != nil || out.Content != "ok" {
		t.Fatalf("out %+v err %v", out, err)
	}
	req := up.requests()[0]
	if req.Path != "/responses" || req.Body["store"] != false || req.Body["stream"] != true || req.Body["model"] != "gpt-test" {
		t.Fatalf("request %s %v", req.Path, req.Body)
	}
	for _, k := range []string{"previous_response_id", "conversation", "background", "reasoning", "include", "instructions"} {
		if _, ok := req.Body[k]; ok {
			t.Fatalf("stateless request sent %q", k)
		}
	}
	in := inputOf(t, req)
	want := []string{"developer", "developer", "user", "assistant", "function_call", "function_call_output", "developer", "user"}
	if len(in) != len(want) {
		t.Fatalf("input %v", in)
	}
	for i, w := range want {
		got, _ := in[i]["role"].(string)
		if got == "" {
			got, _ = in[i]["type"].(string)
		}
		if got != w {
			t.Fatalf("input %d is %v, want %s", i, in[i], w)
		}
	}
	if in[0]["content"] != "be brief" || in[1]["content"] != "be kind" {
		t.Fatalf("leading developer prompts %v %v", in[0], in[1])
	}
	if in[3]["id"] != nil || in[3]["status"] != nil || in[3]["content"] != "let me look" {
		t.Fatalf("visible assistant text %v", in[3])
	}
	if in[4]["call_id"] != "call_1" || in[4]["name"] != "read" || in[4]["arguments"] != `{"p":1}` || in[5]["call_id"] != "call_1" || in[5]["output"] != "file body" {
		t.Fatalf("call %v output %v", in[4], in[5])
	}
}

// A reply with several reasoning items, a message and a call goes through
// history and comes back as the same items, in order, with each call
// paired to its result; at another endpoint only what was shown returns.
func TestResponsesReplaysItsItemsThroughHistory(t *testing.T) {
	t.Parallel()
	r1 := `{"type":"reasoning","id":"rs_1","summary":[{"type":"summary_text","text":"first"}],"encrypted_content":"E1"}`
	r2 := `{"type":"reasoning","id":"rs_2","summary":[],"encrypted_content":"E2"}`
	m := `{"type":"message","id":"msg_1","status":"completed","role":"assistant","phase":"commentary","content":[{"type":"output_text","text":"checking","annotations":[]}]}`
	fc := `{"type":"function_call","id":"fc_1","call_id":"call_9","name":"read","arguments":"{}","status":"completed"}`
	for _, stream := range []bool{true, false} {
		reply, second := respEvents(respDone(r1+","+r2+","+m+","+fc)), respText("done")
		if !stream {
			reply = wireReply{Type: "application/json", Body: `{"id":"resp_x","status":"completed","output":[` + r1 + "," + r2 + "," + m + "," + fc + `],` + respUsage + `}`}
			second = wireReply{Type: "application/json", Body: `{"id":"resp_y","status":"completed","output":[` + respMessage("done") + `],` + respUsage + `}`}
		}
		up := newNative(t, reply, second)
		a := up.attempt(domain.FormatOpenAIResponses, app.ModelConfig{Origin: "ch/gpt"})
		first, err := call(t, a, stream, hi())
		if err != nil || first.Content != "checking" || first.ReasoningContent != "first" || len(first.ToolCalls) != 1 {
			t.Fatalf("stream=%v first %+v err %v", stream, first, err)
		}
		stored := storedAgain(t, first)
		next := []*llm.Message{llm.UserMessage("hi"), stored, llm.ToolMessage("{}", "call_9"), llm.UserMessage("go on")}
		again := up.attempt(domain.FormatOpenAIResponses, app.ModelConfig{Origin: "ch/gpt"})
		if _, err := call(t, again, stream, next); err != nil {
			t.Fatal(err)
		}
		in := inputOf(t, up.requests()[1])
		types := []string{}
		for _, it := range in {
			s, _ := it["type"].(string)
			if s == "" {
				s, _ = it["role"].(string)
			}
			types = append(types, s)
		}
		if got := strings.Join(types, ","); got != "user,reasoning,reasoning,message,function_call,function_call_output,user" {
			t.Fatalf("stream=%v replay %s", stream, got)
		}
		if in[1]["id"] != "rs_1" || in[1]["encrypted_content"] != "E1" || in[2]["encrypted_content"] != "E2" {
			t.Fatalf("reasoning replay %v %v", in[1], in[2])
		}
		if s, ok := in[2]["summary"].([]any); !ok || len(s) != 0 {
			t.Fatalf("empty summary not sent as a list: %v", in[2])
		}
		if in[3]["id"] != "msg_1" || in[3]["phase"] != "commentary" || in[3]["status"] != "completed" {
			t.Fatalf("message replay %v", in[3])
		}
		if c := in[3]["content"].([]any)[0].(map[string]any); c["text"] != "checking" || c["annotations"] == nil {
			t.Fatalf("message content %v", c)
		}
		if in[4]["call_id"] != "call_9" || in[5]["call_id"] != "call_9" {
			t.Fatalf("call and result not paired: %v %v", in[4], in[5])
		}

		moved := up.attempt(domain.FormatOpenAIResponses, app.ModelConfig{Origin: "ch/gpt", BaseURL: up.srv.URL + "/v2"})
		if _, err := call(t, moved, stream, next); err != nil {
			t.Fatal(err)
		}
		in = inputOf(t, up.requests()[2])
		if len(in) != 5 || in[1]["role"] != "assistant" || in[1]["content"] != "checking" || in[1]["phase"] != "commentary" || in[1]["id"] != nil || in[1]["status"] != nil || in[2]["type"] != "function_call" || in[2]["id"] != nil {
			t.Fatalf("stream=%v another endpoint replay = %v", stream, in)
		}
	}
}

// Reasoning fields follow the resolved level: none is sent as such, auto
// and unset leave the effort to the upstream, and summaries and the
// encrypted state are asked for whenever the model reasons.
func TestResponsesReasoningFields(t *testing.T) {
	t.Parallel()
	luna, _ := domain.EmbeddedModelBundle().FamilyOf("gpt-6-luna")
	astra, _ := domain.EmbeddedModelBundle().FamilyOf("gpt-6-astra")
	cases := []struct {
		name    string
		cfg     app.ModelConfig
		effort  any
		reasons bool
	}{
		{"model of no family", app.ModelConfig{Thinking: kernel.ThinkingHigh}, nil, false},
		{"off where the ladder has off", app.ModelConfig{Family: luna, Thinking: kernel.ThinkingOff}, "none", false},
		{"off where it does not lands on low", app.ModelConfig{Family: astra, Thinking: kernel.ThinkingOff}, "low", true},
		{"unset", app.ModelConfig{Family: luna}, nil, true},
		{"auto", app.ModelConfig{Family: luna, Thinking: kernel.ThinkingAuto}, nil, true},
		{"high", app.ModelConfig{Family: luna, Thinking: kernel.ThinkingHigh}, "high", true},
		{"max", app.ModelConfig{Family: astra, Thinking: kernel.ThinkingMax}, "max", true},
		{"the user's ladder", app.ModelConfig{CustomThinking: true, Thinking: kernel.ThinkingXhigh}, "xhigh", true},
		{"explicit effort", app.ModelConfig{Effort: "medium"}, "medium", true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			up := newNative(t, respText("ok"))
			if _, err := call(t, up.attempt(domain.FormatOpenAIResponses, c.cfg), true, hi()); err != nil {
				t.Fatal(err)
			}
			body := up.requests()[0].Body
			r, _ := body["reasoning"].(map[string]any)
			if r["effort"] != c.effort {
				t.Fatalf("effort %v, want %v", r["effort"], c.effort)
			}
			_, include := body["include"]
			if (r["summary"] == "auto") != c.reasons || include != c.reasons {
				t.Fatalf("summary %v include %v, want both %v", r["summary"], body["include"], c.reasons)
			}
		})
	}
}

// A channel param that sets a field the row manages fails the client, so
// the attempt moves on; any other param reaches the request.
func TestResponsesChannelParams(t *testing.T) {
	t.Parallel()
	for _, k := range []string{"store", "previous_response_id", "background", "tools.0.name", "include", "instructions"} {
		_, err := protocol.Models{}.New(context.Background(), domain.FormatOpenAIResponses,
			app.ModelConfig{Upstream: "m", Params: domain.DialectParams{k: "x"}}, nil)
		if err == nil || !strings.Contains(err.Error(), k) {
			t.Errorf("param %q: err = %v", k, err)
		}
	}
	up := newNative(t, respText("ok"))
	a := up.attempt(domain.FormatOpenAIResponses, app.ModelConfig{Params: domain.DialectParams{"service_tier": "flex"}})
	if _, err := call(t, a, true, hi()); err != nil || up.requests()[0].Body["service_tier"] != "flex" {
		t.Fatalf("param not sent: %v %v", up.requests()[0].Body, err)
	}
}

func TestResponsesToolsAndOptions(t *testing.T) {
	t.Parallel()
	up := newNative(t, respText("ok"))
	a := up.attempt(domain.FormatOpenAIResponses, app.ModelConfig{MaxOutput: 900,
		Output: &app.OutputSchema{Name: "reply", Schema: json.RawMessage(`{"type":"object"}`)}})
	tools := []*llm.ToolInfo{{Name: "read", Desc: "Read a file", ParamsOneOf: llm.NewParamsOneOfByParams(map[string]*llm.ParameterInfo{
		"path": {Type: llm.String, Required: true}, "limit": {Type: llm.Integer}})}, {Name: "ping"}}
	forced := llm.ToolChoiceForced
	client, err := a.client.WithTools(tools)
	if err != nil {
		t.Fatal(err)
	}
	sr, err := client.Stream(context.Background(), hi(), withToolChoice(forced, "read"), withTemperature(0.5))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := concat(sr); err != nil {
		t.Fatal(err)
	}
	body := up.requests()[0].Body
	got := body["tools"].([]any)
	read, ping := got[0].(map[string]any), got[1].(map[string]any)
	if read["type"] != "function" || read["strict"] != false || read["name"] != "read" || read["description"] != "Read a file" {
		t.Fatalf("tool %v", read)
	}
	if p := ping["parameters"].(map[string]any); p["type"] != "object" || ping["strict"] != false {
		t.Fatalf("parameterless tool %v", ping)
	}
	if c := body["tool_choice"].(map[string]any); c["type"] != "function" || c["name"] != "read" {
		t.Fatalf("tool choice %v", body["tool_choice"])
	}
	if body["max_output_tokens"] != float64(900) || body["temperature"] != 0.5 {
		t.Fatalf("options %v %v", body["max_output_tokens"], body["temperature"])
	}
	if f := body["text"].(map[string]any)["format"].(map[string]any); f["type"] != "json_schema" || f["name"] != "reply" || f["strict"] != true {
		t.Fatalf("output format %v", f)
	}
	if _, err := a.client.Generate(context.Background(), hi(), withStop([]string{"x"})); err == nil {
		t.Fatal("stop sequences were accepted")
	}
}

// A non-streamed Responses reply with zero input tokens and reasoning beside
// output preserves the reported total_tokens so billing counts reasoning.
func TestResponsesNonStreamingZeroPromptReasoningTotal(t *testing.T) {
	t.Parallel()
	reply := wireReply{
		Type: "application/json",
		Body: `{"id":"resp_z","status":"completed","output":[` + respMessage("ok") + `],"usage":{"input_tokens":0,"output_tokens":10,"output_tokens_details":{"reasoning_tokens":4},"total_tokens":14}}`,
	}
	up := newNative(t, reply)
	out, err := call(t, up.attempt(domain.FormatOpenAIResponses, app.ModelConfig{}), false, hi())
	if err != nil {
		t.Fatal(err)
	}
	if out.ResponseMeta == nil || out.ResponseMeta.Usage == nil {
		t.Fatalf("missing usage on reply: %+v", out)
	}
	want := llm.TokenUsage{
		PromptTokens:            0,
		CompletionTokens:        10,
		TotalTokens:             14,
		CompletionTokensDetails: llm.CompletionTokensDetails{ReasoningTokens: 4},
	}
	if *out.ResponseMeta.Usage != want {
		t.Fatalf("usage = %+v, want %+v", *out.ResponseMeta.Usage, want)
	}
}

// A non-streamed reply that failed after billing fails with its usage, for
// the attempt to settle; a failure without a 2xx and a body that is not a
// stream fail with the upstream's text.
func TestResponsesFailures(t *testing.T) {
	t.Parallel()
	failed := `{"id":"r","status":"failed","error":{"code":"server_error","message":"boom"},"output":[],` + respUsage + `}`
	up := newNative(t, wireReply{Type: "application/json", Body: failed})
	_, err := call(t, up.attempt(domain.FormatOpenAIResponses, app.ModelConfig{}), false, hi())
	var billed *app.UsageError
	if !errors.As(err, &billed) || billed.Usage.TotalTokens != 7 || !strings.Contains(err.Error(), "server_error") {
		t.Fatalf("err = %v", err)
	}
	up = newNative(t, wireReply{Type: "text/html", Body: "<html>maintenance</html>"})
	if _, err := call(t, up.attempt(domain.FormatOpenAIResponses, app.ModelConfig{}), true, hi()); err == nil || !strings.Contains(err.Error(), "maintenance") {
		t.Fatalf("non-stream body: err = %v", err)
	}
	up = newNative(t, respEvents(`{"type":"response.output_text.delta","output_index":0,"content_index":0,"delta":"half"}`))
	if _, err := call(t, up.attempt(domain.FormatOpenAIResponses, app.ModelConfig{}), true, hi()); err == nil {
		t.Fatal("a stream cut off before its end passed")
	}
	up = newNative(t, wireReply{Status: 400, Type: "application/json", Body: `{"error":{"code":"context_length_exceeded","message":"long"}}`})
	a := up.attempt(domain.FormatOpenAIResponses, app.ModelConfig{})
	if _, err := call(t, a, true, hi()); err == nil || !strings.Contains(string(a.obs.ErrBody), "context_length_exceeded") {
		t.Fatalf("400: err = %v, body %q", err, a.obs.ErrBody)
	}
	if n := len(up.requests()); n != 1 {
		t.Fatalf("%d requests, want 1 (no retry)", n)
	}
}

// An empty base URL sends to the official API.
func TestResponsesEmptyBaseUsesOfficialAPI(t *testing.T) {
	t.Parallel()
	rt := &urlSeen{}
	c, err := protocol.Models{}.New(context.Background(), domain.FormatOpenAIResponses, app.ModelConfig{Upstream: "gpt-test"}, rt)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.Generate(context.Background(), hi()); !errors.Is(err, errStop) {
		t.Fatalf("Generate err = %v, want the transport's error", err)
	}
	if want := "https://api.openai.com/v1/responses"; rt.url != want {
		t.Fatalf("request URL = %q, want %q", rt.url, want)
	}
}

// A Responses search attaches the web_search tool with the allowed domains,
// one search at most and its sources; what it found is the cited pages,
// then the other sources, once each.
func TestResponsesSearch(t *testing.T) {
	t.Parallel()
	luna, _ := domain.EmbeddedModelBundle().FamilyOf("gpt-6-luna")
	cfg := app.ModelConfig{Upstream: "gpt-6-luna", Family: luna, Thinking: kernel.ThinkingOff,
		Search: &app.SearchRequest{AllowedDomains: []string{"cloudwego.io"}, BlockedDomains: []string{"spam.example"}}}
	ws := func(status, sources string) string {
		return `{"type":"web_search_call","id":"ws_1","status":"` + status + `","action":{"type":"search","query":"eino","sources":[` + sources + `]}}`
	}
	cited := `{"type":"message","id":"m","status":"completed","role":"assistant","content":[{"type":"output_text","text":"see","annotations":[` +
		`{"type":"url_citation","url":"https://cloudwego.io/a","title":"A","start_index":0,"end_index":3}]}]}`
	reply := func(output string) wireReply {
		return wireReply{Type: "application/json", Body: `{"id":"r","status":"completed","output":[` + output + `],` + respUsage + `}`}
	}
	cases := []struct {
		name    string
		reply   wireReply
		hits    []string
		queries int
		failure string
	}{
		{"cited then sources", reply(ws("completed", `{"type":"url","url":"https://cloudwego.io/b"},{"type":"url","url":"https://cloudwego.io/a"}`) + "," + cited),
			[]string{"A https://cloudwego.io/a", " https://cloudwego.io/b"}, 1, ""},
		{"searched and found nothing", reply(ws("completed", "") + "," + respMessage("none")), nil, 1, ""},
		{"search failed", reply(ws("failed", "") + "," + respMessage("sorry")), nil, 0, "web search did not complete"},
		{"no search ran", reply(respMessage("from memory")), nil, 0, "model did not run web search"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			up := newNative(t, c.reply)
			out, err := call(t, up.attempt(domain.FormatOpenAIResponses, cfg), false, hi())
			if err != nil {
				t.Fatal(err)
			}
			found, _ := out.Extra[app.SearchFoundExtra].(app.SearchFound)
			var hits []string
			for _, h := range found.Hits {
				hits = append(hits, h.Title+" "+h.URL)
			}
			if strings.Join(hits, "|") != strings.Join(c.hits, "|") || found.Queries != c.queries || found.Failure != c.failure {
				t.Fatalf("found %+v, want hits %v queries %d failure %q", found, c.hits, c.queries, c.failure)
			}
			body := up.requests()[0].Body
			tool := body["tools"].([]any)[0].(map[string]any)
			allowed := tool["filters"].(map[string]any)["allowed_domains"].([]any)
			if tool["type"] != "web_search" || len(allowed) != 1 || allowed[0] != "cloudwego.io" || body["max_tool_calls"] != float64(1) {
				t.Fatalf("search tool %v max %v", tool, body["max_tool_calls"])
			}
			if inc := fmt.Sprint(body["include"]); !strings.Contains(inc, "web_search_call.action.sources") || strings.Contains(inc, "encrypted") {
				t.Fatalf("include %v", body["include"])
			}
		})
	}
	budget := app.ModelConfig{Upstream: "m", Params: domain.DialectParams{"max_tool_calls": "5"}}
	if _, err := (protocol.Models{}).New(context.Background(), domain.FormatOpenAIResponses, budget, nil); err == nil {
		t.Fatal("a channel param overrode the search budget")
	}
}

// A Responses reply in history goes to another format as what was shown:
// its replay state and endpoint print stay behind, and the request is a
// valid one of that format.
func TestResponsesReplyReplaysOnOtherFormats(t *testing.T) {
	t.Parallel()
	r := `{"type":"reasoning","id":"rs_1","summary":[{"type":"summary_text","text":"think"}],"encrypted_content":"ENC-SECRET"}`
	m := `{"type":"message","id":"msg_1","status":"completed","role":"assistant","content":[{"type":"output_text","text":"checking","annotations":[]}]}`
	fc := `{"type":"function_call","id":"fc_1","call_id":"call_9","name":"read","arguments":"{}","status":"completed"}`
	up := newNative(t, respEvents(respDone(r+","+m+","+fc)))
	first, err := call(t, up.attempt(domain.FormatOpenAIResponses, app.ModelConfig{Origin: "ch-x/gpt"}), true, hi())
	if err != nil {
		t.Fatal(err)
	}
	history := []*llm.Message{llm.UserMessage("hi"), storedAgain(t, first), llm.ToolMessage("{}", "call_9"), llm.UserMessage("go on")}
	check := func(t *testing.T, raw []byte) {
		t.Helper()
		for _, leak := range []string{"ENC-SECRET", "openai_responses_items", "protocol_endpoint", "rs_1"} {
			if strings.Contains(string(raw), leak) {
				t.Fatalf("request carries %q: %s", leak, raw)
			}
		}
		if !strings.Contains(string(raw), "checking") || !strings.Contains(string(raw), "call_9") {
			t.Fatalf("request lost what was shown: %s", raw)
		}
	}
	t.Run("openai", func(t *testing.T) {
		srv := fakeoai.New(t, fakeoai.Text("ok"))
		a := newAttempt(t, srv, newUpstream(srv), app.ModelConfig{Origin: "ch-o/gpt"})
		if _, err := call(t, a, true, history); err != nil {
			t.Fatal(err)
		}
		check(t, srv.Requests()[0].Body)
	})
	for _, f := range []domain.Format{domain.FormatAnthropic, domain.FormatGoogle} {
		t.Run(string(f), func(t *testing.T) {
			reply := claudeText("ok")
			if f == domain.FormatGoogle {
				reply = geminiJSON(geminiOK)
			}
			n := newNative(t, reply)
			if _, err := call(t, n.attempt(f, nativeCfg(f)), false, history); err != nil {
				t.Fatal(err)
			}
			check(t, n.requests()[0].Raw)
		})
	}
}

// An assistant message read back as parts (several texts, an unsigned
// reasoning part) with no skeleton goes back as one assistant message with
// its texts, and no reasoning item.
func TestResponsesReplaysPartsWithoutSkeleton(t *testing.T) {
	t.Parallel()
	up := newNative(t, respText("ok"))
	parts := &llm.Message{Role: llm.Assistant, AssistantGenMultiContent: []llm.MessageOutputPart{
		{Type: llm.ChatMessagePartTypeText, Text: "a"},
		{Type: llm.ChatMessagePartTypeReasoning, Reasoning: &llm.MessageOutputReasoning{Text: "why"}},
		{Type: llm.ChatMessagePartTypeText, Text: "b"}}}
	if _, err := call(t, up.attempt(domain.FormatOpenAIResponses, app.ModelConfig{}), true,
		[]*llm.Message{llm.UserMessage("hi"), parts, llm.UserMessage("more")}); err != nil {
		t.Fatal(err)
	}
	in := inputOf(t, up.requests()[0])
	if len(in) != 3 || in[1]["role"] != "assistant" || in[1]["content"] != "a\n\nb" || in[1]["id"] != nil {
		t.Fatalf("input %v", in)
	}
	for _, it := range in {
		if it["type"] == "reasoning" {
			t.Fatalf("a reasoning item without its state was built: %v", in)
		}
	}
}

// An upstream is not trusted to keep to the protocol: a huge event, a count
// beyond the integer range, a repeated call id or a sparse output index
// still end in a message or a classified failure, never a panic.
func TestResponsesHostileStreams(t *testing.T) {
	t.Parallel()
	big := strings.Repeat("a", 20<<20)
	t.Run("20 MiB event", func(t *testing.T) {
		up := newNative(t, respEvents(`{"type":"response.output_text.delta","output_index":0,"content_index":0,"delta":"`+big+`"}`,
			respDone(respMessage(big))))
		out, err := call(t, up.attempt(domain.FormatOpenAIResponses, app.ModelConfig{}), true, hi())
		if err != nil || len(out.Content) != len(big) {
			t.Fatalf("content %d bytes, err %v", len(out.Content), err)
		}
	})
	t.Run("usage beyond the integer range", func(t *testing.T) {
		up := newNative(t, respEvents(`{"type":"response.completed","response":{"status":"completed","output":[],"usage":{"input_tokens":99999999999999999999999,"output_tokens":1,"total_tokens":1}}}`))
		a := up.attempt(domain.FormatOpenAIResponses, app.ModelConfig{})
		_, err := call(t, a, true, hi())
		if err == nil {
			t.Fatal("an out-of-range count passed")
		}
		if got := domain.ClassifyHTTP(200, "", []byte(err.Error()), false); got != domain.FailInterrupted {
			t.Fatalf("class %s for %v", got, err)
		}
	})
	t.Run("repeated call id and sparse indexes", func(t *testing.T) {
		c := func(i, id string) string {
			return `{"type":"function_call","id":"fc_` + i + `","call_id":"` + id + `","name":"read","arguments":"{}","status":"completed"}`
		}
		up := newNative(t, respEvents(
			`{"type":"response.output_item.done","output_index":7,"item":`+c("7", "dup")+`}`,
			`{"type":"response.output_item.done","output_index":3,"item":`+c("3", "dup")+`}`,
			respDone("")))
		out, err := call(t, up.attempt(domain.FormatOpenAIResponses, app.ModelConfig{}), true, hi())
		if err != nil || len(out.ToolCalls) != 2 || *out.ToolCalls[0].Index == *out.ToolCalls[1].Index {
			t.Fatalf("calls %+v err %v", out.ToolCalls, err)
		}
	})
}

// User images and files go as parts of one message; a tool result with an
// image goes as a list in its function output, not hoisted.
func TestResponsesMediaOnTheWire(t *testing.T) {
	t.Parallel()
	up := newNative(t, respText("ok"))
	png, pdf := "aW1n", "cGRm"
	url := "https://img.example/a.png"
	user := &llm.Message{Role: llm.User, UserInputMultiContent: []llm.MessageInputPart{
		{Type: llm.ChatMessagePartTypeText, Text: "look"},
		{Type: llm.ChatMessagePartTypeImageURL, Image: &llm.MessageInputImage{MessagePartCommon: llm.MessagePartCommon{Base64Data: &png, MIMEType: "image/png"}}},
		{Type: llm.ChatMessagePartTypeImageURL, Image: &llm.MessageInputImage{MessagePartCommon: llm.MessagePartCommon{URL: &url}}},
		{Type: llm.ChatMessagePartTypeFileURL, File: &llm.MessageInputFile{MessagePartCommon: llm.MessagePartCommon{Base64Data: &pdf, MIMEType: "application/pdf"}, Name: "a.pdf"}}}}
	asked := &llm.Message{Role: llm.Assistant, ToolCalls: []llm.ToolCall{{ID: "c1", Type: "function", Function: llm.FunctionCall{Name: "Read", Arguments: "{}"}}}}
	tool := &llm.Message{Role: llm.Tool, ToolCallID: "c1", Content: "image read", UserInputMultiContent: []llm.MessageInputPart{
		{Type: llm.ChatMessagePartTypeImageURL, Image: &llm.MessageInputImage{MessagePartCommon: llm.MessagePartCommon{Base64Data: &png, MIMEType: "image/png"}}}}}
	if _, err := call(t, up.attempt(domain.FormatOpenAIResponses, app.ModelConfig{}), true, []*llm.Message{user, asked, tool}); err != nil {
		t.Fatal(err)
	}
	in := inputOf(t, up.requests()[0])
	parts := in[0]["content"].([]any)
	got := []string{}
	for _, p := range parts {
		m := p.(map[string]any)
		got = append(got, fmt.Sprintf("%v %v %v %v %v", m["type"], m["text"], m["image_url"], m["file_data"], m["filename"]))
	}
	want := []string{"input_text look <nil> <nil> <nil>", "input_image <nil> data:image/png;base64,aW1n <nil> <nil>",
		"input_image <nil> https://img.example/a.png <nil> <nil>", "input_file <nil> <nil> data:application/pdf;base64,cGRm a.pdf"}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatalf("user parts\n%v\nwant\n%v", got, want)
	}
	out := in[2]["output"].([]any)
	if len(out) != 2 || out[0].(map[string]any)["type"] != "input_text" || out[1].(map[string]any)["image_url"] != "data:image/png;base64,aW1n" {
		t.Fatalf("tool output %v", out)
	}
	if len(in) != 3 {
		t.Fatalf("a tool image was hoisted into another message: %v", in)
	}
}

func TestResponsesAllowedToolsAndKeys(t *testing.T) {
	t.Parallel()
	tools := []*llm.ToolInfo{{Name: "read"}, {Name: "write"}, {Name: "grep"}}
	cases := []struct {
		name   string
		choice llm.ToolChoice
		names  []string
		want   string
	}{
		{"allowed among some", llm.ToolChoiceAllowed, []string{"read", "grep"}, `{"mode":"auto","tools":[{"name":"read","type":"function"},{"name":"grep","type":"function"}],"type":"allowed_tools"}`},
		{"forced among some", llm.ToolChoiceForced, []string{"read", "grep"}, `{"mode":"required","tools":[{"name":"read","type":"function"},{"name":"grep","type":"function"}],"type":"allowed_tools"}`},
		{"forced one", llm.ToolChoiceForced, []string{"write"}, `{"name":"write","type":"function"}`},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			up := newNative(t, respText("ok"))
			bound, _ := up.attempt(domain.FormatOpenAIResponses, app.ModelConfig{}).client.WithTools(tools)
			sr, err := bound.Stream(context.Background(), hi(), withToolChoice(c.choice, c.names...))
			if err != nil {
				t.Fatal(err)
			}
			if _, err := concat(sr); err != nil {
				t.Fatal(err)
			}
			if got, _ := json.Marshal(up.requests()[0].Body["tool_choice"]); string(got) != c.want {
				t.Fatalf("tool_choice %s, want %s", got, c.want)
			}
		})
	}
	up := newNative(t, respText("ok"))
	bound, _ := up.attempt(domain.FormatOpenAIResponses, app.ModelConfig{}).client.WithTools(tools)
	if _, err := bound.Generate(context.Background(), hi(), withToolChoice(llm.ToolChoiceForced, "nope")); err == nil {
		t.Fatal("an allowed tool the request does not declare passed")
	}
	for _, k := range []string{`s\tore`, "tools*", "a..b", ".x", "x|y"} {
		if _, err := (protocol.Models{}).New(context.Background(), domain.FormatOpenAIResponses,
			app.ModelConfig{Upstream: "m", Params: domain.DialectParams{k: "x"}}, nil); err == nil {
			t.Errorf("param key %q passed", k)
		}
	}
}

// A system message with an image stays in place as a developer message
// with its parts; a tool result of text parts only goes as one string.
func TestResponsesSystemAndToolContentShapes(t *testing.T) {
	t.Parallel()
	up := newNative(t, respText("ok"))
	png := "aW1n"
	diagram := &llm.Message{Role: llm.System, UserInputMultiContent: []llm.MessageInputPart{
		{Type: llm.ChatMessagePartTypeText, Text: "diagram"},
		{Type: llm.ChatMessagePartTypeImageURL, Image: &llm.MessageInputImage{MessagePartCommon: llm.MessagePartCommon{Base64Data: &png, MIMEType: "image/png"}}}}}
	asked := &llm.Message{Role: llm.Assistant, ToolCalls: []llm.ToolCall{{ID: "c1", Type: "function", Function: llm.FunctionCall{Name: "Read", Arguments: "{}"}}}}
	texts := &llm.Message{Role: llm.Tool, ToolCallID: "c1", UserInputMultiContent: []llm.MessageInputPart{
		{Type: llm.ChatMessagePartTypeText, Text: "one"}, {Type: llm.ChatMessagePartTypeText, Text: "two"}}}
	msgs := []*llm.Message{llm.SystemMessage("A"), diagram, llm.SystemMessage("B"), llm.UserMessage("hi"), asked, texts}
	if _, err := call(t, up.attempt(domain.FormatOpenAIResponses, app.ModelConfig{}), true, msgs); err != nil {
		t.Fatal(err)
	}
	body := up.requests()[0].Body
	in := inputOf(t, up.requests()[0])
	if _, hasInstr := body["instructions"]; hasInstr || in[0]["role"] != "developer" || in[0]["content"] != "A" || in[1]["role"] != "developer" || in[2]["role"] != "developer" || in[2]["content"] != "B" {
		t.Fatalf("instructions %v input %v", body["instructions"], in)
	}
	if parts, _ := in[1]["content"].([]any); len(parts) != 2 {
		t.Fatalf("the system image was dropped: %v", in[1])
	}
	if out := in[5]["output"]; out != "one\n\ntwo" {
		t.Fatalf("text-only tool output %v", out)
	}
}

// A build failure rejects both entries before issuing any upstream request.
func TestResponsesBuildFailure(t *testing.T) {
	t.Parallel()
	for _, stream := range []bool{false, true} {
		up := newNative(t, respText("ok"))
		a := up.attempt(domain.FormatOpenAIResponses, app.ModelConfig{})
		var err error
		if stream {
			_, err = a.client.Stream(t.Context(), hi(), withStop([]string{"x"}))
		} else {
			_, err = a.client.Generate(t.Context(), hi(), withStop([]string{"x"}))
		}
		if err == nil {
			t.Fatalf("stream=%v: expected build error", stream)
		}
		if got := len(up.requests()); got != 0 {
			t.Fatalf("stream=%v: sent %d upstream requests, want 0", stream, got)
		}
	}
}

// An HTTP failure shows the upstream's own message on both entries, as
// the failure the user sees; the SDK's text names only the status.
func TestResponsesHTTPFailureShowsUpstreamMessage(t *testing.T) {
	t.Parallel()
	for _, stream := range []bool{false, true} {
		up := newNative(t, wireReply{Status: 400, Type: "application/json",
			Body: `{"error":{"code":"context_length_exceeded","message":"prompt too long"}}`})
		_, err := call(t, up.attempt(domain.FormatOpenAIResponses, app.ModelConfig{}), stream, hi())
		want := "error, status code: 400, status: 400 Bad Request, message: prompt too long"
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Fatalf("stream=%v: err = %v, want %q", stream, err, want)
		}
		up = newNative(t, wireReply{Status: 502, Type: "text/html", Body: "<html>bad gateway</html>"})
		_, err = call(t, up.attempt(domain.FormatOpenAIResponses, app.ModelConfig{}), stream, hi())
		want = "error, status code: 502, status: 502 Bad Gateway, body: <html>bad gateway</html>"
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Fatalf("stream=%v: err = %v, want %q", stream, err, want)
		}
	}
}

// A non-streamed reply is read by its content: a JSON reply under another
// content type, or with bytes after it, is the reply.
func TestResponsesGenerateReadsJSONByContent(t *testing.T) {
	t.Parallel()
	body := respReply(false, "ok").Body
	for _, rep := range []wireReply{{Type: "text/plain", Body: body}, {Type: "application/json", Body: body + "\n<eof>"}} {
		up := newNative(t, rep)
		out, err := call(t, up.attempt(domain.FormatOpenAIResponses, app.ModelConfig{}), false, hi())
		if err != nil || out.Content != "ok" {
			t.Fatalf("%q: out %v, err %v", rep.Type, out, err)
		}
	}
}

// A streamed call asks for an event stream, and white space a relay sends
// between events is no event.
func TestResponsesStreamAcceptAndHeartbeat(t *testing.T) {
	t.Parallel()
	reply := respText("ok")
	reply.Body = "data:   \n\n" + reply.Body
	up := newNative(t, reply)
	out, err := call(t, up.attempt(domain.FormatOpenAIResponses, app.ModelConfig{}), true, hi())
	if err != nil || out.Content != "ok" {
		t.Fatalf("out %v, err %v", out, err)
	}
	if got := up.requests()[0].Header.Get("Accept"); got != "text/event-stream" {
		t.Fatalf("Accept = %q", got)
	}
}

var responsesCacheKeyPattern = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`)

func TestResponsesPromptCacheKey(t *testing.T) {
	t.Parallel()
	n := newNative(t, respText("ok"), respText("ok"), respText("ok"), respText("ok"), respText("ok"))

	a := app.ModelConfig{UserID: "0123456789abcdef0123456789abcdef"}
	if _, err := call(t, n.attempt(domain.FormatOpenAIResponses, a), true, hi()); err != nil {
		t.Fatal(err)
	}
	if _, err := call(t, n.attempt(domain.FormatOpenAIResponses, a), true, hi()); err != nil {
		t.Fatal(err)
	}

	b := app.ModelConfig{UserID: "fedcba9876543210fedcba9876543210"}
	if _, err := call(t, n.attempt(domain.FormatOpenAIResponses, b), true, hi()); err != nil {
		t.Fatal(err)
	}

	withoutID := app.ModelConfig{}
	if _, err := call(t, n.attempt(domain.FormatOpenAIResponses, withoutID), true, hi()); err != nil {
		t.Fatal(err)
	}

	override := app.ModelConfig{
		UserID: a.UserID,
		Params: domain.DialectParams{"prompt_cache_key": "custom-key"},
	}
	if _, err := call(t, n.attempt(domain.FormatOpenAIResponses, override), true, hi()); err != nil {
		t.Fatal(err)
	}

	reqs := n.requests()
	k1, _ := reqs[0].Body["prompt_cache_key"].(string)
	k2, _ := reqs[1].Body["prompt_cache_key"].(string)
	k3, _ := reqs[2].Body["prompt_cache_key"].(string)
	k5, _ := reqs[4].Body["prompt_cache_key"].(string)
	if !responsesCacheKeyPattern.MatchString(k1) {
		t.Fatalf("prompt_cache_key = %q, want uuidv4", k1)
	}
	if k1 != k2 {
		t.Fatalf("prompt_cache_key not deterministic: %q vs %q", k1, k2)
	}
	if k1 == k3 {
		t.Fatalf("distinct users collided: %q", k1)
	}
	if _, ok := reqs[3].Body["prompt_cache_key"]; ok {
		t.Fatalf("unexpected prompt_cache_key when UserID is empty: %v", reqs[3].Body["prompt_cache_key"])
	}
	if k5 != "custom-key" {
		t.Fatalf("channel param override prompt_cache_key = %q, want custom-key", k5)
	}
}

// Cross-origin and cross-endpoint failover strips encrypted reasoning and
// upstream IDs/status while preserving interleaved message phase labels and
// tool-call order, and harness injection messages project to developer role.
func TestResponsesFailoverPreservesPhaseAndInjectionDeveloper(t *testing.T) {
	t.Parallel()
	r1 := `{"type":"reasoning","id":"rs_1","summary":[{"type":"summary_text","text":"think"}],"encrypted_content":"ENC1"}`
	m1 := `{"type":"message","id":"msg_1","status":"completed","role":"assistant","phase":"commentary","content":[{"type":"output_text","text":"running check","annotations":[]}]}`
	fc := `{"type":"function_call","id":"fc_1","call_id":"call_1","name":"bash","arguments":"{}","status":"completed"}`
	r2 := `{"type":"reasoning","id":"rs_2","summary":[{"type":"summary_text","text":"wrap"}],"encrypted_content":"ENC2"}`
	m2 := `{"type":"message","id":"msg_2","status":"completed","role":"assistant","phase":"final_answer","content":[{"type":"output_text","text":"all green","annotations":[]}]}`

	up := newNative(t, respEvents(respDone(r1+","+m1+","+fc)), respEvents(respDone(r2+","+m2)), respText("done"))
	a := up.attempt(domain.FormatOpenAIResponses, app.ModelConfig{Origin: "ch-a/gpt"})
	first, err := call(t, a, true, hi())
	if err != nil {
		t.Fatal(err)
	}
	second, err := call(t, up.attempt(domain.FormatOpenAIResponses, app.ModelConfig{Origin: "ch-a/gpt"}), true, []*llm.Message{llm.UserMessage("hi"), storedAgain(t, first), llm.ToolMessage("ok", "call_1")})
	if err != nil {
		t.Fatal(err)
	}

	png := "aW1n"
	injText := &llm.Message{Role: "developer", Content: "<system-reminder>env</system-reminder>"}
	injMulti := &llm.Message{
		Role: "developer",
		UserInputMultiContent: []llm.MessageInputPart{
			{Type: llm.ChatMessagePartTypeText, Text: "snap"},
			{Type: llm.ChatMessagePartTypeImageURL, Image: &llm.MessageInputImage{MessagePartCommon: llm.MessagePartCommon{Base64Data: &png, MIMEType: "image/png"}}},
		},
	}
	failover := up.attempt(domain.FormatOpenAIResponses, app.ModelConfig{Origin: "ch-b/gpt"})
	history := []*llm.Message{
		llm.SystemMessage("be fast"),
		injText,
		llm.UserMessage("hi"),
		storedAgain(t, first),
		llm.ToolMessage("ok", "call_1"),
		storedAgain(t, second),
		injMulti,
		llm.UserMessage("next"),
	}
	if _, err := call(t, failover, true, history); err != nil {
		t.Fatal(err)
	}
	req := up.requests()[2]
	if _, hasInstr := req.Body["instructions"]; hasInstr {
		t.Fatalf("unexpected instructions: %v", req.Body["instructions"])
	}
	for _, secret := range []string{"ENC1", "ENC2", "rs_1", "rs_2", "msg_1", "msg_2", "fc_1"} {
		if strings.Contains(string(req.Raw), secret) {
			t.Fatalf("private origin field %q leaked on failover: %s", secret, req.Raw)
		}
	}
	in := inputOf(t, req)
	if len(in) != 9 {
		t.Fatalf("len(input) = %d, want 9: %v", len(in), in)
	}
	if in[0]["role"] != "developer" || in[0]["content"] != "be fast" || in[1]["role"] != "developer" || in[2]["role"] != "user" {
		t.Fatalf("header roles mismatch: %v %v %v", in[0], in[1], in[2])
	}
	if in[3]["role"] != "assistant" || in[3]["phase"] != "commentary" || in[3]["content"] != "running check" {
		t.Fatalf("commentary phase lost on failover: %v", in[3])
	}
	if in[4]["type"] != "function_call" || in[4]["call_id"] != "call_1" || in[5]["type"] != "function_call_output" {
		t.Fatalf("tool call/output mismatch: %v %v", in[4], in[5])
	}
	if in[6]["role"] != "assistant" || in[6]["phase"] != "final_answer" || in[6]["content"] != "all green" {
		t.Fatalf("final_answer phase lost on failover: %v", in[6])
	}
	if in[7]["role"] != "developer" || in[8]["role"] != "user" {
		t.Fatalf("injection / final user roles = %v %v", in[7]["role"], in[8]["role"])
	}
	if parts, _ := in[7]["content"].([]any); len(parts) != 2 {
		t.Fatalf("multimodal injection parts lost: %v", in[7])
	}
}

// A Claude interleaved [thinking, text, tool_use, text, tool_use] turn sent to
// Responses strips Claude's thinking and signatures while keeping the
// interleaved assistant text and function_call order without fabricating phase.
func TestResponsesPreservesClaudeInterleavedOrder(t *testing.T) {
	t.Parallel()
	interleaved := claudeEvents(claudeStart,
		`{"type":"content_block_start","index":0,"content_block":{"type":"thinking","thinking":"secret plan","signature":"claude-sig-1"}}`,
		`{"type":"content_block_start","index":1,"content_block":{"type":"text","text":"step 1"}}`,
		`{"type":"content_block_start","index":2,"content_block":{"type":"tool_use","id":"t1","name":"read","input":{"p":"a"}}}`,
		`{"type":"content_block_start","index":3,"content_block":{"type":"text","text":"step 2"}}`,
		`{"type":"content_block_start","index":4,"content_block":{"type":"tool_use","id":"t2","name":"read","input":{"p":"b"}}}`,
		`{"type":"message_delta","delta":{"stop_reason":"tool_use"},"usage":{"output_tokens":5}}`,
		`{"type":"message_stop"}`)
	claudeUp := newNative(t, interleaved)
	claudeOut, err := call(t, claudeUp.attempt(domain.FormatAnthropic, claudeCfg("claude-opus-5-5", "", false)), true, hi())
	if err != nil {
		t.Fatal(err)
	}
	respUp := newNative(t, respText("ok"))
	history := []*llm.Message{
		llm.UserMessage("hi"),
		storedAgain(t, claudeOut),
		llm.ToolMessage("A", "t1"),
		llm.ToolMessage("B", "t2"),
		llm.UserMessage("go"),
	}
	if _, err := call(t, respUp.attempt(domain.FormatOpenAIResponses, app.ModelConfig{Origin: "ch-r/gpt"}), true, history); err != nil {
		t.Fatal(err)
	}
	req := respUp.requests()[0]
	if strings.Contains(string(req.Raw), "claude-sig-1") || strings.Contains(string(req.Raw), "secret plan") {
		t.Fatalf("Claude thinking/signature leaked into Responses request: %s", req.Raw)
	}
	in := inputOf(t, req)
	if len(in) != 8 {
		t.Fatalf("len(input) = %d, want 8: %v", len(in), in)
	}
	if in[1]["role"] != "assistant" || in[1]["content"] != "step 1" || in[1]["phase"] != nil ||
		in[2]["type"] != "function_call" || in[2]["call_id"] != "t1" ||
		in[3]["role"] != "assistant" || in[3]["content"] != "step 2" || in[3]["phase"] != nil ||
		in[4]["type"] != "function_call" || in[4]["call_id"] != "t2" {
		t.Fatalf("interleaved Claude order not preserved on Responses: %v", in[1:5])
	}
}
