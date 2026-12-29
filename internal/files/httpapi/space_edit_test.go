package httpapi_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"mime/multipart"
	"net/http"
	"net/textproto"
	"slices"
	"strings"
	"sync"
	"testing"

	filesdata "github.com/mochyai/mochy/internal/files/data"
	"github.com/mochyai/mochy/internal/files/domain"
	storepkg "github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/storetest/matrix"
)

func TestCloudSpaceOnlineCASEditHTTP(t *testing.T) {
	t.Parallel()
	matrix.Run(t, []storepkg.Migrations{filesdata.Migrations()}, func(t *testing.T, db storepkg.DB) {
		f := newFixture(t, db, 1<<20, 1<<20)

		upRec := f.doMultipart("u1", "/cloud-space/files", "Documents", "notes.md", "text/markdown", []byte("# v1\n"))
		if upRec.Code != http.StatusCreated {
			t.Fatalf("upload = %d %s", upRec.Code, upRec.Body.String())
		}
		created := decodeJSON[struct {
			ID         string `json:"id"`
			FileID     string `json:"file_id"`
			EntryToken string `json:"entry_token"`
			Version    int64  `json:"version"`
		}](t, upRec)
		if created.EntryToken == "" || created.Version != 1 {
			t.Fatalf("created = %+v, want entry_token and version=1", created)
		}

		// GET download-url and content both expose the current entry token and file_id.
		dlRec := f.do("u1", http.MethodGet, "/cloud-space/files/"+created.FileID+"/download-url", nil, "")
		if dlRec.Code != http.StatusOK {
			t.Fatalf("download-url = %d %s", dlRec.Code, dlRec.Body.String())
		}
		dl := decodeJSON[struct {
			FileID     string `json:"file_id"`
			EntryToken string `json:"entry_token"`
			Version    int64  `json:"version"`
		}](t, dlRec)
		if dl.FileID != created.FileID || dl.EntryToken != created.EntryToken || dl.Version != 1 {
			t.Fatalf("download-url = %+v, want file_id=%q token=%q version=1", dl, created.FileID, created.EntryToken)
		}

		contentRec := f.do("u1", http.MethodGet, "/cloud-space/files/"+created.FileID+"/content", nil, "")
		if contentRec.Code != http.StatusOK {
			t.Fatalf("content = %d %s", contentRec.Code, contentRec.Body.String())
		}
		if got := contentRec.Header().Get("X-Entry-Token"); got != created.EntryToken {
			t.Fatalf("X-Entry-Token = %q, want %q", got, created.EntryToken)
		}
		if got := contentRec.Header().Get("X-File-Id"); got != created.FileID {
			t.Fatalf("X-File-Id = %q, want %q", got, created.FileID)
		}

		// PUT with matching expected_token succeeds and bumps version + token.
		body, _ := json.Marshal(map[string]string{
			"content":        "# v2\nupdated",
			"expected_token": created.EntryToken,
		})
		putRec := f.do("u1", http.MethodPut, "/cloud-space/entries/"+created.FileID+"/content", bytes.NewReader(body), "application/json")
		if putRec.Code != http.StatusOK {
			t.Fatalf("PUT content = %d %s", putRec.Code, putRec.Body.String())
		}
		updated := decodeJSON[struct {
			EntryToken string `json:"entry_token"`
			Version    int64  `json:"version"`
			Size       int64  `json:"size"`
		}](t, putRec)
		if updated.Version != 2 || updated.EntryToken == "" || updated.EntryToken == created.EntryToken || updated.Size != int64(len("# v2\nupdated")) {
			t.Fatalf("updated = %+v", updated)
		}

		// Replaying stale expected_token fails with 409 version_conflict.
		staleRec := f.do("u1", http.MethodPut, "/cloud-space/entries/"+created.FileID+"/content", bytes.NewReader(body), "application/json")
		if staleRec.Code != http.StatusConflict {
			t.Fatalf("stale PUT = %d %s, want 409", staleRec.Code, staleRec.Body.String())
		}

		// Protected .agents file cannot be edited via the online edit endpoint.
		agentPath, err := domain.ParsePath(".agents/memories/note.md")
		if err != nil {
			t.Fatal(err)
		}
		ev, err := f.space.Put(t.Context(), "u1", agentPath, []byte("secret"), "text/markdown", nil)
		if err != nil {
			t.Fatal(err)
		}
		agentBody, _ := json.Marshal(map[string]string{
			"content":        "tamper",
			"expected_token": string(ev.Token),
		})
		protRec := f.do("u1", http.MethodPut, "/cloud-space/entries/"+string(ev.FileID)+"/content", bytes.NewReader(agentBody), "application/json")
		if protRec.Code != http.StatusForbidden {
			t.Fatalf("protected .agents PUT = %d %s, want 403", protRec.Code, protRec.Body.String())
		}

		// Exact-limit payload whose JSON-escaped wire body exceeds maxBytes+64KiB
		// (1 MiB of '\n' encodes to 2 MiB of `\n` in JSON) still succeeds with 200.
		escapedLimit := strings.Repeat("\n", 1<<20)
		escapedBody, _ := json.Marshal(map[string]string{
			"content":        escapedLimit,
			"expected_token": updated.EntryToken,
		})
		escapedRec := f.do("u1", http.MethodPut, "/cloud-space/entries/"+created.FileID+"/content", bytes.NewReader(escapedBody), "application/json")
		if escapedRec.Code != http.StatusOK {
			t.Fatalf("JSON-escaped exact-limit PUT = %d %s, want 200", escapedRec.Code, escapedRec.Body.String())
		}
		escapedOut := decodeJSON[struct {
			EntryToken string `json:"entry_token"`
			Size       int64  `json:"size"`
		}](t, escapedRec)
		if escapedOut.Size != 1<<20 {
			t.Fatalf("escaped exact-limit size = %d, want %d", escapedOut.Size, 1<<20)
		}

		// Oversized payload (decoded bytes > maxBytes) is rejected with 413.
		bigBody, _ := json.Marshal(map[string]string{
			"content":        strings.Repeat("x", (1<<20)+1),
			"expected_token": escapedOut.EntryToken,
		})
		bigRec := f.do("u1", http.MethodPut, "/cloud-space/entries/"+created.FileID+"/content", bytes.NewReader(bigBody), "application/json")
		if bigRec.Code != http.StatusRequestEntityTooLarge {
			t.Fatalf("oversized PUT = %d %s, want 413", bigRec.Code, bigRec.Body.String())
		}

		// ExpectedFileID CAS guard: if the file at the path is concurrently
		// deleted and recreated from the same ObjectID (producing an identical
		// EntryToken "<objID>:1" with a NEW FileID), PUT /entries/{oldFileID}/content
		// MUST return 409 version_conflict and leave the new entry intact.
		casPath, err := domain.ParsePath("Documents/cas-fid.md")
		if err != nil {
			t.Fatal(err)
		}
		backupPath, err := domain.ParsePath("Documents/cas-backup.md")
		if err != nil {
			t.Fatal(err)
		}
		origEv, err := f.space.Put(t.Context(), "u1", casPath, []byte("original-content"), "text/markdown", nil)
		if err != nil {
			t.Fatal(err)
		}
		origKey := domain.ObjectKey("u1", origEv.ObjectID)
		if _, err := f.space.CopyAttachment(t.Context(), "u1", origKey, backupPath, nil); err != nil {
			t.Fatal(err)
		}
		var newSibling domain.EntryView
		var hookErr error
		f.blobs.mu.Lock()
		f.blobs.onPut = func() {
			if derr := f.space.DeleteEntryWithImpact(t.Context(), "u1", casPath, "", false, "", nil); derr != nil {
				hookErr = derr
				return
			}
			newSibling, hookErr = f.space.CopyAttachment(t.Context(), "u1", origKey, casPath, nil)
		}
		f.blobs.mu.Unlock()
		casBody, _ := json.Marshal(map[string]string{
			"content":        "clobber attempt",
			"expected_token": string(origEv.Token),
		})
		casRec := f.do("u1", http.MethodPut, "/cloud-space/entries/"+string(origEv.FileID)+"/content", bytes.NewReader(casBody), "application/json")
		if hookErr != nil {
			t.Fatalf("hook setup failed: %v", hookErr)
		}
		if newSibling.FileID == origEv.FileID || newSibling.Token != origEv.Token {
			t.Fatalf("expected recreated sibling to share token %q with new file_id: orig=%+v new=%+v", origEv.Token, origEv, newSibling)
		}
		if casRec.Code != http.StatusConflict {
			t.Fatalf("PUT with matching token but replaced FileID = %d %s, want 409", casRec.Code, casRec.Body.String())
		}
		after, err := f.space.Stat(t.Context(), "u1", casPath)
		if err != nil {
			t.Fatal(err)
		}
		if after.FileID != newSibling.FileID || after.Version != 1 {
			t.Fatalf("new sibling was clobbered: got %+v, want file_id=%s version=1", after, newSibling.FileID)
		}

		// Path-addressed online edit with expected_file_id also rejects identical
		// entry_token after delete + restore from sibling copy with 409 version_conflict.
		pathCasID := encodeKeyID("u/u1/Documents/cas-fid.md")
		pathCasBody, _ := json.Marshal(map[string]string{
			"content":          "stale path clobber",
			"expected_token":   string(origEv.Token),
			"expected_file_id": string(origEv.FileID),
		})
		pathCasRec := f.do("u1", http.MethodPut, "/cloud-space/entries/"+pathCasID+"/content", bytes.NewReader(pathCasBody), "application/json")
		if pathCasRec.Code != http.StatusConflict {
			t.Fatalf("path-addressed PUT with stale expected_file_id = %d %s, want 409", pathCasRec.Code, pathCasRec.Body.String())
		}
		// FileID-addressed PUT with mismatched expected_file_id in body also returns 409.
		mismatchBody, _ := json.Marshal(map[string]string{
			"content":          "mismatch",
			"expected_token":   string(newSibling.Token),
			"expected_file_id": string(origEv.FileID),
		})
		mismatchRec := f.do("u1", http.MethodPut, "/cloud-space/entries/"+string(newSibling.FileID)+"/content", bytes.NewReader(mismatchBody), "application/json")
		if mismatchRec.Code != http.StatusConflict {
			t.Fatalf("fileID-addressed PUT with mismatched expected_file_id = %d %s, want 409", mismatchRec.Code, mismatchRec.Body.String())
		}
		afterPathCas, err := f.space.Stat(t.Context(), "u1", casPath)
		if err != nil {
			t.Fatal(err)
		}
		if afterPathCas.FileID != newSibling.FileID || afterPathCas.Version != 1 {
			t.Fatalf("new sibling clobbered by path-addressed PUT: %+v", afterPathCas)
		}
	})
}

func TestFileIDDirectDispatchNoPathTOCTOU(t *testing.T) {
	t.Parallel()
	matrix.Run(t, []storepkg.Migrations{filesdata.Migrations()}, func(t *testing.T, db storepkg.DB) {
		f := newFixture(t, db, 1<<20, 1<<20)

		origPath, err := domain.ParsePath("Documents/target.txt")
		if err != nil {
			t.Fatal(err)
		}
		movedPath, err := domain.ParsePath("Documents/target-moved.txt")
		if err != nil {
			t.Fatal(err)
		}
		origEv, err := f.space.Put(t.Context(), "u1", origPath, []byte("secret-original-payload"), "text/plain", nil)
		if err != nil {
			t.Fatal(err)
		}

		// During fileContent sniff -> final read, move origEv to movedPath and place
		// a different file at origPath. Direct FileID dispatch must detect the change
		// with 409 file_changed and never stream the replacement file at origPath.
		var hookErr error
		f.blobs.mu.Lock()
		f.blobs.onOpen = func() {
			if _, merr := f.space.MoveEntry(t.Context(), "u1", origPath, movedPath, "", nil); merr != nil {
				hookErr = merr
				return
			}
			_, hookErr = f.space.Put(t.Context(), "u1", origPath, []byte("UNRELATED-OTHER-FILE"), "text/plain", nil)
		}
		f.blobs.mu.Unlock()
		rec := f.do("u1", http.MethodGet, "/cloud-space/files/"+string(origEv.FileID)+"/content", nil, "")
		if hookErr != nil {
			t.Fatalf("onOpen hook failed: %v", hookErr)
		}
		if rec.Code != http.StatusConflict {
			t.Fatalf("fileContent during move+replace = %d %q, want 409 file_changed", rec.Code, rec.Body.String())
		}

		// Subsequent FileID-addressed content and download-url resolve directly to the
		// moved entry (not the unrelated file now occupying Documents/target.txt).
		okContent := f.do("u1", http.MethodGet, "/cloud-space/files/"+string(origEv.FileID)+"/content", nil, "")
		if okContent.Code != http.StatusOK || okContent.Body.String() != "secret-original-payload" ||
			okContent.Header().Get("X-File-Id") != string(origEv.FileID) {
			t.Fatalf("FileID content after move = %d %q headers=%v", okContent.Code, okContent.Body.String(), okContent.Header())
		}
		dlRec := f.do("u1", http.MethodGet, "/cloud-space/files/"+string(origEv.FileID)+"/download-url", nil, "")
		if dlRec.Code != http.StatusOK {
			t.Fatalf("FileID download-url = %d %s", dlRec.Code, dlRec.Body.String())
		}
		dl := decodeJSON[struct {
			URL    string `json:"url"`
			FileID string `json:"file_id"`
		}](t, dlRec)
		if dl.FileID != string(origEv.FileID) || !strings.Contains(dl.URL, "target-moved.txt") {
			t.Fatalf("FileID download-url = %+v, want file_id=%s and target-moved.txt", dl, origEv.FileID)
		}
	})
}

func TestCloudSpaceUploadConflictRename(t *testing.T) {
	t.Parallel()
	matrix.Run(t, []storepkg.Migrations{filesdata.Migrations()}, func(t *testing.T, db storepkg.DB) {
		f := newFixture(t, db, 1<<20, 1<<20)

		uploadWithConflict := func(dir, filename, conflict string, data []byte) *http.Response {
			t.Helper()
			var buf bytes.Buffer
			mw := multipart.NewWriter(&buf)
			if dir != "" {
				if err := mw.WriteField("path", dir); err != nil {
					t.Fatal(err)
				}
			}
			if conflict != "" {
				if err := mw.WriteField("conflict", conflict); err != nil {
					t.Fatal(err)
				}
			}
			hdr := make(textproto.MIMEHeader)
			hdr.Set("Content-Disposition", `form-data; name="file"; filename="`+filename+`"`)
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
			rec := f.do("u1", http.MethodPost, "/cloud-space/files", &buf, mw.FormDataContentType())
			return rec.Result()
		}
		decodeUpload := func(resp *http.Response) (string, string) {
			t.Helper()
			defer resp.Body.Close()
			if resp.StatusCode != http.StatusCreated {
				t.Fatalf("upload status = %d, want 201", resp.StatusCode)
			}
			var out struct {
				Name string `json:"name"`
				Path string `json:"path"`
			}
			if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
				t.Fatal(err)
			}
			return out.Name, out.Path
		}

		// 1. Sequential conflict=rename picks report.txt, report (1).txt, report (2).txt.
		for i, want := range []struct{ name, path string }{
			{"report.txt", "Downloads/report.txt"},
			{"report (1).txt", "Downloads/report (1).txt"},
			{"report (2).txt", "Downloads/report (2).txt"},
		} {
			name, p := decodeUpload(uploadWithConflict("Downloads", "report.txt", "rename", []byte(fmt.Sprintf("v%d", i))))
			if name != want.name || p != want.path {
				t.Fatalf("upload %d = (%q, %q), want (%q, %q)", i, name, p, want.name, want.path)
			}
		}

		// 2. Default (omitted conflict) still overwrites existing path.
		name, p := decodeUpload(uploadWithConflict("Downloads", "report.txt", "", []byte("overwritten")))
		if name != "report.txt" || p != "Downloads/report.txt" {
			t.Fatalf("default overwrite = (%q, %q)", name, p)
		}

		// 3. Invalid conflict value -> 400.
		badResp := uploadWithConflict("Downloads", "report.txt", "invalid", []byte("x"))
		_ = badResp.Body.Close()
		if badResp.StatusCode != http.StatusBadRequest {
			t.Fatalf("invalid conflict status = %d, want 400", badResp.StatusCode)
		}

		// 4. Concurrent uploads with conflict=rename all succeed with distinct
		//    paths and zero overwrites on both SQLite and PostgreSQL.
		const workers = 6
		paths := make([]string, workers)
		errs := make([]error, workers)
		var wg sync.WaitGroup
		start := make(chan struct{})
		for i := range workers {
			wg.Add(1)
			go func(idx int) {
				defer wg.Done()
				<-start
				var buf bytes.Buffer
				mw := multipart.NewWriter(&buf)
				if err := mw.WriteField("path", "Downloads"); err != nil {
					errs[idx] = err
					return
				}
				if err := mw.WriteField("conflict", "rename"); err != nil {
					errs[idx] = err
					return
				}
				hdr := make(textproto.MIMEHeader)
				hdr.Set("Content-Disposition", `form-data; name="file"; filename="race.txt"`)
				hdr.Set("Content-Type", "text/plain")
				fw, err := mw.CreatePart(hdr)
				if err != nil {
					errs[idx] = err
					return
				}
				if _, err := fw.Write([]byte(fmt.Sprintf("worker-%d", idx))); err != nil {
					errs[idx] = err
					return
				}
				if err := mw.Close(); err != nil {
					errs[idx] = err
					return
				}
				rec := f.do("u1", http.MethodPost, "/cloud-space/files", &buf, mw.FormDataContentType())
				if rec.Code != http.StatusCreated {
					errs[idx] = fmt.Errorf("worker %d status=%d body=%s", idx, rec.Code, rec.Body.String())
					return
				}
				var out struct {
					Path string `json:"path"`
				}
				if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
					errs[idx] = err
					return
				}
				paths[idx] = out.Path
			}(i)
		}
		close(start)
		wg.Wait()
		for i, err := range errs {
			if err != nil {
				t.Fatalf("concurrent worker %d failed: %v", i, err)
			}
		}
		slices.Sort(paths)
		wantPaths := []string{
			"Downloads/race (1).txt",
			"Downloads/race (2).txt",
			"Downloads/race (3).txt",
			"Downloads/race (4).txt",
			"Downloads/race (5).txt",
			"Downloads/race.txt",
		}
		if !slices.Equal(paths, wantPaths) {
			t.Fatalf("concurrent rename paths = %v, want %v", paths, wantPaths)
		}
	})
}
