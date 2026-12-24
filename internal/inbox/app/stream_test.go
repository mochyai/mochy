package app

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/inbox/domain"
	"github.com/mochyai/mochy/internal/msg/wire"
	"github.com/mochyai/mochy/internal/resourceuri"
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
}
