package httpapi_test

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/blob/localfs"
	"github.com/mochyai/mochy/internal/conversation/app"
	conversationdata "github.com/mochyai/mochy/internal/conversation/data"
	"github.com/mochyai/mochy/internal/conversation/httpapi"
	filesapp "github.com/mochyai/mochy/internal/files/app"
	filesdata "github.com/mochyai/mochy/internal/files/data"
	filesdomain "github.com/mochyai/mochy/internal/files/domain"
	"github.com/mochyai/mochy/internal/identity"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/kernel/logicalclock"
	"github.com/mochyai/mochy/internal/msg/wire"
	"github.com/mochyai/mochy/internal/resourceuri"
	"github.com/mochyai/mochy/internal/store"
)

type spaceConvFixture struct {
	*convFixture
	space  *filesapp.Space
	upload *filesapp.UploadAttachment
}

func newSpaceConvFixture(t *testing.T, db store.DB) *spaceConvFixture {
	t.Helper()
	lfs, err := localfs.New(localfs.Config{Root: t.TempDir(), BaseURL: "/api/blob"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = lfs.Close() })
	clk := logicalclock.New(baseTime)
	hb := &hookBlobs{Store: lfs, clock: clk, failGet: map[string]error{}, failSign: map[string]error{}, getCount: map[string]int{}}
	fcfg, err := filesapp.DeploymentConfig(20<<20, 15*time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	fbind := filesapp.Binder{Rows: filesdata.Bind, Work: noopReclaims{}}
	keys := filesapp.NewKeys(db, fbind, hb, true, clk, fcfg)
	space := filesapp.NewSpace(db, fbind, hb, clk, fcfg, []byte("test-grant-key-32-bytes-long!!!!"), 5*time.Minute)
	upload := filesapp.NewUploadAttachment(db, fbind, hb, clk, fcfg)
	reg := wire.NewRegistry()
	st := conversationdata.New(db, reg)
	svc := app.NewService(st.Bind, st).WithFiles(keys.Refs(), false)
	deps := app.Deps{
		Tx:    db,
		Clock: clk,
		Bind:  func(tx store.Tx, _ app.FactSink) app.Repos { return st.Bind(tx, noopFacts{}) },
	}
	h := http.NewServeMux()
	httpapi.Register(h, svc, deps, httpapi.Config{
		Files:    keys,
		Space:    space,
		Registry: reg,
		Branches: allowAllBranches(),
		Clock:    clk,
		Log:      slog.New(slog.DiscardHandler),
	})
	return &spaceConvFixture{
		convFixture: &convFixture{
			t: t, db: db, clock: clk, st: st, svc: svc, deps: deps,
			blobs: hb, keys: keys, reg: reg, h: h,
		},
		space:  space,
		upload: upload,
	}
}

func (f *spaceConvFixture) appendEntriesWithFiles(b kernel.BranchID, entries ...wire.Entry) []wire.Committed {
	f.t.Helper()
	ctx, done := f.db.Process().Hold(context.Background(), kernel.WriterKey(b))
	defer done()
	var committed []wire.Committed
	if err := f.db.InTx(context.Background(), func(_ context.Context, tx store.Tx) error {
		r := f.svc.Bind(tx, noopFacts{})
		lease, err := r.Leases().Acquire(ctx, kernel.WriterKey(b))
		if err != nil {
			return err
		}
		v, err := r.Branches().WriteView(ctx, b)
		if err != nil {
			return err
		}
		committed, _, err = app.NewAppendEntries().Do(ctx, r, b, v.Head, &lease, entries)
		if err != nil {
			return err
		}
		return r.Leases().Release(ctx, lease)
	}); err != nil {
		f.t.Fatal(err)
	}
	return committed
}

func TestSpaceDeliverablesAndUseEntryAttachments(t *testing.T) {
	runMatrix(t, func(t *testing.T, db store.DB) {
		ctx := t.Context()
		f := newSpaceConvFixture(t, db)
		f.openTree("o1", "t-deliv", "b-deliv")

		// 1. Seed a File Space PDF entry (UseEntry) and attach it to a user node,
		//    a second File Space entry cited ONLY in assistant Markdown,
		//    an uploaded attachment with custom draft layout,
		//    and ordinary file/image attachments.
		reportPath, err := filesdomain.ParsePath("reports/final v1.pdf")
		if err != nil {
			t.Fatal(err)
		}
		reportBytes := []byte("%PDF-1.4\nfinal deliverable")
		reportEntry, err := f.space.Put(ctx, "o1", reportPath, reportBytes, "application/pdf", nil)
		if err != nil {
			t.Fatal(err)
		}
		_, reportObj, err := f.keys.LookupFileID(ctx, "o1", reportEntry.FileID)
		if err != nil {
			t.Fatal(err)
		}
		if err := db.InTx(ctx, func(txCtx context.Context, tx store.Tx) error {
			return f.keys.ShareFileIDs(txCtx, tx, "o1", []filesapp.FileShareTarget{{FileID: reportEntry.FileID, ObjectID: reportEntry.ObjectID}})
		}); err != nil {
			t.Fatal(err)
		}

		citedOnlyPath, err := filesdomain.ParsePath("docs/cited-only.pdf")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := f.space.Put(ctx, "o1", citedOnlyPath, []byte("%PDF-1.4\ncited only"), "application/pdf", nil); err != nil {
			t.Fatal(err)
		}

		// Upload a user file attachment with custom UploadDir (draft object layout).
		uploadMeta, err := f.upload.DoDraft(ctx, filesapp.UploadRequest{
			Actor:     filesdomain.Actor{Owner: "o1"},
			Kind:      filesapp.UploadFile,
			Filename:  "notes.txt",
			MediaType: "text/plain",
			Data:      []byte("custom dir upload"),
		}, "idem-custom-dir")
		if err != nil {
			t.Fatal(err)
		}

		// Upload a tool-packaged deliverable file (e.g. copy dest="attachment:/").
		toolDelivMeta, err := f.space.Upload(ctx, filesapp.UploadRequest{
			Actor:     filesdomain.Actor{Owner: "o1"},
			Kind:      filesapp.UploadFile,
			Filename:  "bundle.zip",
			MediaType: "application/zip",
			Data:      []byte("PK\x03\x04bundle"),
		})
		if err != nil {
			t.Fatal(err)
		}
		toolImgMeta, err := f.space.Upload(ctx, filesapp.UploadRequest{
			Actor:     filesdomain.Actor{Owner: "o1"},
			Kind:      filesapp.UploadFile,
			Filename:  "chart.png",
			MediaType: "image/png",
			Data:      []byte("\x89PNG\r\n\x1a\nchart"),
		})
		if err != nil {
			t.Fatal(err)
		}

		f.appendEntriesWithFiles("b-deliv",
			wire.Node{ID: "u1", Role: wire.RoleUser, Parts: wire.Parts{
				wire.File{Key: reportObj, FileID: string(reportEntry.FileID), Name: "final v1.pdf", Mime: "application/pdf", Size: reportEntry.Size},
				wire.File{Key: uploadMeta.Key, Name: "notes.txt", Mime: "text/plain", Size: uploadMeta.Size},
			}},
			wire.Node{ID: "a0", Role: wire.RoleAssistant, Parts: wire.Parts{
				wire.ToolCall{CallID: "c1", Name: "Copy", Args: `{}`},
			}},
			wire.Node{ID: "t1", Role: wire.RoleTool, Parts: wire.Parts{
				wire.ToolResult{CallID: "c1", Name: "Copy", Status: wire.ToolOK, Content: "copied"},
				wire.File{Key: toolDelivMeta.Key, Name: "bundle.zip", Mime: "application/zip", Size: toolDelivMeta.Size, Internal: true},
				wire.File{Key: toolImgMeta.Key, Name: "chart.png", Mime: "image/png", Size: toolImgMeta.Size, Internal: true},
			}},
			wire.Node{ID: "a1", Role: wire.RoleAssistant, Parts: wire.Parts{
				wire.Text{Text: "Deliverables:\n[Final Report](space:/reports/final%20v1.pdf)\n[Cited Only](space:/docs/cited-only.pdf)\n[Bundle](attachment:/t1/0)\n![Chart](attachment:/t1/1)"},
			}},
		)

		var a1Parts wire.Parts
		for n, err := range f.svc.Range(ctx, "o1", "b-deliv") {
			if err != nil {
				t.Fatal(err)
			}
			if n.ID == "a1" {
				a1Parts = n.Parts
			}
		}
		if len(a1Parts) != 1 {
			t.Fatalf("assistant node parts mutated = %#v, want only original Text part for rollback safety", a1Parts)
		}

		// Verify assistant Markdown space:/ links are NOT written to files_references:
		// citedOnlyPath has zero references, and reportPath has ONLY the explicit
		// user UseEntry attachment reference (attachment:/u1/0), never assistant node a1.
		citedRefs, err := f.space.ListEntryReferences(ctx, "o1", citedOnlyPath)
		if err != nil {
			t.Fatal(err)
		}
		if len(citedRefs) != 0 {
			t.Fatalf("assistant Markdown space:/ link must not write files_references, got %+v", citedRefs)
		}
		refs, err := f.space.ListEntryReferences(ctx, "o1", reportPath)
		if err != nil {
			t.Fatal(err)
		}
		wantUserRefID := filesdomain.FormatConvRefID("b-deliv", "u1", 0)
		if len(refs) != 1 || refs[0].RefID != wantUserRefID || refs[0].NodeID != "u1" {
			t.Fatalf("expected only user UseEntry ref %q on reportPath, got %+v", wantUserRefID, refs)
		}

		// 2. Streaming a live UseEntry object via /attachments/content returns 200 with bytes.
		contentReq := func(ref string) *httptest.ResponseRecorder {
			req := httptest.NewRequest(http.MethodGet, "/branches/b-deliv/attachments/content?ref="+url.QueryEscape(ref), nil)
			req = req.WithContext(identity.WithPrincipal(req.Context(), kernel.Principal{Owner: "o1"}))
			rec := httptest.NewRecorder()
			f.h.ServeHTTP(rec, req)
			return rec
		}
		gotContent := contentReq("attachment:/u1/0")
		if gotContent.Code != http.StatusOK || !bytes.Equal(gotContent.Body.Bytes(), reportBytes) {
			t.Fatalf("UseEntry content = %d %q, want 200 %q", gotContent.Code, gotContent.Body.Bytes(), reportBytes)
		}

		// 3. POST /branches/b-deliv/attachments/resolve resolves attachment:/u1/0 (UseEntry),
		//    attachment:/u1/1 (custom draft upload), attachment:/t1/0 (non-image wire.File),
		//    and attachment:/t1/1 (image wire.File promoted to Kind:"image" with preview),
		//    while NEVER resolving space:/ paths via conversation.
		rec := f.do("o1", http.MethodPost, "/branches/b-deliv/attachments/resolve",
			refsBody("attachment:/u1/0", "attachment:/u1/1", "attachment:/t1/0", "attachment:/t1/1", "space:/reports/final%20v1.pdf", "space:/docs/cited-only.pdf", "space:/.agents/secret.md"))
		if rec.Code != http.StatusOK {
			t.Fatalf("resolve = %d %s", rec.Code, rec.Body)
		}
		resolved := decodeBody[testResolveResponse](t, rec).Resolved
		for _, spaceRef := range []string{"space:/reports/final%20v1.pdf", "space:/reports/final v1.pdf", "space:/docs/cited-only.pdf", "space:/.agents/secret.md"} {
			if _, leaked := resolved[spaceRef]; leaked {
				t.Fatalf("conversation must not resolve space:/ ref %q, got %+v", spaceRef, resolved)
			}
		}
		userCard, ok := resolved["attachment:/u1/0"]
		if !ok || userCard.Kind != "file" || userCard.FileID != string(reportEntry.FileID) || userCard.Name != "final v1.pdf" || userCard.Mime != "application/pdf" || userCard.SpacePath != "reports/final v1.pdf" || userCard.Deleted {
			t.Fatalf("resolved UseEntry attachment = %+v (ok=%v)", userCard, ok)
		}
		uploadCard, ok := resolved["attachment:/u1/1"]
		if !ok || uploadCard.Kind != "file" || uploadCard.Name != "notes.txt" || uploadCard.Mime != "text/plain" || uploadCard.SpacePath == "" || uploadCard.Deleted {
			t.Fatalf("resolved draft upload attachment = %+v (ok=%v)", uploadCard, ok)
		}
		toolCard, ok := resolved["attachment:/t1/0"]
		if !ok || toolCard.Kind != "file" || toolCard.Name != "bundle.zip" || toolCard.Mime != "application/zip" || toolCard.Size != toolDelivMeta.Size || toolCard.URL != "" || toolCard.Data != "" {
			t.Fatalf("resolved file attachment = %+v (ok=%v)", toolCard, ok)
		}
		toolImg, ok := resolved["attachment:/t1/1"]
		if !ok || toolImg.Kind != "image" || toolImg.Mime != "image/png" || toolImg.OriginKey != toolImgMeta.Key || (toolImg.URL == "" && toolImg.Data == "") {
			t.Fatalf("resolved image attachment = %+v (ok=%v)", toolImg, ok)
		}

		// GET /branches/b-deliv/files includes uploaded/UseEntry attachments only, not assistant-cited space:/ files.
		filesRec := f.do("o1", http.MethodGet, "/branches/b-deliv/files", "")
		if filesRec.Code != http.StatusOK {
			t.Fatalf("branch files = %d %s", filesRec.Code, filesRec.Body)
		}
		bfResp := decodeBody[struct {
			Files []struct {
				Path string `json:"path"`
				Ref  string `json:"ref"`
			} `json:"files"`
		}](t, filesRec)
		for _, bf := range bfResp.Files {
			if bf.Path == "docs/cited-only.pdf" || bf.Ref == "space:/docs/cited-only.pdf" {
				t.Fatalf("branch files must not include assistant-cited space:/ link: %+v", bfResp.Files)
			}
		}

		// 4. Move/rename resilience on bound UseEntry attachment: moving
		//    reports/final v1.pdf -> archive/final-v2.pdf updates attachment:/u1/0's SpacePath.
		movedPath, err := filesdomain.ParsePath("archive/final-v2.pdf")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := f.space.MoveEntry(ctx, "o1", reportPath, movedPath, "", nil); err != nil {
			t.Fatal(err)
		}
		recMoved := f.do("o1", http.MethodPost, "/branches/b-deliv/attachments/resolve",
			refsBody("attachment:/u1/0"))
		if recMoved.Code != http.StatusOK {
			t.Fatalf("resolve after move = %d %s", recMoved.Code, recMoved.Body)
		}
		movedCard := decodeBody[testResolveResponse](t, recMoved).Resolved["attachment:/u1/0"]
		if movedCard.Deleted || movedCard.FileID != string(reportEntry.FileID) || movedCard.SpacePath != "archive/final-v2.pdf" {
			t.Fatalf("resolved attachment:/u1/0 after move = %+v, want updated path archive/final-v2.pdf", movedCard)
		}

		// Overwriting the bound space entry refreshes live Size in GET /branches/b-deliv/files.
		updatedReportBytes := []byte("%PDF-1.4\nupdated final deliverable with a larger live byte payload")
		if _, err := f.space.Put(ctx, "o1", movedPath, updatedReportBytes, "application/pdf", nil); err != nil {
			t.Fatal(err)
		}
		filesAfterOverwrite := f.do("o1", http.MethodGet, "/branches/b-deliv/files", "")
		if filesAfterOverwrite.Code != http.StatusOK {
			t.Fatalf("branch files after overwrite = %d %s", filesAfterOverwrite.Code, filesAfterOverwrite.Body)
		}
		bfAfterOverwrite := decodeBody[struct {
			Files []struct {
				FileID string `json:"file_id"`
				Path   string `json:"path"`
				Size   int64  `json:"size"`
			} `json:"files"`
		}](t, filesAfterOverwrite)
		foundUpdated := false
		for _, bf := range bfAfterOverwrite.Files {
			if bf.FileID == string(reportEntry.FileID) {
				foundUpdated = true
				if bf.Path != "archive/final-v2.pdf" || bf.Size != int64(len(updatedReportBytes)) {
					t.Fatalf("overwritten space entry in branch files = %+v, want path=archive/final-v2.pdf size=%d", bf, len(updatedReportBytes))
				}
			}
		}
		if !foundUpdated {
			t.Fatalf("bound space entry %s missing from branch files: %+v", reportEntry.FileID, bfAfterOverwrite.Files)
		}

		// Overwriting the bound space entry to 0 bytes refreshes live Size to 0.
		if _, err := f.space.Put(ctx, "o1", movedPath, []byte{}, "application/pdf", nil); err != nil {
			t.Fatal(err)
		}
		filesAfterZero := f.do("o1", http.MethodGet, "/branches/b-deliv/files", "")
		if filesAfterZero.Code != http.StatusOK {
			t.Fatalf("branch files after 0-byte overwrite = %d %s", filesAfterZero.Code, filesAfterZero.Body)
		}
		bfAfterZero := decodeBody[struct {
			Files []struct {
				FileID string `json:"file_id"`
				Path   string `json:"path"`
				Size   int64  `json:"size"`
			} `json:"files"`
		}](t, filesAfterZero)
		foundZero := false
		for _, bf := range bfAfterZero.Files {
			if bf.FileID == string(reportEntry.FileID) {
				foundZero = true
				if bf.Path != "archive/final-v2.pdf" || bf.Size != 0 {
					t.Fatalf("0-byte overwritten space entry in branch files = %+v, want path=archive/final-v2.pdf size=0", bf)
				}
			}
		}
		if !foundZero {
			t.Fatalf("0-byte overwritten space entry %s missing from branch files: %+v", reportEntry.FileID, bfAfterZero.Files)
		}

		// When DisableCloudSpace is set on conversation Service, ResolveAttachments omits SpacePath.
		disabledSvc := app.NewService(f.st.Bind, f.st).WithFiles(f.keys.Refs(), true)
		disabledResolved, err := disabledSvc.ResolveAttachments(ctx, "o1", "b-deliv", nil)
		if err != nil || len(disabledResolved) != 0 {
			t.Fatalf("empty disabled resolve = (%+v, %v)", disabledResolved, err)
		}
		disabledAtts, err := disabledSvc.ResolveAttachments(ctx, "o1", "b-deliv", []resourceuri.AttachmentRef{{Node: "u1", Index: 0}})
		if err != nil || len(disabledAtts) != 1 || disabledAtts[0].SpacePath != "" || disabledAtts[0].Deleted {
			t.Fatalf("disabled Cloud Space ResolveAttachments = (%+v, %v), want empty SpacePath", disabledAtts, err)
		}

		// 5. Force-deleting with impact revokes references -> /attachments/content returns 410 and resolve returns deleted:true.
		impact, err := f.space.DeleteImpact(ctx, "o1", movedPath, false)
		if err != nil {
			t.Fatal(err)
		}
		if err := f.space.DeleteEntryWithImpact(ctx, "o1", movedPath, "", true, impact.ImpactToken, nil); err != nil {
			t.Fatal(err)
		}
		if gone := contentReq("attachment:/u1/0"); gone.Code != http.StatusGone {
			t.Fatalf("revoked UseEntry content = %d, want 410 Gone", gone.Code)
		}
		recDel := f.do("o1", http.MethodPost, "/branches/b-deliv/attachments/resolve",
			refsBody("attachment:/u1/0"))
		if recDel.Code != http.StatusOK {
			t.Fatalf("resolve after delete = %d %s", recDel.Code, recDel.Body)
		}
		delCard := decodeBody[testResolveResponse](t, recDel).Resolved["attachment:/u1/0"]
		if !delCard.Deleted || delCard.FileID != string(reportEntry.FileID) {
			t.Fatalf("resolved attachment:/u1/0 after delete = %+v, want deleted:true", delCard)
		}
	})
}

func TestSaveAttachmentConflictRenameAndFileIDReferences(t *testing.T) {
	runMatrix(t, func(t *testing.T, db store.DB) {
		ctx := t.Context()
		f := newSpaceConvFixture(t, db)
		f.openTree("o1", "t-save", "b-save")

		// Seed a post-0005 ObjectKey draft attachment and a pre-0005 legacy attachment.
		postMeta, err := f.upload.DoDraft(ctx, filesapp.UploadRequest{
			Actor:     filesdomain.Actor{Owner: "o1"},
			Kind:      filesapp.UploadFile,
			Filename:  "report.pdf",
			MediaType: "application/pdf",
			Data:      []byte("%PDF-1.4\nnew-post-0005"),
		}, "idem-save-rename")
		if err != nil {
			t.Fatal(err)
		}
		legacyMeta, err := f.space.Upload(ctx, filesapp.UploadRequest{
			Actor:     filesdomain.Actor{Owner: "o1"},
			Kind:      filesapp.UploadFile,
			Filename:  "legacy.txt",
			MediaType: "text/plain",
			Data:      []byte("legacy-attachment-bytes"),
		})
		if err != nil {
			t.Fatal(err)
		}

		f.appendEntriesWithFiles("b-save",
			wire.Node{ID: "u1", Role: wire.RoleUser, Parts: wire.Parts{
				wire.File{Key: postMeta.Key, Name: "report.pdf", Mime: "application/pdf", Size: postMeta.Size},
				wire.File{Key: legacyMeta.Key, Name: "legacy.txt", Mime: "text/plain", Size: legacyMeta.Size},
			}},
		)

		// Existing file at Downloads/report.pdf must remain untouched when conflict=rename.
		existingPath, err := filesdomain.ParsePath("Downloads/report.pdf")
		if err != nil {
			t.Fatal(err)
		}
		existingEv, err := f.space.Put(ctx, "o1", existingPath, []byte("original-downloads-report"), "application/pdf", nil)
		if err != nil {
			t.Fatal(err)
		}

		saveJSON := func(payload map[string]string) *httptest.ResponseRecorder {
			t.Helper()
			b, _ := json.Marshal(payload)
			return f.do("o1", http.MethodPost, "/cloud-space/save-attachment", string(b))
		}

		// 1. Invalid conflict value -> 400.
		if rec := saveJSON(map[string]string{
			"branch_id": "b-save",
			"ref":       "attachment:/u1/0",
			"dest_path": "Downloads/report.pdf",
			"conflict":  "skip",
		}); rec.Code != http.StatusBadRequest {
			t.Fatalf("invalid conflict = %d %s, want 400", rec.Code, rec.Body)
		}

		// 2. Post-0005 attachment with conflict=rename picks Downloads/report (1).pdf, then (2).pdf.
		for _, wantPath := range []string{"Downloads/report (1).pdf", "Downloads/report (2).pdf"} {
			rec := saveJSON(map[string]string{
				"branch_id": "b-save",
				"ref":       "attachment:/u1/0",
				"dest_path": "Downloads/report.pdf",
				"conflict":  "rename",
			})
			if rec.Code != http.StatusCreated {
				t.Fatalf("save-attachment conflict=rename = %d %s", rec.Code, rec.Body)
			}
			got := decodeBody[struct {
				FileID string `json:"file_id"`
				Path   string `json:"path"`
			}](t, rec)
			if got.Path != wantPath || got.FileID == "" || got.FileID == string(existingEv.FileID) {
				t.Fatalf("saved = %+v, want path=%q fresh file_id", got, wantPath)
			}
		}
		// Original Downloads/report.pdf is completely untouched.
		stillOrig, err := f.space.Stat(ctx, "o1", existingPath)
		if err != nil || stillOrig.FileID != existingEv.FileID || stillOrig.Token != existingEv.Token {
			t.Fatalf("existing file mutated: got %+v, want %+v", stillOrig, existingEv)
		}

		// 3. Pre-0005 legacy attachment key also supports conflict=rename.
		legacyDest, err := filesdomain.ParsePath("Downloads/legacy.txt")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := f.space.Put(ctx, "o1", legacyDest, []byte("keep-legacy"), "text/plain", nil); err != nil {
			t.Fatal(err)
		}
		legRec := saveJSON(map[string]string{
			"branch_id": "b-save",
			"ref":       "attachment:/u1/1",
			"dest_path": "Downloads/legacy.txt",
			"conflict":  "rename",
		})
		if legRec.Code != http.StatusCreated {
			t.Fatalf("legacy save-attachment conflict=rename = %d %s", legRec.Code, legRec.Body)
		}
		legSaved := decodeBody[struct {
			Path string `json:"path"`
		}](t, legRec)
		if legSaved.Path != "Downloads/legacy (1).txt" {
			t.Fatalf("legacy saved path = %q, want Downloads/legacy (1).txt", legSaved.Path)
		}

		// 4. GET /cloud-space/entries/{fileID}/references dispatches directly by FileID
		//    and continues returning references after move + replacement at old path.
		var boundFileID string
		bfRec := f.do("o1", http.MethodGet, "/branches/b-save/files", "")
		if bfRec.Code != http.StatusOK {
			t.Fatalf("branch files = %d %s", bfRec.Code, bfRec.Body)
		}
		bf := decodeBody[struct {
			Files []struct {
				FileID string `json:"file_id"`
				Path   string `json:"path"`
			} `json:"files"`
		}](t, bfRec)
		var origUploadPath string
		for _, item := range bf.Files {
			if item.FileID != "" && item.Path != "" {
				boundFileID = item.FileID
				origUploadPath = item.Path
				break
			}
		}
		if boundFileID == "" {
			t.Fatalf("no bound file_id in branch files: %+v", bf.Files)
		}
		movedUploadPath, err := filesdomain.ParsePath("Archive/moved-upload.pdf")
		if err != nil {
			t.Fatal(err)
		}
		origP, err := filesdomain.ParsePath(origUploadPath)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := f.space.MoveEntry(ctx, "o1", origP, movedUploadPath, "", nil); err != nil {
			t.Fatal(err)
		}
		if _, err := f.space.Put(ctx, "o1", origP, []byte("unrelated"), "text/plain", nil); err != nil {
			t.Fatal(err)
		}
		refsRec := f.do("o1", http.MethodGet, "/cloud-space/entries/"+boundFileID+"/references", "")
		if refsRec.Code != http.StatusOK {
			t.Fatalf("entry references by FileID = %d %s", refsRec.Code, refsRec.Body)
		}
		refsOut := decodeBody[struct {
			References []struct {
				BranchID string `json:"branch_id"`
				NodeID   string `json:"node_id"`
			} `json:"references"`
		}](t, refsRec)
		if len(refsOut.References) != 1 || refsOut.References[0].BranchID != "b-save" || refsOut.References[0].NodeID != "u1" {
			t.Fatalf("FileID references = %+v, want 1 ref on b-save/u1", refsOut.References)
		}
	})
}
