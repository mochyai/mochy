package protocol_test

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/cloudwego/eino/schema"

	"github.com/mochyai/mochy/internal/model/app"
	"github.com/mochyai/mochy/internal/model/domain"
	"github.com/mochyai/mochy/internal/testkit/fakeoai"
)

var schemaJSON = json.RawMessage(`{"type":"object","properties":{"a":{"type":"string"}},"required":["a"],"additionalProperties":false}`)

// An internal call's effort goes as each format's own effort, over the
// thinking level, and its output schema as the format's strict reply
// schema (old RequestParams: ReasoningEffort and OutputSchema).
func TestInternalEffortAndOutputSchema(t *testing.T) {
	t.Parallel()
	out := &app.OutputSchema{Name: "codex_output_schema", Schema: schemaJSON}
	srv := fakeoai.New(t, fakeoai.Text("ok"))
	a := newAttempt(t, srv, newUpstream(srv), app.ModelConfig{Upstream: "gpt-test", Thinking: "high", CustomThinking: true, Effort: "low", Output: out})
	if _, err := a.client.Generate(t.Context(), hi()); err != nil {
		t.Fatal(err)
	}
	var body map[string]any
	if err := json.Unmarshal(srv.Requests()[0].Body, &body); err != nil {
		t.Fatal(err)
	}
	check(t, body, []field{{[]string{"reasoning_effort"}, "low"}, {[]string{"response_format", "type"}, "json_schema"},
		{[]string{"response_format", "json_schema", "name"}, "codex_output_schema"}, {[]string{"response_format", "json_schema", "strict"}, true},
		{[]string{"response_format", "json_schema", "schema", "type"}, "object"}})

	srv = fakeoai.New(t, fakeoai.Text("ok"))
	a = newFormatAttempt(t, srv, newUpstream(srv), domain.FormatOpenRouter, app.ModelConfig{Upstream: "openai/gpt-6-luna", Effort: "medium", Output: out})
	if _, err := a.client.Generate(t.Context(), hi()); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(srv.Requests()[0].Body, &body); err != nil {
		t.Fatal(err)
	}
	check(t, body, []field{{[]string{"reasoning", "effort"}, "medium"}, {[]string{"response_format", "json_schema", "strict"}, true}})

	n := newNative(t, claudeText("ok"))
	cfg := claudeCfg("claude-opus-5-5", "high", false)
	cfg.Effort, cfg.Output = "low", out
	if _, err := call(t, n.attempt(domain.FormatAnthropic, cfg), false, hi()); err != nil {
		t.Fatal(err)
	}
	check(t, n.requests()[0].Body, []field{{[]string{"output_config", "effort"}, "low"}, {[]string{"thinking", "type"}, "adaptive"},
		{[]string{"output_config", "format", "type"}, "json_schema"}, {[]string{"output_config", "format", "schema", "type"}, "object"}})

	n = newNative(t, geminiJSON(geminiOK))
	gcfg := geminiCfg("gemini-4-argon", "high", false)
	gcfg.Effort, gcfg.Output = "low", out
	if _, err := call(t, n.attempt(domain.FormatGoogle, gcfg), false, hi()); err != nil {
		t.Fatal(err)
	}
	check(t, n.requests()[0].Body, []field{{[]string{"generationConfig", "thinkingConfig", "thinkingLevel"}, "LOW"},
		{[]string{"generationConfig", "thinkingConfig", "includeThoughts"}, nil},
		{[]string{"generationConfig", "responseMimeType"}, "application/json"}})
	if at(n.requests()[0].Body, "generationConfig", "responseJsonSchema") == nil {
		t.Fatalf("no reply schema: %s", n.requests()[0].Raw)
	}
}

// Leading system messages stay system content in each format: Chat
// Completions as system messages, Claude as system blocks, Gemini as its
// systemInstruction and system-role contents, as the old adapters sent.
// The server itself now sends one, the agent prompt: memory moved into the
// context snapshot, a user message (the run loop's snapshot layout tests
// cover that), so this guards the adapters for any caller that sends
// several.
func TestSystemMessagesStaySystem(t *testing.T) {
	t.Parallel()
	msgs := []*schema.Message{schema.SystemMessage("be brief"), schema.SystemMessage("memory one"), schema.SystemMessage("memory two"), schema.UserMessage("hi")}
	srv := fakeoai.New(t, fakeoai.Text("ok"))
	a := newAttempt(t, srv, newUpstream(srv), app.ModelConfig{Upstream: "gpt-test"})
	if _, err := a.client.Generate(t.Context(), msgs); err != nil {
		t.Fatal(err)
	}
	var chat struct {
		Messages []struct{ Role, Content string } `json:"messages"`
	}
	if err := json.Unmarshal(srv.Requests()[0].Body, &chat); err != nil || len(chat.Messages) != 4 ||
		chat.Messages[1].Role != "system" || chat.Messages[2].Content != "memory two" || chat.Messages[3].Role != "user" {
		t.Fatalf("chat %+v %v", chat, err)
	}

	n := newNative(t, claudeText("ok"))
	if _, err := call(t, n.attempt(domain.FormatAnthropic, claudeCfg("claude-opus-5-5", "", false)), false, msgs); err != nil {
		t.Fatal(err)
	}
	sys, _ := at(n.requests()[0].Body, "system").([]any)
	msgsOut, _ := at(n.requests()[0].Body, "messages").([]any)
	if len(sys) != 3 || len(msgsOut) != 1 || !strings.Contains(fmt.Sprint(sys[1]), "memory one") {
		t.Fatalf("claude system %v messages %v", sys, msgsOut)
	}

	n = newNative(t, geminiJSON(geminiOK))
	if _, err := call(t, n.attempt(domain.FormatGoogle, geminiCfg("gemini-4-argon", "", false)), false, msgs); err != nil {
		t.Fatal(err)
	}
	body := n.requests()[0].Body
	contents, _ := at(body, "contents").([]any)
	if !strings.Contains(fmt.Sprint(at(body, "systemInstruction")), "be brief") || len(contents) != 3 ||
		at(contents[0].(map[string]any), "role") != "system" || !strings.Contains(fmt.Sprint(contents[1]), "memory two") {
		t.Fatalf("gemini %s", n.requests()[0].Raw)
	}
}
