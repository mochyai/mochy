package loop_test

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/cloudwego/eino/schema"

	modelapp "github.com/mochyai/mochy/internal/model/app"
	"github.com/mochyai/mochy/internal/model/data/protocol"
	modeldomain "github.com/mochyai/mochy/internal/model/domain"
	"github.com/mochyai/mochy/internal/msg"
	"github.com/mochyai/mochy/internal/msg/wire"
	app "github.com/mochyai/mochy/internal/run/app/loop"
)

// rowModels binds the row of format on srv as origin.
type rowModels struct {
	srv      *httptest.Server
	format   modeldomain.Format
	upstream string
	origin   string
}

func (r rowModels) Bind(ctx context.Context, _ modelapp.CallSpec) (modelapp.Bound, error) {
	m, err := protocol.Models{}.New(ctx, r.format, modelapp.ModelConfig{BaseURL: r.srv.URL,
		Upstream: r.upstream, Origin: r.origin}, r.srv.Client().Transport)
	return modelapp.Bound{Model: m}, err
}

// typedEvents is a stream of named server-sent events, each named by the
// type its data carries.
func typedEvents(data ...string) string {
	var b strings.Builder
	for _, d := range data {
		typ := d[strings.Index(d, `"type":"`)+8:]
		fmt.Fprintf(&b, "event: %s\ndata: %s\n\n", typ[:strings.Index(typ, `"`)], d)
	}
	return b.String()
}

// foldNote is the note the image of the folded reply becomes; inlineNote
// that of the user's image kept only inline, which no reference reaches.
const (
	foldNote   = "[image attachment:/a_prev/0 | image/png]"
	inlineNote = "[image (inline, unaddressable) | user attachment | image/png]"
)

// foldedReplyRequest drives a turn on the row of format after a user turn
// with an image kept only inline and a reply of that row that thought,
// captioned an image and, with call, called Read; the model takes no
// images, so both images fold to notes. extras are the provider Extras the
// reply was stored with. It returns the request the row sent, checked to
// carry the inline image's note and no reference for it.
func foldedReplyRequest(t *testing.T, format modeldomain.Format, upstream, reply string, extras wire.Extras, call bool) (map[string]any, string) {
	t.Helper()
	up := &geminiUpstream{streams: []string{reply}}
	srv := httptest.NewServer(up)
	t.Cleanup(srv.Close)
	h := newMemHarness(t)
	if err := protocol.RegisterExtras(h.mem.d.Registry); err != nil {
		t.Fatal(err)
	}
	h.ports = func(p *app.Ports) {
		p.Models = rowModels{srv: srv, format: format, upstream: upstream, origin: extras.Origin}
	}
	h.spec = func(s *app.AttemptSpec) {
		s.Config.Caps = modeldomain.Capabilities{Modalities: modeldomain.Modalities{In: []modeldomain.Modality{modeldomain.ModalityText}}}
	}
	prev := wire.Origin{Run: "r_prev"}
	parts := wire.Parts{wire.Reasoning{Text: "plan"}, wire.Text{Text: "here it is"}, wire.Image{Key: "u/o1/cat.png", Mime: "image/png"}}
	if call {
		parts = append(parts, wire.ToolCall{CallID: "c1", Name: "Read", Args: `{"p":"a"}`})
	}
	stored, err := msg.FromWire(h.mem.d.Registry, wire.Node{ID: "a_prev", Role: wire.RoleAssistant, Origin: prev, Extras: extras, Parts: parts})
	if err != nil {
		t.Fatal(err)
	}
	inline := "iVBORw0KGgo="
	seed := []msg.Node{
		msg.Node{ID: "u_prev", Meta: msg.NodeMeta{Kind: wire.RoleUser, Origin: prev}, Msg: &schema.Message{Role: schema.User,
			UserInputMultiContent: []schema.MessageInputPart{{Type: schema.ChatMessagePartTypeText, Text: "draw a cat like"},
				{Type: schema.ChatMessagePartTypeImageURL, Image: &schema.MessageInputImage{MessagePartCommon: schema.MessagePartCommon{
					MIMEType: "image/png", Base64Data: &inline}}}}}},
		stored,
	}
	if call {
		seed = append(seed, msg.Node{ID: "t_prev", Meta: msg.NodeMeta{Kind: wire.RoleTool, Origin: prev},
			Msg: schema.ToolMessage("file a", "c1", schema.WithToolName("Read"))},
			msg.Node{ID: "a_done", Meta: msg.NodeMeta{Kind: wire.RoleAssistant, Origin: prev},
				Msg: &schema.Message{Role: schema.Assistant, Content: "done"}})
	}
	h.mem.Seed(append(seed,
		msg.Node{ID: "u_now", Meta: msg.NodeMeta{Kind: wire.RoleUser, Origin: wire.Origin{Run: "r1"}}, Msg: schema.UserMessage("bluer")})...)
	h.mustDrive(app.Ended)
	if len(up.bodies) != 1 {
		t.Fatalf("%d requests, want 1", len(up.bodies))
	}
	raw := string(up.bodies[0])
	var body map[string]any
	if err := json.Unmarshal(up.bodies[0], &body); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(raw, "draw a cat like\\n"+inlineNote) || strings.Contains(raw, "attachment:/u_prev") || strings.Contains(raw, inline) {
		t.Fatalf("the inline-only image should go as its note, with no reference: %s", raw)
	}
	return body, raw
}

func b64(s string) string { return base64.StdEncoding.EncodeToString([]byte(s)) }

func objects(v any) []map[string]any {
	var out []map[string]any
	for _, x := range v.([]any) {
		out = append(out, x.(map[string]any))
	}
	return out
}

func rawJSON(v any) json.RawMessage {
	b, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	return b
}

// geminiModelTurn is the parts of the first model content of body.
func geminiModelTurn(t *testing.T, body map[string]any) []map[string]any {
	t.Helper()
	for _, c := range objects(body["contents"]) {
		if c["role"] == "model" {
			return objects(c["parts"])
		}
	}
	t.Fatalf("no model content: %v", body)
	return nil
}

// After its image folds, a Gemini reply goes back as its thought, its
// caption with the note and its call with the call's own signature; the
// part signatures, bound to the parts the reply came with, stay home, so a
// reply without calls does not send its image's signature on the caption.
func TestFoldedGeminiReplyRequest(t *testing.T) {
	t.Parallel()
	ok := geminiEvents(`{"candidates":[{"content":{"role":"model","parts":[{"text":"ok"}]},"finishReason":"STOP"}]}`)
	extras := wire.Extras{Origin: "ch-1/gemini-3.8-flash", Values: map[string]json.RawMessage{
		"gemini_part_signatures": rawJSON([][]byte{[]byte("st"), []byte("si")}),
		"gemini_call_signatures": rawJSON(map[string][]byte{"c1": []byte("sc")}),
	}}
	noStale := func(t *testing.T, raw string) {
		t.Helper()
		for _, stale := range []string{"st", "si"} {
			if strings.Contains(raw, b64(stale)) {
				t.Fatalf("part signature %q sent with the rewritten reply: %s", stale, raw)
			}
		}
	}
	t.Run("call", func(t *testing.T) {
		body, raw := foldedReplyRequest(t, modeldomain.FormatGoogle, "gemini-3.8-flash", ok, extras, true)
		model := geminiModelTurn(t, body)
		if len(model) != 3 || model[0]["thought"] != true || model[0]["text"] != "plan" {
			t.Fatalf("model turn %v", model)
		}
		if model[1]["text"] != "here it is\n"+foldNote || model[1]["thoughtSignature"] != nil {
			t.Fatalf("caption %v", model[1])
		}
		call, _ := model[2]["functionCall"].(map[string]any)
		if call["name"] != "Read" || fmt.Sprint(call["args"]) != "map[p:a]" || model[2]["thoughtSignature"] != b64("sc") {
			t.Fatalf("call %v", model[2])
		}
		noStale(t, raw)
	})
	t.Run("no call", func(t *testing.T) {
		body, raw := foldedReplyRequest(t, modeldomain.FormatGoogle, "gemini-3.8-flash", ok, extras, false)
		model := geminiModelTurn(t, body)
		if len(model) != 2 || model[0]["thought"] != true || model[1]["text"] != "here it is\n"+foldNote {
			t.Fatalf("model turn %v", model)
		}
		noStale(t, raw)
	})
}

// claudeAssistant is the content of the first assistant message of body.
func claudeAssistant(t *testing.T, body map[string]any) []map[string]any {
	t.Helper()
	for _, m := range objects(body["messages"]) {
		if m["role"] == "assistant" {
			return objects(m["content"])
		}
	}
	t.Fatalf("no assistant message: %v", body)
	return nil
}

var claudeOK = typedEvents(
	`{"type":"message_start","message":{"id":"msg_x","type":"message","role":"assistant","model":"claude-test","content":[],"usage":{"input_tokens":1,"output_tokens":0}}}`,
	`{"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}`,
	`{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"ok"}}`,
	`{"type":"content_block_stop","index":0}`,
	`{"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"output_tokens":1}}`,
	`{"type":"message_stop"}`)

// After its image folds, a Claude reply of one signed thinking goes back
// with that thinking and its signature, its caption with the notes and its
// call; one whose blocks no longer hold, which would send the caption as
// it was, goes back without thinking, its caption with the notes and its
// call.
func TestFoldedClaudeReplyRequest(t *testing.T) {
	t.Parallel()
	const origin = "ch-1/claude-opus-5-5"
	caption := "here it is\n" + foldNote
	t.Run("plain", func(t *testing.T) {
		body, _ := foldedReplyRequest(t, modeldomain.FormatAnthropic, "claude-opus-5-5", claudeOK, wire.Extras{Origin: origin,
			Values: map[string]json.RawMessage{"_eino_claude_thinking_signature": rawJSON("sig-plan")}}, true)
		blocks := claudeAssistant(t, body)
		if len(blocks) != 3 || blocks[0]["type"] != "thinking" || blocks[0]["thinking"] != "plan" || blocks[0]["signature"] != "sig-plan" ||
			blocks[1]["type"] != "text" || blocks[1]["text"] != caption ||
			blocks[2]["type"] != "tool_use" || blocks[2]["id"] != "c1" || blocks[2]["name"] != "Read" || fmt.Sprint(blocks[2]["input"]) != "map[p:a]" {
			t.Fatalf("assistant blocks %v", blocks)
		}
	})
	t.Run("blocks", func(t *testing.T) {
		body, raw := foldedReplyRequest(t, modeldomain.FormatAnthropic, "claude-opus-5-5", claudeOK, wire.Extras{Origin: origin,
			Runtime: map[string]json.RawMessage{"claude_blocks": json.RawMessage(`{"blocks":[` +
				`{"type":"thinking","text":"plan","signature":"s1"},{"type":"text","text":"here it is"},` +
				`{"type":"thinking","signature":"s2"},{"type":"tool_use","call":0}]}`)}}, true)
		blocks := claudeAssistant(t, body)
		if len(blocks) != 2 || blocks[0]["type"] != "text" || blocks[0]["text"] != caption ||
			blocks[1]["type"] != "tool_use" || blocks[1]["id"] != "c1" || fmt.Sprint(blocks[1]["input"]) != "map[p:a]" {
			t.Fatalf("assistant blocks %v", blocks)
		}
		if strings.Contains(raw, `"s1"`) || strings.Contains(raw, `"s2"`) || strings.Contains(raw, "claude_blocks") {
			t.Fatalf("stale blocks sent: %s", raw)
		}
	})
}

// After its image folds, a Responses reply goes back as an assistant
// message of its caption with the notes and its call; its stored items,
// which hold the caption as it was, and the reasoning only they could
// replay, stay home.
func TestFoldedResponsesReplyRequest(t *testing.T) {
	t.Parallel()
	const origin = "ch-1/gpt-5.5"
	ok := typedEvents(`{"type":"response.output_text.delta","output_index":0,"content_index":0,"delta":"ok"}`,
		`{"type":"response.completed","response":{"id":"resp_x","status":"completed","output":[`+
			`{"type":"message","id":"msg_y","status":"completed","role":"assistant","content":[{"type":"output_text","text":"ok","annotations":[]}]}`+
			`],"usage":{"input_tokens":5,"output_tokens":2,"total_tokens":7}}}`)
	body, raw := foldedReplyRequest(t, modeldomain.FormatOpenAIResponses, "gpt-5.5", ok, wire.Extras{Origin: origin,
		Runtime: map[string]json.RawMessage{"openai_responses_items": json.RawMessage(`{"items":[` +
			`{"type":"reasoning","id":"rs_1","summary":["plan"],"encrypted_content":"enc-1"},` +
			`{"type":"message","id":"msg_1","status":"completed","content":[{"type":"output_text","text":"here it is"}]},` +
			`{"type":"function_call","id":"fc_1","call":0}]}`)}}, true)
	var text string
	var call map[string]any
	for _, it := range objects(body["input"]) {
		switch {
		case it["role"] == "assistant" && text == "":
			text = fmt.Sprint(it["content"])
		case it["type"] == "function_call":
			call = it
		}
	}
	if !strings.Contains(text, "here it is\n"+foldNote) {
		t.Fatalf("assistant message %q: %s", text, raw)
	}
	if call["call_id"] != "c1" || call["name"] != "Read" || call["arguments"] != `{"p":"a"}` {
		t.Fatalf("call %v", call)
	}
	for _, stale := range []string{"enc-1", "rs_1", "msg_1", "fc_1"} {
		if strings.Contains(raw, stale) {
			t.Fatalf("stale item %q sent: %s", stale, raw)
		}
	}
}
