package aguitest_test

import (
	"strings"
	"testing"

	"github.com/mochyai/mochy/internal/run/agui/aguitest"
)

const (
	start  = `{"type":"RUN_STARTED","threadId":"t","runId":"r","protocolVersion":"1.0"}`
	finish = `{"type":"RUN_FINISHED","threadId":"t","runId":"r"}`
	failed = `{"type":"RUN_ERROR","message":"boom"}`
)

func TestConformantStreamsPass(t *testing.T) {
	tests := map[string][]string{
		"every kind of entity opened and closed": {start,
			`{"type":"STEP_STARTED","stepName":"s"}`,
			`{"type":"REASONING_START","messageId":"m"}`,
			`{"type":"REASONING_MESSAGE_START","messageId":"m","role":"reasoning"}`,
			`{"type":"REASONING_MESSAGE_CONTENT","messageId":"m","delta":""}`,
			`{"type":"REASONING_MESSAGE_END","messageId":"m"}`,
			`{"type":"REASONING_END","messageId":"m"}`,
			`{"type":"TEXT_MESSAGE_START","messageId":"m","role":"assistant"}`,
			`{"type":"TEXT_MESSAGE_CONTENT","messageId":"m","delta":"hi"}`,
			`{"type":"TEXT_MESSAGE_END","messageId":"m"}`,
			`{"type":"TOOL_CALL_START","toolCallId":"c","toolCallName":"Read","parentMessageId":"m"}`,
			`{"type":"TOOL_CALL_ARGS","toolCallId":"c","delta":"{}"}`,
			`{"type":"TOOL_CALL_END","toolCallId":"c"}`,
			`{"type":"TOOL_CALL_RESULT","messageId":"x","toolCallId":"c","content":"ok","role":"tool"}`,
			`{"type":"SUBAGENT_STARTED","subagentRunId":"a","name":"helper"}`,
			`{"type":"SUBAGENT_FINISHED","subagentRunId":"a"}`,
			`{"type":"CUSTOM","name":"mochy.usage","value":{}}`,
			`{"type":"STEP_FINISHED","stepName":"s"}`,
			`{"type":"RUN_FINISHED","threadId":"t","runId":"r","outcome":{"type":"cancelled"}}`},
		"a closed message reopens": {start,
			`{"type":"TEXT_MESSAGE_START","messageId":"m"}`, `{"type":"TEXT_MESSAGE_END","messageId":"m"}`,
			`{"type":"TEXT_MESSAGE_START","messageId":"m"}`, `{"type":"TEXT_MESSAGE_END","messageId":"m"}`, finish},
		"a run fails with entities open":        {start, `{"type":"TEXT_MESSAGE_START","messageId":"m"}`, failed},
		"a stream opens with RUN_ERROR":         {failed},
		"a late RUN_ERROR after RUN_FINISHED":   {start, finish, failed},
		"several runs, one after another":       {start, finish, start, failed, start, finish},
		"a result for a call of an earlier run": {start, `{"type":"TOOL_CALL_RESULT","messageId":"x","toolCallId":"old","content":""}`, finish},
	}
	for name, frames := range tests {
		t.Run(name, func(t *testing.T) {
			if _, problems := aguitest.Check(bytesOf(frames)); len(problems) != 0 {
				t.Errorf("problems: %q", problems)
			}
		})
	}
}

func TestViolationsAreReported(t *testing.T) {
	tests := []struct {
		name   string
		frames []string
		want   string
	}{
		{"an event before RUN_STARTED", []string{`{"type":"TEXT_MESSAGE_START","messageId":"m"}`}, "outside an open run"},
		{"a nested RUN_STARTED", []string{start, start, finish}, "RUN_STARTED while a run is open"},
		{"an event after RUN_FINISHED", []string{start, finish, `{"type":"STEP_STARTED","stepName":"s"}`}, "outside an open run"},
		{"anything but RUN_STARTED after RUN_ERROR", []string{start, failed, failed}, "RUN_ERROR after RUN_ERROR"},
		{"content without a start", []string{start, `{"type":"TEXT_MESSAGE_CONTENT","messageId":"m","delta":"x"}`, finish}, "not open"},
		{"a message opened twice", []string{start, `{"type":"TEXT_MESSAGE_START","messageId":"m"}`, `{"type":"TEXT_MESSAGE_START","messageId":"m"}`}, "opened while open"},
		{"a message open at RUN_FINISHED", []string{start, `{"type":"TEXT_MESSAGE_START","messageId":"m"}`, finish}, `message "m" open`},
		{"arguments after the call closed", []string{start, `{"type":"TOOL_CALL_START","toolCallId":"c","toolCallName":"n"}`,
			`{"type":"TOOL_CALL_END","toolCallId":"c"}`, `{"type":"TOOL_CALL_ARGS","toolCallId":"c","delta":"x"}`, finish}, "not open"},
		{"a result before the call closed", []string{start, `{"type":"TOOL_CALL_START","toolCallId":"c","toolCallName":"n"}`,
			`{"type":"TOOL_CALL_RESULT","messageId":"x","toolCallId":"c","content":""}`}, "before its TOOL_CALL_END"},
		{"a span is not a reasoning message", []string{start, `{"type":"REASONING_START","messageId":"m"}`,
			`{"type":"REASONING_MESSAGE_CONTENT","messageId":"m","delta":"x"}`}, `reasoning message "m", which is not open`},
		{"a step finished without a start", []string{start, `{"type":"STEP_FINISHED","stepName":"s"}`, finish}, "not open"},
		{"a step open at RUN_FINISHED", []string{start, `{"type":"STEP_STARTED","stepName":"s"}`, finish}, `step "/s" open`},
		{"a subagent finished unstarted", []string{start, `{"type":"SUBAGENT_FINISHED","subagentRunId":"a"}`, finish}, "not open"},
		{"a finished subagent id reused", []string{start, `{"type":"SUBAGENT_STARTED","subagentRunId":"a","name":"n"}`,
			`{"type":"SUBAGENT_ERROR","subagentRunId":"a","message":"x"}`, `{"type":"SUBAGENT_STARTED","subagentRunId":"a","name":"n"}`}, "reuses finished"},
		{"no protocol version", []string{`{"type":"RUN_STARTED","threadId":"t","runId":"r"}`, finish}, "protocolVersion"},
		{"an unprefixed custom name", []string{start, `{"type":"CUSTOM","name":"usage","value":1}`, finish}, "no prefix"},
		{"a tool result of another role", []string{start, `{"type":"TOOL_CALL_RESULT","messageId":"x","toolCallId":"c","content":"","role":"user"}`, finish}, "role"},
		{"a member the schema does not describe", []string{start, `{"type":"TEXT_MESSAGE_START","messageId":"m","contentAt":1}`}, "not written as the schema describes"},
		{"a required member missing", []string{start, `{"type":"TEXT_MESSAGE_START","messageId":"m"}`,
			`{"type":"TEXT_MESSAGE_CONTENT","messageId":"m"}`}, "not written as the schema describes"},
		{"an unknown event type", []string{start, `{"type":"FUTURE_EVENT"}`, finish}, "unknown kind"},
		{"a stream that ends mid-run", []string{start}, "run still open"},
		{"chunk events", []string{start, `{"type":"TEXT_MESSAGE_CHUNK","messageId":"m","delta":"x"}`, finish}, "not checked"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, problems := aguitest.Check(bytesOf(tt.frames))
			if !strings.Contains(strings.Join(problems, "\n"), tt.want) {
				t.Errorf("problems %q, want one with %q", problems, tt.want)
			}
		})
	}
}

func TestCheckStreamReadsSSE(t *testing.T) {
	body := ": keepalive\n\nid: 1.0\ndata: " + start + "\n\nid: 1.1\ndata: " + finish + "\n\n"
	events := aguitest.CheckStream(t, []byte(body))
	if len(events) != 2 {
		t.Errorf("%d events", len(events))
	}
}

func bytesOf(frames []string) [][]byte {
	out := make([][]byte, len(frames))
	for i, f := range frames {
		out[i] = []byte(f)
	}
	return out
}
