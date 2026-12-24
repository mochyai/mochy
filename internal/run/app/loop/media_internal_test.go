package loop

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/msg/wire"
	"github.com/mochyai/mochy/internal/resourceuri"
	"github.com/mochyai/mochy/internal/runevent"
)

func attachRef(node string, idx int) resourceuri.AttachmentRef {
	return resourceuri.AttachmentRef{Node: kernel.NodeID(node), Index: idx}
}

// A reply's images are stored in the stream by their place among the
// node's attachments, a file before an image counting too, and never as an
// attachment:/ string; an image kept only inline is not shown.
func TestRoundMediaEventsStorePlaces(t *testing.T) {
	t.Parallel()
	n := wire.Node{ID: "a1", Role: wire.RoleAssistant, Parts: wire.Parts{
		wire.Text{Text: "here"},
		wire.File{Key: "k/doc", Name: "a.pdf", Mime: "application/pdf"},
		wire.Image{Key: "k/one", Mime: "image/png"},
		wire.Image{Mime: "image/gif", Data: "R0lGOD=="},
		wire.Image{Key: "k/two", Mime: "image/webp"},
	}}
	evs, err := roundMediaEvents(n)
	if err != nil {
		t.Fatal(err)
	}
	var got []runevent.ImageContent
	for _, ev := range evs {
		if strings.Contains(string(ev.Value), "attachment:/") {
			t.Fatalf("stored event holds a reference string: %s", ev.Value)
		}
		var ic runevent.ImageContent
		if err := json.Unmarshal(ev.Value, &ic); err != nil {
			t.Fatal(err)
		}
		got = append(got, ic)
	}
	want := []runevent.ImageContent{
		{MessageID: "a1", ShownImage: runevent.ShownImage{MIMEType: "image/png", Key: "k/one", Attach: attachRef("a1", 1)}},
		{MessageID: "a1", ShownImage: runevent.ShownImage{MIMEType: "image/webp", Key: "k/two", Attach: attachRef("a1", 3)}},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("image_content =\n%+v\nwant\n%+v", got, want)
	}

	rr := remnantImages(n)
	if len(rr) != 2 || rr[0].Attach != attachRef("a1", 1) || rr[1].Attach != attachRef("a1", 3) {
		t.Fatalf("remnant images = %+v", rr)
	}
}

// A scaled copy's metadata names its original and, when the run's path
// holds it, the original's blob key, so the client merges the two.
func TestResultMetadataNamesTheOriginal(t *testing.T) {
	t.Parallel()
	n := wire.Node{ID: "t1", Role: wire.RoleTool, Parts: wire.Parts{
		wire.ToolResult{CallID: "c1", Name: "Read", Status: wire.ToolOK, Content: "ok"},
		wire.Image{Key: "k/copy", Mime: "image/jpeg", SourceRef: attachRef("a1", 1)},
	}}
	path := []wire.PathEntry{{Entry: wire.Node{ID: "a1", Parts: wire.Parts{wire.File{Key: "k/doc"}, wire.Image{Key: "k/orig"}}}}}
	for _, c := range []struct {
		name   string
		origin func(resourceuri.AttachmentRef) (string, bool)
		want   string
	}{
		{"found", wire.OriginLookup(path), "k/orig"},
		{"not on the path", wire.OriginLookup(nil), ""},
	} {
		ev, err := resultMetadata(n, c.origin)
		if err != nil || ev == nil {
			t.Fatalf("%s: resultMetadata = %v, %v", c.name, ev, err)
		}
		var v struct {
			ToolCallID string                `json:"tool_call_id"`
			Images     []runevent.ShownImage `json:"images"`
		}
		if err := json.Unmarshal(ev.Value, &v); err != nil {
			t.Fatal(err)
		}
		want := []runevent.ShownImage{{MIMEType: "image/jpeg", Key: "k/copy", Attach: attachRef("t1", 0), Source: attachRef("a1", 1), OriginBlobKey: c.want}}
		if v.ToolCallID != "c1" || !reflect.DeepEqual(v.Images, want) {
			t.Fatalf("%s: metadata = %+v, want %+v", c.name, v, want)
		}
	}
}
