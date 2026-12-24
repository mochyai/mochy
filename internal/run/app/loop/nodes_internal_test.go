package loop

import (
	"encoding/json"
	"reflect"
	"testing"
	"time"

	"github.com/cloudwego/eino/schema"

	inboxapp "github.com/mochyai/mochy/internal/inbox/app"
	inboxdomain "github.com/mochyai/mochy/internal/inbox/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/msg"
	"github.com/mochyai/mochy/internal/msg/wire"
	"github.com/mochyai/mochy/internal/resourceuri"
	domain "github.com/mochyai/mochy/internal/run/domain/loop"
	"github.com/mochyai/mochy/internal/tool"
)

// The nodes the loop builds as wire nodes are stored as the messages it
// built before were, and a model is shown the same message for each: the
// stored node is ToWire of that message, and FromWire of the node is the
// message again. old is each node as an eino message, written out the way
// the loop wrote it.
func TestBuiltNodesStoreAsTheirMessages(t *testing.T) {
	t.Parallel()
	const nul = "a\x00b"
	img := func(key, mime string) schema.MessageInputPart {
		p := schema.MessageInputPart{Type: schema.ChatMessagePartTypeImageURL,
			Image: &schema.MessageInputImage{MessagePartCommon: schema.MessagePartCommon{MIMEType: mime}}}
		msg.SetInputBlobKey(&p, key)
		return p
	}
	user := func(id kernel.NodeID, run kernel.RunID, m *schema.Message) msg.Node {
		return msg.Node{ID: id, Meta: msg.NodeMeta{Kind: wire.RoleUser, Origin: wire.Origin{Run: run}}, Msg: m}
	}
	own := func(text string, files ...string) wire.Node {
		n, err := OwnNode("in-1", "r1", text, inboxdomain.Content{Files: files})
		if err != nil {
			t.Fatal(err)
		}
		return n
	}
	it, _, err := inboxdomain.NewItem("i1", "b", "o", inboxdomain.Turn, inboxdomain.Queued,
		inboxdomain.Content{Text: "later", Files: []string{"image/png;u/o/k1"}}, "key", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	delivered, err := DeliveredNodes("r1", "m1", []inboxdomain.Item{it}, nil)
	if err != nil {
		t.Fatal(err)
	}
	spill := &tool.SpillRef{Path: "s1", Bytes: 9}
	file := &tool.FileState{Path: "/a", Version: "v1"}
	withFile := ResultNode("t1", "r1", "c1", "Read", "body", false)
	setResult(&withFile, func(r *wire.ToolResult) { r.File, r.Spill = file, spill })
	withFile.Display = json.RawMessage(`{"diff":"x"}`)
	withFile.Annotations.Sources = []wire.SourceID{"web"}
	withFile.Parts = append(withFile.Parts, wire.Image{Key: "u/o/shot", Mime: "image/png"})
	notices := []tool.FileNotice{{Path: "/a", Text: "changed"}}

	for _, c := range []struct {
		name string
		got  wire.Node
		old  msg.Node
	}{
		{"own text", own("hi"), user("in-1", "r1", &schema.Message{Role: schema.User, Content: "hi"})},
		{"own empty", own(""), user("in-1", "r1", &schema.Message{Role: schema.User})},
		{"own text and images", own("look", "image/png;u/o/k1", "image/jpeg;u/o/k2"),
			user("in-1", "r1", &schema.Message{Role: schema.User, UserInputMultiContent: []schema.MessageInputPart{
				{Type: schema.ChatMessagePartTypeText, Text: "look"}, img("u/o/k1", "image/png"), img("u/o/k2", "image/jpeg")}})},
		{"own image only", own("", "image/png;u/o/k1"),
			user("in-1", "r1", &schema.Message{Role: schema.User, UserInputMultiContent: []schema.MessageInputPart{img("u/o/k1", "image/png")}})},
		{"own NUL", own(nul), user("in-1", "r1", &schema.Message{Role: schema.User, Content: nul})},
		{"delivered", delivered[0], msg.Node{ID: "in-i1", Meta: msg.NodeMeta{Kind: wire.RoleUser,
			Origin: wire.Origin{Run: "r1", Model: "m1"}, ClientID: inboxapp.StreamMessageID(it), Display: inboxapp.NoticeDisplay(it)},
			Msg: &schema.Message{Role: schema.User, UserInputMultiContent: []schema.MessageInputPart{
				{Type: schema.ChatMessagePartTypeText, Text: "later"}, img("u/o/k1", "image/png")}}}},
		{"context", ContextNode("ctx", "parent is b0"),
			msg.Node{ID: "ctx", Meta: msg.NodeMeta{Kind: wire.RoleInjection}, Msg: msg.DeveloperMessage("parent is b0")}},
		{"notice", wire.Node{ID: "n1", Role: wire.RoleInjection, Origin: wire.Origin{Run: "r1"}, Notices: notices,
			Parts: textParts(domain.WrapSystemReminder(FileNoticeHeading + "\nchanged"))},
			msg.Node{ID: "n1", Meta: msg.NodeMeta{Kind: wire.RoleInjection, Origin: wire.Origin{Run: "r1"}, Notices: notices},
				Msg: msg.DeveloperMessage(domain.WrapSystemReminder(FileNoticeHeading + "\nchanged"))}},
		{"result", ResultNode("t0", "r1", "c0", "Bash", "ok", false),
			msg.Node{ID: "t0", Meta: msg.NodeMeta{Kind: wire.RoleTool, Origin: wire.Origin{Run: "r1"}},
				Msg: schema.ToolMessage("ok", "c0", schema.WithToolName("Bash"))}},
		{"error result", ResultNode("t2", "r1", "c2", "Bash", nul, true),
			msg.Node{ID: "t2", Meta: msg.NodeMeta{Kind: wire.RoleTool, Origin: wire.Origin{Run: "r1"}, IsError: true},
				Msg: schema.ToolMessage(nul, "c2", schema.WithToolName("Bash"))}},
		{"result with file, display, sources and image", withFile,
			msg.Node{ID: "t1", Meta: msg.NodeMeta{Kind: wire.RoleTool, Origin: wire.Origin{Run: "r1"},
				Annotations: wire.Annotations{Sources: []wire.SourceID{"web"}}, Spill: spill, File: file,
				Display: json.RawMessage(`{"diff":"x"}`)},
				Msg: &schema.Message{Role: schema.Tool, Content: "body", ToolCallID: "c1", ToolName: "Read",
					UserInputMultiContent: []schema.MessageInputPart{img("u/o/shot", "image/png")}}}},
	} {
		t.Run(c.name, func(t *testing.T) {
			r := wire.NewRegistry()
			stored, err := msg.ToWire(r, c.old)
			if err != nil {
				t.Fatal(err)
			}
			if got := wire.Sanitized(c.got); !reflect.DeepEqual(got, stored) {
				t.Fatalf("stored\n%#v\nwant\n%#v", got, stored)
			}
			shown, err := msg.FromWire(r, c.got)
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(shown.Msg, c.old.Msg) {
				t.Fatalf("shown\n%#v\nwant\n%#v", shown.Msg, c.old.Msg)
			}
		})
	}
}

// resultText and isError read a tool node as they read its message: the
// result text, else the text parts after it, and any status but ok.
func TestResultNodeReads(t *testing.T) {
	t.Parallel()
	n := ResultNode("t", "r", "c", "Read", "", true)
	n.Parts = append(n.Parts, wire.Image{Key: "k", Mime: "image/png"}, wire.Text{Text: "cap"}, wire.Text{Text: "tion"})
	if got := resultText(n); got != "caption" {
		t.Fatalf("resultText = %q", got)
	}
	if !isError(n) || isError(ResultNode("t", "r", "c", "Read", "x", false)) {
		t.Fatal("isError does not follow the status")
	}
	setResult(&n, func(r *wire.ToolResult) { r.Status = wire.ToolInterrupted })
	if !isError(n) {
		t.Fatal("an interrupted result is not an error")
	}
	if got := resultText(ResultNode("t", "r", "c", "Read", "body", false)); got != "body" {
		t.Fatalf("resultText = %q", got)
	}
}

// A quote is the same image whichever way its turn reaches history: as a
// run's own message (OwnNode) or as a queued turn delivered later
// (DeliveredNodes), each image keeps its place and what it quotes, and an
// upload quotes nothing.
func TestQuotedTurnIsTheSameOwnOrDelivered(t *testing.T) {
	t.Parallel()
	q := resourceuri.AttachmentRef{Node: "n1", Index: 1}
	c := inboxdomain.Content{Text: "look", Files: []string{"image/png;u/o/up", "image/jpeg;u/o/orig"},
		Quoted: []*resourceuri.AttachmentRef{nil, &q}}
	want := wire.Parts{wire.Text{Text: "look"}, wire.Image{Key: "u/o/up", Mime: "image/png"},
		wire.Image{Key: "u/o/orig", Mime: "image/jpeg", QuotedRef: q}}
	own, err := OwnNode("in-1", "r1", c.Text, c)
	if err != nil {
		t.Fatal(err)
	}
	it, _, err := inboxdomain.NewItem("i1", "b", "o", inboxdomain.Turn, inboxdomain.Queued, c, "key", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	delivered, err := DeliveredNodes("r1", "m1", []inboxdomain.Item{it}, nil)
	if err != nil {
		t.Fatal(err)
	}
	for name, got := range map[string]wire.Parts{"own": own.Parts, "delivered": delivered[0].Parts} {
		if !reflect.DeepEqual(got, want) {
			t.Errorf("%s turn %#v, want %#v", name, got, want)
		}
	}
}
