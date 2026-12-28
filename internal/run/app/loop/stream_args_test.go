package loop_test

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"testing"

	"github.com/mochyai/mochy/internal/llm"
	app "github.com/mochyai/mochy/internal/run/app/loop"
	"github.com/mochyai/mochy/internal/runevent"
	"github.com/mochyai/mochy/internal/toolrt"
)

// Ports TestAGUIStreamEncoder_PreservesToolArgumentFragments: whitespace and
// repeated fragments of streamed arguments reach the client verbatim (an
// altered option label once made the question card's answer fail checks).
// The arguments are the same bytes on the stream, in the committed history
// and as the tool's input, edge whitespace included.
func TestStreamArgsFragmentsVerbatim(t *testing.T) {
	t.Parallel()
	harnessesBoth(t, func(t *testing.T, newHarness harnessFactory) {
		tests := []struct {
			name      string
			fragments []string
		}{
			{"option spaces", []string{`{"questions":[{"question":"选择？","options":[{"label":"装`, " iterm", "2 ", "模块走 ", `API"},{"label":"拒绝"}]}]}`}},
			{"whitespace inside a string", []string{`{"text":"a`, " ", " ", `b"}`}},
			{"repeated text", []string{`{"text":"`, "哈", "哈", `"}`}},
			{"repeated closing braces", []string{`{"outer":{"inner":1`, "}", "}"}},
			{"edge whitespace in one fragment", []string{" \n\t" + `{"text":"a"}` + " \n"}},
			{"edge whitespace in its own fragments", []string{" ", `{"text":"a"}`, " ", "\n"}},
		}
		for _, tt := range tests {
			t.Run(tt.name, func(t *testing.T) {
				t.Parallel()
				raw := []*llm.Message{callChunk(0, "call_1", "read", tt.fragments[0])}
				for _, f := range tt.fragments[1:] {
					raw = append(raw, callChunk(0, "", "", f))
				}
				raw = append(raw, finish("tool_calls"))
				h := newHarness(t, turn{raw: raw}, turn{text: "done", stop: "stop"})
				var mu sync.Mutex
				var input string
				h.tool("read", idem, func(ctx context.Context, inv toolrt.Invocation) (toolrt.Outcome, error) {
					mu.Lock()
					input = inv.Args
					mu.Unlock()
					return reply("ok")(ctx, inv)
				})
				h.mustDrive(app.Ended)
				var got strings.Builder
				for _, c := range h.mem.Chunks() {
					if c.Event.Type == runevent.ToolCallArgs {
						got.WriteString(c.Event.Delta)
					}
				}
				want := strings.Join(tt.fragments, "")
				if got.String() != want {
					t.Fatalf("streamed arguments %q, want %q", got.String(), want)
				}
				if !json.Valid([]byte(got.String())) {
					t.Fatalf("invalid streamed JSON %s", got.String())
				}
				if args := h.mem.Nodes()[1].Msg.ToolCalls[0].Function.Arguments; args != want {
					t.Fatalf("committed arguments %q, want %q", args, want)
				}
				mu.Lock()
				defer mu.Unlock()
				if input != want {
					t.Fatalf("tool input %q, want %q", input, want)
				}
			})
		}
	})
}
