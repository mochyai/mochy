package loop_test

import (
	"testing"

	"github.com/mochyai/mochy/internal/llm"
	app "github.com/mochyai/mochy/internal/run/app/loop"
)

// A streamed call is stored with the index its stream gave it, as the
// provider sent it: not renumbered by its place in the reply, so indexes
// that skip a number stay as they are. The next round is shown the reply
// with the same indexes it is read back with, so a run and a reload send
// the model the same history.
func TestStreamedCallsKeepTheirStreamIndex(t *testing.T) {
	t.Parallel()
	harnesses(t, func(t *testing.T, newHarness harnessFactory) {
		h := newHarness(t,
			turn{raw: []*llm.Message{callChunk(2, "alpha", "read", `{}`), callChunk(5, "beta", "read", `{}`), finish("tool_calls")}},
			turn{text: "done", stop: "stop"})
		h.tool("read", idem, reply("file"))
		h.mustDrive(app.Ended)

		var got []int
		for _, c := range h.assistant(1).Msg.ToolCalls {
			if c.Index == nil {
				t.Fatalf("call %s stored without its stream index", c.ID)
			}
			got = append(got, *c.Index)
		}
		if len(got) != 2 || got[0] != 2 || got[1] != 5 {
			t.Fatalf("stored stream indexes = %v, want [2 5]", got)
		}
		var shown []int
		for _, m := range h.model.input(1) {
			for _, c := range m.ToolCalls {
				if c.Index == nil {
					t.Fatalf("round 2 was shown call %s without its stream index", c.ID)
				}
				shown = append(shown, *c.Index)
			}
		}
		if len(shown) != 2 || shown[0] != got[0] || shown[1] != got[1] {
			t.Fatalf("round 2 was shown indexes %v, want %v", shown, got)
		}
	})
}
