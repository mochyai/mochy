package app

import (
	"context"
	"errors"
	"testing"

	"github.com/cloudwego/eino/schema"

	filesdomain "github.com/mochyai/mochy/internal/files/domain"
	"github.com/mochyai/mochy/internal/model/domain"
	"github.com/mochyai/mochy/internal/msg"
)

const refused = `{"error":{"message":"Cannot fetch content from the provided URL."}}`

func setInline(e *bindEnv, ch domain.ChannelID) {
	s := e.routes.chans[ch]
	s.InlineImages = true
	e.routes.chans[ch] = s
}

func imageHistory() []*schema.Message {
	return []*schema.Message{{Role: schema.User, UserInputMultiContent: []schema.MessageInputPart{
		textPart("color?"), blobImage("a.png")}}}
}

func sentImage(t *testing.T, in []*schema.Message) *schema.MessageInputImage {
	t.Helper()
	return in[0].UserInputMultiContent[1].Image
}

// Model rows 54 and 65 (old TestChatImageLinkRefusedRetriesInline): an
// upstream that cannot fetch the signed link is retried silently on the same
// channel with base64 alone (bad_request fast-fail cap still runs inline retry
// #1 quietly); no channel switch. The channel keeps sending inline for the
// rest of the call.
func TestLinkRefusedRetriesInline(t *testing.T) {
	t.Parallel()
	for _, stream := range []bool{false, true} {
		e := newBindEnv(t, "a", "b")
		e.sender.script["a"] = []reply{{status: 400, body: []string{refused}}}
		var log noticeLog
		e.spec.Notices = &log
		b, err := e.router.Bind(context.Background(), e.spec)
		if err != nil {
			t.Fatal(err)
		}
		switches := 0
		if _, err := agentRunWith(t, b, stream, &switches, imageHistory()); err != nil {
			t.Fatalf("stream=%v: %v", stream, err)
		}
		retries, fallbacks := log.snapshot()
		if got := e.sender.channels(); len(got) != 2 || got[0] != "a" || got[1] != "a" || len(fallbacks) != 0 {
			t.Fatalf("stream=%v: sent %v, fallbacks %+v", stream, got, fallbacks)
		}
		if first := sentImage(t, e.chats.inputs[0]); first.URL == nil || first.Base64Data != nil {
			t.Fatalf("first try = %+v", first.MessagePartCommon)
		}
		if again := sentImage(t, e.chats.inputs[1]); again.URL != nil || again.Base64Data == nil {
			t.Fatalf("retry = %+v", again.MessagePartCommon)
		}
		if len(retries) != 0 {
			t.Fatalf("retries = %+v, want silent fast retry", retries)
		}
		if !e.usage.paired() {
			t.Fatalf("usage = %v", e.usage.events)
		}
		if _, err := b.Model.Generate(context.Background(), imageHistory()); err != nil {
			t.Fatal(err)
		}
		if last := sentImage(t, e.chats.inputs[2]); last.URL != nil || last.Base64Data == nil {
			t.Fatalf("later round = %+v", last.MessagePartCommon)
		}
	}
}

// Rejection of the remaining image link ends the alternatives. No third
// upstream request may repeat a combination or lose an attachment.
func TestMixedRefusalDoesNotCycleBackToImageLinks(t *testing.T) {
	t.Parallel()
	e := newBindEnvAt(t, "", domain.FormatOpenAIResponses, "a")
	e.router.images = &fittingImages{blobs: map[string][]byte{
		"a.png": make([]byte, filesdomain.MaxFitSourceBytes+1), "small.pdf": []byte("%PDF-1.7 small"),
	}}
	e.sender.script["a"] = failing(3, 400, refused)
	bound, err := e.router.Bind(t.Context(), e.spec)
	if err != nil {
		t.Fatal(err)
	}
	defer bound.Release()
	in := imageHistory()
	file := schema.MessageInputPart{Type: schema.ChatMessagePartTypeFileURL, File: &schema.MessageInputFile{Name: "small.pdf"}}
	msg.SetInputBlobKey(&file, "small.pdf")
	in[0].UserInputMultiContent = append(in[0].UserInputMultiContent, file)
	_, err = bound.Model.Generate(t.Context(), in)
	for range 2 {
		if err == nil || !bound.Failover.ShouldFailover(t.Context(), nil, err) {
			t.Fatalf("expected bounded retry: %v", err)
		}
		next, _, nextErr := bound.Failover.GetFailoverModel(t.Context(), nil)
		if nextErr != nil {
			t.Fatal(nextErr)
		}
		_, err = next.Generate(t.Context(), in)
	}
	var imgErr *ImageUndeliverable
	if !errors.As(err, &imgErr) || imgErr.Reason != ImageReasonTooLarge || bound.Failover.ShouldFailover(t.Context(), nil, err) {
		t.Fatalf("expected terminal image failure: %v", err)
	}
	if len(e.chats.inputs) != 2 || e.sender.count("a") != 2 || !e.usage.paired() {
		t.Fatalf("sent=%d usage=%v", len(e.chats.inputs), e.usage.events)
	}
	if e.chats.inputs[0][0].UserInputMultiContent[2].File.URL == nil || e.chats.inputs[1][0].UserInputMultiContent[2].File.Base64Data == nil || sentImage(t, e.chats.inputs[1]).URL == nil {
		t.Fatal("expected image link plus inline file on retry")
	}
}

// A failure that is no link refusal, or a refusal of a request that sent
// no link, is retried as any other: the images keep how they were sent.
func TestOnlyALinkRefusalInlines(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name   string
		inline bool
		rep    reply
	}{
		{"another failure", false, reply{status: 503, body: []string{"overloaded"}}},
		{"nothing linked", true, reply{status: 400, body: []string{refused}}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			e := newBindEnv(t, "a")
			if c.inline {
				setInline(e, "a")
			}
			e.sender.script["a"] = []reply{c.rep}
			b, err := e.router.Bind(context.Background(), e.spec)
			if err != nil {
				t.Fatal(err)
			}
			switches := 0
			if _, err := agentRunWith(t, b, true, &switches, imageHistory()); err != nil {
				t.Fatal(err)
			}
			first, again := sentImage(t, e.chats.inputs[0]), sentImage(t, e.chats.inputs[1])
			if (first.URL == nil) != (again.URL == nil) {
				t.Fatalf("first %+v, retry %+v", first.MessagePartCommon, again.MessagePartCommon)
			}
		})
	}
}
