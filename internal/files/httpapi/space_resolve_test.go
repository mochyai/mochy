package httpapi_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	filesdata "github.com/mochyai/mochy/internal/files/data"
	"github.com/mochyai/mochy/internal/files/domain"
	fileshttp "github.com/mochyai/mochy/internal/files/httpapi"
	"github.com/mochyai/mochy/internal/identity"
	"github.com/mochyai/mochy/internal/kernel"
	storepkg "github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/storetest/matrix"
)

type countingReadDB struct {
	storepkg.DB
	reads   atomic.Int64
	readErr error
}

func (c *countingReadDB) Read(ctx context.Context, fn func(context.Context, storepkg.Snapshot) error) error {
	c.reads.Add(1)
	if c.readErr != nil {
		return c.readErr
	}
	return c.DB.Read(ctx, fn)
}

type resolvePathsOut struct {
	Files map[string]struct {
		ID          string `json:"id"`
		FileID      string `json:"file_id"`
		EntryToken  string `json:"entry_token"`
		Version     int64  `json:"version"`
		Name        string `json:"name"`
		Path        string `json:"path"`
		IsDir       bool   `json:"is_dir"`
		Size        int64  `json:"size"`
		ContentType string `json:"content_type"`
		CreatedAt   string `json:"created_at"`
		PreviewKind string `json:"preview_kind"`
		Previewable bool   `json:"previewable"`
	} `json:"files"`
}

func TestCloudSpaceResolvePaths(t *testing.T) {
	t.Parallel()
	matrix.Run(t, []storepkg.Migrations{filesdata.Migrations()}, func(t *testing.T, db storepkg.DB) {
		cdb := &countingReadDB{DB: db}
		f := newFixture(t, cdb, 1<<20, 1<<20)
		ctx := t.Context()

		putFile := func(owner kernel.OwnerID, rawPath string, body []byte, mt string) domain.EntryView {
			t.Helper()
			p, err := domain.ParsePath(rawPath)
			if err != nil {
				t.Fatal(err)
			}
			ev, err := f.space.Put(ctx, owner, p, body, mt, nil)
			if err != nil {
				t.Fatal(err)
			}
			return ev
		}

		pdfEv := putFile("u1", "reports/final v1.pdf", []byte("%PDF-1.4\nhello"), "application/pdf")
		pctEv := putFile("u1", "docs/100%20real.txt", []byte("literal percent"), "text/plain")
		uniEv := putFile("u1", "文档/总结.md", []byte("# 标题\n"), "text/markdown")
		putFile("u1", ".agents/memories/secret.md", []byte("private"), "text/markdown")
		putFile("u2", "reports/final v1.pdf", []byte("other owner"), "application/pdf")
		putFile("u2", "private/other.txt", []byte("secret"), "text/plain")
		emptyDir, err := domain.ParsePath("empty-dir")
		if err != nil {
			t.Fatal(err)
		}
		if err := f.space.MakeFolder(ctx, "u1", emptyDir); err != nil {
			t.Fatal(err)
		}

		// 1. Unauthenticated -> 401.
		if rec := f.doJSON("", http.MethodPost, "/cloud-space/resolve-paths", map[string]any{"paths": []string{"reports/final v1.pdf"}}); rec.Code != http.StatusUnauthorized {
			t.Fatalf("unauth status = %d, want 401", rec.Code)
		}

		// 2. Empty paths -> 200 {"files":{}} with 0 SQL read transactions.
		readsBefore := cdb.reads.Load()
		emptyRec := f.doJSON("u1", http.MethodPost, "/cloud-space/resolve-paths", map[string]any{"paths": []string{}})
		if emptyRec.Code != http.StatusOK {
			t.Fatalf("empty paths status = %d %s, want 200", emptyRec.Code, emptyRec.Body.String())
		}
		if cdb.reads.Load() != readsBefore {
			t.Fatalf("empty paths executed %d DB reads, want 0", cdb.reads.Load()-readsBefore)
		}
		if got := decodeJSON[resolvePathsOut](t, emptyRec); got.Files == nil || len(got.Files) != 0 {
			t.Fatalf("empty paths response = %+v, want empty non-nil map", got)
		}

		// 3. Only invalid/root/dir/.agents paths -> 200 {"files":{}} with 0 SQL reads.
		readsBefore = cdb.reads.Load()
		skipOnlyRec := f.doJSON("u1", http.MethodPost, "/cloud-space/resolve-paths", map[string]any{
			"paths": []string{
				"",
				"space:/",
				"/",
				"reports/",
				"space:/reports/",
				"reports/../reports/final v1.pdf",
				"reports/./final v1.pdf",
				".agents",
				".agents/memories/secret.md",
				"space:/.agents/memories/secret.md",
			},
		})
		if skipOnlyRec.Code != http.StatusOK {
			t.Fatalf("invalid-only paths status = %d %s, want 200", skipOnlyRec.Code, skipOnlyRec.Body.String())
		}
		if cdb.reads.Load() != readsBefore {
			t.Fatalf("invalid-only paths executed %d DB reads, want 0", cdb.reads.Load()-readsBefore)
		}
		if got := decodeJSON[resolvePathsOut](t, skipOnlyRec); got.Files == nil || len(got.Files) != 0 {
			t.Fatalf("invalid-only response = %+v, want empty map", got)
		}

		// 4. Batched lookup in 1 read snapshot:
		//    - accepts decoded relative paths and optional "space:/" prefix
		//    - deduplicates identical paths
		//    - does NOT URL-decode (%20 stays literal %20)
		//    - does NOT TrimSpace (" reports/final v1.pdf" does NOT match)
		//    - does NOT path.Clean ("reports/../reports/final v1.pdf" skipped)
		//    - skips dirs, missing files, .agents, and other owners' files
		readsBefore = cdb.reads.Load()
		batchRec := f.doJSON("u1", http.MethodPost, "/cloud-space/resolve-paths", map[string]any{
			"paths": []string{
				"reports/final v1.pdf",
				"space:/reports/final v1.pdf",
				"reports/final%20v1.pdf",
				" reports/final v1.pdf",
				"docs/100%20real.txt",
				"space:/文档/总结.md",
				"reports/../reports/final v1.pdf",
				"empty-dir",
				"empty-dir/",
				"missing/file.txt",
				"private/other.txt",
				".agents/memories/secret.md",
				"space:/.agents/memories/secret.md",
			},
		})
		if batchRec.Code != http.StatusOK {
			t.Fatalf("batch status = %d %s, want 200", batchRec.Code, batchRec.Body.String())
		}
		if reads := cdb.reads.Load() - readsBefore; reads != 1 {
			t.Fatalf("batch resolve executed %d DB read snapshots, want 1", reads)
		}
		got := decodeJSON[resolvePathsOut](t, batchRec)
		if len(got.Files) != 3 {
			t.Fatalf("batch resolved %d files (%+v), want exactly 3", len(got.Files), got.Files)
		}
		pdfOut, ok := got.Files["reports/final v1.pdf"]
		if !ok || pdfOut.FileID != string(pdfEv.FileID) || pdfOut.EntryToken != string(pdfEv.Token) ||
			pdfOut.Version != pdfEv.Version || pdfOut.Name != "final v1.pdf" ||
			pdfOut.Path != "reports/final v1.pdf" || pdfOut.Size != pdfEv.Size ||
			pdfOut.ContentType != "application/pdf" || !pdfOut.Previewable || pdfOut.IsDir || pdfOut.ID == "" {
			t.Fatalf("unexpected pdf fileOut: %+v (ok=%v)", pdfOut, ok)
		}
		pctOut, ok := got.Files["docs/100%20real.txt"]
		if !ok || pctOut.FileID != string(pctEv.FileID) || pctOut.Name != "100%20real.txt" {
			t.Fatalf("literal percent path not preserved: %+v (ok=%v)", pctOut, ok)
		}
		uniOut, ok := got.Files["文档/总结.md"]
		if !ok || uniOut.FileID != string(uniEv.FileID) || uniOut.Name != "总结.md" {
			t.Fatalf("unicode path not preserved: %+v (ok=%v)", uniOut, ok)
		}

		// 5. Count cap: 64 paths -> 200, 65 paths -> 400 invalid_request.
		p64 := make([]string, 64)
		for i := range p64 {
			p64[i] = fmt.Sprintf("missing/file-%d.txt", i)
		}
		if rec := f.doJSON("u1", http.MethodPost, "/cloud-space/resolve-paths", map[string]any{"paths": p64}); rec.Code != http.StatusOK {
			t.Fatalf("64 paths status = %d %s, want 200", rec.Code, rec.Body.String())
		}
		p65 := append(p64, "missing/file-64.txt")
		rec65 := f.doJSON("u1", http.MethodPost, "/cloud-space/resolve-paths", map[string]any{"paths": p65})
		if rec65.Code != http.StatusBadRequest {
			t.Fatalf("65 paths status = %d %s, want 400", rec65.Code, rec65.Body.String())
		}
		if errBody := decodeJSON[struct {
			Error string `json:"error"`
		}](t, rec65); errBody.Error != "invalid_request" {
			t.Fatalf("65 paths error code = %q, want invalid_request", errBody.Error)
		}

		// 6. Body limit: >128 KiB -> 413 payload_too_large.
		oversized := `{"paths":["` + strings.Repeat("a", (128<<10)+1024) + `"]}`
		rec413 := f.do("u1", http.MethodPost, "/cloud-space/resolve-paths", strings.NewReader(oversized), "application/json")
		if rec413.Code != http.StatusRequestEntityTooLarge {
			t.Fatalf("oversized body status = %d %s, want 413", rec413.Code, rec413.Body.String())
		}
		if errBody := decodeJSON[struct {
			Error string `json:"error"`
		}](t, rec413); errBody.Error != "payload_too_large" {
			t.Fatalf("413 error code = %q, want payload_too_large", errBody.Error)
		}

		// 7. Bad JSON / unknown fields / trailing data -> 400 invalid_request.
		for _, bad := range []string{`{"paths":`, `{"paths":[],"extra":1}`, `{"paths":[]}{}`} {
			rec := f.do("u1", http.MethodPost, "/cloud-space/resolve-paths", strings.NewReader(bad), "application/json")
			if rec.Code != http.StatusBadRequest {
				t.Errorf("bad body %q status = %d, want 400", bad, rec.Code)
			}
		}

		// 8. Storage error propagation -> 500 storage_error.
		cdb.readErr = errors.New("db unavailable")
		errRec := f.doJSON("u1", http.MethodPost, "/cloud-space/resolve-paths", map[string]any{"paths": []string{"reports/final v1.pdf"}})
		cdb.readErr = nil
		if errRec.Code != http.StatusInternalServerError {
			t.Fatalf("storage error status = %d %s, want 500", errRec.Code, errRec.Body.String())
		}

		// 9. Route is omitted (404) when Space is nil (Cloud Space disabled).
		disabledMux := http.NewServeMux()
		fileshttp.Register(disabledMux, fileshttp.Config{
			Keys:  f.keys,
			Clock: f.clock,
			Log:   slog.New(slog.NewTextHandler(io.Discard, nil)),
		})
		req := httptest.NewRequest(http.MethodPost, "/cloud-space/resolve-paths", bytes.NewReader([]byte(`{"paths":[]}`)))
		req.Header.Set("Content-Type", "application/json")
		req = req.WithContext(identity.WithPrincipal(req.Context(), kernel.Principal{Owner: "u1"}))
		disabledRec := httptest.NewRecorder()
		disabledMux.ServeHTTP(disabledRec, req)
		if disabledRec.Code != http.StatusNotFound {
			t.Fatalf("disabled cloud space status = %d, want 404", disabledRec.Code)
		}
	})
}
