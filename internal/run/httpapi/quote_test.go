package httpapi_test

import (
	"fmt"
	"net/http"
	"testing"

	agentdomain "github.com/mochyai/mochy/internal/agent/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/msg/wire"
	"github.com/mochyai/mochy/internal/resourceuri"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/storetest/matrix"
)

// Keys of the images seedQuotes stores.
const (
	origKey   = "u/o1/images/uploaded/orig.png"
	secondKey = "u/o1/images/uploaded/second.jpg"
	scaledKey = "u/o1/images/uploaded/scaled.png"
	otherKey  = "u/o1/images/uploaded/other.png"
)

// seedQuotes opens tree tq, branch bq, whose history holds every kind of
// image a message may try to quote, in order:
//
//	q1 user       [text, image origKey]                 the original
//	q2 assistant  [call Read]
//	q3 tool       [result, image scaledKey source q1/0]  a scaled copy
//	q4 user       [file, image secondKey]                the image is attachment 1
//	q5 user       [image inline]                         kept only inline
//	q6 user       [image origKey quoted q1/0]            a quote
//
// and tree tz, branch bz, holding z1 [image otherKey], a node bq's path
// never passes.
func seedQuotes(t *testing.T, w *world) {
	t.Helper()
	q1 := kernel.NodeID("q1")
	w.open(t, "tq", "bq",
		wire.Node{ID: q1, Role: wire.RoleUser, Parts: wire.Parts{wire.Text{Text: "see"}, wire.Image{Key: origKey, Mime: "image/png"}}},
		wire.Node{ID: "q2", Role: wire.RoleAssistant, Parts: wire.Parts{wire.ToolCall{CallID: "c1", Name: "Read", Args: "{}"}}},
		wire.Node{ID: "q3", Role: wire.RoleTool, Parts: wire.Parts{wire.ToolResult{CallID: "c1", Name: "Read", Status: wire.ToolOK, Content: "ok"},
			wire.Image{Key: scaledKey, Mime: "image/png", SourceRef: resourceuri.AttachmentRef{Node: q1}}}},
		wire.Node{ID: "q4", Role: wire.RoleUser, Parts: wire.Parts{wire.File{Key: "u/o1/files/a.txt", Name: "a.txt", Mime: "text/plain"},
			wire.Image{Key: secondKey, Mime: "image/jpeg"}}},
		wire.Node{ID: "q5", Role: wire.RoleUser, Parts: wire.Parts{wire.Image{Data: "iVBORw0KGgpmYWtl", Mime: "image/png"}}},
		wire.Node{ID: "q6", Role: wire.RoleUser, Parts: wire.Parts{wire.Image{Key: origKey, Mime: "image/png",
			QuotedRef: resourceuri.AttachmentRef{Node: q1}}}},
	)
	w.open(t, "tz", "bz", wire.Node{ID: "z1", Role: wire.RoleUser, Parts: wire.Parts{wire.Image{Key: otherKey, Mime: "image/png"}}})
}

// quote is an image part quoting attachment idx of node.
func quote(node string, idx int) string {
	return fmt.Sprintf(`{"t":"image","quoted":{"node":%q,"idx":%d}}`, node, idx)
}

// quoting is a message of text "look" and parts.
func quoting(parts ...string) string {
	out := `{"parts":[{"t":"text","text":"look"}`
	for _, p := range parts {
		out += "," + p
	}
	return out + "]}"
}

func quotedImage(key, mime string, node kernel.NodeID, idx int) wire.Image {
	return wire.Image{Key: key, Mime: mime, QuotedRef: resourceuri.AttachmentRef{Node: node, Index: idx}}
}

// A message sent to a branch may quote any stored image on the branch's
// path; history keeps each quote, in the order sent, as the original
// picture it names: a scaled copy's original, a quote's own original, and
// an image counted among all of its node's attachments.
func TestQuotedImagesAreStoredAsTheirOriginals(t *testing.T) {
	t.Parallel()
	matrix.Run(t, richMigrations(), func(t *testing.T, db store.DB) {
		s := newRichServer(t, db, true)
		seedQuotes(t, s.w)
		seedBlobPNG(t, s.blobs, "u/o1/images/uploaded/new.png")
		got := s.do(t, "POST", "/branches/bq/messages", "o1", fmt.Sprintf(`{"key":"mixed","message":%s}`, quoting(
			`{"t":"image","key":"u/o1/images/uploaded/new.png","mime":"image/png"}`,
			quote("q3", 0), quote("q4", 1), quote("q6", 0))))
		if got.Code != http.StatusAccepted || got.Body["queued"] != false {
			t.Fatalf("send = %d %v", got.Code, got.Body)
		}
		want := wire.Parts{wire.Text{Text: "look"}, wire.Image{Key: "u/o1/images/uploaded/new.png", Mime: "image/png"},
			quotedImage(origKey, "image/png", "q1", 0), quotedImage(secondKey, "image/jpeg", "q4", 1),
			quotedImage(origKey, "image/png", "q1", 0)}
		if parts := userParts(t, s, "bq"); !equalParts(parts, want) {
			t.Fatalf("stored %#v\nwant %#v", parts, want)
		}
	})
}

// A quote that names nothing stored on the path is refused before anything
// is admitted: an image kept only inline, a file, an index past the node's
// attachments, a node of another tree, one that does not exist, and a
// reference that is no attachment. Another owner's branch is not theirs to
// quote from at all.
func TestUnreachableQuotesAreRefused(t *testing.T) {
	t.Parallel()
	matrix.Run(t, richMigrations(), func(t *testing.T, db store.DB) {
		s := newRichServer(t, db, true)
		seedQuotes(t, s.w)
		for i, c := range []struct {
			name, part, owner string
			status            int
			code              string
		}{
			{"inline-only image", quote("q5", 0), "o1", http.StatusBadRequest, "unsupported_content"},
			{"file", quote("q4", 0), "o1", http.StatusBadRequest, "unsupported_content"},
			{"past the attachments", quote("q1", 1), "o1", http.StatusBadRequest, "unsupported_content"},
			{"text node", quote("q2", 0), "o1", http.StatusBadRequest, "unsupported_content"},
			{"another tree's node", quote("z1", 0), "o1", http.StatusBadRequest, "unsupported_content"},
			{"no such node", quote("nope", 0), "o1", http.StatusBadRequest, "unsupported_content"},
			{"not an attachment", `{"t":"image","quoted":{"node":"q:1","idx":0}}`, "o1", http.StatusBadRequest, "unsupported_content"},
			{"negative index", quote("q1", -1), "o1", http.StatusBadRequest, "unsupported_content"},
			{"another owner", quote("q1", 0), "o2", http.StatusForbidden, "forbidden"},
		} {
			got := s.do(t, "POST", "/branches/bq/messages", c.owner, fmt.Sprintf(`{"key":"bad-%d","message":%s}`, i, quoting(c.part)))
			if got.Code != c.status || got.Body["error"] != c.code {
				t.Errorf("%s: %d %v, want %d %s", c.name, got.Code, got.Body, c.status, c.code)
			}
		}
		// Nothing was admitted: the branch takes a first run still.
		ok := s.do(t, "POST", "/branches/bq/messages", "o1", `{"key":"after","reject_busy":true,"message":{"content":"hi"}}`)
		if ok.Code != http.StatusAccepted || ok.Body["queued"] != false {
			t.Fatalf("send after refusals = %d %v, want an admitted run", ok.Code, ok.Body)
		}
	})
}

// A quote names its image by reference alone: with a key or inline data it
// is refused, and no client may name a part's source, which only a tool's
// scaled copy has. A quote counts toward the image limit like any image,
// and a model that takes no image is refused a quoted one.
func TestQuotePartRules(t *testing.T) {
	t.Parallel()
	const up = `{"t":"image","key":"u/o1/images/uploaded/u.png","mime":"image/png"}`
	matrix.Run(t, richMigrations(), func(t *testing.T, db store.DB) {
		s := newRichServer(t, db, true)
		seedQuotes(t, s.w)
		for i, c := range []struct{ name, message, code string }{
			{"quote with a key", quoting(`{"t":"image","key":"` + origKey + `","quoted":{"node":"q1","idx":0}}`), "unsupported_content"},
			{"quote with data", quoting(`{"t":"image","data":"iVBORw0KGgpmYWtl","mime":"image/png","quoted":{"node":"q1","idx":0}}`), "unsupported_content"},
			{"client source", quoting(`{"t":"image","key":"` + origKey + `","mime":"image/png","source":{"node":"q1","idx":0}}`), "unsupported_content"},
			{"five images with a quote", quoting(up, up, up, up, quote("q1", 0)), "binary_part_too_many"},
		} {
			puts := s.blobs.puts.Load()
			got := s.do(t, "POST", "/branches/bq/messages", "o1", fmt.Sprintf(`{"key":"rule-%d","message":%s}`, i, c.message))
			if got.Code != http.StatusBadRequest || got.Body["error"] != c.code {
				t.Errorf("%s: %d %v, want 400 %s", c.name, got.Code, got.Body, c.code)
			}
			if n := s.blobs.puts.Load() - puts; n != 0 {
				t.Errorf("%s: %d images stored for a refused message", c.name, n)
			}
		}
	})
	matrix.Run(t, richMigrations(), func(t *testing.T, db store.DB) {
		s := newRichServer(t, db, false)
		seedQuotes(t, s.w)
		// Conversational text-only model accepts quoted images (projected as text notes).
		got := s.do(t, "POST", "/branches/bq/messages", "o1", `{"key":"text-only","message":`+quoting(quote("q1", 0))+`}`)
		if got.Code != http.StatusAccepted {
			t.Fatalf("quote to a text-only conversational model = %d %v, want 202", got.Code, got.Body)
		}
		// Pure-image T2I model still refuses quoted images with 400 model_image_unsupported.
		s.cfg.mode = agentdomain.ModeChat
		s.cfg.model = pureImageModel
		refused := s.do(t, "POST", "/branches/bq/messages", "o1", `{"key":"t2i-quote","message":`+quoting(quote("q1", 0))+`,"agent":{"model":"`+pureImageModel+`"}}`)
		if refused.Code != http.StatusBadRequest || refused.Body["error"] != "model_image_unsupported" {
			t.Fatalf("quote to a T2I model = %d %v, want 400 model_image_unsupported", refused.Code, refused.Body)
		}
	})
}

// A new tree has no history to quote from, nor has a fork from the root.
// A fork quotes from its parent's path up to the node it forks at, named by
// id or by number: a node past the cut is not on the fork's path.
func TestQuotesOnNewTreesAndForks(t *testing.T) {
	t.Parallel()
	matrix.Run(t, richMigrations(), func(t *testing.T, db store.DB) {
		s := newRichServer(t, db, true)
		seedQuotes(t, s.w)
		no := rowNo(t, s, "bq", "q4")
		for _, c := range []struct {
			name, path, at, part string
			status               int
			want                 wire.Image
		}{
			{"new tree", "/trees", "", quote("q1", 0), http.StatusBadRequest, wire.Image{}},
			{"fork from root", "/trees/tq/fork", `"from_root":true,`, quote("q1", 0), http.StatusBadRequest, wire.Image{}},
			{"fork at a node, quote before it", "/trees/tq/fork", `"from":"q4",`, quote("q3", 0), http.StatusAccepted,
				quotedImage(origKey, "image/png", "q1", 0)},
			{"fork at a node, quote at it", "/trees/tq/fork", `"from":"q4",`, quote("q4", 1), http.StatusAccepted,
				quotedImage(secondKey, "image/jpeg", "q4", 1)},
			{"fork at a node, quote past it", "/trees/tq/fork", `"from":"q4",`, quote("q6", 0), http.StatusBadRequest, wire.Image{}},
			{"fork at a number, quote at it", "/trees/tq/fork", fmt.Sprintf(`"from_no":%d,`, no), quote("q4", 1), http.StatusAccepted,
				quotedImage(secondKey, "image/jpeg", "q4", 1)},
			{"fork at a number, quote past it", "/trees/tq/fork", fmt.Sprintf(`"from_no":%d,`, no), quote("q6", 0), http.StatusBadRequest, wire.Image{}},
		} {
			got := s.do(t, "POST", c.path, "o1", fmt.Sprintf(`{%s"key":%q,"message":%s}`, c.at, "k-"+c.name, quoting(c.part)))
			if got.Code != c.status {
				t.Errorf("%s: %d %v, want %d", c.name, got.Code, got.Body, c.status)
				continue
			}
			if c.status != http.StatusAccepted {
				if got.Body["error"] != "unsupported_content" {
					t.Errorf("%s: code %v, want unsupported_content", c.name, got.Body["error"])
				}
				continue
			}
			want := wire.Parts{wire.Text{Text: "look"}, c.want}
			if parts := userParts(t, s, kernel.BranchID(got.Body["branch"].(string))); !equalParts(parts, want) {
				t.Errorf("%s: stored %#v, want %#v", c.name, parts, want)
			}
		}
	})
}

// A quote sent to a busy branch waits in its inbox as the original it
// names: the receipt, and the send-now that joins the run, both show where
// each image came from as an attachment:/ reference beside its key, and no
// reference beside an upload.
func TestQueuedQuotesKeepTheirReference(t *testing.T) {
	t.Parallel()
	matrix.Run(t, richMigrations(), func(t *testing.T, db store.DB) {
		s := newRichServer(t, db, true)
		seedQuotes(t, s.w)
		seedBlobPNG(t, s.blobs, "u/o1/images/uploaded/new.png")
		if first := s.do(t, "POST", "/branches/bq/messages", "o1", `{"key":"busy","message":{"content":"go"}}`); first.Code != http.StatusAccepted {
			t.Fatalf("first send = %d %v", first.Code, first.Body)
		}
		message := quoting(quote("q3", 0), `{"t":"image","key":"u/o1/images/uploaded/new.png","mime":"image/png"}`)
		for _, path := range []string{"/branches/bq/messages", "/branches/bq/send-now"} {
			got := s.do(t, "POST", path, "o1", fmt.Sprintf(`{"key":%q,"message":%s}`, "q"+path, message))
			if got.Code != http.StatusAccepted || got.Body["queued"] != true {
				t.Fatalf("%s = %d %v, want queued", path, got.Code, got.Body)
			}
			images := got.Body["message"].(map[string]any)["images"].([]any)
			if len(images) != 2 {
				t.Fatalf("%s: images %v, want 2", path, images)
			}
			q, up := images[0].(map[string]any), images[1].(map[string]any)
			if q["key"] != origKey || q["mime_type"] != "image/png" || q["quoted_ref"] != "attachment:/q1/0" {
				t.Errorf("%s: quoted image %v, want %s quoting attachment:/q1/0", path, q, origKey)
			}
			if _, has := up["quoted_ref"]; has || up["key"] != "u/o1/images/uploaded/new.png" {
				t.Errorf("%s: uploaded image %v, want its own key and no quoted_ref", path, up)
			}
		}
	})
}

// rowNo is the message number of node n on branch b.
func rowNo(t *testing.T, s *richServer, b kernel.BranchID, n kernel.NodeID) int64 {
	t.Helper()
	h, err := s.w.Conversation.BranchRows(t.Context(), "o1", b)
	if err != nil {
		t.Fatal(err)
	}
	for _, row := range h.Rows {
		if row.Node.ID == n {
			return row.No
		}
	}
	t.Fatalf("branch %s has no node %s", b, n)
	return 0
}

func equalParts(a, b wire.Parts) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}
