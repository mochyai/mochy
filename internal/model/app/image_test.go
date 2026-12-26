package app

import (
	"context"
	"encoding/base64"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/cloudwego/eino/schema"

	filesdomain "github.com/mochyai/mochy/internal/files/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/model/app/media"
	"github.com/mochyai/mochy/internal/model/domain"
	"github.com/mochyai/mochy/internal/msg"
)

func (c *call) prepareMedia(ctx context.Context, cand domain.Candidate, input []*schema.Message) ([]*schema.Message, media.LinkKinds, error) {
	return c.media.Prepare(ctx, c.mediaCtx(), cand, input)
}

// The image fixtures compare the presence of a link across attempts.
func (c *call) prepare(ctx context.Context, cand domain.Candidate, input []*schema.Message) ([]*schema.Message, bool, error) {
	out, links, err := c.prepareMedia(ctx, cand, input)
	return out, links != 0, err
}

func TestFileProjectionRequiresUsableRepresentation(t *testing.T) {
	t.Parallel()
	const key = "private-file.pdf"
	file := schema.MessageInputPart{Type: schema.ChatMessagePartTypeFileURL, File: &schema.MessageInputFile{}}
	msg.SetInputBlobKey(&file, key)
	for _, tc := range []struct {
		name       string
		public     bool
		format     domain.Format
		wantSigns  int
		wantInline bool
	}{
		{"private store", false, domain.FormatOpenAIResponses, 0, true},
		{"native inline file", true, domain.FormatGoogle, 0, true},
		{"file signing failed", true, domain.FormatOpenAIResponses, 1, true},
		{"image links do not imply file support", true, domain.FormatOpenAI, 0, false},
		{"no file representation", false, domain.FormatAnthropic, 0, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			img := &fakeImages{signErr: errors.New(key)}
			c := &call{r: &Router{images: img, publicURL: tc.public}, spec: CallSpec{Owner: owner}}
			in := []*schema.Message{{Role: schema.User, UserInputMultiContent: []schema.MessageInputPart{file}}}
			out, linked, err := c.prepareMedia(t.Context(), domain.Candidate{Format: tc.format}, in)
			if img.signs != tc.wantSigns || linked != 0 {
				t.Fatalf("links=%d signs=%d", linked, img.signs)
			}
			if !tc.wantInline {
				if !errors.Is(err, ErrFileUndeliverable) || out != nil || img.fileReads != 0 {
					t.Fatalf("unsupported file: reads=%d err=%v", img.fileReads, err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			p := out[0].UserInputMultiContent[0]
			if _, leaked := msg.InputBlobKey(p); leaked || p.File.URL != nil || p.File.Base64Data == nil || *p.File.Base64Data != base64.StdEncoding.EncodeToString([]byte("file:"+key)) {
				t.Fatal("expected only inline file bytes")
			}
		})
	}
	img := &fakeImages{signErr: errors.New(key), readErr: errors.New(key)}
	c := &call{r: &Router{publicURL: true, images: img}, spec: CallSpec{Owner: owner}}
	for _, m := range []*schema.Message{
		{Role: schema.User, UserInputMultiContent: []schema.MessageInputPart{{Type: schema.ChatMessagePartTypeFileURL, File: &schema.MessageInputFile{}}}},
		{Role: schema.Tool, UserInputMultiContent: []schema.MessageInputPart{file}},
		{Role: schema.User, UserInputMultiContent: []schema.MessageInputPart{file}},
	} {
		out, _, err := c.prepareMedia(t.Context(), domain.Candidate{Format: domain.FormatOpenAIResponses}, []*schema.Message{m})
		if !errors.Is(err, ErrFileUndeliverable) || strings.Contains(err.Error(), key) || out != nil {
			t.Fatalf("unrepresentable file on %s: %v", m.Role, err)
		}
	}
}

func TestFileProjectionSwitchesOnlyForCandidateLimit(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name               string
		first              domain.Format
		readErr            error
		manual, switchable bool
	}{
		{"format cannot carry files", domain.FormatOpenAI, nil, false, true},
		{"file needs a download URL", domain.FormatGoogle, filesdomain.ErrTooLarge, false, true},
		{"missing file", domain.FormatGoogle, filesdomain.ErrNotFound, false, false},
		{"manual selection", domain.FormatOpenAI, nil, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newBindEnvAt(t, "", domain.FormatOpenAIResponses, "a", "b")
			first := e.routes.chans["a"]
			first.Format, first.Formats = tc.first, []domain.Format{tc.first}
			e.routes.chans["a"] = first
			e.images.readErr = tc.readErr
			if tc.manual {
				e.manual()
			}
			var log noticeLog
			e.spec.Notices = &log
			bound, err := e.router.Bind(t.Context(), e.spec)
			if err != nil {
				t.Fatal(err)
			}
			defer bound.Release()
			file := schema.MessageInputPart{Type: schema.ChatMessagePartTypeFileURL, File: &schema.MessageInputFile{Name: "doc.pdf"}}
			msg.SetInputBlobKey(&file, "private-doc-key")
			history := []*schema.Message{{Role: schema.User, UserInputMultiContent: []schema.MessageInputPart{textPart("read"), file}}}
			_, err = bound.Model.Generate(t.Context(), history)
			if !errors.Is(err, ErrFileUndeliverable) || strings.Contains(err.Error(), "private-doc-key") || bound.Failover.ShouldFailover(t.Context(), nil, err) != tc.switchable {
				t.Fatalf("first candidate error: %v", err)
			}
			wantUsage := []string{"begin:a", "finish:a:failed"}
			if tc.switchable {
				next, _, err := bound.Failover.GetFailoverModel(t.Context(), nil)
				if err != nil {
					t.Fatal(err)
				}
				if _, err := next.Generate(t.Context(), history); err != nil {
					t.Fatal(err)
				}
				wantUsage = append(wantUsage, "begin:b", "finish:b:ok")
				if len(e.chats.inputs) != 1 || e.chats.inputs[0][0].UserInputMultiContent[1].File.URL == nil || e.sender.count("b") != 1 {
					t.Fatal("compatible candidate did not receive the file exactly once")
				}
			} else if e.sender.count("b") != 0 {
				t.Fatal("unexpected fallback")
			}
			retries, moves := log.snapshot()
			if len(retries) != 0 || (tc.switchable && (len(moves) != 1 || moves[0].Reason != domain.ReasonFileUnsupported)) || (!tc.switchable && len(moves) != 0) {
				t.Fatalf("retries=%v moves=%v", retries, moves)
			}
			if e.sender.count("a") != 0 || len(e.states.failing()) != 0 || !slices.Equal(e.usage.events, wantUsage) || !e.usage.paired() {
				t.Fatalf("sent=%v health=%v usage=%v", e.sender.channels(), e.states.failing(), e.usage.events)
			}
		})
	}
}

func TestHistoricalFileProjectionPreservesOrExplains(t *testing.T) {
	t.Parallel()
	file := schema.MessageInputPart{Type: schema.ChatMessagePartTypeFileURL, File: &schema.MessageInputFile{Name: "private.pdf"}}
	msg.SetInputBlobKey(&file, "private-doc-key")
	original := &schema.Message{Role: schema.User, Content: "beforeafter", UserInputMultiContent: []schema.MessageInputPart{textPart("before"), file, textPart("after")}}
	history := []*schema.Message{original, schema.AssistantMessage("ok", nil), schema.UserMessage("continue")}
	for _, tc := range []struct {
		name    string
		format  domain.Format
		readErr error
		omit    bool
	}{
		{"link", domain.FormatOpenAIResponses, nil, false},
		{"inline", domain.FormatGoogle, nil, false},
		{"unsupported", domain.FormatAnthropic, nil, true},
		{"too large for inline", domain.FormatGoogle, filesdomain.ErrTooLarge, true},
		{"missing", domain.FormatGoogle, filesdomain.ErrNotFound, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := &call{r: &Router{publicURL: true, images: &fakeImages{readErr: tc.readErr}}, spec: CallSpec{Owner: owner}}
			cand := domain.Candidate{Format: tc.format}
			out, linked, err := c.prepareMedia(t.Context(), cand, history)
			if err != nil || len(out) != 3 || out[2].Content != "continue" {
				t.Fatalf("follow-up blocked: %v", err)
			}
			if tc.omit {
				if linked != 0 || !strings.HasPrefix(out[0].Content, "before[historical file omitted:") || !strings.HasSuffix(out[0].Content, "]after") || strings.Contains(out[0].Content, "private") {
					t.Fatalf("missing, misplaced or unsafe omission: %q", out[0].Content)
				}
				current := []*schema.Message{original, msg.MarkInputNotice(schema.UserMessage("notice"))}
				if _, _, err := c.prepareMedia(t.Context(), cand, current); !errors.Is(err, ErrFileUndeliverable) {
					t.Fatalf("current file lost: %v", err)
				}
				currentInj := []*schema.Message{original, msg.DeveloperMessage("inj")}
				if _, _, err := c.prepareMedia(t.Context(), cand, currentInj); !errors.Is(err, ErrFileUndeliverable) {
					t.Fatalf("current file after injection lost: %v", err)
				}
			} else {
				parts := out[0].UserInputMultiContent
				if len(parts) != 3 || parts[1].File == nil {
					t.Fatal("compatible history lost its file")
				}
				if tc.format == domain.FormatOpenAIResponses {
					if linked != media.FileLinks || parts[1].File.URL == nil {
						t.Fatal("expected file URL")
					}
				} else if linked != 0 || parts[1].File.Base64Data == nil {
					t.Fatal("expected inline file")
				}
			}
			p := original.UserInputMultiContent[1]
			if k, ok := msg.InputBlobKey(p); !ok || k != "private-doc-key" || p.File.URL != nil || p.File.Base64Data != nil {
				t.Fatal("stored file changed")
			}
		})
	}
}

func textPart(s string) schema.MessageInputPart {
	return schema.MessageInputPart{Type: schema.ChatMessagePartTypeText, Text: s}
}

func blobImage(key string) schema.MessageInputPart {
	p := schema.MessageInputPart{Type: schema.ChatMessagePartTypeImageURL, Image: &schema.MessageInputImage{
		MessagePartCommon: schema.MessagePartCommon{MIMEType: "image/png"}}}
	msg.SetInputBlobKey(&p, key)
	return p
}

func b64(key string) string { return base64.StdEncoding.EncodeToString([]byte("img:" + key)) }

// A user message with an image goes out as parts with no Content, one with
// text parts only as their joined Content; an assistant message with images
// preserves its AssistantGenMultiContent so media.go resolves blob URLs and
// protocol adapters decide same-origin preservation vs hoisting; a tool result
// keeps its parts. Stored messages are never mutated.
func TestShapeForModel(t *testing.T) {
	t.Parallel()
	mixed := &schema.Message{Role: schema.User, Content: "look", UserInputMultiContent: []schema.MessageInputPart{
		textPart("look"), blobImage("k")}}
	texts := &schema.Message{Role: schema.User, UserInputMultiContent: []schema.MessageInputPart{
		textPart("a"), textPart("b")}}
	gen := &schema.Message{Role: schema.Assistant, Content: "drawn", AssistantGenMultiContent: []schema.MessageOutputPart{
		{Type: schema.ChatMessagePartTypeText, Text: "drawn"},
		{Type: schema.ChatMessagePartTypeImageURL, Image: &schema.MessageOutputImage{}}}}
	plain := schema.UserMessage("hi")
	in := []*schema.Message{mixed, texts, gen, plain}
	out := media.ShapeForModel(in)
	if out[0].Content != "" || len(out[0].UserInputMultiContent) != 2 {
		t.Fatalf("user [text, image] = %+v", out[0])
	}
	if out[1].Content != "ab" || out[1].UserInputMultiContent != nil {
		t.Fatalf("user [text, text] = %+v", out[1])
	}
	if out[2].Content != "" || len(out[2].AssistantGenMultiContent) != 2 {
		t.Fatalf("assistant parts = %+v", out[2])
	}
	if out[3] != plain {
		t.Fatal("a plain message was copied")
	}
	if mixed.Content != "look" || len(texts.UserInputMultiContent) != 2 || gen.Content != "drawn" || len(gen.AssistantGenMultiContent) != 2 {
		t.Fatal("stored messages changed")
	}
}

// Model rows 58 and 79 (old TestInlineImages_*): with inline_images every
// round of one call sends base64 without the link, and each image is read
// once however many rounds resend it; the history is not changed.
func TestInlineImagesReadOncePerCall(t *testing.T) {
	t.Parallel()
	e := newBindEnv(t, "a")
	setInline(e, "a")
	b, err := e.router.Bind(context.Background(), e.spec)
	if err != nil {
		t.Fatal(err)
	}
	history := []*schema.Message{{Role: schema.User, UserInputMultiContent: []schema.MessageInputPart{
		textPart("color?"), blobImage("a.png"), blobImage("b.png")}}}
	for round := 0; round < 3; round++ {
		if _, err := b.Model.Generate(context.Background(), history); err != nil {
			t.Fatal(err)
		}
		history = append(history, schema.AssistantMessage("…", nil))
	}
	if e.images.reads != 2 || e.images.signs != 0 {
		t.Fatalf("reads=%d signs=%d, want 2 and 0", e.images.reads, e.images.signs)
	}
	for _, in := range e.chats.inputs {
		ps := in[0].UserInputMultiContent
		for i, key := range []string{"a.png", "b.png"} {
			img := ps[i+1].Image
			if img.URL != nil || img.Base64Data == nil || *img.Base64Data != b64(key) {
				t.Fatalf("round sent %+v", img.MessagePartCommon)
			}
		}
	}
	if k, ok := msg.InputBlobKey(history[0].UserInputMultiContent[1]); !ok || k != "a.png" || history[0].UserInputMultiContent[1].Image.URL != nil {
		t.Fatal("history rewritten")
	}
}

// Old TestToolImagesModel*: a tool result's images always go inline,
// whatever the channel, in one shape (no Content, text then images), so
// the request rebuilt from history is the same every round; an image that
// cannot be read is said instead of sent.
func TestToolImagesAlwaysInline(t *testing.T) {
	t.Parallel()
	e := newBindEnv(t, "a")
	b, err := e.router.Bind(context.Background(), e.spec)
	if err != nil {
		t.Fatal(err)
	}
	result := &schema.Message{Role: schema.Tool, ToolCallID: "c", Content: "Read image: /a.png",
		UserInputMultiContent: []schema.MessageInputPart{blobImage("a.png")}}
	gone := &schema.Message{Role: schema.Tool, ToolCallID: "d", Content: "Read image: /b.png",
		UserInputMultiContent: []schema.MessageInputPart{blobImage("missing")}}
	e.images.missing = map[string]bool{"missing": true}
	for range 2 {
		if _, err := b.Model.Generate(context.Background(), []*schema.Message{result, gone}); err != nil {
			t.Fatal(err)
		}
	}
	first, second := e.chats.inputs[0], e.chats.inputs[1]
	ps := first[0].UserInputMultiContent
	if first[0].Content != "" || len(ps) != 2 || ps[0].Text != "Read image: /a.png" || ps[1].Image.URL != nil ||
		*ps[1].Image.Base64Data != b64("a.png") {
		t.Fatalf("tool shape = %q %+v", first[0].Content, ps)
	}
	if *second[0].UserInputMultiContent[1].Image.Base64Data != *ps[1].Image.Base64Data {
		t.Fatal("rounds differ")
	}
	g := first[1].UserInputMultiContent
	if len(g) != 1 || g[0].Text != "Read image: /b.png\n[image omitted: image file is no longer available]" {
		t.Fatalf("lost image = %+v", g)
	}
	if e.images.signs != 0 || e.images.reads != 1 {
		t.Fatalf("reads=%d signs=%d", e.images.reads, e.images.signs)
	}
}

// Model row 65 (old TestSignMessages_SignFailure, download fallback): when
// a link cannot be signed the image goes inline instead, and no link was
// sent.
func TestSignFailureInlines(t *testing.T) {
	t.Parallel()
	buf := captureLog(t)
	img := &fakeImages{signErr: errFake}
	cl := &call{r: &Router{images: img, publicURL: true}, spec: CallSpec{Owner: owner}}
	out, linked, err := cl.prepare(context.Background(), domain.Candidate{Format: domain.FormatOpenAI}, blobMessages())
	if err != nil {
		t.Fatal(err)
	}
	p := out[0].UserInputMultiContent[1].Image
	if linked || p.URL != nil || p.Base64Data == nil || *p.Base64Data != b64("img1") || img.signs != 1 || img.reads != 1 {
		t.Fatalf("linked=%v part=%+v signs=%d reads=%d", linked, p.MessagePartCommon, img.signs, img.reads)
	}
	if buf.Len() != 0 {
		t.Fatalf("an inlined image was reported unresolved: %q", buf.String())
	}
}

// AssistantGenMultiContent images are also detected by hasBlob and resolved
// by rewrite; in all cases (signed, inlined, or unresolved) the internal
// blob key is stripped from the copy without mutating the input.
func TestRewriteAssistantOutputClearsBlobKey(t *testing.T) {
	t.Parallel()
	makeMsg := func(key string) *schema.Message {
		part := schema.MessageOutputPart{
			Type:  schema.ChatMessagePartTypeImageURL,
			Image: &schema.MessageOutputImage{MessagePartCommon: schema.MessagePartCommon{MIMEType: "image/png"}},
			Extra: map[string]any{"keep": "ok"},
		}
		msg.SetOutputBlobKey(&part, key)
		return &schema.Message{
			Role:                     schema.Assistant,
			AssistantGenMultiContent: []schema.MessageOutputPart{{Type: schema.ChatMessagePartTypeText, Text: "drawn"}, part},
		}
	}

	for _, tc := range []struct {
		name    string
		owner   kernel.OwnerID
		inline  bool
		canLink bool
		wantURL bool
		wantB64 bool
		wantErr bool
	}{
		{"signed url", owner, false, true, true, false, false},
		{"inline base64", owner, true, false, false, true, false},
		{"unresolved foreign owner", "mallory", false, true, false, false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			in := makeMsg("gen1")
			if !media.HasBlob(in) {
				t.Fatal("HasBlob = false for AssistantGenMultiContent blob key")
			}
			cl := &call{r: &Router{images: &fakeImages{}, publicURL: tc.canLink}, spec: CallSpec{Owner: tc.owner}}
			cand := domain.Candidate{Format: domain.FormatOpenAI, InlineImages: tc.inline}
			outs, _, err := cl.prepareMedia(context.Background(), cand, []*schema.Message{in})
			var out *schema.Message
			if len(outs) > 0 {
				out = outs[0]
			}
			// Input must stay untouched in all cases.
			if k, ok := msg.OutputBlobKey(in.AssistantGenMultiContent[1]); !ok || k != "gen1" || in.AssistantGenMultiContent[1].Image.URL != nil {
				t.Fatalf("input mutated: %+v", in.AssistantGenMultiContent[1])
			}
			if tc.wantErr {
				var imgErr *ImageUndeliverable
				if !errors.As(err, &imgErr) {
					t.Fatalf("err = %v, want *ImageUndeliverable", err)
				}
				if strings.Contains(err.Error(), "gen1") {
					t.Fatalf("error leaked blob key: %q", err.Error())
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			// Output must strip mochy.blob_key while preserving unrelated Extra.
			gotPart := out.AssistantGenMultiContent[1]
			if _, leaked := msg.OutputBlobKey(gotPart); leaked {
				t.Fatalf("output leaked internal blob key: %+v", gotPart.Extra)
			}
			if gotPart.Extra["keep"] != "ok" {
				t.Fatalf("unrelated Extra lost: %+v", gotPart.Extra)
			}
			if tc.wantURL && (gotPart.Image.URL == nil || gotPart.Image.Base64Data != nil) {
				t.Fatalf("want signed URL, got %+v", gotPart.Image.MessagePartCommon)
			}
			if tc.wantB64 && (gotPart.Image.Base64Data == nil || *gotPart.Image.Base64Data != b64("gen1") || gotPart.Image.URL != nil) {
				t.Fatalf("want inline base64, got %+v", gotPart.Image.MessagePartCommon)
			}
		})
	}
}

// A bound call links images only when every channel it may serve on can
// take a stored image as a link: the deployment's URLs are public and the
// channel's format fetches image URLs. Otherwise an image too large to
// inline cannot reach the model, whichever channel the call fails over to.
func TestBoundLinksImagesOnlyWhenEveryChannelCan(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name   string
		public bool
		second domain.Format
		want   bool
	}{
		{"every channel takes links", true, domain.FormatOpenAI, true},
		{"a fallback channel must inline", true, domain.FormatGoogle, false},
		{"no public URLs", false, domain.FormatOpenAI, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := newBindEnv(t, "a", "b")
			second := e.routes.chans["b"]
			second.Format, second.Formats = c.second, []domain.Format{c.second}
			e.routes.chans["b"] = second
			e.router = NewRouter(e.routes, e.states, e.sender, e.chats, e.creds, e.images, e.usage.log(), c.public, noBackoff)
			b, err := e.router.Bind(context.Background(), e.spec)
			if err != nil {
				t.Fatal(err)
			}
			if b.LinksImages != c.want {
				t.Fatalf("LinksImages = %v, want %v", b.LinksImages, c.want)
			}
		})
	}
}
