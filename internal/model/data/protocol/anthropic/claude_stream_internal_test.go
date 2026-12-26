package anthropic

import (
	"errors"
	"strings"
	"testing"

	"github.com/cloudwego/eino/schema"

	"github.com/mochyai/mochy/internal/model/app"
	"github.com/mochyai/mochy/internal/model/data/protocol/codec"
	"github.com/mochyai/mochy/internal/model/domain"
)

// claudeRun feeds events to a stream as the pump would: until one ends
// the reply or fails, then the body's end. It returns the joined reply,
// the error that ended it, and whether the reply was whole.
func claudeRun(t *testing.T, searching bool, events ...string) (*schema.Message, error, bool) {
	t.Helper()
	var chunks []*schema.Message
	s := newClaudeStream(func(m *schema.Message) { chunks = append(chunks, m) }, searching, "")
	var err error
	for _, e := range events {
		var end bool
		if end, err = s.handle([]byte(e)); end || err != nil {
			break
		}
	}
	if len(chunks) == 0 {
		return &schema.Message{}, err, s.whole()
	}
	out, cerr := schema.ConcatMessages(chunks)
	if cerr != nil {
		t.Fatalf("chunks do not join: %v", cerr)
	}
	return out, err, s.whole()
}

const (
	cStart    = `{"type":"message_start","message":{"id":"m","type":"message","role":"assistant","model":"c","content":[],"usage":{"input_tokens":5,"output_tokens":0}}}`
	cEnd      = `{"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"output_tokens":3}}`
	cToolsEnd = `{"type":"message_delta","delta":{"stop_reason":"tool_use"},"usage":{"output_tokens":3}}`
	cStop     = `{"type":"message_stop"}`
)

func cBlock(i, block string) string {
	return `{"type":"content_block_start","index":` + i + `,"content_block":` + block + `}`
}

func cDelta(i, delta string) string {
	return `{"type":"content_block_delta","index":` + i + `,"delta":` + delta + `}`
}

func cText(i, text string) string { return cDelta(i, `{"type":"text_delta","text":"`+text+`"}`) }

func cThink(i, text string) string {
	return cDelta(i, `{"type":"thinking_delta","thinking":"`+text+`"}`)
}

func cSig(i, sig string) string { return cDelta(i, `{"type":"signature_delta","signature":"`+sig+`"}`) }

func cArgs(i, args string) string {
	return cDelta(i, `{"type":"input_json_delta","partial_json":`+strings.ReplaceAll(`"`+strings.ReplaceAll(args, `"`, `\"`)+`"`, "\n", "")+`}`)
}

func cTool(i, id, input string) string {
	return cBlock(i, `{"type":"tool_use","id":"`+id+`","name":"get_weather","input":`+input+`}`)
}

const (
	cThinkingBlock = `{"type":"thinking","thinking":"","signature":""}`
	cTextBlock     = `{"type":"text","text":""}`
)

func TestClaudeStreamTextThinkingAndSignature(t *testing.T) {
	t.Parallel()
	out, err, whole := claudeRun(t, false, cStart, cBlock("0", cThinkingBlock), cThink("0", "let me "), cThink("0", "think"),
		cSig("0", "AAA"), cSig("0", "BBB"), cBlock("1", cTextBlock), cText("1", "o"), cText("1", "k"), cEnd, cStop)
	if err != nil || !whole {
		t.Fatalf("err=%v whole=%t", err, whole)
	}
	if out.Content != "ok" || out.ReasoningContent != "let me think" || out.Extra[claudeSignature] != "AAABBB" {
		t.Fatalf("reply %+v", out)
	}
	if _, ok := out.Extra[claudeBlocksKey]; ok {
		t.Fatal("the plain shape keeps its blocks too")
	}
	if out.ResponseMeta.FinishReason != "end_turn" || out.ResponseMeta.Usage.PromptTokens != 5 {
		t.Fatalf("meta %+v", out.ResponseMeta)
	}
}

// The first frame may hold the whole reply: its text, its tool input and
// a thinking signature, and its stop reason.
func TestClaudeStreamStartHoldsValues(t *testing.T) {
	t.Parallel()
	start := `{"type":"message_start","message":{"id":"m","type":"message","role":"assistant","model":"c",` +
		`"content":[{"type":"text","text":"prefill"},{"type":"tool_use","id":"t1","name":"get_weather","input":{"x":9007199254740993}}],` +
		`"stop_reason":"tool_use","usage":{"input_tokens":4,"output_tokens":9}}}`
	for _, tail := range [][]string{{cStop}, nil} {
		out, err, whole := claudeRun(t, false, append([]string{start}, tail...)...)
		if err != nil || !whole {
			t.Fatalf("err=%v whole=%t", err, whole)
		}
		if out.Content != "prefill" || len(out.ToolCalls) != 1 || out.ToolCalls[0].Function.Arguments != `{"x":9007199254740993}` ||
			out.ResponseMeta.FinishReason != "tool_use" || out.ResponseMeta.Usage.TotalTokens != 13 {
			t.Fatalf("reply %+v meta %+v", out, out.ResponseMeta)
		}
	}
	out, _, _ := claudeRun(t, false, cStart, cBlock("0", `{"type":"thinking","thinking":"a","signature":"seed"}`), cEnd)
	if out.ReasoningContent != "a" || out.Extra[claudeSignature] != "seed" {
		t.Fatalf("start values lost: %+v", out)
	}
}

// A call without parameters may repeat {} as its whole arguments; that is
// dropped, while {} inside real arguments is kept.
func TestClaudeStreamEmptyObjectArguments(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name   string
		events []string
		want   string
	}{
		{"start {} and a delta {}", []string{cTool("0", "t", "{}"), cArgs("0", "{}")}, ""},
		{"start {} and two deltas {}", []string{cTool("0", "t", "{}"), cArgs("0", "{}"), cArgs("0", "{}")}, ""},
		{"nested {} kept", []string{cTool("0", "t", "{}"), cArgs("0", `{"x":`), cArgs("0", "{}"), cArgs("0", "}")}, `{"x":{}}`},
		{"initial input kept", []string{cTool("0", "t", `{"city":"Paris"}`)}, `{"city":"Paris"}`},
		{"null input is none", []string{cTool("0", "t", "null"), cArgs("0", `{"a":1}`)}, `{"a":1}`},
	} {
		t.Run(tt.name, func(t *testing.T) {
			out, err, _ := claudeRun(t, false, append(append([]string{cStart}, tt.events...), cToolsEnd)...)
			if err != nil || len(out.ToolCalls) != 1 || out.ToolCalls[0].Function.Arguments != tt.want {
				t.Fatalf("err=%v calls=%+v", err, out.ToolCalls)
			}
		})
	}
}

// Each tool_use block is one call, its arguments by the block's index,
// however the deltas interleave; a repeated id is left to the run, which
// gives the second call its own.
func TestClaudeStreamCallsByBlock(t *testing.T) {
	t.Parallel()
	out, err, _ := claudeRun(t, false, cStart, cTool("4000000", "dup", "{}"), cTool("7", "dup", "{}"),
		cArgs("7", `{"b":`), cArgs("4000000", `{"a":1}`), cArgs("7", "2}"), cToolsEnd)
	if err != nil || len(out.ToolCalls) != 2 {
		t.Fatalf("err=%v calls=%+v", err, out.ToolCalls)
	}
	byIndex := map[int]string{}
	for _, c := range out.ToolCalls {
		byIndex[*c.Index] = c.Function.Arguments
	}
	if byIndex[0] != `{"a":1}` || byIndex[1] != `{"b":2}` {
		t.Fatalf("arguments %v", byIndex)
	}
}

// Deltas before their block's start open the block they imply; arguments
// for no known call and deltas of another kind are skipped, nothing leaks.
func TestClaudeStreamOrphanAndMismatchedDeltas(t *testing.T) {
	t.Parallel()
	out, err, whole := claudeRun(t, false, cStart, cText("0", "hi"), cThink("1", "hm"), cArgs("2", `{"x":1}`),
		cBlock("3", cTextBlock), cArgs("3", `{"y":1}`), cThink("3", "no"), cEnd)
	if err != nil || !whole || out.Content != "hi" || out.ReasoningContent != "hm" || len(out.ToolCalls) != 0 {
		t.Fatalf("err=%v reply %+v", err, out)
	}
}

// A block nobody asked for is skipped with all its deltas; its reply's
// thinking can no longer go back unchanged.
func TestClaudeStreamIgnoredBlocks(t *testing.T) {
	t.Parallel()
	out, err, _ := claudeRun(t, false, cStart, cBlock("0", cThinkingBlock), cThink("0", "a"), cSig("0", "s"),
		cBlock("1", `{"type":"server_tool_use","id":"s","name":"web_search","input":{}}`), cArgs("1", `{"q":"x"}`),
		cBlock("2", `{"type":"mystery","text":"leak"}`), cText("2", "leak"),
		cBlock("3", cTextBlock), cText("3", "answer"), cEnd)
	if err != nil || out.Content != "answer" || len(out.ToolCalls) != 0 {
		t.Fatalf("err=%v reply %+v", err, out)
	}
	if b, _ := out.Extra[claudeBlocksKey].(claudeBlocks); !b.Lost || out.Extra[claudeSignature] != nil {
		t.Fatalf("replay state %+v", out.Extra)
	}
	only, err, whole := claudeRun(t, false, cStart, cBlock("0", `{"type":"mystery"}`), cEnd)
	if err != nil || !whole || only.Content != "" || len(only.ToolCalls) != 0 {
		t.Fatalf("err=%v reply %+v", err, only)
	}
}

// Thinking blocks the plain shape cannot say keep their order: two
// signed blocks around calls, redacted thinking, a signed block with no
// text; text between them stays, empty text does not.
func TestClaudeStreamKeepsBlockOrder(t *testing.T) {
	t.Parallel()
	out, err, _ := claudeRun(t, false, cStart,
		cBlock("0", cThinkingBlock), cThink("0", "one"), cSig("0", "s1"),
		cTool("1", "t1", "{}"),
		cBlock("2", `{"type":"redacted_thinking","data":"enc"}`),
		cBlock("3", cTextBlock),
		cBlock("4", cThinkingBlock), cSig("4", "s2"),
		cBlock("5", cTextBlock), cText("5", "between"),
		cBlock("6", cThinkingBlock), cThink("6", "two"), cSig("6", "s3"),
		cTool("7", "t2", "{}"), cToolsEnd)
	if err != nil {
		t.Fatal(err)
	}
	if out.ReasoningContent != "one\n\ntwo" || out.Extra[claudeSignature] != nil {
		t.Fatalf("reasoning %q extra %+v", out.ReasoningContent, out.Extra)
	}
	b, _ := out.Extra[claudeBlocksKey].(claudeBlocks)
	got := []string{}
	for _, blk := range b.Blocks {
		s := blk.Type + ":" + blk.Text + blk.Signature + blk.Data
		if blk.Call != nil {
			s += string(rune('0' + *blk.Call))
		}
		got = append(got, s)
	}
	want := []string{"thinking:ones1", "tool_use:0", "redacted_thinking:enc", "thinking:s2", "text:between", "thinking:twos3", "tool_use:1"}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatalf("blocks %v, want %v", got, want)
	}
}

// What would change on the way back makes a reply that thought lose its
// thinking: no signature, redacted thinking without data, citations,
// bytes replaced, NUL, a block started twice.
func TestClaudeStreamLostThinking(t *testing.T) {
	t.Parallel()
	signed := []string{cBlock("0", cThinkingBlock), cThink("0", "a"), cSig("0", "s")}
	for _, tt := range []struct {
		name   string
		events []string
	}{
		{"unsigned", []string{cBlock("0", cThinkingBlock), cThink("0", "a")}},
		{"one of two unsigned", append(signed, cBlock("1", cThinkingBlock), cThink("1", "b"))},
		{"redacted without data", []string{cBlock("0", `{"type":"redacted_thinking","data":""}`)}},
		{"citations", append(signed, cBlock("1", `{"type":"text","text":"","citations":[{"type":"char_location","cited_text":"x"}]}`))},
		{"citations delta", append(signed, cBlock("1", cTextBlock), cDelta("1", `{"type":"citations_delta","citation":{}}`))},
		{"replaced bytes", append(signed, cBlock("1", cTextBlock), cText("1", "a\xffb"))},
		{"NUL", append(signed, cBlock("1", cTextBlock), cText("1", `a\u0000b`))},
		{"started twice", append(signed, cBlock("0", cThinkingBlock), cThink("0", "b"), cSig("0", "t"))},
		{"arguments for no call", append(signed, cArgs("1", `{"x":1}`))},
		{"delta of another kind", append(signed, cBlock("1", cTextBlock), cThink("1", "x"))},
		{"NUL in arguments", append(signed, cTool("1", "t", "{}"), cArgs("1", `{"a":"\u0000"}`))},
		{"redacted replaced by text", append([]string{cBlock("0", `{"type":"redacted_thinking","data":"enc"}`)},
			cBlock("0", cTextBlock), cText("0", "x"))},
		{"unknown delta on a thinking block", append(signed, cDelta("0", `{"type":"mystery_delta","x":1}`))},
	} {
		t.Run(tt.name, func(t *testing.T) {
			out, err, _ := claudeRun(t, false, append(append([]string{cStart}, tt.events...), cEnd)...)
			if err != nil {
				t.Fatal(err)
			}
			if b, _ := out.Extra[claudeBlocksKey].(claudeBlocks); !b.Lost || len(b.Blocks) != 0 || out.Extra[claudeSignature] != nil {
				t.Fatalf("replay state %+v", out.Extra)
			}
		})
	}
	// Calls whose indexes came out of order keep their order in the blocks.
	swapped, _, _ := claudeRun(t, false, cStart, cBlock("0", cThinkingBlock), cThink("0", "a"), cSig("0", "s"),
		cTool("7", "tb", "{}"), cTool("3", "ta", "{}"), cToolsEnd)
	b, _ := swapped.Extra[claudeBlocksKey].(claudeBlocks)
	if swapped.Extra[claudeSignature] != nil || len(b.Blocks) != 3 || *b.Blocks[1].Call != 1 || *b.Blocks[2].Call != 0 {
		t.Fatalf("out-of-order calls kept as %+v", swapped.Extra)
	}
	// A leading empty text does not hide the plain shape.
	lead, _, _ := claudeRun(t, false, cStart, cBlock("0", cTextBlock), cBlock("1", cThinkingBlock), cThink("1", "a"),
		cSig("1", "s"), cBlock("2", cTextBlock), cText("2", "ok"), cEnd)
	if lead.Extra[claudeSignature] != "s" {
		t.Fatalf("plain shape kept as %+v", lead.Extra)
	}
	plain, _, _ := claudeRun(t, false, cStart, cBlock("0", cTextBlock), cText("0", "no thought"), cEnd)
	if len(plain.Extra) != 0 {
		t.Fatalf("a reply without thinking keeps %+v", plain.Extra)
	}
}

// The reply is whole at its first stop reason; reading goes on for later
// usage and errors, and a clean end after it is no interruption.
func TestClaudeStreamEnd(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name    string
		events  []string
		whole   bool
		wantErr bool
	}{
		{"stop reason then stop", []string{cStart, cBlock("0", cTextBlock), cText("0", "x"), cEnd, cStop}, true, false},
		{"stop reason then end", []string{cStart, cBlock("0", cTextBlock), cText("0", "x"), cEnd}, true, false},
		{"empty stop reason then end", []string{cStart, `{"type":"message_delta","delta":{"stop_reason":null},"usage":{"output_tokens":1}}`}, false, false},
		{"stop without a stop reason", []string{cStart, cStop}, false, false},
		{"stop read past, then the stop reason", []string{cStart, cBlock("0", cTextBlock), cText("0", "x"), cStop, cEnd}, true, false},
		{"error after the stop reason", []string{cStart, cEnd, `{"type":"error","error":{"type":"overloaded_error","message":"Overloaded"}}`}, true, true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			_, err, whole := claudeRun(t, false, tt.events...)
			if whole != tt.whole || (err != nil) != tt.wantErr {
				t.Fatalf("whole=%t err=%v", whole, err)
			}
		})
	}
	// Blocks after the stop reason are not the reply's.
	late, _, _ := claudeRun(t, false, cStart, cBlock("0", cTextBlock), cText("0", "x"), cEnd,
		cBlock("1", cTextBlock), cText("1", "late"))
	if late.Content != "x" {
		t.Fatalf("content %q", late.Content)
	}
	// Usage after the stop reason still counts, a late start's too.
	for _, tt := range []struct {
		name      string
		events    []string
		wantIn    int
		wantOut   int
		wantTotal int
	}{
		{"late delta raises usage", []string{cStart, cEnd, `{"type":"message_delta","delta":{},"usage":{"input_tokens":7,"output_tokens":11}}`}, 7, 11, 18},
		{"late start raises usage", []string{cStart, cEnd, `{"type":"message_start","message":{"id":"m","type":"message","role":"assistant","model":"c","content":[{"type":"text","text":"late"}],"usage":{"input_tokens":7,"output_tokens":11}}}`}, 7, 11, 18},
		{"late delta revises output down", []string{cStart, `{"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"output_tokens":50}}`, `{"type":"message_delta","delta":{},"usage":{"output_tokens":20}}`}, 5, 20, 25},
	} {
		t.Run(tt.name, func(t *testing.T) {
			var chunks []*schema.Message
			s := newClaudeStream(func(m *schema.Message) { chunks = append(chunks, m) }, false, "")
			for _, e := range tt.events {
				if _, err := s.handle([]byte(e)); err != nil {
					t.Fatal(err)
				}
			}
			var u schema.TokenUsage
			text := ""
			for _, c := range chunks {
				text += c.Content
				if c.ResponseMeta != nil && c.ResponseMeta.Usage != nil {
					app.MergeUsage(&u, c.ResponseMeta.Usage)
				}
			}
			if u.PromptTokens != tt.wantIn || u.CompletionTokens != tt.wantOut || u.TotalTokens != tt.wantTotal || text != "" {
				t.Fatalf("usage %+v text %q", u, text)
			}
		})
	}
}

// An error event fails the call with its data whole, so the failure
// classes read it as they read the SDK's error: every documented type,
// and the shapes relays send.
func TestClaudeStreamErrorClasses(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		data string
		want domain.FailureClass
	}{
		{`{"type":"error","error":{"type":"overloaded_error","message":"Overloaded"}}`, domain.FailUnavailable},
		{`{"type":"error","error":{"type":"rate_limit_error","message":"slow down"}}`, domain.FailRateLimited},
		{`{"type":"error","error":{"type":"api_error","message":"Internal"}}`, domain.FailInterrupted},
		{`{"type":"error","error":{"type":"invalid_request_error","message":"prompt is too long: 300000 tokens > 200000 maximum"}}`, domain.FailContextOverflow},
		{`{"error":{"type":"overloaded_error","message":"Overloaded"}}`, domain.FailUnavailable},
		{`{"type":"error","error":{"type":"unavailable","message":"busy"}}`, domain.FailUnavailable},
		{`{"type":"error","error":{"type":"authentication_error","message":"invalid x-api-key"}}`, domain.FailAuth},
		{`{"type":"error","error":{"type":"permission_error","message":"no"}}`, domain.FailAuth},
		{`{"type":"error","error":{"type":"invalid_request_error","message":"bad"}}`, domain.FailInterrupted},
		{`{"error":{"code":"context_length_exceeded","message":"too long"}}`, domain.FailContextOverflow},
	} {
		_, err, _ := claudeRun(t, false, cStart, tt.data)
		if err == nil {
			t.Fatalf("%s: no error", tt.data)
		}
		if got := domain.ClassifyHTTP(200, "", []byte(err.Error()), false); got != tt.want {
			t.Fatalf("%s: class %s, want %s (%v)", tt.data, got, tt.want, err)
		}
	}
}

// The stream's error keeps the request's id, and an error key that is no
// object is no error.
func TestClaudeStreamErrorShape(t *testing.T) {
	t.Parallel()
	s := newClaudeStream(func(*schema.Message) {}, false, "req_7")
	if _, err := s.handle([]byte(`{"type":"error","error":{"type":"api_error","message":"x"}}`)); err == nil ||
		!strings.Contains(err.Error(), "req_7") {
		t.Fatalf("err = %v", err)
	}
	for _, d := range []string{`{"error":false}`, `{"error":""}`, `{"error":null}`} {
		if _, err, _ := claudeRun(t, false, cStart, d, cEnd); err != nil {
			t.Fatalf("%s: %v", d, err)
		}
	}
}

func TestClaudeStreamHostileEvents(t *testing.T) {
	t.Parallel()
	big := strings.Repeat("a", 20<<20)
	for _, tt := range []struct {
		name  string
		event string
		check func(t *testing.T, out *schema.Message, err error)
	}{
		{"empty heartbeat data", "  ", func(t *testing.T, out *schema.Message, err error) {
			if err != nil {
				t.Fatal(err)
			}
		}},
		{"not JSON", "not json", func(t *testing.T, _ *schema.Message, err error) {
			if err == nil || !strings.Contains(err.Error(), "not json") {
				t.Fatalf("err=%v", err)
			}
		}},
		{"long not JSON", strings.Repeat("界", 700), func(t *testing.T, _ *schema.Message, err error) {
			if err == nil || len(err.Error()) > 700 {
				t.Fatalf("err of %d bytes", len(err.Error()))
			}
		}},
		{"count written with an exponent", `{"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"output_tokens":1e2}}`,
			func(t *testing.T, _ *schema.Message, err error) {
				if err != nil {
					t.Fatal(err)
				}
			}},
		{"negative usage", `{"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"input_tokens":-5,"output_tokens":2}}`,
			func(t *testing.T, out *schema.Message, err error) {
				if err != nil || out.ResponseMeta.Usage.PromptTokens < 0 {
					t.Fatalf("err=%v meta %+v", err, out.ResponseMeta)
				}
			}},
		{"usage beyond the integer range", `{"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"input_tokens":9223372036854775808}}`,
			func(t *testing.T, _ *schema.Message, err error) {
				if !errors.Is(err, codec.ErrUsageRange) {
					t.Fatalf("err=%v", err)
				}
			}},
		{"usage sum beyond the range", `{"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"input_tokens":9223372036854775807,"cache_read_input_tokens":1}}`,
			func(t *testing.T, _ *schema.Message, err error) {
				if !errors.Is(err, codec.ErrUsageRange) {
					t.Fatalf("err=%v", err)
				}
			}},
		{"invalid UTF-8", cBlock("0", `{"type":"text","text":"a`+"\xff"+`b"}`), func(t *testing.T, out *schema.Message, err error) {
			if err != nil || out.Content != "a�b" {
				t.Fatalf("err=%v content %q", err, out.Content)
			}
		}},
		{"one 20 MiB event", cBlock("0", `{"type":"text","text":"`+big+`"}`), func(t *testing.T, out *schema.Message, err error) {
			if err != nil || len(out.Content) != len(big) {
				t.Fatalf("err=%v, %d bytes", err, len(out.Content))
			}
		}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			out, err, _ := claudeRun(t, false, cStart, tt.event, cEnd)
			tt.check(t, out, err)
		})
	}
}

// Search blocks count only when the request searched: then each result
// block's pages or error code is kept, in order, once at the end.
func TestClaudeStreamSearchBlocks(t *testing.T) {
	t.Parallel()
	events := []string{cStart,
		cBlock("0", `{"type":"server_tool_use","id":"s","name":"web_search","input":{}}`), cArgs("0", `{"query":"x"}`),
		cBlock("1", `{"type":"web_search_tool_result","tool_use_id":"s","content":[{"type":"web_search_result","title":"A","url":"https://a"}]}`),
		cBlock("2", `{"type":"web_search_tool_result","tool_use_id":"s","content":{"type":"web_search_tool_result_error","error_code":"unavailable"}}`),
		cBlock("3", cTextBlock), cText("3", "found"), cEnd}
	out, err, _ := claudeRun(t, true, events...)
	if err != nil || out.Content != "found" || len(out.ToolCalls) != 0 {
		t.Fatalf("err=%v reply %+v", err, out)
	}
	got, _ := out.Extra[claudeSearchKey].([]claudeSearchResult)
	if len(got) != 2 || len(got[0].Hits) != 1 || got[0].Hits[0].URL != "https://a" || got[1].ErrorCode != "unavailable" {
		t.Fatalf("search %+v", got)
	}
	unasked, _, _ := claudeRun(t, false, events...)
	if _, ok := unasked.Extra[claudeSearchKey]; ok {
		t.Fatal("a reply that did not search keeps search results")
	}
}

// A relay's error in place of an event, with no type, fails the call with
// its data whether the error is an object or a string; a null error is no
// error.
func TestClaudeStreamTypelessError(t *testing.T) {
	t.Parallel()
	for _, event := range []string{`{"error":{"type":"overloaded_error","message":"busy"}}`, `{"error":"busy"}`} {
		if _, err, _ := claudeRun(t, false, cStart, event, cEnd); err == nil || !strings.Contains(err.Error(), "busy") {
			t.Fatalf("%s: err = %v", event, err)
		}
	}
	if _, err, _ := claudeRun(t, false, cStart, `{"error":null}`, cEnd); err != nil {
		t.Fatalf("null error: %v", err)
	}
}
