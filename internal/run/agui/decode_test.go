package agui_test

import (
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/mochyai/mochy/internal/run/agui"
)

// Decoding follows the processing model: what the schema does not describe
// is dropped or stripped, a malformed known value is an error.
func TestDecodeUnrecognisedMaterial(t *testing.T) {
	tests := []struct {
		name string
		in   string
		want agui.Event
	}{
		{"unknown property is stripped",
			`{"type":"TEXT_MESSAGE_CONTENT","messageId":"m","delta":"d","futureProp":1}`,
			agui.TextMessageContent{MessageID: "m", Delta: "d"}},
		{"unknown outcome is stripped",
			`{"type":"RUN_FINISHED","threadId":"t","runId":"r","outcome":{"type":"paused"}}`,
			agui.RunFinished{ThreadID: "t", RunID: "r"}},
		{"unknown part leaves the list",
			`{"type":"TOOL_CALL_RESULT","messageId":"m","toolCallId":"c","content":[{"type":"text","text":"a"},{"type":"hologram"},{"type":"text","text":"b"}]}`,
			agui.ToolCallResult{MessageID: "m", ToolCallID: "c",
				Content: agui.PartsContent(agui.TextPart{Text: "a"}, agui.TextPart{Text: "b"})}},
		{"a part whose source is unknown leaves the list",
			`{"type":"TOOL_CALL_RESULT","messageId":"m","toolCallId":"c","content":[{"type":"image","source":{"type":"ipfs","value":"x"}}]}`,
			agui.ToolCallResult{MessageID: "m", ToolCallID: "c", Content: agui.PartsContent()}},
		{"unknown role leaves the snapshot",
			`{"type":"MESSAGES_SNAPSHOT","messages":[{"id":"a","role":"narrator","content":"x"},{"id":"b","role":"user","content":"y"}]}`,
			agui.MessagesSnapshot{Messages: agui.Messages{agui.UserMessage{
				BaseMessage: agui.BaseMessage{ID: "b"}, Content: agui.TextContent("y")}}}},
		{"unknown patch op leaves the patch",
			`{"type":"STATE_DELTA","delta":[{"op":"merge","path":"/a"},{"op":"remove","path":"/b"}]}`,
			agui.StateDelta{Delta: agui.JSONPatch{{Op: agui.PatchRemove, Path: "/b"}}}},
		{"an open patch op keeps its extra members",
			`{"type":"STATE_DELTA","delta":[{"op":"remove","path":"/items/1","value":"drop-me"}]}`,
			agui.StateDelta{Delta: agui.JSONPatch{{Op: agui.PatchRemove, Path: "/items/1",
				Extra: map[string]any{"value": "drop-me"}}}}},
		{"open metadata keeps every key, null included",
			`{"type":"TEXT_MESSAGE_START","messageId":"m","metadata":{"acme.vendor/trace":"t","acme.vendor/span":null}}`,
			agui.TextMessageStart{Base: agui.Base{Metadata: agui.Metadata{"acme.vendor/trace": "t", "acme.vendor/span": nil}},
				MessageID: "m"}},
		{"numbers stay exact",
			`{"type":"CUSTOM","name":"acme.n","value":9007199254740993}`,
			agui.Custom{Name: "acme.n", Value: json.Number("9007199254740993")}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := agui.Decode([]byte(tt.in))
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(got, tt.want) {
				t.Errorf("got  %#v\nwant %#v", got, tt.want)
			}
		})
	}
}

func TestDecodeRejects(t *testing.T) {
	tests := []struct {
		name, in, wantErr string
		unknown           bool
	}{
		{"an unknown event type is ErrUnknown, for the caller to drop",
			`{"type":"FUTURE_EVENT","somethingNew":true}`, "FUTURE_EVENT", true},
		{"a wrong-typed known field is fatal",
			`{"type":"TEXT_MESSAGE_CONTENT","messageId":"m","delta":42}`, "delta", false},
		{"an array in the outcome slot is fatal, not an unknown member",
			`{"type":"RUN_FINISHED","threadId":"t","runId":"r","outcome":[{"type":"cancelled"}]}`, "array", false},
		{"no type", `{"messageId":"m"}`, "type", false},
		{"not an object", `[{"type":"RUN_STARTED"}]`, "array", false},
		{"data after the event", `{"type":"RAW","event":1} {}`, "after", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := agui.Decode([]byte(tt.in))
			if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
				t.Fatalf("err = %v, want one naming %q", err, tt.wantErr)
			}
			if errors.Is(err, agui.ErrUnknown) != tt.unknown {
				t.Errorf("errors.Is(err, ErrUnknown) = %v, want %v", !tt.unknown, tt.unknown)
			}
		})
	}
}

// Encoding writes only what the schema describes: a value that would put a
// member where its kind has none is an error, not a silent drop.
func TestEncodeRefusesShapesOutsideTheSchema(t *testing.T) {
	tests := []struct {
		name string
		e    agui.Event
	}{
		{"content with both text and parts",
			agui.ToolCallResult{Content: agui.Content{Text: "t", Parts: []agui.ContentPart{agui.TextPart{Text: "p"}}}}},
		{"a value on an op that takes none",
			agui.StateDelta{Delta: agui.JSONPatch{{Op: agui.PatchRemove, Path: "/a", Value: 1}}}},
		{"from on an op that takes none",
			agui.StateDelta{Delta: agui.JSONPatch{{Op: agui.PatchAdd, Path: "/a", From: "/b"}}}},
		{"an extra member the op defines",
			agui.StateDelta{Delta: agui.JSONPatch{{Op: agui.PatchAdd, Path: "/a", Extra: map[string]any{"path": "/b"}}}}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if b, err := json.Marshal(tt.e); err == nil {
				t.Errorf("encoded %s", b)
			}
		})
	}
}

func TestEncodeWritesRequiredMembers(t *testing.T) {
	tests := []struct {
		name string
		e    agui.Event
		want string
	}{
		{"an empty delta is written", agui.TextMessageContent{MessageID: "m"},
			`{"type":"TEXT_MESSAGE_CONTENT","messageId":"m","delta":""}`},
		{"a reasoning message's role is fixed", agui.ReasoningMessageStart{MessageID: "r"},
			`{"type":"REASONING_MESSAGE_START","messageId":"r","role":"reasoning"}`},
		{"a nil custom value is null", agui.Custom{Name: "acme.x"},
			`{"type":"CUSTOM","name":"acme.x","value":null}`},
		{"nil lists and objects are empty", agui.MessagesSnapshot{},
			`{"type":"MESSAGES_SNAPSHOT","messages":[]}`},
		{"nil activity content is {}", agui.ActivitySnapshot{MessageID: "a", ActivityType: "plan"},
			`{"type":"ACTIVITY_SNAPSHOT","messageId":"a","activityType":"plan","content":{}}`},
		{"an add with a nil value writes null", agui.StateDelta{Delta: agui.JSONPatch{{Op: agui.PatchAdd, Path: "/a"}}},
			`{"type":"STATE_DELTA","delta":[{"op":"add","path":"/a","value":null}]}`},
		{"the cancelled outcome", agui.RunFinished{ThreadID: "t", RunID: "r", Outcome: agui.CancelledOutcome{}},
			`{"type":"RUN_FINISHED","threadId":"t","runId":"r","outcome":{"type":"cancelled"}}`},
		{"tool-result parts with a data source",
			agui.ToolCallResult{MessageID: "m", ToolCallID: "c", Role: agui.RoleTool,
				Content: agui.PartsContent(agui.ImagePart{Source: agui.DataSource{Value: "AAAA", MimeType: "image/png"}})},
			`{"type":"TOOL_CALL_RESULT","messageId":"m","toolCallId":"c","content":[{"type":"image","source":{"type":"data","value":"AAAA","mimeType":"image/png"}}],"role":"tool"}`},
		{"a reported zero count is kept", agui.RunFinished{ThreadID: "t", RunID: "r",
			Usage: []agui.TokenUsage{{CachedInputTokens: new(int64(0))}}},
			`{"type":"RUN_FINISHED","threadId":"t","runId":"r","usage":[{"cachedInputTokens":0}]}`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			b, err := json.Marshal(tt.e)
			if err != nil {
				t.Fatal(err)
			}
			if string(b) != tt.want {
				t.Errorf("got  %s\nwant %s", b, tt.want)
			}
		})
	}
}
