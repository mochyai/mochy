package httpapi_test

import (
	"net/http"
	"strings"
	"testing"

	"github.com/mochyai/mochy/internal/msg/wire"
	"github.com/mochyai/mochy/internal/resourceuri"
	"github.com/mochyai/mochy/internal/store"
)

// History writes each stored image's references out as attachment:/ refs:
// its own (numbered among the node's images and files together), a scaled
// copy's source_ref, a quoted image's quoted_ref, and the origin_key that
// merges a copy with its original. The stored source and quoted objects
// never show, and an image kept only inline has no ref at all.
func TestMessagesImageRefs(t *testing.T) {
	t.Parallel()
	runMatrix(t, func(t *testing.T, db store.DB) {
		f := newConvFixture(t, db, true, 100)
		f.openTree("o1", "t-ref", "b-ref")
		orig := f.putImage("o1", "image/png", []byte("orig"))
		copyKey := f.putImage("o1", "image/jpeg", []byte("copy"))
		src := resourceuri.AttachmentRef{Node: "a1", Index: 1}
		f.appendEntries("b-ref",
			wire.Node{ID: "a1", Role: wire.RoleAssistant, Parts: wire.Parts{
				wire.Text{Text: "here"},
				wire.File{Key: "u/o1/doc", Name: "a.pdf", Mime: "application/pdf"},
				wire.Image{Key: orig, Mime: "image/png"},
			}},
			wire.Node{ID: "u2", Role: wire.RoleUser, Parts: wire.Parts{
				wire.Image{Key: orig, Mime: "image/png", QuotedRef: src},
				wire.Image{Key: orig, Mime: "image/png"},
				wire.Image{Mime: "image/gif", Data: "R0lGOD=="},
				wire.Text{Text: "again"},
			}},
			wire.Node{ID: "a3", Role: wire.RoleAssistant, Parts: wire.Parts{
				wire.ToolCall{CallID: "c1", Name: "Read", Args: `{}`},
			}},
			wire.Node{ID: "t4", Role: wire.RoleTool, Parts: wire.Parts{
				wire.ToolResult{CallID: "c1", Name: "Read", Status: wire.ToolOK, Content: "ok"},
				wire.Image{Key: copyKey, Mime: "image/jpeg", SourceRef: src},
			}},
		)

		for _, path := range []string{"/branches/b-ref/messages", "/trees/t-ref/messages"} {
			rec := f.do("o1", http.MethodGet, path, "")
			if rec.Code != http.StatusOK {
				t.Fatalf("%s: status %d: %s", path, rec.Code, rec.Body)
			}
			if body := rec.Body.String(); strings.Contains(body, `"source":`) || strings.Contains(body, `"quoted":`) {
				t.Fatalf("%s shows a stored reference object: %s", path, body)
			}
			var rows []testRow
			if strings.HasPrefix(path, "/branches/") {
				rows = decodeBody[testBranchMessages](t, rec).Messages
			} else {
				rows = decodeBody[testTreeMessages](t, rec).Branches[0].Messages
			}
			if len(rows) != 4 {
				t.Fatalf("%s: %d rows", path, len(rows))
			}
			check := func(what string, got testPart, ref, source, quoted, origin string) {
				t.Helper()
				if got.Ref != ref || got.SourceRef != source || got.QuotedRef != quoted || got.OriginKey != origin {
					t.Errorf("%s %s = ref %q source_ref %q quoted_ref %q origin_key %q; want %q %q %q %q",
						path, what, got.Ref, got.SourceRef, got.QuotedRef, got.OriginKey, ref, source, quoted, origin)
				}
			}
			key := "key:" + orig
			check("image after a file", rows[0].Node.Parts[2], "attachment:/a1/1", "", "", key)
			check("quoted image", rows[1].Node.Parts[0], "attachment:/u2/0", "", "attachment:/a1/1", key)
			check("re-sent image", rows[1].Node.Parts[1], "attachment:/u2/1", "", "", key)
			check("inline-only image", rows[1].Node.Parts[2], "", "", "", "")
			check("scaled copy", rows[3].Node.Parts[1], "attachment:/t4/0", "attachment:/a1/1", "", key)
		}
	})
}
