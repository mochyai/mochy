package httpapi_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"slices"
	"testing"

	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/msg/wire"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/storetest/matrix"
)

// webMessage is one case of testdata/web-messages.json: message is a body's
// message the web client posts, which the server must admit (the web
// client's chatApi.test.ts checks that it posts exactly these).
type webMessage struct {
	Name    string          `json:"name"`
	Message json.RawMessage `json:"message"`
}

func webMessages(t *testing.T) []webMessage {
	t.Helper()
	b, err := os.ReadFile("testdata/web-messages.json")
	if err != nil {
		t.Fatal(err)
	}
	var cases []webMessage
	if err := json.Unmarshal(b, &cases); err != nil {
		t.Fatal(err)
	}
	return cases
}

// Every message the web client posts is admitted, and history keeps it as
// sent, each image by a stored key: an uploaded image by its own, an inline
// one by the key it was stored under, a quoted one by the key of the image
// it quotes. A message that quotes is sent where there is history to quote
// from: a fork of seedQuotes' tree after its last node, whose ids the
// samples name.
func TestWebMessagesAreAdmitted(t *testing.T) {
	t.Parallel()
	cases := webMessages(t)
	matrix.Run(t, richMigrations(), func(t *testing.T, db store.DB) {
		s := newRichServer(t, db, true)
		seedQuotes(t, s.w)
		seedBlobPNG(t, s.blobs,
			"u/o1/images/uploaded/sample.png",
			"u/o1/images/uploaded/photo.jpg",
			"u/o1/images/uploaded/old.png",
			"u/o1/images/uploaded/before.png",
			"u/o1/images/uploaded/after.png",
		)
		for i, c := range cases {
			var want struct {
				Content string     `json:"content"`
				Parts   wire.Parts `json:"parts"`
			}
			if err := json.Unmarshal(c.Message, &want); err != nil {
				t.Fatalf("%s: %v", c.Name, err)
			}
			if len(want.Parts) == 0 {
				want.Parts = wire.Parts{wire.Text{Text: want.Content}}
			}
			path, at := "/trees", ""
			if slices.ContainsFunc(want.Parts, quotesImage) {
				path, at = "/trees/tq/fork", `"from":"q6",`
			}
			got := s.do(t, "POST", path, "o1", fmt.Sprintf(`{%s"key":"web-%d","message":%s}`, at, i, c.Message))
			if got.Code != http.StatusAccepted {
				t.Fatalf("%s: %d %v", c.Name, got.Code, got.Body)
			}
			stored := userParts(t, s, kernel.BranchID(got.Body["branch"].(string)))
			if len(stored) != len(want.Parts) {
				t.Fatalf("%s: stored %#v, want the parts of %#v", c.Name, stored, want.Parts)
			}
			for j, w := range want.Parts {
				if !sameStoredPart(stored[j], w) {
					t.Errorf("%s: part %d stored as %#v, sent %#v", c.Name, j, stored[j], w)
				}
			}
		}
	})
}

// An image key is checked and kept trimmed: the key admission allowed is the
// one history names.
func TestImageKeyIsKeptTrimmed(t *testing.T) {
	t.Parallel()
	matrix.Run(t, richMigrations(), func(t *testing.T, db store.DB) {
		s := newRichServer(t, db, true)
		seedBlobPNG(t, s.blobs, "u/o1/images/uploaded/a.png")
		got := s.do(t, "POST", "/trees", "o1",
			`{"key":"trim","message":{"parts":[{"t":"image","key":" u/o1/images/uploaded/a.png ","mime":"image/png"}]}}`)
		if got.Code != http.StatusAccepted {
			t.Fatalf("%d %v", got.Code, got.Body)
		}
		parts := userParts(t, s, kernel.BranchID(got.Body["branch"].(string)))
		if img, ok := parts[0].(wire.Image); !ok || img.Key != "u/o1/images/uploaded/a.png" {
			t.Fatalf("stored %#v, want the trimmed key", parts)
		}
	})
}

// sameStoredPart is whether history keeps sent as got: text as it is, an
// image with its type and a key, its own when it named one; a quote with
// the type and key of what it quotes, still quoting it.
func sameStoredPart(got, sent wire.Part) bool {
	img, isImage := sent.(wire.Image)
	if !isImage {
		return got == sent
	}
	g, ok := got.(wire.Image)
	if !ok || g.Data != "" || g.Key == "" || g.QuotedRef != img.QuotedRef {
		return false
	}
	if quotesImage(img) {
		return g.Mime != ""
	}
	return g.Mime == img.Mime && (img.Key == "" || g.Key == img.Key)
}

func quotesImage(p wire.Part) bool {
	img, ok := p.(wire.Image)
	return ok && !img.QuotedRef.IsZero()
}

// userParts is the content of the last user node on b's path.
func userParts(t *testing.T, s *richServer, b kernel.BranchID) wire.Parts {
	t.Helper()
	var last wire.Parts
	for n, err := range s.w.Conversation.Range(t.Context(), "o1", b) {
		if err != nil {
			t.Fatal(err)
		}
		if n.Role == wire.RoleUser {
			last = n.Parts
		}
	}
	if last == nil {
		t.Fatalf("branch %s has no user node", b)
	}
	return last
}

// A message is either content or parts of text and images, each image
// naming a stored key or inline data; anything else is refused before an
// image is stored, and the admission checks still apply.
func TestMessageRefusals(t *testing.T) {
	t.Parallel()
	const png = "iVBORw0KGgpmYWtl"
	matrix.Run(t, richMigrations(), func(t *testing.T, db store.DB) {
		s := newRichServer(t, db, true)
		for i, c := range []struct {
			name, message, code string
		}{
			{"content and parts", `{"content":"look","parts":[{"t":"text","text":"look"}]}`, "invalid_request"},
			{"image with key and data",
				`{"parts":[{"t":"image","key":"u/o1/images/uploaded/a.png","data":"` + png + `","mime":"image/png"}]}`, "unsupported_content"},
			{"image with neither", `{"parts":[{"t":"text","text":"look"},{"t":"image","mime":"image/png"}]}`, "unsupported_content"},
			{"image by url", `{"parts":[{"t":"image","url":"https://example.com/a.png","mime":"image/png"}]}`, "unsupported_content"},
			{"reasoning part", `{"parts":[{"t":"reasoning","text":"hmm"}]}`, "unsupported_content"},
			{"file beside an inline image",
				`{"parts":[{"t":"image","data":"` + png + `","mime":"image/png"},{"t":"file","key":"u/o1/files/a.txt","name":"a.txt"}]}`, "unsupported_content"},
			{"unknown part", `{"parts":[{"t":"video","key":"u/o1/v.mp4"}]}`, "invalid_request"},
			{"eino input parts", `{"content":"","user_input_multi_content":[{"type":"text","text":"look"}]}`, "invalid_request"},
			{"another owner's image", `{"parts":[{"t":"image","key":"u/o2/images/uploaded/a.png","mime":"image/png"}]}`, "forbidden"},
			{"image type not taken", `{"parts":[{"t":"image","data":"` + png + `","mime":"image/svg+xml"}]}`, "binary_mime_unsupported"},
		} {
			puts := s.blobs.puts.Load()
			got := s.do(t, "POST", "/trees", "o1", fmt.Sprintf(`{"key":"refuse-%d","message":%s}`, i, c.message))
			if got.Code != http.StatusBadRequest || got.Body["error"] != c.code {
				t.Errorf("%s: %d %v, want 400 %s", c.name, got.Code, got.Body, c.code)
			}
			if n := s.blobs.puts.Load() - puts; n != 0 {
				t.Errorf("%s: %d images stored for a refused message", c.name, n)
			}
		}
	})
}
