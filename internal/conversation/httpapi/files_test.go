package httpapi_test

import (
	"bytes"
	"context"
	"encoding/json"
	"image"
	"image/png"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/blob/localfs"
	"github.com/mochyai/mochy/internal/conversation/app"
	conversationdata "github.com/mochyai/mochy/internal/conversation/data"
	"github.com/mochyai/mochy/internal/conversation/httpapi"
	filesapp "github.com/mochyai/mochy/internal/files/app"
	filesdata "github.com/mochyai/mochy/internal/files/data"
	filesdomain "github.com/mochyai/mochy/internal/files/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/msg/wire"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/testkit/logicalclock"
)

func makePNGBytes(t *testing.T) []byte {
	t.Helper()
	var buf bytes.Buffer
	if err := (&png.Encoder{CompressionLevel: png.NoCompression}).Encode(&buf, image.NewRGBA(image.Rect(0, 0, 16, 16))); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// TestBranchFilesReferencesSaveAttachmentAndRevocation verifies:
//  1. GET /branches/{id}/files lists uploaded & saved files with deleted status.
//  2. GET /cloud-space/entries/{id}/references returns referencing branch IDs & titles.
//  3. POST /cloud-space/save-attachment saves an authorized attachment to space:/
//     in O(1) metadata and rejects revoked attachments with 410 Gone.
//  4. Deleted A + live sibling B: GET /branches/{id}/messages marks A deleted:true
//     (no URL/data) while B stays live; GET /branches/{id}/attachments/content
//     returns 410 Gone {"error":"attachment_deleted"} for A and 200 OK for B.
func TestBranchFilesReferencesSaveAttachmentAndRevocation(t *testing.T) {
	t.Parallel()
	runMatrix(t, func(t *testing.T, db store.DB) {
		ctx := t.Context()
		lfs, err := localfs.New(localfs.Config{Root: t.TempDir(), BaseURL: "/api/blob"})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = lfs.Close() }) // test cleanup
		clk := logicalclock.New(baseTime)
		hb := &hookBlobs{Store: lfs, clock: clk, failGet: map[string]error{}, failSign: map[string]error{}, getCount: map[string]int{}}
		fcfg, err := filesapp.DeploymentConfig(20<<20, 15*time.Minute)
		if err != nil {
			t.Fatal(err)
		}
		fbind := filesapp.Binder{Rows: filesdata.Bind, Work: noopReclaims{}}
		keys := filesapp.NewKeys(db, fbind, hb, true, clk, fcfg)
		space := filesapp.NewSpace(db, fbind, hb, clk, fcfg, []byte("test-key-32-bytes-0123456789abcd"), 10*time.Minute)
		reg := wire.NewRegistry()
		st := conversationdata.New(db, reg)
		svc := app.NewService(st.Bind, st).WithFiles(keys.Refs(), false)
		deps := app.Deps{
			Tx:    db,
			Clock: clk,
			Bind:  func(tx store.Tx, _ app.FactSink) app.Repos { return svc.Bind(tx, noopFacts{}) },
		}
		mux := http.NewServeMux()
		httpapi.Register(mux, svc, deps, httpapi.Config{
			Files:    keys,
			Space:    space,
			Registry: reg,
			Branches: allowAllBranches(),
			Clock:    clk,
			Log:      slog.New(slog.DiscardHandler),
		})
		f := &convFixture{t: t, db: db, clock: clk, st: st, svc: svc, deps: deps, blobs: hb, keys: keys, reg: reg, h: mux}

		appendOn := func(branch kernel.BranchID, openRoot bool, entries ...wire.Entry) {
			t.Helper()
			hctx, done := db.Process().Hold(ctx, kernel.WriterKey(branch))
			defer done()
			if err := db.InTx(hctx, func(ctx context.Context, tx store.Tx) error {
				r := svc.Bind(tx, noopFacts{})
				if openRoot {
					if err := app.NewOpenRoot().Do(ctx, r, "o1", "t1", branch, clk.Now()); err != nil {
						return err
					}
				}
				lease, err := r.Leases().Acquire(ctx, kernel.WriterKey(branch))
				if err != nil {
					return err
				}
				v, err := r.Branches().WriteView(ctx, branch)
				if err != nil {
					return err
				}
				if _, _, err := app.NewAppendEntries().Do(ctx, r, branch, v.Head, &lease, entries); err != nil {
					return err
				}
				return r.Leases().Release(ctx, lease)
			}); err != nil {
				t.Fatal(err)
			}
		}

		// Upload a PNG draft and append it to branch b1; save-attachment copies it O(1) to Saved/copy.png.
		pngBytes := makePNGBytes(t)
		meta, err := keys.UploadDraft(ctx, filesapp.UploadRequest{
			Actor: filesdomain.Actor{Owner: "o1"}, Filename: "chart.png", MediaType: "image/png", Data: pngBytes,
		}, "conv-http-1")
		if err != nil {
			t.Fatal(err)
		}
		appendOn("b1", true, wire.Node{
			ID: "n1", Role: wire.RoleUser,
			Parts: wire.Parts{
				wire.Text{Text: "Quarterly Chart"},
				wire.Image{Key: meta.Key, Mime: "image/png", Size: int64(len(pngBytes))},
			},
		})

		// Save attachment:/n1/0 to Saved/copy.png (creates live sibling B sharing meta.ID!).
		saveRec := f.do("o1", http.MethodPost, "/cloud-space/save-attachment",
			`{"branch_id":"b1","ref":"attachment:/n1/0","dest_path":"Saved/copy.png"}`)
		if saveRec.Code != http.StatusCreated {
			t.Fatalf("save-attachment = %d %s", saveRec.Code, saveRec.Body.String())
		}
		var saved struct {
			FileID string `json:"file_id"`
			Path   string `json:"path"`
		}
		if err := json.Unmarshal(saveRec.Body.Bytes(), &saved); err != nil {
			t.Fatal(err)
		}
		if saved.FileID == "" || saved.Path != "Saved/copy.png" {
			t.Fatalf("unexpected save-attachment response: %+v", saved)
		}

		// Append sibling B to n2 on the same branch so we have A (n1/0) and B (n2/0) sharing meta.Key!
		appendOn("b1", false, wire.Node{
			ID: "n2", Role: wire.RoleUser,
			Parts: wire.Parts{
				wire.Text{Text: "Sibling Copy"},
				wire.Image{Key: meta.Key, FileID: saved.FileID, Mime: "image/png", Size: int64(len(pngBytes))},
			},
		})

		// GET /branches/b1/files lists both attachments.
		bfRec := f.do("o1", http.MethodGet, "/branches/b1/files", "")
		if bfRec.Code != http.StatusOK {
			t.Fatalf("GET /branches/b1/files = %d %s", bfRec.Code, bfRec.Body.String())
		}
		var bf struct {
			Files []struct {
				FileID  string `json:"file_id"`
				Path    string `json:"path"`
				Deleted bool   `json:"deleted"`
			} `json:"files"`
		}
		if err := json.Unmarshal(bfRec.Body.Bytes(), &bf); err != nil {
			t.Fatal(err)
		}
		if len(bf.Files) < 2 {
			t.Fatalf("branch files count = %d, want >= 2: %s", len(bf.Files), bfRec.Body.String())
		}
		fileIDA := bf.Files[0].FileID
		pathA := bf.Files[0].Path
		if fileIDA == saved.FileID {
			fileIDA = bf.Files[1].FileID
			pathA = bf.Files[1].Path
		}

		// GET /cloud-space/entries/{fileIDA}/references returns b1 and its title!
		refRec := f.do("o1", http.MethodGet, "/cloud-space/entries/"+fileIDA+"/references", "")
		if refRec.Code != http.StatusOK {
			t.Fatalf("GET references = %d %s", refRec.Code, refRec.Body.String())
		}
		if !strings.Contains(refRec.Body.String(), `"branch_id":"b1"`) ||
			!strings.Contains(refRec.Body.String(), `"node_id":"n1"`) ||
			!strings.Contains(refRec.Body.String(), `"title":"Quarterly Chart"`) {
			t.Fatalf("unexpected references body: %s", refRec.Body.String())
		}

		// Force-delete A while sibling B stays live!
		pA, err := filesdomain.ParsePath(pathA)
		if err != nil {
			t.Fatal(err)
		}
		imp, err := space.DeleteImpact(ctx, "o1", pA, false)
		if err != nil {
			t.Fatal(err)
		}
		if err := space.DeleteEntryWithImpact(ctx, "o1", pA, "", true, imp.ImpactToken, nil); err != nil {
			t.Fatal(err)
		}

		// 1. GET /branches/b1/attachments/content?ref=attachment:/n1/0 -> 410 Gone {"error":"attachment_deleted"}!
		attA := f.do("o1", http.MethodGet, "/branches/b1/attachments/content?ref="+url.QueryEscape("attachment:/n1/0"), "")
		if attA.Code != http.StatusGone || !strings.Contains(attA.Body.String(), `"attachment_deleted"`) {
			t.Fatalf("deleted A content = %d %s, want 410 attachment_deleted", attA.Code, attA.Body.String())
		}
		// Sibling B stays 200 OK!
		attB := f.do("o1", http.MethodGet, "/branches/b1/attachments/content?ref="+url.QueryEscape("attachment:/n2/0"), "")
		if attB.Code != http.StatusOK || !bytes.Equal(attB.Body.Bytes(), pngBytes) {
			t.Fatalf("live B content = %d len=%d, want 200", attB.Code, attB.Body.Len())
		}
		// 2. POST /cloud-space/save-attachment on revoked A -> 410 Gone!
		saveRevoked := f.do("o1", http.MethodPost, "/cloud-space/save-attachment",
			`{"branch_id":"b1","ref":"attachment:/n1/0","dest_path":"Saved/stolen.png"}`)
		if saveRevoked.Code != http.StatusGone {
			t.Fatalf("save revoked A = %d %s, want 410", saveRevoked.Code, saveRevoked.Body.String())
		}
		// 3. GET /branches/b1/messages marks A deleted:true (no URL) while B has a live URL!
		msgRec := f.do("o1", http.MethodGet, "/branches/b1/messages", "")
		if msgRec.Code != http.StatusOK {
			t.Fatalf("GET messages = %d %s", msgRec.Code, msgRec.Body.String())
		}
		var msgs struct {
			Messages []struct {
				ID    string `json:"id"`
				Parts []struct {
					Type    string `json:"t"`
					URL     string `json:"url"`
					Data    string `json:"data"`
					Deleted bool   `json:"deleted"`
				} `json:"parts"`
			} `json:"messages"`
		}
		if err := json.Unmarshal(msgRec.Body.Bytes(), &msgs); err != nil {
			t.Fatal(err)
		}
		for _, m := range msgs.Messages {
			for _, p := range m.Parts {
				if p.Type != "image" {
					continue
				}
				if m.ID == "n1" {
					if !p.Deleted || p.URL != "" || p.Data != "" {
						t.Fatalf("n1 deleted A part = %+v, want deleted=true and empty URL/Data", p)
					}
				}
				if m.ID == "n2" {
					if p.Deleted || p.URL == "" {
						t.Fatalf("n2 live B part = %+v, want deleted=false and non-empty URL", p)
					}
				}
			}
		}

		// 4. An internal spilled tool-result wire.File is hidden from GET /branches/b1/files
		// and GET /branches/b1/messages parts, while GET /branches/b1/attachments/content
		// still serves it like any ordinary attachment:/.
		spillKey, err := keys.PutImage(ctx, "o1", "text/plain; charset=utf-8", strings.NewReader("full spilled output\n"))
		if err != nil {
			t.Fatal(err)
		}
		appendOn("b1", false,
			wire.Node{
				ID: "n_spill_call", Role: wire.RoleAssistant,
				Parts: wire.Parts{wire.ToolCall{CallID: "c_spill", Name: "WebFetch", Args: `{}`}},
			},
			wire.Node{
				ID: "n_spill", Role: wire.RoleTool,
				Parts: wire.Parts{
					wire.ToolResult{CallID: "c_spill", Name: "WebFetch", Status: wire.ToolOK, Content: "Saved to attachment:/n_spill/0"},
					wire.File{Key: spillKey, Name: "e_spill.txt", Mime: "text/plain; charset=utf-8", Size: 20, Internal: true},
				},
			},
		)
		bfAfter := f.do("o1", http.MethodGet, "/branches/b1/files", "")
		if bfAfter.Code != http.StatusOK {
			t.Fatalf("GET /branches/b1/files after spill = %d %s", bfAfter.Code, bfAfter.Body.String())
		}
		if strings.Contains(bfAfter.Body.String(), "e_spill.txt") || strings.Contains(bfAfter.Body.String(), "n_spill") {
			t.Fatalf("internal spilled file leaked into branch files list: %s", bfAfter.Body.String())
		}
		msgAfter := f.do("o1", http.MethodGet, "/branches/b1/messages", "")
		if msgAfter.Code != http.StatusOK {
			t.Fatalf("GET /branches/b1/messages after spill = %d %s", msgAfter.Code, msgAfter.Body.String())
		}
		if strings.Contains(msgAfter.Body.String(), `"e_spill.txt"`) {
			t.Fatalf("internal spilled file part leaked into branch messages response: %s", msgAfter.Body.String())
		}
		attSpill := f.do("o1", http.MethodGet, "/branches/b1/attachments/content?ref="+url.QueryEscape("attachment:/n_spill/0"), "")
		if attSpill.Code != http.StatusOK || attSpill.Body.String() != "full spilled output\n" {
			t.Fatalf("GET spilled attachment content = %d %q, want 200 full spilled output", attSpill.Code, attSpill.Body.String())
		}
		if err := space.Walk(ctx, "o1", filesdomain.Path{}, func(e filesdomain.EntryView) error {
			if strings.Contains(e.Path.String(), "e_spill.txt") {
				t.Fatalf("internal spilled file leaked into Cloud File Space: %s", e.Path.String())
			}
			return nil
		}); err != nil {
			t.Fatalf("Walk cloud space: %v", err)
		}
	})
}
