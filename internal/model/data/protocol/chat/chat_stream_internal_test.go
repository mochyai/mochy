package chat

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/cloudwego/eino/schema"

	"github.com/mochyai/mochy/internal/model/app"
	"github.com/mochyai/mochy/internal/model/data/protocol/codec"
)

var errChatInterrupted = errors.New("interrupted")

// chatRun feeds events to a Chat Completions stream as the pump does and
// joins what it sent; a clean end without a whole reply is an interruption.
func chatRun(t *testing.T, openRouter bool, events ...string) (*schema.Message, error) {
	t.Helper()
	var got []*schema.Message
	s := &chatStream{emit: func(m *schema.Message) { got = append(got, m) }, dialect: chatDialect{row: "chat", openRouter: openRouter}}
	ended := false
	for _, e := range events {
		end, err := s.handle([]byte(e))
		if err != nil {
			out, _ := schema.ConcatMessages(got)
			return out, err
		}
		if end {
			ended = true
			break
		}
	}
	if !ended && !s.eof() {
		out, _ := schema.ConcatMessages(got)
		return out, errChatInterrupted
	}
	if len(got) == 0 {
		return &schema.Message{}, nil
	}
	out, err := schema.ConcatMessages(got)
	if err != nil {
		t.Fatal(err)
	}
	return out, nil
}

func delta(d string) string { return `{"id":"r1","choices":[{"index":0,"delta":` + d + `}]}` }

func finished(reason string) string {
	return `{"id":"r1","choices":[{"index":0,"delta":{},"finish_reason":"` + reason + `"}]}`
}

const chatUsageChunk = `{"id":"r1","choices":[],"usage":{"prompt_tokens":5,"completion_tokens":2,"total_tokens":7}}`

// Every chunk is read to the end of the stream: content after the finish
// reason is the reply's too, and the last finish reason given wins.
func TestChatStreamReadsToTheEnd(t *testing.T) {
	t.Parallel()
	out, err := chatRun(t, false, delta(`{"role":"assistant","content":"a"}`), finished("stop"),
		delta(`{"content":"b"}`), finished("length"), chatUsageChunk, "[DONE]")
	if err != nil {
		t.Fatal(err)
	}
	if out.Content != "ab" || out.ResponseMeta.FinishReason != "length" || out.ResponseMeta.Usage.TotalTokens != 7 {
		t.Fatalf("content %q meta %+v", out.Content, out.ResponseMeta)
	}
	if out.Extra[codec.ExtraRequestID] != "r1" {
		t.Fatalf("extra %v", out.Extra)
	}
}

// The reply is whole at [DONE], or at a clean end after its finish
// reason; with neither the stream was cut off.
func TestChatStreamWholeness(t *testing.T) {
	t.Parallel()
	if out, err := chatRun(t, false, delta(`{"content":"ok"}`), "[DONE]"); err != nil || out.Content != "ok" {
		t.Fatalf("[DONE] alone: %v, %v", out, err)
	}
	if out, err := chatRun(t, false, delta(`{"content":"ok"}`), finished("stop")); err != nil || out.ResponseMeta.FinishReason != "stop" {
		t.Fatalf("finish then EOF: %v, %v", out, err)
	}
	if _, err := chatRun(t, false, delta(`{"content":"half"}`)); !errors.Is(err, errChatInterrupted) {
		t.Fatalf("cut off: %v", err)
	}
	if _, err := chatRun(t, false, chatUsageChunk); !errors.Is(err, errChatInterrupted) {
		t.Fatalf("usage only: %v", err)
	}
	if out, err := chatRun(t, false, delta(`{"content":"ok"}`), "  [DONE]  "); err != nil || out.Content != "ok" {
		t.Fatalf("[DONE] with white space: %v, %v", out, err)
	}
}

// An error in place of a chunk, an object or a string, or a finish reason
// of error, fails the call with its data; a null error is none. A chunk's
// usage is sent before its error, so what it billed is settled.
func TestChatStreamErrors(t *testing.T) {
	t.Parallel()
	if out, err := chatRun(t, false, `{"error":null,"choices":[{"index":0,"delta":{"content":"ok"}}]}`, "[DONE]"); err != nil || out.Content != "ok" {
		t.Fatalf("null error: %v, %v", out, err)
	}
	if out, err := chatRun(t, false, `{"choices":[{"index":0,"delta":{"content":"ok"}}],"error":null}`, "[DONE]"); err != nil || out.Content != "ok" {
		t.Fatalf("null error after choices: %v, %v", out, err)
	}
	for _, e := range []string{`{"error":{"code":"context_length_exceeded","message":"too long"}}`, `{"error":"rate limited"}`,
		`{"id":"r1","choices":[{"index":0,"delta":{"content":"x"},"finish_reason":"error"}],"error":{"code":502,"message":"provider down"}}`,
		`{"id":"r1","choices":[{"index":0,"delta":{},"finish_reason":"error"}]}`} {
		if _, err := chatRun(t, false, delta(`{"content":"a"}`), e); err == nil || !strings.Contains(err.Error(), strings.TrimPrefix(e[:12], `{"`)) {
			t.Fatalf("%s: err = %v", e, err)
		}
	}
	out, err := chatRun(t, false, `{"choices":[],"usage":{"prompt_tokens":9,"completion_tokens":4,"total_tokens":13},"error":{"message":"boom"}}`)
	if err == nil || out == nil || out.ResponseMeta == nil || out.ResponseMeta.Usage.TotalTokens != 13 {
		t.Fatalf("usage beside an error: out %+v, err %v", out, err)
	}
}

// Tool call pieces go as they come, with their index when they carry one:
// the concatenation joins a call by its index, and a call without one
// stays apart, as before.
func TestChatStreamToolCalls(t *testing.T) {
	t.Parallel()
	out, err := chatRun(t, false,
		delta(`{"tool_calls":[{"index":0,"id":"c1","type":"function","function":{"name":"read","arguments":"{\"p\":"}}]}`),
		delta(`{"tool_calls":[{"index":0,"function":{"arguments":"1}"}}]}`),
		delta(`{"tool_calls":[{"index":5,"id":"c2","type":"function","function":{"arguments":"{}"}}]}`),
		delta(`{"tool_calls":[{"index":5,"function":{"name":"write"}}]}`), finished("tool_calls"), "[DONE]")
	if err != nil {
		t.Fatal(err)
	}
	if len(out.ToolCalls) != 2 {
		t.Fatalf("calls %+v", out.ToolCalls)
	}
	a, b := out.ToolCalls[0], out.ToolCalls[1]
	if a.ID != "c1" || a.Function.Name != "read" || a.Function.Arguments != `{"p":1}` || *a.Index != 0 ||
		b.ID != "c2" || b.Function.Name != "write" || b.Function.Arguments != "{}" || *b.Index != 5 {
		t.Fatalf("calls %+v %+v", a, b)
	}
	out, err = chatRun(t, false, delta(`{"tool_calls":[{"id":"c1","type":"function","function":{"name":"a","arguments":"{}"}}]}`),
		delta(`{"tool_calls":[{"id":"c2","type":"function","function":{"name":"b","arguments":"{}"}}]}`), "[DONE]")
	if err != nil || len(out.ToolCalls) != 2 || out.ToolCalls[0].Index != nil {
		t.Fatalf("calls without an index: %+v, %v", out.ToolCalls, err)
	}
}

// Content is read by its shape: missing, null, a string or a list of text
// parts; any other shape fails the reply. A refusal is text, after it.
func TestChatStreamContentShapes(t *testing.T) {
	t.Parallel()
	out, err := chatRun(t, false, delta(`{"role":"assistant"}`), delta(`{"content":null}`),
		delta(`{"content":[{"type":"text","text":"a"},{"type":"image_url"},{"type":"text","text":"b"}]}`),
		delta(`{"content":"c","refusal":"no"}`), "[DONE]")
	if err != nil || out.Content != "abcno" {
		t.Fatalf("content %q, %v", out.Content, err)
	}
	for _, c := range []string{`{"content":{"a":1}}`, `{"content":7}`} {
		if _, err := chatRun(t, false, delta(c), "[DONE]"); err == nil {
			t.Fatalf("%s passed", c)
		}
	}
}

// Reasoning text is reasoning_content, else reasoning, whichever is a
// non-empty string.
func TestChatStreamReasoning(t *testing.T) {
	t.Parallel()
	out, err := chatRun(t, false, delta(`{"reasoning_content":"","reasoning":"think"}`), delta(`{"reasoning_content":" more"}`), "[DONE]")
	if err != nil || out.ReasoningContent != "think more" {
		t.Fatalf("reasoning %q, %v", out.ReasoningContent, err)
	}
}

// The cached prompt is the standard field when it counts above zero, else
// DeepSeek's prompt_cache_hit_tokens, so a zero standard field written
// beside DeepSeek's count does not hide the hits.
func TestChatUsageCache(t *testing.T) {
	t.Parallel()
	for raw, want := range map[string]int{
		`{"prompt_tokens":10,"prompt_tokens_details":{"cached_tokens":4},"prompt_cache_hit_tokens":7}`:  4,
		`{"prompt_tokens":10,"prompt_tokens_details":{"cached_tokens":0},"prompt_cache_hit_tokens":7}`:  7,
		`{"prompt_tokens":10,"prompt_tokens_details":{"cached_tokens":-1},"prompt_cache_hit_tokens":7}`: 7,
		`{"prompt_tokens":10,"prompt_tokens_details":null,"prompt_cache_hit_tokens":7}`:                 7,
		`{"prompt_tokens":10,"prompt_tokens_details":{"cached_tokens":0},"prompt_cache_hit_tokens":0}`:  0,
		`{"prompt_tokens":10,"prompt_tokens_details":{"cached_tokens":0}}`:                              0,
		`{"prompt_tokens":10,"prompt_cache_hit_tokens":7}`:                                              7,
		`{"prompt_tokens":10}`: 0,
	} {
		out, err := chatRun(t, false, `{"choices":[],"usage":`+raw+`}`, "[DONE]")
		if err != nil || out.ResponseMeta.Usage.PromptTokenDetails.CachedTokens != want {
			t.Fatalf("%s: %+v, %v", raw, out.ResponseMeta, err)
		}
	}
	// A bad count is never passed over for the other field: a bad standard
	// field fails beside a good DeepSeek count, and a bad DeepSeek count
	// fails once the standard field says zero.
	for _, raw := range []string{
		`{"prompt_tokens":10,"prompt_tokens_details":{"cached_tokens":1.5},"prompt_cache_hit_tokens":7}`,
		`{"prompt_tokens":10,"prompt_tokens_details":{"cached_tokens":0},"prompt_cache_hit_tokens":1.5}`,
	} {
		if _, err := chatRun(t, false, `{"choices":[],"usage":`+raw+`}`, "[DONE]"); !errors.Is(err, codec.ErrUsageRange) {
			t.Fatalf("%s: %v", raw, err)
		}
	}
}

// The cache rule holds across a stream's usage reports as the attempt
// merges them: a later report that names DeepSeek's hits revises a first
// estimate of none, and a later report of the output alone keeps them.
func TestChatUsageCacheMerged(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name        string
		first, last string
		cached, out int
	}{
		{"hits named last", `{"prompt_tokens":100,"prompt_tokens_details":{"cached_tokens":0},"completion_tokens":1}`,
			`{"prompt_tokens":100,"prompt_tokens_details":{"cached_tokens":0},"prompt_cache_hit_tokens":80,"completion_tokens":5}`, 80, 5},
		{"output alone last", `{"prompt_tokens":100,"prompt_cache_hit_tokens":80,"completion_tokens":1}`,
			`{"prompt_tokens":0,"completion_tokens":5}`, 80, 5},
	} {
		var got schema.TokenUsage
		s := &chatStream{dialect: chatDialect{row: "chat"}, emit: func(m *schema.Message) {
			if m.ResponseMeta != nil {
				app.MergeUsage(&got, m.ResponseMeta.Usage)
			}
		}}
		for _, e := range []string{`{"choices":[],"usage":` + c.first + `}`, delta(`{"content":"x"}`), `{"choices":[],"usage":` + c.last + `}`} {
			if _, err := s.handle([]byte(e)); err != nil {
				t.Fatalf("%s: %v", c.name, err)
			}
		}
		if got.PromptTokens != 100 || got.PromptTokenDetails.CachedTokens != c.cached || got.CompletionTokens != c.out {
			t.Fatalf("%s: merged %+v", c.name, got)
		}
	}
}

// A count that cannot be billed fails the reply with the chunk it came in.
func TestChatUsageErrorQuotesChunk(t *testing.T) {
	t.Parallel()
	chunk := `{"choices":[],"usage":{"prompt_tokens":1.5}}`
	if _, err := chatRun(t, false, chunk); !errors.Is(err, codec.ErrUsageRange) || !strings.Contains(err.Error(), chunk) {
		t.Fatalf("bad count: %v", err)
	}
}

// OpenRouter's reasoning details are kept as the upstream sent them, every
// item whole and in order, wherever a chunk carries them. A reply whose
// data was replaced keeps none: invalid UTF-8 anywhere, or NUL in the
// details or in text history stores, in any chunk; an escaped backslash
// before u0000 is no NUL.
func TestOpenRouterStreamDetails(t *testing.T) {
	t.Parallel()
	out, err := chatRun(t, true,
		delta(`{"content":"","reasoning":null,"reasoning_details":[{"type":"reasoning.encrypted","data":"ENC","id":"r-1","index":0,"format":"x"}]}`),
		delta(`{"reasoning":"a","reasoning_details":[{"type":"reasoning.summary","summary":"part one","id":"s","future":9007199254740993}]}`),
		delta(`{"reasoning":"b","reasoning_details":[{"type":"reasoning.summary","summary":" two"}]}`), finished("stop"), "[DONE]")
	if err != nil {
		t.Fatal(err)
	}
	d, ok := out.Extra[codec.OpenRouterDetails].(json.RawMessage)
	want := `[{"type":"reasoning.encrypted","data":"ENC","id":"r-1","index":0,"format":"x"},` +
		`{"type":"reasoning.summary","summary":"part one","id":"s","future":9007199254740993},{"type":"reasoning.summary","summary":" two"}]`
	if !ok || string(d) != want {
		t.Fatalf("details %s", d)
	}
	out, err = chatRun(t, true, delta(`{"content":"a`+"\xff"+`","reasoning_details":[{"type":"reasoning.text","text":"t","signature":"s"}]}`), "[DONE]")
	if err != nil || out.Extra[codec.OpenRouterDetails] != nil {
		t.Fatalf("replaced data kept details: %v, %v", out.Extra, err)
	}
	out, err = chatRun(t, true, delta(`{"reasoning_details":[{"type":"reasoning.text","text":"a\u0000b"}]}`), "[DONE]")
	if err != nil || out.Extra[codec.OpenRouterDetails] != nil {
		t.Fatalf("NUL kept details: %v, %v", out.Extra, err)
	}
	signed := delta(`{"reasoning_details":[{"type":"reasoning.text","text":"t","signature":"s"}]}`)
	for _, first := range []string{delta(`{"content":"a\u0000b"}`), delta(`{"reasoning":"a\u0000b"}`),
		delta(`{"tool_calls":[{"index":0,"id":"c","type":"function","function":{"name":"f","arguments":"{\"a\":\"\u0000\"}"}}]}`)} {
		out, err = chatRun(t, true, first, signed, "[DONE]")
		if err != nil || out.Extra[codec.OpenRouterDetails] != nil {
			t.Fatalf("NUL in %s kept details: %v, %v", first, out.Extra, err)
		}
	}
	out, err = chatRun(t, true, delta(`{"content":"a\\u0000b"}`), signed, "[DONE]")
	if err != nil || out.Extra[codec.OpenRouterDetails] == nil || out.Content != `a\u0000b` {
		t.Fatalf("an escaped backslash lost details: %q %v, %v", out.Content, out.Extra, err)
	}
}

// OpenRouter's images are output parts of the image type history stores,
// sent in the chunk they come in, even one without text.
func TestOpenRouterStreamImages(t *testing.T) {
	t.Parallel()
	out, err := chatRun(t, true, delta(`{"content":"here"}`),
		delta(`{"content":"","images":[{"type":"image_url","image_url":{"url":"data:image/png;base64,QUJD"}}]}`),
		delta(`{"images":[{"type":"image_url","image_url":{"url":"https://img.example/a.png"}}]}`), "[DONE]")
	if err != nil {
		t.Fatal(err)
	}
	if out.Content != "here" || len(out.AssistantGenMultiContent) != 2 {
		t.Fatalf("content %q parts %+v", out.Content, out.AssistantGenMultiContent)
	}
	a, b := out.AssistantGenMultiContent[0], out.AssistantGenMultiContent[1]
	if a.Type != schema.ChatMessagePartTypeImageURL || a.Image.MIMEType != "image/png" || *a.Image.Base64Data != "QUJD" ||
		b.Type != schema.ChatMessagePartTypeImageURL || *b.Image.URL != "https://img.example/a.png" {
		t.Fatalf("parts %+v %+v", a, b)
	}
}

// A content part of a kind unknown here, whatever its fields hold, leaves
// the text parts beside it.
func TestChatContentUnknownPart(t *testing.T) {
	t.Parallel()
	out, err := chatRun(t, false, delta(`{"content":[{"type":"text","text":"A"},{"type":"future","text":{"x":1}},{"type":"text","text":"B"}]}`), "[DONE]")
	if err != nil || out.Content != "AB" {
		t.Fatalf("content %q, %v", out.Content, err)
	}
}

// A data URL is base64 data of its type, parameters aside; one without a
// type or data is kept as a URL.
func TestParseDataURL(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		url, mime, data string
		ok              bool
	}{
		{"data:image/png;base64,QUJD", "image/png", "QUJD", true},
		{"data:image/png;name=a.png;base64,QUJD", "image/png", "QUJD", true},
		{"data:;base64,QUJD", "", "", false},
		{"data:image/png;base64,", "", "", false},
		{"data:image/png,QUJD", "", "", false},
		{"https://img.example/a.png", "", "", false},
	} {
		mime, data, ok := parseDataURL(c.url)
		if mime != c.mime || data != c.data || ok != c.ok {
			t.Errorf("%s: %q %q %v", c.url, mime, data, ok)
		}
	}
}
