package anthropic

import (
	"testing"

	"github.com/cloudwego/eino/schema"

	"github.com/mochyai/mochy/internal/model/app"
)

func TestClaudeStreamSalvageAndSafety(t *testing.T) {
	t.Parallel()
	t.Run("inline message_start bad UTF-8 taints inline tool_use", func(t *testing.T) {
		var emitted []*schema.Message
		s := newClaudeStream(func(m *schema.Message) { emitted = append(emitted, m) }, false, "req-1")
		raw := append([]byte(`{"type":"message_start","message":{"id":"m1","content":[{"type":"tool_use","id":"t1","name":"Write","input":{"path":"`), 0xff)
		raw = append(raw, []byte(`"}}]}}`)...)
		if _, err := s.handle(raw); err != nil {
			t.Fatal(err)
		}
		s.onAbort()
		for _, m := range emitted {
			if _, ok := m.Extra[app.StreamSplitKey]; ok {
				t.Fatalf("corrupt inline tool_use must not salvage: %+v", m.Extra)
			}
		}
	})

	t.Run("Remnant bad UTF-8 does not taint clean Keep prefix", func(t *testing.T) {
		var split *app.StreamSplit
		s := newClaudeStream(func(m *schema.Message) {
			if sp, ok := m.Extra[app.StreamSplitKey].(*app.StreamSplit); ok {
				split = sp
			}
		}, false, "req-2")
		evs := [][]byte{
			[]byte(`{"type":"content_block_start","index":0,"content_block":{"type":"tool_use","id":"t0","name":"Read","input":{}}}`),
			[]byte(`{"type":"content_block_delta","index":0,"delta":{"type":"input_json_delta","partial_json":"{\"path\":\"a\"}"}}`),
			[]byte(`{"type":"content_block_stop","index":0}`),
			[]byte(`{"type":"content_block_start","index":1,"content_block":{"type":"tool_use","id":"t1","name":"Write","input":{}}}`),
			append(append([]byte(`{"type":"content_block_delta","index":1,"delta":{"type":"input_json_delta","partial_json":"{\"text\":\"`), 0xfe), []byte(`"}}`)...),
		}
		for _, ev := range evs {
			if _, err := s.handle(ev); err != nil {
				t.Fatal(err)
			}
		}
		s.onAbort()
		if split == nil || split.Keep == nil || len(split.Keep.ToolCalls) != 1 || split.Keep.ToolCalls[0].ID != "t0" {
			t.Fatalf("want Keep=[t0], got %+v", split)
		}
		if split.Remnant == nil || len(split.Remnant.ToolCalls) != 1 || split.Remnant.ToolCalls[0].ID != "t1" {
			t.Fatalf("want Remnant=[t1], got %+v", split)
		}
	})

	t.Run("transport cut with thinking only in Remnant marks Keep claudeBlocks Lost=true", func(t *testing.T) {
		var split *app.StreamSplit
		s := newClaudeStream(func(m *schema.Message) {
			if sp, ok := m.Extra[app.StreamSplitKey].(*app.StreamSplit); ok {
				split = sp
			}
		}, false, "req-3")
		s.prefix = "sha256:lost-prefix"
		for _, ev := range []string{
			`{"type":"content_block_start","index":0,"content_block":{"type":"tool_use","id":"t0","name":"Read","input":{}}}`,
			`{"type":"content_block_delta","index":0,"delta":{"type":"input_json_delta","partial_json":"{}"}}`,
			`{"type":"content_block_stop","index":0}`,
			`{"type":"content_block_start","index":1,"content_block":{"type":"thinking","thinking":""}}`,
			`{"type":"content_block_delta","index":1,"delta":{"type":"thinking_delta","thinking":"half thought"}}`,
		} {
			if _, err := s.handle([]byte(ev)); err != nil {
				t.Fatal(err)
			}
		}
		s.onAbort()
		if split == nil || split.Keep == nil {
			t.Fatalf("want split, got nil")
		}
		if len(split.Keep.ToolCalls) != 1 || split.Keep.ToolCalls[0].Function.Arguments != "{}" {
			t.Fatalf("zero-arg closed tool_use args = %+v", split.Keep.ToolCalls)
		}
		cb, ok := split.Keep.Extra[claudeBlocksKey].(claudeBlocks)
		if !ok || !cb.Lost {
			t.Fatalf("want claudeBlocks{Lost:true}, got %+v", split.Keep.Extra)
		}
		if _, hasPrefix := split.Keep.Extra[claudePrefixKey]; hasPrefix {
			t.Fatalf("lost Keep unexpectedly carries claude_prefix: %+v", split.Keep.Extra)
		}
	})

	t.Run("max_tokens with thinking in Keep and only text in Remnant preserves signature", func(t *testing.T) {
		var split *app.StreamSplit
		s := newClaudeStream(func(m *schema.Message) {
			if sp, ok := m.Extra[app.StreamSplitKey].(*app.StreamSplit); ok {
				split = sp
			}
		}, false, "req-4")
		s.prefix = "sha256:kept-prefix"
		for _, ev := range []string{
			`{"type":"content_block_start","index":0,"content_block":{"type":"thinking","thinking":""}}`,
			`{"type":"content_block_delta","index":0,"delta":{"type":"thinking_delta","thinking":"plan"}}`,
			`{"type":"content_block_delta","index":0,"delta":{"type":"signature_delta","signature":"sig-1"}}`,
			`{"type":"content_block_stop","index":0}`,
			`{"type":"content_block_start","index":1,"content_block":{"type":"tool_use","id":"t0","name":"Read","input":{}}}`,
			`{"type":"content_block_stop","index":1}`,
			`{"type":"content_block_start","index":2,"content_block":{"type":"text","text":""}}`,
			`{"type":"content_block_delta","index":2,"delta":{"type":"text_delta","text":"cut off"}}`,
			`{"type":"message_delta","delta":{"stop_reason":"max_tokens"}}`,
		} {
			if _, err := s.handle([]byte(ev)); err != nil {
				t.Fatal(err)
			}
		}
		if split == nil || split.Keep == nil || len(split.Keep.ToolCalls) != 1 {
			t.Fatalf("want split Keep=[t0], got %+v", split)
		}
		if split.Keep.ToolCalls[0].Function.Arguments != "{}" {
			t.Fatalf("closed zero-arg tool_use args = %q, want {}", split.Keep.ToolCalls[0].Function.Arguments)
		}
		if sig, _ := split.Keep.Extra[claudeSignature].(string); sig != "sig-1" {
			t.Fatalf("Keep signature = %v, want sig-1", split.Keep.Extra)
		}
		if pref, _ := split.Keep.Extra[claudePrefixKey].(string); pref != "sha256:kept-prefix" {
			t.Fatalf("Keep claude_prefix = %v, want sha256:kept-prefix", split.Keep.Extra)
		}
	})

	t.Run("refusal vetoes salvage", func(t *testing.T) {
		var split *app.StreamSplit
		s := newClaudeStream(func(m *schema.Message) {
			if sp, ok := m.Extra[app.StreamSplitKey].(*app.StreamSplit); ok {
				split = sp
			}
		}, false, "req-5")
		for _, ev := range []string{
			`{"type":"content_block_start","index":0,"content_block":{"type":"tool_use","id":"t0","name":"Read","input":{}}}`,
			`{"type":"content_block_stop","index":0}`,
			`{"type":"message_delta","delta":{"stop_reason":"refusal"}}`,
		} {
			if _, err := s.handle([]byte(ev)); err != nil {
				t.Fatal(err)
			}
		}
		if split != nil {
			t.Fatalf("want nil split on refusal, got %+v", split)
		}
	})

	t.Run("out-of-order block indices cut at first unstopped canonical index", func(t *testing.T) {
		var split *app.StreamSplit
		s := newClaudeStream(func(m *schema.Message) {
			if sp, ok := m.Extra[app.StreamSplitKey].(*app.StreamSplit); ok {
				split = sp
			}
		}, false, "req-ooo")
		for _, ev := range []string{
			`{"type":"content_block_start","index":1,"content_block":{"type":"tool_use","id":"t1","name":"Write","input":{}}}`,
			`{"type":"content_block_delta","index":1,"delta":{"type":"input_json_delta","partial_json":"{\"a\":1}"}}`,
			`{"type":"content_block_stop","index":1}`,
			`{"type":"content_block_start","index":0,"content_block":{"type":"tool_use","id":"t0","name":"Read","input":{}}}`,
		} {
			if _, err := s.handle([]byte(ev)); err != nil {
				t.Fatal(err)
			}
		}
		s.onAbort()
		if split != nil {
			t.Fatalf("unstopped index=0 must block index=1 from Keep, got %+v", split)
		}
	})
}

func TestClaudeSalvageReviewRegressions(t *testing.T) {
	t.Parallel()
	t.Run("claude citations_delta on tool_use vetoes salvage and refusal+readErr is terminal", func(t *testing.T) {
		var split *app.StreamSplit
		s := newClaudeStream(func(m *schema.Message) {
			if sp, ok := m.Extra[app.StreamSplitKey].(*app.StreamSplit); ok {
				split = sp
			}
		}, false, "req-cit")
		for _, ev := range []string{
			`{"type":"content_block_start","index":0,"content_block":{"type":"tool_use","id":"t0","name":"Write","input":{}}}`,
			`{"type":"content_block_delta","index":0,"delta":{"type":"input_json_delta","partial_json":"{\"a\":1}"}}`,
			`{"type":"content_block_delta","index":0,"delta":{"type":"citations_delta","citation":{"type":"char_location"}}}`,
			`{"type":"content_block_stop","index":0}`,
		} {
			if _, err := s.handle([]byte(ev)); err != nil {
				t.Fatal(err)
			}
		}
		if s.onAbort() {
			t.Fatal("non-refusal abort must return false")
		}
		if split != nil {
			t.Fatalf("citations_delta on tool_use must veto salvage, got %+v", split)
		}
		// Refusal followed by onAbort returns true so pumpEvents suppresses retryable read error.
		s2 := newClaudeStream(func(*schema.Message) {}, false, "req-ref")
		if _, err := s2.handle([]byte(`{"type":"message_delta","delta":{"stop_reason":"refusal"}}`)); err != nil {
			t.Fatal(err)
		}
		if !s2.onAbort() {
			t.Fatal("refusal onAbort must return true to suppress read error retry")
		}
	})
}
