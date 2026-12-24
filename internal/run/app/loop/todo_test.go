package loop_test

import (
	"context"
	"encoding/json"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/cloudwego/eino/schema"

	"github.com/mochyai/mochy/internal/msg"
	"github.com/mochyai/mochy/internal/msg/wire"
	app "github.com/mochyai/mochy/internal/run/app/loop"
	"github.com/mochyai/mochy/internal/runevent"
	"github.com/mochyai/mochy/internal/tool"
	"github.com/mochyai/mochy/internal/toolrt"
	toolsapp "github.com/mochyai/mochy/internal/tools/app"
	toolsdomain "github.com/mochyai/mochy/internal/tools/domain"
)

var todoWriteTraits = tool.Traits{
	Idempotent:     tool.Yes,
	Yieldable:      tool.No,
	ConcurrentSafe: tool.Yes,
	Group:          toolsapp.GroupTodo,
	NoSpill:        true,
}

func runTodoWrite(inv toolrt.Invocation) (toolrt.Outcome, error) {
	tr, err := toolsdomain.ApplyTodoJSON(inv.Scope.Todos, inv.Args)
	if err != nil {
		return callOut(err.Error(), true), nil
	}
	raw, err := json.Marshal(map[string]any{toolsdomain.TodoDisplayKey: tr.Display()})
	if err != nil {
		return toolrt.Outcome{}, err
	}
	o := callOut(toolsdomain.FormatTodoResult(tr), false)
	o.Display = raw
	return o, nil
}

type todoMetaEvent struct {
	ToolCallID string                  `json:"tool_call_id"`
	Todo       toolsdomain.TodoDisplay `json:"todo"`
}

func findToolNode(t *testing.T, h *harness, callID string) msg.Node {
	t.Helper()
	for _, n := range h.mem.Nodes() {
		if n.Meta.Kind == wire.RoleTool && n.Msg.ToolCallID == callID {
			return n
		}
	}
	t.Fatalf("missing committed RoleTool node for call %q", callID)
	return msg.Node{}
}

func TestTodoWriteParallelWithReadPersistsDisplayAndMetadata(t *testing.T) {
	t.Parallel()
	harnesses(t, func(t *testing.T, newHarness harnessFactory) {
		initArgs := `{"todos":[{"content":"Inspect handler","status":"in_progress"},{"content":"Update tests","status":"pending"}]}`
		h := newHarness(t,
			turn{calls: []schema.ToolCall{
				call("c_init", toolsdomain.ToolUpdatePlan, initArgs),
				call("c_read1", toolsdomain.ToolRead, `{"file_path":"/a.go"}`),
			}, stop: "tool_calls"},
			turn{calls: []schema.ToolCall{
				call("c_adv1", toolsdomain.ToolUpdatePlan, `{"advance":true}`),
				call("c_read2", toolsdomain.ToolRead, `{"file_path":"/a_test.go"}`),
			}, stop: "tool_calls"},
			turn{calls: []schema.ToolCall{
				call("c_adv2", toolsdomain.ToolUpdatePlan, `{"advance":true}`),
			}, stop: "tool_calls"},
			turn{text: "all done", stop: "stop"},
		)
		h.tool(toolsdomain.ToolUpdatePlan, todoWriteTraits, func(_ context.Context, inv toolrt.Invocation) (toolrt.Outcome, error) {
			return runTodoWrite(inv)
		})
		h.tool(toolsdomain.ToolRead, safeRead, reply("file contents"))

		h.mustDrive(app.Ended)

		// Verify committed result texts and persisted Node.Display snapshots.
		checks := []struct {
			callID      string
			wantText    string
			wantAction  toolsdomain.TodoAction
			wantActive  int
			wantStarted int
		}{
			{"c_init", "Plan shown (2 steps; active: #1 Inspect handler).", toolsdomain.TodoActionInit, 1, 1},
			{"c_adv1", "Step #1 completed; now on #2: Update tests.", toolsdomain.TodoActionAdvance, 2, 2},
			{"c_adv2", "All 2 steps completed. Write your closing response to the user now.", toolsdomain.TodoActionComplete, 0, 0},
		}
		for _, tc := range checks {
			n := findToolNode(t, h, tc.callID)
			if n.Msg.Content != tc.wantText {
				t.Fatalf("%s result = %q, want %q", tc.callID, n.Msg.Content, tc.wantText)
			}
			var disp struct {
				Todo toolsdomain.TodoDisplay `json:"todo"`
			}
			if err := json.Unmarshal(n.Meta.Display, &disp); err != nil {
				t.Fatalf("%s unmarshal display %s: %v", tc.callID, n.Meta.Display, err)
			}
			if disp.Todo.Action != tc.wantAction || len(disp.Todo.Todos) != 2 {
				t.Fatalf("%s display = %+v, want action %q with 2 items", tc.callID, disp.Todo, tc.wantAction)
			}
			gotActive := 0
			if disp.Todo.Active != nil {
				gotActive = disp.Todo.Active.Step
			}
			if gotActive != tc.wantActive {
				t.Fatalf("%s display active = %d, want %d", tc.callID, gotActive, tc.wantActive)
			}
			gotStarted := 0
			if disp.Todo.Started != nil {
				gotStarted = disp.Todo.Started.Step
			}
			if gotStarted != tc.wantStarted {
				t.Fatalf("%s display started = %d, want %d", tc.callID, gotStarted, tc.wantStarted)
			}
		}

		// Verify tool_result_metadata events carry "todo" for all 3 update_plan calls.
		metas := customs(h, runevent.ToolResultMetadataName)
		if len(metas) != 3 {
			t.Fatalf("tool_result_metadata count = %d, want 3", len(metas))
		}
		byCall := map[string]toolsdomain.TodoDisplay{}
		for _, raw := range metas {
			var ev todoMetaEvent
			if err := json.Unmarshal(raw, &ev); err != nil {
				t.Fatalf("unmarshal tool_result_metadata %s: %v", raw, err)
			}
			byCall[ev.ToolCallID] = ev.Todo
		}
		for _, tc := range checks {
			got, ok := byCall[tc.callID]
			if !ok {
				t.Fatalf("missing tool_result_metadata for %q", tc.callID)
			}
			if got.Action != tc.wantAction || len(got.Todos) != 2 {
				t.Fatalf("metadata[%s] = %+v, want action %q with 2 items", tc.callID, got, tc.wantAction)
			}
		}
	})
}

func TestTodoWriteSameRoundMultipleCallsFoldDeterministically(t *testing.T) {
	t.Parallel()
	harnesses(t, func(t *testing.T, newHarness harnessFactory) {
		initArgs := `{"todos":[{"content":"Step A","status":"in_progress"},{"content":"Step B","status":"pending"},{"content":"Step C","status":"pending"}]}`
		h := newHarness(t,
			turn{calls: []schema.ToolCall{
				call("c0", toolsdomain.ToolUpdatePlan, initArgs),
				call("c1", toolsdomain.ToolUpdatePlan, `{"advance":true}`),
				call("c2", toolsdomain.ToolUpdatePlan, `{"advance":true}`),
			}, stop: "tool_calls"},
			turn{text: "done", stop: "stop"},
		)
		// Synchronize so c1 and c2 start executing before c0 finishes, exercising
		// concurrent same-round folding under -race.
		var entered atomic.Int32
		allEntered := make(chan struct{})
		var closeOnce sync.Once
		h.tool(toolsdomain.ToolUpdatePlan, todoWriteTraits, func(ctx context.Context, inv toolrt.Invocation) (toolrt.Outcome, error) {
			if entered.Add(1) == 3 {
				closeOnce.Do(func() { close(allEntered) })
			}
			select {
			case <-allEntered:
			case <-ctx.Done():
				return toolrt.Outcome{}, ctx.Err()
			}
			return runTodoWrite(inv)
		})

		h.mustDrive(app.Ended)

		want := map[string]string{
			"c0": "Plan shown (3 steps; active: #1 Step A).",
			"c1": "Step #1 completed; now on #2: Step B.",
			"c2": "Step #2 completed; now on #3: Step C.",
		}
		for id, text := range want {
			n := findToolNode(t, h, id)
			if n.Msg.Content != text {
				t.Fatalf("%s result = %q, want %q", id, n.Msg.Content, text)
			}
		}
	})
}

func TestTodoWriteTakeoverDoesNotDoubleApplyEarlierSameRoundAdvance(t *testing.T) {
	t.Parallel()

	t.Run("committed earlier advance is not double-applied on redispatch", func(t *testing.T) {
		t.Parallel()
		harnesses(t, func(t *testing.T, newHarness harnessFactory) {
			initArgs := `{"todos":[{"content":"Step 1","status":"in_progress"},{"content":"Step 2","status":"pending"},{"content":"Step 3","status":"pending"}]}`
			h := newHarness(t,
				turn{calls: []schema.ToolCall{
					call("c_init", toolsdomain.ToolUpdatePlan, initArgs),
				}, stop: "tool_calls"},
				turn{calls: []schema.ToolCall{
					call("c_adv0", toolsdomain.ToolUpdatePlan, `{"advance":true}`),
					call("c_adv1", toolsdomain.ToolUpdatePlan, `{"advance":true}`),
				}, stop: "tool_calls"},
				turn{text: "done", stop: "stop"},
			)

			// Force c_adv0 to finish and commit before c_adv1 returns ErrFenced,
			// so attempt 1 leaves c_adv0 committed in history and c_adv1 open.
			adv0Done := make(chan struct{})
			var adv0Closed sync.Once
			var adv1Runs atomic.Int32
			h.tool(toolsdomain.ToolUpdatePlan, todoWriteTraits, func(_ context.Context, inv toolrt.Invocation) (toolrt.Outcome, error) {
				if inv.Scope.Call == "c_adv1" && adv1Runs.Add(1) == 1 {
					<-adv0Done
					return toolrt.Outcome{}, app.ErrFenced
				}
				o, err := runTodoWrite(inv)
				if inv.Scope.Call == "c_adv0" {
					adv0Closed.Do(func() { close(adv0Done) })
				}
				return o, err
			})

			h.mustDrive(app.LeaseLost)

			// Verify c_adv0 committed on attempt 1 while c_adv1 is still open.
			n0 := findToolNode(t, h, "c_adv0")
			if n0.Msg.Content != "Step #1 completed; now on #2: Step 2." {
				t.Fatalf("attempt 1 c_adv0 result = %q", n0.Msg.Content)
			}

			// Attempt 2 takes over and redispatches c_adv1: must advance #2 -> #3,
			// NOT double-apply c_adv0 and complete #3.
			h.mustDrive(app.Ended)
			n1 := findToolNode(t, h, "c_adv1")
			if n1.Msg.Content != "Step #2 completed; now on #3: Step 3." {
				t.Fatalf("takeover c_adv1 result = %q, want Step #2 completed; now on #3: Step 3.", n1.Msg.Content)
			}
		})
	})

	t.Run("committed earlier failed update_plan is skipped on redispatch", func(t *testing.T) {
		t.Parallel()
		harnesses(t, func(t *testing.T, newHarness harnessFactory) {
			initArgs := `{"todos":[{"content":"Step 1","status":"in_progress"},{"content":"Step 2","status":"pending"}]}`
			h := newHarness(t,
				turn{calls: []schema.ToolCall{
					call("c_init", toolsdomain.ToolUpdatePlan, initArgs),
				}, stop: "tool_calls"},
				turn{calls: []schema.ToolCall{
					call("c_fail", toolsdomain.ToolUpdatePlan, `{"advance":true}`),
					call("c_next", toolsdomain.ToolUpdatePlan, `{"advance":true}`),
				}, stop: "tool_calls"},
				turn{text: "done", stop: "stop"},
			)

			failDone := make(chan struct{})
			var failClosed sync.Once
			var nextRuns atomic.Int32
			h.tool(toolsdomain.ToolUpdatePlan, todoWriteTraits, func(_ context.Context, inv toolrt.Invocation) (toolrt.Outcome, error) {
				if inv.Scope.Call == "c_fail" {
					failClosed.Do(func() { close(failDone) })
					return callOut("simulated failure", true), nil
				}
				if inv.Scope.Call == "c_next" && nextRuns.Add(1) == 1 {
					<-failDone
					return toolrt.Outcome{}, app.ErrFenced
				}
				return runTodoWrite(inv)
			})

			h.mustDrive(app.LeaseLost)
			h.mustDrive(app.Ended)

			nNext := findToolNode(t, h, "c_next")
			if nNext.Msg.Content != "Step #1 completed; now on #2: Step 2." {
				t.Fatalf("takeover c_next result = %q, want Step #1 completed; now on #2: Step 2.", nNext.Msg.Content)
			}
		})
	})
}
