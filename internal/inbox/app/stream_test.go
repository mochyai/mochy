package app

import (
	"context"
	"encoding/json"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/inbox/domain"
	"github.com/mochyai/mochy/internal/msg/wire"
	"github.com/mochyai/mochy/internal/resourceuri"
	"github.com/mochyai/mochy/internal/runevent"
)

func TestStreamEntryCarriesFiles(t *testing.T) {
	t.Parallel()
	it, err := domain.RestoreItem(domain.ItemSnapshot{
		ID:       "it_7",
		Owner:    "o1",
		Branch:   "b1",
		Kind:     domain.Turn,
		Mode:     domain.NextCall,
		Content:  domain.Content{Text: "look", Files: []string{"image/png;u/o1/a.png"}},
		Key:      "sub-7",
		Seq:      7,
		State:    domain.StatePending,
		QueuedAt: time.Now(),
	})
	if err != nil {
		t.Fatal(err)
	}
	e := StreamEntry(it)
	if !slices.Equal(e.Files, []string{"image/png;u/o1/a.png"}) {
		t.Fatalf("Files = %v, want [image/png;u/o1/a.png]", e.Files)
	}
	e.Files[0] = "mutated"
	if !slices.Equal(it.Content().Files, []string{"image/png;u/o1/a.png"}) {
		t.Fatalf("item Files mutated to %v", it.Content().Files)
	}
}

// A queued turn quoting an image shows the quote where it is: the stream
// entry keeps the stored quotes beside its files, its own copy, and the
// turn's view names each quoted image by its attachment:/ reference and an
// upload by none.
func TestQueuedTurnShowsItsQuotes(t *testing.T) {
	t.Parallel()
	q := resourceuri.AttachmentRef{Node: "n1", Index: 1}
	it, err := domain.RestoreItem(domain.ItemSnapshot{
		ID: "it_8", Owner: "o1", Branch: "b1", Kind: domain.Turn, Mode: domain.NextCall,
		Content: domain.Content{Text: "look", Files: []string{"image/png;u/o1/a.png", "image/jpeg;u/o1/b.jpg"},
			Quoted: []*resourceuri.AttachmentRef{nil, &q}},
		Key: "sub-8", Seq: 8, State: domain.StatePending, QueuedAt: time.Now(),
	})
	if err != nil {
		t.Fatal(err)
	}
	e := StreamEntry(it)
	if len(e.Quoted) != 2 || e.Quoted[0] != nil || e.Quoted[1] == nil || *e.Quoted[1] != q {
		t.Fatalf("entry quotes %v, want [nil %v]", e.Quoted, q)
	}
	e.Quoted[1] = nil
	if it.Content().Quoted.At(1) != q {
		t.Fatal("the entry's quotes alias the item's")
	}
	v := TurnViewOf(context.Background(), nil, "o1", it)
	if len(v.Message.Images) != 2 || v.Message.Images[0].QuotedRef != "" ||
		v.Message.Images[1].QuotedRef != "attachment:/n1/1" || v.Message.Images[1].Key != "u/o1/b.jpg" {
		t.Fatalf("view images %+v, want the second quoting attachment:/n1/1", v.Message.Images)
	}
}

func TestTaskNoticeDisplayResolvesPendingAttachment(t *testing.T) {
	t.Parallel()
	pending := wire.PendingAttachmentRef(0)
	it, err := domain.RestoreItem(domain.ItemSnapshot{
		ID: "it_9", Owner: "o1", Branch: "b1", Kind: domain.TaskNotice, Mode: domain.Queued,
		Content: domain.Content{
			Text:        "Saved to " + pending,
			Attachments: []domain.Attachment{{Key: "u/o1/spill", Name: "e.txt", Mime: "text/plain", Size: 40000, Internal: true}},
			Notice:      domain.Notice{Source: "task", TaskID: "e_bg", Status: "completed"},
		},
		Key: "task-9", Seq: 9, State: domain.StatePending, QueuedAt: time.Now(),
	})
	if err != nil {
		t.Fatal(err)
	}
	want := "attachment:/in-it_9/0"
	disp := string(NoticeDisplay(it))
	if !strings.Contains(disp, want) || strings.Contains(disp, pending) {
		t.Fatalf("NoticeDisplay = %s, want %q resolved", disp, want)
	}
	entry := string(StreamEntry(it).Message)
	if !strings.Contains(entry, want) || strings.Contains(entry, pending) {
		t.Fatalf("StreamEntry.Message = %s, want %q resolved", entry, want)
	}
	se := StreamEntry(it)
	if len(se.Attachments) != 0 || len(se.PartOrder) != 0 {
		t.Fatalf("TaskNotice StreamEntry leaked attachments=%+v part_order=%v", se.Attachments, se.PartOrder)
	}
	tv := TurnViewOf(context.Background(), nil, "o1", it)
	if len(tv.Message.Files) != 0 || len(tv.Message.PartOrder) != 0 {
		t.Fatalf("TaskNotice TurnView leaked files=%+v part_order=%v", tv.Message.Files, tv.Message.PartOrder)
	}
}

func TestMixedTurnViewAndStreamEntryExposeFilesAndPartOrder(t *testing.T) {
	t.Parallel()
	q := resourceuri.AttachmentRef{Node: "n1", Index: 1}
	it, err := domain.RestoreItem(domain.ItemSnapshot{
		ID: "it_10", Owner: "o1", Branch: "b1", Kind: domain.Turn, Mode: domain.Queued,
		Content: domain.Content{
			Text:  "mixed turn",
			Files: []string{"image/png;u/o1/img1.png", "image/jpeg;u/o1/img2.jpg"},
			ImageMetas: []domain.ImageMeta{
				{FileID: "f_img1", Size: 101},
				{FileID: "f_img2", Size: 202},
			},
			Quoted: []*resourceuri.AttachmentRef{nil, &q},
			Attachments: []domain.Attachment{
				{Key: "u/o1/file1.pdf", FileID: "f_pdf", Name: "file1.pdf", Mime: "application/pdf", Size: 303},
				{Key: "u/o1/file2.md", FileID: "f_md", Name: "file2.md", Mime: "text/markdown", Size: 404},
			},
			PartOrder: []domain.PartKind{domain.PartFile, domain.PartImage, domain.PartFile, domain.PartImage},
		},
		Key: "sub-10", Seq: 10, State: domain.StatePending, QueuedAt: time.Now(),
	})
	if err != nil {
		t.Fatal(err)
	}

	v := TurnViewOf(context.Background(), nil, "o1", it)
	wantImages := []TurnImageView{
		{Key: "u/o1/img1.png", FileID: "f_img1", MIMEType: "image/png", Size: 101},
		{Key: "u/o1/img2.jpg", FileID: "f_img2", MIMEType: "image/jpeg", Size: 202, QuotedRef: "attachment:/n1/1"},
	}
	wantFiles := []TurnFileView{
		{Key: "u/o1/file1.pdf", FileID: "f_pdf", Name: "file1.pdf", MIMEType: "application/pdf", Size: 303},
		{Key: "u/o1/file2.md", FileID: "f_md", Name: "file2.md", MIMEType: "text/markdown", Size: 404},
	}
	wantOrder := []domain.PartKind{domain.PartFile, domain.PartImage, domain.PartFile, domain.PartImage}
	if !reflect.DeepEqual(v.Message.Images, wantImages) {
		t.Fatalf("TurnView images = %+v, want %+v", v.Message.Images, wantImages)
	}
	if !reflect.DeepEqual(v.Message.Files, wantFiles) {
		t.Fatalf("TurnView files = %+v, want %+v", v.Message.Files, wantFiles)
	}
	if !slices.Equal(v.Message.PartOrder, wantOrder) {
		t.Fatalf("TurnView part_order = %v, want %v", v.Message.PartOrder, wantOrder)
	}
	v.Message.PartOrder[0] = domain.PartImage
	if it.Content().PartOrder[0] != domain.PartFile {
		t.Fatal("TurnView PartOrder aliased item Content.PartOrder")
	}

	e := StreamEntry(it)
	wantAtts := []runevent.InboxAttachment{
		{Key: "u/o1/file1.pdf", FileID: "f_pdf", Name: "file1.pdf", MIMEType: "application/pdf", Size: 303},
		{Key: "u/o1/file2.md", FileID: "f_md", Name: "file2.md", MIMEType: "text/markdown", Size: 404},
	}
	wantStreamOrder := []string{"file", "image", "file", "image"}
	if !reflect.DeepEqual(e.Attachments, wantAtts) {
		t.Fatalf("StreamEntry attachments = %+v, want %+v", e.Attachments, wantAtts)
	}
	if !slices.Equal(e.PartOrder, wantStreamOrder) {
		t.Fatalf("StreamEntry part_order = %v, want %v", e.PartOrder, wantStreamOrder)
	}

	// Single-kind file-only turn exposes files/attachments and omits part_order.
	filesOnly, err := domain.RestoreItem(domain.ItemSnapshot{
		ID: "it_11", Owner: "o1", Branch: "b1", Kind: domain.Turn, Mode: domain.Queued,
		Content: domain.Content{
			Text:        "doc only",
			Attachments: []domain.Attachment{{Key: "u/o1/file1.pdf", FileID: "f_pdf", Name: "file1.pdf", Mime: "application/pdf", Size: 303}},
		},
		Key: "sub-11", Seq: 11, State: domain.StatePending, QueuedAt: time.Now(),
	})
	if err != nil {
		t.Fatal(err)
	}
	vf := TurnViewOf(context.Background(), nil, "o1", filesOnly)
	if len(vf.Message.Files) != 1 || vf.Message.Files[0].Name != "file1.pdf" || len(vf.Message.PartOrder) != 0 {
		t.Fatalf("files-only TurnView = %+v", vf.Message)
	}
	ef := StreamEntry(filesOnly)
	if len(ef.Attachments) != 1 || ef.Attachments[0].Name != "file1.pdf" || len(ef.PartOrder) != 0 {
		t.Fatalf("files-only StreamEntry = attachments=%+v part_order=%v", ef.Attachments, ef.PartOrder)
	}

	// Internal attachments on a Turn are excluded and suppress mismatched part_order.
	withInternal, err := domain.RestoreItem(domain.ItemSnapshot{
		ID: "it_12", Owner: "o1", Branch: "b1", Kind: domain.Turn, Mode: domain.Queued,
		Content: domain.Content{
			Text:  "internal filtered",
			Files: []string{"image/png;u/o1/img1.png"},
			Attachments: []domain.Attachment{
				{Key: "u/o1/file1.pdf", FileID: "f_pdf", Name: "file1.pdf", Mime: "application/pdf", Size: 303},
				{Key: "u/o1/spill.txt", Name: "spill.txt", Mime: "text/plain", Size: 999, Internal: true},
			},
			PartOrder: []domain.PartKind{domain.PartFile, domain.PartImage, domain.PartFile},
		},
		Key: "sub-12", Seq: 12, State: domain.StatePending, QueuedAt: time.Now(),
	})
	if err != nil {
		t.Fatal(err)
	}
	vi := TurnViewOf(context.Background(), nil, "o1", withInternal)
	if len(vi.Message.Files) != 1 || vi.Message.Files[0].Key != "u/o1/file1.pdf" || len(vi.Message.PartOrder) != 0 {
		t.Fatalf("internal-filtered TurnView = %+v", vi.Message)
	}
	ei := StreamEntry(withInternal)
	if len(ei.Attachments) != 1 || ei.Attachments[0].Key != "u/o1/file1.pdf" || len(ei.PartOrder) != 0 {
		t.Fatalf("internal-filtered StreamEntry = attachments=%+v part_order=%v", ei.Attachments, ei.PartOrder)
	}
	rawView, err := json.Marshal(vi.Message)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(rawView), "spill.txt") || strings.Contains(string(rawView), "part_order") {
		t.Fatalf("internal-filtered TurnView JSON leaked internal file or part_order: %s", rawView)
	}
}
