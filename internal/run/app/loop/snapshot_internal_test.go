package loop

import (
	"slices"
	"testing"

	"github.com/cloudwego/eino/schema"

	"github.com/mochyai/mochy/internal/kernel/wallclock"
	"github.com/mochyai/mochy/internal/runevent"
)

// A provider that sends whole snapshots shows each addition once; a text
// that does not extend what was shown adds nothing.
func TestSnapshotShowsOnlyTheAddition(t *testing.T) {
	t.Parallel()
	a, events := streamed(t, wallclock.Clock{})
	read := schema.ToolCall{ID: "c1", Function: schema.FunctionCall{Name: "read", Arguments: "{}"}}
	steps := []*schema.Message{
		{Role: schema.Assistant, ReasoningContent: "th", Content: "ab"},
		{Role: schema.Assistant, ReasoningContent: "think", Content: "abcd", ToolCalls: []schema.ToolCall{read}},
		{Role: schema.Assistant, ReasoningContent: "think", Content: "xy", ToolCalls: []schema.ToolCall{read}},
	}
	for _, m := range steps {
		a.snapshot(m)
	}
	var deltas []string
	for _, ev := range events() {
		if ev.Type == runevent.TextMessageContent || ev.Type == runevent.ReasoningMessageContent || ev.Type == runevent.ToolCallArgs {
			deltas = append(deltas, string(ev.Type)+":"+ev.Delta)
		}
	}
	want := []string{"REASONING_MESSAGE_CONTENT:th", "TEXT_MESSAGE_CONTENT:ab",
		"REASONING_MESSAGE_CONTENT:ink", "TEXT_MESSAGE_CONTENT:cd", "TOOL_CALL_ARGS:{}"}
	if !slices.Equal(deltas, want) {
		t.Fatalf("deltas %v, want %v", deltas, want)
	}
	if a.partial != "abcd" {
		t.Fatalf("partial = %q", a.partial)
	}
}
