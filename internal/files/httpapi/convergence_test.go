package httpapi_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"image"
	"image/png"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	filesapp "github.com/mochyai/mochy/internal/files/app"
	filesdata "github.com/mochyai/mochy/internal/files/data"
	"github.com/mochyai/mochy/internal/files/domain"
	fileshttp "github.com/mochyai/mochy/internal/files/httpapi"
	"github.com/mochyai/mochy/internal/kernel"
	storepkg "github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/storetest/matrix"
)

func testPNG(t *testing.T, w, h int) []byte {
	t.Helper()
	var buf bytes.Buffer
	if err := (&png.Encoder{CompressionLevel: png.NoCompression}).Encode(&buf, image.NewRGBA(image.Rect(0, 0, w, h))); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// TestDraftUploadMoveAndUnifiedDeleteProtection verifies:
//  1. POST /files/presign-upload (accepting filename alias name, returning
//     upload_url alias signed_url, headers, upload_id, object_id, mode) +
//     POST /files/commit stores ONE committed object with ZERO files_entries.
//  2. DraftOrphanTTL (24h) reclaims unreferenced drafts after 24h.
//  3. POST /cloud-space/entries/{id}/move and /folders/{id}/move preserve
//     file_id and read grants and update files_session_folders user_moved=true.
//  4. Unified delete protection: DELETE without force -> 409 + impact;
//     stale impact_token -> 409 + fresh impact; fresh impact_token -> 200.
func TestDraftUploadMoveAndUnifiedDeleteProtection(t *testing.T) {
	t.Parallel()
	matrix.Run(t, []storepkg.Migrations{filesdata.Migrations()}, func(t *testing.T, db storepkg.DB) {
		f := newFixture(t, db, 10<<20, 10<<20)
		ctx := t.Context()

		// 1. Draft-safe presign + PUT + commit (zero files_entries!).
		body := []byte("draft-file-payload")
		sum := sha256.Sum256(body)
		presignReq := `{"name":"report.txt","content_type":"text/plain","size":18,"sha256":"` + hex.EncodeToString(sum[:]) + `","idem_key":"draft-1"}`
		rec := f.do("o1", http.MethodPost, "/files/presign-upload", strings.NewReader(presignReq), "application/json")
		if rec.Code != http.StatusOK {
			t.Fatalf("presign = %d %s", rec.Code, rec.Body.String())
		}
		var ps struct {
			UploadURL string            `json:"upload_url"`
			SignedURL string            `json:"signed_url"`
			ObjectID  string            `json:"object_id"`
			UploadID  string            `json:"upload_id"`
			Key       string            `json:"s3_key"`
			Mode      string            `json:"mode"`
			Headers   map[string]string `json:"headers"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &ps); err != nil {
			t.Fatal(err)
		}
		if ps.UploadURL == "" || ps.UploadURL != ps.SignedURL || ps.ObjectID == "" || ps.UploadID != ps.ObjectID {
			t.Fatalf("unexpected presign response: %+v", ps)
		}
		if ps.Key != "u/o1/o/"+ps.ObjectID {
			t.Fatalf("post-0005 attachment key = %q, want u/o1/o/%s", ps.Key, ps.ObjectID)
		}

		// Upload blob to localfs presigned URL.
		putReq := httptest.NewRequest(http.MethodPut, ps.UploadURL, bytes.NewReader(body))
		for k, v := range ps.Headers {
			putReq.Header.Set(k, v)
		}
		putRec := httptest.NewRecorder()
		f.blobH.ServeHTTP(putRec, putReq)
		if putRec.Code != http.StatusOK && putRec.Code != http.StatusCreated && putRec.Code != http.StatusNoContent {
			t.Fatalf("blob PUT = %d %s", putRec.Code, putRec.Body.String())
		}

		// Commit draft -> zero files_entries yet!
		commitRec := f.do("o1", http.MethodPost, "/files/commit", strings.NewReader(`{"object_id":"`+ps.ObjectID+`"}`), "application/json")
		if commitRec.Code != http.StatusOK {
			t.Fatalf("commit = %d %s", commitRec.Code, commitRec.Body.String())
		}
		listRec := f.do("o1", http.MethodGet, "/cloud-space/files", nil, "")
		if listRec.Code != http.StatusOK {
			t.Fatalf("list = %d %s", listRec.Code, listRec.Body.String())
		}
		if strings.Contains(listRec.Body.String(), "report.txt") {
			t.Fatalf("draft commit unexpectedly created files_entries: %s", listRec.Body.String())
		}

		// Reclaim before 24h keeps draft alive; after 24h reclaims unreferenced draft!
		reclaim := filesapp.NewReclaimObject(db, f.bind, f.blobs, f.clock, f.cfg)
		f.clock.AdvanceTo(f.clock.Now().Add(filesapp.DraftOrphanTTL - time.Minute))
		if _, err := reclaim.Do(ctx, "o1", domain.ObjectID(ps.ObjectID), filesapp.StageDraft); err != nil {
			t.Fatalf("early draft reclaim: %v", err)
		}
		if _, err := f.keys.Stat(ctx, "o1", ps.Key); err != nil {
			t.Fatalf("draft reclaimed before 24h TTL: %v", err)
		}
		f.clock.AdvanceTo(f.clock.Now().Add(2 * time.Minute))
		if _, err := reclaim.Do(ctx, "o1", domain.ObjectID(ps.ObjectID), filesapp.StageDraft); err != nil {
			t.Fatalf("expired draft reclaim: %v", err)
		}
		if _, err := f.keys.Stat(ctx, "o1", ps.Key); err == nil {
			t.Fatalf("unreferenced draft survived past 24h DraftOrphanTTL")
		}

		// 2. Move file and folder preserving file_id & stateless scoped model URL.
		modelCfg, err := f.cfg.WithModelURLs("https://app.example.com", kernel.NewSecret("0123456789abcdef0123456789abcdef"))
		if err != nil {
			t.Fatal(err)
		}
		modelKeys := filesapp.NewKeys(db, f.bind, f.blobs, false, f.clock, modelCfg)
		modelSpace := filesapp.NewSpace(db, f.bind, f.blobs, f.clock, modelCfg, f.secret, 10*time.Minute)
		modelSigned := fileshttp.SignedHandler(fileshttp.Config{
			Keys:  modelKeys,
			Space: modelSpace,
			Clock: f.clock,
		})
		docMeta, err := modelKeys.UploadDraft(ctx, filesapp.UploadRequest{
			Actor: domain.Actor{Owner: "o1"}, Filename: "doc.txt", MediaType: "text/plain", Data: []byte("hello-world"),
		}, "move-doc-1")
		if err != nil {
			t.Fatal(err)
		}
		pOrig, _ := domain.ParsePath("Uploads/MyChat/doc.txt")
		v, err := modelSpace.CopyAttachment(ctx, "o1", docMeta.Key, pOrig, nil)
		if err != nil {
			t.Fatal(err)
		}
		// Seed a session folder mapping on Uploads/MyChat.
		pFolder, _ := domain.ParsePath("Uploads/MyChat")
		if err := db.InTx(ctx, func(ctx context.Context, tx storepkg.Tx) error {
			return f.bind.Bind(ctx, tx).UpsertSessionFolder(domain.SessionFolder{
				Owner: "o1", TreeID: "t1", FolderPath: pFolder, CreatedAt: f.clock.Now(),
			})
		}); err != nil {
			t.Fatal(err)
		}
		modelLink, err := modelKeys.ModelReadURL(ctx, "o1", docMeta.Key, v.FileID, false)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(modelLink, filesapp.ModelAttachmentPath+"?token=") {
			t.Fatalf("modelLink = %q, want %s", modelLink, filesapp.ModelAttachmentPath)
		}
		modelURLParsed, err := url.Parse(modelLink)
		if err != nil {
			t.Fatal(err)
		}
		// User downloads via Space.URL must always issue a short-lived presigned URL, even when WithModelURLs is configured.
		dlSigned, _, err := modelSpace.URL(ctx, "o1", pOrig)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(dlSigned.URL, "/api/blob/") || !strings.Contains(dlSigned.URL, "exp=") || strings.Contains(dlSigned.URL, filesapp.ModelAttachmentPath) {
			t.Fatalf("Space.URL with WithModelURLs = %+v, want short-lived presigned URL", dlSigned)
		}

		// Move file O(1) by file_id.
		mvFile := f.do("o1", http.MethodPost, "/cloud-space/entries/"+string(v.FileID)+"/move",
			strings.NewReader(`{"dest_path":"Uploads/MyChat/renamed.txt"}`), "application/json")
		if mvFile.Code != http.StatusOK {
			t.Fatalf("move entry = %d %s", mvFile.Code, mvFile.Body.String())
		}
		// Move folder O(N) metadata -> marks session folder user_moved=true.
		folderID := base64.RawURLEncoding.EncodeToString([]byte("u/o1/Uploads/MyChat/"))
		mvFolder := f.do("o1", http.MethodPost, "/cloud-space/folders/"+folderID+"/move",
			strings.NewReader(`{"dest_path":"Archive/Chat1"}`), "application/json")
		if mvFolder.Code != http.StatusOK {
			t.Fatalf("move folder = %d %s", mvFolder.Code, mvFolder.Body.String())
		}
		moved, err := f.space.StatByFileID(ctx, "o1", v.FileID)
		if err != nil || moved.Path.String() != "Archive/Chat1/renamed.txt" {
			t.Fatalf("moved entry = %+v, err=%v", moved, err)
		}
		var sf domain.SessionFolder
		if err := db.InTx(ctx, func(ctx context.Context, tx storepkg.Tx) error {
			var ok bool
			sf, ok, err = f.bind.Bind(ctx, tx).SessionFolder("o1", "t1")
			if !ok {
				t.Error("session folder missing after MoveTree")
			}
			return err
		}); err != nil {
			t.Fatal(err)
		}
		if sf.FolderPath.String() != "Archive/Chat1" || !sf.UserMoved {
			t.Fatalf("session folder after MoveTree = %+v, want Archive/Chat1 user_moved=true", sf)
		}
		// Active scoped model URL still works after both file and folder move!
		readRec := httptest.NewRecorder()
		modelSigned.ServeHTTP(readRec, httptest.NewRequest(http.MethodGet, modelURLParsed.RequestURI(), nil))
		if readRec.Code != http.StatusOK || readRec.Body.String() != "hello-world" {
			t.Fatalf("model read after move = %d %q", readRec.Code, readRec.Body.String())
		}

		// 3. Unified delete protection: attach a conversation ref to moved file.
		if err := db.InTx(ctx, func(ctx context.Context, tx storepkg.Tx) error {
			return f.bind.Bind(ctx, tx).InsertReferences([]domain.FileReference{{
				Owner: "o1", RefKind: domain.RefKindConvNode, RefID: "b1:n1:0",
				ObjectID: v.ObjectID, FileID: v.FileID, BranchID: "b1", NodeID: "n1", CreatedAt: f.clock.Now(),
			}})
		}); err != nil {
			t.Fatal(err)
		}
		// DELETE without force -> 409 + DeleteImpact.
		delNoForce := f.do("o1", http.MethodDelete, "/cloud-space/entries/"+string(v.FileID), nil, "")
		if delNoForce.Code != http.StatusConflict {
			t.Fatalf("delete without force = %d %s, want 409", delNoForce.Code, delNoForce.Body.String())
		}
		var impResp struct {
			Error  string              `json:"error"`
			Impact domain.DeleteImpact `json:"impact"`
		}
		if err := json.Unmarshal(delNoForce.Body.Bytes(), &impResp); err != nil {
			t.Fatal(err)
		}
		if impResp.Impact.TotalRefs != 1 || impResp.Impact.ImpactToken == "" {
			t.Fatalf("409 impact = %+v", impResp)
		}
		// DELETE with force=true & stale impact_token -> 409 + fresh impact.
		delStale := f.do("o1", http.MethodDelete, "/cloud-space/entries/"+string(v.FileID)+"?force=true&impact_token=stale-tok", nil, "")
		if delStale.Code != http.StatusConflict {
			t.Fatalf("delete stale token = %d %s, want 409", delStale.Code, delStale.Body.String())
		}
		// DELETE with force=true & fresh impact_token -> 204!
		delFresh := f.do("o1", http.MethodDelete,
			"/cloud-space/entries/"+string(v.FileID)+"?force=true&impact_token="+url.QueryEscape(impResp.Impact.ImpactToken), nil, "")
		if delFresh.Code != http.StatusNoContent {
			t.Fatalf("delete fresh token = %d %s, want 204", delFresh.Code, delFresh.Body.String())
		}
		// Previously issued scoped model URL now returns 410 Gone without echoing the token!
		goneRec := httptest.NewRecorder()
		modelSigned.ServeHTTP(goneRec, httptest.NewRequest(http.MethodGet, modelURLParsed.RequestURI(), nil))
		if goneRec.Code != http.StatusGone {
			t.Fatalf("revoked model URL = %d %s, want 410", goneRec.Code, goneRec.Body.String())
		}
		if tok := modelURLParsed.Query().Get("token"); tok != "" && strings.Contains(goneRec.Body.String(), tok) {
			t.Fatalf("error body leaked bearer token: %s", goneRec.Body.String())
		}
	})
}

// TestDeletedALiveSiblingBAcrossWarmCachesAndLegacyTokens verifies that when
// file A and sibling file B share the same physical object_id and fitCache is
// warm:
//  1. Deleting A revokes A's file_id-scoped raw AND fitted
//     /api/signed/model-attachment tokens (410 Gone), while B's scoped raw
//     (200 + ETag 304 + Range 206) and fitted (200) tokens remain live!
//  2. Legacy unscoped raw AND fitted /api/signed/model-attachment tokens
//     (including downgrade-minted unscoped tokens) are rejected BEFORE any
//     fitCache hit once A's reference on that object is revoked!
func TestDeletedALiveSiblingBAcrossWarmCachesAndLegacyTokens(t *testing.T) {
	t.Parallel()
	matrix.Run(t, []storepkg.Migrations{filesdata.Migrations()}, func(t *testing.T, db storepkg.DB) {
		f := newFixture(t, db, 10<<20, 10<<20)
		ctx := t.Context()

		modelCfg, err := f.cfg.WithModelURLs("https://app.example.com", kernel.NewSecret("0123456789abcdef0123456789abcdef"))
		if err != nil {
			t.Fatal(err)
		}
		keys := filesapp.NewKeys(db, f.bind, f.blobs, false, f.clock, modelCfg)
		space := filesapp.NewSpace(db, f.bind, f.blobs, f.clock, modelCfg, f.secret, 10*time.Minute)
		signed := fileshttp.SignedHandler(fileshttp.Config{
			Keys:  keys,
			Space: space,
			Clock: f.clock,
		})

		// Upload a PNG attachment and bind it as space file A, then copy O(1) to sibling B.
		pngBytes := testPNG(t, 64, 64)
		meta, err := keys.UploadDraft(ctx, filesapp.UploadRequest{
			Actor: domain.Actor{Owner: "o1"}, Filename: "photo.png", MediaType: "image/png", Data: pngBytes,
		}, "shared-img-1")
		if err != nil {
			t.Fatal(err)
		}
		pA, _ := domain.ParsePath("Uploads/A/photo.png")
		pB, _ := domain.ParsePath("Saved/B/photo.png")
		vA, err := space.CopyAttachment(ctx, "o1", meta.Key, pA, nil)
		if err != nil {
			t.Fatal(err)
		}
		vB, err := space.CopyEntry(ctx, "o1", pA, pB, nil)
		if err != nil {
			t.Fatal(err)
		}
		if vA.ObjectID != meta.ID || vB.ObjectID != meta.ID || vA.FileID == vB.FileID {
			t.Fatalf("expected shared object_id %s with distinct file_ids: A=%+v B=%+v", meta.ID, vA, vB)
		}
		// Attach conversation refs to A and B.
		if err := db.InTx(ctx, func(ctx context.Context, tx storepkg.Tx) error {
			return f.bind.Bind(ctx, tx).InsertReferences([]domain.FileReference{
				{Owner: "o1", RefKind: domain.RefKindConvNode, RefID: "bA:nA:0", ObjectID: meta.ID, FileID: vA.FileID, BranchID: "bA", NodeID: "nA", CreatedAt: f.clock.Now()},
				{Owner: "o1", RefKind: domain.RefKindConvNode, RefID: "bB:nB:0", ObjectID: meta.ID, FileID: vB.FileID, BranchID: "bB", NodeID: "nB", CreatedAt: f.clock.Now()},
			})
		}); err != nil {
			t.Fatal(err)
		}

		// Issue ALL 6 stateless /api/signed/model-attachment token varieties BEFORE deleting A:
		scopedRawA, err := keys.ModelReadURL(ctx, "o1", meta.Key, vA.FileID, false)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(scopedRawA, filesapp.ModelAttachmentPath+"?token=") {
			t.Fatalf("scopedRawA = %q, want %s", scopedRawA, filesapp.ModelAttachmentPath)
		}
		scopedRawB, err := keys.ModelReadURL(ctx, "o1", meta.Key, vB.FileID, false)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(scopedRawB, filesapp.ModelAttachmentPath+"?token=") {
			t.Fatalf("scopedRawB = %q, want %s", scopedRawB, filesapp.ModelAttachmentPath)
		}
		scopedFitA, err := keys.ModelReadURL(ctx, "o1", meta.Key, vA.FileID, true)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(scopedFitA, filesapp.ModelAttachmentPath+"?token=") {
			t.Fatalf("scopedFitA = %q, want %s", scopedFitA, filesapp.ModelAttachmentPath)
		}
		scopedFitB, err := keys.ModelReadURL(ctx, "o1", meta.Key, vB.FileID, true)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(scopedFitB, filesapp.ModelAttachmentPath+"?token=") {
			t.Fatalf("scopedFitB = %q, want %s", scopedFitB, filesapp.ModelAttachmentPath)
		}
		legacyRaw, err := keys.ModelURL(ctx, "o1", meta.Key)
		if err != nil {
			t.Fatal(err)
		}
		legacyFit, err := keys.ModelImageURL(ctx, "o1", meta.Key)
		if err != nil {
			t.Fatal(err)
		}

		fetch := func(rawURL string, hdrs ...[2]string) *httptest.ResponseRecorder {
			t.Helper()
			u, err := url.Parse(rawURL)
			if err != nil {
				t.Fatal(err)
			}
			req := httptest.NewRequest(http.MethodGet, u.RequestURI(), nil)
			for _, kv := range hdrs {
				req.Header.Set(kv[0], kv[1])
			}
			rec := httptest.NewRecorder()
			signed.ServeHTTP(rec, req)
			return rec
		}

		// Warm fitCache with scopedFitA, scopedFitB, and legacyFit BEFORE deleting A!
		for name, u := range map[string]string{
			"scopedFitA": scopedFitA,
			"scopedFitB": scopedFitB,
			"legacyFit":  legacyFit,
			"legacyRaw":  legacyRaw,
		} {
			if rec := fetch(u); rec.Code != http.StatusOK {
				t.Fatalf("warm %s = %d %s, want 200", name, rec.Code, rec.Body.String())
			}
		}

		// Force-delete A while sibling B stays live!
		impactA, err := space.DeleteImpact(ctx, "o1", pA, false)
		if err != nil {
			t.Fatal(err)
		}
		if err := space.DeleteEntryWithImpact(ctx, "o1", pA, "", true, impactA.ImpactToken, nil); err != nil {
			t.Fatal(err)
		}

		// A's scoped raw & fitted tokens MUST return 410 Gone (even with warm fitCache!).
		if rec := fetch(scopedRawA); rec.Code != http.StatusGone {
			t.Fatalf("scopedRawA after delete = %d, want 410", rec.Code)
		}
		if rec := fetch(scopedFitA); rec.Code != http.StatusGone {
			t.Fatalf("scopedFitA after delete (warm fitCache) = %d, want 410", rec.Code)
		}
		// Legacy unscoped raw AND fitted tokens MUST return 410 Gone BEFORE fitCache!
		if rec := fetch(legacyRaw); rec.Code != http.StatusGone {
			t.Fatalf("legacyRaw after A deleted = %d, want 410", rec.Code)
		}
		if rec := fetch(legacyFit); rec.Code != http.StatusGone {
			t.Fatalf("legacyFit after A deleted (warm fitCache) = %d, want 410", rec.Code)
		}

		// B's scoped raw & fitted tokens MUST stay 200 OK (with security headers, ETag 304, Range 206)!
		recB := fetch(scopedRawB)
		if recB.Code != http.StatusOK || !bytes.Equal(recB.Body.Bytes(), pngBytes) {
			t.Fatalf("scopedRawB = %d len=%d, want 200 len=%d", recB.Code, recB.Body.Len(), len(pngBytes))
		}
		if recB.Header().Get("Cache-Control") != "private, no-store" ||
			recB.Header().Get("Content-Security-Policy") != "sandbox; default-src 'none'" ||
			recB.Header().Get("X-Content-Type-Options") != "nosniff" {
			t.Fatalf("scopedRawB security headers = %v", recB.Header())
		}
		etag := recB.Header().Get("ETag")
		if etag == "" {
			t.Fatal("scopedRawB missing ETag")
		}
		if rec304 := fetch(scopedRawB, [2]string{"If-None-Match", etag}); rec304.Code != http.StatusNotModified {
			t.Fatalf("scopedRawB If-None-Match = %d, want 304", rec304.Code)
		}
		if rec206 := fetch(scopedRawB, [2]string{"Range", "bytes=0-7"}); rec206.Code != http.StatusPartialContent || !bytes.Equal(rec206.Body.Bytes(), pngBytes[:8]) {
			t.Fatalf("scopedRawB Range = %d len=%d, want 206 len=8", rec206.Code, rec206.Body.Len())
		}
		if recFitB := fetch(scopedFitB); recFitB.Code != http.StatusOK {
			t.Fatalf("scopedFitB after A deleted = %d, want 200", recFitB.Code)
		}
		// User download link for B must always be a short-lived presigned URL, never /api/signed/model-attachment.
		dlB, _, err := space.URL(ctx, "o1", pB)
		if err != nil {
			t.Fatal(err)
		}
		if !dlB.ExpiresAt.After(f.clock.Now()) || strings.Contains(dlB.URL, filesapp.ModelAttachmentPath) {
			t.Fatalf("Space.URL(B) = %+v, want short-lived presigned URL", dlB)
		}
	})
}

var _ = io.Discard
