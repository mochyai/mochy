package protocol

import (
	"encoding/json"
	"testing"

	"github.com/cloudwego/eino/schema"
)

// A Nano Banana 2.1 reply: thought summary, a draft image, the final image
// (with signature) and its caption. The draft is base64 "draft"; the final image is a PNG header.
const thoughtImageReply = `{"candidates":[{"content":{"role":"model","parts":[
	{"text":"**Sketching**","thought":true},
	{"inlineData":{"mimeType":"image/png","data":"ZHJhZnQ="},"thought":true},
	{"inlineData":{"mimeType":"image/png","data":"iVBORw0KGgoAAAANSUhEUg=="},"thoughtSignature":"c2ln"},
	{"text":"Here is the painting."}]},"finishReason":"STOP"}],
	"usageMetadata":{"promptTokenCount":11,"candidatesTokenCount":1120,"thoughtsTokenCount":300,"totalTokenCount":1431}}`

// readWhole reads body as one whole reply's response object.
func readWhole(t *testing.T, body string) (geminiChunk, error) {
	t.Helper()
	var top geminiTop
	if err := json.Unmarshal([]byte(body), &top); err != nil {
		t.Fatal(err)
	}
	var calls int
	return readGeminiChunk([]byte(body), &top, &calls)
}

// Old TestDropThoughtImagesKeepsEverythingElse: a draft image, a thought
// with an image, is dropped with its signature; the thought text, the
// final image with its signature, the caption, the finish reason and the
// usage all stay.
func TestGeminiDraftImageDropped(t *testing.T) {
	t.Parallel()
	c, err := readWhole(t, thoughtImageReply)
	if err != nil {
		t.Fatal(err)
	}
	if c.reasoning != "**Sketching**" || c.content != "Here is the painting." || len(c.parts) != 2 {
		t.Fatalf("reasoning %q content %q parts %+v", c.reasoning, c.content, c.parts)
	}
	img := c.parts[0]
	if img.Type != schema.ChatMessagePartTypeImageURL || *img.Image.Base64Data != "iVBORw0KGgoAAAANSUhEUg==" || string(c.partSigs[0]) != "sig" ||
		c.partSigs[1] != nil {
		t.Fatalf("image %+v signatures %q", img, c.partSigs)
	}
	if c.finish != "STOP" || c.usage == nil || c.usage.TotalTokens != 1431 {
		t.Fatalf("finish %q usage %+v", c.finish, c.usage)
	}
}

// Old TestDropThoughtImagesLeavesOtherRepliesAlone: a reply without a
// draft keeps every part.
func TestGeminiRepliesWithoutDraftsKeepEveryPart(t *testing.T) {
	t.Parallel()
	c, err := readWhole(t, `{"candidates":[{"content":{"parts":[{"text":"hm","thought":true},{"text":"hi"}]}}]}`)
	if err != nil || c.reasoning != "hm" || c.content != "hi" || len(c.parts) != 1 {
		t.Fatalf("thought text: %+v %v", c, err)
	}
	c, err = readWhole(t, `{"candidates":[{"content":{"parts":[{"inlineData":{"mimeType":"image/png","data":"iVBORw0KGgoAAAANSUhEUg=="},"thoughtSignature":"c2ln"}]}}]}`)
	if err != nil || len(c.parts) != 1 || string(c.partSigs[0]) != "sig" {
		t.Fatalf("final image: %+v %v", c, err)
	}
	c, err = readWhole(t, `{"candidates":[{"content":{"parts":[{"inlineData":null,"thought":true,"text":"x"}]}}]}`)
	if err != nil || c.reasoning != "x" {
		t.Fatalf("a thought with null inline data is no draft: %+v %v", c, err)
	}
}

// Old TestImageModelCapabilitiesCoverCurrentAndLegacyIDs and
// TestUnknownModelDoesNotRequireNonStreamingMode (code:model#58's
// non-streaming half): matched exactly or as a lowercase substring.
func TestGenerateOnlyModels(t *testing.T) {
	t.Parallel()
	for _, id := range []string{"gemini-3-pro-image", "gemini-nano-banana-2.1", "gemini-3.1-flash-image",
		"gemini-3-pro-image-preview", "gemini-2.5-flash-image", "google/Gemini-3-Pro-Image"} {
		if !generateOnly(id) {
			t.Errorf("%s should require non-streaming mode", id)
		}
	}
	for _, id := range []string{"unknown-model", "gemini-3.8-flash", "gemini-4-argon"} {
		if generateOnly(id) {
			t.Errorf("%s should keep streaming", id)
		}
	}
}

// Old TestSplitResponseToChunks_PreservesExtra.
func TestSplitResponseToChunks_PreservesExtra(t *testing.T) {
	t.Parallel()
	chunks := splitResponseToChunks(&schema.Message{Role: schema.Assistant, Content: "hello",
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
	chunks := splitResponseToChunks(&schema.Message{Role: schema.Assistant, Content: "thinking...",
		ToolCalls: []schema.ToolCall{{ID: "call_1", Index: &idx, Function: schema.FunctionCall{Name: "get_weather", Arguments: `{"city":"SF"}`}}},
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
	chunks := splitResponseToChunks(&schema.Message{Role: schema.Assistant, Extra: map[string]any{"sig": "val"}})
	if len(chunks) != 1 || chunks[0].Extra["sig"] != "val" {
		t.Fatalf("chunks = %+v, want one frame with the Extra", chunks)
	}
}

// Old TestSplitResponseToChunks_NoExtra.
func TestSplitResponseToChunks_NoExtra(t *testing.T) {
	t.Parallel()
	for _, c := range splitResponseToChunks(&schema.Message{Role: schema.Assistant, Content: "hello"}) {
		if c.Extra != nil {
			t.Fatal("expected no Extra when response has none")
		}
	}
}

// Old TestSplitResponseToChunks_ReasoningContentSplit: paragraphs, then
// the content; the Extra on the last frame only.
func TestSplitResponseToChunks_ReasoningContentSplit(t *testing.T) {
	t.Parallel()
	chunks := splitResponseToChunks(&schema.Message{Role: schema.Assistant, ReasoningContent: "step one\n\nstep two",
		Content: "result", Extra: map[string]any{"sig": "val"}})
	if len(chunks) != 3 || chunks[0].ReasoningContent != "step one\n" || chunks[1].ReasoningContent != "step two\n" {
		t.Fatalf("chunks = %+v", chunks)
	}
	if chunks[2].Extra["sig"] != "val" || chunks[0].Extra != nil {
		t.Fatal("expected Extra on the last chunk only")
	}
	single := splitResponseToChunks(&schema.Message{Role: schema.Assistant, ReasoningContent: "a\nb"})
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
	parts := []schema.MessageOutputPart{
		{Type: schema.ChatMessagePartTypeText, Text: "a red circle"},
		{Type: schema.ChatMessagePartTypeImageURL, Image: &schema.MessageOutputImage{MessagePartCommon: schema.MessagePartCommon{URL: &url}}},
	}
	chunks := splitResponseToChunks(&schema.Message{Role: schema.Assistant, Content: "a red circle", AssistantGenMultiContent: parts})
	if len(chunks) != 1 || chunks[0].Content != "a red circle" || len(chunks[0].AssistantGenMultiContent) != 2 {
		t.Fatalf("chunks = %+v, want one frame with the text and both parts", chunks)
	}
	only := splitResponseToChunks(&schema.Message{Role: schema.Assistant, AssistantGenMultiContent: parts[1:]})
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
	meta := &schema.ResponseMeta{FinishReason: "STOP", Usage: &schema.TokenUsage{CompletionTokens: 7}}
	resp := &schema.Message{Role: schema.Assistant, ReasoningContent: "a\n\nb", Content: "answer",
		Extra: map[string]any{"gemini_thought_signature": []byte("sig")}, ResponseMeta: meta}
	chunks := simulatedChunks(resp)
	if chunks[0].Extra[untimedStreamKey] != true {
		t.Fatalf("first frame extra %v", chunks[0].Extra)
	}
	if _, ok := resp.Extra[untimedStreamKey]; ok {
		t.Fatal("the reply's own extra was modified")
	}
	for _, c := range chunks[1:] {
		if _, ok := c.Extra[untimedStreamKey]; ok {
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
	one := simulatedChunks(&schema.Message{Role: schema.Assistant, Content: "x", ResponseMeta: meta})
	if len(one) != 1 || one[0].ResponseMeta.FinishReason != "STOP" || one[0].ResponseMeta.Usage.CompletionTokens != 7 ||
		one[0].ResponseMeta == meta {
		t.Fatalf("one frame %+v", one[0].ResponseMeta)
	}
}
