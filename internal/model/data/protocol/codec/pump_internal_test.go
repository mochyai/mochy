package codec

import (
	"io"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/llm"
)

// countingBody is an event stream that counts the events read from it.
type countingBody struct {
	r      io.Reader
	closed atomic.Bool
}

func (b *countingBody) Read(p []byte) (int, error) { return b.r.Read(p) }
func (b *countingBody) Close() error               { b.closed.Store(true); return nil }

// Once the reader has left, the pump sends nothing more and reads no
// further.
func TestPumpStopsWhenTheReaderLeaves(t *testing.T) {
	t.Parallel()
	body := &countingBody{r: strings.NewReader(strings.Repeat("data: x\n\n", 100))}
	sr, sw := llm.Pipe[*llm.Message](8)
	sr.Close()
	handled := 0
	pumpEvents(body, sw, "test", func(emit func(*llm.Message)) EventRow {
		return EventRow{Handle: func([]byte) (bool, error) {
			handled++
			emit(&llm.Message{Role: llm.Assistant, Content: "x"})
			return false, nil
		}}
	})
	if handled != 1 || !body.closed.Load() {
		t.Fatalf("handled %d events after the reader left, body closed %t", handled, body.closed.Load())
	}
}

// A producer that has filled the pipe and tries to emit again unblocks and
// closes the body once the consumer closes, without the consumer draining.
func TestPumpUnblocksProducerWhenReaderCloses(t *testing.T) {
	t.Parallel()
	body := &countingBody{r: strings.NewReader(strings.Repeat("data: x\n\n", 20))}
	sr, sw := llm.Pipe[*llm.Message](8)
	entered9 := make(chan struct{})
	done := make(chan struct{})
	var handled atomic.Int32
	go func() {
		defer close(done)
		pumpEvents(body, sw, "test", func(emit func(*llm.Message)) EventRow {
			return EventRow{Handle: func([]byte) (bool, error) {
				n := handled.Add(1)
				if n == 9 {
					close(entered9)
				}
				emit(&llm.Message{Role: llm.Assistant, Content: "x"})
				return false, nil
			}}
		})
	}()
	select {
	case <-entered9:
	case <-time.After(2 * time.Second):
		t.Fatal("pump did not fill pipe and reach 9th event")
	}
	sr.Close()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("pump remained blocked after consumer closed")
	}
	if handled.Load() != 9 || !body.closed.Load() {
		t.Fatalf("handled=%d body.closed=%t, want handled=9 closed=true", handled.Load(), body.closed.Load())
	}
}

// Old TestSplitResponseToChunks_PreservesExtra.
func TestSplitResponseToChunks_PreservesExtra(t *testing.T) {
	t.Parallel()
	chunks := splitResponseToChunks(&llm.Message{Role: llm.Assistant, Content: "hello",
		Extra: map[string]any{"gemini_thought_signature": []byte("sig123")}})
	if _, ok := chunks[len(chunks)-1].Extra["gemini_thought_signature"]; !ok {
		t.Fatal("expected gemini_thought_signature in last chunk Extra")
	}
}

// Old TestSplitResponseToChunks_PreservesToolCalls (commits-1#2): the
// calls are a frame of their own, the last, which carries the Extra.
func TestSplitResponseToChunks_PreservesToolCalls(t *testing.T) {
	t.Parallel()
	idx := 0
	chunks := splitResponseToChunks(&llm.Message{Role: llm.Assistant, Content: "thinking...",
		ToolCalls: []llm.ToolCall{{ID: "call_1", Index: &idx, Function: llm.FunctionCall{Name: "get_weather", Arguments: `{"city":"SF"}`}}},
		Extra:     map[string]any{"gemini_thought_signature": []byte("sig")}})
	last := chunks[len(chunks)-1]
	if len(chunks) != 2 || chunks[0].Content != "thinking..." || len(chunks[0].ToolCalls) != 0 {
		t.Fatalf("chunks = %+v", chunks)
	}
	if len(last.ToolCalls) == 0 || last.Extra == nil {
		t.Fatalf("last chunk %+v, want the calls and the Extra", last)
	}
}

// Old TestSplitResponseToChunks_EmptyResponse.
func TestSplitResponseToChunks_EmptyResponse(t *testing.T) {
	t.Parallel()
	chunks := splitResponseToChunks(&llm.Message{Role: llm.Assistant, Extra: map[string]any{"sig": "val"}})
	if len(chunks) != 1 || chunks[0].Extra["sig"] != "val" {
		t.Fatalf("chunks = %+v, want one frame with the Extra", chunks)
	}
}

// Old TestSplitResponseToChunks_NoExtra.
func TestSplitResponseToChunks_NoExtra(t *testing.T) {
	t.Parallel()
	for _, c := range splitResponseToChunks(&llm.Message{Role: llm.Assistant, Content: "hello"}) {
		if c.Extra != nil {
			t.Fatal("expected no Extra when response has none")
		}
	}
}

// Old TestSplitResponseToChunks_ReasoningContentSplit: paragraphs, then
// the content; the Extra on the last frame only.
func TestSplitResponseToChunks_ReasoningContentSplit(t *testing.T) {
	t.Parallel()
	chunks := splitResponseToChunks(&llm.Message{Role: llm.Assistant, ReasoningContent: "step one\n\nstep two",
		Content: "result", Extra: map[string]any{"sig": "val"}})
	if len(chunks) != 3 || chunks[0].ReasoningContent != "step one\n" || chunks[1].ReasoningContent != "step two\n" {
		t.Fatalf("chunks = %+v", chunks)
	}
	if chunks[2].Extra["sig"] != "val" || chunks[0].Extra != nil {
		t.Fatal("expected Extra on the last chunk only")
	}
	single := splitResponseToChunks(&llm.Message{Role: llm.Assistant, ReasoningContent: "a\nb"})
	if len(single) != 2 || single[0].ReasoningContent != "a\n" || single[1].ReasoningContent != "b\n" {
		t.Fatalf("one-paragraph reasoning by line: %+v", single)
	}
}

// Old TestSplitResponseToChunks_TextAndImageInOneFrame (code:model#57): an
// image reply carries its text twice (Content and a text part); split
// apart, the second frame had no Content and the text was sent again.
func TestSplitResponseToChunks_TextAndImageInOneFrame(t *testing.T) {
	t.Parallel()
	url := "https://x/i.png"
	parts := []llm.MessageOutputPart{
		{Type: llm.ChatMessagePartTypeText, Text: "a red circle"},
		{Type: llm.ChatMessagePartTypeImageURL, Image: &llm.MessageOutputImage{MessagePartCommon: llm.MessagePartCommon{URL: &url}}},
	}
	chunks := splitResponseToChunks(&llm.Message{Role: llm.Assistant, Content: "a red circle", AssistantGenMultiContent: parts})
	if len(chunks) != 1 || chunks[0].Content != "a red circle" || len(chunks[0].AssistantGenMultiContent) != 2 {
		t.Fatalf("chunks = %+v, want one frame with the text and both parts", chunks)
	}
	only := splitResponseToChunks(&llm.Message{Role: llm.Assistant, AssistantGenMultiContent: parts[1:]})
	if len(only) != 1 || only[0].Content != "" || len(only[0].AssistantGenMultiContent) != 1 {
		t.Fatalf("image-only chunks = %+v", only)
	}
}

// Old TestCreateSimulatedStreamReader_MarksUntimed: the first frame only is
// marked, without touching the reply it was cut from. The reply's usage
// rides the first frame, so a reader that stops early still reports what
// was billed, and its finish reason the last; the reply's own meta is not
// changed.
func TestSimulatedStreamMarksUntimed(t *testing.T) {
	t.Parallel()
	meta := &llm.ResponseMeta{FinishReason: "STOP", Usage: &llm.TokenUsage{CompletionTokens: 7}}
	resp := &llm.Message{Role: llm.Assistant, ReasoningContent: "a\n\nb", Content: "answer",
		Extra: map[string]any{"gemini_thought_signature": []byte("sig")}, ResponseMeta: meta}
	chunks := SimulatedChunks(resp)
	if chunks[0].Extra[UntimedStreamKey] != true {
		t.Fatalf("first frame extra %v", chunks[0].Extra)
	}
	if _, ok := resp.Extra[UntimedStreamKey]; ok {
		t.Fatal("the reply's own extra was modified")
	}
	for _, c := range chunks[1:] {
		if _, ok := c.Extra[UntimedStreamKey]; ok {
			t.Fatal("only the first frame carries the mark")
		}
	}
	first, last := chunks[0], chunks[len(chunks)-1]
	if first.ResponseMeta == nil || first.ResponseMeta.Usage.CompletionTokens != 7 || first.ResponseMeta.FinishReason != "" {
		t.Fatalf("first frame meta %+v", first.ResponseMeta)
	}
	if last.ResponseMeta == nil || last.ResponseMeta.FinishReason != "STOP" || last.ResponseMeta.Usage != nil ||
		last.Extra["gemini_thought_signature"] == nil {
		t.Fatalf("last frame %+v", last)
	}
	if resp.ResponseMeta != meta || meta.FinishReason != "STOP" || meta.Usage.CompletionTokens != 7 {
		t.Fatalf("the reply's meta changed: %+v", resp.ResponseMeta)
	}
	one := SimulatedChunks(&llm.Message{Role: llm.Assistant, Content: "x", ResponseMeta: meta})
	if len(one) != 1 || one[0].ResponseMeta.FinishReason != "STOP" || one[0].ResponseMeta.Usage.CompletionTokens != 7 ||
		one[0].ResponseMeta == meta {
		t.Fatalf("one frame %+v", one[0].ResponseMeta)
	}
}
