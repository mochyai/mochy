package protocol_test

import (
	"strings"
	"testing"

	"github.com/cloudwego/eino/schema"

	"github.com/mochyai/mochy/internal/model/app"
	"github.com/mochyai/mochy/internal/model/data/protocol"
	"github.com/mochyai/mochy/internal/model/domain"
)

// Claude thinking replies carry a runtime claude_prefix digest that validates
// replay against system, name-sorted tools, binding channel params, and prior
// non-thinking messages. Reordering tools alone keeps thinking intact; changing
// system, tools, binding params, or earlier messages drops stale thinking via
// thinkingFrom without creating a mid-history gap, including across a revert.
func TestClaudePrefixBindingInvalidatesStaleThinking(t *testing.T) {
	t.Parallel()
	toolA := &schema.ToolInfo{Name: "alpha", Desc: "first tool"}
	toolB := &schema.ToolInfo{Name: "beta", Desc: "second tool"}

	t.Run("tool reordering keeps thinking while adding tool or changing system/message drops it", func(t *testing.T) {
		n := newNative(t, claudeSigned("t1", "s1", "r1"), claudeText("ok1"), claudeText("ok2"), claudeText("ok3"), claudeText("ok4"))
		cfg := claudeCfg("claude-sonnet-5-5", "", false)
		cfg.Origin = "ch-1/claude-sonnet-5-5"

		withTools := func(cfg app.ModelConfig, tools []*schema.ToolInfo) *attempt {
			t.Helper()
			a := n.attempt(domain.FormatAnthropic, cfg)
			var err error
			a.client, err = a.client.WithTools(tools)
			if err != nil {
				t.Fatal(err)
			}
			return a
		}

		hist := []*schema.Message{schema.SystemMessage("sys-1"), schema.UserMessage("u1")}
		r1, err := call(t, withTools(cfg, []*schema.ToolInfo{toolA, toolB}), true, hist)
		if err != nil {
			t.Fatal(err)
		}
		c1 := committed(t, r1)
		if c1.Extra["claude_prefix"] == nil {
			t.Fatalf("thinking reply missing claude_prefix: %+v", c1.Extra)
		}
		nextHist := []*schema.Message{schema.SystemMessage("sys-1"), schema.UserMessage("u1"), c1, schema.UserMessage("u2")}

		// 1. Reordering tools alone must keep thinking.
		if _, err := call(t, withTools(cfg, []*schema.ToolInfo{toolB, toolA}), true, nextHist); err != nil {
			t.Fatal(err)
		}
		if got := sentBlocks(t, n, 1, 1)[0]["type"]; got != "thinking" {
			t.Fatalf("reordered tools dropped thinking: got %v", got)
		}

		// 2. Changing system must drop stale thinking.
		sysChanged := []*schema.Message{schema.SystemMessage("sys-2"), schema.UserMessage("u1"), c1, schema.UserMessage("u2")}
		if _, err := call(t, withTools(cfg, []*schema.ToolInfo{toolA, toolB}), true, sysChanged); err != nil {
			t.Fatal(err)
		}
		if got := sentBlocks(t, n, 2, 1)[0]["type"]; got == "thinking" {
			t.Fatalf("changed system replayed stale thinking: %s", n.requests()[2].Raw)
		}

		// 3. Changing an earlier user message (e.g. snapshot memory toggle) must drop stale thinking.
		snapChanged := []*schema.Message{schema.SystemMessage("sys-1"), schema.UserMessage("u1-without-memory"), c1, schema.UserMessage("u2")}
		if _, err := call(t, withTools(cfg, []*schema.ToolInfo{toolA, toolB}), true, snapChanged); err != nil {
			t.Fatal(err)
		}
		if got := sentBlocks(t, n, 3, 1)[0]["type"]; got == "thinking" {
			t.Fatalf("changed earlier message replayed stale thinking: %s", n.requests()[3].Raw)
		}

		// 4. Channel Params attempting to override a protocol-managed field are rejected at client construction.
		for _, k := range []string{"model", "messages", "system", "system.0", "stream", "tools", "tool_choice", "max_tokens"} {
			paramCfg := cfg
			paramCfg.Params = domain.DialectParams{k: "override"}
			if _, err := (protocol.Models{}).New(t.Context(), domain.FormatAnthropic, paramCfg, nil); err == nil {
				t.Fatalf("claude managed param %q was not rejected", k)
			}
		}
	})

	t.Run("prefix change and revert does not stitch old thinking across invalidated middle reply", func(t *testing.T) {
		n := newNative(t, claudeSigned("t1", "s1", "r1"), claudeSigned("t2", "s2", "r2"), claudeText("ok"))
		cfg := claudeCfg("claude-sonnet-5-5", "", false)
		cfg.Origin = "ch-1/claude-sonnet-5-5"

		// Turn 1 under sys-1 -> r1 (prefix=sys-1).
		r1, err := call(t, n.attempt(domain.FormatAnthropic, cfg), true, []*schema.Message{schema.SystemMessage("sys-1"), schema.UserMessage("1")})
		if err != nil {
			t.Fatal(err)
		}
		c1 := committed(t, r1)

		// Turn 2 under sys-2 -> r1 drops thinking, r2 signed under sys-2.
		r2, err := call(t, n.attempt(domain.FormatAnthropic, cfg), true, []*schema.Message{schema.SystemMessage("sys-2"), schema.UserMessage("1"), c1, schema.UserMessage("2")})
		if err != nil {
			t.Fatal(err)
		}
		c2 := committed(t, r2)
		if sentBlocks(t, n, 1, 1)[0]["type"] == "thinking" {
			t.Fatalf("turn 2 replayed r1 thinking under sys-2")
		}

		// Turn 3 reverts back to sys-1: r2 mismatches sys-1, advancing thinkingFrom
		// past both r1 and r2 so neither replays thinking (no mid-history gap).
		if _, err := call(t, n.attempt(domain.FormatAnthropic, cfg), true, []*schema.Message{
			schema.SystemMessage("sys-1"), schema.UserMessage("1"), c1, schema.UserMessage("2"), c2, schema.UserMessage("3"),
		}); err != nil {
			t.Fatal(err)
		}
		for _, idx := range []int{1, 3} {
			if sentBlocks(t, n, 2, idx)[0]["type"] == "thinking" {
				t.Fatalf("turn 3 message %d replayed thinking after revert: %s", idx, n.requests()[2].Raw)
			}
		}
	})

	t.Run("non-thinking reply does not record claude_prefix", func(t *testing.T) {
		n := newNative(t, claudeText("plain"))
		cfg := claudeCfg("claude-sonnet-5-5", "", false)
		cfg.Origin = "ch-1/claude-sonnet-5-5"
		r, err := call(t, n.attempt(domain.FormatAnthropic, cfg), true, hi())
		if err != nil {
			t.Fatal(err)
		}
		if committed(t, r).Extra["claude_prefix"] != nil {
			t.Fatalf("non-thinking reply unexpectedly carried claude_prefix")
		}
	})

	t.Run("interleaved reply before lost reply hashes in wire plain order", func(t *testing.T) {
		// r1 has interleaved [thinking, tool_use, text] so skeleton order
		// (tool_use then text) differs from plain order (text then tool_use).
		interleaved := claudeEvents(claudeStart,
			`{"type":"content_block_start","index":0,"content_block":{"type":"thinking","thinking":"p1","signature":"s1"}}`,
			`{"type":"content_block_start","index":1,"content_block":{"type":"tool_use","id":"c1","name":"get_weather","input":{"city":"Paris"}}}`,
			`{"type":"content_block_start","index":2,"content_block":{"type":"text","text":"after-call"}}`,
			`{"type":"message_delta","delta":{"stop_reason":"tool_use"},"usage":{"output_tokens":5}}`)
		unsigned := claudeEvents(claudeStart,
			`{"type":"content_block_start","index":0,"content_block":{"type":"thinking","thinking":"lost","signature":""}}`,
			`{"type":"content_block_start","index":1,"content_block":{"type":"text","text":"r2"}}`,
			`{"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"output_tokens":2}}`)
		n := newNative(t, interleaved, unsigned, claudeSigned("t3", "s3", "r3"), claudeText("ok1"), claudeText("ok2"))
		cfg := claudeCfg("claude-sonnet-5-5", "", false)
		cfg.Origin = "ch-1/claude-sonnet-5-5"

		// Turn 1 -> r1 (interleaved).
		r1, err := call(t, n.attempt(domain.FormatAnthropic, cfg), true, []*schema.Message{schema.UserMessage("u1")})
		if err != nil {
			t.Fatal(err)
		}
		c1 := committed(t, r1)

		// Turn 2 -> r2 (lost thinking).
		hist2 := []*schema.Message{
			schema.UserMessage("u1"),
			c1,
			{Role: schema.Tool, ToolCallID: "c1", Content: "18C"},
		}
		r2, err := call(t, n.attempt(domain.FormatAnthropic, cfg), true, hist2)
		if err != nil {
			t.Fatal(err)
		}
		c2 := committed(t, r2)

		// Turn 3 -> r2 forces from > idx(c1), so c1 goes out in plain order
		// (text then tool_use), and r3 is signed against that exact wire prefix.
		hist3 := append(append([]*schema.Message(nil), hist2...), c2, schema.UserMessage("u3"))
		r3, err := call(t, n.attempt(domain.FormatAnthropic, cfg), true, hist3)
		if err != nil {
			t.Fatal(err)
		}
		c3 := committed(t, r3)

		// Turn 4 replays hist4 with c1 still carrying claude_blocks -> r3 keeps thinking.
		hist4 := append(append([]*schema.Message(nil), hist3...), c3, schema.UserMessage("u4"))
		if _, err := call(t, n.attempt(domain.FormatAnthropic, cfg), true, hist4); err != nil {
			t.Fatal(err)
		}
		if got := sentBlocks(t, n, 3, 5)[0]["type"]; got != "thinking" {
			t.Fatalf("turn 4 dropped r3 thinking while c1 kept claude_blocks: %s", n.requests()[3].Raw)
		}

		// Turn 5 strips c1's claude_blocks (wire bytes for c1 are identical) ->
		// r3's claude_prefix must still match and keep thinking intact.
		c1Plain := *c1
		c1Plain.Extra = nil
		hist5 := append([]*schema.Message(nil), hist4...)
		hist5[1] = &c1Plain
		if _, err := call(t, n.attempt(domain.FormatAnthropic, cfg), true, hist5); err != nil {
			t.Fatal(err)
		}
		if got := sentBlocks(t, n, 4, 5)[0]["type"]; got != "thinking" {
			t.Fatalf("turn 5 dropped r3 thinking after stripping c1 claude_blocks: %s", n.requests()[4].Raw)
		}
	})
}

// Rewriting a tool call ID on an interleaved thinking/tool_use reply marks its
// stored block skeleton invalid so stale thinking is not replayed.
func TestClaudeInterleavedCallIDRewriteDropsThinking(t *testing.T) {
	t.Parallel()
	interleaved := claudeEvents(claudeStart,
		`{"type":"content_block_start","index":0,"content_block":{"type":"thinking","thinking":"p","signature":"s1"}}`,
		`{"type":"content_block_start","index":1,"content_block":{"type":"tool_use","id":"orig_1","name":"get_weather","input":{"city":"Paris"}}}`,
		`{"type":"content_block_start","index":2,"content_block":{"type":"thinking","thinking":"q","signature":"s2"}}`,
		`{"type":"content_block_start","index":3,"content_block":{"type":"tool_use","id":"orig_2","name":"get_weather","input":{"city":"Rome"}}}`,
		`{"type":"message_delta","delta":{"stop_reason":"tool_use"},"usage":{"output_tokens":9}}`)
	n := newNative(t, interleaved, claudeText("ok"))
	cfg := claudeCfg("claude-sonnet-5-5", "", false)
	cfg.Origin = "ch-1/claude-sonnet-5-5"
	r, err := call(t, n.attempt(domain.FormatAnthropic, cfg), true, []*schema.Message{schema.UserMessage("1")})
	if err != nil {
		t.Fatal(err)
	}
	rewritten := committed(t, r)
	rewritten.ToolCalls[0].ID = "norm_1"
	if _, err := call(t, n.attempt(domain.FormatAnthropic, cfg), true, []*schema.Message{
		schema.UserMessage("1"),
		rewritten,
		{Role: schema.Tool, ToolCallID: "norm_1", Content: "18C"},
		{Role: schema.Tool, ToolCallID: "orig_2", Content: "22C"},
	}); err != nil {
		t.Fatal(err)
	}
	raw1 := string(n.requests()[1].Raw)
	if strings.Contains(raw1, `"s1"`) || strings.Contains(raw1, `"s2"`) {
		t.Fatalf("interleaved thinking replayed after call ID rewrite: %s", raw1)
	}
}

// Cross-channel A -> B -> A: channel A's thinking signature is stripped on
// channel B; a reasoning-only assistant reply produced by channel B is omitted
// when returning to channel A (never emitting an empty text block), preserving
// tool_result pairing and keeping the subsequent user message separate.
func TestClaudeCrossChannelReasoningOnlyReplySkippedWithoutEmptyText(t *testing.T) {
	t.Parallel()
	reasoningOnly := claudeEvents(claudeStart,
		`{"type":"content_block_start","index":0,"content_block":{"type":"thinking","thinking":"...","signature":"sig-b-only"}}`,
		`{"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"output_tokens":1}}`)
	callA := claudeEvents(claudeStart,
		`{"type":"content_block_start","index":0,"content_block":{"type":"thinking","thinking":"plan-a","signature":"sig-a"}}`,
		`{"type":"content_block_start","index":1,"content_block":{"type":"tool_use","id":"call_1","name":"exec_command","input":{"cmd":"ls"}}}`,
		`{"type":"message_delta","delta":{"stop_reason":"tool_use"},"usage":{"output_tokens":5}}`)

	n := newNative(t, callA, reasoningOnly, claudeText("back-on-a"))
	cfgA := claudeCfg("claude-sonnet-5-5", "", false)
	cfgA.Origin = "ch-a/claude-sonnet-5-5"
	cfgB := claudeCfg("claude-sonnet-5-5", "", false)
	cfgB.Origin = "ch-b/claude-sonnet-5-5"

	// Turn 1 on channel A produces signed thinking + tool_use.
	rA, err := call(t, n.attempt(domain.FormatAnthropic, cfgA), true, []*schema.Message{schema.UserMessage("start")})
	if err != nil {
		t.Fatal(err)
	}
	cA := committed(t, rA)

	// Turn 2 fails over to channel B: channel A's signature must not be sent to B;
	// channel B returns a reasoning-only reply.
	histB := []*schema.Message{
		schema.UserMessage("start"),
		cA,
		{Role: schema.Tool, ToolCallID: "call_1", ToolName: "exec_command", Content: "done"},
	}
	rB, err := call(t, n.attempt(domain.FormatAnthropic, cfgB), true, histB)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(n.requests()[1].Raw), "sig-a") {
		t.Fatalf("channel A signature leaked to channel B: %s", n.requests()[1].Raw)
	}
	cB := committed(t, rB)

	// Turn 3 returns to channel A with a new user message after channel B's
	// reasoning-only reply. cB must be skipped (no empty text block!), leaving:
	// [user("start"), assistant(cA with sig-a), user(tool_result), user("next")].
	histA := append(append([]*schema.Message(nil), histB...), cB, schema.UserMessage("next"))
	if _, err := call(t, n.attempt(domain.FormatAnthropic, cfgA), true, histA); err != nil {
		t.Fatal(err)
	}
	req := n.requests()[2]
	reqRaw := string(req.Raw)
	if strings.Contains(reqRaw, "sig-b-only") {
		t.Fatalf("channel B signature leaked to channel A: %s", reqRaw)
	}
	if strings.Contains(reqRaw, `"text":""`) {
		t.Fatalf("empty text block emitted: %s", reqRaw)
	}
	sent := req.Body["messages"].([]any)
	if len(sent) != 4 {
		t.Fatalf("messages count = %d, want 4 (reasoning-only assistant skipped, trailing user not merged): %s", len(sent), req.Raw)
	}
	// Channel A's own earlier thinking stays intact across the A->B->A hop.
	if b := sentBlocks(t, n, 2, 1); b[0]["type"] != "thinking" || b[0]["signature"] != "sig-a" {
		t.Fatalf("channel A own thinking lost: %v", b)
	}
	// tool_result and subsequent user stay separate messages.
	if b := sentBlocks(t, n, 2, 2); len(b) != 1 || b[0]["type"] != "tool_result" || b[0]["tool_use_id"] != "call_1" {
		t.Fatalf("tool_result message = %v", b)
	}
	if b := sentBlocks(t, n, 2, 3); len(b) != 1 || b[0]["type"] != "text" || b[0]["text"] != "next" {
		t.Fatalf("trailing user message = %v", b)
	}
}

// Zero-length text parts in multipart user/assistant/tool messages and empty
// leading system messages are dropped instead of producing empty text blocks.
func TestClaudeFiltersZeroLengthTextParts(t *testing.T) {
	t.Parallel()
	n := newNative(t, claudeText("ok"))
	imgURL := "https://example.invalid/pic.png"
	msgs := []*schema.Message{
		schema.SystemMessage(""),
		schema.SystemMessage("real sys"),
		{Role: schema.User, UserInputMultiContent: []schema.MessageInputPart{
			{Type: schema.ChatMessagePartTypeText, Text: ""},
			{Type: schema.ChatMessagePartTypeImageURL, Image: &schema.MessageInputImage{MessagePartCommon: schema.MessagePartCommon{URL: &imgURL}}},
		}},
		{Role: schema.Assistant, ToolCalls: []schema.ToolCall{{ID: "c1", Function: schema.FunctionCall{Name: "t", Arguments: "{}"}}},
			AssistantGenMultiContent: []schema.MessageOutputPart{{Type: schema.ChatMessagePartTypeText, Text: ""}}},
		{Role: schema.Tool, ToolCallID: "c1", UserInputMultiContent: []schema.MessageInputPart{
			{Type: schema.ChatMessagePartTypeText, Text: ""},
		}},
	}
	if _, err := call(t, n.attempt(domain.FormatAnthropic, claudeCfg("claude-sonnet-5-5", "", false)), false, msgs); err != nil {
		t.Fatal(err)
	}
	raw := string(n.requests()[0].Raw)
	if strings.Contains(raw, `"text":""`) {
		t.Fatalf("empty text block leaked into request: %s", raw)
	}
	if b := sentBlocks(t, n, 0, 2); len(b) != 1 || b[0]["type"] != "tool_result" || b[0]["tool_use_id"] != "c1" {
		t.Fatalf("empty tool_result = %v", b)
	}
}

// A Gemini request skips an assistant message whose AssistantGenMultiContent
// contains only reasoning parts (which produce zero Gemini parts).
func TestGeminiSkipsMultipartReasoningOnlyAssistant(t *testing.T) {
	t.Parallel()
	n := newNative(t, geminiJSON(geminiReply(`{"text":"ok"}`)))
	cfg := app.ModelConfig{Upstream: "gemini-4-neon", Origin: "ch-g/gemini-4-neon"}
	msgs := []*schema.Message{
		schema.UserMessage("first"),
		{Role: schema.Assistant, AssistantGenMultiContent: []schema.MessageOutputPart{
			{Type: schema.ChatMessagePartTypeReasoning, Reasoning: &schema.MessageOutputReasoning{Text: "hidden"}},
		}},
		schema.UserMessage("second"),
	}
	if _, err := call(t, n.attempt(domain.FormatGoogle, cfg), false, msgs); err != nil {
		t.Fatal(err)
	}
	contents, _ := n.requests()[0].Body["contents"].([]any)
	if len(contents) != 2 {
		t.Fatalf("gemini contents len = %d, want 2 (empty multipart reasoning assistant skipped): %s", len(contents), n.requests()[0].Raw)
	}
}
