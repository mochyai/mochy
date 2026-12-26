package chat

import (
	"testing"

	"github.com/cloudwego/eino/schema"
)

func TestChatSalvageReviewRegressions(t *testing.T) {
	t.Parallel()
	t.Run("chat repeated identical id/name merges without concatenation and U+FFFD vetoes salvage", func(t *testing.T) {
		idx0, idx1 := 0, 1
		var st chatSplitState
		st.observe(&schema.Message{Role: schema.Assistant, ToolCalls: []schema.ToolCall{
			{Index: &idx0, ID: "c0", Type: "function", Function: schema.FunctionCall{Name: "Read", Arguments: `{"p":`}},
		}}, "")
		st.observe(&schema.Message{Role: schema.Assistant, ToolCalls: []schema.ToolCall{
			{Index: &idx0, ID: "c0", Type: "function", Function: schema.FunctionCall{Name: "Read", Arguments: `"a"}`}},
		}}, "")
		st.observe(&schema.Message{Role: schema.Assistant, ToolCalls: []schema.ToolCall{
			{Index: &idx1, ID: "c1", Type: "function", Function: schema.FunctionCall{Name: "Write", Arguments: "{\"p\":\"\ufffd\"}"}},
		}}, "")
		sp := st.buildSplit("", true, "")
		if sp == nil || sp.Keep == nil || len(sp.Keep.ToolCalls) != 1 {
			t.Fatalf("want Keep=[c0], got %+v", sp)
		}
		if sp.Keep.ToolCalls[0].ID != "c0" || sp.Keep.ToolCalls[0].Function.Name != "Read" {
			t.Fatalf("repeated id/name corrupted: %+v", sp.Keep.ToolCalls[0])
		}
		if sp.Remnant == nil || len(sp.Remnant.ToolCalls) != 1 || sp.Remnant.ToolCalls[0].ID != "c1" {
			t.Fatalf("U+FFFD call c1 must go to Remnant: %+v", sp.Remnant)
		}
	})

	t.Run("chat indexless calls across frames do not collapse into slot 0", func(t *testing.T) {
		var st chatSplitState
		st.observe(&schema.Message{Role: schema.Assistant, ToolCalls: []schema.ToolCall{
			{ID: "c0", Type: "function", Function: schema.FunctionCall{Name: "Write", Arguments: ""}},
		}}, "")
		st.observe(&schema.Message{Role: schema.Assistant, ToolCalls: []schema.ToolCall{
			{ID: "c1", Type: "function", Function: schema.FunctionCall{Name: "Read", Arguments: "{}"}},
		}}, "")
		if st.allCallsCompleteAndContiguous() {
			t.Fatal("incomplete c0 must not be masked by c1's {}")
		}
		if sp := st.buildSplit("", true, ""); sp != nil {
			t.Fatalf("indexless stream must not salvage: %+v", sp)
		}
	})

	t.Run("mixed indexed and indexless calls fail completeness and refuse salvage", func(t *testing.T) {
		idx0 := 0
		var st chatSplitState
		st.observe(&schema.Message{Role: schema.Assistant, ToolCalls: []schema.ToolCall{
			{Index: &idx0, ID: "c0", Type: "function", Function: schema.FunctionCall{Name: "Read", Arguments: `{"p":"a"}`}},
		}}, "")
		st.observe(&schema.Message{Role: schema.Assistant, ToolCalls: []schema.ToolCall{
			{ID: "c1", Type: "function", Function: schema.FunctionCall{Name: "Write", Arguments: `{"p":"b"}`}},
		}}, "")
		if st.allCallsCompleteAndContiguous() {
			t.Fatal("mixed indexed/indexless stream must not be treated as complete and contiguous")
		}
		if sp := st.buildSplit("", true, ""); sp != nil {
			t.Fatalf("mixed indexed/indexless stream must not salvage: %+v", sp)
		}
	})
}
