package httpapi_test

import (
	"bytes"
	"io"
	"log/slog"
	"mime"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/textproto"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/mochyai/mochy/internal/blob/localfs"
	filesapp "github.com/mochyai/mochy/internal/files/app"
	filesdata "github.com/mochyai/mochy/internal/files/data"
	"github.com/mochyai/mochy/internal/files/domain"
	fileshttp "github.com/mochyai/mochy/internal/files/httpapi"
	"github.com/mochyai/mochy/internal/identity"
	"github.com/mochyai/mochy/internal/kernel"
	storepkg "github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/storetest"
	"github.com/mochyai/mochy/internal/store/storetest/matrix"
	"github.com/mochyai/mochy/internal/testkit/logicalclock"
)

type cloudFileJSON struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Path        string `json:"path"`
	IsDir       bool   `json:"is_dir"`
	Size        int64  `json:"size"`
	ContentType string `json:"content_type"`
	CreatedAt   string `json:"created_at"`
	PreviewKind string `json:"preview_kind"`
	Previewable bool   `json:"previewable"`
}

type cloudListJSON struct {
	Files       []cloudFileJSON `json:"files"`
	Total       int             `json:"total"`
	Limit       int             `json:"limit"`
	Offset      int             `json:"offset"`
	CurrentPath string          `json:"current_path"`
}

func pathsOf(l cloudListJSON) []string {
	out := make([]string, 0, len(l.Files))
	for _, item := range l.Files {
		out = append(out, item.Path)
	}
	return out
}

func TestCloudSpaceBrowseSearchUploadDeleteAndDownloadURL(t *testing.T) {
	t.Parallel()
	matrix.Run(t, []storepkg.Migrations{filesdata.Migrations()}, func(t *testing.T, db storepkg.DB) {
		f := newFixture(t, db, 1<<20, 1<<20)

		// Fresh root listing seeds the 4 Unix-home default folders once per owner.
		seededRec := f.do("u1", http.MethodGet, "/cloud-space/files", nil, "")
		if seededRec.Code != http.StatusOK {
			t.Fatalf("seeded root = %d %s", seededRec.Code, seededRec.Body.String())
		}
		seededRoot := decodeJSON[cloudListJSON](t, seededRec)
		if got, want := pathsOf(seededRoot), []string{"Documents/", "Downloads/", "Pictures/", "Projects/"}; !slices.Equal(got, want) {
			t.Fatalf("fresh root = %v, want %v", got, want)
		}
		// Deleting the seeded folders keeps them deleted on subsequent root listings;
		// empty root serializes files as [] (non-null).
		for _, item := range seededRoot.Files {
			if rec := f.do("u1", http.MethodDelete, "/cloud-space/folders/"+item.ID, nil, ""); rec.Code != http.StatusNoContent {
				t.Fatalf("delete seeded folder %s = %d %s", item.Path, rec.Code, rec.Body.String())
			}
		}
		emptyRec := f.do("u1", http.MethodGet, "/cloud-space/files", nil, "")
		if emptyRec.Code != http.StatusOK || !strings.Contains(emptyRec.Body.String(), `"files":[]`) {
			t.Fatalf("empty list after deleting seeded folders = %d %s", emptyRec.Code, emptyRec.Body.String())
		}

		// Upload older file, advance clock, upload newer file, plus nested folder & Unicode path.
		start := f.clock.Now()
		oldRec := f.doMultipart("u1", "/cloud-space/files", "", "older.txt", "text/plain", []byte("old"))
		if oldRec.Code != http.StatusCreated {
			t.Fatalf("upload older = %d %s", oldRec.Code, oldRec.Body.String())
		}
		oldFile := decodeJSON[cloudFileJSON](t, oldRec)
		if oldFile.CreatedAt != start.Format(time.RFC3339) || oldFile.PreviewKind != "text" || !oldFile.Previewable {
			t.Fatalf("older file = %+v", oldFile)
		}

		f.clock.AdvanceTo(start.Add(10 * time.Second))
		newRec := f.doMultipart("u1", "/cloud-space/files", "", "newer.md", "text/markdown", []byte("# hi"))
		if newRec.Code != http.StatusCreated {
			t.Fatalf("upload newer = %d %s", newRec.Code, newRec.Body.String())
		}
		newFile := decodeJSON[cloudFileJSON](t, newRec)
		if newFile.CreatedAt != start.Add(10*time.Second).Format(time.RFC3339) || newFile.PreviewKind != "markdown" {
			t.Fatalf("newer file = %+v", newFile)
		}

		// Direct Space.Put with Unicode + space folder name verifies browsePath keeps it verbatim.
		uniPath, err := domain.ParsePath("中文 目录/说明.txt")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := f.space.Put(t.Context(), "u1", uniPath, []byte("你好"), "text/plain", nil); err != nil {
			t.Fatal(err)
		}

		// Root listing: folders first, then files ordered newest first (Modified DESC).
		root := decodeJSON[cloudListJSON](t, f.do("u1", http.MethodGet, "/cloud-space/files", nil, ""))
		if got, want := pathsOf(root), []string{"中文 目录/", "newer.md", "older.txt"}; !slices.Equal(got, want) || root.Total != 3 || root.Limit != 20 {
			t.Fatalf("root = %v (%+v), want %v", got, root, want)
		}

		// Unicode directory browse preserves current_path verbatim.
		uniList := decodeJSON[cloudListJSON](t, f.do("u1", http.MethodGet, "/cloud-space/files?path="+url.QueryEscape("中文 目录"), nil, ""))
		if got := pathsOf(uniList); !slices.Equal(got, []string{"中文 目录/说明.txt"}) || uniList.CurrentPath != "中文 目录" {
			t.Fatalf("unicode browse = %+v", uniList)
		}

		// Case-insensitive search and pagination.
		qList := decodeJSON[cloudListJSON](t, f.do("u1", http.MethodGet, "/cloud-space/files?q=NEWER", nil, ""))
		if got := pathsOf(qList); !slices.Equal(got, []string{"newer.md"}) {
			t.Fatalf("search = %v", got)
		}
		page := decodeJSON[cloudListJSON](t, f.do("u1", http.MethodGet, "/cloud-space/files?limit=1&offset=1", nil, ""))
		if got := pathsOf(page); !slices.Equal(got, []string{"newer.md"}) || page.Total != 3 || page.Limit != 1 || page.Offset != 1 {
			t.Fatalf("page = %+v", page)
		}

		// Download URL includes Filename disposition on the signed blob URL.
		dlRec := f.do("u1", http.MethodGet, "/cloud-space/files/"+newFile.ID+"/download-url", nil, "")
		if dlRec.Code != http.StatusOK {
			t.Fatalf("download-url = %d %s", dlRec.Code, dlRec.Body.String())
		}
		dl := decodeJSON[struct {
			URL       string `json:"url"`
			ExpiresIn int    `json:"expires_in"`
		}](t, dlRec)
		blobRec := httptest.NewRecorder()
		f.blobH.ServeHTTP(blobRec, httptest.NewRequest(http.MethodGet, dl.URL, nil))
		if blobRec.Code != http.StatusOK || !strings.Contains(blobRec.Header().Get("Content-Disposition"), "newer.md") {
			t.Fatalf("signed download = %d %q", blobRec.Code, blobRec.Header().Get("Content-Disposition"))
		}

		// Delete errors: folder ID -> 400, bad base64 -> 400, foreign -> 403, missing -> 404.
		folderID := root.Files[0].ID
		foreignID := encodeKeyID("u/u2/secret.txt")
		if r := f.do("u1", http.MethodDelete, "/cloud-space/files/"+folderID, nil, ""); r.Code != http.StatusBadRequest {
			t.Fatalf("delete folder via file route = %d, want 400", r.Code)
		}
		if r := f.do("u1", http.MethodDelete, "/cloud-space/files/@@@", nil, ""); r.Code != http.StatusBadRequest {
			t.Fatalf("delete bad id = %d, want 400", r.Code)
		}
		if r := f.do("u1", http.MethodDelete, "/cloud-space/files/"+foreignID, nil, ""); r.Code != http.StatusForbidden {
			t.Fatalf("delete foreign = %d, want 403", r.Code)
		}
		if r := f.do("u1", http.MethodDelete, "/cloud-space/files/"+oldFile.ID, nil, ""); r.Code != http.StatusNoContent {
			t.Fatalf("delete file = %d, want 204", r.Code)
		}
		if r := f.do("u1", http.MethodDelete, "/cloud-space/files/"+oldFile.ID, nil, ""); r.Code != http.StatusNotFound {
			t.Fatalf("delete missing = %d, want 404", r.Code)
		}
		if r := f.do("u1", http.MethodGet, "/cloud-space/files/"+oldFile.ID+"/download-url", nil, ""); r.Code != http.StatusNotFound {
			t.Fatalf("download-url missing = %d, want 404", r.Code)
		}
	})
}

func TestCloudSpaceFileContentRangesSniffingAndTokenChange(t *testing.T) {
	t.Parallel()
	matrix.Run(t, []storepkg.Migrations{filesdata.Migrations()}, func(t *testing.T, db storepkg.DB) {
		f := newFixture(t, db, 4<<20, 4<<20)

		md := decodeJSON[cloudFileJSON](t, f.doMultipart("u1", "/cloud-space/files", "docs", "README.md", "text/markdown", []byte("# hello world")))
		svg := decodeJSON[cloudFileJSON](t, f.doMultipart("u1", "/cloud-space/files", "", "icon.svg", "image/svg+xml", []byte("<svg><script/></svg>")))
		bin := decodeJSON[cloudFileJSON](t, f.doMultipart("u1", "/cloud-space/files", "", "blob.bin", "application/octet-stream", []byte{0, 1, 2, 3}))
		empty := decodeJSON[cloudFileJSON](t, f.doMultipart("u1", "/cloud-space/files", "", "empty.txt", "text/plain", nil))

		getContent := func(owner kernel.OwnerID, id, query, rng string) *httptest.ResponseRecorder {
			req := httptest.NewRequest(http.MethodGet, "/cloud-space/files/"+id+"/content"+query, nil)
			if rng != "" {
				req.Header.Set("Range", rng)
			}
			req = req.WithContext(identity.WithPrincipal(req.Context(), kernel.Principal{Owner: owner}))
			rec := httptest.NewRecorder()
			f.h.ServeHTTP(rec, req)
			return rec
		}

		// Partial byte range -> 206 + Content-Range + security headers.
		rec := getContent("u1", md.ID, "", "bytes=2-6")
		if rec.Code != http.StatusPartialContent || rec.Body.String() != "hello" ||
			rec.Header().Get("Content-Range") != "bytes 2-6/13" ||
			!strings.HasPrefix(rec.Header().Get("Content-Type"), "text/markdown") ||
			rec.Header().Get("Accept-Ranges") != "bytes" ||
			rec.Header().Get("Cache-Control") != "private, no-store" ||
			rec.Header().Get("X-Content-Type-Options") != "nosniff" ||
			!strings.HasPrefix(rec.Header().Get("Content-Disposition"), "inline") {
			t.Fatalf("range 206 = %d %q %v", rec.Code, rec.Body.String(), rec.Header())
		}

		// Out-of-bounds / multi-range -> 416 range_not_satisfiable with Content-Range bytes */<size>.
		rec = getContent("u1", md.ID, "", "bytes=99-")
		errBody := decodeJSON[map[string]string](t, rec)
		if rec.Code != http.StatusRequestedRangeNotSatisfiable || errBody["error"] != "range_not_satisfiable" ||
			rec.Header().Get("Content-Range") != "bytes */13" || rec.Header().Get("Accept-Ranges") != "bytes" {
			t.Fatalf("bad range = %d %v %v", rec.Code, errBody, rec.Header())
		}

		// SVG is always served as text/plain, never image/svg+xml.
		rec = getContent("u1", svg.ID, "", "")
		if rec.Code != http.StatusOK || rec.Header().Get("Content-Type") != "text/plain; charset=utf-8" {
			t.Fatalf("svg content = %d %q", rec.Code, rec.Header().Get("Content-Type"))
		}

		// Binary inline is 415 unsupported_preview_type; download=1 returns 200 attachment.
		rec = getContent("u1", bin.ID, "", "")
		errBody = decodeJSON[map[string]string](t, rec)
		if rec.Code != http.StatusUnsupportedMediaType || errBody["error"] != "unsupported_preview_type" {
			t.Fatalf("binary inline = %d %v", rec.Code, errBody)
		}
		rec = getContent("u1", bin.ID, "?download=1", "")
		if rec.Code != http.StatusOK || rec.Header().Get("Content-Type") != "application/octet-stream" ||
			!strings.HasPrefix(rec.Header().Get("Content-Disposition"), "attachment") {
			t.Fatalf("binary download = %d %v", rec.Code, rec.Header())
		}

		// Empty 0-byte file succeeds with Content-Length: 0.
		rec = getContent("u1", empty.ID, "", "")
		if rec.Code != http.StatusOK || rec.Header().Get("Content-Length") != "0" || rec.Body.Len() != 0 {
			t.Fatalf("empty content = %d %v", rec.Code, rec.Header())
		}

		// Large text file (> 2 MiB) has no container-specific 413 cap in Cloud Space.
		big := decodeJSON[cloudFileJSON](t, f.doMultipart("u1", "/cloud-space/files", "", "big.txt", "text/plain", bytes.Repeat([]byte("x"), 2<<20+10)))
		rec = getContent("u1", big.ID, "", "")
		if rec.Code != http.StatusOK || rec.Body.Len() != 2<<20+10 {
			t.Fatalf("large cloud-space text = %d len=%d, want 200", rec.Code, rec.Body.Len())
		}

		// Folder ID -> 415, bad ID -> 400, foreign -> 403, missing -> 404.
		for _, tc := range []struct {
			name   string
			id     string
			status int
			code   string
		}{
			{"folder", encodeKeyID("u/u1/docs/"), http.StatusUnsupportedMediaType, "unsupported_file_node"},
			{"bad id", "@@@", http.StatusBadRequest, "invalid_path"},
			{"foreign", encodeKeyID("u/u2/a.txt"), http.StatusForbidden, "forbidden"},
			{"missing", encodeKeyID("u/u1/no-such.txt"), http.StatusNotFound, "file_not_found"},
		} {
			r := getContent("u1", tc.id, "", "")
			b := decodeJSON[map[string]string](t, r)
			if r.Code != tc.status || b["error"] != tc.code || b["message"] == "" {
				t.Errorf("%s: got %d %v, want %d %s", tc.name, r.Code, b, tc.status, tc.code)
			}
		}

		// Concurrent overwrite between sniff and stream triggers 409 file_changed.
		mdPath, err := domain.ParsePath("docs/README.md")
		if err != nil {
			t.Fatal(err)
		}
		f.blobs.onOpen = func() {
			if _, perr := f.space.Put(t.Context(), "u1", mdPath, []byte("# replaced content"), "text/markdown", nil); perr != nil {
				t.Errorf("concurrent put failed: %v", perr)
			}
		}
		rec = getContent("u1", md.ID, "", "")
		errBody = decodeJSON[map[string]string](t, rec)
		if rec.Code != http.StatusConflict || errBody["error"] != "file_changed" {
			t.Fatalf("token change = %d %v, want 409 file_changed", rec.Code, errBody)
		}
	})
}

func TestCloudSpaceUnicodeUploadRenameAndPreview(t *testing.T) {
	t.Parallel()
	matrix.Run(t, []storepkg.Migrations{filesdata.Migrations()}, func(t *testing.T, db storepkg.DB) {
		f := newFixture(t, db, 1<<20, 1<<20)

		// Upload Chinese filenames (with extension, without extension, and dotfile) into a Chinese folder.
		dir := "中文资料/子目录"
		for _, tc := range []struct {
			filename string
			ct       string
			body     []byte
		}{
			{"测试报告.pdf", "application/pdf", []byte("%PDF-1.7\n")},
			{"无后缀说明", "text/plain", []byte("纯中文说明内容")},
			{".gitignore", "text/plain", []byte("node_modules/\n")},
		} {
			rec := f.doMultipart("u1", "/cloud-space/files", dir, tc.filename, tc.ct, tc.body)
			if rec.Code != http.StatusCreated {
				t.Fatalf("upload %q = %d %s", tc.filename, rec.Code, rec.Body.String())
			}
			got := decodeJSON[cloudFileJSON](t, rec)
			wantPath := dir + "/" + tc.filename
			if got.Name != tc.filename || got.Path != wantPath {
				t.Fatalf("upload %q = (%q, %q), want (%q, %q)", tc.filename, got.Name, got.Path, tc.filename, wantPath)
			}
		}

		// conflict=rename preserves Chinese names and appends sequential suffixes.
		for _, wantName := range []string{"测试报告 (1).pdf", "测试报告 (2).pdf"} {
			rec := f.doMultipartFields("u1", "/cloud-space/files", map[string]string{
				"path":     dir,
				"conflict": "rename",
			}, "测试报告.pdf", "application/pdf", []byte("%PDF-1.7\n"))
			if rec.Code != http.StatusCreated {
				t.Fatalf("conflict=rename %q = %d %s", wantName, rec.Code, rec.Body.String())
			}
			got := decodeJSON[cloudFileJSON](t, rec)
			if got.Name != wantName || got.Path != dir+"/"+wantName {
				t.Fatalf("conflict=rename = (%q, %q), want (%q, %q)", got.Name, got.Path, wantName, dir+"/"+wantName)
			}
		}

		// Oversized Chinese filename (84 * 3 + 4 = 256 > 255 bytes) stays valid UTF-8 and <=255 bytes across conflict=rename.
		longName := strings.Repeat("中", 84) + ".pdf"
		var longPaths []string
		for i := range 2 {
			rec := f.doMultipartFields("u1", "/cloud-space/files", map[string]string{
				"path":     dir,
				"conflict": "rename",
			}, longName, "application/pdf", []byte("%PDF-1.7\n"))
			if rec.Code != http.StatusCreated {
				t.Fatalf("long chinese upload %d = %d %s", i, rec.Code, rec.Body.String())
			}
			got := decodeJSON[cloudFileJSON](t, rec)
			if len(got.Name) > domain.MaxSegmentLen || !utf8.ValidString(got.Name) || !strings.HasSuffix(got.Name, ".pdf") {
				t.Fatalf("long chinese upload %d name = %q (len=%d)", i, got.Name, len(got.Name))
			}
			longPaths = append(longPaths, got.Path)
		}
		if longPaths[0] == longPaths[1] {
			t.Fatalf("long chinese conflict=rename collided: %v", longPaths)
		}

		// Default overwrite rejects >MaxSegmentLen names instead of truncating into an existing 255-byte file.
		name255 := strings.Repeat("a", 251) + ".txt"
		name256 := strings.Repeat("a", 252) + ".txt"
		origRec := f.doMultipart("u1", "/cloud-space/files", dir, name255, "text/plain", []byte("original"))
		if origRec.Code != http.StatusCreated {
			t.Fatalf("upload 255-byte file = %d %s", origRec.Code, origRec.Body.String())
		}
		orig := decodeJSON[cloudFileJSON](t, origRec)
		overRec := f.doMultipart("u1", "/cloud-space/files", dir, name256, "text/plain", []byte("clobber"))
		overErr := decodeJSON[map[string]string](t, overRec)
		if overRec.Code != http.StatusBadRequest || overErr["error"] != "invalid_path" {
			t.Fatalf("oversized overwrite = %d %v, want 400 invalid_path", overRec.Code, overErr)
		}
		origContent := f.do("u1", http.MethodGet, "/cloud-space/files/"+orig.ID+"/content", nil, "")
		if origContent.Code != http.StatusOK || origContent.Body.String() != "original" {
			t.Fatalf("255-byte file after rejected overwrite = %d %q, want 200 original", origContent.Code, origContent.Body.String())
		}

		// Pure 3-byte UTF-8 Chinese Markdown >512 bytes sniffs as UTF-8 (not GB18030) and sets RFC 2231 disposition.
		longMD := []byte(strings.Repeat("中", 200))
		mdRec := f.doMultipart("u1", "/cloud-space/files", dir, "长文档.md", "text/markdown", longMD)
		if mdRec.Code != http.StatusCreated {
			t.Fatalf("upload long chinese md = %d %s", mdRec.Code, mdRec.Body.String())
		}
		md := decodeJSON[cloudFileJSON](t, mdRec)
		contentRec := f.do("u1", http.MethodGet, "/cloud-space/files/"+md.ID+"/content", nil, "")
		if contentRec.Code != http.StatusOK {
			t.Fatalf("get long chinese md content = %d %s", contentRec.Code, contentRec.Body.String())
		}
		if ct := contentRec.Header().Get("Content-Type"); ct != "text/markdown; charset=utf-8" {
			t.Fatalf("Content-Type = %q, want text/markdown; charset=utf-8", ct)
		}
		if cd := contentRec.Header().Get("Content-Disposition"); !strings.Contains(cd, "filename*=utf-8''"+url.PathEscape("长文档.md")) && !strings.Contains(cd, "filename*=UTF-8''"+url.PathEscape("长文档.md")) {
			t.Fatalf("Content-Disposition = %q, want RFC 2231 UTF-8 filename", cd)
		}

		// GB18030 text straddling byte 512 (511 ASCII + "中文" D6 D0 CE C4) sniffs as gb18030, not utf-8.
		gbkStraddle := append([]byte(strings.Repeat("a", 511)), 0xD6, 0xD0, 0xCE, 0xC4)
		gbkRec := f.doMultipart("u1", "/cloud-space/files", dir, "gbk边界.txt", "text/plain", gbkStraddle)
		if gbkRec.Code != http.StatusCreated {
			t.Fatalf("upload gbk straddle = %d %s", gbkRec.Code, gbkRec.Body.String())
		}
		gbkFile := decodeJSON[cloudFileJSON](t, gbkRec)
		gbkContent := f.do("u1", http.MethodGet, "/cloud-space/files/"+gbkFile.ID+"/content", nil, "")
		if gbkContent.Code != http.StatusOK || gbkContent.Header().Get("Content-Type") != "text/plain; charset=gb18030" {
			t.Fatalf("gbk straddle content = %d %q, want 200 text/plain; charset=gb18030", gbkContent.Code, gbkContent.Header().Get("Content-Type"))
		}

		// Deep 900B Chinese directory + 40-char Chinese .txt with conflict=rename collisions stays <= MaxPathLen.
		seg := strings.Repeat("目", 75) // 225B
		deepDir := strings.Join([]string{seg, seg, seg, seg}, "/")
		name40 := strings.Repeat("文", 40) + ".txt"
		var deepPaths []string
		for i := range 2 {
			rec := f.doMultipartFields("u1", "/cloud-space/files", map[string]string{
				"path":     deepDir,
				"conflict": "rename",
			}, name40, "text/plain", []byte("deep"))
			if rec.Code != http.StatusCreated {
				t.Fatalf("deep chinese conflict=rename %d = %d %s", i, rec.Code, rec.Body.String())
			}
			got := decodeJSON[cloudFileJSON](t, rec)
			if len(got.Path) > domain.MaxPathLen || !utf8.ValidString(got.Path) || !strings.HasSuffix(got.Name, ".txt") {
				t.Fatalf("deep chinese upload %d = %+v (len=%d)", i, got, len(got.Path))
			}
			deepPaths = append(deepPaths, got.Path)
		}
		if deepPaths[0] == deepPaths[1] {
			t.Fatalf("deep chinese conflict=rename collided: %v", deepPaths)
		}
	})
}

func TestCloudSpaceMultipartOverwritePreservesFilenameAndRejectsInvalid(t *testing.T) {
	t.Parallel()
	matrix.Run(t, []storepkg.Migrations{filesdata.Migrations()}, func(t *testing.T, db storepkg.DB) {
		f := newFixture(t, db, 1<<20, 1<<20)

		uploadExact := func(dir, filename string, data []byte) *httptest.ResponseRecorder {
			t.Helper()
			var buf bytes.Buffer
			mw := multipart.NewWriter(&buf)
			if dir != "" {
				if err := mw.WriteField("path", dir); err != nil {
					t.Fatal(err)
				}
			}
			hdr := make(textproto.MIMEHeader)
			hdr.Set("Content-Disposition", mime.FormatMediaType("form-data", map[string]string{
				"name":     "file",
				"filename": filename,
			}))
			hdr.Set("Content-Type", "text/plain")
			fw, err := mw.CreatePart(hdr)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := fw.Write(data); err != nil {
				t.Fatal(err)
			}
			if err := mw.Close(); err != nil {
				t.Fatal(err)
			}
			return f.do("u1", http.MethodPost, "/cloud-space/files", &buf, mw.FormDataContentType())
		}

		// Seed report.txt, b.txt, and file under Documents.
		reportRec := uploadExact("Documents", "report.txt", []byte("orig-report"))
		bRec := uploadExact("Documents", "b.txt", []byte("orig-b"))
		fileRec := uploadExact("Documents", "file", []byte("orig-file"))
		if reportRec.Code != http.StatusCreated || bRec.Code != http.StatusCreated || fileRec.Code != http.StatusCreated {
			t.Fatalf("seed uploads failed: %d %d %d", reportRec.Code, bRec.Code, fileRec.Code)
		}
		reportFile := decodeJSON[cloudFileJSON](t, reportRec)
		bFile := decodeJSON[cloudFileJSON](t, bRec)
		plainFile := decodeJSON[cloudFileJSON](t, fileRec)

		// Uploading backup\report.txt in overwrite mode must NOT overwrite report.txt.
		bsRec := uploadExact("Documents", `backup\report.txt`, []byte("backslash-data"))
		if bsRec.Code != http.StatusCreated {
			t.Fatalf("upload backslash name = %d %s", bsRec.Code, bsRec.Body.String())
		}
		bsFile := decodeJSON[cloudFileJSON](t, bsRec)
		if bsFile.Name != `backup\report.txt` || bsFile.Path != `Documents/backup\report.txt` {
			t.Fatalf("backslash upload = %+v", bsFile)
		}
		gotReport := f.do("u1", http.MethodGet, "/cloud-space/files/"+reportFile.ID+"/content", nil, "")
		if gotReport.Code != http.StatusOK || gotReport.Body.String() != "orig-report" {
			t.Fatalf("report.txt after backslash upload = %d %q, want orig-report", gotReport.Code, gotReport.Body.String())
		}

		// a/b.txt, .., and >255B names must return 400 invalid_path and leave existing files intact.
		for _, badName := range []string{
			"a/b.txt",
			"..",
			strings.Repeat("x", domain.MaxSegmentLen+1),
		} {
			rec := uploadExact("Documents", badName, []byte("clobber"))
			errBody := decodeJSON[map[string]string](t, rec)
			if rec.Code != http.StatusBadRequest || errBody["error"] != "invalid_path" {
				t.Fatalf("bad overwrite filename %q = %d %v, want 400 invalid_path", badName, rec.Code, errBody)
			}
		}
		if r := f.do("u1", http.MethodGet, "/cloud-space/files/"+bFile.ID+"/content", nil, ""); r.Code != http.StatusOK || r.Body.String() != "orig-b" {
			t.Fatalf("b.txt clobbered = %d %q", r.Code, r.Body.String())
		}
		if r := f.do("u1", http.MethodGet, "/cloud-space/files/"+plainFile.ID+"/content", nil, ""); r.Code != http.StatusOK || r.Body.String() != "orig-file" {
			t.Fatalf("file clobbered = %d %q", r.Code, r.Body.String())
		}
	})
}

func TestCloudSpaceDeleteImpactDriftHTTPWithoutForce(t *testing.T) {
	t.Parallel()
	matrix.Run(t, []storepkg.Migrations{filesdata.Migrations()}, func(t *testing.T, db storepkg.DB) {
		f := newFixture(t, db, 1<<20, 1<<20)

		// 1. 0-ref file edited after impact check -> 409 delete_impact_changed with force=false.
		upRec := f.doMultipart("u1", "/cloud-space/files", "Documents", "doc.txt", "text/plain", []byte("v1"))
		if upRec.Code != http.StatusCreated {
			t.Fatalf("upload = %d %s", upRec.Code, upRec.Body.String())
		}
		created := decodeJSON[struct {
			ID     string `json:"id"`
			FileID string `json:"file_id"`
		}](t, upRec)
		impRec := f.do("u1", http.MethodGet, "/cloud-space/entries/"+created.FileID+"/delete-impact", nil, "")
		if impRec.Code != http.StatusOK {
			t.Fatalf("delete-impact = %d %s", impRec.Code, impRec.Body.String())
		}
		imp := decodeJSON[struct {
			ImpactToken string `json:"impact_token"`
		}](t, impRec)
		if r := f.doMultipart("u1", "/cloud-space/files", "Documents", "doc.txt", "text/plain", []byte("v2")); r.Code != http.StatusCreated {
			t.Fatalf("edit doc.txt = %d %s", r.Code, r.Body.String())
		}
		staleDel := f.do("u1", http.MethodDelete, "/cloud-space/entries/"+created.FileID+"?impact_token="+url.QueryEscape(imp.ImpactToken), nil, "")
		staleErr := decodeJSON[map[string]any](t, staleDel)
		if staleDel.Code != http.StatusConflict || staleErr["error"] != "delete_impact_changed" {
			t.Fatalf("stale file delete = %d %v, want 409 delete_impact_changed", staleDel.Code, staleErr)
		}

		// 2. 0-ref folder with new file uploaded after impact check -> 409 delete_impact_changed with force=false.
		folderID := encodeKeyID("u/u1/Documents/")
		dirImpRec := f.do("u1", http.MethodGet, "/cloud-space/folders/"+folderID+"/delete-impact", nil, "")
		if dirImpRec.Code != http.StatusOK {
			t.Fatalf("folder delete-impact = %d %s", dirImpRec.Code, dirImpRec.Body.String())
		}
		dirImp := decodeJSON[struct {
			ImpactToken string `json:"impact_token"`
		}](t, dirImpRec)
		if r := f.doMultipart("u1", "/cloud-space/files", "Documents", "extra.txt", "text/plain", []byte("extra")); r.Code != http.StatusCreated {
			t.Fatalf("upload extra.txt = %d %s", r.Code, r.Body.String())
		}
		staleDirDel := f.do("u1", http.MethodDelete, "/cloud-space/folders/"+folderID+"?impact_token="+url.QueryEscape(dirImp.ImpactToken), nil, "")
		staleDirErr := decodeJSON[map[string]any](t, staleDirDel)
		if staleDirDel.Code != http.StatusConflict || staleDirErr["error"] != "delete_impact_changed" {
			t.Fatalf("stale folder delete = %d %v, want 409 delete_impact_changed", staleDirDel.Code, staleDirErr)
		}
	})
}

func TestCloudSpaceDownloadEndpointAndInlineURL(t *testing.T) {
	t.Parallel()
	matrix.Run(t, []storepkg.Migrations{filesdata.Migrations()}, func(t *testing.T, db storepkg.DB) {
		f := newFixture(t, db, 4<<20, 4<<20)

		pngBody := []byte("\x89PNG\r\n\x1a\n\x00\x00\x00\rIHDR")
		binBody := []byte{0x00, 0x01, 0x02, 0x03, 0xff}
		mdBody := []byte("# heading\n")
		htmlBody := []byte("<script>alert(1)</script>")
		pdfBody := []byte("%PDF-1.7\n")

		upload := func(name, ct string, data []byte) struct {
			ID     string `json:"id"`
			FileID string `json:"file_id"`
		} {
			t.Helper()
			rec := f.doMultipart("u1", "/cloud-space/files", "Documents", name, ct, data)
			if rec.Code != http.StatusCreated {
				t.Fatalf("upload %s = %d %s", name, rec.Code, rec.Body.String())
			}
			return decodeJSON[struct {
				ID     string `json:"id"`
				FileID string `json:"file_id"`
			}](t, rec)
		}

		img := upload("pic.png", "image/png", pngBody)
		bin := upload("archive.bin", "application/octet-stream", binBody)
		md := upload("notes.md", "text/markdown", mdBody)
		html := upload("page.html", "text/html", htmlBody)
		pdf := upload("doc.pdf", "application/pdf", pdfBody)

		// 1. Proxy mode: GET /cloud-space/files/{id}/download streams directly as attachment with zero 415 on binary files and 0 SignedURL calls.
		f.blobs.mu.Lock()
		f.blobs.lastSignOpts = nil
		f.blobs.mu.Unlock()
		for _, id := range []string{bin.ID, bin.FileID} {
			rec := f.do("u1", http.MethodGet, "/cloud-space/files/"+id+"/download", nil, "")
			if rec.Code != http.StatusOK || !bytes.Equal(rec.Body.Bytes(), binBody) ||
				!strings.HasPrefix(rec.Header().Get("Content-Disposition"), "attachment") ||
				!strings.Contains(rec.Header().Get("Content-Disposition"), "archive.bin") {
				t.Fatalf("proxy download %s = %d len=%d cd=%q", id, rec.Code, rec.Body.Len(), rec.Header().Get("Content-Disposition"))
			}
		}
		f.blobs.mu.Lock()
		proxySigns := len(f.blobs.lastSignOpts)
		f.blobs.mu.Unlock()
		if proxySigns != 0 {
			t.Fatalf("proxy download called SignedURL %d times, want 0", proxySigns)
		}

		// 2. 404 on missing file (both FileID and base64 key) and 403 on foreign key.
		missingKey := encodeKeyID("u/u1/Documents/missing.bin")
		if rec := f.do("u1", http.MethodGet, "/cloud-space/files/"+missingKey+"/download", nil, ""); rec.Code != http.StatusNotFound {
			t.Fatalf("download missing key = %d, want 404", rec.Code)
		}
		if rec := f.do("u2", http.MethodGet, "/cloud-space/files/"+bin.FileID+"/download", nil, ""); rec.Code != http.StatusNotFound {
			t.Fatalf("download foreign FileID = %d, want 404", rec.Code)
		}
		if rec := f.do("u1", http.MethodGet, "/cloud-space/files/"+encodeKeyID("u/u2/secret.bin")+"/download", nil, ""); rec.Code != http.StatusForbidden {
			t.Fatalf("download foreign key = %d, want 403", rec.Code)
		}

		// 3. ?inline=1 on /download-url signs inline-safe image as inline while forcing non-InlineSafe types to attachment.
		fetchSigned := func(signedURL string) *httptest.ResponseRecorder {
			t.Helper()
			rec := httptest.NewRecorder()
			f.blobH.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, signedURL, nil))
			return rec
		}
		// Default (without ?inline=1) forces Attachment: true even for image/png.
		defURL := decodeJSON[struct {
			URL string `json:"url"`
		}](t, f.do("u1", http.MethodGet, "/cloud-space/files/"+img.FileID+"/download-url", nil, "")).URL
		defBlob := fetchSigned(defURL)
		if defBlob.Code != http.StatusOK || !strings.HasPrefix(defBlob.Header().Get("Content-Disposition"), "attachment") {
			t.Fatalf("default image download-url = %d cd=%q", defBlob.Code, defBlob.Header().Get("Content-Disposition"))
		}
		// With ?inline=1, image/png serves inline.
		inlURL := decodeJSON[struct {
			URL string `json:"url"`
		}](t, f.do("u1", http.MethodGet, "/cloud-space/files/"+img.FileID+"/download-url?inline=1", nil, "")).URL
		inlBlob := fetchSigned(inlURL)
		if inlBlob.Code != http.StatusOK || inlBlob.Header().Get("Content-Type") != "image/png" ||
			strings.HasPrefix(inlBlob.Header().Get("Content-Disposition"), "attachment") {
			t.Fatalf("inline image download-url = %d ct=%q cd=%q", inlBlob.Code, inlBlob.Header().Get("Content-Type"), inlBlob.Header().Get("Content-Disposition"))
		}
		// With ?inline=1, non-InlineSafe types (.md, .html, .pdf) are still forced to attachment + application/octet-stream.
		for _, tc := range []struct {
			name, id string
		}{
			{"md", md.FileID},
			{"html", html.FileID},
			{"pdf", pdf.FileID},
		} {
			u := decodeJSON[struct {
				URL string `json:"url"`
			}](t, f.do("u1", http.MethodGet, "/cloud-space/files/"+tc.id+"/download-url?inline=1", nil, "")).URL
			b := fetchSigned(u)
			if b.Code != http.StatusOK || b.Header().Get("Content-Type") != "application/octet-stream" ||
				!strings.HasPrefix(b.Header().Get("Content-Disposition"), "attachment") {
				t.Fatalf("inline=1 %s = %d ct=%q cd=%q", tc.name, b.Code, b.Header().Get("Content-Type"), b.Header().Get("Content-Disposition"))
			}
		}

		// 4. Direct mode: GET /cloud-space/files/{id}/download returns 302 with Location and privacy headers.
		f.blobs.publicDirect = true
		f.blobs.directOrigin = "https://cdn.example.com"
		for _, id := range []string{bin.ID, bin.FileID} {
			rec := f.do("u1", http.MethodGet, "/cloud-space/files/"+id+"/download", nil, "")
			loc := rec.Header().Get("Location")
			if rec.Code != http.StatusFound ||
				!strings.HasPrefix(loc, "https://cdn.example.com/api/blob/") ||
				!strings.Contains(loc, "dl=1") ||
				rec.Header().Get("Cache-Control") != "private, no-store" ||
				rec.Header().Get("Referrer-Policy") != "no-referrer" {
				t.Fatalf("direct download %s = %d headers=%v", id, rec.Code, rec.Header())
			}
		}
	})
}

func TestCloudSpaceFileContentSingleOpenAnd416Headers(t *testing.T) {
	t.Parallel()
	matrix.Run(t, []storepkg.Migrations{filesdata.Migrations()}, func(t *testing.T, db storepkg.DB) {
		f := newFixture(t, db, 4<<20, 4<<20)

		mdBody := bytes.Repeat([]byte("# section line\n"), 20000) // ~300 KiB (> 256 KiB and > 515B SniffBytes)
		mdRec := f.doMultipart("u1", "/cloud-space/files", "docs", "large.md", "text/markdown", mdBody)
		if mdRec.Code != http.StatusCreated {
			t.Fatalf("upload large.md = %d %s", mdRec.Code, mdRec.Body.String())
		}
		md := decodeJSON[struct {
			ID         string `json:"id"`
			FileID     string `json:"file_id"`
			EntryToken string `json:"entry_token"`
		}](t, mdRec)

		emptyRec := f.doMultipart("u1", "/cloud-space/files", "docs", "empty.md", "text/markdown", nil)
		if emptyRec.Code != http.StatusCreated {
			t.Fatalf("upload empty.md = %d %s", emptyRec.Code, emptyRec.Body.String())
		}
		empty := decodeJSON[struct {
			ID         string `json:"id"`
			FileID     string `json:"file_id"`
			EntryToken string `json:"entry_token"`
		}](t, emptyRec)

		binRec := f.doMultipart("u1", "/cloud-space/files", "docs", "raw.bin", "application/octet-stream", []byte{0, 1, 2, 3, 4})
		if binRec.Code != http.StatusCreated {
			t.Fatalf("upload raw.bin = %d %s", binRec.Code, binRec.Body.String())
		}
		bin := decodeJSON[struct {
			FileID string `json:"file_id"`
		}](t, binRec)

		getContent := func(id, rng string) *httptest.ResponseRecorder {
			req := httptest.NewRequest(http.MethodGet, "/cloud-space/files/"+id+"/content", nil)
			if rng != "" {
				req.Header.Set("Range", rng)
			}
			req = req.WithContext(identity.WithPrincipal(req.Context(), kernel.Principal{Owner: "u1"}))
			rec := httptest.NewRecorder()
			f.h.ServeHTTP(rec, req)
			return rec
		}

		// 1. Full GET on non-empty .md invokes blob Get exactly once (1 GET, 0 HEAD).
		f.blobs.resetCounts()
		rec := getContent(md.FileID, "")
		gets, stats := f.blobs.counts()
		if rec.Code != http.StatusOK || !bytes.Equal(rec.Body.Bytes(), mdBody) ||
			rec.Header().Get("X-Entry-Token") != md.EntryToken || rec.Header().Get("X-File-Id") != md.FileID {
			t.Fatalf("full GET = %d len=%d headers=%v", rec.Code, rec.Body.Len(), rec.Header())
		}
		if gets != 1 || stats != 0 {
			t.Fatalf("full GET blob calls: gets=%d stats=%d, want 1 and 0", gets, stats)
		}

		// 2. Range: bytes=0-262143 on non-empty .md invokes blob Get exactly once (1 GET, 0 HEAD).
		f.blobs.resetCounts()
		rec = getContent(md.FileID, "bytes=0-262143")
		gets, stats = f.blobs.counts()
		if rec.Code != http.StatusPartialContent || !bytes.Equal(rec.Body.Bytes(), mdBody[:262144]) ||
			rec.Header().Get("X-Entry-Token") != md.EntryToken || rec.Header().Get("X-File-Id") != md.FileID {
			t.Fatalf("range 0-262143 = %d len=%d headers=%v", rec.Code, rec.Body.Len(), rec.Header())
		}
		if gets != 1 || stats != 0 {
			t.Fatalf("range 0-262143 blob calls: gets=%d stats=%d, want 1 and 0", gets, stats)
		}

		// 3. Small range bytes=0-9 (smaller than 515B SniffBytes) still invokes blob Get exactly once and returns exact 10 bytes.
		f.blobs.resetCounts()
		rec = getContent(md.FileID, "bytes=0-9")
		gets, stats = f.blobs.counts()
		if rec.Code != http.StatusPartialContent || !bytes.Equal(rec.Body.Bytes(), mdBody[:10]) {
			t.Fatalf("range 0-9 = %d body=%q", rec.Code, rec.Body.String())
		}
		if gets != 1 || stats != 0 {
			t.Fatalf("range 0-9 blob calls: gets=%d stats=%d, want 1 and 0", gets, stats)
		}

		// 4. Empty 0-byte .md with Range: bytes=0-100 returns 416 with X-Entry-Token, X-File-Id, and 0 blob opens.
		f.blobs.resetCounts()
		rec = getContent(empty.FileID, "bytes=0-100")
		gets, stats = f.blobs.counts()
		if rec.Code != http.StatusRequestedRangeNotSatisfiable ||
			rec.Header().Get("Content-Range") != "bytes */0" ||
			rec.Header().Get("Accept-Ranges") != "bytes" ||
			rec.Header().Get("X-Entry-Token") != empty.EntryToken ||
			rec.Header().Get("X-File-Id") != empty.FileID {
			t.Fatalf("empty 416 = %d headers=%v", rec.Code, rec.Header())
		}
		if gets != 0 || stats != 0 {
			t.Fatalf("empty 416 blob calls: gets=%d stats=%d, want 0 and 0", gets, stats)
		}

		// 5. Out-of-range on non-empty .md returns 416 with X-Entry-Token and X-File-Id.
		rec = getContent(md.FileID, "bytes=999999-")
		if rec.Code != http.StatusRequestedRangeNotSatisfiable ||
			rec.Header().Get("X-Entry-Token") != md.EntryToken ||
			rec.Header().Get("X-File-Id") != md.FileID {
			t.Fatalf("non-empty 416 = %d headers=%v", rec.Code, rec.Header())
		}

		// 6. Out-of-range on non-previewable .bin still returns 415 before 416.
		rec = getContent(bin.FileID, "bytes=999999-")
		errBody := decodeJSON[map[string]string](t, rec)
		if rec.Code != http.StatusUnsupportedMediaType || errBody["error"] != "unsupported_preview_type" {
			t.Fatalf("bin out-of-range = %d %v, want 415 unsupported_preview_type", rec.Code, errBody)
		}
	})
}

func TestCloudSpaceReadAndHeadIOBudget(t *testing.T) {
	t.Parallel()
	var meter storetest.Meter
	matrix.Run(t, []storepkg.Migrations{filesdata.Migrations()}, func(t *testing.T, db storepkg.DB) {
		lfs, err := localfs.New(localfs.Config{Root: t.TempDir(), BaseURL: "/api/blob"})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = lfs.Close() })
		hb := &hookBlobs{Store: lfs}
		clk := logicalclock.New(time.Now().UTC().Truncate(time.Second))
		cfg, err := filesapp.DeploymentConfig(4<<20, 15*time.Minute)
		if err != nil {
			t.Fatal(err)
		}
		var dbReads atomic.Int64
		bind := filesapp.Binder{
			Rows: func(sn storepkg.Snapshot) filesapp.Store {
				dbReads.Add(1)
				return filesdata.Bind(sn)
			},
			Work: discardReclaims{},
		}
		keys := filesapp.NewKeys(db, bind, hb, false, clk, cfg)
		space := filesapp.NewSpace(db, bind, hb, clk, cfg, []byte("budget-test-secret-key"), 10*time.Minute)
		mux := http.NewServeMux()
		fileshttp.Register(mux, fileshttp.Config{
			Keys:        keys,
			Space:       space,
			UploadLimit: 4 << 20,
			Clock:       clk,
			Log:         slog.New(slog.NewTextHandler(io.Discard, nil)),
		})
		f := &fixture{t: t, db: db, blobs: hb, clock: clk, keys: keys, space: space, cfg: cfg, bind: bind, h: mux}

		mdBody := bytes.Repeat([]byte("# section line\n"), 20000) // 300,000 bytes
		md := decodeJSON[struct {
			ID         string `json:"id"`
			FileID     string `json:"file_id"`
			EntryToken string `json:"entry_token"`
			Path       string `json:"path"`
			Size       int64  `json:"size"`
		}](t, f.doMultipart("u1", "/cloud-space/files", "docs", "large.md", "text/markdown", mdBody))
		empty := decodeJSON[struct {
			ID         string `json:"id"`
			FileID     string `json:"file_id"`
			EntryToken string `json:"entry_token"`
		}](t, f.doMultipart("u1", "/cloud-space/files", "docs", "empty.md", "text/markdown", nil))
		bin := decodeJSON[struct {
			ID         string `json:"id"`
			FileID     string `json:"file_id"`
			EntryToken string `json:"entry_token"`
		}](t, f.doMultipart("u1", "/cloud-space/files", "docs", "raw.bin", "application/octet-stream", []byte{0, 1, 2, 3, 4}))

		reset := func() storetest.MeterCounts {
			dbReads.Store(0)
			hb.resetCounts()
			return meter.Counts()
		}
		doReq := func(method, target, rng string) *httptest.ResponseRecorder {
			req := httptest.NewRequest(method, target, nil)
			if rng != "" {
				req.Header.Set("Range", rng)
			}
			req = req.WithContext(meter.Watch(identity.WithPrincipal(req.Context(), kernel.Principal{Owner: "u1"})))
			rec := httptest.NewRecorder()
			mux.ServeHTTP(rec, req)
			return rec
		}

		// 1. GET /cloud-space/files/{id} (.md, empty .md, non-previewable .bin): 1 DB read (1 tx, 1 SQL stmt), 0 blob Stat, 0 blob Get.
		for _, tc := range []struct {
			name, id, wantFileID, wantToken string
			wantSize                        int64
		}{
			{"md", md.FileID, md.FileID, md.EntryToken, int64(len(mdBody))},
			{"empty", empty.FileID, empty.FileID, empty.EntryToken, 0},
			{"bin", bin.FileID, bin.FileID, bin.EntryToken, 5},
		} {
			before := reset()
			rec := doReq(http.MethodGet, "/cloud-space/files/"+tc.id, "")
			cost := meter.Counts().Sub(before)
			gets, stats := hb.counts()
			gotDB := dbReads.Load()
			if rec.Code != http.StatusOK {
				t.Fatalf("GET metadata %s = %d %s", tc.name, rec.Code, rec.Body.String())
			}
			out := decodeJSON[struct {
				ID         string `json:"id"`
				FileID     string `json:"file_id"`
				EntryToken string `json:"entry_token"`
				Size       int64  `json:"size"`
			}](t, rec)
			if out.ID == "" || out.FileID != tc.wantFileID || out.EntryToken != tc.wantToken || out.Size != tc.wantSize {
				t.Fatalf("GET metadata %s = %+v", tc.name, out)
			}
			if gotDB != 1 || cost.Txs != 1 || cost.Statements != 1 || gets != 0 || stats != 0 {
				t.Fatalf("GET metadata %s I/O = db:%d txs:%d stmts:%d gets:%d stats:%d, want 1/1/1/0/0", tc.name, gotDB, cost.Txs, cost.Statements, gets, stats)
			}
		}

		// 2. GET /cloud-space/files/{id}/download-url: 1 DB read (1 tx, 1 SQL stmt), 0 blob Stat, 0 blob Get.
		before := reset()
		rec := doReq(http.MethodGet, "/cloud-space/files/"+md.FileID+"/download-url", "")
		cost := meter.Counts().Sub(before)
		gets, stats := hb.counts()
		if rec.Code != http.StatusOK || dbReads.Load() != 1 || cost.Txs != 1 || cost.Statements != 1 || gets != 0 || stats != 0 {
			t.Fatalf("download-url = %d db:%d txs:%d stmts:%d gets:%d stats:%d, want 200 1/1/1/0/0", rec.Code, dbReads.Load(), cost.Txs, cost.Statements, gets, stats)
		}

		// 3. GET /cloud-space/files/{id}/content (Range: bytes=0-262143): 2 DB reads (2 txs, 2 SQL stmts), 0 blob Stat, 1 bounded blob Get.
		before = reset()
		rec = doReq(http.MethodGet, "/cloud-space/files/"+md.FileID+"/content", "bytes=0-262143")
		cost = meter.Counts().Sub(before)
		gets, stats = hb.counts()
		recGets := hb.recordedGets()
		if rec.Code != http.StatusPartialContent || rec.Body.Len() != 262144 ||
			dbReads.Load() != 2 || cost.Txs != 2 || cost.Statements != 2 || gets != 1 || stats != 0 ||
			len(recGets) != 1 || recGets[0].Offset != 0 || recGets[0].Length != 262144 {
			t.Fatalf("content range 0-262143 = %d len:%d db:%d txs:%d stmts:%d gets:%d stats:%d opts:%+v",
				rec.Code, rec.Body.Len(), dbReads.Load(), cost.Txs, cost.Statements, gets, stats, recGets)
		}

		// 4. HEAD /cloud-space/files/{id}/content: 2 DB reads (2 txs, 2 SQL stmts), 0 blob Stat, 1 bounded blob Get of SniffBytes (515).
		before = reset()
		rec = doReq(http.MethodHead, "/cloud-space/files/"+md.FileID+"/content", "")
		cost = meter.Counts().Sub(before)
		gets, stats = hb.counts()
		recGets = hb.recordedGets()
		if rec.Code != http.StatusOK || rec.Body.Len() != 0 ||
			rec.Header().Get("Content-Length") != strconv.Itoa(len(mdBody)) ||
			dbReads.Load() != 2 || cost.Txs != 2 || cost.Statements != 2 || gets != 1 || stats != 0 ||
			len(recGets) != 1 || recGets[0].Offset != 0 || recGets[0].Length != domain.SniffBytes {
			t.Fatalf("HEAD content = %d len:%d CL:%q db:%d txs:%d stmts:%d gets:%d stats:%d opts:%+v, want Length=%d",
				rec.Code, rec.Body.Len(), rec.Header().Get("Content-Length"),
				dbReads.Load(), cost.Txs, cost.Statements, gets, stats, recGets, domain.SniffBytes)
		}

		// 5. Optional ?entry_token= pinning: current token succeeds; stale token after overwrite returns 409 with 0 blob reads.
		reset()
		rec = doReq(http.MethodGet, "/cloud-space/files/"+md.FileID+"/content?entry_token="+url.QueryEscape(md.EntryToken), "bytes=0-15")
		gets, stats = hb.counts()
		if rec.Code != http.StatusPartialContent || rec.Body.Len() != 16 || gets != 1 || stats != 0 {
			t.Fatalf("matching entry_token = %d len:%d gets:%d stats:%d", rec.Code, rec.Body.Len(), gets, stats)
		}
		if up := f.doMultipart("u1", "/cloud-space/files", "docs", "large.md", "text/markdown", []byte("# replaced\n")); up.Code != http.StatusCreated {
			t.Fatalf("overwrite large.md = %d %s", up.Code, up.Body.String())
		}
		reset()
		rec = doReq(http.MethodGet, "/cloud-space/files/"+md.FileID+"/content?entry_token="+url.QueryEscape(md.EntryToken), "bytes=0-15")
		gets, stats = hb.counts()
		errBody := decodeJSON[map[string]string](t, rec)
		if rec.Code != http.StatusConflict || errBody["error"] != "file_changed" || gets != 0 || stats != 0 {
			t.Fatalf("stale entry_token = %d %v gets:%d stats:%d, want 409 file_changed with 0 blob reads", rec.Code, errBody, gets, stats)
		}
	}, matrix.Wrap(meter.Wrap))
}

func TestCloudSpaceFileContentOffsetRangeConcurrentShrinkReturns409(t *testing.T) {
	t.Parallel()
	matrix.Run(t, []storepkg.Migrations{filesdata.Migrations()}, func(t *testing.T, db storepkg.DB) {
		f := newFixture(t, db, 4<<20, 4<<20)
		largeBody := bytes.Repeat([]byte("abcdefghij"), 100) // 1000 bytes
		recUp := f.doMultipart("u1", "/cloud-space/files", "docs", "shrink.txt", "text/plain", largeBody)
		if recUp.Code != http.StatusCreated {
			t.Fatalf("upload shrink.txt = %d %s", recUp.Code, recUp.Body.String())
		}
		created := decodeJSON[struct {
			FileID string `json:"file_id"`
		}](t, recUp)
		fp, err := domain.ParsePath("docs/shrink.txt")
		if err != nil {
			t.Fatal(err)
		}

		// Overwrite docs/shrink.txt with a 10-byte file while the Offset>0 range request
		// is in flight (during sniff open, before verifyEntryUnchanged).
		f.blobs.mu.Lock()
		f.blobs.onOpen = func() {
			if _, perr := f.space.Put(t.Context(), "u1", fp, []byte("tiny-10-by"), "text/plain", nil); perr != nil {
				t.Errorf("concurrent shrink put: %v", perr)
			}
		}
		f.blobs.mu.Unlock()

		req := httptest.NewRequest(http.MethodGet, "/cloud-space/files/"+created.FileID+"/content", nil)
		req.Header.Set("Range", "bytes=600-699")
		req = req.WithContext(identity.WithPrincipal(req.Context(), kernel.Principal{Owner: "u1"}))
		rec := httptest.NewRecorder()
		f.h.ServeHTTP(rec, req)
		body := decodeJSON[map[string]string](t, rec)
		if rec.Code != http.StatusConflict || body["error"] != "file_changed" {
			t.Fatalf("concurrent shrink Offset>0 = %d %v, want 409 file_changed", rec.Code, body)
		}
	})
}
