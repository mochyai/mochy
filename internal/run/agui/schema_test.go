package agui_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"sort"
	"strings"
	"testing"

	"github.com/mochyai/mochy/internal/run/agui"
)

// defTypes is the Go type of every object definition of the schema.
var defTypes = map[string]any{
	"TextMessageStartEvent":            agui.TextMessageStart{},
	"TextMessageContentEvent":          agui.TextMessageContent{},
	"TextMessageEndEvent":              agui.TextMessageEnd{},
	"TextMessageChunkEvent":            agui.TextMessageChunk{},
	"ToolCallStartEvent":               agui.ToolCallStart{},
	"ToolCallArgsEvent":                agui.ToolCallArgs{},
	"ToolCallEndEvent":                 agui.ToolCallEnd{},
	"ToolCallChunkEvent":               agui.ToolCallChunk{},
	"ToolCallResultEvent":              agui.ToolCallResult{},
	"StateSnapshotEvent":               agui.StateSnapshot{},
	"StateDeltaEvent":                  agui.StateDelta{},
	"MessagesSnapshotEvent":            agui.MessagesSnapshot{},
	"ActivitySnapshotEvent":            agui.ActivitySnapshot{},
	"ActivityDeltaEvent":               agui.ActivityDelta{},
	"RawEvent":                         agui.Raw{},
	"CustomEvent":                      agui.Custom{},
	"RunStartedEvent":                  agui.RunStarted{},
	"RunFinishedEvent":                 agui.RunFinished{},
	"RunErrorEvent":                    agui.RunError{},
	"StepStartedEvent":                 agui.StepStarted{},
	"StepFinishedEvent":                agui.StepFinished{},
	"ReasoningStartEvent":              agui.ReasoningStart{},
	"ReasoningMessageStartEvent":       agui.ReasoningMessageStart{},
	"ReasoningMessageContentEvent":     agui.ReasoningMessageContent{},
	"ReasoningMessageEndEvent":         agui.ReasoningMessageEnd{},
	"ReasoningMessageChunkEvent":       agui.ReasoningMessageChunk{},
	"ReasoningEndEvent":                agui.ReasoningEnd{},
	"ReasoningEncryptedValueEvent":     agui.ReasoningEncryptedValue{},
	"SubagentStartedEvent":             agui.SubagentStarted{},
	"SubagentFinishedEvent":            agui.SubagentFinished{},
	"SubagentErrorEvent":               agui.SubagentError{},
	"RunFinishedSuccessOutcome":        agui.SuccessOutcome{},
	"RunFinishedInterruptOutcome":      agui.InterruptOutcome{},
	"RunFinishedCancelledOutcome":      agui.CancelledOutcome{},
	"SubagentFinishedSuccessOutcome":   agui.SubagentSuccess{},
	"SubagentFinishedSuspendedOutcome": agui.SubagentSuspended{},
	"Interrupt":                        agui.Interrupt{},
	"ResumeEntry":                      agui.ResumeEntry{},
	"TokenUsage":                       agui.TokenUsage{},
	"DeveloperMessage":                 agui.DeveloperMessage{},
	"SystemMessage":                    agui.SystemMessage{},
	"AssistantMessage":                 agui.AssistantMessage{},
	"UserMessage":                      agui.UserMessage{},
	"ToolMessage":                      agui.ToolMessage{},
	"ActivityMessage":                  agui.ActivityMessage{},
	"ReasoningMessage":                 agui.ReasoningMessage{},
	"ToolCall":                         agui.ToolCall{},
	"FunctionCall":                     agui.FunctionCall{},
	"TextPart":                         agui.TextPart{},
	"ImagePart":                        agui.ImagePart{},
	"AudioPart":                        agui.AudioPart{},
	"VideoPart":                        agui.VideoPart{},
	"DocumentPart":                     agui.DocumentPart{},
	"DataSource":                       agui.DataSource{},
	"UrlSource":                        agui.URLSource{},
	"FileSource":                       agui.FileSource{},
	"Context":                          agui.Context{},
	"Tool":                             agui.Tool{},
	"RunAgentInput":                    agui.RunAgentInput{},
	"SubagentInfo":                     agui.SubagentInfo{},
	"IdentityCapabilities":             agui.IdentityCapabilities{},
	"TransportCapabilities":            agui.TransportCapabilities{},
	"ToolsCapabilities":                agui.ToolsCapabilities{},
	"OutputCapabilities":               agui.OutputCapabilities{},
	"StateCapabilities":                agui.StateCapabilities{},
	"MultiAgentCapabilities":           agui.MultiAgentCapabilities{},
	"ReasoningCapabilities":            agui.ReasoningCapabilities{},
	"MultimodalInputCapabilities":      agui.MultimodalInputCapabilities{},
	"MultimodalOutputCapabilities":     agui.MultimodalOutputCapabilities{},
	"MultimodalCapabilities":           agui.MultimodalCapabilities{},
	"ExecutionCapabilities":            agui.ExecutionCapabilities{},
	"HumanInTheLoopCapabilities":       agui.HumanInTheLoopCapabilities{},
	"AgentCapabilities":                agui.AgentCapabilities{},
	"AddOperation":                     agui.PatchOperation{Op: agui.PatchAdd},
	"RemoveOperation":                  agui.PatchOperation{Op: agui.PatchRemove},
	"ReplaceOperation":                 agui.PatchOperation{Op: agui.PatchReplace},
	"MoveOperation":                    agui.PatchOperation{Op: agui.PatchMove},
	"CopyOperation":                    agui.PatchOperation{Op: agui.PatchCopy},
	"TestOperation":                    agui.PatchOperation{Op: agui.PatchTest},
}

// mixins are the abstract definitions others take members from by allOf;
// Metadata is an open object with no members of its own.
var mixins = []string{"BaseEvent", "Attributable", "BaseMessage", "Metadata"}

type schemaDef struct {
	Type       any                        `json:"type"`
	Properties map[string]json.RawMessage `json:"properties"`
	Required   []string                   `json:"required"`
	AllOf      []struct {
		Ref string `json:"$ref"`
	} `json:"allOf"`
	OneOf []struct {
		Ref string `json:"$ref"`
	} `json:"oneOf"`
}

func loadSchema(t *testing.T) map[string]schemaDef {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", "spec", "schema.json"))
	if err != nil {
		t.Fatal(err)
	}
	var s struct {
		Defs map[string]schemaDef `json:"$defs"`
	}
	if err := json.Unmarshal(b, &s); err != nil {
		t.Fatal(err)
	}
	return s.Defs
}

func refName(ref string) string { return strings.TrimPrefix(ref, "#/$defs/") }

// members are a definition's properties and required ones, with those of
// its allOf mixins.
func members(defs map[string]schemaDef, name string) (props, required []string) {
	d := defs[name]
	for p := range d.Properties {
		props = append(props, p)
	}
	required = append(required, d.Required...)
	for _, a := range d.AllOf {
		p, r := members(defs, refName(a.Ref))
		props, required = append(props, p...), append(required, r...)
	}
	return set(props), set(required)
}

func set(s []string) []string {
	sort.Strings(s)
	return slices.Compact(s)
}

// goMembers are the JSON members a type can write: its field tags and
// what its zero value writes (discriminators and fixed members).
func goMembers(t *testing.T, v any) (all, zero []string) {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatalf("%T: %v", v, err)
	}
	var m map[string]json.RawMessage
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatalf("%T writes %s: %v", v, b, err)
	}
	for k := range m {
		zero = append(zero, k)
	}
	return set(append(tags(reflect.TypeOf(v)), zero...)), set(zero)
}

func tags(t reflect.Type) []string {
	var out []string
	for i := range t.NumField() {
		f := t.Field(i)
		tag, ok := f.Tag.Lookup("json")
		if f.Anonymous && !ok {
			out = append(out, tags(f.Type)...)
			continue
		}
		if name, _, _ := strings.Cut(tag, ","); name != "" && name != "-" {
			out = append(out, name)
		}
	}
	return out
}

// Every object of the schema is a Go type writing exactly its members, and
// its zero value writes exactly the required ones: required members are
// always present, optional ones only when set.
func TestTypesWriteTheSchemaMembers(t *testing.T) {
	defs := loadSchema(t)
	for name, d := range defs {
		if d.Type != "object" || slices.Contains(mixins, name) {
			continue
		}
		v, ok := defTypes[name]
		if !ok {
			t.Errorf("%s has no Go type", name)
			continue
		}
		props, required := members(defs, name)
		all, zero := goMembers(t, v)
		if !slices.Equal(all, props) {
			t.Errorf("%s: %T writes %v, the schema describes %v", name, v, all, props)
		}
		if !slices.Equal(zero, required) {
			t.Errorf("%s: zero %T writes %v, the schema requires %v", name, v, zero, required)
		}
	}
	for name := range defTypes {
		if _, ok := defs[name]; !ok {
			t.Errorf("%s is no definition of the schema", name)
		}
	}
}

// sourced are the media parts with the source their zero value lacks.
var sourced = map[string]any{
	"ImagePart":    agui.ImagePart{Source: agui.URLSource{Value: "u"}},
	"AudioPart":    agui.AudioPart{Source: agui.URLSource{Value: "u"}},
	"VideoPart":    agui.VideoPart{Source: agui.URLSource{Value: "u"}},
	"DocumentPart": agui.DocumentPart{Source: agui.URLSource{Value: "u"}},
}

// Every member of every union decodes back to its own type: the decoders
// know each kind the schema lists.
func TestUnionsDecodeEveryMember(t *testing.T) {
	defs := loadSchema(t)
	decoders := map[string]func([]byte) (any, error){
		"Event":   func(b []byte) (any, error) { return agui.Decode(b) },
		"Message": func(b []byte) (any, error) { return agui.DecodeMessage(b) },
		"ContentPart": func(b []byte) (any, error) {
			var c agui.Content
			err := json.Unmarshal(append(append([]byte("["), b...), ']'), &c)
			if err != nil || len(c.Parts) != 1 {
				return nil, err
			}
			return c.Parts[0], nil
		},
		"PartSource": func(b []byte) (any, error) {
			var p agui.ImagePart
			err := json.Unmarshal([]byte(`{"source":`+string(b)+`}`), &p)
			return p.Source, err
		},
		"RunFinishedOutcome": func(b []byte) (any, error) {
			var e agui.RunFinished
			err := json.Unmarshal([]byte(`{"outcome":`+string(b)+`}`), &e)
			return e.Outcome, err
		},
		"SubagentFinishedOutcome": func(b []byte) (any, error) {
			var e agui.SubagentFinished
			err := json.Unmarshal([]byte(`{"outcome":`+string(b)+`}`), &e)
			return e.Outcome, err
		},
		"JsonPatchOperation": func(b []byte) (any, error) {
			var p agui.JSONPatch
			err := json.Unmarshal(append(append([]byte("["), b...), ']'), &p)
			if err != nil || len(p) != 1 {
				return nil, err
			}
			return p[0], nil
		},
	}
	for name, d := range defs {
		if len(d.OneOf) == 0 || name == "JsonPatch" {
			continue
		}
		decode, ok := decoders[name]
		if !ok {
			t.Errorf("union %s has no decoder in this test", name)
			continue
		}
		for _, m := range d.OneOf {
			member := refName(m.Ref)
			want, ok := sourced[member]
			if !ok {
				want = defTypes[member]
			}
			b, err := json.Marshal(want)
			if err != nil {
				t.Fatalf("%s: %v", member, err)
			}
			got, err := decode(b)
			if err != nil || reflect.TypeOf(got) != reflect.TypeOf(want) {
				t.Errorf("%s member %s: %s decodes to %T, %v", name, member, b, got, err)
			}
		}
	}
}

// The event type enum is exactly the events the package decodes.
func TestEventTypesAreTheSchemaEnum(t *testing.T) {
	var enum struct {
		Defs struct {
			EventType struct {
				Enum []string `json:"enum"`
			} `json:"EventType"`
		} `json:"$defs"`
	}
	b, err := os.ReadFile(filepath.Join("testdata", "spec", "schema.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(b, &enum); err != nil {
		t.Fatal(err)
	}
	var decoded int
	for name, v := range defTypes {
		e, ok := v.(agui.Event)
		if !ok {
			continue
		}
		decoded++
		if !slices.Contains(enum.Defs.EventType.Enum, string(e.EventType())) {
			t.Errorf("%s: %s is not in the schema's EventType", name, e.EventType())
		}
	}
	if decoded != len(enum.Defs.EventType.Enum) {
		t.Errorf("%d event types, the schema lists %d", decoded, len(enum.Defs.EventType.Enum))
	}
}
