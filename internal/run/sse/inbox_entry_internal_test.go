package sse

import (
	"encoding/json"
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/mochyai/mochy/internal/resourceuri"
	"github.com/mochyai/mochy/internal/runevent"
)

// A client reads an inbox entry's quotes as attachment:/ references lined
// up with its files, "" beside an upload, and never the stored objects. A
// file whose key does not sign keeps its place as its stored form, the
// image without a URL, so neither the images nor their references move;
// an entry quoting nothing has no references.
func TestInboxEntryQuotesLineUpWithFiles(t *testing.T) {
	t.Parallel()
	q := resourceuri.AttachmentRef{Node: "n1", Index: 2}
	sign := func(key string) (string, error) {
		if strings.Contains(key, "unsigned") {
			return "", errors.New("no signature")
		}
		return "/api/blob/" + key, nil
	}
	for _, c := range []struct {
		name  string
		enc   encoder
		in    runevent.InboxEntry
		files []string
		refs  []string
	}{
		{"signed", encoder{sign: sign},
			runevent.InboxEntry{Files: []string{"image/png;u/a", "data:image/png;base64,abc", "image/png;u/b"},
				Quoted: []*resourceuri.AttachmentRef{nil, nil, &q}},
			[]string{"/api/blob/u/a", "data:image/png;base64,abc", "/api/blob/u/b"}, []string{"", "", "attachment:/n1/2"}},
		{"unsigned file keeps its place", encoder{sign: sign},
			runevent.InboxEntry{Files: []string{"image/png;u/unsigned", "image/png;u/b"}, Quoted: []*resourceuri.AttachmentRef{&q, nil}},
			[]string{"image/png;u/unsigned", "/api/blob/u/b"}, []string{"attachment:/n1/2", ""}},
		{"quoted list shorter than files", encoder{sign: sign},
			runevent.InboxEntry{Files: []string{"image/png;u/a", "image/png;u/b"}, Quoted: []*resourceuri.AttachmentRef{&q}},
			[]string{"/api/blob/u/a", "/api/blob/u/b"}, []string{"attachment:/n1/2", ""}},
		{"no quotes", encoder{sign: sign},
			runevent.InboxEntry{Files: []string{"image/png;u/a"}}, []string{"/api/blob/u/a"}, nil},
		{"silent replay signs nothing but still writes references", encoder{sign: sign, silent: true},
			runevent.InboxEntry{Files: []string{"image/png;u/a"}, Quoted: []*resourceuri.AttachmentRef{&q}},
			[]string{"image/png;u/a"}, []string{"attachment:/n1/2"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			got := c.enc.signInboxEntry(c.in)
			if !slices.Equal(got.Files, c.files) || !slices.Equal(got.QuotedRefs, c.refs) {
				t.Fatalf("files %v refs %q, want %v %q", got.Files, got.QuotedRefs, c.files, c.refs)
			}
			b, err := json.Marshal(got)
			if err != nil {
				t.Fatal(err)
			}
			if strings.Contains(string(b), `"quoted":`) || (c.refs == nil) == strings.Contains(string(b), `"quoted_refs"`) {
				t.Fatalf("client entry %s: want quoted_refs only when quoting and never the stored quotes", b)
			}
		})
	}
}

func TestSignInboxEntryPreservesAttachmentsAndPartOrder(t *testing.T) {
	t.Parallel()
	q := resourceuri.AttachmentRef{Node: "n1", Index: 0}
	atts := []runevent.InboxAttachment{
		{Key: "u/o1/file1.pdf", FileID: "f_pdf", Name: "file1.pdf", MIMEType: "application/pdf", Size: 2048},
		{Key: "u/o1/file2.md", FileID: "f_md", Name: "file2.md", MIMEType: "text/markdown", Size: 512},
	}
	order := []string{"file", "image", "file", "image"}
	in := runevent.InboxEntry{
		Item:        "it_mix",
		Seq:         4,
		Kind:        runevent.InboxUserMessage,
		Key:         "k_mix",
		MessageID:   "inbox_4",
		Files:       []string{"image/png;u/o1/img1.png", "image/jpeg;u/o1/img2.jpg"},
		Attachments: atts,
		PartOrder:   order,
		Quoted:      []*resourceuri.AttachmentRef{nil, &q},
	}
	sign := func(key string) (string, error) { return "/api/blob/" + key, nil }

	for _, tc := range []struct {
		name      string
		enc       encoder
		wantFiles []string
	}{
		{"live signed", encoder{sign: sign}, []string{"/api/blob/u/o1/img1.png", "/api/blob/u/o1/img2.jpg"}},
		{"silent replay", encoder{sign: sign, silent: true}, []string{"image/png;u/o1/img1.png", "image/jpeg;u/o1/img2.jpg"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := tc.enc.signInboxEntry(in)
			if !slices.Equal(got.Files, tc.wantFiles) {
				t.Fatalf("Files = %v, want %v", got.Files, tc.wantFiles)
			}
			if !reflect.DeepEqual(got.Attachments, atts) {
				t.Fatalf("Attachments = %+v, want %+v", got.Attachments, atts)
			}
			if !slices.Equal(got.PartOrder, order) {
				t.Fatalf("PartOrder = %v, want %v", got.PartOrder, order)
			}
			if !slices.Equal(got.QuotedRefs, []string{"", "attachment:/n1/0"}) {
				t.Fatalf("QuotedRefs = %v", got.QuotedRefs)
			}
			b, err := json.Marshal(got)
			if err != nil {
				t.Fatal(err)
			}
			var decoded runevent.InboxEntry
			if err := json.Unmarshal(b, &decoded); err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(decoded.Attachments, atts) || !slices.Equal(decoded.PartOrder, order) {
				t.Fatalf("JSON round-trip lost attachments/part_order: %s", b)
			}
		})
	}
}
