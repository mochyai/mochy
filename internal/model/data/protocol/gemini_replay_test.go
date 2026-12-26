package protocol_test

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/cloudwego/eino/schema"

	"github.com/mochyai/mochy/internal/model/app"
	"github.com/mochyai/mochy/internal/model/domain"
)

// skipSignature is the placeholder as it goes on the wire: the standard
// base64 of "skip_thought_signature_validator", as every signature is written.
const skipSignature = "c2tpcF90aG91Z2h0X3NpZ25hdHVyZV92YWxpZGF0b3I="

func b64(s string) string { return base64.StdEncoding.EncodeToString([]byte(s)) }

func readCall(id, args string) schema.ToolCall {
	return schema.ToolCall{ID: id, Function: schema.FunctionCall{Name: "Read", Arguments: args}}
}

// geminiCall is a reply part calling name with args, signed with sig ("" none).
func geminiCall(name, args, sig string) string {
	p := `{"functionCall":{"name":"` + name + `","args":` + args + `}`
	if sig != "" {
		p += `,"thoughtSignature":"` + b64(sig) + `"`
	}
	return p + "}"
}

// geminiReply is a whole response object of parts, finished.
func geminiReply(parts ...string) string {
	return `{"candidates":[{"content":{"role":"model","parts":[` + strings.Join(parts, ",") + `]},"finishReason":"STOP"}]}`
}

// modelTurns are the parts of each model content of request i.
func modelTurns(t *testing.T, n *native, i int) [][]map[string]any {
	t.Helper()
	var out [][]map[string]any
	for _, c := range n.requests()[i].Body["contents"].([]any) {
		c := c.(map[string]any)
		if c["role"] != "model" {
			continue
		}
		var parts []map[string]any
		for _, p := range c["parts"].([]any) {
			parts = append(parts, p.(map[string]any))
		}
		out = append(out, parts)
	}
	return out
}

func results(reply *schema.Message, texts ...string) []*schema.Message {
	var out []*schema.Message
	for i, tc := range reply.ToolCalls {
		out = append(out, &schema.Message{Role: schema.Tool, ToolCallID: tc.ID, ToolName: tc.Function.Name, Content: texts[i]})
	}
	return out
}

// A reply's part signatures go back to its parts as history gives them
// back: matched from the last part, reasoning skipped and a text history
// put first left unsigned; a reply flattened to text carries the last of
// them, unless it has calls. Only the message's own keys are read, since
// history keeps no part's or call's Extra.
func TestGeminiPartSignaturesReplayed(t *testing.T) {
	t.Parallel()
	const origin = "ch-1/gemini-3.8-flash"
	cfg := geminiCfg("gemini-3.8-flash", "", false)
	cfg.Origin = origin
	img := "aGVsbG8="
	mark := func(m *schema.Message) *schema.Message { m.Extra["mochy.origin"] = origin; return m }
	for _, tt := range []struct {
		name  string
		reply *schema.Message
		want  []string // each model part's signature, "" none
	}{
		{"reasoning skipped, a text put first", mark(&schema.Message{Role: schema.Assistant,
			Extra: map[string]any{"gemini_part_signatures": [][]byte{[]byte("p1"), []byte("p2")}},
			AssistantGenMultiContent: []schema.MessageOutputPart{{Type: schema.ChatMessagePartTypeText, Text: "pre"},
				{Type: schema.ChatMessagePartTypeReasoning, Reasoning: &schema.MessageOutputReasoning{Text: "r"}},
				{Type: schema.ChatMessagePartTypeText, Text: "cap"},
				{Type: schema.ChatMessagePartTypeImageURL, Image: &schema.MessageOutputImage{MessagePartCommon: schema.MessagePartCommon{
					Base64Data: &img, MIMEType: "image/png"}}}}}), []string{"", "p1", "p2"}},
		{"neither a part's nor a call's own Extra is read", mark(&schema.Message{Role: schema.Assistant,
			Extra: map[string]any{"gemini_part_signatures": [][]byte{nil, []byte("p2")}},
			AssistantGenMultiContent: []schema.MessageOutputPart{
				{Type: schema.ChatMessagePartTypeText, Text: "a", Extra: map[string]any{"gemini_thought_signature": []byte("own")}},
				{Type: schema.ChatMessagePartTypeText, Text: "b"}},
			ToolCalls: []schema.ToolCall{{ID: "c1", Function: schema.FunctionCall{Name: "a", Arguments: "{}"},
				Extra: map[string]any{"gemini_thought_signature": []byte("call")}}}}), []string{"", "p2", "skip_thought_signature_validator"}},
		{"flattened, several signatures", mark(&schema.Message{Role: schema.Assistant, Content: "t",
			Extra: map[string]any{"gemini_part_signatures": [][]byte{[]byte("p1"), nil, []byte("p3"), nil}}}), []string{"p3"}},
		{"flattened, the message's own", mark(&schema.Message{Role: schema.Assistant, Content: "t",
			Extra: map[string]any{"gemini_thought_signature": []byte("m")}}), []string{"m"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			n := newNative(t, geminiJSON(geminiOK))
			if _, err := call(t, n.attempt(domain.FormatGoogle, cfg), false, []*schema.Message{schema.UserMessage("a"), tt.reply,
				schema.UserMessage("b")}); err != nil {
				t.Fatal(err)
			}
			parts := modelTurns(t, n, 0)[0]
			if len(parts) != len(tt.want) {
				t.Fatalf("parts %v", parts)
			}
			for i, p := range parts {
				want := any(nil)
				if tt.want[i] != "" {
					want = b64(tt.want[i])
				}
				if p["thoughtSignature"] != want {
					t.Fatalf("part %d %v, want signature %q", i, p, tt.want[i])
				}
			}
		})
	}
	// Flattened with calls: the text goes unsigned, the calls carry theirs.
	n := newNative(t, geminiJSON(geminiOK))
	reply := mark(&schema.Message{Role: schema.Assistant, Content: "t", Extra: map[string]any{
		"gemini_part_signatures": [][]byte{[]byte("p1")}, "gemini_call_signatures": map[string][]byte{"c1": []byte("c")}},
		ToolCalls: []schema.ToolCall{{ID: "c1", Function: schema.FunctionCall{Name: "a", Arguments: "{}"}}}})
	if _, err := call(t, n.attempt(domain.FormatGoogle, cfg), false, append([]*schema.Message{schema.UserMessage("a"), reply},
		results(reply, "A")...)); err != nil {
		t.Fatal(err)
	}
	if parts := modelTurns(t, n, 0)[0]; parts[0]["thoughtSignature"] != nil || parts[1]["thoughtSignature"] != b64("c") {
		t.Fatalf("parts %v", parts)
	}
}

// Signatures go back only to the endpoint that made them: a tool-call reply
// of another origin, of the same origin at another address, or of none loses
// its foreign signature and carries the placeholder on its first call; one
// written before addresses were recorded is judged by its origin. Across A,
// B and A again, each call carries its own origin's signature or the
// placeholder.
func TestGeminiSignaturesFollowTheirOrigin(t *testing.T) {
	t.Parallel()
	cfgA, cfgB := geminiCfg("gemini-3.8-flash", "", false), geminiCfg("gemini-3.8-flash", "", false)
	cfgA.Origin, cfgB.Origin = "ch-a/gemini-3.8-flash", "ch-b/gemini-3.8-flash"
	n := newNative(t, geminiSSE(geminiReply(geminiCall("Read", `{"p":"a"}`, "sa"))),
		geminiSSE(geminiReply(geminiCall("Read", `{"p":"b"}`, "sb"))), geminiJSON(geminiOK))
	r1, err := call(t, n.attempt(domain.FormatGoogle, cfgA), true, hi())
	if err != nil {
		t.Fatal(err)
	}
	back1 := storedAgain(t, r1)
	in2 := append(append(hi(), back1), results(back1, "A")...)
	r2, err := call(t, n.attempt(domain.FormatGoogle, cfgB), true, in2)
	if err != nil {
		t.Fatal(err)
	}
	back2 := storedAgain(t, r2)
	if _, err := call(t, n.attempt(domain.FormatGoogle, cfgA), false, append(append(in2, back2), results(back2, "B")...)); err != nil {
		t.Fatal(err)
	}
	if turns := modelTurns(t, n, 1); turns[0][0]["thoughtSignature"] != skipSignature {
		t.Fatalf("B did not get placeholder for A's call: %v", turns)
	}
	turns := modelTurns(t, n, 2)
	if turns[0][0]["thoughtSignature"] != b64("sa") || turns[1][0]["thoughtSignature"] != skipSignature {
		t.Fatalf("A again: %v", turns)
	}

	for _, tt := range []struct {
		name  string
		extra map[string]any
		want  string
	}{
		{"no origin", map[string]any{}, skipSignature},
		{"another address", map[string]any{"mochy.origin": cfgA.Origin, "protocol_endpoint": "elsewhere"}, skipSignature},
		{"recorded before addresses", map[string]any{"mochy.origin": cfgA.Origin}, b64("s")},
	} {
		n := newNative(t, geminiJSON(geminiOK))
		tt.extra["gemini_call_signatures"] = map[string][]byte{"c1": []byte("s")}
		reply := &schema.Message{Role: schema.Assistant, Extra: tt.extra,
			ToolCalls: []schema.ToolCall{readCall("c1", `{}`)}}
		if _, err := call(t, n.attempt(domain.FormatGoogle, cfgA), false, append(append(hi(), reply), results(reply, "A")...)); err != nil {
			t.Fatal(err)
		}
		if got := modelTurns(t, n, 0)[0][0]["thoughtSignature"]; got != tt.want {
			t.Fatalf("%s: signature %v, want %q", tt.name, got, tt.want)
		}
	}
}

// A call arrives with its signature on its own frame, so a stream broken
// after it still keeps the signature for the turn to go on with.
func TestGeminiSignedCallSurvivesABrokenStream(t *testing.T) {
	t.Parallel()
	var second []byte
	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if calls > 1 {
			second, _ = io.ReadAll(r.Body)
			w.Header().Set("Content-Type", "application/json")
			io.WriteString(w, geminiOK)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprintf(w, "data: %s\n\n", `{"candidates":[{"content":{"role":"model","parts":[`+geminiCall("Read", `{"p":"a"}`, "sa")+`]}}]}`)
		w.(http.Flusher).Flush()
		if conn, _, err := w.(http.Hijacker).Hijack(); err == nil {
			conn.Close()
		}
	}))
	t.Cleanup(srv.Close)
	cfg := geminiCfg("gemini-3.8-flash", "", false)
	cfg.Origin, cfg.BaseURL = "ch-1/gemini-3.8-flash", srv.URL
	a := newRawAttempt(t, &upstream{hc: srv.Client()}, domain.FormatGoogle, cfg)
	sr, err := a.client.Stream(t.Context(), hi())
	if err != nil {
		t.Fatal(err)
	}
	var frames []*schema.Message
	for {
		f, err := sr.Recv()
		if err != nil {
			if err == io.EOF {
				t.Fatal("the broken stream ended cleanly")
			}
			break
		}
		frames = append(frames, f)
	}
	partial, err := schema.ConcatMessages(frames)
	if err != nil || len(partial.ToolCalls) != 1 {
		t.Fatalf("partial %+v err %v", partial, err)
	}
	delete(partial.Extra, app.StreamSplitKey)
	back := storedAgain(t, partial)
	next := newRawAttempt(t, &upstream{hc: srv.Client()}, domain.FormatGoogle, cfg)
	if _, err := call(t, next, false, append(append(hi(), back), results(back, "A")...)); err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(second, []byte(`"thoughtSignature":"`+b64("sa")+`"`)) {
		t.Fatalf("the turn went on without the call's signature: %s", second)
	}
}

// An image reply of a caption T and an image I, flattened by history to
// its caption, goes back with the last signature on the text; given back
// as its parts, which history does not keep, each part carries its own.
func TestGeminiImageReplySignaturesBothWays(t *testing.T) {
	t.Parallel()
	reply := geminiReply(`{"text":"T","thoughtSignature":"`+b64("st")+`"}`,
		`{"inlineData":{"mimeType":"image/png","data":"iVBORw0KGgoAAAANSUhEUg=="},"thoughtSignature":"`+b64("si")+`"}`)
	n := newNative(t, geminiJSON(reply), geminiJSON(geminiOK))
	cfg := geminiCfg("gemini-nano-banana-2.1", "", false)
	cfg.Origin = "ch-1/gemini-nano-banana-2.1"
	got, err := call(t, n.attempt(domain.FormatGoogle, cfg), false, hi())
	if err != nil {
		t.Fatal(err)
	}
	flat := storedAgain(t, &schema.Message{Role: got.Role, Content: got.Content, Extra: got.Extra})
	if _, err := call(t, n.attempt(domain.FormatGoogle, cfg), false, append(hi(), flat, schema.UserMessage("bluer"))); err != nil {
		t.Fatal(err)
	}
	parts := modelTurns(t, n, 1)[0]
	if len(parts) != 1 || parts[0]["text"] != "T" || parts[0]["thoughtSignature"] != b64("si") {
		t.Fatalf("flattened %v", parts)
	}
	if !bytes.Contains(n.requests()[1].Raw, []byte(`"thoughtSignature":"`+b64("si")+`"`)) {
		t.Fatalf("raw %s", n.requests()[1].Raw)
	}
	kept := &schema.Message{Role: got.Role, AssistantGenMultiContent: got.AssistantGenMultiContent, Extra: got.Extra}
	if _, err := call(t, n.attempt(domain.FormatGoogle, cfg), false, append(hi(), kept, schema.UserMessage("bluer"))); err != nil {
		t.Fatal(err)
	}
	parts = modelTurns(t, n, 2)[0]
	if len(parts) != 2 || parts[0]["text"] != "T" || parts[0]["thoughtSignature"] != b64("st") ||
		parts[1]["inlineData"] == nil || parts[1]["thoughtSignature"] != b64("si") {
		t.Fatalf("kept as parts %v", parts)
	}
}

// The first call of each reply carries the placeholder signature when it has
// none of its own to send (missing or empty); later parallel calls keep
// whatever signature they have (or omit thoughtSignature), and a first call
// with its own signature keeps it.
func TestGeminiPlaceholderSignature(t *testing.T) {
	t.Parallel()
	const origin = "ch-1/gemini-3.8-flash"
	mine := func(m *schema.Message) *schema.Message {
		if m.Extra == nil {
			m.Extra = map[string]any{}
		}
		m.Extra["mochy.origin"] = origin
		return m
	}
	for _, tt := range []struct {
		name  string
		reply *schema.Message
		want  []string // each call's wire signature, "" means key omitted
	}{
		{"stored without its signature", mine(&schema.Message{Role: schema.Assistant, ToolCalls: []schema.ToolCall{readCall("c1", `{}`)}}),
			[]string{skipSignature}},
		{"stored with an empty signature", mine(&schema.Message{Role: schema.Assistant, Extra: map[string]any{
			"gemini_call_signatures": map[string][]byte{"c1": {}}}, ToolCalls: []schema.ToolCall{readCall("c1", `{}`)}}),
			[]string{skipSignature}},
		{"parallel, none signed", mine(&schema.Message{Role: schema.Assistant,
			ToolCalls: []schema.ToolCall{readCall("c1", `{}`), readCall("c2", `{}`)}}), []string{skipSignature, ""}},
		{"parallel, the first signed", mine(&schema.Message{Role: schema.Assistant, Extra: map[string]any{
			"gemini_call_signatures": map[string][]byte{"c1": []byte("s")}},
			ToolCalls: []schema.ToolCall{readCall("c1", `{}`), readCall("c2", `{}`)}}), []string{b64("s"), ""}},
		{"parallel, only the second signed", mine(&schema.Message{Role: schema.Assistant, Extra: map[string]any{
			"gemini_call_signatures": map[string][]byte{"c2": []byte("s")}},
			ToolCalls: []schema.ToolCall{readCall("c1", `{}`), readCall("c2", `{}`)}}), []string{skipSignature, b64("s")}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			n := newNative(t, geminiJSON(geminiOK))
			cfg := geminiCfg("gemini-3.8-flash", "", false)
			cfg.Origin = origin
			if _, err := call(t, n.attempt(domain.FormatGoogle, cfg), false, append(append(hi(), tt.reply),
				results(tt.reply, "A", "B")...)); err != nil {
				t.Fatal(err)
			}
			parts := modelTurns(t, n, 0)[0]
			if len(parts) != len(tt.want) {
				t.Fatalf("got %d parts, want %d: %s", len(parts), len(tt.want), n.requests()[0].Raw)
			}
			for i, want := range tt.want {
				got, has := parts[i]["thoughtSignature"]
				if want == "" {
					if has {
						t.Fatalf("call %d unexpectedly carries thoughtSignature %v: %s", i, got, n.requests()[0].Raw)
					}
					continue
				}
				if got != want {
					t.Fatalf("call %d signature %v, want %q: %s", i, got, want, n.requests()[0].Raw)
				}
			}
		})
	}
}

// Every step's first call carries a signature, and a reply sent back to the
// same origin and endpoint carries the exact same raw bytes in every later
// request, a turn later too, regardless of model name.
func TestGeminiPlaceholderOnEveryStepAndTurn(t *testing.T) {
	t.Parallel()
	rawModelTurns := func(t *testing.T, body []byte) []json.RawMessage {
		t.Helper()
		var req struct {
			Contents []json.RawMessage `json:"contents"`
		}
		if err := json.Unmarshal(body, &req); err != nil {
			t.Fatal(err)
		}
		var out []json.RawMessage
		for _, c := range req.Contents {
			var role struct {
				Role string `json:"role"`
			}
			if err := json.Unmarshal(c, &role); err != nil {
				t.Fatal(err)
			}
			if role.Role == "model" {
				out = append(out, c)
			}
		}
		return out
	}
	step := func(id string) []*schema.Message {
		reply := &schema.Message{Role: schema.Assistant, ToolCalls: []schema.ToolCall{readCall(id, `{"p":"`+id+`"}`)}}
		return append([]*schema.Message{reply}, results(reply, "R"+id)...)
	}
	history := append(append(hi(), step("a")...), step("b")...)
	for _, model := range []string{"gemini-3.8-flash", "gemini-2.5-flash", "gemini-flash-latest", "claude-opus-5-5"} {
		n := newNative(t, geminiJSON(geminiOK))
		cfg := app.ModelConfig{Upstream: model}
		if _, err := call(t, n.attempt(domain.FormatGoogle, cfg), false, history); err != nil {
			t.Fatal(err)
		}
		later := append(append(append([]*schema.Message(nil), history...), schema.AssistantMessage("done", nil)),
			schema.UserMessage("again"))
		if _, err := call(t, n.attempt(domain.FormatGoogle, cfg), false, later); err != nil {
			t.Fatal(err)
		}
		first := modelTurns(t, n, 0)
		firstRaw, secondRaw := rawModelTurns(t, n.requests()[0].Raw), rawModelTurns(t, n.requests()[1].Raw)
		for i := range 2 {
			if first[i][0]["thoughtSignature"] != skipSignature {
				t.Fatalf("%s: step %d %v", model, i, first[i])
			}
			if !bytes.Equal(firstRaw[i], secondRaw[i]) {
				t.Fatalf("%s: step %d changed in a later turn: %s, %s", model, i, firstRaw[i], secondRaw[i])
			}
		}
		if !bytes.Contains(n.requests()[0].Raw, []byte(`"thoughtSignature":"`+skipSignature+`"`)) {
			t.Fatalf("%s: raw %s", model, n.requests()[0].Raw)
		}
	}
}

// The placeholder goes only into the request: the reply's Extra and call
// signature map are left as the caller gave them, its text part carries no
// signature, and the body reads back into genai's own types with the
// placeholder's bytes and the real signature's as they were.
func TestGeminiPlaceholderLeavesTheReplyAlone(t *testing.T) {
	t.Parallel()
	const origin = "ch-1/gemini-3.8-flash"
	reply := &schema.Message{Role: schema.Assistant, Content: "text",
		Extra:     map[string]any{"mochy.origin": origin, "gemini_call_signatures": map[string][]byte{"c2": []byte("s")}},
		ToolCalls: []schema.ToolCall{readCall("c1", `{}`), readCall("c2", `{}`)}}
	n := newNative(t, geminiJSON(geminiOK))
	cfg := geminiCfg("gemini-3.8-flash", "", false)
	cfg.Origin = origin
	if _, err := call(t, n.attempt(domain.FormatGoogle, cfg), false, append(append(hi(), reply), results(reply, "A", "B")...)); err != nil {
		t.Fatal(err)
	}
	gotSigs, ok := reply.Extra["gemini_call_signatures"].(map[string][]byte)
	if len(reply.Extra) != 2 || reply.Extra["mochy.origin"] != origin || !ok || len(gotSigs) != 1 || string(gotSigs["c2"]) != "s" {
		t.Fatalf("the reply's Extra changed: %v", reply.Extra)
	}
	var body struct {
		Contents []struct {
			Parts []struct {
				Text             string `json:"text"`
				ThoughtSignature []byte `json:"thoughtSignature"`
			} `json:"parts"`
		} `json:"contents"`
	}
	if err := json.Unmarshal(n.requests()[0].Raw, &body); err != nil {
		t.Fatal(err)
	}
	parts := body.Contents[1].Parts
	if len(parts) != 3 || parts[0].Text != "text" || parts[0].ThoughtSignature != nil ||
		string(parts[1].ThoughtSignature) != "skip_thought_signature_validator" || string(parts[2].ThoughtSignature) != "s" {
		t.Fatalf("model content %s", n.requests()[0].Raw)
	}
}

// Multi-part AssistantGenMultiContent plaintext reasoning (from another channel
// without part signatures) is preserved as a leading thought part.
func TestGeminiMultiPartPlaintextReasoningPreserved(t *testing.T) {
	t.Parallel()
	reply := &schema.Message{
		Role: schema.Assistant,
		AssistantGenMultiContent: []schema.MessageOutputPart{
			{Type: schema.ChatMessagePartTypeReasoning, Reasoning: &schema.MessageOutputReasoning{Text: "first step"}},
			{Type: schema.ChatMessagePartTypeReasoning, Reasoning: &schema.MessageOutputReasoning{Text: "second step"}},
			{Type: schema.ChatMessagePartTypeText, Text: "answer"},
		},
	}
	n := newNative(t, geminiJSON(geminiOK))
	cfg := geminiCfg("gemini-3.8-flash", "", false)
	cfg.Origin = "ch-1/gemini-3.8-flash"
	if _, err := call(t, n.attempt(domain.FormatGoogle, cfg), false, []*schema.Message{schema.UserMessage("q"), reply, schema.UserMessage("next")}); err != nil {
		t.Fatal(err)
	}
	parts := modelTurns(t, n, 0)[0]
	if len(parts) != 2 || parts[0]["thought"] != true || parts[0]["text"] != "first step\n\nsecond step" || parts[1]["text"] != "answer" {
		t.Fatalf("multi-part reasoning not preserved: %v", parts)
	}
}

// Responses and Claude interleaved [text, call, text, call] replies switched
// to Gemini keep alternating text and functionCall parts, dropping foreign
// thinking/encrypted state and signing only the first functionCall with the
// placeholder signature.
func TestGeminiPreservesInterleavedOrderFromResponsesAndClaude(t *testing.T) {
	t.Parallel()
	r1 := `{"type":"reasoning","id":"rs_1","summary":[{"type":"summary_text","text":"think"}],"encrypted_content":"ENC"}`
	m1 := `{"type":"message","id":"msg_1","status":"completed","role":"assistant","phase":"commentary","content":[{"type":"output_text","text":"checking","annotations":[]}]}`
	fc1 := `{"type":"function_call","id":"fc_1","call_id":"call_r1","name":"Read","arguments":"{\"p\":\"a\"}","status":"completed"}`
	m2 := `{"type":"message","id":"msg_2","status":"completed","role":"assistant","phase":"commentary","content":[{"type":"output_text","text":"retrying","annotations":[]}]}`
	fc2 := `{"type":"function_call","id":"fc_2","call_id":"call_r2","name":"Read","arguments":"{\"p\":\"b\"}","status":"completed"}`
	respUp := newNative(t, respEvents(respDone(r1+","+m1+","+fc1+","+m2+","+fc2)))
	respMsg, err := call(t, respUp.attempt(domain.FormatOpenAIResponses, app.ModelConfig{Origin: "ch-r/gpt"}), true, hi())
	if err != nil {
		t.Fatal(err)
	}

	interleaved := claudeEvents(claudeStart,
		`{"type":"content_block_start","index":0,"content_block":{"type":"thinking","thinking":"p1","signature":"s1"}}`,
		`{"type":"content_block_start","index":1,"content_block":{"type":"text","text":"step 1"}}`,
		`{"type":"content_block_start","index":2,"content_block":{"type":"tool_use","id":"c1","name":"Read","input":{"p":"c"}}}`,
		`{"type":"content_block_start","index":3,"content_block":{"type":"thinking","thinking":"p2","signature":"s2"}}`,
		`{"type":"content_block_start","index":4,"content_block":{"type":"text","text":"step 2"}}`,
		`{"type":"content_block_start","index":5,"content_block":{"type":"tool_use","id":"c2","name":"Read","input":{"p":"d"}}}`,
		`{"type":"message_delta","delta":{"stop_reason":"tool_use"},"usage":{"output_tokens":9}}`,
		`{"type":"message_stop"}`)
	claudeCfgA := claudeCfg("claude-opus-5-5", "", false)
	claudeCfgA.Origin = "ch-c/claude-opus-5-5"
	claudeUp := newNative(t, interleaved)
	claudeMsg, err := call(t, claudeUp.attempt(domain.FormatAnthropic, claudeCfgA), true, hi())
	if err != nil {
		t.Fatal(err)
	}

	gCfg := geminiCfg("gemini-3.8-flash", "", false)
	gCfg.Origin = "ch-g/gemini-3.8-flash"
	for _, tc := range []struct {
		name    string
		reply   *schema.Message
		thought string
		t1      string
		t2      string
	}{
		{"responses", storedAgain(t, respMsg), "think", "checking", "retrying"},
		{"claude", storedAgain(t, claudeMsg), "p1\n\np2", "step 1", "step 2"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			n := newNative(t, geminiJSON(geminiOK))
			hist := append(append(hi(), tc.reply), results(tc.reply, "A", "B")...)
			if _, err := call(t, n.attempt(domain.FormatGoogle, gCfg), false, hist); err != nil {
				t.Fatal(err)
			}
			parts := modelTurns(t, n, 0)[0]
			if len(parts) != 5 ||
				parts[0]["text"] != tc.thought || parts[0]["thought"] != true ||
				parts[1]["text"] != tc.t1 || parts[1]["thought"] != nil ||
				parts[2]["functionCall"] == nil || parts[2]["thoughtSignature"] != skipSignature ||
				parts[3]["text"] != tc.t2 || parts[3]["thought"] != nil ||
				parts[4]["functionCall"] == nil || parts[4]["thoughtSignature"] != nil {
				t.Fatalf("gemini interleaved parts = %v", parts)
			}
			raw := string(n.requests()[0].Raw)
			if strings.Contains(raw, "ENC") || strings.Contains(raw, "s1") || strings.Contains(raw, "s2") {
				t.Fatalf("foreign private state leaked to gemini: %s", raw)
			}
		})
	}
}
