package responses

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/cloudwego/eino/schema"
	"github.com/openai/openai-go/v3/responses"

	"github.com/mochyai/mochy/internal/model/app"
	"github.com/mochyai/mochy/internal/model/data/protocol/codec"
	"github.com/mochyai/mochy/internal/model/domain"
)

// feed runs events through a fresh stream and joins the chunks it emitted.
func feed(t *testing.T, events ...string) (*schema.Message, []*schema.Message, error) {
	t.Helper()
	var chunks []*schema.Message
	s := newResponsesStream(func(m *schema.Message) { chunks = append(chunks, m) }, false)
	var err error
	for _, ev := range events {
		var end bool
		if end, err = s.handle([]byte(ev)); err != nil || end {
			break
		}
	}
	if len(chunks) == 0 {
		return nil, nil, err
	}
	out, cerr := schema.ConcatMessages(chunks)
	if cerr != nil {
		t.Fatalf("chunks do not join: %v", cerr)
	}
	return out, chunks, err
}

const (
	evCreated = `{"type":"response.created","response":{"id":"resp_1","status":"in_progress","output":[]}}`
	usageJSON = `"usage":{"input_tokens":10,"input_tokens_details":{"cached_tokens":4},"output_tokens":7,"output_tokens_details":{"reasoning_tokens":3},"total_tokens":17}`
)

func completed(output string) string {
	return `{"type":"response.completed","response":{"id":"resp_1","status":"completed","output":[` + output + `],` + usageJSON + `}}`
}

func items(t *testing.T, m *schema.Message) []responsesItem {
	t.Helper()
	v, ok := m.Extra[responsesItemsKey].(responsesItems)
	if !ok {
		t.Fatalf("no skeleton on the reply: %v", m.Extra)
	}
	return v.Items
}

const msgDone = `{"type":"message","id":"msg_1","status":"completed","role":"assistant","phase":"final_answer","content":[{"type":"output_text","text":"hello","annotations":[]}]}`

func TestResponsesTextAndUsage(t *testing.T) {
	t.Parallel()
	out, chunks, err := feed(t, evCreated,
		`{"type":"response.output_item.added","output_index":0,"item":{"type":"message","id":"msg_1","role":"assistant","status":"in_progress","content":[],"phase":"final_answer"}}`,
		`{"type":"response.output_text.delta","output_index":0,"item_id":"msg_1","content_index":0,"delta":"hel"}`,
		`{"type":"response.output_text.delta","output_index":0,"item_id":"msg_1","content_index":0,"delta":"lo"}`,
		`{"type":"response.output_text.done","output_index":0,"item_id":"msg_1","content_index":0,"text":"hello"}`,
		`{"type":"response.output_item.done","output_index":0,"item":`+msgDone+`}`,
		completed(msgDone))
	if err != nil {
		t.Fatal(err)
	}
	if out.Content != "hello" || out.ResponseMeta.FinishReason != "stop" {
		t.Fatalf("content %q finish %q", out.Content, out.ResponseMeta.FinishReason)
	}
	u := out.ResponseMeta.Usage
	if u.PromptTokens != 10 || u.PromptTokenDetails.CachedTokens != 4 || u.CompletionTokens != 7 ||
		u.CompletionTokensDetails.ReasoningTokens != 3 || u.TotalTokens != 17 {
		t.Fatalf("usage %+v", u)
	}
	got := items(t, out)
	if len(got) != 1 || got[0].Type != itemMessage || got[0].Phase != "final_answer" || got[0].ID != "msg_1" ||
		got[0].Status != "completed" || len(got[0].Content) != 1 || got[0].Content[0] != (responsesContent{contentText, "hello"}) {
		t.Fatalf("skeleton %+v", got)
	}
	var ids int
	for _, c := range chunks {
		if c.Extra[codec.ExtraRequestID] != nil {
			ids++
		}
	}
	if ids != 1 || out.Extra[codec.ExtraRequestID] != "resp_1" {
		t.Fatalf("request id on %d chunks: %v", ids, out.Extra[codec.ExtraRequestID])
	}
}

// Encrypted reasoning comes from the done item, never from the added one;
// summary parts are separated by a blank line.
func TestResponsesReasoningFromDone(t *testing.T) {
	t.Parallel()
	done := `{"type":"reasoning","id":"rs_1","status":"completed","summary":[{"type":"summary_text","text":"one"},{"type":"summary_text","text":"two"}],"encrypted_content":"ENC-FULL"}`
	out, _, err := feed(t,
		`{"type":"response.output_item.added","output_index":0,"item":{"type":"reasoning","id":"rs_1","summary":[],"encrypted_content":"ENC-PART"}}`,
		`{"type":"response.reasoning_summary_text.delta","output_index":0,"item_id":"rs_1","summary_index":0,"delta":"one"}`,
		`{"type":"response.reasoning_summary_text.delta","output_index":0,"item_id":"rs_1","summary_index":1,"delta":"tw"}`,
		`{"type":"response.output_item.done","output_index":0,"item":`+done+`}`,
		completed(done))
	if err != nil {
		t.Fatal(err)
	}
	if out.ReasoningContent != "one\n\ntwo" || out.Content != "" {
		t.Fatalf("reasoning %q content %q", out.ReasoningContent, out.Content)
	}
	got := items(t, out)
	if len(got) != 1 || got[0].Encrypted != "ENC-FULL" || strings.Join(got[0].Summary, "|") != "one|two" {
		t.Fatalf("skeleton %+v", got)
	}
}

// A stream that gives only the final response still yields the whole reply.
func TestResponsesCompletedOnly(t *testing.T) {
	t.Parallel()
	r := `{"type":"reasoning","id":"rs_1","summary":[{"type":"summary_text","text":"why"}],"encrypted_content":"E"},` + msgDone
	out, _, err := feed(t, completed(r))
	if err != nil || out.Content != "hello" || out.ReasoningContent != "why" || len(items(t, out)) != 2 || items(t, out)[0].Encrypted != "E" {
		t.Fatalf("out %+v err %v", out, err)
	}
}

// Two message items join with a blank line, in output order even when
// their deltas interleave.
func TestResponsesMessageItemsInOrder(t *testing.T) {
	t.Parallel()
	add := func(i, id string) string {
		return `{"type":"response.output_item.added","output_index":` + i + `,"item":{"type":"message","id":"` + id + `","role":"assistant","content":[]}}`
	}
	delta := func(i, d string) string {
		return `{"type":"response.output_text.delta","output_index":` + i + `,"content_index":0,"delta":"` + d + `"}`
	}
	doneItem := func(i, id, text string) string {
		return `{"type":"response.output_item.done","output_index":` + i + `,"item":{"type":"message","id":"` + id +
			`","status":"completed","role":"assistant","content":[{"type":"output_text","text":"` + text + `"}]}}`
	}
	out, chunks, err := feed(t, add("0", "a"), delta("0", "a"), add("1", "b"), delta("1", "b"), delta("0", "c"),
		doneItem("0", "a", "ac"), doneItem("1", "b", "b"),
		`{"type":"response.completed","response":{"status":"completed","output":[]}}`)
	if err != nil {
		t.Fatal(err)
	}
	if out.Content != "ac\n\nb" {
		t.Fatalf("content %q", out.Content)
	}
	var shown strings.Builder
	for _, c := range chunks {
		shown.WriteString(c.Content)
	}
	if shown.String() != out.Content {
		t.Fatalf("streamed %q, joined %q", shown.String(), out.Content)
	}
}

// Parallel calls get their order as index, id and name on their first
// chunk, and arguments sent only in done arrive once.
func TestResponsesParallelCalls(t *testing.T) {
	t.Parallel()
	call0 := `{"type":"function_call","id":"fc_0","call_id":"call_a","name":"read","arguments":"{\"p\":1}","status":"completed"}`
	call1 := `{"type":"function_call","id":"fc_1","call_id":"call_b","name":"grep","arguments":"{\"q\":2}","status":"completed"}`
	out, chunks, err := feed(t,
		`{"type":"response.output_item.added","output_index":0,"item":{"type":"function_call","id":"fc_0","call_id":"call_a","name":"read","arguments":""}}`,
		`{"type":"response.function_call_arguments.delta","output_index":0,"item_id":"fc_0","delta":"{\"p\":"}`,
		`{"type":"response.output_item.added","output_index":1,"item":{"type":"function_call","id":"fc_1","call_id":"call_b","name":"grep","arguments":""}}`,
		`{"type":"response.function_call_arguments.delta","output_index":0,"item_id":"fc_0","delta":"1}"}`,
		`{"type":"response.function_call_arguments.done","output_index":0,"item_id":"fc_0","arguments":"{\"p\":1}"}`,
		`{"type":"response.output_item.done","output_index":0,"item":`+call0+`}`,
		`{"type":"response.output_item.done","output_index":1,"item":`+call1+`}`,
		completed(call0+","+call1))
	if err != nil {
		t.Fatal(err)
	}
	if len(out.ToolCalls) != 2 || out.ResponseMeta.FinishReason != "tool_calls" {
		t.Fatalf("calls %+v finish %q", out.ToolCalls, out.ResponseMeta.FinishReason)
	}
	for i, want := range [][3]string{{"call_a", "read", `{"p":1}`}, {"call_b", "grep", `{"q":2}`}} {
		tc := out.ToolCalls[i]
		if *tc.Index != i || tc.ID != want[0] || tc.Function.Name != want[1] || tc.Function.Arguments != want[2] {
			t.Fatalf("call %d = %+v", i, tc)
		}
	}
	for _, c := range chunks {
		for _, tc := range c.ToolCalls {
			if tc.Function.Arguments != "" && tc.ID != "" {
				t.Fatalf("a call's id rode with its arguments: %+v", tc)
			}
		}
	}
	sk := items(t, out)
	if len(sk) != 2 || *sk[0].Call != 0 || *sk[1].Call != 1 || sk[1].ID != "fc_1" {
		t.Fatalf("skeleton %+v", sk)
	}
}

func TestResponsesTerminalStates(t *testing.T) {
	t.Parallel()
	text := `{"type":"response.output_text.delta","output_index":0,"content_index":0,"delta":"part"}`
	incomplete := func(reason string) string {
		return `{"type":"response.incomplete","response":{"status":"incomplete","incomplete_details":{"reason":"` + reason + `"},"output":[],` + usageJSON + `}}`
	}
	cases := []struct {
		name, ev   string
		finish     string
		errHas     string
		wantUsage  bool
		noSkeleton bool
	}{
		{"cut by the output budget", incomplete("max_output_tokens"), "length", "", true, true},
		{"filtered", incomplete("content_filter"), "content_filter", "", true, true},
		{"incomplete for an unknown reason", incomplete("max_messages"), "", "max_messages", true, true},
		{"failed after billing", `{"type":"response.failed","response":{"status":"failed","error":{"code":"context_length_exceeded","message":"too long"},"output":[],` + usageJSON + `}}`,
			"", "context_length_exceeded", true, true},
		{"error event", `{"type":"error","code":"rate_limit_exceeded","message":"slow down"}`, "", "rate_limit_exceeded", false, true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			out, _, err := feed(t, text, c.ev)
			if c.errHas == "" && err != nil || c.errHas != "" && (err == nil || !strings.Contains(err.Error(), c.errHas)) {
				t.Fatalf("err = %v, want one naming %q", err, c.errHas)
			}
			if c.errHas == "max_messages" {
				if pe, ok := errors.AsType[*app.ProtocolError](err); !ok || pe.Class != domain.FailUnavailable {
					t.Fatalf("unknown incomplete reason = %v, want unavailable", err)
				}
			}
			if out.Content != "part" {
				t.Fatalf("shown text lost: %q", out.Content)
			}
			if c.finish != "" && out.ResponseMeta.FinishReason != c.finish {
				t.Fatalf("finish %q", out.ResponseMeta.FinishReason)
			}
			if got := out.ResponseMeta != nil && out.ResponseMeta.Usage != nil && out.ResponseMeta.Usage.TotalTokens == 17; got != c.wantUsage {
				t.Fatalf("usage delivered = %v, want %v", got, c.wantUsage)
			}
			if _, ok := out.Extra[responsesItemsKey]; ok && c.noSkeleton {
				t.Fatal("a reply that did not complete stored a skeleton")
			}
		})
	}
}

func TestResponsesRefusalOnly(t *testing.T) {
	t.Parallel()
	m := `{"type":"message","id":"m","status":"completed","role":"assistant","content":[{"type":"refusal","refusal":"no"}]}`
	out, _, err := feed(t, `{"type":"response.refusal.delta","output_index":0,"content_index":0,"delta":"no"}`, completed(m))
	if err != nil || out.Content != "no" || out.ResponseMeta.FinishReason != "refusal" || items(t, out)[0].Content[0].Type != contentRefusal {
		t.Fatalf("out %+v err %v", out, err)
	}
}

func TestResponsesIgnoresWhatItDoesNotKnow(t *testing.T) {
	t.Parallel()
	odd := `{"type":"image_generation_call","id":"ig","status":"completed"}`
	out, _, err := feed(t, `{"type":"response.something_new","x":1}`,
		`{"type":"response.output_item.added","output_index":0,"item":`+odd+`}`,
		`{"type":"response.output_item.done","output_index":0,"item":`+odd+`}`,
		completed(odd+","+msgDone))
	if err != nil || out.Content != "hello" {
		t.Fatalf("out %+v err %v", out, err)
	}
	if sk := items(t, out); len(sk) != 1 || sk[0].Type != itemMessage {
		t.Fatalf("an unrequested item reached the skeleton: %+v", sk)
	}
	if _, _, err := feed(t, `{"type":`); err == nil {
		t.Fatal("an event that is not JSON passed")
	}
}

func TestResponsesUsageNeverNegative(t *testing.T) {
	t.Parallel()
	out, _, err := feed(t, `{"type":"response.completed","response":{"status":"completed","output":[],"usage":{"input_tokens":-5,"output_tokens":-1,"total_tokens":-6}}}`)
	u := out.ResponseMeta.Usage
	if err != nil || u.PromptTokens != 0 || u.CompletionTokens != 0 || u.TotalTokens != 0 {
		t.Fatalf("usage %+v err %v", u, err)
	}
}

func TestResponsesReplacesInvalidUTF8(t *testing.T) {
	t.Parallel()
	out, _, err := feed(t, "{\"type\":\"response.output_text.delta\",\"output_index\":0,\"content_index\":0,\"delta\":\"a\xffb\"}", completed(""))
	if err != nil || out.Content != "a�b" {
		t.Fatalf("content %q err %v", out.Content, err)
	}
}

// A message whose final form never arrives (no done event, an empty final
// output) is shown but keeps no skeleton, so the next turn sends back what
// was shown rather than a hollow item.
func TestResponsesUnsettledItemKeepsNoSkeleton(t *testing.T) {
	t.Parallel()
	out, _, err := feed(t,
		`{"type":"response.output_item.added","output_index":0,"item":{"type":"message","id":"msg_1","role":"assistant","content":[]}}`,
		`{"type":"response.output_text.delta","output_index":0,"content_index":0,"delta":"hello"}`,
		`{"type":"response.output_text.done","output_index":0,"content_index":0,"text":"hello"}`,
		completed(""))
	if err != nil || out.Content != "hello" {
		t.Fatalf("content %q err %v", out.Content, err)
	}
	if _, ok := out.Extra[responsesItemsKey]; ok {
		t.Fatalf("an unsettled item reached the skeleton: %v", out.Extra[responsesItemsKey])
	}
	in := assistantItems(out)
	b, _ := json.Marshal(in)
	if len(in) != 1 || !strings.Contains(string(b), `"content":"hello"`) {
		t.Fatalf("replay %s", b)
	}
}

// Text waits for the items before it: a later item's text is held while an
// earlier one may still write, and an early end delivers what was held in
// output order.
func TestResponsesTextKeepsOutputOrder(t *testing.T) {
	t.Parallel()
	add := func(i, id string) string {
		return `{"type":"response.output_item.added","output_index":` + i + `,"item":{"type":"message","id":"` + id + `","role":"assistant","content":[]}}`
	}
	delta := func(i, d string) string {
		return `{"type":"response.output_text.delta","output_index":` + i + `,"content_index":0,"delta":"` + d + `"}`
	}
	out, _, err := feed(t, add("0", "a"), add("1", "b"), delta("1", "B"), delta("0", "A"),
		`{"type":"response.incomplete","response":{"status":"incomplete","incomplete_details":{"reason":"max_output_tokens"},"output":[]}}`)
	if err != nil || out.Content != "A\n\nB" || out.ResponseMeta.FinishReason != "length" {
		t.Fatalf("content %q finish %q err %v", out.Content, out.ResponseMeta.FinishReason, err)
	}
}

// Without a done event, the encrypted state comes from the final output,
// never from the added item.
func TestResponsesEncryptedFromFinalOutput(t *testing.T) {
	t.Parallel()
	out, _, err := feed(t,
		`{"type":"response.output_item.added","output_index":0,"item":{"type":"reasoning","id":"rs_1","summary":[],"encrypted_content":"ENC-PART"}}`,
		`{"type":"response.reasoning_summary_text.delta","output_index":0,"summary_index":0,"delta":"why"}`,
		completed(`{"type":"reasoning","id":"rs_1","summary":[{"type":"summary_text","text":"why"}],"encrypted_content":"ENC-FULL"}`))
	if err != nil || out.ReasoningContent != "why" || items(t, out)[0].Encrypted != "ENC-FULL" {
		t.Fatalf("out %+v err %v", out, err)
	}
}

// Errors keep the upstream's code, nested in an error object or in a 200
// body without a status, and an overflow classifies as one.
func TestResponsesErrorCodesSurvive(t *testing.T) {
	t.Parallel()
	_, _, err := feed(t, `{"type":"error","error":{"code":"rate_limit_exceeded","message":"slow"}}`)
	if err == nil || !strings.Contains(err.Error(), "rate_limit_exceeded") {
		t.Fatalf("nested error event: %v", err)
	}
	_, _, err = feed(t, `{"type":"response.failed","response":{"status":"failed","error":{"code":"context_length_exceeded","message":"too long"},"output":[]}}`)
	if got := domain.ClassifyHTTP(200, "", []byte(err.Error()), false); got != domain.FailContextOverflow {
		t.Fatalf("in-stream overflow classifies as %s (%v)", got, err)
	}
	var r responses.Response
	if err := json.Unmarshal([]byte(`{"error":{"code":"context_length_exceeded","message":"too long"}}`), &r); err != nil {
		t.Fatal(err)
	}
	if _, err := responseMessage(&r, false, false); err == nil || !strings.Contains(err.Error(), "context_length_exceeded") {
		t.Fatalf("200 error body without a status: %v", err)
	}
}

// A reply that reports no usage carries none, rather than zero counts.
func TestResponsesNoUsageIsNotZeroUsage(t *testing.T) {
	t.Parallel()
	out, _, err := feed(t, `{"type":"response.completed","response":{"status":"completed","output":[`+msgDone+`]}}`)
	if err != nil || out.ResponseMeta.Usage != nil {
		t.Fatalf("usage %+v err %v", out.ResponseMeta.Usage, err)
	}
}

// A web search the request did not ask for is ignored, as any unrequested
// item; events that name only their item reach it.
func TestResponsesUnrequestedSearchAndItemIDs(t *testing.T) {
	t.Parallel()
	ws := `{"type":"web_search_call","id":"ws","status":"completed","action":{"type":"search","sources":[{"type":"url","url":"https://x"}]}}`
	out, _, err := feed(t,
		`{"type":"response.output_item.added","output_index":1,"item":{"type":"message","id":"m1","role":"assistant","content":[]}}`,
		`{"type":"response.output_text.delta","item_id":"m1","content_index":0,"delta":"hi"}`,
		completed(ws+","+`{"type":"message","id":"m1","status":"completed","role":"assistant","content":[{"type":"output_text","text":"hi"}]}`))
	if err != nil || out.Content != "hi" {
		t.Fatalf("content %q err %v", out.Content, err)
	}
	if _, ok := out.Extra[responsesSearchKey]; ok {
		t.Fatal("an unrequested search was reported")
	}
}

func TestResponsesRequestOmitsEmptyLists(t *testing.T) {
	t.Parallel()
	m := &responsesModel{cfg: app.ModelConfig{Upstream: "m", Search: &app.SearchRequest{AllowedDomains: []string{}}}}
	p, _, err := m.responsesRequest([]*schema.Message{schema.UserMessage("hi")}, nil)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(p)
	if strings.Contains(string(b), `"filters"`) || strings.Count(string(b), `"type":"web_search"`) != 1 {
		t.Fatalf("request %s", b)
	}
	m.cfg.Search = nil
	p, _, _ = m.responsesRequest([]*schema.Message{schema.UserMessage("hi")}, nil)
	if b, _ := json.Marshal(p); strings.Contains(string(b), `"tools"`) {
		t.Fatalf("a request without tools sent a tools list: %s", b)
	}
}

// Full arguments that contradict the streamed ones fail the reply, so the
// wrong call never runs.
func TestResponsesArgumentsThatChangeFail(t *testing.T) {
	t.Parallel()
	_, _, err := feed(t,
		`{"type":"response.output_item.added","output_index":0,"item":{"type":"function_call","id":"fc","call_id":"c","name":"read","arguments":""}}`,
		`{"type":"response.function_call_arguments.delta","output_index":0,"delta":"{\"file\":\"B\"}"}`,
		`{"type":"response.function_call_arguments.done","output_index":0,"arguments":"{}"}`)
	if err == nil || !strings.Contains(err.Error(), "changed") {
		t.Fatalf("err = %v", err)
	}
}

// Usage an in-progress response reports is delivered before a later
// failure; text waiting on another item is delivered before an error.
func TestResponsesFailureKeepsWhatArrived(t *testing.T) {
	t.Parallel()
	out, _, err := feed(t,
		`{"type":"response.in_progress","response":{"id":"r","status":"in_progress","output":[],"usage":{"input_tokens":10,"output_tokens":7,"total_tokens":17}}}`,
		`{"type":"response.output_item.added","output_index":0,"item":{"type":"message","id":"a","role":"assistant","content":[]}}`,
		`{"type":"response.output_item.added","output_index":1,"item":{"type":"message","id":"b","role":"assistant","content":[]}}`,
		`{"type":"response.output_text.delta","output_index":1,"content_index":0,"delta":"later"}`,
		`{"type":"error","code":"server_error","message":"boom"}`)
	if err == nil || out.ResponseMeta == nil || out.ResponseMeta.Usage.TotalTokens != 17 || out.Content != "later" {
		t.Fatalf("out %+v err %v", out, err)
	}
}

// A name a call is first seen without arrives with its done event; a phase
// the done event leaves out keeps the one already known.
func TestResponsesLateFieldsMerge(t *testing.T) {
	t.Parallel()
	m := `{"type":"message","id":"m","status":"completed","role":"assistant","content":[{"type":"output_text","text":"x"}]}`
	out, _, err := feed(t,
		`{"type":"response.output_item.added","output_index":0,"item":{"type":"function_call","id":"fc","call_id":"c","arguments":""}}`,
		`{"type":"response.output_item.done","output_index":0,"item":{"type":"function_call","id":"fc","call_id":"c","name":"read","arguments":"{}","status":"completed"}}`,
		`{"type":"response.output_item.added","output_index":1,"item":{"type":"message","id":"m","role":"assistant","phase":"commentary","content":[]}}`,
		`{"type":"response.output_item.done","output_index":1,"item":`+m+`}`,
		completed(""))
	if err != nil || len(out.ToolCalls) != 1 || out.ToolCalls[0].Function.Name != "read" {
		t.Fatalf("calls %+v err %v", out.ToolCalls, err)
	}
	if sk := items(t, out); sk[1].Phase != "commentary" {
		t.Fatalf("phase lost: %+v", sk[1])
	}
}

// A refusal beside an empty text part still ends as a refusal; raw
// reasoning text is neither shown nor stored.
func TestResponsesRefusalAndRawReasoning(t *testing.T) {
	t.Parallel()
	m := `{"type":"message","id":"m","status":"completed","role":"assistant","content":[{"type":"output_text","text":""},{"type":"refusal","refusal":"no"}]}`
	out, _, err := feed(t, completed(m))
	if err != nil || out.ResponseMeta.FinishReason != "refusal" {
		t.Fatalf("finish %q err %v", out.ResponseMeta.FinishReason, err)
	}
	r := `{"type":"reasoning","id":"rs","summary":[{"type":"summary_text","text":"sum"}],"content":[{"type":"reasoning_text","text":"raw"}],"encrypted_content":"E"}`
	out, _, err = feed(t, `{"type":"response.reasoning_text.delta","output_index":0,"content_index":0,"delta":"raw"}`, completed(r))
	if err != nil || out.ReasoningContent != "sum" {
		t.Fatalf("reasoning %q err %v", out.ReasoningContent, err)
	}
	if b, _ := json.Marshal(out.Extra[responsesItemsKey]); strings.Contains(string(b), "raw") {
		t.Fatalf("raw reasoning stored: %s", b)
	}
}

func TestResponsesErrorShapesRefusalAbortAndTaintedEncrypted(t *testing.T) {
	t.Parallel()
	t.Run("stream top-level error object and string without type=error fail cleanly", func(t *testing.T) {
		for _, raw := range []string{
			`{"error":{"code":"rate_limit_exceeded","message":"slow down"}}`,
			`{"error":"gateway overload"}`,
		} {
			s := newResponsesStream(func(*schema.Message) {}, false)
			end, err := s.handle([]byte(raw))
			if !end || err == nil {
				t.Fatalf("handle(%s) = (%v, %v), want (true, error)", raw, end, err)
			}
		}
	})

	t.Run("refusal abort flushes pending refusal text", func(t *testing.T) {
		var got strings.Builder
		var finish string
		s := newResponsesStream(func(m *schema.Message) {
			got.WriteString(m.Content)
			if m.ResponseMeta != nil && m.ResponseMeta.FinishReason != "" {
				finish = m.ResponseMeta.FinishReason
			}
		}, false)
		// Open item 0 (not done) so item 1's refusal delta stays pending in buffer.
		if _, err := s.handle([]byte(`{"type":"response.output_item.added","output_index":0,"item":{"id":"m0","type":"message"}}`)); err != nil {
			t.Fatal(err)
		}
		if _, err := s.handle([]byte(`{"type":"response.refusal.delta","output_index":1,"content_index":0,"delta":"cannot help with that"}`)); err != nil {
			t.Fatal(err)
		}
		if !s.onAbort() {
			t.Fatal("onAbort() = false, want true for refusal")
		}
		if finish != "refusal" || !strings.Contains(got.String(), "cannot help with that") {
			t.Fatalf("finish=%q text=%q, want refusal text preserved", finish, got.String())
		}
	})

	t.Run("errored split strips reasoning encrypted_content", func(t *testing.T) {
		var split *app.StreamSplit
		s := newResponsesStream(func(m *schema.Message) {
			if sp, ok := m.Extra[app.StreamSplitKey].(*app.StreamSplit); ok {
				split = sp
			}
		}, false)
		for _, ev := range []string{
			`{"type":"response.output_item.done","output_index":0,"item":{"id":"rs0","type":"reasoning","status":"completed","summary":[{"type":"summary_text","text":"plan"}],"encrypted_content":"ENC-TAINTED"}}`,
			`{"type":"response.output_item.done","output_index":1,"item":{"id":"fc1","type":"function_call","call_id":"c1","name":"Read","arguments":"{}","status":"completed"}}`,
			`{"type":"response.output_item.added","output_index":2,"item":{"id":"fc2","type":"function_call","call_id":"c2","name":"Write","status":"in_progress"}}`,
		} {
			if _, err := s.handle([]byte(ev)); err != nil {
				t.Fatal(err)
			}
		}
		s.onAbort()
		if split == nil || split.Keep == nil {
			t.Fatal("want split")
		}
		if _, has := split.Keep.Extra[responsesItemsKey]; has {
			t.Fatalf("errored split kept encrypted_content skeleton: %+v", split.Keep.Extra)
		}
	})

	t.Run("bad UTF-8 on reasoning strips encrypted_content from completed skeleton", func(t *testing.T) {
		var last *schema.Message
		s := newResponsesStream(func(m *schema.Message) { last = m }, false)
		raw := append(append([]byte(`{"type":"response.output_item.done","output_index":0,"item":{"id":"rs0","type":"reasoning","status":"completed","summary":[{"type":"summary_text","text":"bad`), 0xff), []byte(`"}],"encrypted_content":"ENC-BAD"}}`)...)
		if _, err := s.handle(raw); err != nil {
			t.Fatal(err)
		}
		if _, err := s.handle([]byte(`{"type":"response.completed","response":{"id":"r1","status":"completed","output":[{"id":"rs0","type":"reasoning","status":"completed","encrypted_content":"ENC-BAD"}]}}`)); err != nil {
			t.Fatal(err)
		}
		if last != nil && last.Extra != nil {
			if _, has := last.Extra[responsesItemsKey]; has {
				t.Fatalf("bad UTF-8 reasoning kept responsesItemsKey: %+v", last.Extra)
			}
		}
	})
}
