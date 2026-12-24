package protocol_test

import (
	"testing"

	"github.com/mochyai/mochy/internal/model/app"
	"github.com/mochyai/mochy/internal/model/domain"
	"github.com/mochyai/mochy/internal/testkit/fakeoai"
)

// A reply carries no Extra that only repeats one of its fields: no
// reasoning-content beside the Chat row's ReasoningContent, no cache-creation
// count beside the Messages API row's CacheWriteTokens. The reasoning and the
// count are there, and the other Extras stay.
func TestRepeatedExtrasDropped(t *testing.T) {
	t.Parallel()
	for _, stream := range []bool{true, false} {
		srv := fakeoai.New(t, fakeoai.Reply{Reasoning: []string{"think"}, Content: []string{"ok"}})
		m, err := call(t, newAttempt(t, srv, newUpstream(srv), app.ModelConfig{}), stream, hi())
		if err != nil {
			t.Fatal(err)
		}
		if _, ok := m.Extra["reasoning-content"]; ok || m.ReasoningContent != "think" || m.Extra["openai-request-id"] == nil {
			t.Errorf("chat stream=%v: reasoning %q, extras %v", stream, m.ReasoningContent, m.Extra)
		}
	}
	w := newNative(t, claudeEvents(
		`{"type":"message_start","message":{"id":"msg_test","type":"message","role":"assistant","model":"claude-test",`+
			`"content":[],"usage":{"input_tokens":1,"output_tokens":0,"cache_creation_input_tokens":40}}}`,
		`{"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}`,
		`{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"ok"}}`,
		`{"type":"content_block_stop","index":0}`,
		`{"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"output_tokens":1}}`,
		`{"type":"message_stop"}`))
	m, err := call(t, w.attempt(domain.FormatAnthropic, claudeCfg("claude-sonnet-5", "", false)), true, hi())
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := m.Extra["_eino_claude_cache_creation_input_tokens"]; ok ||
		m.ResponseMeta == nil || m.ResponseMeta.Usage.PromptTokenDetails.CacheWriteTokens != 40 {
		t.Errorf("claude: extras %v, meta %+v", m.Extra, m.ResponseMeta)
	}
}
