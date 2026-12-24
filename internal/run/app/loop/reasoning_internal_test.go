package loop

import (
	"slices"
	"testing"
	"time"

	"github.com/cloudwego/eino/schema"

	"github.com/mochyai/mochy/internal/kernel/logicalclock"
	"github.com/mochyai/mochy/internal/runevent"
)

// timedAttempt is an open round on a real stream, timed by clk; lines
// renders its events as "TYPE" or "CUSTOM name value" lines.
func timedAttempt(t *testing.T, clk *logicalclock.Clock) (*attempt, func() []string) {
	a, events := streamed(t, clk)
	return a, func() []string {
		var out []string
		for _, ev := range events() {
			line := string(ev.Type)
			if ev.Type == runevent.Custom {
				line += " " + ev.Name + " " + string(ev.Value)
			}
			out = append(out, line)
		}
		return out
	}
}

// A generated part ends a thought as text does (old closesReasoning): its
// REASONING_END comes with that chunk and the thought's time right after.
func TestImageEndsThinking(t *testing.T) {
	t.Parallel()
	clk := logicalclock.New(time.Unix(1000, 0))
	a, lines := timedAttempt(t, clk)
	data := "AAAA"
	a.chunk(&schema.Message{Role: schema.Assistant, ReasoningContent: "drawing"})
	clk.AdvanceTo(clk.Now().Add(700 * time.Millisecond))
	a.chunk(&schema.Message{Role: schema.Assistant, AssistantGenMultiContent: []schema.MessageOutputPart{
		{Type: schema.ChatMessagePartTypeImageURL, Image: &schema.MessageOutputImage{
			MessagePartCommon: schema.MessagePartCommon{Base64Data: &data, MIMEType: "image/png"}}}}})
	want := []string{"REASONING_START", "REASONING_MESSAGE_START", "REASONING_MESSAGE_CONTENT",
		"REASONING_MESSAGE_END", "REASONING_END", `CUSTOM reasoning_duration {"message_id":"n1","duration_ms":700}`}
	if got := lines(); !slices.Equal(got, want) {
		t.Fatalf("events\n%v\nwant\n%v", got, want)
	}
}

// A whole response (Generate) shows its thought and its answer at once:
// the thought has no measurable time, so none is sent or kept.
func TestSnapshotRecordsNoThinkingTime(t *testing.T) {
	t.Parallel()
	clk := logicalclock.New(time.Unix(1000, 0))
	a, lines := timedAttempt(t, clk)
	a.snapshot(&schema.Message{Role: schema.Assistant, ReasoningContent: "all", Content: "at once"})
	clk.AdvanceTo(clk.Now().Add(time.Second))
	a.endThinking()
	if got := lines(); slices.ContainsFunc(got, func(l string) bool { return l[0] == 'C' }) || a.stream.think.totalMs != 0 {
		t.Fatalf("events %v, total %d", got, a.stream.think.totalMs)
	}
}
