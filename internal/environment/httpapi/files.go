package httpapi

import (
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"mime"
	"net/http"
	"path"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/mochyai/mochy/internal/environment/app"
	"github.com/mochyai/mochy/internal/execenv"
	filesdomain "github.com/mochyai/mochy/internal/files/domain"
)

const (
	defaultFileLimit = 100
	maxFileLimit     = 200
	maxDirectoryScan = 10000
	sniffBytes       = filesdomain.SniffBytes
)

type fileEntry struct {
	Name        string                  `json:"name"`
	Path        string                  `json:"path"`
	IsDir       bool                    `json:"is_dir"`
	Size        int64                   `json:"size"`
	ModifiedAt  string                  `json:"modified_at"`
	ContentType string                  `json:"content_type"`
	PreviewKind filesdomain.PreviewKind `json:"preview_kind"`
	Previewable bool                    `json:"previewable"`
}

type fileList struct {
	CurrentPath string      `json:"current_path"`
	ParentPath  string      `json:"parent_path"`
	Entries     []fileEntry `json:"entries"`
	NextCursor  string      `json:"next_cursor"`
	Truncated   bool        `json:"truncated"`
}

func (h handler) listFiles(w http.ResponseWriter, r *http.Request) {
	p, ok := principal(w, r)
	if !ok {
		return
	}
	q := r.URL.Query()
	requested := q.Get("path")
	if requested == "" {
		requested = "/"
	}
	limit := defaultFileLimit
	if n, err := strconv.Atoi(q.Get("limit")); err == nil && n > 0 {
		limit = min(n, maxFileLimit)
	}
	offset, err := decodeCursor(q.Get("cursor"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_path", "invalid directory cursor")
		return
	}
	b, err := h.u.Environments.Browser(r.Context(), p, r.PathValue("id"))
	if err != nil {
		h.fileError(w, r, err)
		return
	}
	entries, truncated, err := b.ListFiles(r.Context(), requested, maxDirectoryScan)
	if err != nil {
		h.fileError(w, r, err)
		return
	}
	slices.SortFunc(entries, func(a, b execenv.BrowseEntry) int {
		if a.IsDir != b.IsDir {
			if a.IsDir {
				return -1
			}
			return 1
		}
		return strings.Compare(a.Name, b.Name)
	})
	offset = min(offset, len(entries))
	end := min(offset+limit, len(entries))
	page := make([]fileEntry, 0, end-offset)
	for _, e := range entries[offset:end] {
		pv := filesdomain.Preview{Kind: filesdomain.PreviewUnsupported, ContentType: "application/octet-stream"}
		if e.IsRegular {
			pv = filesdomain.PreviewFromName(e.Name)
		}
		page = append(page, fileEntry{
			Name:        e.Name,
			Path:        e.Path,
			IsDir:       e.IsDir,
			Size:        e.Size,
			ModifiedAt:  e.ModTime.UTC().Format(time.RFC3339),
			ContentType: pv.ContentType,
			PreviewKind: pv.Kind,
			Previewable: pv.Previewable,
		})
	}
	next := ""
	if end < len(entries) {
		next = base64.RawURLEncoding.EncodeToString([]byte(strconv.Itoa(end)))
	}
	clean := path.Clean(requested)
	parent := ""
	if clean != "/" {
		parent = path.Dir(clean)
	}
	writeJSON(w, http.StatusOK, fileList{
		CurrentPath: clean,
		ParentPath:  parent,
		Entries:     page,
		NextCursor:  next,
		Truncated:   truncated,
	})
}

func decodeCursor(c string) (int, error) {
	if c == "" {
		return 0, nil
	}
	b, err := base64.RawURLEncoding.DecodeString(c)
	if err != nil {
		return 0, err
	}
	n, err := strconv.Atoi(string(b))
	if err != nil || n < 0 {
		return 0, errors.New("invalid cursor")
	}
	return n, nil
}

// fileContent serves an environment file for inline preview or download: its
// content type is sniffed from the first 512 bytes, single byte ranges are
// supported, SVG is served as text/plain, and changes between sniff and stream
// fail with 409 file_changed.
func (h handler) fileContent(w http.ResponseWriter, r *http.Request) {
	p, ok := principal(w, r)
	if !ok {
		return
	}
	requested := r.URL.Query().Get("path")
	b, err := h.u.Environments.Browser(r.Context(), p, r.PathValue("id"))
	if err != nil {
		h.fileError(w, r, err)
		return
	}
	first, err := b.OpenFile(r.Context(), requested)
	if err != nil {
		h.fileError(w, r, err)
		return
	}
	sample, readErr := io.ReadAll(io.LimitReader(first, sniffBytes))
	if closeErr := first.Close(); readErr != nil || closeErr != nil {
		h.logger().ErrorContext(r.Context(), "environment: inspect file content", "read_err", readErr, "close_err", closeErr)
		writeError(w, http.StatusInternalServerError, "file_read_failed", "failed to inspect file content")
		return
	}
	pv := filesdomain.SniffPreview(first.Entry.Name, sample)
	download := r.URL.Query().Get("download") == "1"
	if !pv.Previewable && !download {
		writeError(w, http.StatusUnsupportedMediaType, "unsupported_preview_type", "file type cannot be previewed")
		return
	}
	size := first.Entry.Size
	rg, err := filesdomain.ParseRange(r.Header.Get("Range"), size)
	if err != nil {
		w.Header().Set("Accept-Ranges", "bytes")
		w.Header().Set("Content-Range", fmt.Sprintf("bytes */%d", size))
		writeError(w, http.StatusRequestedRangeNotSatisfiable, "range_not_satisfiable", "invalid or unsupported byte range")
		return
	}
	if !download {
		media := pv.Kind == filesdomain.PreviewImage || pv.Kind == filesdomain.PreviewPDF
		if media && size > filesdomain.MaxMediaPreviewBytes {
			writeError(w, http.StatusRequestEntityTooLarge, "preview_too_large", "media preview exceeds 50 MiB")
			return
		}
		if !media && rg.Length > filesdomain.MaxTextPreviewBytes {
			writeError(w, http.StatusRequestEntityTooLarge, "preview_too_large", "text preview range exceeds 2 MiB")
			return
		}
	}
	f, err := b.OpenFile(r.Context(), requested)
	if err != nil {
		h.fileError(w, r, err)
		return
	}
	defer f.Close()
	if f.Entry.Size != size || !f.Entry.ModTime.Equal(first.Entry.ModTime) {
		writeError(w, http.StatusConflict, "file_changed", "file changed while preparing preview; retry the request")
		return
	}
	if rg.Offset > 0 {
		if _, err := io.CopyN(io.Discard, f, rg.Offset); err != nil {
			h.logger().ErrorContext(r.Context(), "environment: seek file content", "err", err)
			writeError(w, http.StatusInternalServerError, "file_read_failed", "file changed while reading")
			return
		}
	}
	contentType := pv.ContentType
	if pv.Kind == filesdomain.PreviewUnsupported {
		contentType = "application/octet-stream"
	}
	disposition := "inline"
	if download {
		disposition = "attachment"
	}
	hdr := w.Header()
	if rg.Status == http.StatusPartialContent {
		hdr.Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", rg.Offset, rg.Offset+rg.Length-1, size))
	}
	hdr.Set("Content-Type", contentType)
	hdr.Set("Content-Length", strconv.FormatInt(rg.Length, 10))
	hdr.Set("Content-Disposition", mime.FormatMediaType(disposition, map[string]string{"filename": f.Entry.Name}))
	hdr.Set("Accept-Ranges", "bytes")
	hdr.Set("Cache-Control", "private, no-store")
	hdr.Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(rg.Status)
	if _, err := io.CopyN(w, f, rg.Length); err != nil {
		h.logger().WarnContext(r.Context(), "environment: file content cut short", "err", err)
	}
}

func (h handler) fileError(w http.ResponseWriter, r *http.Request, err error) {
	var denied *app.ErrSandboxDenied
	switch {
	case errors.Is(err, app.ErrUnknownEnvironment), errors.Is(err, execenv.ErrNotFound):
		writeError(w, http.StatusNotFound, "container_not_found", "container not found")
	case errors.Is(err, app.ErrSandboxLocked):
		writeError(w, http.StatusForbidden, "sandbox_locked", err.Error())
	case errors.As(err, &denied):
		writeError(w, http.StatusForbidden, "forbidden", "access denied")
	case errors.Is(err, execenv.ErrPathRefused):
		writeError(w, http.StatusBadRequest, "invalid_path", err.Error())
	case errors.Is(err, fs.ErrNotExist):
		writeError(w, http.StatusNotFound, "file_not_found", "file not found")
	case errors.Is(err, execenv.ErrNotRegular):
		writeError(w, http.StatusUnsupportedMediaType, "unsupported_file_node", err.Error())
	case errors.Is(err, app.ErrSandboxNotRunning):
		writeError(w, http.StatusConflict, "container_not_running", "container is not running")
	case errors.Is(err, execenv.ErrOffline):
		writeError(w, http.StatusConflict, "machine_offline", "machine is offline")
	case errors.Is(err, execenv.ErrUnsupported):
		writeError(w, http.StatusNotImplemented, "file_browser_unavailable", "file browsing is unavailable")
	default:
		h.logger().ErrorContext(r.Context(), "environment: file browser", "err", err)
		writeError(w, http.StatusInternalServerError, "file_browser_error", "failed to access environment files")
	}
}
