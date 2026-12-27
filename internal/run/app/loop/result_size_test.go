package loop_test

import (
	"context"
	"strings"
	"testing"

	"github.com/mochyai/mochy/internal/llm"
	"github.com/mochyai/mochy/internal/msg"
	"github.com/mochyai/mochy/internal/msg/wire"
	app "github.com/mochyai/mochy/internal/run/app/loop"
	domain "github.com/mochyai/mochy/internal/run/domain/loop"
	"github.com/mochyai/mochy/internal/tool"
	"github.com/mochyai/mochy/internal/toolrt"
	toolsdomain "github.com/mochyai/mochy/internal/tools/domain"
)

// A tool that bounds its own result and is never spilled may return as
// much as its own limit allows, Read's 120 KiB the largest: the call ends
// with that result whole and the run goes on, as the old tools did. The
// execution's result slot sets no lower bound of its own that would turn
// such a result into a failed run.
func TestLargestUnspilledResultEndsItsCall(t *testing.T) {
	t.Parallel()
	harnesses(t, func(t *testing.T, newHarness harnessFactory) {
		h := newHarness(t,
			turn{calls: []llm.ToolCall{call("c1", "Read", `{}`)}},
			turn{text: "done", stop: "stop"})
		h.tool("Read", tool.Traits{NoSpill: true, ConcurrentSafe: tool.Yes}, bulk(toolsdomain.MaxReadContent))
		res := h.mustDrive(app.Ended)
		if res.Outcome.Kind != domain.OutcomeDone {
			t.Fatalf("outcome %+v, want done", res.Outcome)
		}
		n, ok := h.toolNodes()["Read"]
		if !ok {
			t.Fatal("no Read result committed")
		}
		if got := n.Msg.Content; got != strings.Repeat("r", toolsdomain.MaxReadContent) {
			t.Fatalf("Read result is %d bytes, want %d", len(got), toolsdomain.MaxReadContent)
		}
	})
}

// A result saved to a file names that file, and the tool that saved it, to
// every later call that sees the result: a web run without the file tools
// may Read exactly the files its web results went to.
func TestSavedResultReachesLaterCalls(t *testing.T) {
	t.Parallel()
	const saved = "/tmp/tool-results/e_fetch.txt"
	harnesses(t, func(t *testing.T, newHarness harnessFactory) {
		h := newHarness(t,
			turn{calls: []llm.ToolCall{call("c1", "WebFetch", `{}`)}},
			turn{calls: []llm.ToolCall{call("c2", "Read", `{}`)}},
			turn{text: "done", stop: "stop"})
		h.tool("WebFetch", tool.Traits{NoSpill: true, ConcurrentSafe: tool.Yes}, func(context.Context, toolrt.Invocation) (toolrt.Outcome, error) {
			return toolrt.Outcome{Result: &llm.ToolResult{Parts: []llm.ToolOutputPart{{Type: llm.ToolPartTypeText, Text: "preview"}}},
				Spill: &tool.SpillRef{Path: saved, Bytes: 9}}, nil
		})
		var seen tool.ToolName
		h.tool("Read", tool.Traits{NoSpill: true, ConcurrentSafe: tool.Yes}, func(_ context.Context, inv toolrt.Invocation) (toolrt.Outcome, error) {
			seen = inv.Files.SavedBy(saved)
			return toolrt.Outcome{Result: &llm.ToolResult{Parts: []llm.ToolOutputPart{{Type: llm.ToolPartTypeText, Text: "ok"}}}}, nil
		})
		h.mustDrive(app.Ended)
		if seen != "WebFetch" {
			t.Fatalf("Read saw %q as the tool that saved %s, want WebFetch", seen, saved)
		}
	})
}

// A spilled tool result attached as a wire.File resolves its pending
// attachment:/<node_id>/0 reference on commit, stores the wire.File on the
// committed tool node, and NEVER sends that file attachment in upstream model
// context on subsequent turns.
func TestSpilledAttachmentResolvedAndExcludedFromModelContext(t *testing.T) {
	t.Parallel()
	harnesses(t, func(t *testing.T, newHarness harnessFactory) {
		h := newHarness(t,
			turn{calls: []llm.ToolCall{call("c1", "WebFetch", `{}`)}},
			turn{text: "done", stop: "stop"})
		pending := wire.PendingAttachmentRef(0)
		h.tool("WebFetch", tool.Traits{NoSpill: true, ConcurrentSafe: tool.Yes}, func(context.Context, toolrt.Invocation) (toolrt.Outcome, error) {
			return toolrt.Outcome{
				Result: &llm.ToolResult{Parts: []llm.ToolOutputPart{
					{Type: llm.ToolPartTypeText, Text: "Output too large; saved to: " + pending},
					msg.ToolFilePart("u/o1/spill1", "tool-result.txt", "text/plain; charset=utf-8", 40000),
				}},
				Spill: &tool.SpillRef{Path: pending, Bytes: 40000},
			}, nil
		})
		res := h.mustDrive(app.Ended)
		if res.Outcome.Kind != domain.OutcomeDone {
			t.Fatalf("outcome %+v, want done", res.Outcome)
		}

		var toolWire *wire.Node
		for _, e := range h.mem.RawEntries() {
			if n, ok := e.Entry.(wire.Node); ok && n.Role == wire.RoleTool {
				toolWire = &n
				break
			}
		}
		if toolWire == nil {
			t.Fatal("no committed RoleTool wire.Node")
		}
		wantRef := "attachment:/" + string(toolWire.ID) + "/0"
		if len(toolWire.Parts) != 2 {
			t.Fatalf("tool parts = %d, want 2 (ToolResult + File): %+v", len(toolWire.Parts), toolWire.Parts)
		}
		tr, ok := toolWire.Parts[0].(wire.ToolResult)
		if !ok {
			t.Fatalf("parts[0] = %T, want wire.ToolResult", toolWire.Parts[0])
		}
		if !strings.Contains(tr.Content, wantRef) || strings.Contains(tr.Content, "__pending_node_id__") {
			t.Fatalf("ToolResult.Content = %q, want resolved %q", tr.Content, wantRef)
		}
		if tr.Spill == nil || tr.Spill.Path != wantRef {
			t.Fatalf("ToolResult.Spill = %+v, want path %q", tr.Spill, wantRef)
		}
		f, ok := toolWire.Parts[1].(wire.File)
		if !ok || f.Key != "u/o1/spill1" {
			t.Fatalf("parts[1] = %#v, want wire.File key u/o1/spill1", toolWire.Parts[1])
		}

		// Second model turn must see the text handle, NEVER the wire.File part.
		if h.model.calls() < 2 {
			t.Fatalf("model calls = %d, want at least 2", h.model.calls())
		}
		var sawToolMsg bool
		for _, m := range h.model.input(1) {
			if m.Role != llm.Tool {
				continue
			}
			sawToolMsg = true
			if !strings.Contains(m.Content, wantRef) {
				t.Fatalf("model tool message content = %q, want %q", m.Content, wantRef)
			}
			if len(m.UserInputMultiContent) != 0 {
				t.Fatalf("spilled wire.File leaked into model context: UserInputMultiContent=%+v",
					m.UserInputMultiContent)
			}
		}
		if !sawToolMsg {
			t.Fatal("second model turn did not include tool message")
		}
	})
}
