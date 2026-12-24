package protocol_test

import (
	"context"
	"strings"
	"testing"

	"github.com/cloudwego/eino/schema"

	"github.com/mochyai/mochy/internal/model/app"
	"github.com/mochyai/mochy/internal/model/domain"
	"github.com/mochyai/mochy/internal/testkit/fakeoai"
)

const toolImageB64 = "iVBORw0KGgo="

// imageRead is a Read call whose result carries text and a PNG.
func imageRead() []*schema.Message {
	call := schema.ToolCall{ID: "call_1", Type: "function", Function: schema.FunctionCall{Name: "Read", Arguments: `{"file_path":"/tmp/shot.png"}`}}
	return []*schema.Message{
		schema.UserMessage("look"),
		schema.AssistantMessage("", []schema.ToolCall{call}),
		{Role: schema.Tool, ToolCallID: "call_1", ToolName: "Read", UserInputMultiContent: []schema.MessageInputPart{
			{Type: schema.ChatMessagePartTypeText, Text: "Read image: /tmp/shot.png (8x8, 69B)"}, b64Image(toolImageB64)}},
	}
}

func withRead(t *testing.T, a *attempt) *attempt {
	t.Helper()
	bound, err := a.client.WithTools([]*schema.ToolInfo{{Name: "Read", Desc: "read"}})
	if err != nil {
		t.Fatal(err)
	}
	a.client = bound
	return a
}

// Ports TestToolImageSupportByProtocol: every Chat Completions format moves
// tool result images to a user message, also after WithTools.
func TestChatFormatsMoveToolImages(t *testing.T) {
	t.Parallel()
	for _, f := range []domain.Format{domain.FormatOpenAI, domain.FormatDeepSeek, domain.FormatOllama, domain.FormatNewAPI, domain.FormatOpenRouter} {
		t.Run(string(f), func(t *testing.T) {
			srv := fakeoai.New(t, fakeoai.Text("ok"))
			a := withRead(t, newFormatAttempt(t, srv, newUpstream(srv), f, app.ModelConfig{Upstream: "some-model"}))
			if _, err := a.client.Generate(context.Background(), imageRead()); err != nil {
				t.Fatal(err)
			}
			ms := sentMessages(t, srv)
			if len(ms) != 4 || ms[2].Role != "tool" || ms[3].Role != "user" || !strings.Contains(string(ms[3].Content), toolImageB64) {
				t.Fatalf("messages %+v, want user, assistant, tool, user with the image", ms)
			}
		})
	}
}

// Ports TestClaudeSendsToolImageInsideToolResult: Anthropic keeps the image
// inside the tool_result as a base64 image block; no message is added.
func TestClaudeSendsToolImageInsideToolResult(t *testing.T) {
	t.Parallel()
	n := newNative(t, claudeText("ok"))
	a := withRead(t, n.attempt(domain.FormatAnthropic, claudeCfg("claude-opus-5-5", "", false)))
	if _, err := call(t, a, false, imageRead()); err != nil {
		t.Fatal(err)
	}
	sent, _ := n.requests()[0].Body["messages"].([]any)
	if len(sent) != 3 {
		t.Fatalf("%d messages, want no extra one: %s", len(sent), n.requests()[0].Raw)
	}
	blocks, _ := sent[2].(map[string]any)["content"].([]any)
	result, _ := blocks[0].(map[string]any)
	inner, _ := result["content"].([]any)
	if result["type"] != "tool_result" || len(inner) != 2 || inner[0].(map[string]any)["text"] != "Read image: /tmp/shot.png (8x8, 69B)" {
		t.Fatalf("tool_result %v", result)
	}
	img := inner[1].(map[string]any)
	src, _ := img["source"].(map[string]any)
	if img["type"] != "image" || src["type"] != "base64" || src["media_type"] != "image/png" || src["data"] != toolImageB64 {
		t.Fatalf("image block %v", img)
	}
}

// Ports TestGeminiSendsToolImageInsideFunctionResponse: Gemini puts the image
// in functionResponse.parts as inlineData and keeps the text; no content is
// added.
func TestGeminiSendsToolImageInsideFunctionResponse(t *testing.T) {
	t.Parallel()
	n := newNative(t, geminiJSON(geminiOK))
	a := withRead(t, n.attempt(domain.FormatGoogle, geminiCfg("gemini-3.8-flash", "", false)))
	if _, err := call(t, a, false, imageRead()); err != nil {
		t.Fatal(err)
	}
	contents, _ := n.requests()[0].Body["contents"].([]any)
	if len(contents) != 3 {
		t.Fatalf("%d contents, want no extra one: %s", len(contents), n.requests()[0].Raw)
	}
	ps, _ := contents[2].(map[string]any)["parts"].([]any)
	fr, _ := ps[0].(map[string]any)["functionResponse"].(map[string]any)
	frParts, _ := fr["parts"].([]any)
	if fr == nil || fr["name"] != "Read" || len(frParts) != 1 {
		t.Fatalf("functionResponse %v", fr)
	}
	inline, _ := frParts[0].(map[string]any)["inlineData"].(map[string]any)
	if inline["mimeType"] != "image/png" || inline["data"] != toolImageB64 {
		t.Fatalf("inlineData %v", inline)
	}
	if !strings.Contains(string(n.requests()[0].Raw), "Read image: /tmp/shot.png") {
		t.Fatalf("functionResponse lost the text: %s", n.requests()[0].Raw)
	}
}
