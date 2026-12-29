package httpapi_test

import (
	"bytes"
	"mime"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/textproto"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	filesdata "github.com/mochyai/mochy/internal/files/data"
	"github.com/mochyai/mochy/internal/files/domain"
	"github.com/mochyai/mochy/internal/identity"
	"github.com/mochyai/mochy/internal/kernel"
	storepkg "github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/storetest/matrix"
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
