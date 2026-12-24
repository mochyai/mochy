package protocol_test

import (
	"fmt"
	"testing"

	"github.com/cloudwego/eino/schema"

	"github.com/mochyai/mochy/internal/model/app"
	"github.com/mochyai/mochy/internal/model/domain"
	"github.com/mochyai/mochy/internal/msg"
)

// committed is reply as the run loop stores it: one body (run/app/loop
// oneBody, which keeps the output parts and drops Content once they hold
// the text, putting the text in front only when they hold none), then
// through history and back.
func committed(t *testing.T, reply *schema.Message) *schema.Message {
	t.Helper()
	c := *reply
	if len(c.AssistantGenMultiContent) > 0 && c.Content != "" {
		hasText := false
		for _, p := range c.AssistantGenMultiContent {
			hasText = hasText || (p.Type == schema.ChatMessagePartTypeText && p.Text != "")
		}
		if !hasText {
			c.AssistantGenMultiContent = append([]schema.MessageOutputPart{
				{Type: schema.ChatMessagePartTypeText, Text: c.Content}}, c.AssistantGenMultiContent...)
		}
		c.Content = ""
	}
	// The loop stores an image's bytes as a blob first (storeMedia).
	c.AssistantGenMultiContent = append([]schema.MessageOutputPart(nil), c.AssistantGenMultiContent...)
	for i := range c.AssistantGenMultiContent {
		if img := c.AssistantGenMultiContent[i].Image; img != nil && img.Base64Data != nil {
			cp := *img
			cp.URL, cp.Base64Data = nil, nil
			c.AssistantGenMultiContent[i].Image = &cp
			msg.SetOutputBlobKey(&c.AssistantGenMultiContent[i], fmt.Sprintf("o/%d", i))
		}
	}
	return storedAgain(t, &c)
}

// sentModelTurn is the parts of the model turn of the n-th request.
func sentModelTurn(t *testing.T, n *native, i int) []map[string]any {
	t.Helper()
	contents, _ := n.requests()[i].Body["contents"].([]any)
	var parts []map[string]any
	for _, p := range contents[1].(map[string]any)["parts"].([]any) {
		parts = append(parts, p.(map[string]any))
	}
	return parts
}

// A Gemini text reply whose signature came on its text part, streamed or
// whole, is sent back with it after history stored it as the loop stores
// it: the client keeps that signature on the part, which history does not
// store.
func TestGeminiPartSignatureKeptThroughHistory(t *testing.T) {
	t.Parallel()
	const signed = `{"candidates":[{"content":{"role":"model","parts":[{"text":"hello","thoughtSignature":"dHh0"}]},"finishReason":"STOP"}]}`
	for _, stream := range []bool{true, false} {
		t.Run(fmt.Sprintf("stream=%t", stream), func(t *testing.T) {
			first := geminiJSON(signed)
			if stream {
				first = geminiSSE(`{"candidates":[{"content":{"role":"model","parts":[{"text":"hel"}]}}]}`,
					`{"candidates":[{"content":{"role":"model","parts":[{"text":"lo","thoughtSignature":"dHh0"}]},"finishReason":"STOP"}]}`)
			}
			n := newNative(t, first, geminiJSON(geminiOK))
			cfg := geminiCfg("gemini-3.8-flash", "", false)
			cfg.Origin = "ch-1/gemini-3.8-flash"
			reply, err := call(t, n.attempt(domain.FormatGoogle, cfg), stream, hi())
			if err != nil {
				t.Fatal(err)
			}
			back := committed(t, reply)
			if _, err := call(t, n.attempt(domain.FormatGoogle, cfg), false, append(hi(), back, schema.UserMessage("more"))); err != nil {
				t.Fatal(err)
			}
			parts := sentModelTurn(t, n, 1)
			check(t, parts[len(parts)-1], []field{{[]string{"text"}, "hello"}, {[]string{"thoughtSignature"}, "dHh0"}})
		})
	}
}

// A whole image reply signs its text and its image, each its own: both go
// back on their parts after history.
func TestGeminiImageReplyPartSignatures(t *testing.T) {
	t.Parallel()
	const reply = `{"candidates":[{"content":{"role":"model","parts":[
	{"text":"Here it is.","thoughtSignature":"YQ=="},
	{"inlineData":{"mimeType":"image/png","data":"iVBORw0KGgoAAAANSUhEUg=="},"thoughtSignature":"Yg=="}]},"finishReason":"STOP"}]}`
	n := newNative(t, geminiJSON(reply), geminiJSON(geminiOK))
	cfg := geminiCfg("gemini-nano-banana-2.1", "", false)
	cfg.Origin = "ch-1/gemini-nano-banana-2.1"
	got, err := call(t, n.attempt(domain.FormatGoogle, cfg), false, hi())
	if err != nil {
		t.Fatal(err)
	}
	back := committed(t, got)
	for i := range back.AssistantGenMultiContent {
		p := &back.AssistantGenMultiContent[i]
		if key, ok := msg.OutputBlobKey(*p); ok && p.Image != nil {
			u := "https://files.example/" + key
			img := *p.Image
			img.URL = &u
			p.Image = &img
			msg.ClearOutputBlobKey(p)
		}
	}
	if _, err := call(t, n.attempt(domain.FormatGoogle, cfg), false, append(hi(), back, schema.UserMessage("bluer"))); err != nil {
		t.Fatal(err)
	}
	parts := sentModelTurn(t, n, 1)
	if len(parts) != 2 {
		t.Fatalf("model turn parts %v", parts)
	}
	check(t, parts[0], []field{{[]string{"text"}, "Here it is."}, {[]string{"thoughtSignature"}, "YQ=="}})
	check(t, parts[1], []field{{[]string{"thoughtSignature"}, "Yg=="}})
}

// A streamed reply whose text part and a later empty chunk both carry a
// signature joins (eino cannot join two), keeping the text part's: the
// one the old system sent back, since the client sends a part's own
// signature and ignores the message's when the reply has parts.
func TestGeminiStreamTwoSignaturesJoin(t *testing.T) {
	t.Parallel()
	n := newNative(t, geminiSSE(
		`{"candidates":[{"content":{"role":"model","parts":[{"text":"hello","thoughtSignature":"Zmlyc3Q="}]}}]}`,
		`{"candidates":[{"content":{"role":"model","parts":[{"text":"","thoughtSignature":"bGFzdA=="}]},"finishReason":"STOP"}]}`))
	reply, err := call(t, n.attempt(domain.FormatGoogle, geminiCfg("gemini-3.8-flash", "", false)), true, hi())
	if err != nil {
		t.Fatal(err)
	}
	if sig, _ := reply.Extra["gemini_thought_signature"].([]byte); string(sig) != "first" {
		t.Fatalf("signature %q, extras %v", sig, reply.Extra)
	}
}

// OpenRouter's reasoning details survive history and are sent back on
// the reply they came with.
func TestOpenRouterReasoningDetailsKept(t *testing.T) {
	t.Parallel()
	const reply = `{"id":"gen-1","object":"chat.completion","model":"anthropic/claude-opus-5-5","choices":[{"index":0,` +
		`"message":{"role":"assistant","content":"ok","reasoning":"hm","reasoning_details":` +
		`[{"type":"reasoning.text","text":"hm","signature":"c2ln","format":"anthropic-claude-v1","index":0}]},` +
		`"finish_reason":"stop"}]}`
	n := newNative(t, wireReply{Type: "application/json", Body: reply}, wireReply{Type: "application/json", Body: reply})
	cfg := app.ModelConfig{Upstream: "anthropic/claude-opus-5-5", Origin: "ch-1/opus"}
	got, err := call(t, n.attempt(domain.FormatOpenRouter, cfg), false, hi())
	if err != nil {
		t.Fatal(err)
	}
	back := committed(t, got)
	if _, err := call(t, n.attempt(domain.FormatOpenRouter, cfg), false, append(hi(), back, schema.UserMessage("more"))); err != nil {
		t.Fatal(err)
	}
	msgs, _ := n.requests()[1].Body["messages"].([]any)
	details, _ := msgs[1].(map[string]any)["reasoning_details"].([]any)
	if len(details) != 1 {
		t.Fatalf("sent %s", n.requests()[1].Raw)
	}
	check(t, details[0].(map[string]any), []field{{[]string{"signature"}, "c2ln"}, {[]string{"format"}, "anthropic-claude-v1"}})
}
