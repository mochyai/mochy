package loop_test

import (
	"slices"
	"strings"
	"testing"

	"github.com/cloudwego/eino/schema"

	modelapp "github.com/mochyai/mochy/internal/model/app"
	app "github.com/mochyai/mochy/internal/run/app/loop"
	domain "github.com/mochyai/mochy/internal/run/domain/loop"
	"github.com/mochyai/mochy/internal/runevent"
)

func ptr[T any](v T) *T { return &v }

// callChunk is one streamed fragment of call index.
func callChunk(index int, id, name, args string) *schema.Message {
	return schema.AssistantMessage("", []schema.ToolCall{{Index: ptr(index), ID: id, Type: "function",
		Function: schema.FunctionCall{Name: name, Arguments: args}}})
}

func finish(reason string) *schema.Message {
	m := schema.AssistantMessage("", nil)
	m.ResponseMeta = &schema.ResponseMeta{FinishReason: reason}
	return m
}

// events renders the stream's events as "TYPE id" lines.
func events(h *harness) []string {
	var out []string
	for _, c := range h.mem.Chunks() {
		e := c.Event
		id := e.MessageID
		if e.ToolCallID != "" {
			id = e.ToolCallID
		}
		out = append(out, string(e.Type)+" "+id)
	}
	return out
}

func idsOf(h *harness, types ...runevent.EventType) []string {
	var out []string
	for _, c := range h.mem.Chunks() {
		if slices.Contains(types, c.Event.Type) {
			out = append(out, c.Event.ToolCallID)
		}
	}
	return out
}

// A provider id on the first fragment and only Index after it: one
// TOOL_CALL_START, and ARGS, END and RESULT under the same id.
func TestStreamCallIDIsTheCommittedID(t *testing.T) {
	t.Parallel()
	harnesses(t, func(t *testing.T, newHarness harnessFactory) {
		h := newHarness(t,
			turn{raw: []*schema.Message{callChunk(0, "toolu_1", "read", `{"p":`), callChunk(0, "", "", `1}`), finish("tool_calls")}},
			turn{text: "done", stop: "stop"})
		h.tool("read", idem, reply("file"))
		h.mustDrive(app.Ended)
		if got := idsOf(h, runevent.ToolCallStart); !slices.Equal(got, []string{"toolu_1"}) {
			t.Fatalf("TOOL_CALL_START ids %v", got)
		}
		got := idsOf(h, runevent.ToolCallArgs, runevent.ToolCallEnd, runevent.ToolCallResult)
		if !slices.Equal(got, []string{"toolu_1", "toolu_1", "toolu_1", "toolu_1"}) {
			t.Fatalf("ARGS/END/RESULT ids %v", got)
		}
		if id := h.mem.Nodes()[1].Msg.ToolCalls[0].ID; id != "toolu_1" {
			t.Fatalf("committed call id %q", id)
		}
	})
}

// Without provider ids the stream announces the derived ids the round
// commits; a truncated round keeps all of them and runs none.
func TestStreamDerivedCallIDs(t *testing.T) {
	t.Parallel()
	harnesses(t, func(t *testing.T, newHarness harnessFactory) {
		h := newHarness(t,
			turn{raw: []*schema.Message{callChunk(0, "", "read", `{}`), callChunk(1, "", "write", `{"x`), callChunk(2, "", "read", `{}`), finish("length")}},
			turn{text: "done", stop: "stop"})
		h.tool("read", idem, reply("file"))
		h.tool("write", idem, reply("w"))
		h.mustDrive(app.Ended)
		node := h.mem.Nodes()[1].ID
		d := func(i int) string { return domain.DerivedID(domain.CallKey{Node: node, Ordinal: i}) }
		if got := idsOf(h, runevent.ToolCallStart); !slices.Equal(got, []string{d(0), d(1), d(2)}) {
			t.Fatalf("TOOL_CALL_START ids %v", got)
		}
		var committed []string
		for _, c := range h.mem.Nodes()[1].Msg.ToolCalls {
			committed = append(committed, c.ID)
		}
		if !slices.Equal(committed, []string{d(0), d(1), d(2)}) || len(idsOf(h, runevent.ToolCallResult)) != 0 {
			t.Fatalf("committed ids %v, results %v", committed, idsOf(h, runevent.ToolCallResult))
		}

		// With salvage split on length: Keep[0] preserves live derived ID d(0) on M1 and runs;
		// Remnant[1,2] folds onto M2 (Incomplete) and neither runs.
		t.Run("with salvage split", func(t *testing.T) {
			t.Parallel()
			sal := &modelapp.Salvage{
				Split: &modelapp.StreamSplit{
					Keep: schema.AssistantMessage("", []schema.ToolCall{
						{Index: ptr(0), Type: "function", Function: schema.FunctionCall{Name: "read", Arguments: `{}`}},
					}),
					Remnant: schema.AssistantMessage("", []schema.ToolCall{
						{Index: ptr(1), Type: "function", Function: schema.FunctionCall{Name: "write", Arguments: `{"x`}},
						{Index: ptr(2), Type: "function", Function: schema.FunctionCall{Name: "read", Arguments: `{}`}},
					}),
				},
			}
			hs := newHarness(t,
				turn{
					raw:     []*schema.Message{callChunk(0, "", "read", `{}`), callChunk(1, "", "write", `{"x`), callChunk(2, "", "read", `{}`), finish("length")},
					salvage: sal,
				},
				turn{text: "done", stop: "stop"})
			hs.tool("read", idem, reply("file"))
			hs.tool("write", idem, reply("w"))
			res := hs.mustDrive(app.Ended)
			if res.Outcome.Kind != domain.OutcomeDone {
				t.Fatalf("outcome = %+v, want done", res.Outcome)
			}
			nodes := hs.mem.Nodes()
			// Path: [user, M2 (Remnant, Incomplete), M1 (Keep, Complete), tool result(d(0)), final assistant]
			m2, m1 := nodes[1], nodes[2]
			if !m2.Meta.Incomplete || m1.Meta.Incomplete {
				t.Fatalf("M2 incomplete=%v M1 incomplete=%v, want true/false", m2.Meta.Incomplete, m1.Meta.Incomplete)
			}
			d1 := func(i int) string { return domain.DerivedID(domain.CallKey{Node: m1.ID, Ordinal: i}) }
			if got := idsOf(hs, runevent.ToolCallStart); !slices.Equal(got, []string{d1(0), d1(1), d1(2)}) {
				t.Fatalf("TOOL_CALL_START ids %v", got)
			}
			if len(m1.Msg.ToolCalls) != 1 || m1.Msg.ToolCalls[0].ID != d1(0) {
				t.Fatalf("M1 calls = %+v, want [%s]", m1.Msg.ToolCalls, d1(0))
			}
			if len(m2.Msg.ToolCalls) != 2 || hs.execCount("read") != 1 || hs.execCount("write") != 0 {
				t.Fatalf("M2 calls=%d read=%d write=%d", len(m2.Msg.ToolCalls), hs.execCount("read"), hs.execCount("write"))
			}
		})
	})
}

// Text then calls: TEXT_MESSAGE_END comes after the last TOOL_CALL_END.
func TestStreamTextEndsAfterCalls(t *testing.T) {
	t.Parallel()
	harnesses(t, func(t *testing.T, newHarness harnessFactory) {
		h := newHarness(t,
			turn{text: "let me look", calls: []schema.ToolCall{call("c1", "read", "{}"), call("c2", "read", "{}")}, stop: "tool_calls"},
			turn{text: "done", stop: "stop"})
		h.tool("read", idem, reply("file"))
		h.mustDrive(app.Ended)
		ev := events(h)
		m := string(h.mem.Nodes()[1].ID)
		end := slices.Index(ev, "TEXT_MESSAGE_END "+m)
		lastCallEnd, firstResult := -1, -1
		for i, e := range ev {
			if strings.HasPrefix(e, "TOOL_CALL_END ") {
				lastCallEnd = i
			}
			if strings.HasPrefix(e, "TOOL_CALL_RESULT ") && firstResult < 0 {
				firstResult = i
			}
		}
		if lastCallEnd < 0 || end < lastCallEnd || firstResult < end {
			t.Fatalf("want every TOOL_CALL_END, then TEXT_MESSAGE_END, then results: %v", ev)
		}
	})
}

// Reasoning then text: reasoning closes before the text starts, under
// <msg>:reasoning with role reasoning.
func TestStreamReasoningClosesFirst(t *testing.T) {
	t.Parallel()
	harnesses(t, func(t *testing.T, newHarness harnessFactory) {
		think := &schema.Message{Role: schema.Assistant, ReasoningContent: "hmm"}
		h := newHarness(t, turn{raw: []*schema.Message{think, schema.AssistantMessage("hi", nil), finish("stop")}})
		h.mustDrive(app.Ended)
		m := string(h.mem.Nodes()[1].ID)
		r := m + ":reasoning"
		want := []string{"CUSTOM ", "REASONING_START " + m, "REASONING_MESSAGE_START " + r, "REASONING_MESSAGE_CONTENT " + r,
			"REASONING_MESSAGE_END " + r, "REASONING_END " + m,
			"TEXT_MESSAGE_START " + m, "TEXT_MESSAGE_CONTENT " + m, "TEXT_MESSAGE_END " + m}
		if got := events(h); !slices.Equal(got, want) {
			t.Fatalf("events\n%v\nwant\n%v", got, want)
		}
		for _, c := range h.mem.Chunks() {
			if c.Event.Type == runevent.ReasoningMessageStart && c.Event.Role != "reasoning" {
				t.Fatalf("reasoning role %q", c.Event.Role)
			}
		}
	})
}

// Each model call opens its round after the run's last committed assistant
// node, the first after none.
func TestEachRoundOpensAfterTheLastAssistant(t *testing.T) {
	t.Parallel()
	harnesses(t, func(t *testing.T, newHarness harnessFactory) {
		h := newHarness(t, turn{calls: []schema.ToolCall{call("c1", "read", "{}")}, stop: "tool_calls"}, turn{text: "done", stop: "stop"})
		h.tool("read", idem, reply("file"))
		h.mustDrive(app.Ended)
		first := string(h.mem.Nodes()[1].ID)
		if got, want := h.mem.rounds(), []string{"1:", "2:" + first}; !slices.Equal(got, want) {
			t.Fatalf("round marks %v, want %v", got, want)
		}
	})
}
