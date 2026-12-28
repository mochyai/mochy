package httpapi_test

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	filesdata "github.com/mochyai/mochy/internal/files/data"
	fileshttp "github.com/mochyai/mochy/internal/files/httpapi"
	"github.com/mochyai/mochy/internal/identity"
	"github.com/mochyai/mochy/internal/kernel"
	storepkg "github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/storetest/matrix"
)

func sha256Hex(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

func TestPresignUnmeasuredAndMeasuredBranches(t *testing.T) {
	t.Parallel()
	matrix.Run(t, []storepkg.Migrations{filesdata.Migrations()}, func(t *testing.T, db storepkg.DB) {
		f := newFixture(t, db, 1024, 1024)

		// Unmeasured staged upload (size==nil && sha256=="" && Space!=nil):
		// client PUTs bytes to localfs without auth, then download-url auto-commits.
		rec := f.doJSON("u1", http.MethodPost, "/files/presign-upload", map[string]any{
			"filename":     "../photo 1.png",
			"content_type": "image/png",
			"path":         "images/uploaded",
		})
		if rec.Code != http.StatusOK {
			t.Fatalf("unmeasured presign = %d %s", rec.Code, rec.Body.String())
		}
		pre := decodeJSON[struct {
			UploadURL string            `json:"upload_url"`
			S3Key     string            `json:"s3_key"`
			ExpiresIn int               `json:"expires_in"`
			Headers   map[string]string `json:"headers"`
		}](t, rec)
		if !strings.HasPrefix(pre.UploadURL, "/api/blob/") || pre.S3Key != "u/u1/images/uploaded/photo_1.png" || pre.ExpiresIn <= 0 {
			t.Fatalf("unexpected presign response: %+v", pre)
		}
		pngBytes := []byte("\x89PNG\r\n\x1a\nstaged-image")
		putReq := httptest.NewRequest(http.MethodPut, pre.UploadURL, bytes.NewReader(pngBytes))
		putReq.Header.Set("Content-Type", "image/png")
		putRec := httptest.NewRecorder()
		f.blobH.ServeHTTP(putRec, putReq)
		if putRec.Code != http.StatusOK && putRec.Code != http.StatusCreated {
			t.Fatalf("staged PUT = %d %s", putRec.Code, putRec.Body.String())
		}
		dlRec := f.do("u1", http.MethodGet, "/files/download-url?s3_key="+pre.S3Key, nil, "")
		if dlRec.Code != http.StatusOK {
			t.Fatalf("download-url after staged PUT = %d %s", dlRec.Code, dlRec.Body.String())
		}
		dl := decodeJSON[struct {
			URL       string `json:"url"`
			ExpiresIn int    `json:"expires_in"`
		}](t, dlRec)
		if !strings.HasPrefix(dl.URL, "/api/blob/") || dl.ExpiresIn <= 0 {
			t.Fatalf("download-url = %+v", dl)
		}

		// Measured upload (with size + sha256) uses Keys.Presign and returns signed headers.
		payload := []byte("measured-body")
		rec = f.doJSON("u1", http.MethodPost, "/files/presign-upload", map[string]any{
			"filename": "report.txt",
			"size":     len(payload),
			"sha256":   sha256Hex(payload),
		})
		if rec.Code != http.StatusOK {
			t.Fatalf("measured presign = %d %s", rec.Code, rec.Body.String())
		}
		mpre := decodeJSON[struct {
			UploadURL string            `json:"upload_url"`
			S3Key     string            `json:"s3_key"`
			ExpiresIn int               `json:"expires_in"`
			Headers   map[string]string `json:"headers"`
		}](t, rec)
		if !strings.HasPrefix(mpre.UploadURL, "/api/blob/") || mpre.Headers["Content-Type"] != "application/octet-stream" {
			t.Fatalf("measured presign = %+v", mpre)
		}

		// Validation & size errors.
		cases := []struct {
			name, body string
			status     int
			code       string
		}{
			{"bad json", `{`, http.StatusBadRequest, "invalid_input"},
			{"missing filename", `{"content_type":"text/plain"}`, http.StatusBadRequest, "invalid_input"},
			{"missing size", `{"filename":"a.txt","sha256":"` + sha256Hex(payload) + `"}`, http.StatusBadRequest, "invalid_input"},
			{"bad sha", `{"filename":"a.txt","size":4,"sha256":"nothex"}`, http.StatusBadRequest, "invalid_input"},
			{"too large", fmt.Sprintf(`{"filename":"a.txt","size":1025,"sha256":"%s"}`, sha256Hex(payload)), http.StatusRequestEntityTooLarge, "file_too_large"},
			{"negative size", fmt.Sprintf(`{"filename":"a.txt","size":-1,"sha256":"%s"}`, sha256Hex(payload)), http.StatusBadRequest, "invalid_input"},
		}
		for _, tc := range cases {
			r := f.do("u1", http.MethodPost, "/files/presign-upload", strings.NewReader(tc.body), "application/json")
			out := decodeJSON[map[string]string](t, r)
			if r.Code != tc.status || out["error"] != tc.code || out["message"] == "" {
				t.Errorf("%s: got %d %v, want %d %s", tc.name, r.Code, out, tc.status, tc.code)
			}
		}

		// When Space is nil, omitting size/sha256 still mints an unmeasured staged PUT via Keys.
		keysOnly := http.NewServeMux()
		fileshttp.Register(keysOnly, fileshttp.Config{
			Keys:  f.keys,
			Clock: f.clock,
			Log:   slog.New(slog.NewTextHandler(io.Discard, nil)),
		})
		req := httptest.NewRequest(http.MethodPost, "/files/presign-upload", strings.NewReader(`{"filename":"a.png"}`))
		req = req.WithContext(identity.WithPrincipal(req.Context(), kernel.Principal{Owner: "u1"}))
		rec = httptest.NewRecorder()
		keysOnly.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("keys-only unmeasured presign = %d %s, want 200", rec.Code, rec.Body.String())
		}
	})
}

func TestAttachmentUploadDualWritesCloudSpaceAndEnforcesLimits(t *testing.T) {
	t.Parallel()
	matrix.Run(t, []storepkg.Migrations{filesdata.Migrations()}, func(t *testing.T, db storepkg.DB) {
		const limit int64 = 1000
		f := newFixture(t, db, limit, limit)

		// Dual-write: a chat image uploaded via /files/upload is also visible in Cloud Space.
		png := []byte("\x89PNG\r\n\x1a\nchat-image-bytes")
		rec := f.doMultipart("u1", "/files/upload", "images/uploaded", "chat 1.png", "image/png", png)
		if rec.Code != http.StatusOK {
			t.Fatalf("upload = %d %s", rec.Code, rec.Body.String())
		}
		up := decodeJSON[struct {
			S3Key string `json:"s3_key"`
			Meta  struct {
				Name        string `json:"name"`
				Size        int64  `json:"size"`
				ContentType string `json:"content_type"`
			} `json:"meta"`
		}](t, rec)
		if up.S3Key != "u/u1/images/uploaded/chat_1.png" || up.Meta.Name != "chat_1.png" || up.Meta.Size != int64(len(png)) || up.Meta.ContentType != "image/png" {
			t.Fatalf("upload response = %+v", up)
		}

		listRec := f.do("u1", http.MethodGet, "/cloud-space/files?path=images/uploaded", nil, "")
		if listRec.Code != http.StatusOK {
			t.Fatalf("cloud-space list = %d %s", listRec.Code, listRec.Body.String())
		}
		list := decodeJSON[struct {
			Files []struct {
				Path        string `json:"path"`
				Size        int64  `json:"size"`
				PreviewKind string `json:"preview_kind"`
			} `json:"files"`
		}](t, listRec)
		if len(list.Files) != 1 || list.Files[0].Path != "images/uploaded/chat_1.png" || list.Files[0].Size != int64(len(png)) || list.Files[0].PreviewKind != "image" {
			t.Fatalf("cloud space missing uploaded chat image: %+v", list.Files)
		}

		// Blank-after-clean filename falls back to "uploaded_file", and omitted part Content-Type is sniffed.
		rec = f.doMultipart("u1", "/files/upload", "", "__", "", []byte("plain text"))
		if rec.Code != http.StatusOK {
			t.Fatalf("fallback name upload = %d %s", rec.Code, rec.Body.String())
		}
		fb := decodeJSON[struct {
			S3Key string `json:"s3_key"`
			Meta  struct {
				Name        string `json:"name"`
				ContentType string `json:"content_type"`
			} `json:"meta"`
		}](t, rec)
		if fb.S3Key != "u/u1/uploaded_file" || fb.Meta.Name != "uploaded_file" || !strings.HasPrefix(fb.Meta.ContentType, "text/plain") {
			t.Fatalf("fallback upload = %+v", fb)
		}

		// Exact limit succeeds even though multipart headers push raw body past limit.
		rec = f.doMultipart("u1", "/files/upload", "docs", "exact.txt", "text/plain", bytes.Repeat([]byte("a"), int(limit)))
		if rec.Code != http.StatusOK {
			t.Fatalf("exact limit upload = %d %s", rec.Code, rec.Body.String())
		}

		// One byte over limit -> 413 file_too_large naming configured limit.
		wantMsg := fmt.Sprintf("file too large: max %d bytes", limit)
		rec = f.doMultipart("u1", "/files/upload", "docs", "over.txt", "text/plain", bytes.Repeat([]byte("a"), int(limit)+1))
		out := decodeJSON[map[string]string](t, rec)
		if rec.Code != http.StatusRequestEntityTooLarge || out["error"] != "file_too_large" || out["message"] != wantMsg {
			t.Fatalf("over limit = %d %v, want 413 %q", rec.Code, out, wantMsg)
		}

		// Body exceeding limit + 64KiB headroom -> 413 via MaxBytesReader.
		rec = f.doMultipart("u1", "/files/upload", "docs", "huge.bin", "application/octet-stream", bytes.Repeat([]byte("b"), int(limit)+66<<10))
		out = decodeJSON[map[string]string](t, rec)
		if rec.Code != http.StatusRequestEntityTooLarge || out["error"] != "file_too_large" || out["message"] != wantMsg {
			t.Fatalf("huge upload = %d %v, want 413 %q", rec.Code, out, wantMsg)
		}

		// Missing multipart file -> 400 no_file.
		rec = f.do("u1", http.MethodPost, "/files/upload", strings.NewReader(""), "multipart/form-data; boundary=x")
		out = decodeJSON[map[string]string](t, rec)
		if rec.Code != http.StatusBadRequest || out["error"] != "no_file" || out["message"] == "" {
			t.Fatalf("bad multipart = %d %v", rec.Code, out)
		}
	})
}

func TestAttachmentDownloadURLAuthzAndValidation(t *testing.T) {
	t.Parallel()
	matrix.Run(t, []storepkg.Migrations{filesdata.Migrations()}, func(t *testing.T, db storepkg.DB) {
		f := newFixture(t, db, 1<<20, 1<<20)

		upRec := f.doMultipart("u1", "/files/upload", "notes", "hello world.txt", "text/plain", []byte("hello"))
		if upRec.Code != http.StatusOK {
			t.Fatalf("upload = %d %s", upRec.Code, upRec.Body.String())
		}
		key := decodeJSON[struct {
			S3Key string `json:"s3_key"`
		}](t, upRec).S3Key

		// Owner gets signed URL that serves bytes with filename disposition.
		rec := f.do("u1", http.MethodGet, "/files/download-url?s3_key="+key, nil, "")
		if rec.Code != http.StatusOK {
			t.Fatalf("owner download-url = %d %s", rec.Code, rec.Body.String())
		}
		dl := decodeJSON[struct {
			URL       string `json:"url"`
			ExpiresIn int    `json:"expires_in"`
		}](t, rec)
		if !strings.HasPrefix(dl.URL, "/api/blob/") || dl.ExpiresIn <= 0 {
			t.Fatalf("download-url = %+v", dl)
		}
		getRec := httptest.NewRecorder()
		f.blobH.ServeHTTP(getRec, httptest.NewRequest(http.MethodGet, dl.URL, nil))
		if getRec.Code != http.StatusOK || getRec.Body.String() != "hello" {
			t.Fatalf("blob GET = %d %q", getRec.Code, getRec.Body.String())
		}

		// Foreign owner -> 403; unsafe/missing keys -> 400.
		cases := []struct {
			name   string
			owner  kernel.OwnerID
			query  string
			status int
			code   string
		}{
			{"foreign owner", "u2", key, http.StatusForbidden, "forbidden"},
			{"traversal", "u1", "u/u1/../secret", http.StatusBadRequest, "invalid_input"},
			{"leading slash", "u1", "/u/u1/x", http.StatusBadRequest, "invalid_input"},
			{"missing", "u1", "", http.StatusBadRequest, "invalid_input"},
		}
		for _, tc := range cases {
			r := f.do(tc.owner, http.MethodGet, "/files/download-url?s3_key="+tc.query, nil, "")
			out := decodeJSON[map[string]string](t, r)
			if r.Code != tc.status || out["error"] != tc.code || out["message"] == "" {
				t.Errorf("%s: got %d %v, want %d %s", tc.name, r.Code, out, tc.status, tc.code)
			}
		}
	})
}

func TestMeasuredPresignAndIdempotentUploadPreserveUnicodeName(t *testing.T) {
	t.Parallel()
	matrix.Run(t, []storepkg.Migrations{filesdata.Migrations()}, func(t *testing.T, db storepkg.DB) {
		f := newFixture(t, db, 1<<20, 1<<20)

		// 1. Measured presign + PUT + commit preserves Chinese filename in object metadata.
		pdfBody := []byte("%PDF-1.7\n财务数据")
		preRec := f.doJSON("u1", http.MethodPost, "/files/presign-upload", map[string]any{
			"filename":     "财务报告 (2026).pdf",
			"content_type": "application/pdf",
			"size":         len(pdfBody),
			"sha256":       sha256Hex(pdfBody),
			"idem_key":     "idem-zh-presign-1",
		})
		if preRec.Code != http.StatusOK {
			t.Fatalf("measured presign = %d %s", preRec.Code, preRec.Body.String())
		}
		pre := decodeJSON[struct {
			UploadURL string            `json:"upload_url"`
			ObjectID  string            `json:"object_id"`
			Headers   map[string]string `json:"headers"`
		}](t, preRec)
		putReq := httptest.NewRequest(http.MethodPut, pre.UploadURL, bytes.NewReader(pdfBody))
		for k, v := range pre.Headers {
			putReq.Header.Set(k, v)
		}
		putRec := httptest.NewRecorder()
		f.blobH.ServeHTTP(putRec, putReq)
		if putRec.Code != http.StatusOK && putRec.Code != http.StatusCreated {
			t.Fatalf("measured PUT = %d %s", putRec.Code, putRec.Body.String())
		}
		commitRec := f.doJSON("u1", http.MethodPost, "/files/commit", map[string]string{"object_id": pre.ObjectID})
		if commitRec.Code != http.StatusOK {
			t.Fatalf("commit = %d %s", commitRec.Code, commitRec.Body.String())
		}
		committed := decodeJSON[struct {
			Name string `json:"name"`
			Meta struct {
				Name string `json:"name"`
			} `json:"meta"`
		}](t, commitRec)
		if committed.Name != "财务报告 (2026).pdf" || committed.Meta.Name != "财务报告 (2026).pdf" {
			t.Fatalf("committed = %+v, want 财务报告 (2026).pdf", committed)
		}

		// 2. Idempotent /files/upload draft relay also preserves Chinese filename.
		upRec := f.doMultipartFields("u1", "/files/upload", map[string]string{
			"idem_key": "idem-zh-relay-1",
		}, "会议纪要.md", "text/markdown", []byte("# 会议纪要"))
		if upRec.Code != http.StatusOK {
			t.Fatalf("idempotent upload = %d %s", upRec.Code, upRec.Body.String())
		}
		up := decodeJSON[struct {
			Name string `json:"name"`
			Meta struct {
				Name string `json:"name"`
			} `json:"meta"`
		}](t, upRec)
		if up.Name != "会议纪要.md" || up.Meta.Name != "会议纪要.md" {
			t.Fatalf("idempotent upload = %+v, want 会议纪要.md", up)
		}
	})
}
