package loop_test

import (
	"slices"
	"testing"

	"github.com/mochyai/mochy/internal/llm"
	app "github.com/mochyai/mochy/internal/run/app/loop"
	"github.com/mochyai/mochy/internal/runevent"
)

func TestHostileToolCallIDs(t *testing.T) {
	t.Parallel()
	harnesses(t, func(t *testing.T, newHarness harnessFactory) {
		h := newHarness(t,
			turn{raw: []*llm.Message{callChunk(0, "duplicate", "read", "{}"), callChunk(1, "duplicate", "read", "{}"), callChunk(2, "", "read", "{}"), finish("tool_calls")}},
			turn{raw: []*llm.Message{callChunk(0, "duplicate", "read", ""), finish("tool_calls")}},
			turn{text: "done"})
		h.tool("read", idem, reply("file"))
		h.mustDrive(app.Ended)
		var committed []string
		calls, results := map[string]bool{}, map[string]int{}
		check := func() {
			for id := range calls {
				if results[id] != 1 {
					t.Fatalf("call %s has %d results", id, results[id])
				}
			}
		}
		for _, n := range h.mem.Nodes() {
			if n.Msg.Role == llm.Assistant {
				check()
				calls, results = map[string]bool{}, map[string]int{}
				for _, c := range n.Msg.ToolCalls {
					if c.ID == "" || calls[c.ID] {
						t.Fatalf("non-unique call ID %q in %s", c.ID, n.ID)
					}
					calls[c.ID] = true
					committed = append(committed, c.ID)
				}
			} else if n.Msg.Role == llm.Tool {
				results[n.Msg.ToolCallID]++
			}
		}
		check()
		if !slices.Equal(idsOf(h, runevent.ToolCallStart), committed) || len(committed) != 4 || h.execCount("read") != 4 {
			t.Fatalf("stream IDs %v, committed %v, tool calls %d", idsOf(h, runevent.ToolCallStart), committed, h.execCount("read"))
		}
	})
}
