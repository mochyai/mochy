package msg

import (
	"errors"
	"reflect"
	"slices"
	"testing"

	"github.com/mochyai/mochy/internal/llm"
	"github.com/mochyai/mochy/internal/msg/wire"
	"github.com/mochyai/mochy/internal/resourceuri"
)

// TestToWireNormalizes covers inputs that are not in canonical form: they
// store the same content and read back canonical.
func TestToWireNormalizes(t *testing.T) {
	cases := []struct {
		name string
		in   Node
		want wire.Parts
	}{
		{"kind derived from role", Node{ID: "n", Msg: &llm.Message{Role: llm.User, Content: "x"}},
			wire.Parts{wire.Text{Text: "x"}}},
		{"single multi part", Node{ID: "n", Msg: &llm.Message{Role: llm.User,
			UserInputMultiContent: []llm.MessageInputPart{{Type: llm.ChatMessagePartTypeText, Text: "x"}}}},
			wire.Parts{wire.Text{Text: "x"}}},
		{"transport fields", Node{ID: "n", Msg: &llm.Message{Role: llm.Assistant, Content: "x", Name: "bot",
			ResponseMeta: &llm.ResponseMeta{FinishReason: "stop"},
			ToolCalls:    []llm.ToolCall{{ID: "c", Function: llm.FunctionCall{Name: "N"}}}}},
			wire.Parts{wire.Text{Text: "x"}, wire.ToolCall{CallID: "c", Name: "N"}}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			r := newRegistry(t)
			w, err := ToWire(r, c.in)
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(w.Parts, c.want) {
				t.Fatalf("parts = %#v, want %#v", w.Parts, c.want)
			}
			if _, err := FromWire(r, w); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestUnregisteredExtrasDroppedAndCounted(t *testing.T) {
	r := newRegistry(t)
	var reported []string
	r.OnWriteDrop(func(origin, key string) { reported = append(reported, origin+" "+key) })
	n := Node{ID: "a", Msg: &llm.Message{Role: llm.Assistant, Content: "x",
		Extra: map[string]any{OriginKey: "openai:c", "thought": thought{"s"}, "openai-request-id": "req-1", "other": 2},
		ToolCalls: []llm.ToolCall{{ID: "c", Function: llm.FunctionCall{Name: "N"},
			Extra: map[string]any{"tc": 1}}}}}
	w, err := ToWire(r, n)
	if err != nil {
		t.Fatal(err)
	}
	if r.Dropped() != 3 {
		t.Fatalf("Dropped = %d, want 3 (two message keys, one tool call key)", r.Dropped())
	}
	slices.Sort(reported)
	if want := []string{"openai:c openai-request-id", "openai:c other", "openai:c tc"}; !slices.Equal(reported, want) {
		t.Fatalf("reported %q, want %q", reported, want)
	}
	back, err := FromWire(r, w)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]any{OriginKey: "openai:c", "thought": thought{"s"}}
	if !reflect.DeepEqual(back.Msg.Extra, want) {
		t.Fatalf("Extra = %#v, want %#v", back.Msg.Extra, want)
	}

	// A key registered when written but not when read is dropped on read.
	later := wire.NewRegistry()
	back, err = FromWire(later, w)
	if err != nil {
		t.Fatal(err)
	}
	if later.Dropped() != 1 || !reflect.DeepEqual(back.Msg.Extra, map[string]any{OriginKey: "openai:c"}) {
		t.Fatalf("read with empty registry: Extra %#v dropped %d", back.Msg.Extra, later.Dropped())
	}
}

func TestStatusMapping(t *testing.T) {
	r := newRegistry(t)
	for _, s := range []wire.ToolStatus{wire.ToolOK, wire.ToolError, wire.ToolInterrupted, wire.ToolCancelled} {
		n, err := FromWire(r, wire.Node{ID: "t", Role: wire.RoleTool,
			Parts: wire.Parts{wire.ToolResult{CallID: "c", Status: s}}})
		if err != nil {
			t.Fatal(err)
		}
		wantStatus := s
		if s == wire.ToolOK || s == wire.ToolError {
			wantStatus = ""
		}
		if n.Meta.IsError != (s != wire.ToolOK) || n.Meta.Status != wantStatus {
			t.Errorf("status %s: IsError = %v, Status = %q", s, n.Meta.IsError, n.Meta.Status)
		}
	}
}

func TestStripForeign(t *testing.T) {
	m := &llm.Message{Role: llm.Assistant, Extra: map[string]any{OriginKey: "a", "k": 1}}
	if got := StripForeign(m, "a"); got != m {
		t.Error("same origin was copied")
	}
	got := StripForeign(m, "b")
	if got == m || got.Extra != nil || m.Extra["k"] != 1 {
		t.Errorf("foreign origin: got %#v, original %#v", got.Extra, m.Extra)
	}
	bare := &llm.Message{Role: llm.User}
	if StripForeign(bare, "b") != bare {
		t.Error("message without Extra was copied")
	}
}

func TestBlobKeyHelpers(t *testing.T) {
	shared := map[string]any{"keep": 1}
	in := llm.MessageInputPart{Type: llm.ChatMessagePartTypeImageURL, Extra: shared}
	if k, ok := InputBlobKey(in); ok || k != "" {
		t.Fatalf("empty InputBlobKey = %q, %v", k, ok)
	}
	SetInputBlobKey(&in, "o/k")
	if _, mutated := shared[BlobKeyExtra]; mutated {
		t.Fatal("SetInputBlobKey mutated shared Extra map")
	}
	if k, ok := InputBlobKey(in); !ok || k != "o/k" || in.Extra["keep"] != 1 {
		t.Fatalf("InputBlobKey = %q, %v, extra=%v", k, ok, in.Extra)
	}
	inCopy := in
	ClearInputBlobKey(&inCopy)
	if k, ok := InputBlobKey(inCopy); ok || k != "" || inCopy.Extra["keep"] != 1 {
		t.Fatalf("after ClearInputBlobKey = %q, %v, extra=%v", k, ok, inCopy.Extra)
	}
	if k, ok := InputBlobKey(in); !ok || k != "o/k" {
		t.Fatalf("ClearInputBlobKey mutated original: %q, %v", k, ok)
	}

	only := llm.MessageInputPart{Type: llm.ChatMessagePartTypeImageURL}
	SetInputBlobKey(&only, "o/only")
	ClearInputBlobKey(&only)
	if only.Extra != nil {
		t.Fatalf("ClearInputBlobKey left non-nil Extra: %#v", only.Extra)
	}

	out := llm.MessageOutputPart{Type: llm.ChatMessagePartTypeImageURL, Extra: shared}
	SetOutputBlobKey(&out, "o/out")
	if _, mutated := shared[BlobKeyExtra]; mutated {
		t.Fatal("SetOutputBlobKey mutated shared Extra map")
	}
	if k, ok := OutputBlobKey(out); !ok || k != "o/out" {
		t.Fatalf("OutputBlobKey = %q, %v", k, ok)
	}
	ClearOutputBlobKey(&out)
	if k, ok := OutputBlobKey(out); ok || k != "" || out.Extra["keep"] != 1 {
		t.Fatalf("after ClearOutputBlobKey = %q, %v, extra=%v", k, ok, out.Extra)
	}

	tp := ToolImagePart("o/tool", "image/png")
	if tp.Type != llm.ToolPartTypeImage || tp.Image == nil || tp.Image.URL != nil || tp.Image.MIMEType != "image/png" {
		t.Fatalf("ToolImagePart = %#v", tp)
	}
	if k, ok := ToolBlobKey(tp); !ok || k != "o/tool" {
		t.Fatalf("ToolBlobKey = %q, %v", k, ok)
	}
	if k, ok := ToolBlobKey(llm.ToolOutputPart{}); ok || k != "" {
		t.Fatalf("empty ToolBlobKey = %q, %v", k, ok)
	}

	// A copy's original rides beside its key without touching a shared map.
	src := resourceuri.AttachmentRef{Node: "n1", Index: 1}
	before := tp.Extra
	SetToolSourceRef(&tp, src)
	if got := ToolSourceRef(tp); got != src {
		t.Fatalf("ToolSourceRef = %+v, want %+v", got, src)
	}
	if _, mutated := before[toolSourceRefKey]; mutated {
		t.Fatal("SetToolSourceRef mutated the shared Extra map")
	}
	if k, ok := ToolBlobKey(tp); !ok || k != "o/tool" {
		t.Fatalf("ToolBlobKey after SetToolSourceRef = %q, %v", k, ok)
	}
	if got := ToolSourceRef(llm.ToolOutputPart{}); !got.IsZero() {
		t.Fatalf("empty ToolSourceRef = %+v", got)
	}
}

func TestToWireRejectsURLAndDualMedia(t *testing.T) {
	r := newRegistry(t)
	u := "https://example.com/a.png"
	b64 := "aGk="
	withKey := func(p llm.MessageInputPart) llm.MessageInputPart {
		SetInputBlobKey(&p, "o/k")
		return p
	}
	cases := []struct {
		name string
		n    Node
	}{
		{"input image URL", Node{ID: "n", Msg: &llm.Message{Role: llm.User,
			UserInputMultiContent: []llm.MessageInputPart{{Type: llm.ChatMessagePartTypeImageURL,
				Image: &llm.MessageInputImage{MessagePartCommon: llm.MessagePartCommon{URL: &u, MIMEType: "image/png"}}}}}}},
		{"input image URL and key", Node{ID: "n", Msg: &llm.Message{Role: llm.User,
			UserInputMultiContent: []llm.MessageInputPart{withKey(llm.MessageInputPart{Type: llm.ChatMessagePartTypeImageURL,
				Image: &llm.MessageInputImage{MessagePartCommon: llm.MessagePartCommon{URL: &u, MIMEType: "image/png"}}})}}}},
		{"input image base64 and key", Node{ID: "n", Msg: &llm.Message{Role: llm.User,
			UserInputMultiContent: []llm.MessageInputPart{withKey(llm.MessageInputPart{Type: llm.ChatMessagePartTypeImageURL,
				Image: &llm.MessageInputImage{MessagePartCommon: llm.MessagePartCommon{Base64Data: &b64, MIMEType: "image/png"}}})}}}},
		{"input file URL", Node{ID: "n", Msg: &llm.Message{Role: llm.User,
			UserInputMultiContent: []llm.MessageInputPart{{Type: llm.ChatMessagePartTypeFileURL,
				File: &llm.MessageInputFile{MessagePartCommon: llm.MessagePartCommon{URL: &u, MIMEType: "application/pdf"}}}}}}},
		{"output image URL", Node{ID: "n", Msg: &llm.Message{Role: llm.Assistant,
			AssistantGenMultiContent: []llm.MessageOutputPart{{Type: llm.ChatMessagePartTypeImageURL,
				Image: &llm.MessageOutputImage{MessagePartCommon: llm.MessagePartCommon{URL: &u, MIMEType: "image/png"}}}}}}},
		{"output image base64", Node{ID: "n", Msg: &llm.Message{Role: llm.Assistant,
			AssistantGenMultiContent: []llm.MessageOutputPart{{Type: llm.ChatMessagePartTypeImageURL,
				Image: &llm.MessageOutputImage{MessagePartCommon: llm.MessagePartCommon{Base64Data: &b64, MIMEType: "image/png"}}}}}}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if _, err := ToWire(r, c.n); !errors.Is(err, ErrUnsupported) {
				t.Fatalf("ToWire = %v, want ErrUnsupported", err)
			}
		})
	}
}

func TestConversionErrorsAreValues(t *testing.T) {
	_, err := ToWire(newRegistry(t), Node{ID: "n"})
	if !errors.Is(err, ErrUnsupported) {
		t.Fatalf("err = %v", err)
	}
}

// A user's quote rides on its input part from UserInput to admission, the
// shared Extra map untouched; history read back (FromWire) never carries
// it, and a part quoting nothing reads as quoting nothing.
func TestUserInputCarriesQuotes(t *testing.T) {
	q := resourceuri.AttachmentRef{Node: "n1", Index: 1}
	m, err := UserInput(wire.Parts{wire.Text{Text: "look"}, wire.Image{Key: "u/k", Mime: "image/png"}, wire.Image{QuotedRef: q}})
	if err != nil {
		t.Fatal(err)
	}
	in := m.UserInputMultiContent
	if len(in) != 3 || !InputQuotedRef(in[0]).IsZero() || !InputQuotedRef(in[1]).IsZero() || InputQuotedRef(in[2]) != q {
		t.Fatalf("parts %#v, want only the last quoting %v", in, q)
	}
	if _, keyed := InputBlobKey(in[2]); keyed || in[2].Type != llm.ChatMessagePartTypeImageURL {
		t.Fatalf("quote part %#v, want an image part with no key until admission resolves it", in[2])
	}

	shared := map[string]any{"keep": 1}
	p := llm.MessageInputPart{Type: llm.ChatMessagePartTypeImageURL, Extra: shared}
	SetInputQuotedRef(&p, q)
	if _, mutated := shared[inputQuotedRefKey]; mutated || p.Extra["keep"] != 1 {
		t.Fatalf("SetInputQuotedRef shared %v, own %v", shared, p.Extra)
	}

	n, err := FromWire(wire.NewRegistry(), wire.Node{ID: "u1", Role: wire.RoleUser,
		Parts: wire.Parts{wire.Image{Key: "u/k", Mime: "image/png", QuotedRef: q}}})
	if err != nil {
		t.Fatal(err)
	}
	if got := InputQuotedRef(n.Msg.UserInputMultiContent[0]); !got.IsZero() {
		t.Fatalf("FromWire carried quote %v", got)
	}
}

func TestDeveloperRoleRoundTripAndNoticeIsolation(t *testing.T) {
	r := newRegistry(t)
	dev := DeveloperMessage("env")
	w, err := ToWire(r, Node{ID: "d1", Msg: dev})
	if err != nil {
		t.Fatal(err)
	}
	if w.Role != wire.RoleInjection {
		t.Fatalf("ToWire RoleDeveloper -> %q, want %q", w.Role, wire.RoleInjection)
	}
	back, err := FromWire(r, w)
	if err != nil {
		t.Fatal(err)
	}
	if back.Msg.Role != RoleDeveloper || back.Msg.Extra != nil || back.Meta.Kind != wire.RoleInjection {
		t.Fatalf("FromWire RoleInjection = %+v, extra=%v", back.Msg, back.Msg.Extra)
	}

	// Legacy callers writing Meta.Kind=RoleInjection with llm.User still encode to RoleInjection.
	legacyW, err := ToWire(r, Node{ID: "d2", Meta: NodeMeta{Kind: wire.RoleInjection}, Msg: llm.UserMessage("legacy")})
	if err != nil || legacyW.Role != wire.RoleInjection {
		t.Fatalf("legacy injection ToWire = %+v, err=%v", legacyW, err)
	}
	legacyBack, err := FromWire(r, legacyW)
	if err != nil || legacyBack.Msg.Role != RoleDeveloper {
		t.Fatalf("legacy injection FromWire = %+v, err=%v", legacyBack.Msg, err)
	}

	// MarkInputNotice / ClearInputNotice are cleanly independent of RoleDeveloper.
	noticed := MarkInputNotice(llm.UserMessage("task"))
	if !IsInputNotice(noticed) || ClearInputNotice(noticed).Extra != nil {
		t.Fatalf("notice helpers broke: noticed=%v cleared=%v", IsInputNotice(noticed), ClearInputNotice(noticed).Extra)
	}
}
