// Package aguitest checks a producer's AG-UI 1.0 stream in tests. Each
// frame must be an event of the schema written exactly as package agui
// writes it, so a stream holds no member the schema does not describe and
// lacks none it requires. The events must keep the lifecycle and pairing
// rules: runs open before anything else and close cleanly, messages, tool
// calls, reasoning, steps and subagents open before use and close before
// the run finishes. The chunk events are not checked and are reported.
package aguitest

import (
	"bytes"
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
	"testing"

	"github.com/mochyai/mochy/internal/run/agui"
)

// CheckStream checks an SSE body and returns its events.
func CheckStream(t testing.TB, body []byte) []agui.Event {
	t.Helper()
	var frames [][]byte
	for f, err := range agui.ReadFrames(bytes.NewReader(body)) {
		if err != nil {
			t.Fatalf("aguitest: read frames: %v", err)
		}
		frames = append(frames, f.Data)
	}
	events, problems := Check(frames)
	for _, p := range problems {
		t.Error("aguitest: " + p)
	}
	return events
}

// Check checks encoded events in stream order and returns those that
// decoded, with one line per violation.
func Check(frames [][]byte) ([]agui.Event, []string) {
	var c checker
	var events []agui.Event
	for i, data := range frames {
		e, err := agui.Decode(data)
		if err != nil {
			c.problem(i, "%v: %s", err, data)
			continue
		}
		if p := roundTrip(data, e); p != "" {
			c.problem(i, "%s", p)
		}
		c.values(i, e)
		c.sequence(i, e)
		events = append(events, e)
	}
	if c.state == active {
		c.problems = append(c.problems, "stream ends with the run still open")
	}
	return events, c.problems
}

func roundTrip(data []byte, e agui.Event) string {
	out, err := json.Marshal(e)
	if err != nil {
		return fmt.Sprintf("%s does not encode: %v", e.EventType(), err)
	}
	var a, b any
	if json.Unmarshal(data, &a) != nil || json.Unmarshal(out, &b) != nil || !reflect.DeepEqual(a, b) {
		return fmt.Sprintf("%s is not written as the schema describes it:\n  sent %s\n  want %s", e.EventType(), data, out)
	}
	return ""
}

type runState int

const (
	none runState = iota
	active
	closed
	failed
)

type checker struct {
	state    runState
	open     map[string]map[string]bool
	finished map[string]bool
	problems []string
}

func (c *checker) problem(i int, format string, args ...any) {
	c.problems = append(c.problems, fmt.Sprintf("event %d: ", i)+fmt.Sprintf(format, args...))
}

// values checks the members whose values the types leave open.
func (c *checker) values(i int, e agui.Event) {
	switch e := e.(type) {
	case agui.RunStarted:
		if e.ProtocolVersion != agui.Version {
			c.problem(i, "RUN_STARTED declares protocolVersion %q, want %q", e.ProtocolVersion, agui.Version)
		}
	case agui.TextMessageStart:
		switch e.Role {
		case "", agui.RoleDeveloper, agui.RoleSystem, agui.RoleAssistant, agui.RoleUser:
		default:
			c.problem(i, "TEXT_MESSAGE_START role %q", e.Role)
		}
	case agui.ToolCallResult:
		if e.Role != "" && e.Role != agui.RoleTool {
			c.problem(i, "TOOL_CALL_RESULT role %q", e.Role)
		}
	case agui.Custom:
		if prefix, _, ok := strings.Cut(e.Name, "."); !ok || prefix == "" {
			c.problem(i, "CUSTOM name %q has no prefix; unprefixed names are the protocol's", e.Name)
		}
	case agui.RunFinished:
		if o, ok := e.Outcome.(agui.InterruptOutcome); ok && len(o.Interrupts) == 0 {
			c.problem(i, "interrupt outcome without interrupts")
		}
	}
}

// scopes are what a run opens and must close before it finishes.
var scopes = []string{"message", "tool call", "reasoning", "reasoning message", "step", "subagent"}

func (c *checker) sequence(i int, e agui.Event) {
	t := e.EventType()
	switch t {
	case agui.EventRunStarted:
		if c.state == active {
			c.problem(i, "RUN_STARTED while a run is open")
		}
		c.start()
		return
	case agui.EventRunError:
		if c.state == failed {
			c.problem(i, "RUN_ERROR after RUN_ERROR")
		}
		c.state = failed
		return
	case agui.EventTextMessageChunk, agui.EventToolCallChunk, agui.EventReasoningMessageChunk:
		c.problem(i, "%s is not checked by aguitest", t)
		return
	}
	if c.state != active {
		c.problem(i, "%s outside an open run", t)
		return
	}
	switch e := e.(type) {
	case agui.RunFinished:
		for _, s := range scopes {
			for id := range c.open[s] {
				c.problem(i, "RUN_FINISHED with %s %q open", s, id)
			}
		}
		c.state = closed
	case agui.TextMessageStart:
		c.opens(i, "message", e.MessageID)
	case agui.TextMessageContent:
		c.uses(i, "message", e.MessageID, t)
	case agui.TextMessageEnd:
		c.closes(i, "message", e.MessageID, t)
	case agui.ToolCallStart:
		c.opens(i, "tool call", e.ToolCallID)
	case agui.ToolCallArgs:
		c.uses(i, "tool call", e.ToolCallID, t)
	case agui.ToolCallEnd:
		c.closes(i, "tool call", e.ToolCallID, t)
	case agui.ToolCallResult:
		if c.open["tool call"][e.ToolCallID] {
			c.problem(i, "TOOL_CALL_RESULT for tool call %q before its TOOL_CALL_END", e.ToolCallID)
		}
	case agui.ReasoningStart:
		c.opens(i, "reasoning", e.MessageID)
	case agui.ReasoningEnd:
		c.closes(i, "reasoning", e.MessageID, t)
	case agui.ReasoningMessageStart:
		c.opens(i, "reasoning message", e.MessageID)
	case agui.ReasoningMessageContent:
		c.uses(i, "reasoning message", e.MessageID, t)
	case agui.ReasoningMessageEnd:
		c.closes(i, "reasoning message", e.MessageID, t)
	case agui.StepStarted:
		c.opens(i, "step", e.SubagentRunID+"/"+e.StepName)
	case agui.StepFinished:
		c.closes(i, "step", e.SubagentRunID+"/"+e.StepName, t)
	case agui.SubagentStarted:
		if c.finished[e.SubagentRunID] {
			c.problem(i, "SUBAGENT_STARTED reuses finished invocation %q", e.SubagentRunID)
		}
		c.opens(i, "subagent", e.SubagentRunID)
	case agui.SubagentFinished:
		c.closes(i, "subagent", e.SubagentRunID, t)
		c.finished[e.SubagentRunID] = true
	case agui.SubagentError:
		c.closes(i, "subagent", e.SubagentRunID, t)
		c.finished[e.SubagentRunID] = true
	}
}

func (c *checker) start() {
	c.state = active
	c.open = map[string]map[string]bool{}
	for _, s := range scopes {
		c.open[s] = map[string]bool{}
	}
	c.finished = map[string]bool{}
}

func (c *checker) opens(i int, scope, id string) {
	if c.open[scope][id] {
		c.problem(i, "%s %q opened while open", scope, id)
	}
	c.open[scope][id] = true
}

func (c *checker) uses(i int, scope, id string, t agui.EventType) {
	if !c.open[scope][id] {
		c.problem(i, "%s for %s %q, which is not open", t, scope, id)
	}
}

func (c *checker) closes(i int, scope, id string, t agui.EventType) {
	c.uses(i, scope, id, t)
	delete(c.open[scope], id)
}
