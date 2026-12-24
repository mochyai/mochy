package loop

import (
	"testing"

	"github.com/cloudwego/eino/schema"

	domain "github.com/mochyai/mochy/internal/run/domain/loop"
)

// A complete call with no arguments is stored as {}, its canonical form:
// some streams turn {} into "", and an outbound protocol that omits an
// empty arguments field then sends a call with none (old
// TestNormalizeEmptyToolCallArguments). Arguments given are kept.
func TestTrimStoresNoArgumentCallAsEmptyObject(t *testing.T) {
	t.Parallel()
	m := &schema.Message{Role: schema.Assistant, ToolCalls: []schema.ToolCall{
		{ID: "tc_empty", Function: schema.FunctionCall{Name: "Environment"}},
		{ID: "tc_args", Function: schema.FunctionCall{Name: "Bash", Arguments: `{"command":"pwd"}`}},
	}}
	f := domain.RoundFacts{Calls: []domain.CommittedCall{{WireID: "tc_empty"}, {WireID: "tc_args"}}}
	got := trim(m, f)
	if a := got.ToolCalls[0].Function.Arguments; a != "{}" {
		t.Fatalf("no-argument call stored as %q, want {}", a)
	}
	if a := got.ToolCalls[1].Function.Arguments; a != `{"command":"pwd"}` {
		t.Fatalf("arguments changed to %q", a)
	}
	if m.ToolCalls[0].Function.Arguments != "" {
		t.Fatal("trim changed eino's message")
	}
}
