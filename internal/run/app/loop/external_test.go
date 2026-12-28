package loop_test

import (
	"context"
	"encoding/json"
	"slices"
	"sync"
	"testing"

	"github.com/mochyai/mochy/internal/llm"
	"github.com/mochyai/mochy/internal/msg"
	"github.com/mochyai/mochy/internal/msg/wire"
	app "github.com/mochyai/mochy/internal/run/app/loop"
	"github.com/mochyai/mochy/internal/runevent"
	"github.com/mochyai/mochy/internal/tool"
	"github.com/mochyai/mochy/internal/toolrt"
)

// Port of external_context_test.go TestExternalContextCapabilityMarksResults
// and chat_web_fetch_meta_test.go TestAttachWebFetchMeta: a result's
// external sources and display metadata are stored on its node, the
// sources as its annotations for downstream consumers; the display goes
// live in tool_result_metadata after the result and never to the model.
// A result without either stores and sends neither.
func TestToolResultSourcesAndDisplay(t *testing.T) {
	t.Parallel()
	harnesses(t, func(t *testing.T, newHarness harnessFactory) {
		h := newHarness(t, turn{calls: []llm.ToolCall{call("c1", "WebFetch", `{}`), call("c2", "Plain", `{}`)}}, turn{text: "done"})
		h.tool("WebFetch", idem, func(context.Context, toolrt.Invocation) (toolrt.Outcome, error) {
			return toolrt.Outcome{Result: &llm.ToolResult{Parts: []llm.ToolOutputPart{{Type: llm.ToolPartTypeText, Text: "# page"}}},
				Display: json.RawMessage(`{"web_fetch":{"title":"T","host":"e.x"}}`), Sources: []wire.SourceID{"web:x1"}}, nil
		})
		h.tool("Plain", idem, func(context.Context, toolrt.Invocation) (toolrt.Outcome, error) {
			return toolrt.Outcome{Result: &llm.ToolResult{Parts: []llm.ToolOutputPart{{Type: llm.ToolPartTypeText, Text: "ok"}}}}, nil
		})
		h.mustDrive(app.Ended)
		results := map[string]msg.Node{}
		for _, n := range h.mem.Nodes() {
			if n.Meta.Kind == wire.RoleTool {
				results[n.Msg.ToolCallID] = n
			}
		}
		fetched, plain := results["c1"], results["c2"]
		if !slices.Equal(fetched.Meta.Annotations.Sources, []wire.SourceID{"web:x1"}) ||
			string(fetched.Meta.Display) != `{"web_fetch":{"title":"T","host":"e.x"}}` || fetched.Msg.Content != "# page" {
			t.Fatalf("fetched node %+v", fetched.Meta)
		}
		if plain.Meta.Annotations.Sources != nil || plain.Meta.Display != nil {
			t.Fatalf("plain node %+v", plain.Meta)
		}
		stored, err := msg.ToWire(wire.NewRegistry(), fetched)
		if err != nil || !slices.Equal(stored.Annotations.Sources, []wire.SourceID{"web:x1"}) {
			t.Fatalf("stored %+v, %v", stored.Annotations, err)
		}
		meta := customs(h, runevent.ToolResultMetadataName)
		if len(meta) != 1 || string(meta[0]) != `{"tool_call_id":"c1","web_fetch":{"title":"T","host":"e.x"}}` {
			t.Fatalf("metadata %s", meta)
		}
		for _, m := range h.model.input(1) {
			if m.Role == llm.Tool && m.ToolCallID == "c1" && m.Content != "# page" {
				t.Fatalf("the model saw %q", m.Content)
			}
		}
	})
}

// Port of 9fe5a2d chat_usecase.go's background_task display: a receipt
// for a call that went to the background names its task in
// tool_result_metadata and on its stored node, next to what the tool's own
// display says, so the old frontend's card follows the task.
func TestReceiptNamesItsBackgroundTask(t *testing.T) {
	t.Parallel()
	harnesses(t, func(t *testing.T, newHarness harnessFactory) {
		h := newHarness(t, turn{calls: []llm.ToolCall{call("c1", "Bg", `{}`), call("c2", "Bg", `{"web":true}`)}}, turn{text: "done"})
		// Both calls write background receipts; Bg declares ConcurrentSafe: No,
		// so they settle in call order.
		var mu sync.Mutex
		execs := map[string]string{}
		h.tool("Bg", tool.Traits{Idempotent: tool.Yes, Yieldable: tool.Yes, ConcurrentSafe: tool.No}, func(_ context.Context, inv toolrt.Invocation) (toolrt.Outcome, error) {
			o := callOut("receipt", false)
			o.Deferred = &tool.Deferred{Kind: tool.DeferBackground, Exec: inv.Exec, Pos: inv.Pos, Handle: []byte("h")}
			mu.Lock()
			execs[inv.Args] = string(inv.Exec)
			mu.Unlock()
			if inv.Args != `{}` {
				o.Display = json.RawMessage(`{"web_fetch":{"host":"e.x"}}`)
			}
			return o, nil
		})
		h.mustDrive(app.Ended)
		task := func(args string) string {
			return `"background_task":{"task_id":"` + execs[args] + `","status":"running"}`
		}
		var got []string
		for _, m := range customs(h, runevent.ToolResultMetadataName) {
			got = append(got, string(m))
		}
		slices.Sort(got)
		want := []string{`{"tool_call_id":"c1",` + task(`{}`) + `}`, `{"tool_call_id":"c2",` + task(`{"web":true}`) + `,"web_fetch":{"host":"e.x"}}`}
		if !slices.Equal(got, want) {
			t.Fatalf("metadata %s, want %s", got, want)
		}
		for _, n := range h.mem.Nodes() {
			if n.Msg.ToolCallID == "c2" && string(n.Meta.Display) != `{`+task(`{"web":true}`)+`,"web_fetch":{"host":"e.x"}}` {
				t.Fatalf("stored display %s", n.Meta.Display)
			}
		}
	})
}
