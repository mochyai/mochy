package loop_test

import (
	"encoding/json"
	"maps"
	"slices"
	"strings"
	"testing"

	"github.com/cloudwego/eino/schema"

	"github.com/mochyai/mochy/internal/msg"
	app "github.com/mochyai/mochy/internal/run/app/loop"
)

// frames is a reply with everything the commit rewrites: reasoning under an
// untimed mark, text both as Content and as a part, an inline image, a call
// with no id and no arguments, usage and a finish reason.
func frames() []*schema.Message {
	thought := &schema.Message{Role: schema.Assistant, ReasoningContent: "thinking",
		Extra: map[string]any{msg.UntimedStreamKey: true, "provider": "p"}}
	end := finish("tool_calls")
	end.ResponseMeta.Usage = &schema.TokenUsage{PromptTokens: 10, CompletionTokens: 3}
	return []*schema.Message{thought, imageChunk("a red circle"), callChunk(0, "", "read", ""), end}
}

// snapshot is the JSON of each frame, less the message id eino stamps into
// the first frame's Extra itself.
func snapshot(t *testing.T, fs []*schema.Message) []string {
	t.Helper()
	out := make([]string, len(fs))
	for i, f := range fs {
		c := *f
		c.Extra = maps.Clone(f.Extra)
		delete(c.Extra, "_eino_msg_id")
		b, err := json.Marshal(c)
		if err != nil {
			t.Fatal(err)
		}
		out[i] = string(b)
	}
	return out
}

// Committing a round rewrites what the model said (call ids and empty
// arguments normalised, inline images stored by key, the untimed mark
// dropped), but only in the copy it keeps: the frames the model served
// stay what they were, whether the round was committed whole or kept as a
// replaced attempt.
func TestCommitLeavesTheFramesTheModelServedAlone(t *testing.T) {
	t.Parallel()
	harnesses(t, func(t *testing.T, newHarness harnessFactory) {
		t.Run("whole round", func(t *testing.T) {
			t.Parallel()
			fs := frames()
			before := snapshot(t, fs)
			h := newHarness(t, turn{raw: fs}, turn{text: "done", stop: "stop"})
			h.tool("read", idem, reply("ok"))
			h.mustDrive(app.Ended)
			if after := snapshot(t, fs); !slices.Equal(after, before) {
				t.Fatalf("frames changed:\n%s\nwas\n%s", strings.Join(after, "\n"), strings.Join(before, "\n"))
			}
			n := h.mem.Nodes()[1]
			if len(n.Msg.ToolCalls) != 1 || n.Msg.ToolCalls[0].ID == "" || n.Msg.ToolCalls[0].Function.Arguments != "{}" {
				t.Fatalf("committed calls %+v: the rewrite this test guards did not happen", n.Msg.ToolCalls)
			}
			i := slices.IndexFunc(n.Msg.AssistantGenMultiContent, func(p schema.MessageOutputPart) bool { return p.Image != nil })
			if i < 0 {
				t.Fatalf("committed parts %+v: missing image", n.Msg.AssistantGenMultiContent)
			}
			imgPart := n.Msg.AssistantGenMultiContent[i]
			if key, ok := msg.OutputBlobKey(imgPart); imgPart.Image.Base64Data != nil || imgPart.Image.URL != nil || !ok || key == "" {
				t.Fatalf("committed parts %+v: the image was not stored by key", n.Msg.AssistantGenMultiContent)
			}
		})
		t.Run("replaced attempt", func(t *testing.T) {
			t.Parallel()
			fs := frames()[:3]
			before := snapshot(t, fs)
			h := newHarness(t, turn{raw: fs, streamErr: errReset}, turn{text: "whole"})
			retrying(h)
			h.tool("read", idem, reply("must not execute"))
			h.mustDrive(app.Ended)
			if after := snapshot(t, fs); !slices.Equal(after, before) {
				t.Fatalf("frames changed:\n%s\nwas\n%s", strings.Join(after, "\n"), strings.Join(before, "\n"))
			}
			// An archived attempt keeps its arguments as streamed, but its calls
			// get committed ids.
			if n := h.mem.Nodes()[1]; !n.Meta.Superseded || len(n.Msg.ToolCalls) != 1 || n.Msg.ToolCalls[0].ID == "" || n.Msg.ToolCalls[0].Function.Arguments != "" {
				t.Fatalf("archived %+v, calls %+v: the rewrite this test guards did not happen", n.Meta, n.Msg.ToolCalls)
			}
		})
	})
}
