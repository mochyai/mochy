package protocol_test

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/cloudwego/eino/schema"

	"github.com/mochyai/mochy/internal/model/app"
	"github.com/mochyai/mochy/internal/model/domain"
	"github.com/mochyai/mochy/internal/testkit/fakeoai"
)

// wireMessage is one element of the "messages" array as sent.
type wireMessage struct {
	Role       string          `json:"role"`
	Content    json.RawMessage `json:"content"`
	ToolCallID string          `json:"tool_call_id"`
}

type wirePart struct {
	Type     string `json:"type"`
	Text     string `json:"text"`
	ImageURL struct {
		URL string `json:"url"`
	} `json:"image_url"`
}

func sentMessages(t *testing.T, srv *fakeoai.Server) []wireMessage {
	t.Helper()
	reqs := srv.Requests()
	if len(reqs) != 1 {
		t.Fatalf("requests = %d", len(reqs))
	}
	var body struct {
		Messages []wireMessage `json:"messages"`
	}
	if err := json.Unmarshal(reqs[0].Body, &body); err != nil {
		t.Fatal(err)
	}
	return body.Messages
}

func parts(t *testing.T, m wireMessage) []wirePart {
	t.Helper()
	var ps []wirePart
	if err := json.Unmarshal(m.Content, &ps); err != nil {
		t.Fatalf("content %s is not parts: %v", m.Content, err)
	}
	return ps
}

func b64Image(data string) schema.MessageInputPart {
	return schema.MessageInputPart{Type: schema.ChatMessagePartTypeImageURL, Image: &schema.MessageInputImage{
		MessagePartCommon: schema.MessagePartCommon{Base64Data: &data, MIMEType: "image/png"}}}
}

// An openai-format channel, a DeepSeek model included, sends an inline
// image as image_url with its data URL, as the old system did.
func TestOpenAISendsImageAsDataURL(t *testing.T) {
	t.Parallel()
	srv := fakeoai.New(t, fakeoai.Text("red"))
	a := newAttempt(t, srv, newUpstream(srv), app.ModelConfig{Upstream: "deepseek-v4.1-flash"})
	in := []*schema.Message{{Role: schema.User, UserInputMultiContent: []schema.MessageInputPart{
		{Type: schema.ChatMessagePartTypeText, Text: "color?"}, b64Image("AAAA")}}}
	if _, err := a.client.Generate(context.Background(), in); err != nil {
		t.Fatal(err)
	}
	ps := parts(t, sentMessages(t, srv)[0])
	if len(ps) != 2 || ps[0].Text != "color?" || ps[1].Type != "image_url" ||
		ps[1].ImageURL.URL != "data:image/png;base64,AAAA" {
		t.Fatalf("parts = %+v", ps)
	}
}

// code:model#44: a deepseek-format channel goes through the Chat
// Completions client, so the image is sent, not refused.
func TestDeepSeekFormatSendsImage(t *testing.T) {
	t.Parallel()
	srv := fakeoai.New(t, fakeoai.Text("red"))
	a := newFormatAttempt(t, srv, newUpstream(srv), domain.FormatDeepSeek, app.ModelConfig{Upstream: "deepseek-v4.1-flash"})
	in := []*schema.Message{{Role: schema.User, UserInputMultiContent: []schema.MessageInputPart{
		{Type: schema.ChatMessagePartTypeText, Text: "color?"}, b64Image("AAAA")}}}
	if _, err := a.client.Generate(context.Background(), in); err != nil {
		t.Fatal(err)
	}
	ps := parts(t, sentMessages(t, srv)[0])
	if len(ps) != 2 || ps[1].Type != "image_url" || ps[1].ImageURL.URL != "data:image/png;base64,AAAA" {
		t.Fatalf("parts = %+v", ps)
	}
}

// Old internal/data/provider/tool_images.go: Chat Completions takes only
// text in a tool message, so the images of a run of tool results move to
// one user message after it, labelled with their call; the results keep
// their text and still follow their calls directly.
func TestOpenAIMovesToolImagesToUserMessage(t *testing.T) {
	t.Parallel()
	srv := fakeoai.New(t, fakeoai.Text("ok"))
	a := newAttempt(t, srv, newUpstream(srv), app.ModelConfig{})
	call := func(id string) schema.ToolCall {
		return schema.ToolCall{ID: id, Type: "function", Function: schema.FunctionCall{Name: "Read", Arguments: "{}"}}
	}
	text := func(s string) schema.MessageInputPart {
		return schema.MessageInputPart{Type: schema.ChatMessagePartTypeText, Text: s}
	}
	tool := func(id string, ps ...schema.MessageInputPart) *schema.Message {
		return &schema.Message{Role: schema.Tool, ToolCallID: id, ToolName: "Read", UserInputMultiContent: ps}
	}
	in := []*schema.Message{
		schema.UserMessage("look"),
		schema.AssistantMessage("", []schema.ToolCall{call("c1"), call("c2")}),
		tool("c1", text("Read image: /a.png"), b64Image("AAAA")),
		schema.ToolMessage("plain", "c2", schema.WithToolName("Read")),
	}
	if _, err := a.client.Generate(context.Background(), in); err != nil {
		t.Fatal(err)
	}
	ms := sentMessages(t, srv)
	if len(ms) != 5 {
		t.Fatalf("messages = %d: %+v", len(ms), ms)
	}
	var first string
	if err := json.Unmarshal(ms[2].Content, &first); err != nil || ms[2].Role != "tool" || first != "Read image: /a.png" {
		t.Fatalf("tool result = %s %s (%v)", ms[2].Role, ms[2].Content, err)
	}
	if ms[3].Role != "tool" || ms[3].ToolCallID != "c2" {
		t.Fatalf("second result = %+v", ms[3])
	}
	ps := parts(t, ms[4])
	if ms[4].Role != "user" || len(ps) != 2 || ps[0].Text != "[Image from tool result c1]" ||
		ps[1].ImageURL.URL != "data:image/png;base64,AAAA" {
		t.Fatalf("moved images = %s %+v", ms[4].Role, ps)
	}
	if len(in[2].UserInputMultiContent) != 2 {
		t.Fatal("input mutated")
	}
}
