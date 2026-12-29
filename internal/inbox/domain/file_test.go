package domain

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/mochyai/mochy/internal/resourceuri"
)

// A Files entry is a stored image "<mime>;<key>" or, when the store failed,
// the image inline as a base64 data URL; ParseFile tells them apart.
func TestParseFileStoredOrInline(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		f               string
		mime, key, data string
		ok              bool
	}{
		{"image/png;u/o1/images/a", "image/png", "u/o1/images/a", "", true},
		{InlineImage("image/png", "aGk="), "image/png", "", "aGk=", true},
		{"data:image/png;base64,", "", "", "", false},
		{"data:image/png,aGk=", "", "", "", false},
		{"no-separator", "", "", "", false},
	} {
		mime, key, data, ok := ParseFile(c.f)
		if ok != c.ok || (ok && (mime != c.mime || key != c.key || data != c.data)) {
			t.Errorf("ParseFile(%q) = %q, %q, %q, %v", c.f, mime, key, data, ok)
		}
	}
}

// Quoted lines up with Files: Quoted.At is the attachment an image quotes,
// zero for an upload and for any place Quoted does not reach. Content
// written with no quote has no quoted field, so it reads as before.
func TestContentQuotedLinesUpWithFiles(t *testing.T) {
	t.Parallel()
	q := resourceuri.AttachmentRef{Node: "n1", Index: 1}
	c := Content{Files: []string{"image/png;a", "image/png;b", "image/png;c"}, Quoted: []*resourceuri.AttachmentRef{nil, &q}}
	for i, want := range []resourceuri.AttachmentRef{{}, q, {}, {}} {
		if got := c.Quoted.At(i); got != want {
			t.Errorf("Quoted.At(%d) = %v, want %v", i, got, want)
		}
	}
	if got := c.Quoted.At(-1); !got.IsZero() {
		t.Errorf("Quoted.At(-1) = %v", got)
	}
	b, err := json.Marshal(Content{Text: "x", Files: []string{"image/png;a"}})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(b), "quoted") {
		t.Fatalf("content without a quote stored as %s", b)
	}
	b, err = json.Marshal(c)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b), `"quoted":[null,{"node":"n1","idx":1}]`) {
		t.Fatalf("content with a quote stored as %s", b)
	}
}

func TestContentPartOrderValidationAndJSON(t *testing.T) {
	t.Parallel()
	mixed := Content{
		Text:  "review",
		Files: []string{"image/png;u/o1/img1.png", "image/jpeg;u/o1/img2.jpg"},
		Attachments: []Attachment{
			{Key: "u/o1/file1.pdf", FileID: "f1", Name: "file1.pdf", Mime: "application/pdf", Size: 100},
			{Key: "u/o1/file2.md", FileID: "f2", Name: "file2.md", Mime: "text/markdown", Size: 50},
		},
		PartOrder: []PartKind{PartFile, PartImage, PartFile, PartImage},
	}
	if !mixed.HasValidPartOrder() {
		t.Fatal("mixed content PartOrder rejected")
	}
	raw, err := json.Marshal(mixed)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), `"part_order":["file","image","file","image"]`) {
		t.Fatalf("mixed content JSON = %s, want part_order", raw)
	}

	single := Content{Text: "only images", Files: []string{"image/png;u/o1/img1.png"}}
	if single.HasValidPartOrder() {
		t.Fatal("nil PartOrder unexpectedly valid")
	}
	rawSingle, err := json.Marshal(single)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(rawSingle), "part_order") {
		t.Fatalf("single-kind content JSON should omit part_order: %s", rawSingle)
	}

	invalidCases := []struct {
		name  string
		order []PartKind
	}{
		{"empty", nil},
		{"short", []PartKind{PartFile, PartImage}},
		{"wrong counts", []PartKind{PartImage, PartImage, PartImage, PartFile}},
		{"unknown kind", []PartKind{PartFile, PartImage, PartFile, "audio"}},
	}
	for _, tc := range invalidCases {
		t.Run(tc.name, func(t *testing.T) {
			c := mixed
			c.PartOrder = tc.order
			if c.HasValidPartOrder() {
				t.Fatalf("HasValidPartOrder(%v) = true, want false", tc.order)
			}
		})
	}
}
