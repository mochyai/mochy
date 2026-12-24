package httpapi_test

import (
	"context"
	"net/http"
	"testing"

	"github.com/mochyai/mochy/internal/conversation/app"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/msg"
	"github.com/mochyai/mochy/internal/msg/wire"
	"github.com/mochyai/mochy/internal/resourceuri"
	"github.com/mochyai/mochy/internal/store"
)

// Import an encoded branch with real source IDs, then read it as history.
// The validation pass and the write pass mint different IDs.
func TestImportImageRefs(t *testing.T) {
	t.Parallel()
	runMatrix(t, func(t *testing.T, db store.DB) {
		f := newConvFixture(t, db, true, 100)
		orig := f.putImage("o1", "image/png", []byte("original"))
		copyKey := f.putImage("o1", "image/jpeg", []byte("copy"))
		src := resourceuri.AttachmentRef{Node: "a", Index: 1}
		const literal = "attachment:/a/1"
		const unchanged = " xattachment:/a/1 attachment:/a/1/x attachment:/a/0 attachment:/a/2 attachment:/other/0 attachment:/later/0"
		nodes := []wire.Node{
			{ID: "a", Role: wire.RoleAssistant, Parts: wire.Parts{
				wire.Text{Text: "![cat](attachment:/a/1)" + unchanged},
				wire.File{Key: "u/o1/doc", Name: "a.pdf", Mime: "application/pdf"},
				wire.Image{Key: orig, Mime: "image/png"},
				wire.Image{Data: "R0lGOD==", Mime: "image/gif"},
			}},
			{ID: "u", Role: wire.RoleUser, Parts: wire.Parts{
				wire.Text{Text: literal},
				wire.Image{Key: orig, Mime: "image/png", QuotedRef: src},
			}},
			{ID: "call", Role: wire.RoleAssistant, Parts: wire.Parts{wire.ToolCall{CallID: "c", Name: "Read", Args: "{}"}}},
			{ID: "t", Role: wire.RoleTool, Parts: wire.Parts{
				wire.ToolResult{CallID: "c", Name: "Read", Status: wire.ToolOK, Content: literal},
				wire.Image{Key: copyKey, Mime: "image/jpeg", SourceRef: src},
			}},
			{ID: "gen", Role: wire.RoleAssistant, Parts: wire.Parts{wire.ToolCall{CallID: "g", Name: "generate_image", Args: "{}"}}},
			{ID: "img", Role: wire.RoleTool, Parts: wire.Parts{
				wire.ToolResult{CallID: "g", Name: "generate_image", Status: wire.ToolOK, Content: literal + "\nImages:\n- attachment:/img/0 (image/png)"},
				wire.Image{Key: orig, Mime: "image/png"},
			}},
			{ID: "anon", Role: wire.RoleAssistant, Parts: wire.Parts{wire.ToolCall{CallID: "unknown", Name: "generate_image", Args: "{}"}}},
			{Role: wire.RoleTool, Parts: wire.Parts{
				wire.ToolResult{CallID: "unknown", Name: "generate_image", Status: wire.ToolOK, Content: literal},
				wire.Image{Key: orig, Mime: "image/png"},
			}},
			{ID: "later", Role: wire.RoleAssistant, Parts: wire.Parts{
				wire.Text{Text: literal + " and " + literal}, wire.Image{Key: orig, Mime: "image/png"},
			}},
		}
		rows, byNode := f.importImageHistory(nodes)
		ref := "attachment:/" + rows[0].Node.ID + "/1"
		if got := rows[0].Node.Parts[0].Text; got != "![cat]("+ref+")"+unchanged {
			t.Errorf("self reference: %q", got)
		}
		if got := rows[1].Node.Parts; got[0].Text != literal || got[1].QuotedRef != ref || got[1].Key != orig {
			t.Errorf("quote: %+v", got)
		}
		if got := rows[3].Node.Parts; got[0].Text != literal || got[1].SourceRef != ref || got[1].OriginKey != "key:"+orig {
			t.Errorf("scaled copy: %+v", got)
		}
		if got := rows[5].Node.Parts; got[0].Text != literal+"\nImages:\n- attachment:/"+rows[5].Node.ID+"/0 (image/png)" {
			t.Errorf("image receipt: %+v", got)
		}
		if got := rows[7].Node.Parts[0].Text; got != literal {
			t.Errorf("receipt without source ID: %q", got)
		}
		for _, row := range rows[7:] {
			if img := row.Node.Parts[1]; img.SourceRef != "" || img.QuotedRef != "" {
				t.Errorf("spurious reference: %+v", img)
			}
		}
		if got := rows[8].Node.Parts[0].Text; got != ref+" and "+ref {
			t.Errorf("ancestor references: %q", got)
		}
		if got := byNode[rows[8].Node.ID]; len(got) != 1 || got[ref].Key != orig {
			t.Errorf("resolved images: %+v", got)
		}
	})
}

func TestImportUserImageRefs(t *testing.T) {
	t.Parallel()
	runMatrix(t, func(t *testing.T, db store.DB) {
		f := newConvFixture(t, db, true, 100)
		orig := f.putImage("o1", "image/png", []byte("original"))
		copyKey := f.putImage("o1", "image/jpeg", []byte("copy"))
		src := resourceuri.AttachmentRef{Node: "u", Index: 0}
		nodes := []wire.Node{
			{ID: "u", Role: wire.RoleUser, Parts: wire.Parts{wire.Image{Key: orig, Mime: "image/png"}}},
			{ID: "call", Role: wire.RoleAssistant, Parts: wire.Parts{
				wire.ToolCall{CallID: "c", Name: "Read", Args: `{"file_path":"attachment:/u/0"}`},
			}},
			{ID: "t", Role: wire.RoleTool, Parts: wire.Parts{
				wire.ToolResult{CallID: "c", Name: "Read", Status: wire.ToolOK, Content: "ok"},
				wire.Image{Key: copyKey, Mime: "image/jpeg", SourceRef: src},
			}},
			{ID: "a", Role: wire.RoleAssistant, Parts: wire.Parts{wire.Text{Text: "![cat](attachment:/u/0)"}}},
			{ID: "q", Role: wire.RoleUser, Parts: wire.Parts{wire.Image{Key: orig, Mime: "image/png", QuotedRef: src}}},
		}
		for _, n := range nodes {
			if _, err := msg.FromWire(f.reg, n); err != nil {
				t.Fatal(err)
			}
		}

		rows, byNode := f.importImageHistory(nodes)
		ref := "attachment:/" + rows[0].Node.ID + "/0"
		if got := rows[2].Node.Parts[1]; got.SourceRef != ref || got.Key != copyKey || got.OriginKey != "key:"+orig {
			t.Errorf("scaled copy: %+v", got)
		}
		if got := rows[3].Node.Parts[0].Text; got != "![cat]("+ref+")" {
			t.Errorf("assistant text: %q", got)
		}
		if got := byNode[rows[3].Node.ID][ref]; got.Key != orig {
			t.Errorf("resolved upload: %+v", got)
		}
		if got := rows[4].Node.Parts[0]; got.QuotedRef != ref || got.Key != orig {
			t.Errorf("quote: %+v", got)
		}
	})
}

func (f *convFixture) importImageHistory(nodes []wire.Node) ([]testRow, map[string]map[string]testResolved) {
	t := f.t
	t.Helper()
	item := app.ImportItem{Key: "images"}
	for _, n := range nodes {
		raw, err := wire.Encode(n)
		if err != nil {
			t.Fatal(err)
		}
		item.Raw = append(item.Raw, raw)
	}
	res, err := f.imp.Do(t.Context(), kernel.Principal{Owner: "o1"}, "branch", 1,
		func(context.Context, int) (app.ImportItem, error) { return item, nil })
	if err != nil || len(res) != 1 || res[0].Err != nil {
		t.Fatalf("import: %+v, %v", res, err)
	}
	rec := f.do("o1", http.MethodGet, "/branches/"+string(res[0].Branch)+"/messages", "")
	rows := decodeBody[testBranchMessages](t, rec).Messages
	if len(rows) != len(nodes) || rows[0].Node.ID == "" || rows[0].Node.ID == string(nodes[0].ID) {
		t.Fatalf("imported rows: %+v", rows)
	}
	byNode := resolvedByNode(decodeBody[struct {
		Messages []testResolvedRow `json:"messages"`
	}](t, rec).Messages)
	return rows, byNode
}
