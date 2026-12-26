package loop_test

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/cloudwego/eino/schema"

	"github.com/mochyai/mochy/internal/msg"
	app "github.com/mochyai/mochy/internal/run/app/loop"
	"github.com/mochyai/mochy/internal/runevent"
	"github.com/mochyai/mochy/internal/testkit/logicalclock"
)

// paceBy returns a clock and a pace that moves it by gaps[i] before frame
// i reaches the loop.
func paceBy(gaps ...time.Duration) (*logicalclock.Clock, func(int)) {
	c := logicalclock.New(time.Unix(1000, 0))
	return c, func(i int) {
		if i < len(gaps) {
			c.AdvanceTo(c.Now().Add(gaps[i]))
		}
	}
}

func thinking(text string) *schema.Message {
	return &schema.Message{Role: schema.Assistant, ReasoningContent: text}
}

func calling(id string) *schema.Message {
	return schema.AssistantMessage("", []schema.ToolCall{{Index: ptr(0), ID: id, Type: "function",
		Function: schema.FunctionCall{Name: "read", Arguments: "{}"}}})
}

// thoughtRun drives one round of frames, each delivered after its gap,
// on a harness of newHarness, and returns it.
func thoughtRun(t *testing.T, newHarness harnessFactory, frames []*schema.Message, gaps ...time.Duration) *harness {
	t.Helper()
	clk, pace := paceBy(gaps...)
	h := newHarness(t, turn{raw: frames, pace: pace})
	h.clock = clk
	h.mustDrive(app.Ended)
	return h
}

func durations(t *testing.T, h *harness) []runevent.ReasoningDuration {
	t.Helper()
	var out []runevent.ReasoningDuration
	for _, raw := range customs(h, runevent.ReasoningDurationName) {
		var v runevent.ReasoningDuration
		if err := json.Unmarshal(raw, &v); err != nil {
			t.Fatalf("reasoning_duration value %s: %v", raw, err)
		}
		out = append(out, v)
	}
	return out
}

func ms(h *harness) int64 {
	ns := h.mem.Nodes()
	return ns[len(ns)-1].Meta.ReasoningMs
}

// The wait before a retry is not time the abandoned try thought: its node
// keeps the time it had thought when the next try began.
func TestReplacedAttemptThoughtExcludesTheRetryWait(t *testing.T) {
	t.Parallel()
	harnesses(t, func(t *testing.T, newHarness harnessFactory) {
		clk, pace := paceBy(0, 1200*time.Millisecond)
		h := newHarness(t,
			turn{raw: []*schema.Message{thinking("a"), thinking("b")}, streamErr: errReset, pace: pace},
			turn{text: "whole", hook: func() { clk.AdvanceTo(clk.Now().Add(10 * time.Second)) }})
		h.clock = clk
		retrying(h)
		h.mustDrive(app.Ended)
		nodes := h.mem.Nodes()
		if len(nodes) != 3 || !nodes[1].Meta.Superseded {
			t.Fatalf("nodes = %d, want the message, the folded attempt and the answer", len(nodes))
		}
		if got := nodes[1].Meta.ReasoningMs; got != 1200 {
			t.Fatalf("folded attempt thought %dms, want 1200 (the retry wait is not thinking)", got)
		}
	})
}

// Port of TestStreamAccumulator_ReasoningDuration (main #163): a round
// records how long it thought, from its first reasoning frame to the first
// frame of anything else, adding up a thought that resumes; the frame that
// ends a thought reports the total so far, and the node keeps it. A thought
// that cannot be timed records nothing.
func TestReasoningDuration(t *testing.T) {
	t.Parallel()
	harnesses(t, func(t *testing.T, newHarness harnessFactory) {
		t.Run("thought then answer", func(t *testing.T) {
			h := thoughtRun(t, newHarness, []*schema.Message{thinking("a"), thinking("b"), schema.AssistantMessage("answer", nil),
				schema.AssistantMessage(" more", nil), finish("stop")},
				0, 1200*time.Millisecond, 800*time.Millisecond, 5*time.Second, time.Second)
			node := h.mem.Nodes()[1]
			if got := durations(t, h); !slices.Equal(got, []runevent.ReasoningDuration{{MessageID: string(node.ID), DurationMS: 2000}}) {
				t.Fatalf("the first answer frame ends the thought at 2000ms, and later frames and round end report nothing: %v", got)
			}
			if node.Meta.ReasoningMs != 2000 {
				t.Fatalf("persisted %d, want 2000", node.Meta.ReasoningMs)
			}
		})

		t.Run("a thought that resumes adds up", func(t *testing.T) {
			t.Parallel()
			clk, pace := paceBy(0, time.Second, 10*time.Second, 500*time.Millisecond)
			h := newHarness(t, turn{raw: []*schema.Message{thinking("a"), schema.AssistantMessage("x", nil), thinking("b"),
				calling("c1"), finish("tool_calls")}, pace: pace}, turn{text: "done", stop: "stop"})
			h.clock = clk
			h.tool("read", idem, reply("file"))
			h.mustDrive(app.Ended)
			got := durations(t, h)
			if len(got) != 2 || got[0].DurationMS != 1000 || got[1].DurationMS != 1500 {
				t.Fatalf("a tool call ends the second thought at a 1500ms total, got %v", got)
			}
			if n := h.assistant(1); n.Meta.ReasoningMs != 1500 {
				t.Fatalf("persisted %d, want 1500", n.Meta.ReasoningMs)
			}
		})

		t.Run("a round that only thinks ends at round end", func(t *testing.T) {
			h := thoughtRun(t, newHarness, []*schema.Message{thinking("a"), finish("stop")}, 0, 3*time.Second)
			if got := durations(t, h); len(got) != 1 || got[0].DurationMS != 3000 {
				t.Fatalf("round end closes it at 3000ms, got %v", got)
			}
			if ms(h) != 3000 {
				t.Fatalf("persisted %d, want 3000", ms(h))
			}
		})

		t.Run("a thought delivered in one frame records nothing", func(t *testing.T) {
			all := &schema.Message{Role: schema.Assistant, ReasoningContent: "all", Content: "at once"}
			h := thoughtRun(t, newHarness, []*schema.Message{all, finish("stop")}, time.Second, time.Second)
			if got := durations(t, h); len(got) != 0 || ms(h) != 0 {
				t.Fatalf("got %v, persisted %d", got, ms(h))
			}
		})

		t.Run("a simulated stream records nothing, however long its frames take", func(t *testing.T) {
			mark := map[string]any{msg.UntimedStreamKey: true}
			first := &schema.Message{Role: schema.Assistant, ReasoningContent: "first\n", Extra: mark}
			answer := &schema.Message{Role: schema.Assistant, Content: "answer", Extra: map[string]any{"sig": "s"}}
			h := thoughtRun(t, newHarness, []*schema.Message{first, thinking("second\n"), answer, finish("stop")},
				0, time.Second, time.Second)
			if got := durations(t, h); len(got) != 0 || ms(h) != 0 {
				t.Fatalf("a simulated stream reported time %v, persisted %d", got, ms(h))
			}
			extra := h.mem.Nodes()[1].Msg.Extra
			if _, ok := extra[msg.UntimedStreamKey]; ok {
				t.Fatal("the simulated-stream mark is not persisted")
			}
			if extra["sig"] != "s" {
				t.Fatalf("other extra is kept, got %v", extra)
			}
			if _, ok := mark[msg.UntimedStreamKey]; !ok {
				t.Fatal("the frame's own extra is not modified")
			}
		})

		t.Run("no thought, no time", func(t *testing.T) {
			h := thoughtRun(t, newHarness, []*schema.Message{schema.AssistantMessage("hi", nil), finish("stop")}, time.Second, time.Second)
			if got := durations(t, h); len(got) != 0 || ms(h) != 0 {
				t.Fatalf("unexpected reasoning time %v, persisted %d", got, ms(h))
			}
		})
	})
}

// kinds renders the stream as "TYPE" or "CUSTOM name" lines.
func kinds(h *harness) []string {
	var out []string
	for _, c := range h.mem.Chunks() {
		k := string(c.Event.Type)
		if c.Event.Type == runevent.Custom {
			k += " " + c.Event.Name
		}
		out = append(out, k)
	}
	return out
}

// Port of TestAGUIStreamEncoder_ReasoningDurationAfterReasoningEnd: the
// client learns a thought's time from the frame that ends the thought,
// once, after its REASONING_END and the frame's own events, with the value
// history keeps; the same frames write the same events.
func TestReasoningDurationAfterReasoningEnd(t *testing.T) {
	t.Parallel()
	run := func() *harness {
		return thoughtRun(t, newMemHarness, []*schema.Message{thinking("thinking"), schema.AssistantMessage("answer", nil), finish("stop")},
			0, 2300*time.Millisecond)
	}
	h := run()
	ev := kinds(h)
	end := slices.Index(ev, string(runevent.ReasoningEnd))
	at := slices.Index(ev, "CUSTOM "+runevent.ReasoningDurationName)
	if got := durations(t, h); len(got) != 1 || got[0].MessageID != string(h.mem.Nodes()[1].ID) || got[0].DurationMS != 2300 {
		t.Fatalf("reasoning_duration %v", got)
	}
	if end < 0 || at < end || ev[at-1] != string(runevent.TextMessageContent) {
		t.Fatalf("want reasoning_duration after REASONING_END and the frame's text, got %v", ev)
	}
	if ms(h) != 2300 {
		t.Fatalf("history keeps %d, want 2300", ms(h))
	}
	if again := kinds(run()); strings.Join(again, ",") != strings.Join(ev, ",") {
		t.Fatalf("the same frames write other events:\n%v\n%v", ev, again)
	}
}

// Port of TestAGUIStreamEncoder_ReasoningDurationAtRoundEnd: a thought
// closed by round end reports its time after message_usage and the closed
// streams.
func TestReasoningDurationAtRoundEnd(t *testing.T) {
	t.Parallel()
	h := thoughtRun(t, newMemHarness, []*schema.Message{thinking("only thinking"), withUsage("stop", roundTokens)}, 0, 900*time.Millisecond)
	ev := kinds(h)
	want := []string{"CUSTOM " + runevent.MessageUsageName, string(runevent.ReasoningMessageEnd), string(runevent.ReasoningEnd),
		"CUSTOM " + runevent.ReasoningDurationName}
	if len(ev) < len(want) || !slices.Equal(ev[len(ev)-len(want):], want) {
		t.Fatalf("round end events %v, want them to end with %v", ev, want)
	}
	if got := durations(t, h); len(got) != 1 || got[0].DurationMS != 900 {
		t.Fatalf("round end did not carry the thought's time: %v", got)
	}
}

// A round cut by a failed stream keeps the time it thought on its
// incomplete node and sends no reasoning_duration: the old round end chunk
// was never sent for a failed round.
func TestReasoningDurationOnFailedRound(t *testing.T) {
	t.Parallel()
	harnesses(t, func(t *testing.T, newHarness harnessFactory) {
		clk, pace := paceBy(0, 1500*time.Millisecond)
		h := newHarness(t, turn{raw: []*schema.Message{thinking("a"), thinking("b")}, pace: pace,
			streamErr: modelFailure{kind: runevent.FailureUnavailable}})
		h.clock = clk
		h.mustDrive(app.Ended)
		n := h.assistant(1)
		if !n.Meta.Incomplete || n.Meta.ReasoningMs != 1500 {
			t.Fatalf("incomplete %v, persisted %d, want 1500", n.Meta.Incomplete, n.Meta.ReasoningMs)
		}
		if got := durations(t, h); len(got) != 0 {
			t.Fatalf("a failed round sent %v", got)
		}
	})
}
