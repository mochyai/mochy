package httpapi_test

import (
	"bytes"
	"crypto/md5"
	"encoding/hex"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	filesapp "github.com/mochyai/mochy/internal/files/app"
	filesdata "github.com/mochyai/mochy/internal/files/data"
	fileshttp "github.com/mochyai/mochy/internal/files/httpapi"
	storepkg "github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/storetest/matrix"
)

func md5Hex(s string) string {
	sum := md5.Sum([]byte(s))
	return hex.EncodeToString(sum[:])
}

type errReader struct{ err error }

func (e errReader) Read([]byte) (int, error) { return 0, e.err }

func TestCloudSpaceFoldersCreateAndDelete(t *testing.T) {
	t.Parallel()
	matrix.Run(t, []storepkg.Migrations{filesdata.Migrations()}, func(t *testing.T, db storepkg.DB) {
		f := newFixture(t, db, 1<<20, 1<<20)

		// Create empty folder -> 201.
		rec := f.doJSON("u1", http.MethodPost, "/cloud-space/folders", map[string]string{"path": "projects/demo"})
		if rec.Code != http.StatusCreated {
			t.Fatalf("create folder = %d %s", rec.Code, rec.Body.String())
		}
		folder := decodeJSON[cloudFileJSON](t, rec)
		if !folder.IsDir || folder.Path != "projects/demo/" || folder.Name != "demo" || folder.PreviewKind != "unsupported" {
			t.Fatalf("folder = %+v", folder)
		}

		// Bad JSON and empty/dot paths -> 400.
		if r := f.do("u1", http.MethodPost, "/cloud-space/folders", strings.NewReader("{"), "application/json"); r.Code != http.StatusBadRequest {
			t.Fatalf("bad folder json = %d, want 400", r.Code)
		}
		if r := f.doJSON("u1", http.MethodPost, "/cloud-space/folders", map[string]string{"path": "../.."}); r.Code != http.StatusBadRequest {
			t.Fatalf("dot folder = %d, want 400", r.Code)
		}

		// Upload a file inside the folder, then delete the whole tree.
		if r := f.doMultipart("u1", "/cloud-space/files", "projects/demo", "a.txt", "text/plain", []byte("hi")); r.Code != http.StatusCreated {
			t.Fatalf("upload inside folder = %d %s", r.Code, r.Body.String())
		}

		// Reject root folder delete (400), bad ID (400), foreign ID (403).
		if r := f.do("u1", http.MethodDelete, "/cloud-space/folders/"+encodeKeyID("u/u1/"), nil, ""); r.Code != http.StatusBadRequest {
			t.Fatalf("delete root = %d, want 400", r.Code)
		}
		if r := f.do("u1", http.MethodDelete, "/cloud-space/folders/@@@", nil, ""); r.Code != http.StatusBadRequest {
			t.Fatalf("delete bad folder id = %d, want 400", r.Code)
		}
		if r := f.do("u1", http.MethodDelete, "/cloud-space/folders/"+encodeKeyID("u/u2/projects/"), nil, ""); r.Code != http.StatusForbidden {
			t.Fatalf("delete foreign folder = %d, want 403", r.Code)
		}

		// Delete top folder removes nested files and sub-folders.
		topID := encodeKeyID("u/u1/projects/")
		if r := f.do("u1", http.MethodDelete, "/cloud-space/folders/"+topID, nil, ""); r.Code != http.StatusNoContent {
			t.Fatalf("delete folder = %d %s", r.Code, r.Body.String())
		}
		root := decodeJSON[cloudListJSON](t, f.do("u1", http.MethodGet, "/cloud-space/files", nil, ""))
		if len(root.Files) != 0 {
			t.Fatalf("after folder delete = %+v", root.Files)
		}

		// Unicode folders preserve Chinese characters, spaces, and punctuation.
		for _, tc := range []struct {
			reqPath  string
			wantName string
			wantPath string
		}{
			{"中文资料", "中文资料", "中文资料/"},
			{"Documents/项目 2026 (一)", "项目 2026 (一)", "Documents/项目 2026 (一)/"},
		} {
			r := f.doJSON("u1", http.MethodPost, "/cloud-space/folders", map[string]string{"path": tc.reqPath})
			if r.Code != http.StatusCreated {
				t.Fatalf("create unicode folder %q = %d %s", tc.reqPath, r.Code, r.Body.String())
			}
			got := decodeJSON[cloudFileJSON](t, r)
			if !got.IsDir || got.Name != tc.wantName || got.Path != tc.wantPath {
				t.Fatalf("unicode folder %q = %+v, want name=%q path=%q", tc.reqPath, got, tc.wantName, tc.wantPath)
			}
		}

		// Folders containing backslashes or consecutive dots inside a segment stay manageable
		// across delete-impact, move, and delete, while traversal and foreign IDs remain rejected.
		dotsRec := f.doJSON("u1", http.MethodPost, "/cloud-space/folders", map[string]string{"path": "2026..."})
		if dotsRec.Code != http.StatusCreated {
			t.Fatalf("create 2026... folder = %d %s", dotsRec.Code, dotsRec.Body.String())
		}
		dotsFolder := decodeJSON[cloudFileJSON](t, dotsRec)
		bsRec := f.doJSON("u1", http.MethodPost, "/cloud-space/folders", map[string]string{"path": `资料\备份`})
		if bsRec.Code != http.StatusCreated {
			t.Fatalf("create backslash folder = %d %s", bsRec.Code, bsRec.Body.String())
		}
		bsFolder := decodeJSON[cloudFileJSON](t, bsRec)

		if r := f.do("u1", http.MethodGet, "/cloud-space/folders/"+dotsFolder.ID+"/delete-impact", nil, ""); r.Code != http.StatusOK {
			t.Fatalf("delete-impact 2026... = %d %s", r.Code, r.Body.String())
		}
		if r := f.doJSON("u1", http.MethodPost, "/cloud-space/folders/"+dotsFolder.ID+"/move", map[string]string{"dest_path": "2026...归档"}); r.Code != http.StatusOK {
			t.Fatalf("move 2026... = %d %s", r.Code, r.Body.String())
		}
		if r := f.do("u1", http.MethodDelete, "/cloud-space/folders/"+encodeKeyID("u/u1/2026...归档/"), nil, ""); r.Code != http.StatusNoContent {
			t.Fatalf("delete moved 2026...归档 = %d %s", r.Code, r.Body.String())
		}
		if r := f.do("u1", http.MethodDelete, "/cloud-space/folders/"+bsFolder.ID, nil, ""); r.Code != http.StatusNoContent {
			t.Fatalf("delete backslash folder = %d %s", r.Code, r.Body.String())
		}
		if r := f.do("u1", http.MethodDelete, "/cloud-space/folders/"+encodeKeyID("u/u1/../evil/"), nil, ""); r.Code != http.StatusBadRequest {
			t.Fatalf("traversal folder id = %d, want 400", r.Code)
		}
		if r := f.do("u1", http.MethodDelete, "/cloud-space/folders/"+encodeKeyID("u/u2/2026.../"), nil, ""); r.Code != http.StatusForbidden {
			t.Fatalf("foreign folder id = %d, want 403", r.Code)
		}

		// Leading/trailing spaces in folder segments are preserved while blank paths
		// or blank segments are rejected with 400 invalid_path.
		leadRec := f.doJSON("u1", http.MethodPost, "/cloud-space/folders", map[string]string{"path": " 资料"})
		if leadRec.Code != http.StatusCreated {
			t.Fatalf("create leading-space folder = %d %s", leadRec.Code, leadRec.Body.String())
		}
		leadFolder := decodeJSON[cloudFileJSON](t, leadRec)
		if leadFolder.Path != " 资料/" || leadFolder.Name != " 资料" {
			t.Fatalf("leading-space folder = %+v", leadFolder)
		}
		childRec := f.doJSON("u1", http.MethodPost, "/cloud-space/folders", map[string]string{"path": " 资料/子目录"})
		if childRec.Code != http.StatusCreated {
			t.Fatalf("create child under leading-space folder = %d %s", childRec.Code, childRec.Body.String())
		}
		childFolder := decodeJSON[cloudFileJSON](t, childRec)
		if childFolder.Path != " 资料/子目录/" || childFolder.Name != "子目录" {
			t.Fatalf("child under leading-space folder = %+v", childFolder)
		}
		for _, blank := range []string{"   ", " 资料/   ", "/   /"} {
			r := f.doJSON("u1", http.MethodPost, "/cloud-space/folders", map[string]string{"path": blank})
			errBody := decodeJSON[map[string]string](t, r)
			if r.Code != http.StatusBadRequest || errBody["error"] != "invalid_path" {
				t.Fatalf("blank folder %q = %d %v, want 400 invalid_path", blank, r.Code, errBody)
			}
		}

		// Creating a folder under a protected prefix -> 403 protected_prefix.
		protFixture, _ := newDirectFixture(t, db, 1<<20, 1<<20, false)
		protRec := protFixture.doJSON("u1", http.MethodPost, "/cloud-space/folders", map[string]string{"path": ".memory/secret"})
		protErr := decodeJSON[map[string]string](t, protRec)
		if protRec.Code != http.StatusForbidden || protErr["error"] != "protected_prefix" {
			t.Fatalf("protected folder = %d %v, want 403 protected_prefix", protRec.Code, protErr)
		}
	})
}

func TestCloudSpaceUploadPlanAndSignedPut(t *testing.T) {
	t.Parallel()
	matrix.Run(t, []storepkg.Migrations{filesdata.Migrations()}, func(t *testing.T, db storepkg.DB) {
		const limit int64 = 16
		f := newFixture(t, db, limit, limit)

		planBody := map[string]any{
			"path": "up",
			"files": []map[string]any{
				{"rel": "a/one.txt", "size": 3, "md5": md5Hex("one"), "content_type": "text/plain"},
				{"rel": "../evil", "size": 1},
				{"rel": "bad-md5.txt", "size": 1, "md5": "xyz"},
				{"rel": "too-big.txt", "size": limit + 1},
				{"rel": strings.Repeat("a", 250) + "/" + strings.Repeat("b", 250) + "/" + strings.Repeat("c", 250) + "/" + strings.Repeat("d", 250) + "/" + strings.Repeat("e", 15), "size": 1},
			},
		}
		rec := f.doJSON("u1", http.MethodPost, "/cloud-space/upload-plan", planBody)
		if rec.Code != http.StatusOK {
			t.Fatalf("upload-plan = %d %s", rec.Code, rec.Body.String())
		}
		plan := decodeJSON[struct {
			Files []struct {
				Rel         string `json:"rel"`
				Status      string `json:"status"`
				S3Key       string `json:"s3_key"`
				UploadURL   string `json:"upload_url"`
				ContentType string `json:"content_type"`
				Error       string `json:"error"`
			} `json:"files"`
			ExpiresIn int `json:"expires_in"`
		}](t, rec)
		if plan.ExpiresIn != 600 || len(plan.Files) != 5 {
			t.Fatalf("plan = %+v", plan)
		}
		one := plan.Files[0]
		if one.Status != "upload" || one.ContentType != "text/plain" || one.S3Key != "u/u1/up/a/one.txt" ||
			!strings.HasPrefix(one.UploadURL, fileshttp.PutPath) {
			t.Fatalf("item[0] = %+v", one)
		}
		if plan.Files[1].Status != "rejected" || plan.Files[1].Error != "invalid path" ||
			plan.Files[2].Error != "md5 must be 32 hex characters" ||
			!strings.Contains(plan.Files[3].Error, "file too large") ||
			plan.Files[4].Error != "path too long" {
			t.Fatalf("rejections = %+v", plan.Files[1:])
		}

		putSigned := func(h http.Handler, url, ct string, body io.Reader) *httptest.ResponseRecorder {
			req := httptest.NewRequest(http.MethodPut, url, body)
			if ct != "" {
				req.Header.Set("Content-Type", ct)
			}
			r := httptest.NewRecorder()
			h.ServeHTTP(r, req)
			return r
		}

		// Wrong Content-Type -> 403; forged grant -> 403; oversized body -> 413; incomplete body -> 400.
		if r := putSigned(f.signed, one.UploadURL, "image/png", strings.NewReader("one")); r.Code != http.StatusForbidden {
			t.Fatalf("wrong content-type = %d, want 403", r.Code)
		}
		if r := putSigned(f.signed, one.UploadURL+"x", "text/plain", strings.NewReader("one")); r.Code != http.StatusForbidden {
			t.Fatalf("forged grant = %d, want 403", r.Code)
		}
		if r := putSigned(f.signed, one.UploadURL, "text/plain", bytes.NewReader(bytes.Repeat([]byte("z"), int(limit)+1))); r.Code != http.StatusRequestEntityTooLarge {
			t.Fatalf("oversized signed PUT = %d, want 413", r.Code)
		}
		if r := putSigned(f.signed, one.UploadURL, "text/plain", errReader{err: io.ErrUnexpectedEOF}); r.Code != http.StatusBadRequest {
			t.Fatalf("incomplete signed PUT = %d, want 400", r.Code)
		}

		// Shared HMAC key across a separate Space instance (multi-instance / compat parity).
		peerSpace := filesapp.NewSpace(f.db, f.bind, f.blobs, f.clock, f.cfg, f.secret, 10*time.Minute)
		peerSigned := fileshttp.SignedHandler(fileshttp.Config{
			Space:       peerSpace,
			UploadLimit: limit,
			Clock:       f.clock,
			Log:         slog.New(slog.NewTextHandler(io.Discard, nil)),
		})
		if r := putSigned(peerSigned, one.UploadURL, "text/plain", strings.NewReader("one")); r.Code != http.StatusOK {
			t.Fatalf("valid signed PUT on peer = %d %s", r.Code, r.Body.String())
		}

		// File now appears in Cloud Space and replanning reports unchanged.
		listed := decodeJSON[cloudListJSON](t, f.do("u1", http.MethodGet, "/cloud-space/files?path=up/a", nil, ""))
		if got := pathsOf(listed); !slices.Equal(got, []string{"up/a/one.txt"}) {
			t.Fatalf("after signed PUT = %v", got)
		}
		replanRec := f.doJSON("u1", http.MethodPost, "/cloud-space/upload-plan", map[string]any{
			"path":  "up",
			"files": []map[string]any{{"rel": "a/one.txt", "size": 3, "md5": md5Hex("one"), "content_type": "text/plain"}},
		})
		replan := decodeJSON[struct {
			Files []struct {
				Status    string `json:"status"`
				UploadURL string `json:"upload_url"`
			} `json:"files"`
		}](t, replanRec)
		if replan.Files[0].Status != "unchanged" || replan.Files[0].UploadURL != "" {
			t.Fatalf("replan = %+v", replan)
		}

		// Expired grant -> 403.
		f.clock.AdvanceTo(f.clock.Now().Add(11 * time.Minute))
		if r := putSigned(f.signed, one.UploadURL, "text/plain", strings.NewReader("one")); r.Code != http.StatusForbidden {
			t.Fatalf("expired grant = %d, want 403", r.Code)
		}

		// Plan request bounds: 0 items, >1000 items, bad base path, >2 MiB body -> 400.
		if r := f.doJSON("u1", http.MethodPost, "/cloud-space/upload-plan", map[string]any{"files": []any{}}); r.Code != http.StatusBadRequest {
			t.Fatalf("empty plan = %d, want 400", r.Code)
		}
		if r := f.doJSON("u1", http.MethodPost, "/cloud-space/upload-plan", map[string]any{"path": "../x", "files": []map[string]any{{"rel": "a", "size": 1}}}); r.Code != http.StatusBadRequest {
			t.Fatalf("bad base path = %d, want 400", r.Code)
		}
		many := make([]map[string]any, 1001)
		for i := range many {
			many[i] = map[string]any{"rel": "f", "size": 1}
		}
		if r := f.doJSON("u1", http.MethodPost, "/cloud-space/upload-plan", map[string]any{"files": many}); r.Code != http.StatusBadRequest {
			t.Fatalf("1001 items = %d, want 400", r.Code)
		}
		hugeJSON := `{"path":"` + strings.Repeat("a", 2<<20) + `","files":[{"rel":"a","size":1}]}`
		if r := f.do("u1", http.MethodPost, "/cloud-space/upload-plan", strings.NewReader(hugeJSON), "application/json"); r.Code != http.StatusBadRequest {
			t.Fatalf("2MiB+ body = %d, want 400", r.Code)
		}
	})
}
