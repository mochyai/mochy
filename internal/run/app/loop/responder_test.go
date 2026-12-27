package loop_test

import (
	"context"
	"testing"

	"github.com/mochyai/mochy/internal/llm"
	"github.com/mochyai/mochy/internal/msg/wire"
	app "github.com/mochyai/mochy/internal/run/app/loop"
)

// Every assistant node carries who answered: the attempt config's preset,
// mode and catalog model (code:conversation#17); other nodes only the run.
func TestAssistantNodesStampTheResponder(t *testing.T) {
	t.Parallel()
	harnesses(t, func(t *testing.T, newHarness harnessFactory) {
		h := newHarness(t, turn{calls: []llm.ToolCall{call("c1", "read", "{}")}, stop: "tool_calls"}, turn{text: "done", stop: "stop"})
		h.tool("read", idem, reply("file"))
		cfg := app.AttemptConfig{Agent: "writer", Mode: "agent", Model: "m1", Instructions: h.system}
		spec := app.AttemptSpec{Run: "r1", Exec: "rx1", Owner: "o1", Tree: "t1", Branch: "b1", RootRun: "r1", Lease: h.mem.TakeLease(), Config: cfg}
		res, err := h.driver().Drive(context.Background(), app.DriveInput{Spec: spec})
		if err != nil || res.Kind != app.Ended {
			t.Fatalf("Drive = %+v, %v", res, err)
		}
		want := wire.Origin{Run: "r1", Agent: "writer", Mode: "agent", Model: "m1"}
		assistants := 0
		for _, n := range h.mem.Nodes() {
			switch n.Meta.Kind {
			case wire.RoleAssistant:
				assistants++
				if n.Meta.Origin != want {
					t.Errorf("assistant %s origin = %+v, want %+v", n.ID, n.Meta.Origin, want)
				}
			case wire.RoleTool:
				if n.Meta.Origin != (wire.Origin{Run: "r1"}) {
					t.Errorf("tool %s origin = %+v", n.ID, n.Meta.Origin)
				}
			}
		}
		if assistants != 2 {
			t.Errorf("%d assistant nodes, want 2", assistants)
		}
	})
}
