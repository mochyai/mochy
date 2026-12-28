package protocol_test

import (
	"bytes"
	"encoding/base64"
	"strings"
	"testing"

	"github.com/mochyai/mochy/internal/llm"

	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/model/app"
	"github.com/mochyai/mochy/internal/model/data/protocol/prefixtest"
	"github.com/mochyai/mochy/internal/model/domain"
	"github.com/mochyai/mochy/internal/toolrt"
)

// frozenToolInfo freezes info through toolrt.SnapshotOf -> ToolInfoOf to mirror
// the production CAS path and guarantee deterministic sorted-key JSON schemas.
func frozenToolInfo(t *testing.T, info *llm.ToolInfo) *llm.ToolInfo {
	t.Helper()
	snap, err := toolrt.SnapshotOf(info, 1)
	if err != nil {
		t.Fatalf("SnapshotOf(%s): %v", info.Name, err)
	}
	rebuilt, err := toolrt.ToolInfoOf(snap)
	if err != nil {
		t.Fatalf("ToolInfoOf(%s): %v", info.Name, err)
	}
	return rebuilt
}

func standardFrozenTools(t *testing.T) (readTool, bashTool, grepTool *llm.ToolInfo) {
	t.Helper()
	readTool = frozenToolInfo(t, &llm.ToolInfo{
		Name: "Read",
		Desc: "Read a file from the workspace.",
		ParamsOneOf: toolrt.Params(map[string]*llm.ParameterInfo{
			"path":   {Type: llm.String, Desc: "Path to read", Required: true},
			"offset": {Type: llm.Integer, Desc: "Line offset"},
		}),
	})
	bashTool = frozenToolInfo(t, &llm.ToolInfo{
		Name: "Bash",
		Desc: "Execute a shell command.",
		ParamsOneOf: toolrt.Params(map[string]*llm.ParameterInfo{
			"command": {Type: llm.String, Desc: "Shell command", Required: true},
		}),
	})
	grepTool = frozenToolInfo(t, &llm.ToolInfo{
		Name: "Grep",
		Desc: "Search files by regular expression.",
		ParamsOneOf: toolrt.Params(map[string]*llm.ParameterInfo{
			"pattern": {Type: llm.String, Desc: "Regex pattern", Required: true},
			"path":    {Type: llm.String, Desc: "Directory or file"},
		}),
	})
	return readTool, bashTool, grepTool
}

type formatFixture struct {
	format domain.Format
	cfg    app.ModelConfig
	reply  wireReply
}

func formatFixtures() []formatFixture {
	const chatOK = `{"id":"chatcmpl-1","object":"chat.completion","choices":[{"index":0,"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}],"usage":{"prompt_tokens":10,"completion_tokens":2,"total_tokens":12}}`
	return []formatFixture{
		{
			format: domain.FormatAnthropic,
			cfg:    app.ModelConfig{Upstream: "claude-sonnet-4-5", Origin: "ch-a/claude-sonnet-4-5"},
			reply:  claudeText("ok"),
		},
		{
			format: domain.FormatGoogle,
			cfg:    geminiCfg("gemini-3.8-flash", "", false),
			reply:  geminiJSON(geminiOK),
		},
		{
			format: domain.FormatOpenAI,
			cfg:    app.ModelConfig{Upstream: "gpt-test", Origin: "ch-o/gpt-test"},
			reply:  wireReply{Type: "application/json", Body: chatOK},
		},
		{
			format: domain.FormatOpenRouter,
			cfg:    app.ModelConfig{Upstream: "acme/model-1", Origin: "ch-r/acme/model-1"},
			reply:  wireReply{Type: "application/json", Body: chatOK},
		},
		{
			format: domain.FormatOpenAIResponses,
			cfg:    app.ModelConfig{Upstream: "gpt-test", Origin: "ch-x/gpt-test"},
			reply:  respReply(false, "ok"),
		},
	}
}

func sendWithTools(t *testing.T, n *native, f domain.Format, cfg app.ModelConfig, tools []*llm.ToolInfo, msgs []*llm.Message) []byte {
	t.Helper()
	before := len(n.requests())
	a := n.attempt(f, cfg)
	client := a.client
	if len(tools) > 0 {
		var err error
		client, err = client.WithTools(tools)
		if err != nil {
			t.Fatalf("WithTools(%s): %v", f, err)
		}
	}
	if _, err := client.Generate(t.Context(), msgs); err != nil {
		t.Fatalf("Generate(%s): %v", f, err)
	}
	reqs := n.requests()
	if len(reqs) != before+1 {
		t.Fatalf("recorded %d requests, want %d", len(reqs), before+1)
	}
	return reqs[len(reqs)-1].Raw
}

// TestWirePrefixStableAcrossAllFormats verifies Layer-2 wire prefix stability
// across all 4 wire formats through multi-turn history led by the context
// snapshot, tool call + result, disabled-tool delta, tail tool addition,
// mid-conversation instructions edit, and compaction re-bake.
func TestWirePrefixStableAcrossAllFormats(t *testing.T) {
	t.Parallel()
	readTool, bashTool, grepTool := standardFrozenTools(t)

	for _, ff := range formatFixtures() {
		if ff.cfg.Origin == "" {
			ff.cfg.Origin = "ch/" + ff.cfg.Upstream
		}
		t.Run(string(ff.format), func(t *testing.T) {
			n := newNative(t, ff.reply)
			guard := prefixtest.NewGuard()
			key := prefixtest.Key{Format: ff.format, Origin: ff.cfg.Origin}

			sys := llm.SystemMessage("You are a careful assistant.")
			// The context snapshot leads the conversation for the whole epoch.
			snap := llm.UserMessage("<system-reminder>\nSkills and memory.\n</system-reminder>")
			u1 := llm.UserMessage("Check main.go")
			a1 := &llm.Message{
				Role: llm.Assistant,
				ToolCalls: []llm.ToolCall{{
					ID:       "call_1",
					Type:     "function",
					Function: llm.FunctionCall{Name: "Read", Arguments: `{"path":"main.go"}`},
				}},
			}
			t1 := llm.ToolMessage("package main\n", "call_1", llm.WithToolName("Read"))
			a2 := llm.AssistantMessage("Checked main.go.", nil)
			disableDelta := llm.UserMessage("[Context update] Disabled tools: Bash. Do not call them.")
			u2 := llm.UserMessage("Now find references.")
			addDelta := llm.UserMessage("[Context update] Added tools: Grep.")
			a3 := llm.AssistantMessage("Ready to grep.", nil)
			u3 := llm.UserMessage("Go ahead.")

			// Turn 1: initial request with [Read, Bash].
			raw1 := sendWithTools(t, n, ff.format, ff.cfg, []*llm.ToolInfo{readTool, bashTool},
				[]*llm.Message{sys, snap, u1})
			if _, err := guard.Record(key, raw1, prefixtest.Allow{}); err != nil {
				t.Fatalf("turn 1: %v", err)
			}

			// Turn 2: after tool call + result -> strict prefix match.
			raw2 := sendWithTools(t, n, ff.format, ff.cfg, []*llm.ToolInfo{readTool, bashTool},
				[]*llm.Message{sys, snap, u1, a1, t1})
			if _, err := guard.Record(key, raw2, prefixtest.Allow{}); err != nil {
				t.Fatalf("turn 2 (tool loop): %v", err)
			}
			// On Anthropic, verify the request carries its cache_control breakpoints
			// that moved between turns while our guard cleanly normalized them.
			if ff.format == domain.FormatAnthropic {
				if !bytes.Contains(raw1, []byte(`"cache_control"`)) || !bytes.Contains(raw2, []byte(`"cache_control"`)) {
					t.Fatalf("expected cache breakpoints in raw Anthropic requests")
				}
			}

			// Turn 3: disabled-tool Delta (Bash kept in tools[] per grow-only rule) -> strict prefix match.
			raw3 := sendWithTools(t, n, ff.format, ff.cfg, []*llm.ToolInfo{readTool, bashTool},
				[]*llm.Message{sys, snap, u1, a1, t1, a2, disableDelta, u2})
			if _, err := guard.Record(key, raw3, prefixtest.Allow{}); err != nil {
				t.Fatalf("turn 3 (disabled tool delta): %v", err)
			}

			// Turn 4: tail tool addition [Read, Bash, Grep] + Delta -> ToolsAdded passes and preserves tools[0..1].
			raw4 := sendWithTools(t, n, ff.format, ff.cfg, []*llm.ToolInfo{readTool, bashTool, grepTool},
				[]*llm.Message{sys, snap, u1, a1, t1, a2, disableDelta, u2, addDelta})
			if _, err := guard.Record(key, raw4, prefixtest.Allow{ToolsAdded: true}); err != nil {
				t.Fatalf("turn 4 (tail tool add): %v", err)
			}

			// Turn 5: steady state after tail addition -> strict prefix match.
			raw5 := sendWithTools(t, n, ff.format, ff.cfg, []*llm.ToolInfo{readTool, bashTool, grepTool},
				[]*llm.Message{sys, snap, u1, a1, t1, a2, disableDelta, u2, addDelta, a3, u3})
			if _, err := guard.Record(key, raw5, prefixtest.Allow{}); err != nil {
				t.Fatalf("turn 5 (post-add steady state): %v", err)
			}

			// Turn 6: mid-conversation instructions change -> tools[] and messages[] stay byte-identical.
			sys2 := llm.SystemMessage("You are a terse code reviewer.")
			raw6 := sendWithTools(t, n, ff.format, ff.cfg, []*llm.ToolInfo{readTool, bashTool, grepTool},
				[]*llm.Message{sys2, snap, u1, a1, t1, a2, disableDelta, u2, addDelta, a3, u3})
			if _, err := guard.Record(key, raw6, prefixtest.Allow{InstructionsChanged: true}); err != nil {
				t.Fatalf("turn 6 (instructions switch): %v", err)
			}

			// Turn 7: compaction Re-bake opens new Epoch shrinking zombie Bash tool
			// cleanly; its snapshot goes ahead of the handoff.
			snap2 := llm.UserMessage("<system-reminder>\nSkills, memory and recovered skills.\n</system-reminder>")
			handoff := llm.UserMessage("Summary of earlier turns.")
			u4 := llm.UserMessage("Continue from summary.")
			raw7 := sendWithTools(t, n, ff.format, ff.cfg, []*llm.ToolInfo{readTool, grepTool},
				[]*llm.Message{sys2, snap2, handoff, u4})
			if _, err := guard.Record(key, raw7, prefixtest.Allow{NewEpoch: true}); err != nil {
				t.Fatalf("turn 7 (compaction new epoch): %v", err)
			}

			// Turn 8: steady state in new Epoch -> strict prefix match.
			a4 := llm.AssistantMessage("Continuing.", nil)
			u5 := llm.UserMessage("One more step.")
			raw8 := sendWithTools(t, n, ff.format, ff.cfg, []*llm.ToolInfo{readTool, grepTool},
				[]*llm.Message{sys2, snap2, handoff, u4, a4, u5})
			if _, err := guard.Record(key, raw8, prefixtest.Allow{}); err != nil {
				t.Fatalf("turn 8 (new epoch steady state): %v", err)
			}
		})
	}
}

// TestWirePrefixToolImagesAndHoistDeterministic verifies that historical tool
// result images remain byte-identical across turns on both native tool-image
// protocols and Chat Completions / OpenRouter where hoistModel lifts tool
// images into a synthetic user message.
func TestWirePrefixToolImagesAndHoistDeterministic(t *testing.T) {
	t.Parallel()
	readTool, _, _ := standardFrozenTools(t)
	tinyPNG := base64.StdEncoding.EncodeToString([]byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n'})
	dataURL := "data:image/png;base64," + tinyPNG

	for _, ff := range formatFixtures() {
		if ff.cfg.Origin == "" {
			ff.cfg.Origin = "ch/" + ff.cfg.Upstream
		}
		t.Run(string(ff.format), func(t *testing.T) {
			n := newNative(t, ff.reply)
			guard := prefixtest.NewGuard()
			key := prefixtest.Key{Format: ff.format, Origin: ff.cfg.Origin, InlineImages: true}

			sys := llm.SystemMessage("Inspect screenshots accurately.")
			u1 := llm.UserMessage("Open chart.png")
			a1 := &llm.Message{
				Role: llm.Assistant,
				ToolCalls: []llm.ToolCall{{
					ID:       "call_img_1",
					Type:     "function",
					Function: llm.FunctionCall{Name: "Read", Arguments: `{"path":"chart.png"}`},
				}},
			}
			toolImg := &llm.Message{
				Role:       llm.Tool,
				ToolCallID: "call_img_1",
				ToolName:   "Read",
				UserInputMultiContent: []llm.MessageInputPart{
					{Type: llm.ChatMessagePartTypeText, Text: "Read image chart.png"},
					{Type: llm.ChatMessagePartTypeImageURL, Image: &llm.MessageInputImage{
						MessagePartCommon: llm.MessagePartCommon{
							Base64Data: &tinyPNG,
							MIMEType:   "image/png",
						},
					}},
				},
			}
			// Chat Completions / OpenRouter read Image.URL when Base64Data is data URL or inline base64;
			// supply Base64Data+MIMEType (and URL on chat formats if needed).
			if ff.format == domain.FormatOpenAI || ff.format == domain.FormatOpenRouter {
				toolImg.UserInputMultiContent[1].Image = &llm.MessageInputImage{
					MessagePartCommon: llm.MessagePartCommon{URL: &dataURL, MIMEType: "image/png"},
				}
			}

			raw1 := sendWithTools(t, n, ff.format, ff.cfg, []*llm.ToolInfo{readTool},
				[]*llm.Message{sys, u1, a1, toolImg})
			snap1, err := guard.Record(key, raw1, prefixtest.Allow{})
			if err != nil {
				t.Fatalf("turn 1: %v", err)
			}
			// Verify hoistModel actually lifted the tool image into a user message on chat formats.
			if ff.format == domain.FormatOpenAI || ff.format == domain.FormatOpenRouter {
				if !strings.Contains(strings.Join(snap1.Messages, "\n"), "[Image from tool result call_img_1]") {
					t.Fatalf("expected hoistModel synthetic user message on %s: %s", ff.format, raw1)
				}
			}

			a2 := llm.AssistantMessage("It is a bar chart.", nil)
			u2 := llm.UserMessage("What is the max bar?")
			raw2 := sendWithTools(t, n, ff.format, ff.cfg, []*llm.ToolInfo{readTool},
				[]*llm.Message{sys, u1, a1, toolImg, a2, u2})
			if _, err := guard.Record(key, raw2, prefixtest.Allow{}); err != nil {
				t.Fatalf("turn 2 (historical tool image must not drift): %v", err)
			}

			a3 := llm.AssistantMessage("The third bar.", nil)
			u3 := llm.UserMessage("Thanks.")
			raw3 := sendWithTools(t, n, ff.format, ff.cfg, []*llm.ToolInfo{readTool},
				[]*llm.Message{sys, u1, a1, toolImg, a2, u2, a3, u3})
			if _, err := guard.Record(key, raw3, prefixtest.Allow{}); err != nil {
				t.Fatalf("turn 3 (historical tool image must not drift): %v", err)
			}
		})
	}
}

// TestWirePrefixThinkingSignaturesAndOriginGrouping verifies that provider
// thinking signatures stay prefix-stable within the same Origin, and that
// switching Origin (where originModel strips foreign Extras) starts a separate
// guard group without false drift while remaining stable on the new Origin.
func TestWirePrefixThinkingSignaturesAndOriginGrouping(t *testing.T) {
	t.Parallel()
	t.Run("google_thought_signature_and_origin_switch", func(t *testing.T) {
		const signed = `{"candidates":[{"content":{"role":"model","parts":[{"text":"thinking","thought":true},{"text":"answer","thoughtSignature":"dHh0"}]},"finishReason":"STOP"}]}`
		n := newNative(t, geminiJSON(signed), geminiJSON(geminiOK))
		guard := prefixtest.NewGuard()

		cfgA := geminiCfg("gemini-3.8-flash", kernel.ThinkingLow, false)
		cfgA.Origin = "ch-a/gemini-3.8-flash"
		reply, err := call(t, n.attempt(domain.FormatGoogle, cfgA), false, hi())
		if err != nil {
			t.Fatal(err)
		}
		back := committed(t, reply)

		// Two consecutive turns on Origin A must keep thoughtSignature byte-identical.
		keyA := prefixtest.Key{Format: domain.FormatGoogle, Origin: cfgA.Origin}
		rawA2 := sendWithTools(t, n, domain.FormatGoogle, cfgA, nil, append(hi(), back, llm.UserMessage("follow up 1")))
		snapA2, err := guard.Record(keyA, rawA2, prefixtest.Allow{})
		if err != nil {
			t.Fatalf("origin A turn 2: %v", err)
		}
		if !strings.Contains(snapA2.Messages[1], `"thoughtSignature":"dHh0"`) {
			t.Fatalf("expected thoughtSignature in origin A turn 2: %s", snapA2.Messages[1])
		}

		rawA3 := sendWithTools(t, n, domain.FormatGoogle, cfgA, nil,
			append(hi(), back, llm.UserMessage("follow up 1"), llm.AssistantMessage("r2", nil), llm.UserMessage("follow up 2")))
		if _, err := guard.Record(keyA, rawA3, prefixtest.Allow{}); err != nil {
			t.Fatalf("origin A turn 3: %v", err)
		}

		// Failover to Origin B: originModel strips Origin A's foreign thoughtSignature;
		// grouping by (Format, Origin) keeps Origin B's baseline distinct and stable.
		cfgB := geminiCfg("gemini-3.8-flash", kernel.ThinkingLow, false)
		cfgB.Origin = "ch-b/gemini-3.8-flash"
		keyB := prefixtest.Key{Format: domain.FormatGoogle, Origin: cfgB.Origin}

		rawB1 := sendWithTools(t, n, domain.FormatGoogle, cfgB, nil,
			append(hi(), back, llm.UserMessage("follow up 1"), llm.AssistantMessage("r2", nil), llm.UserMessage("follow up 2")))
		snapB1, err := guard.Record(keyB, rawB1, prefixtest.Allow{})
		if err != nil {
			t.Fatalf("origin B turn 1: %v", err)
		}
		if strings.Contains(snapB1.Messages[1], `"thoughtSignature"`) {
			t.Fatalf("origin B should have stripped foreign thoughtSignature: %s", snapB1.Messages[1])
		}

		rawB2 := sendWithTools(t, n, domain.FormatGoogle, cfgB, nil,
			append(hi(), back, llm.UserMessage("follow up 1"), llm.AssistantMessage("r2", nil), llm.UserMessage("follow up 2"),
				llm.AssistantMessage("r3", nil), llm.UserMessage("follow up 3")))
		if _, err := guard.Record(keyB, rawB2, prefixtest.Allow{}); err != nil {
			t.Fatalf("origin B turn 2: %v", err)
		}
	})

	t.Run("anthropic_thinking_signature_and_origin_switch", func(t *testing.T) {
		signedReply := claudeEvents(claudeStart,
			`{"type":"content_block_start","index":0,"content_block":{"type":"thinking","thinking":"","signature":""}}`,
			`{"type":"content_block_delta","index":0,"delta":{"type":"thinking_delta","thinking":"deep thought"}}`,
			`{"type":"content_block_delta","index":0,"delta":{"type":"signature_delta","signature":"sig-xyz"}}`,
			`{"type":"content_block_stop","index":0}`,
			`{"type":"content_block_start","index":1,"content_block":{"type":"text","text":""}}`,
			`{"type":"content_block_delta","index":1,"delta":{"type":"text_delta","text":"done"}}`,
			`{"type":"content_block_stop","index":1}`,
			`{"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"output_tokens":5}}`,
			`{"type":"message_stop"}`,
		)
		n := newNative(t, signedReply, claudeText("ok"))
		guard := prefixtest.NewGuard()

		cfgA := claudeCfg("claude-sonnet-4-5", kernel.ThinkingLow, false)
		cfgA.Origin = "ch-a/claude-sonnet-4-5"
		reply, err := call(t, n.attempt(domain.FormatAnthropic, cfgA), true, hi())
		if err != nil {
			t.Fatal(err)
		}
		back := committed(t, reply)

		keyA := prefixtest.Key{Format: domain.FormatAnthropic, Origin: cfgA.Origin}
		rawA2 := sendWithTools(t, n, domain.FormatAnthropic, cfgA, nil, append(hi(), back, llm.UserMessage("next")))
		snapA2, err := guard.Record(keyA, rawA2, prefixtest.Allow{})
		if err != nil {
			t.Fatalf("origin A turn 2: %v", err)
		}
		if !strings.Contains(snapA2.Messages[1], `"signature":"sig-xyz"`) {
			t.Fatalf("expected thinking signature in origin A turn 2: %s", snapA2.Messages[1])
		}

		rawA3 := sendWithTools(t, n, domain.FormatAnthropic, cfgA, nil,
			append(hi(), back, llm.UserMessage("next"), llm.AssistantMessage("ok", nil), llm.UserMessage("again")))
		if _, err := guard.Record(keyA, rawA3, prefixtest.Allow{}); err != nil {
			t.Fatalf("origin A turn 3: %v", err)
		}

		cfgB := claudeCfg("claude-sonnet-4-5", kernel.ThinkingLow, false)
		cfgB.Origin = "ch-b/claude-sonnet-4-5"
		keyB := prefixtest.Key{Format: domain.FormatAnthropic, Origin: cfgB.Origin}
		rawB1 := sendWithTools(t, n, domain.FormatAnthropic, cfgB, nil,
			append(hi(), back, llm.UserMessage("next"), llm.AssistantMessage("ok", nil), llm.UserMessage("again")))
		snapB1, err := guard.Record(keyB, rawB1, prefixtest.Allow{})
		if err != nil {
			t.Fatalf("origin B turn 1: %v", err)
		}
		if strings.Contains(snapB1.Messages[1], `"signature":"sig-xyz"`) {
			t.Fatalf("origin B should have stripped foreign thinking signature: %s", snapB1.Messages[1])
		}
	})

	t.Run("responses_phase_preserved_across_origin_switch", func(t *testing.T) {
		r1 := `{"type":"reasoning","id":"rs_1","summary":[{"type":"summary_text","text":"think"}],"encrypted_content":"enc-secret"}`
		m1 := `{"type":"message","id":"msg_1","status":"completed","role":"assistant","phase":"commentary","content":[{"type":"output_text","text":"checking","annotations":[]}]}`
		fc := `{"type":"function_call","id":"fc_1","call_id":"call_1","name":"Read","arguments":"{}","status":"completed"}`
		n := newNative(t, respEvents(respDone(r1+","+m1+","+fc)), respReply(false, "ok"))
		guard := prefixtest.NewGuard()

		cfgA := app.ModelConfig{Upstream: "gpt-test", Origin: "ch-a/gpt-test"}
		reply, err := call(t, n.attempt(domain.FormatOpenAIResponses, cfgA), true, hi())
		if err != nil {
			t.Fatal(err)
		}
		back := committed(t, reply)
		h1 := []*llm.Message{llm.SystemMessage("sys"), llm.UserMessage("hi"), back, llm.ToolMessage("{}", "call_1"), llm.UserMessage("go on")}

		keyA := prefixtest.Key{Format: domain.FormatOpenAIResponses, Origin: cfgA.Origin}
		rawA2 := sendWithTools(t, n, domain.FormatOpenAIResponses, cfgA, nil, h1)
		snapA2, err := guard.Record(keyA, rawA2, prefixtest.Allow{})
		if err != nil {
			t.Fatalf("origin A turn 2: %v", err)
		}
		if !strings.Contains(strings.Join(snapA2.Messages, "\n"), `"encrypted_content":"enc-secret"`) {
			t.Fatalf("expected encrypted_content on origin A: %v", snapA2.Messages)
		}

		rawA3 := sendWithTools(t, n, domain.FormatOpenAIResponses, cfgA, nil, append(h1, llm.AssistantMessage("ok", nil), llm.UserMessage("more")))
		if _, err := guard.Record(keyA, rawA3, prefixtest.Allow{}); err != nil {
			t.Fatalf("origin A turn 3: %v", err)
		}

		cfgB := app.ModelConfig{Upstream: "gpt-test", Origin: "ch-b/gpt-test"}
		keyB := prefixtest.Key{Format: domain.FormatOpenAIResponses, Origin: cfgB.Origin}
		hB := append(h1, llm.AssistantMessage("ok", nil), llm.UserMessage("more"))
		rawB1 := sendWithTools(t, n, domain.FormatOpenAIResponses, cfgB, nil, hB)
		snapB1, err := guard.Record(keyB, rawB1, prefixtest.Allow{})
		if err != nil {
			t.Fatalf("origin B turn 1: %v", err)
		}
		joinedB1 := strings.Join(snapB1.Messages, "\n")
		if strings.Contains(joinedB1, `"encrypted_content"`) || strings.Contains(joinedB1, `"rs_1"`) || strings.Contains(joinedB1, `"msg_1"`) {
			t.Fatalf("origin B leaked private state: %v", snapB1.Messages)
		}
		if !strings.Contains(joinedB1, `"phase":"commentary"`) {
			t.Fatalf("origin B lost commentary phase: %v", snapB1.Messages)
		}

		rawB2 := sendWithTools(t, n, domain.FormatOpenAIResponses, cfgB, nil, append(hB, llm.AssistantMessage("next", nil), llm.UserMessage("again")))
		if _, err := guard.Record(keyB, rawB2, prefixtest.Allow{}); err != nil {
			t.Fatalf("origin B turn 2: %v", err)
		}
	})
}

// TestWirePrefixInlineImagesModeGrouping verifies that falling back from URL
// images to inline base64 images starts a new InlineImages=true group cleanly
// and enforces prefix stability across subsequent inline turns.
func TestWirePrefixInlineImagesModeGrouping(t *testing.T) {
	t.Parallel()
	const chatOK = `{"id":"chatcmpl-1","object":"chat.completion","choices":[{"index":0,"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}]}`
	n := newNative(t, wireReply{Type: "application/json", Body: chatOK})
	guard := prefixtest.NewGuard()
	cfg := app.ModelConfig{Upstream: "gpt-test", Origin: "ch-o/gpt-test"}

	remoteURL := "https://example.invalid/pic.png"
	inlineURL := "data:image/png;base64," + base64.StdEncoding.EncodeToString([]byte("png"))

	imgMsg := func(u string) *llm.Message {
		return &llm.Message{
			Role: llm.User,
			UserInputMultiContent: []llm.MessageInputPart{
				{Type: llm.ChatMessagePartTypeText, Text: "describe"},
				{Type: llm.ChatMessagePartTypeImageURL, Image: &llm.MessageInputImage{
					MessagePartCommon: llm.MessagePartCommon{URL: &u},
				}},
			},
		}
	}

	keyURL := prefixtest.Key{Format: domain.FormatOpenAI, Origin: cfg.Origin, InlineImages: false}
	keyInline := prefixtest.Key{Format: domain.FormatOpenAI, Origin: cfg.Origin, InlineImages: true}

	rawURL := sendWithTools(t, n, domain.FormatOpenAI, cfg, nil, []*llm.Message{imgMsg(remoteURL)})
	if _, err := guard.Record(keyURL, rawURL, prefixtest.Allow{}); err != nil {
		t.Fatalf("url mode turn 1: %v", err)
	}

	// Fallback to inline base64 under keyInline starts a fresh baseline.
	rawInline1 := sendWithTools(t, n, domain.FormatOpenAI, cfg, nil, []*llm.Message{imgMsg(inlineURL)})
	if _, err := guard.Record(keyInline, rawInline1, prefixtest.Allow{}); err != nil {
		t.Fatalf("inline mode turn 1: %v", err)
	}

	// Subsequent turn in inline mode must preserve exact base64 prefix.
	rawInline2 := sendWithTools(t, n, domain.FormatOpenAI, cfg, nil,
		[]*llm.Message{imgMsg(inlineURL), llm.AssistantMessage("a picture", nil), llm.UserMessage("zoom in")})
	if _, err := guard.Record(keyInline, rawInline2, prefixtest.Allow{}); err != nil {
		t.Fatalf("inline mode turn 2: %v", err)
	}
}

// TestWirePrefixGuardDetectsIllegalDrift ensures the Layer-2 guard catches
// silent mutations of historical messages, tool schemas, tool shrinkage, and
// unannounced system changes.
func TestWirePrefixGuardDetectsIllegalDrift(t *testing.T) {
	t.Parallel()
	key := prefixtest.Key{Format: domain.FormatAnthropic, Origin: "ch/m"}
	base := []byte(`{
		"system": [{"type":"text","text":"sys1","cache_control":{"type":"ephemeral"}}],
		"tools": [{"name":"Read","description":"d1","input_schema":{"type":"object"}},{"name":"Bash","description":"d2","input_schema":{"type":"object"}}],
		"messages": [
			{"role":"user","content":[{"type":"text","text":"hi","cache_control":{"type":"ephemeral"}}]}
		]
	}`)

	cases := []struct {
		name  string
		next  []byte
		allow prefixtest.Allow
		want  string
	}{
		{
			name: "mutated historical message",
			next: []byte(`{
				"system": [{"type":"text","text":"sys1"}],
				"tools": [{"name":"Read","description":"d1","input_schema":{"type":"object"}},{"name":"Bash","description":"d2","input_schema":{"type":"object"}}],
				"messages": [
					{"role":"user","content":[{"type":"text","text":"MUTATED"}]},
					{"role":"assistant","content":[{"type":"text","text":"ok"}]}
				]
			}`),
			want: "messages[0] mutated",
		},
		{
			name: "mutated tool description",
			next: []byte(`{
				"system": [{"type":"text","text":"sys1"}],
				"tools": [{"name":"Read","description":"CHANGED","input_schema":{"type":"object"}},{"name":"Bash","description":"d2","input_schema":{"type":"object"}}],
				"messages": [{"role":"user","content":[{"type":"text","text":"hi"}]}]
			}`),
			want: "tools changed",
		},
		{
			name:  "tool shrinkage refused even under ToolsAdded",
			allow: prefixtest.Allow{ToolsAdded: true},
			next: []byte(`{
				"system": [{"type":"text","text":"sys1"}],
				"tools": [{"name":"Read","description":"d1","input_schema":{"type":"object"}}],
				"messages": [{"role":"user","content":[{"type":"text","text":"hi"}]}]
			}`),
			want: "tools shrank",
		},
		{
			name:  "existing tool mutated during tail append",
			allow: prefixtest.Allow{ToolsAdded: true},
			next: []byte(`{
				"system": [{"type":"text","text":"sys1"}],
				"tools": [{"name":"Read","description":"CHANGED","input_schema":{"type":"object"}},{"name":"Bash","description":"d2","input_schema":{"type":"object"}},{"name":"Grep","description":"d3","input_schema":{"type":"object"}}],
				"messages": [{"role":"user","content":[{"type":"text","text":"hi"}]}]
			}`),
			want: "tools[0] mutated",
		},
		{
			name: "unannounced system change",
			next: []byte(`{
				"system": [{"type":"text","text":"sys2"}],
				"tools": [{"name":"Read","description":"d1","input_schema":{"type":"object"}},{"name":"Bash","description":"d2","input_schema":{"type":"object"}}],
				"messages": [{"role":"user","content":[{"type":"text","text":"hi"}]}]
			}`),
			want: "system changed",
		},
		{
			name: "messages shrank without NewEpoch",
			next: []byte(`{
				"system": [{"type":"text","text":"sys1"}],
				"tools": [{"name":"Read","description":"d1","input_schema":{"type":"object"}},{"name":"Bash","description":"d2","input_schema":{"type":"object"}}],
				"messages": []
			}`),
			want: "messages shrank",
		},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			g := prefixtest.NewGuard()
			if _, err := g.Record(key, base, prefixtest.Allow{}); err != nil {
				t.Fatalf("base: %v", err)
			}
			_, err := g.Record(key, c.next, c.allow)
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("err = %v, want substring %q", err, c.want)
			}
		})
	}
}
