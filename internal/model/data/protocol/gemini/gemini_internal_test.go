package gemini

import (
	"encoding/json"
	"testing"

	"github.com/mochyai/mochy/internal/llm"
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
	if img.Type != llm.ChatMessagePartTypeImageURL || *img.Image.Base64Data != "iVBORw0KGgoAAAANSUhEUg==" || string(c.partSigs[0]) != "sig" ||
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
