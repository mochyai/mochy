package app

import (
	"context"
	"encoding/base64"
	"errors"
	"strings"
	"testing"

	"github.com/cloudwego/eino/schema"

	filesdomain "github.com/mochyai/mochy/internal/files/domain"
	"github.com/mochyai/mochy/internal/model/domain"
	"github.com/mochyai/mochy/internal/msg"
)

// An image that cannot be resolved fails with *ImageUndeliverable instead of
// being silently dropped, never leaking its blob key. When a channel merely
// prefers InlineImages on a link-capable route and has not refused links, an
// inline size-cap failure still falls back to a signed URL and clears the
// internal blob key, whereas a definitive local error (missing/corrupt) fails
// fast without signing a broken URL. Once a channel has refused links
// (refusedBy), a failed inline read never re-signs a URL.
func TestUnresolvedImageErrorsOrFallsBackToLink(t *testing.T) {
	t.Parallel()
	tooLarge := &filesdomain.ImageTooLargeError{Size: 40 << 20, Limit: filesdomain.MaxFitSourceBytes}
	for _, c := range []struct {
		name       string
		publicURL  bool
		inline     bool
		refused    bool
		missing    bool
		readErr    error
		signErr    error
		wantLink   bool
		wantSigns  int
		wantReason ImageUndeliverableReason
	}{
		{"inline only, transient read failure", false, false, false, false, errFake, nil, false, 0, ImageReasonReadFailed},
		{"inline only, read fails", false, false, false, true, nil, nil, false, 0, ImageReasonNotFound},
		{"inline asked, missing object, fails fast without signing", true, true, false, true, nil, nil, false, 0, ImageReasonNotFound},
		{"inline asked, oversized, link kept", true, true, false, false, tooLarge, nil, true, 1, ""},
		{"sign and read fail", true, false, false, true, nil, errFake, false, 1, ImageReasonNotFound},
		{"refusedBy, oversized, no re-sign", true, false, true, false, tooLarge, nil, false, 0, ImageReasonTooLarge},
	} {
		t.Run(c.name, func(t *testing.T) {
			img := &fakeImages{readErr: c.readErr, signErr: c.signErr}
			if c.missing {
				img.missing = map[string]bool{"img1": true}
			}
			cl := &call{r: &Router{images: img, publicURL: c.publicURL}, spec: CallSpec{Owner: owner}}
			cand := domain.Candidate{Channel: "ch-1", Format: domain.FormatOpenAI, InlineImages: c.inline}
			in := blobMessages()
			if c.refused {
				cl.media.refuse(cand.Channel)
				// The trailing user message makes this an oversized historical
				// image. It must be explained in place without re-signing.
				history, linked, err := cl.prepare(t.Context(), cand, in)
				if err != nil || linked || len(history) != 2 || history[1] != in[1] || img.signs != 0 {
					t.Fatalf("historical image: linked=%v signs=%d err=%v", linked, img.signs, err)
				}
				parts := history[0].UserInputMultiContent
				if len(parts) != 3 || parts[1].Type != schema.ChatMessagePartTypeText || !strings.Contains(parts[1].Text, "[image omitted: exceeds 32.0 MiB") || strings.Contains(parts[1].Text, "img1") {
					t.Fatal("missing or unsafe historical image explanation")
				}
				// An internal notice does not start a new user turn. The same
				// image must now fail with the original typed error.
				in[1] = msg.MarkInputNotice(in[1])
			}
			out, linked, err := cl.prepare(context.Background(), cand, in)
			if img.signs != c.wantSigns {
				t.Fatalf("signs = %d, want %d", img.signs, c.wantSigns)
			}
			if !c.wantLink {
				var imgErr *ImageUndeliverable
				if !errors.As(err, &imgErr) || imgErr.Index != 1 || imgErr.Reason != c.wantReason {
					t.Fatalf("prepare err = %v, want *ImageUndeliverable(Index=1, Reason=%q)", err, c.wantReason)
				}
				if strings.Contains(err.Error(), "img1") {
					t.Fatalf("error leaked blob key: %q", err.Error())
				}
				return
			}
			if err != nil {
				t.Fatalf("prepare = %v, want link fallback", err)
			}
			if !linked {
				t.Fatal("linked = false, want true")
			}
			if _, leaked := msg.InputBlobKey(out[0].UserInputMultiContent[1]); leaked {
				t.Fatalf("blob key leaked on fallback link: %+v", out[0].UserInputMultiContent[1].Extra)
			}
			p := out[0].UserInputMultiContent[1].Image
			if p.Base64Data != nil || p.URL == nil || !strings.HasPrefix(*p.URL, "https://files.example/") {
				t.Fatalf("part = %+v, want signed URL only", p.MessagePartCommon)
			}
			if q := out[1]; q.Role != schema.User {
				t.Fatal("the rest of the input changed")
			}
		})
	}
}

func TestHistoryImageReadRecoversAfterLinkFallback(t *testing.T) {
	t.Parallel()
	img := &fakeImages{readErr: errFake}
	cl := &call{r: &Router{images: img, publicURL: true}, spec: CallSpec{Owner: owner}}
	cand := domain.Candidate{Format: domain.FormatOpenAI, InlineImages: true}
	in := blobMessages()
	first, linked, err := cl.prepare(t.Context(), cand, in)
	if err != nil || !linked || sentImage(t, first).URL == nil {
		t.Fatalf("temporary read failure: linked=%v err=%v, want signed link", linked, err)
	}

	img.readErr = nil
	next, linked, err := cl.prepare(t.Context(), cand, in)
	if err != nil || linked {
		t.Fatalf("after recovery: linked=%v err=%v, want inline image", linked, err)
	}
	if data := sentImage(t, next).Base64Data; data == nil || *data != base64.StdEncoding.EncodeToString([]byte("img:img1")) {
		t.Fatal("recovered historical image bytes missing")
	}
}
