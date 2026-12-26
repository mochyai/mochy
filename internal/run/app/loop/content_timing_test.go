package loop

import (
	"reflect"
	"testing"
	"time"

	"github.com/cloudwego/eino/schema"
	"github.com/mochyai/mochy/internal/msg"
	"github.com/mochyai/mochy/internal/runevent"
	"github.com/mochyai/mochy/internal/testkit/logicalclock"
)

func TestContentTimingSurvivesRecovery(t *testing.T) {
	t.Parallel()
	clk := logicalclock.New(time.Unix(1000, 0))
	a, events := streamed(t, clk)
	a.chunk(&schema.Message{Role: schema.Assistant, ReasoningContent: "thinking"})
	start := clk.Now().UnixMilli()
	clk.AdvanceTo(clk.Now().Add(8 * time.Minute))
	a.chunk(&schema.Message{Role: schema.Assistant, Content: "answer"})
	end := clk.Now().UnixMilli()
	clk.AdvanceTo(clk.Now().Add(time.Second))
	a.chunk(&schema.Message{Role: schema.Assistant, ToolCalls: []schema.ToolCall{{ID: "c1", Function: schema.FunctionCall{Name: "read"}}}})
	callAt := clk.Now().UnixMilli()
	clk.AdvanceTo(clk.Now().Add(20 * time.Minute))
	a.chunk(&schema.Message{Role: schema.Assistant, ToolCalls: []schema.ToolCall{{ID: "c1", Function: schema.FunctionCall{Arguments: "{}"}}}})
	a.emit(runevent.NewToolCallResult("result", "c1", "done"))
	timing := a.stream.timing
	if timing.Body.Start != start || timing.Body.End != end || timing.Tools["c1"].Start != callAt {
		t.Fatalf("timing includes waiting or missed content: %+v", timing)
	}
	var recovered partialOutput
	for _, event := range events() {
		if err := recovered.apply(t.Context(), event); err != nil {
			t.Fatal(err)
		}
	}
	if !reflect.DeepEqual(recovered.timing, timing) {
		t.Fatalf("recovery timing %+v, want %+v", recovered.timing, timing)
	}
	// Persistence conversion must retain timing without putting it in model extras.
	n, err := msg.ToWire(nil, msg.Node{Meta: msg.NodeMeta{Timing: timing}, Msg: schema.AssistantMessage("answer", nil)})
	if err != nil {
		t.Fatal(err)
	}
	restored, err := msg.FromWire(nil, n)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(restored.Meta.Timing, timing) {
		t.Fatalf("history timing %+v, want %+v", restored.Meta.Timing, timing)
	}
}

// A keyless image_content left by the previous release is skipped whole on
// recovery: it opens no message, adds no image and does not extend the
// round's content timing.
func TestRecoverySkipsKeylessImageWhole(t *testing.T) {
	t.Parallel()
	text := runevent.NewTextMessageContent("m1", "answer")
	text.ContentAt = 10
	legacy, err := runevent.NewCustom(runevent.ImageContentName, map[string]any{
		"messageId": "m2", "mime_type": "image/png", "url": "legacy-scheme:u/o1/old"})
	if err != nil {
		t.Fatal(err)
	}
	legacy.ContentAt = 20
	var p partialOutput
	for _, e := range []runevent.Event{text, legacy} {
		if err := p.apply(t.Context(), e); err != nil {
			t.Fatal(err)
		}
	}
	if p.id != "m1" || p.text != "answer" || len(p.images) != 0 || p.timing.Body.End != 10 {
		t.Fatalf("recovered %+v, want m1's text alone ending at 10", p)
	}
}
