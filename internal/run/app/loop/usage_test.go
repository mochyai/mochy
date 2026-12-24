package loop_test

import (
	"encoding/json"
	"testing"

	"github.com/cloudwego/eino/schema"

	"github.com/mochyai/mochy/internal/msg/wire"
	app "github.com/mochyai/mochy/internal/run/app/loop"
	"github.com/mochyai/mochy/internal/runevent"
)

// withUsage is the last frame of a stream as model reports it: the
// round's merged usage, and the finish reason.
func withUsage(reason string, u schema.TokenUsage) *schema.Message {
	m := finish(reason)
	m.ResponseMeta.Usage = &u
	return m
}

var roundTokens = schema.TokenUsage{PromptTokens: 350, CompletionTokens: 12, TotalTokens: 362,
	PromptTokenDetails:      schema.PromptTokenDetails{CachedTokens: 300, CacheWriteTokens: 40},
	CompletionTokensDetails: schema.CompletionTokensDetails{ReasoningTokens: 5}}

var roundUsage = wire.TokenUsage{Input: 350, CacheRead: 300, CacheWrite: 40, Output: 12, Reasoning: 5, Total: 362}

// usageEvents lists the message_usage values on the stream, in order.
func usageEvents(t *testing.T, h *harness) []runevent.MessageUsage {
	t.Helper()
	var out []runevent.MessageUsage
	for _, c := range h.mem.Chunks() {
		if c.Event.Type != runevent.Custom || c.Event.Name != runevent.MessageUsageName {
			continue
		}
		var v runevent.MessageUsage
		if err := json.Unmarshal(c.Event.Value, &v); err != nil {
			t.Fatalf("message_usage value %s: %v", c.Event.Value, err)
		}
		out = append(out, v)
	}
	return out
}

func usage2wire(u runevent.Usage) wire.TokenUsage {
	return wire.TokenUsage{Input: u.Input, CacheRead: u.CacheRead, CacheWrite: u.CacheWrite, Output: u.Output,
		Reasoning: u.Reasoning, Total: u.Total}
}

// Port of TestAGUIStreamEncoder_MessageUsageEvent (model row 48): a
// committed round's usage is on its node and sent as message_usage under
// the node's id; a round without a usage report gets neither.
func TestRoundUsage(t *testing.T) {
	t.Parallel()
	harnesses(t, func(t *testing.T, newHarness harnessFactory) {
		cases := []struct {
			name  string
			turns []turn
			tools bool
			// want is the usage of each committed assistant node, nil for none.
			want []*wire.TokenUsage
		}{
			{name: "text round",
				turns: []turn{{raw: []*schema.Message{schema.AssistantMessage("hi", nil), withUsage("stop", roundTokens)}}},
				want:  []*wire.TokenUsage{&roundUsage}},
			{name: "tools-only round",
				turns: []turn{{raw: []*schema.Message{callChunk(0, "c1", "read", `{}`), withUsage("tool_calls", roundTokens)}},
					{raw: []*schema.Message{schema.AssistantMessage("done", nil), finish("stop")}}},
				tools: true, want: []*wire.TokenUsage{&roundUsage, nil}},
			{name: "empty round",
				turns: []turn{{raw: []*schema.Message{withUsage("stop", roundTokens)}}}},
		}
		for _, c := range cases {
			t.Run(c.name, func(t *testing.T) {
				t.Parallel()
				h := newHarness(t, c.turns...)
				if c.tools {
					h.tool("read", idem, reply("file"))
				}
				h.mustDrive(app.Ended)
				var nodes []string
				var got []*wire.TokenUsage
				for _, n := range h.mem.Nodes() {
					if n.Meta.Kind == wire.RoleAssistant {
						nodes, got = append(nodes, string(n.ID)), append(got, n.Meta.Usage)
					}
				}
				if len(got) != len(c.want) {
					t.Fatalf("%d assistant nodes, want %d", len(got), len(c.want))
				}
				var wantEvents []runevent.MessageUsage
				for i, w := range c.want {
					if (got[i] == nil) != (w == nil) || (w != nil && *got[i] != *w) {
						t.Fatalf("node %s usage %+v, want %+v", nodes[i], got[i], w)
					}
					if w != nil {
						wantEvents = append(wantEvents, runevent.MessageUsage{MessageID: nodes[i]})
					}
				}
				ev := usageEvents(t, h)
				if len(ev) != len(wantEvents) {
					t.Fatalf("message_usage events %+v, want %d", ev, len(wantEvents))
				}
				for i, e := range ev {
					if e.MessageID != wantEvents[i].MessageID || usage2wire(e.Usage) != roundUsage {
						t.Fatalf("message_usage %+v, want message %s usage %+v", e, wantEvents[i].MessageID, roundUsage)
					}
				}
			})
		}
	})
}

// The old history kept each assistant message's response_meta.finish_reason;
// a committed round's node carries the reason the model gave.
func TestRoundFinishReason(t *testing.T) {
	t.Parallel()
	harnesses(t, func(t *testing.T, newHarness harnessFactory) {
		h := newHarness(t,
			turn{raw: []*schema.Message{callChunk(0, "c1", "read", `{}`), finish("tool_calls")}},
			turn{raw: []*schema.Message{schema.AssistantMessage("done", nil), finish("stop")}})
		h.tool("read", idem, reply("file"))
		h.mustDrive(app.Ended)
		var got []string
		for _, n := range h.mem.Nodes() {
			if n.Meta.Kind == wire.RoleAssistant {
				got = append(got, n.Meta.FinishReason)
			}
		}
		if len(got) != 2 || got[0] != "tool_calls" || got[1] != "stop" {
			t.Fatalf("assistant finish reasons = %q, want [tool_calls stop]", got)
		}
	})
}
