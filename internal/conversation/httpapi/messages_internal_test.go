package httpapi

import (
	"context"
	"encoding/json"
	"reflect"
	"testing"

	"github.com/mochyai/mochy/internal/conversation/domain"
	"github.com/mochyai/mochy/internal/msg/wire"
	"github.com/mochyai/mochy/internal/resourceuri"
	"github.com/mochyai/mochy/internal/tool"
)

// The view says, by the server's rules, how each kind of node is shown.
func TestViewOfEachNodeKind(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name string
		node wire.Node
		want nodeViewJSON
	}{
		{"delivered task notice marked true is a notice",
			wire.Node{ID: "n3", Role: wire.RoleUser, ClientID: "inbox_3", Display: json.RawMessage(`{"system_reminder":true,"source":"bash"}`)},
			nodeViewJSON{UID: "inbox_3", Notice: true, InboxSeq: 3}},
		{"delivered task notice carrying the reminder is a notice",
			wire.Node{ID: "n4", Role: wire.RoleUser, ClientID: "inbox_4", Display: json.RawMessage(`{"system_reminder":{"type":"background_task","task_id":"t1"}}`)},
			nodeViewJSON{UID: "inbox_4", Notice: true, InboxSeq: 4}},
		{"delivered peer message is shown",
			wire.Node{ID: "n5", Role: wire.RoleUser, ClientID: "inbox_5", Display: json.RawMessage(`{"session_message":{"from_session_id":"b9","message":"hi"}}`)},
			nodeViewJSON{UID: "inbox_5", InboxSeq: 5}},
		{"delivered user message is shown with its item",
			wire.Node{ID: "n7", Role: wire.RoleUser, ClientID: "inbox_7"},
			nodeViewJSON{UID: "inbox_7", InboxSeq: 7}},
		{"user message keeps the client's id",
			wire.Node{ID: "u1", Role: wire.RoleUser, ClientID: "client-u1"},
			nodeViewJSON{UID: "client-u1"}},
		{"user message with non-canonical inbox client id delivers no item",
			wire.Node{ID: "u1b", Role: wire.RoleUser, ClientID: "inbox_007"},
			nodeViewJSON{UID: "inbox_007"}},
		{"user message without a client id has no uid",
			wire.Node{ID: "u2", Role: wire.RoleUser},
			nodeViewJSON{}},
		{"named reply is known by its node id",
			wire.Node{ID: "a1", Role: wire.RoleAssistant, ClientID: "inbox_8"},
			nodeViewJSON{UID: "a1"}},
		{"assistant node with reminder display is not a notice",
			wire.Node{ID: "a2", Role: wire.RoleAssistant, ClientID: "inbox_8", Display: json.RawMessage(`{"system_reminder":true}`)},
			nodeViewJSON{UID: "a2"}},
		{"unnamed reply has no uid",
			wire.Node{ID: wire.UnnamedReplyPrefix + "3", Role: wire.RoleAssistant},
			nodeViewJSON{}},
		{"tool result keeps its client id and delivers no item",
			wire.Node{ID: "tr1", Role: wire.RoleTool, ClientID: "inbox_9"},
			nodeViewJSON{UID: "inbox_9"}},
		{"tool result with reminder display is not a notice",
			wire.Node{ID: "tr2", Role: wire.RoleTool, ClientID: "inbox_9", Display: json.RawMessage(`{"system_reminder":{"type":"background_task"}}`)},
			nodeViewJSON{UID: "inbox_9"}},
	}
	for _, c := range cases {
		if got := viewOf(c.node); !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s: view = %+v, want %+v", c.name, got, c.want)
		}
	}
}

// encodeNode strips internal persistence fields (annotations, provider extras,
// injection notices, reasoning signatures, tool spill refs, read-witness file
// state, internal files, and raw stored AttachmentRef objects) by construction.
func TestEncodeNodeStripsInternalFields(t *testing.T) {
	t.Parallel()
	h := &handler{}
	idx0 := 0
	node := wire.Node{
		ID:   "inj1",
		Role: wire.RoleInjection,
		Annotations: wire.Annotations{
			Sources: []wire.SourceID{"external"},
		},
		Extras: wire.Extras{
			Origin:  "openai/gpt-5",
			Values:  map[string]json.RawMessage{"claude_signature": json.RawMessage(`"secret-sig"`)},
			Runtime: map[string]json.RawMessage{"protocol_endpoint": json.RawMessage(`"fp"`)},
		},
		Notices: []tool.FileNotice{{World: "w1", Path: "/tmp/a.txt", Version: "v2", Text: "modified"}},
		Parts: wire.Parts{
			wire.Reasoning{Text: "thinking", Signature: "provider-sig"},
			wire.File{Key: "u/o1/internal", Name: "secret.txt", Internal: true},
			wire.Image{
				Key:       "u/o1/img.png",
				Mime:      "image/png",
				SourceRef: resourceuri.AttachmentRef{Node: "n0", Index: 0},
				QuotedRef: resourceuri.AttachmentRef{Node: "n1", Index: 1},
			},
			wire.ToolCall{CallID: "c1", Name: "Read", Args: `{}`, Index: &idx0},
			wire.ToolResult{
				CallID:  "c1",
				Name:    "Read",
				Status:  wire.ToolOK,
				Content: "ok",
				Spill:   &tool.SpillRef{Path: "/tmp/spill.txt", Bytes: 1234},
				File:    &tool.FileState{World: "w1", Path: "/tmp/f.go", Version: "v1"},
			},
		},
	}
	encoded := h.encodeNode(context.Background(), "o1", "b1", node, nil, nil, nil, nil)
	raw, err := json.Marshal(encoded)
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatal(err)
	}
	for _, forbidden := range []string{"annotations", "extras", "notices"} {
		if _, exists := m[forbidden]; exists {
			t.Errorf("node leaked internal key %q: %s", forbidden, raw)
		}
	}
	parts, _ := m["parts"].([]any)
	// Internal file part must be dropped; 4 public parts remain.
	if len(parts) != 4 {
		t.Fatalf("parts len = %d, want 4: %s", len(parts), raw)
	}
	for i, rawPart := range parts {
		pm, _ := rawPart.(map[string]any)
		for _, forbidden := range []string{"sig", "spill", "file", "internal", "source", "quoted"} {
			if _, exists := pm[forbidden]; exists {
				t.Errorf("part[%d] leaked internal key %q: %s", i, forbidden, raw)
			}
		}
	}
	// ToolCall preserves explicit idx=0 while Reasoning preserves text and Image preserves source_ref/quoted_ref.
	if parts[0].(map[string]any)["text"] != "thinking" {
		t.Errorf("reasoning part = %v", parts[0])
	}
	imgPart := parts[1].(map[string]any)
	if imgPart["source_ref"] != "attachment:/n0/0" || imgPart["quoted_ref"] != "attachment:/n1/1" {
		t.Errorf("image part refs = %v", imgPart)
	}
	if parts[2].(map[string]any)["idx"] != float64(0) {
		t.Errorf("tool_call idx = %v, want 0", parts[2])
	}
}

// projectMapNodes ignores orphan or unknown-CallID tool rows so they cannot
// corrupt AnchorNo on user or assistant nodes.
func TestProjectMapNodesGuardsOrphanAndUnknownToolRows(t *testing.T) {
	t.Parallel()
	rows := []domain.Row{
		{
			No:     1,
			Branch: "b1",
			Node:   wire.Node{ID: "u1", Role: wire.RoleUser, Parts: wire.Parts{wire.Text{Text: "hi"}}},
		},
		// Orphan tool row under a user node.
		{
			No:       2,
			ParentNo: 1,
			Branch:   "b1",
			Node: wire.Node{
				ID:   "tr-orphan",
				Role: wire.RoleTool,
				Parts: wire.Parts{
					wire.ToolResult{CallID: "c-orphan", Name: "Read", Status: wire.ToolError, Content: "err"},
				},
			},
		},
		{
			No:       3,
			ParentNo: 2,
			Branch:   "b1",
			Node: wire.Node{
				ID:   "a1",
				Role: wire.RoleAssistant,
				Parts: wire.Parts{
					wire.ToolCall{CallID: "c1", Name: "Read", Args: `{}`},
				},
			},
		},
		{
			No:       4,
			ParentNo: 3,
			Branch:   "b1",
			Node: wire.Node{
				ID:   "tr-known",
				Role: wire.RoleTool,
				Parts: wire.Parts{
					wire.ToolResult{CallID: "c1", Name: "Read", Status: wire.ToolOK, Content: "ok"},
				},
			},
		},
		// Unknown CallID tool row under assistant a1 must not advance AnchorNo beyond 4.
		{
			No:       5,
			ParentNo: 4,
			Branch:   "b1",
			Node: wire.Node{
				ID:   "tr-unknown",
				Role: wire.RoleTool,
				Parts: wire.Parts{
					wire.ToolResult{CallID: "c-other", Name: "Bash", Status: wire.ToolError, Content: "err"},
				},
			},
		},
	}

	got := projectMapNodes(rows)
	if len(got) != 2 {
		t.Fatalf("projected = %d (%+v), want 2", len(got), got)
	}
	if got[0].AnchorNo != 0 {
		t.Errorf("user AnchorNo = %d, want 0", got[0].AnchorNo)
	}
	if got[1].ParentNo != 1 || got[1].AnchorNo != 4 {
		t.Errorf("assistant = parent %d anchor %d, want 1 / 4", got[1].ParentNo, got[1].AnchorNo)
	}
	if len(got[1].Tools) != 1 || got[1].Tools[0].Status != "" {
		t.Errorf("assistant tools = %+v, want single ok tool", got[1].Tools)
	}
}
