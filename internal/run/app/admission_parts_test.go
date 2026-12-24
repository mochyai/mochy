package app_test

import (
	"encoding/json"
	"errors"
	"testing"

	inboxdomain "github.com/mochyai/mochy/internal/inbox/domain"
	"github.com/mochyai/mochy/internal/msg"
	runapp "github.com/mochyai/mochy/internal/run/app"
	rundomain "github.com/mochyai/mochy/internal/run/domain"
	loopdomain "github.com/mochyai/mochy/internal/run/domain/loop"
)

func parts(ps ...msg.MessageInputPart) *msg.Message {
	return &msg.Message{Role: "user", UserInputMultiContent: ps}
}

func textPart(s string) msg.MessageInputPart {
	return msg.MessageInputPart{Type: "text", Text: s}
}

func imagePart() msg.MessageInputPart { return msg.MessageInputPart{Type: "image_url"} }

func TestAdmitTextPartsKeepBoundary(t *testing.T) {
	t.Parallel()
	one(t, func(t *testing.T, d fx) {
		p := plan(t, "1", rundomain.NewTree(), "t-1", "b-1")
		p.Message = parts(textPart("first"), textPart("second"))
		if _, err := d.Stores.Admit(ctx, p); err != nil {
			t.Fatal(err)
		}
		// The run's message is in history, joined as the inbox
		// would store it.
		got := userTexts(t, d, p.Branch)
		if want := "first\n\nsecond"; len(got) != 1 || got[0] != want {
			t.Fatalf("history users %q, want [%q]", got, want)
		}
	})
}

func TestAdmitNonTextPartRejected(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name string
		m    *msg.Message
	}{
		{"image only", parts(imagePart())},
		{"text and image", parts(textPart("look"), imagePart())},
		{"file", parts(textPart("read"), msg.MessageInputPart{Type: "file_url"})},
		{"content and image", &msg.Message{Role: "user", Content: "hi", UserInputMultiContent: []msg.MessageInputPart{imagePart()}}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			one(t, func(t *testing.T, d fx) {
				p := plan(t, "1", rundomain.NewTree(), "t-1", "b-1")
				p.Message = c.m
				if _, err := d.Stores.Admit(ctx, p); !errors.Is(err, runapp.ErrUnsupportedContent) {
					t.Fatalf("new run: err = %v, want ErrUnsupportedContent", err)
				}
				if _, err := d.Runs.Get(ctx, p.Run.ID); !errors.Is(err, rundomain.ErrRunNotFound) {
					t.Fatalf("rejected admission inserted its run: %v", err)
				}
				first := admitNew(t, d, "2")
				q := runapp.AdmissionPlan{Owner: owner, Branch: first.Branch, Tree: first.Tree, Key: "k-q", Message: c.m}
				if _, err := d.Stores.Admit(ctx, q); !errors.Is(err, runapp.ErrUnsupportedContent) {
					t.Fatalf("queue only: err = %v, want ErrUnsupportedContent", err)
				}
				if n := queue(t, d, first.Branch); n != 0 {
					t.Fatalf("inbox holds %d items, want none (the first turn is in history)", n)
				}
			})
		})
	}
}

// keyed is an image part naming stored object key, built from JSON:
// tests may not name eino's part types.
func keyed(t *testing.T, key string) msg.MessageInputPart { return keyedAs(t, key, "Image/PNG") }

func keyedAs(t *testing.T, key, mime string) msg.MessageInputPart {
	t.Helper()
	var p msg.MessageInputPart
	b := []byte(`{"type":"image_url","image":{"mime_type":"` + mime + `"}}`)
	if err := json.Unmarshal(b, &p); err != nil {
		t.Fatal(err)
	}
	msg.SetInputBlobKey(&p, key)
	return p
}

// Four stored images with text are admitted; the run's user
// node carries the text and the four images in order, by key, each under
// its bare type (files' image rule takes "image/png; charset=binary").
func TestAdmitStoredImages(t *testing.T) {
	t.Parallel()
	one(t, func(t *testing.T, d fx) {
		keys := []string{"u/u1/images/uploaded/a.png", "u/u1/images/uploaded/b.png", "u/u1/images/uploaded/c.png", "u/u1/images/uploaded/d.png"}
		w := write(t, d, "1")
		p := plan(t, "2", rundomain.ExistingBranch(w.Branch), w.Tree, w.Branch)
		p.Run = nil
		p.Message = parts(textPart("look"), keyed(t, keys[0]), keyed(t, keys[1]), keyed(t, keys[2]), keyedAs(t, keys[3], "image/png; charset=binary"))
		if c, err := d.Stores.Admit(ctx, p); err != nil || !c.Queued {
			t.Fatalf("Commit = %+v, %v", c, err)
		}
		open(t, d, w)
		got, err := writes(d).ClaimInputs(ctx, w, loopdomain.ClaimPlan{Items: pending(t, d, w.Branch, inboxdomain.RoundBoundary)}, nil, nil)
		if err != nil || len(got.Entries) != 1 {
			t.Fatalf("Claimed %+v, %v", got, err)
		}
		h, err := d.Stores.Conversation.ReadMessages(ctx, w.Branch)
		if err != nil {
			t.Fatal(err)
		}
		ms := messagesOf(t, h)
		m := ms[len(ms)-1].Msg
		ps := m.UserInputMultiContent
		if m.Content != "" || len(ps) != 5 || ps[0].Text != "look" {
			t.Fatalf("user node %q with %d parts", m.Content, len(ps))
		}
		for i, k := range keys {
			img := ps[i+1].Image
			gotKey, ok := msg.InputBlobKey(ps[i+1])
			if img == nil || img.URL != nil || !ok || gotKey != k || img.MIMEType != "image/png" {
				t.Fatalf("part %d = %+v, want image %s", i+1, ps[i+1], k)
			}
		}
	})
}

// inlined is an image part holding its bytes, as compat leaves one whose
// store failed.
func inlined(t *testing.T, b64 string) msg.MessageInputPart {
	t.Helper()
	var p msg.MessageInputPart
	b := []byte(`{"type":"image_url","image":{"base64data":"` + b64 + `","mime_type":"image/png"}}`)
	if err := json.Unmarshal(b, &p); err != nil {
		t.Fatal(err)
	}
	return p
}

// An image whose store failed is admitted inline beside a stored one: the
// queued turn reaches history with its base64 kept, in order, as the old
// system kept it.
func TestAdmitInlineImageKeepsBase64(t *testing.T) {
	t.Parallel()
	one(t, func(t *testing.T, d fx) {
		stored := "u/u1/images/uploaded/a.png"
		w := write(t, d, "1")
		p := plan(t, "2", rundomain.ExistingBranch(w.Branch), w.Tree, w.Branch)
		p.Run = nil
		p.Message = parts(textPart("look"), inlined(t, "aGk="), keyed(t, stored))
		if c, err := d.Stores.Admit(ctx, p); err != nil || !c.Queued {
			t.Fatalf("Commit = %+v, %v", c, err)
		}
		open(t, d, w)
		got, err := writes(d).ClaimInputs(ctx, w, loopdomain.ClaimPlan{Items: pending(t, d, w.Branch, inboxdomain.RoundBoundary)}, nil, nil)
		if err != nil || len(got.Entries) != 1 {
			t.Fatalf("Claimed %+v, %v", got, err)
		}
		h, err := d.Stores.Conversation.ReadMessages(ctx, w.Branch)
		if err != nil {
			t.Fatal(err)
		}
		ms := messagesOf(t, h)
		ps := ms[len(ms)-1].Msg.UserInputMultiContent
		if len(ps) != 3 || ps[0].Text != "look" {
			t.Fatalf("user node parts %+v", ps)
		}
		if img := ps[1].Image; img == nil || img.URL != nil || img.Base64Data == nil || *img.Base64Data != "aGk=" || img.MIMEType != "image/png" {
			t.Fatalf("inline part = %+v", ps[1])
		}
		if img := ps[2].Image; img == nil || img.URL != nil {
			t.Fatalf("stored part = %+v", ps[2])
		}
		if gotKey, ok := msg.InputBlobKey(ps[2]); !ok || gotKey != stored {
			t.Fatalf("stored part key = %q (%v), want %q", gotKey, ok, stored)
		}
	})
}
