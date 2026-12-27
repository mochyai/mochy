package msg

import (
	"encoding/json"
	"reflect"
	"testing"

	"github.com/mochyai/mochy/internal/llm"
	"github.com/mochyai/mochy/internal/msg/wire"
	"github.com/mochyai/mochy/internal/tool"
)

type thought struct {
	Sig string `json:"sig"`
}

func newRegistry(t *testing.T) *wire.Registry {
	t.Helper()
	r := wire.NewRegistry()
	if err := r.Register("thought", wire.JSONCodec[thought]()); err != nil {
		t.Fatal(err)
	}
	return r
}

func ptr(s string) *string { return &s }

func imgPart(key string) llm.MessageInputPart {
	p := llm.MessageInputPart{Type: llm.ChatMessagePartTypeImageURL,
		Image: &llm.MessageInputImage{MessagePartCommon: llm.MessagePartCommon{MIMEType: "image/png"}}}
	SetInputBlobKey(&p, key)
	return p
}

func filePart(key, name, mime string) llm.MessageInputPart {
	p := llm.MessageInputPart{Type: llm.ChatMessagePartTypeFileURL,
		File: &llm.MessageInputFile{Name: name, MessagePartCommon: llm.MessagePartCommon{MIMEType: mime}}}
	SetInputBlobKey(&p, key)
	return p
}

func outImgPart(key, mime string) llm.MessageOutputPart {
	p := llm.MessageOutputPart{Type: llm.ChatMessagePartTypeImageURL,
		Image: &llm.MessageOutputImage{MessagePartCommon: llm.MessagePartCommon{MIMEType: mime}}}
	SetOutputBlobKey(&p, key)
	return p
}

func call(id, name, args string) llm.ToolCall {
	return llm.ToolCall{ID: id, Type: "function", Function: llm.FunctionCall{Name: name, Arguments: args}}
}

func indexed(c llm.ToolCall, i int) llm.ToolCall {
	c.Index = &i
	return c
}

// roundTrips are messages in the canonical form FromWire returns.
var roundTrips = []struct {
	name string
	n    Node
}{
	{"user text", Node{ID: "u1", Meta: NodeMeta{Kind: wire.RoleUser, Origin: wire.Origin{Run: "r"}},
		Msg: &llm.Message{Role: llm.User, Content: "hello"}}},
	{"user with client id", Node{ID: "u3", Meta: NodeMeta{Kind: wire.RoleUser, ClientID: "1791459865651"},
		Msg: &llm.Message{Role: llm.User, Content: "hi"}}},
	{"assistant incomplete with usage and display", Node{ID: "a4", Meta: NodeMeta{Kind: wire.RoleAssistant, Incomplete: true,
		Usage:   &wire.TokenUsage{Input: 10, CacheRead: 4, Output: 3, Total: 13},
		Display: json.RawMessage(`{"k":1}`)}, Msg: &llm.Message{Role: llm.Assistant, Content: "par"}}},
	{"assistant finish reason", Node{ID: "a5", Meta: NodeMeta{Kind: wire.RoleAssistant, FinishReason: "stop"},
		Msg: &llm.Message{Role: llm.Assistant, Content: "done"}}},
	{"assistant reasoning time", Node{ID: "a6", Meta: NodeMeta{Kind: wire.RoleAssistant, ReasoningMs: 2300},
		Msg: &llm.Message{Role: llm.Assistant, ReasoningContent: "hmm", Content: "done"}}},
	{"user empty", Node{ID: "u0", Meta: NodeMeta{Kind: wire.RoleUser}, Msg: &llm.Message{Role: llm.User}}},
	{"user multimodal", Node{ID: "u2", Meta: NodeMeta{Kind: wire.RoleUser}, Msg: &llm.Message{Role: llm.User,
		UserInputMultiContent: []llm.MessageInputPart{
			{Type: llm.ChatMessagePartTypeText, Text: "look"},
			imgPart("o/img1"),
			filePart("o/f1", "a.pdf", "application/pdf"),
		}}}},
	// An image whose store failed is kept inline as base64 (old
	// UploadForStorage), beside a stored one.
	{"user inline image", Node{ID: "u4", Meta: NodeMeta{Kind: wire.RoleUser}, Msg: &llm.Message{Role: llm.User,
		UserInputMultiContent: []llm.MessageInputPart{
			{Type: llm.ChatMessagePartTypeImageURL, Image: &llm.MessageInputImage{
				MessagePartCommon: llm.MessagePartCommon{Base64Data: ptr("aGk="), MIMEType: "image/png"}}},
			imgPart("o/img2"),
		}}}},
	{"injection", Node{ID: "i1", Meta: NodeMeta{Kind: wire.RoleInjection,
		Annotations: wire.Annotations{Sources: []wire.SourceID{"mem:1"}}},
		Msg: &llm.Message{Role: RoleDeveloper, Content: "remember"}}},
	{"assistant simple", Node{ID: "a1", Meta: NodeMeta{Kind: wire.RoleAssistant, Origin: wire.Origin{Run: "r"}},
		Msg: &llm.Message{Role: llm.Assistant, ReasoningContent: "hmm", Content: "done",
			ToolCalls: []llm.ToolCall{call("c1", "Read", `{"p":"a"}`), call("c2", "Grep", `{}`)},
			Extra:     map[string]any{OriginKey: "anthropic:ch1", "thought": thought{"s1"}}}}},
	{"assistant calls only", Node{ID: "a2", Meta: NodeMeta{Kind: wire.RoleAssistant},
		Msg: &llm.Message{Role: llm.Assistant, ToolCalls: []llm.ToolCall{call("c3", "Bash", `{"cmd":"ls"}`)}}}},
	// The stream index is the provider's, kept as sent: 0 stays 0, a number
	// other than the call's place stays, and a call the provider gave none
	// stays without one.
	{"assistant calls with stream index", Node{ID: "a7", Meta: NodeMeta{Kind: wire.RoleAssistant},
		Msg: &llm.Message{Role: llm.Assistant, ToolCalls: []llm.ToolCall{
			indexed(call("c4", "Read", `{}`), 0), indexed(call("c5", "Grep", `{}`), 3), call("c6", "Bash", `{}`)}}}},
	{"assistant multi", Node{ID: "a3", Meta: NodeMeta{Kind: wire.RoleAssistant}, Msg: &llm.Message{Role: llm.Assistant,
		AssistantGenMultiContent: []llm.MessageOutputPart{
			{Type: llm.ChatMessagePartTypeReasoning, Reasoning: &llm.MessageOutputReasoning{Text: "t", Signature: "sig"}},
			{Type: llm.ChatMessagePartTypeText, Text: "here"},
			outImgPart("o/gen1", "image/webp"),
		}}}},
	{"tool ok spilled", Node{ID: "t1", Meta: NodeMeta{Kind: wire.RoleTool, Spill: &tool.SpillRef{Path: "/s/e", Bytes: 70000}},
		Msg: &llm.Message{Role: llm.Tool, Content: "preview", ToolCallID: "c1", ToolName: "Read"}}},
	{"tool error with image", Node{ID: "t2", Meta: NodeMeta{Kind: wire.RoleTool, IsError: true},
		Msg: &llm.Message{Role: llm.Tool, Content: "partial", ToolCallID: "c2", ToolName: "Read",
			UserInputMultiContent: []llm.MessageInputPart{imgPart("o/shot")}}}},
	{"assistant generated images usage", Node{ID: "a8", Meta: NodeMeta{Kind: wire.RoleAssistant,
		Usage: &wire.TokenUsage{Input: 20, Output: 0, Total: 20, GeneratedImages: 2}},
		Msg: &llm.Message{Role: llm.Assistant,
			AssistantGenMultiContent: []llm.MessageOutputPart{outImgPart("o/gen2", "image/webp")}}}},
}

func TestRoundTrip(t *testing.T) {
	for _, c := range roundTrips {
		t.Run(c.name, func(t *testing.T) {
			r := newRegistry(t)
			w, err := ToWire(r, c.n)
			if err != nil {
				t.Fatal(err)
			}
			back, err := FromWire(r, w)
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(back, c.n) {
				t.Fatalf("FromWire(ToWire(n)) =\n%#v\nwant\n%#v", back.Msg, c.n.Msg)
			}
			again, err := ToWire(r, back)
			if err != nil || !reflect.DeepEqual(again, w) {
				t.Fatalf("ToWire is not stable: %#v, %v; want %#v", again, err, w)
			}
			if r.Dropped() != 0 {
				t.Fatalf("Dropped = %d, want 0", r.Dropped())
			}
		})
	}
}

// TestRoundTripThroughStorage goes through the stored bytes and Upcast, as
// AppendMessages and ReadMessages do.
func TestRoundTripThroughStorage(t *testing.T) {
	r := newRegistry(t)
	for _, c := range roundTrips {
		w, err := ToWire(r, c.n)
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		raw, err := wire.Encode(w)
		if err != nil {
			t.Fatal(err)
		}
		b, err := json.Marshal(raw)
		if err != nil {
			t.Fatal(err)
		}
		var stored wire.RawEntry
		if err := json.Unmarshal(b, &stored); err != nil {
			t.Fatal(err)
		}
		e, err := wire.Upcast(stored)
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		back, err := FromWire(r, e.(wire.Node))
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		if !reflect.DeepEqual(back, c.n) {
			t.Errorf("%s: stored round trip =\n%#v\nwant\n%#v", c.name, back.Msg, c.n.Msg)
		}
	}
}

// A reply that thought and then generated content (a Gemini image round
// that thinks) keeps its thinking, then the generated parts, in order,
// with the tool calls after; read back it is the canonical parts form,
// whose stored form is the same again, through the stored bytes too.
func TestReasoningBeforeGeneratedParts(t *testing.T) {
	r := newRegistry(t)
	n := Node{ID: "a7", Meta: NodeMeta{Kind: wire.RoleAssistant}, Msg: &llm.Message{Role: llm.Assistant,
		ReasoningContent: "plan the picture",
		AssistantGenMultiContent: []llm.MessageOutputPart{
			{Type: llm.ChatMessagePartTypeText, Text: "a red circle"},
			outImgPart("o/gen2", "image/png"),
		},
		ToolCalls: []llm.ToolCall{call("c9", "Save", `{}`)}}}
	w, err := ToWire(r, n)
	if err != nil {
		t.Fatal(err)
	}
	want := wire.Parts{wire.Reasoning{Text: "plan the picture"}, wire.Text{Text: "a red circle"},
		wire.Image{Key: "o/gen2", Mime: "image/png"}, wire.ToolCall{CallID: "c9", Name: "Save", Args: `{}`}}
	if !reflect.DeepEqual(w.Parts, want) {
		t.Fatalf("parts = %#v, want %#v", w.Parts, want)
	}
	back, err := FromWire(r, w)
	if err != nil {
		t.Fatal(err)
	}
	m := back.Msg
	if m.ReasoningContent != "" || m.Content != "" || len(m.AssistantGenMultiContent) != 3 ||
		m.AssistantGenMultiContent[0].Reasoning == nil || m.AssistantGenMultiContent[0].Reasoning.Text != "plan the picture" ||
		m.AssistantGenMultiContent[1].Text != "a red circle" || m.AssistantGenMultiContent[2].Image == nil ||
		len(m.ToolCalls) != 1 {
		t.Fatalf("read back %#v", m)
	}
	again, err := ToWire(r, back)
	if err != nil || !reflect.DeepEqual(again, w) {
		t.Fatalf("ToWire is not stable: %#v, %v; want %#v", again, err, w)
	}
	raw, err := wire.Encode(w)
	if err != nil {
		t.Fatal(err)
	}
	b, err := json.Marshal(raw)
	if err != nil {
		t.Fatal(err)
	}
	var stored wire.RawEntry
	if err := json.Unmarshal(b, &stored); err != nil {
		t.Fatal(err)
	}
	e, err := wire.Upcast(stored)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(e.(wire.Node).Parts, want) {
		t.Fatalf("stored parts = %#v", e.(wire.Node).Parts)
	}
}
