package msg

import (
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/mochyai/mochy/internal/llm"
	"github.com/mochyai/mochy/internal/msg/wire"
	"github.com/mochyai/mochy/internal/tool"
)

// Port of TestFileStatePersistsWithoutDisplayPayload: the read witness is
// persisted metadata on the tool node, restored by a later run, and never
// part of what is shown.
func TestFileStatePersistsWithoutDisplayPayload(t *testing.T) {
	state := &tool.FileState{World: "local:w1", Path: "/file", Version: "version", ReadOffset: 2, ReadLimit: 10, Source: "read"}
	n := Node{ID: "t1", Meta: NodeMeta{Kind: wire.RoleTool, File: state},
		Msg: &llm.Message{Role: llm.Tool, Content: "1\tfile text", ToolCallID: "read", ToolName: "Read"}}
	r := newRegistry(t)
	w, err := ToWire(r, n)
	if err != nil {
		t.Fatal(err)
	}
	res := w.Parts[0].(wire.ToolResult)
	if res.File == nil || *res.File != *state || res.Content != "1\tfile text" {
		t.Fatalf("tool result part = %+v", res)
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
	back, err := FromWire(r, e.(wire.Node))
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(back, n) {
		t.Fatalf("restored %#v, want %#v", back.Meta, n.Meta)
	}
	if back.Msg.Extra != nil || len(back.Msg.UserInputMultiContent) != 0 || back.Msg.Content != "1\tfile text" {
		t.Fatalf("file state leaked into the message the model or a viewer sees: %#v", back.Msg)
	}
	if strings.Contains(back.Msg.Content, "version") {
		t.Fatalf("content carries the state: %q", back.Msg.Content)
	}
}

func TestFileStateOnlyOnToolNodes(t *testing.T) {
	f := &tool.FileState{World: "w", Path: "/f", Version: "v"}
	for _, n := range []Node{
		{ID: "u", Meta: NodeMeta{File: f}, Msg: &llm.Message{Role: llm.User, Content: "x"}},
		{ID: "a", Meta: NodeMeta{File: f}, Msg: &llm.Message{Role: llm.Assistant, Content: "x"}},
		{ID: "i", Meta: NodeMeta{Kind: wire.RoleInjection, File: f}, Msg: &llm.Message{Role: llm.User, Content: "x"}},
	} {
		if _, err := ToWire(newRegistry(t), n); !errors.Is(err, ErrUnsupported) {
			t.Errorf("%s: err = %v, want ErrUnsupported", n.ID, err)
		}
	}
}

func TestFileStateNULSanitizedWithoutAliasing(t *testing.T) {
	f := &tool.FileState{World: "w", Path: "/a\x00b", Version: "v"}
	n := Node{ID: "t", Meta: NodeMeta{File: f}, Msg: &llm.Message{Role: llm.Tool, ToolCallID: "c", Content: "x"}}
	w, err := ToWire(newRegistry(t), n)
	if err != nil {
		t.Fatal(err)
	}
	if got := w.Parts[0].(wire.ToolResult).File.Path; got != "/a\uFFFDb" {
		t.Fatalf("stored path = %q", got)
	}
	if f.Path != "/a\x00b" {
		t.Fatalf("caller's state was changed: %q", f.Path)
	}
}

func TestFileNoticesPersistOnInjections(t *testing.T) {
	notices := []tool.FileNotice{{World: "w", Path: "/f\x00", Baseline: "v1", Version: "v2", Text: "/f: changed", Source: "t1"}}
	n := Node{ID: "i", Meta: NodeMeta{Kind: wire.RoleInjection, Notices: notices}, Msg: llm.UserMessage("notice")}
	r := newRegistry(t)
	w, err := ToWire(r, n)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := wire.Encode(w)
	if err != nil {
		t.Fatal(err)
	}
	e, err := wire.Upcast(raw)
	if err != nil {
		t.Fatal(err)
	}
	back, err := FromWire(r, e.(wire.Node))
	if err != nil {
		t.Fatal(err)
	}
	want := notices[0]
	want.Path = "/f�"
	if len(back.Meta.Notices) != 1 || back.Meta.Notices[0] != want || notices[0].Path != "/f\x00" {
		t.Fatalf("restored notices %+v", back.Meta.Notices)
	}
	u := Node{ID: "u", Meta: NodeMeta{Notices: notices}, Msg: llm.UserMessage("x")}
	if _, err := ToWire(r, u); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("notices on a user node: err = %v", err)
	}
}

func TestInternalFileRoundTrip(t *testing.T) {
	r := newRegistry(t)
	w := wire.Node{
		ID:   "t_spill",
		Role: wire.RoleTool,
		Parts: wire.Parts{
			wire.ToolResult{CallID: "c1", Name: "WebFetch", Status: wire.ToolOK, Content: "saved to attachment:/t_spill/0"},
			wire.File{Key: "u/o1/spill", Name: "e1.txt", Mime: "text/plain; charset=utf-8", Size: 40000, Internal: true},
		},
	}
	raw, err := wire.Encode(w)
	if err != nil {
		t.Fatal(err)
	}
	up, err := wire.Upcast(raw)
	if err != nil {
		t.Fatal(err)
	}
	m, err := FromWire(r, up.(wire.Node))
	if err != nil {
		t.Fatal(err)
	}
	back, err := ToWire(r, m)
	if err != nil {
		t.Fatal(err)
	}
	got, ok := back.Parts[1].(wire.File)
	if !ok || !got.Internal || got.Key != "u/o1/spill" || got.Size != 40000 {
		t.Fatalf("round-trip internal file = %#v, want Internal=true", back.Parts[1])
	}
}
