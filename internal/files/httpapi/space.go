package httpapi

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"path"
	"strconv"
	"strings"
	"time"

	"github.com/mochyai/mochy/internal/files/app"
	"github.com/mochyai/mochy/internal/files/domain"
	"github.com/mochyai/mochy/internal/kernel"
)

// sniffBytes is how much of a file the preview kind and content type are
// sniffed from.
const sniffBytes = domain.SniffBytes

type fileOut struct {
	SessionVersion kernel.Seq         `json:"session_version,omitempty"`
	SessionTree    kernel.TreeID      `json:"session_tree,omitempty"`
	SessionTitle   string             `json:"session_title,omitempty"`
	ID             string             `json:"id"`
	FileID         string             `json:"file_id,omitempty"`
	EntryToken     string             `json:"entry_token,omitempty"`
	Version        int64              `json:"version,omitempty"`
	Name           string             `json:"name"`
	Path           string             `json:"path"`
	IsDir          bool               `json:"is_dir"`
	Size           int64              `json:"size"`
	ContentType    string             `json:"content_type"`
	CreatedAt      string             `json:"created_at"`
	PreviewKind    domain.PreviewKind `json:"preview_kind"`
	Previewable    bool               `json:"previewable"`
}

type listOut struct {
	Files       []fileOut `json:"files"`
	Total       int       `json:"total"`
	Limit       int       `json:"limit"`
	Offset      int       `json:"offset"`
	CurrentPath string    `json:"current_path"`
}

func dirOut(owner kernel.OwnerID, dir domain.Path) fileOut {
	return fileOut{
		ID:          domain.EncodeEntryID(owner, dir.String()+"/"),
		Name:        dir.Base(),
		Path:        dir.String() + "/",
		IsDir:       true,
		PreviewKind: domain.PreviewUnsupported,
	}
}

func entryOut(owner kernel.OwnerID, e domain.EntryView) fileOut {
	pv := domain.PreviewFromName(e.Path.Base())
	return fileOut{
		ID:          domain.EncodeEntryID(owner, e.Path.String()),
		FileID:      string(e.FileID),
		EntryToken:  string(e.Token),
		Version:     e.Version,
		Name:        e.Path.Base(),
		Path:        e.Path.String(),
		Size:        e.Size,
		ContentType: pv.ContentType,
		CreatedAt:   rfc3339(e.Modified),
		PreviewKind: pv.Kind,
		Previewable: pv.Previewable,
	}
}

func folderOut(owner kernel.OwnerID, rel string) fileOut {
	return fileOut{
		ID:          domain.EncodeEntryID(owner, rel+"/"),
		Name:        path.Base(rel),
		Path:        rel + "/",
		IsDir:       true,
		PreviewKind: domain.PreviewUnsupported,
	}
}

// listFiles returns one directory (folders first, then files ordered newest
// first) or, when q is non-empty, all files below the directory whose name
// matches q case-insensitively.
func (d *deps) listFiles(w http.ResponseWriter, r *http.Request) {
	p, ok := principal(w, r)
	if !ok {
		return
	}
	limit := min(intParam(r, "limit", defaultPageSize), maxPageSize)
	offset := intParam(r, "offset", 0)
	current := browsePath(r.URL.Query().Get("path"))
	dir, err := domain.ParseDir(current)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_path", err.Error())
		return
	}
	q := r.URL.Query().Get("q")
	if dir.IsRoot() && q == "" {
		if err := d.space.EnsureDefaultFolders(r.Context(), p.Owner); err != nil {
			d.log.ErrorContext(r.Context(), "files/httpapi: seed default folders", "err", err)
			writeError(w, http.StatusInternalServerError, "storage_error", "failed to list files")
			return
		}
	}
	b, err := d.space.Browse(r.Context(), p.Owner, dir, q)
	if err != nil {
		d.log.ErrorContext(r.Context(), "files/httpapi: list", "err", err)
		writeError(w, http.StatusInternalServerError, "storage_error", "failed to list files")
		return
	}
	total := len(b.Dirs) + len(b.Entries)
	offset = min(offset, total)
	end := min(offset+limit, total)
	dirs := b.Dirs[min(offset, len(b.Dirs)):min(end, len(b.Dirs))]
	page := make([]fileOut, 0, end-offset)
	for _, x := range dirs {
		page = append(page, dirOut(p.Owner, x))
	}
	if dir.String() == "Uploads" && len(dirs) > 0 && d.activity != nil {
		if err := d.labelUploads(r, p.Owner, dirs, page); err != nil {
			d.log.ErrorContext(r.Context(), "files/httpapi: load session titles", "err", err)
		}
	}
	for _, e := range b.Entries[max(0, offset-len(b.Dirs)):max(0, end-len(b.Dirs))] {
		page = append(page, entryOut(p.Owner, e))
	}
	writeJSON(w, http.StatusOK, listOut{
		Files:       page,
		Total:       total,
		Limit:       limit,
		Offset:      offset,
		CurrentPath: current,
	})
}

func (d *deps) labelUploads(r *http.Request, owner kernel.OwnerID, dirs []domain.Path, page []fileOut) error {
	trees, err := d.space.UploadTrees(r.Context(), owner, dirs)
	if err != nil {
		return err
	}
	ids := make([]kernel.TreeID, 0, len(trees))
	for _, id := range trees {
		ids = append(ids, id)
	}
	titles, err := d.activity.TreeTitles(r.Context(), owner, ids)
	for i, dir := range dirs {
		id := trees[dir]
		page[i].SessionTree = id
		page[i].SessionTitle = titles[id].Title
		page[i].SessionVersion = titles[id].Version
	}
	return err
}

// uploadFile stores a multipart upload in the caller's cloud space. By default
// it overwrites any existing entry at the cleaned path; when form field
// conflict=rename is given, it atomically picks a non-colliding filename under
// the owner namespace lock.
func (d *deps) uploadFile(w http.ResponseWriter, r *http.Request) {
	p, ok := principal(w, r)
	if !ok {
		return
	}
	f, ok := d.readMultipartFile(w, r)
	if !ok {
		return
	}
	defer f.Close()
	conflict := strings.TrimSpace(r.FormValue("conflict"))
	if conflict != "" && conflict != "rename" {
		writeError(w, http.StatusBadRequest, codeInvalidInput, "invalid conflict mode")
		return
	}
	dirPath, derr := domain.ParseDir(strings.Trim(f.dir, "/"))
	if derr != nil {
		writeError(w, http.StatusBadRequest, "invalid_path", derr.Error())
		return
	}
	var (
		ev  domain.EntryView
		err error
	)
	if conflict == "rename" {
		ev, err = d.space.PutStreamUnique(r.Context(), p.Owner, dirPath, f.filename, f.body, f.mediaType, nil)
	} else {
		if f.filename == "" || strings.Contains(f.filename, "/") {
			writeError(w, http.StatusBadRequest, "invalid_path", "invalid filename")
			return
		}
		rel := f.filename
		if !dirPath.IsRoot() {
			rel = dirPath.String() + "/" + rel
		}
		target, perr := domain.ParsePath(rel)
		if perr != nil {
			writeError(w, http.StatusBadRequest, "invalid_path", perr.Error())
			return
		}
		ev, err = d.space.PutStream(r.Context(), p.Owner, target, f.body, f.mediaType, nil)
	}
	if errors.Is(err, domain.ErrTooLarge) {
		writeError(w, http.StatusRequestEntityTooLarge, codeTooLarge, fmt.Sprintf("file too large: max %d bytes", d.maxSize))
		return
	}
	if errors.Is(err, domain.ErrProtectedPrefix) {
		writeError(w, http.StatusForbidden, "protected_prefix", err.Error())
		return
	}
	if errors.Is(err, domain.ErrInvalidPath) {
		writeError(w, http.StatusBadRequest, "invalid_path", err.Error())
		return
	}
	if err != nil {
		d.log.ErrorContext(r.Context(), "files/httpapi: cloud-space upload", "err", err)
		writeError(w, http.StatusInternalServerError, codeUploadFailed, "failed to upload file")
		return
	}
	finalRel := ev.Path.String()
	finalName := ev.Path.Base()
	pv := domain.SniffStoredPreview(finalName, f.mediaType, f.sniff)
	writeJSON(w, http.StatusCreated, fileOut{
		ID:          domain.EncodeEntryID(p.Owner, finalRel),
		FileID:      string(ev.FileID),
		EntryToken:  string(ev.Token),
		Version:     ev.Version,
		Name:        finalName,
		Path:        finalRel,
		Size:        f.size,
		ContentType: pv.ContentType,
		CreatedAt:   d.clock.Now().Format(time.RFC3339),
		PreviewKind: pv.Kind,
		Previewable: pv.Previewable,
	})
}

// filePath decodes a file ID owned by p; folder IDs are rejected as 400.
func (d *deps) filePath(w http.ResponseWriter, r *http.Request, p kernel.Principal) (domain.Path, bool) {
	rel, err := decodeKey(p.Owner, r.PathValue("id"))
	switch {
	case errors.Is(err, errBadID):
		writeError(w, http.StatusBadRequest, "invalid_path", err.Error())
		return domain.Path{}, false
	case err != nil:
		writeError(w, http.StatusForbidden, "forbidden", err.Error())
		return domain.Path{}, false
	}
	fp, err := domain.ParsePath(rel)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_path", err.Error())
		return domain.Path{}, false
	}
	return fp, true
}

func (d *deps) deleteFile(w http.ResponseWriter, r *http.Request) {
	p, ok := principal(w, r)
	if !ok {
		return
	}
	force, impactToken := parseForceDelete(r)
	rawID := r.PathValue("id")
	var err error
	if domain.IsFileID(rawID) {
		err = d.space.DeleteEntryByFileIDWithImpact(r.Context(), p.Owner, domain.FileID(rawID), "", force, impactToken, nil)
	} else {
		fp, ok := d.filePath(w, r, p)
		if !ok {
			return
		}
		err = d.space.DeleteEntryWithImpact(r.Context(), p.Owner, fp, "", force, impactToken, nil)
	}
	var conflict *domain.DeleteConflictError
	switch {
	case errors.As(err, &conflict):
		writeDeleteConflict(w, conflict)
		return
	case errors.Is(err, domain.ErrNotFound):
		writeError(w, http.StatusNotFound, "file_not_found", "file not found")
		return
	case errors.Is(err, domain.ErrProtectedPrefix):
		writeError(w, http.StatusForbidden, "protected_prefix", err.Error())
		return
	case err != nil:
		d.log.ErrorContext(r.Context(), "files/httpapi: delete file", "err", err)
		writeError(w, http.StatusInternalServerError, "storage_error", "failed to delete file")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (d *deps) spaceDownloadURL(w http.ResponseWriter, r *http.Request) {
	p, ok := principal(w, r)
	if !ok {
		return
	}
	attachment := r.URL.Query().Get("inline") != "1"
	rawID := r.PathValue("id")
	var (
		s   app.Signed
		ev  domain.EntryView
		err error
	)
	if domain.IsFileID(rawID) {
		s, ev, err = d.space.URLByFileIDWithAttachment(r.Context(), p.Owner, domain.FileID(rawID), attachment)
	} else {
		fp, ok := d.filePath(w, r, p)
		if !ok {
			return
		}
		s, ev, err = d.space.URLWithAttachment(r.Context(), p.Owner, fp, attachment)
	}
	switch {
	case errors.Is(err, domain.ErrNotFound):
		writeError(w, http.StatusNotFound, "file_not_found", "file not found")
		return
	case err != nil:
		d.log.ErrorContext(r.Context(), "files/httpapi: space download url", "err", err)
		writeError(w, http.StatusInternalServerError, codeDownloadURL, "failed to generate download URL")
		return
	}
	ct := ev.MediaType
	if ct == "" {
		ct = domain.PreviewFromName(ev.Path.Base()).ContentType
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"url":          s.URL,
		"expires_in":   d.expiresIn(s),
		"mode":         transferMode(d.space.PublicURLReachable(), s.URL),
		"file_id":      string(ev.FileID),
		"entry_token":  string(ev.Token),
		"version":      ev.Version,
		"size":         ev.Size,
		"content_type": ct,
	})
}

// spaceDownload serves native browser downloads: in direct object-store mode
// it redirects 302 to a presigned attachment URL; in proxy/local mode it
// resolves metadata directly and streams the file as an attachment without
// issuing a signed URL or preview-type rejection.
func (d *deps) spaceDownload(w http.ResponseWriter, r *http.Request) {
	p, ok := principal(w, r)
	if !ok {
		return
	}
	rawID := r.PathValue("id")
	if d.space.PublicURLReachable() {
		var (
			fileID domain.FileID
			fp     domain.Path
			s      app.Signed
			ev     domain.EntryView
			err    error
		)
		if domain.IsFileID(rawID) {
			fileID = domain.FileID(rawID)
			s, ev, err = d.space.URLByFileID(r.Context(), p.Owner, fileID)
			fp = ev.Path
		} else {
			fp, ok = d.filePath(w, r, p)
			if !ok {
				return
			}
			s, ev, err = d.space.URL(r.Context(), p.Owner, fp)
		}
		switch {
		case errors.Is(err, domain.ErrNotFound):
			writeError(w, http.StatusNotFound, "file_not_found", "file not found")
			return
		case err != nil:
			d.log.ErrorContext(r.Context(), "files/httpapi: space download", "err", err)
			writeError(w, http.StatusInternalServerError, codeDownloadURL, "failed to download file")
			return
		}
		if transferMode(true, s.URL) == "direct" {
			h := w.Header()
			h.Set("Cache-Control", "private, no-store")
			h.Set("Referrer-Policy", "no-referrer")
			h.Set("Location", s.URL)
			w.WriteHeader(http.StatusFound)
			return
		}
		var resolved app.ResolvedEntry
		if fileID != "" {
			resolved, err = d.space.ResolveEntryByFileID(r.Context(), p.Owner, fileID)
		} else {
			resolved, err = d.space.ResolveEntry(r.Context(), p.Owner, fp)
		}
		if err != nil {
			d.readError(w, r, err)
			return
		}
		d.streamEntryContent(w, r, p.Owner, fileID, resolved.Path, resolved, true)
		return
	}
	fileID, fp, resolved, ok := d.resolveEntryStat(w, r, p, rawID, false)
	if !ok {
		return
	}
	d.streamEntryContent(w, r, p.Owner, fileID, fp, resolved, true)
}

func (d *deps) resolveEntryStat(w http.ResponseWriter, r *http.Request, p kernel.Principal, rawID string, folderAs415 bool) (domain.FileID, domain.Path, app.ResolvedEntry, bool) {
	if domain.IsFileID(rawID) {
		fileID := domain.FileID(rawID)
		v, err := d.space.ResolveEntryByFileID(r.Context(), p.Owner, fileID)
		if err != nil {
			d.readError(w, r, err)
			return "", domain.Path{}, app.ResolvedEntry{}, false
		}
		return fileID, v.Path, v, true
	}
	var fp domain.Path
	if folderAs415 {
		rel, derr := decodeKey(p.Owner, rawID)
		switch {
		case errors.Is(derr, errBadID):
			writeError(w, http.StatusBadRequest, "invalid_path", derr.Error())
			return "", domain.Path{}, app.ResolvedEntry{}, false
		case derr != nil:
			writeError(w, http.StatusForbidden, "forbidden", "access denied")
			return "", domain.Path{}, app.ResolvedEntry{}, false
		}
		var perr error
		fp, perr = domain.ParsePath(rel)
		if perr != nil {
			writeError(w, http.StatusUnsupportedMediaType, "unsupported_file_node", "folders cannot be previewed")
			return "", domain.Path{}, app.ResolvedEntry{}, false
		}
	} else {
		var ok bool
		fp, ok = d.filePath(w, r, p)
		if !ok {
			return "", domain.Path{}, app.ResolvedEntry{}, false
		}
	}
	v, err := d.space.ResolveEntry(r.Context(), p.Owner, fp)
	if err != nil {
		d.readError(w, r, err)
		return "", domain.Path{}, app.ResolvedEntry{}, false
	}
	return "", fp, v, true
}

// getFile returns a single cloud-space file's metadata from the database
// without reading blob storage or signing any URL.
func (d *deps) getFile(w http.ResponseWriter, r *http.Request) {
	p, ok := principal(w, r)
	if !ok {
		return
	}
	_, _, v, ok := d.resolveEntryStat(w, r, p, r.PathValue("id"), false)
	if !ok {
		return
	}
	writeJSON(w, http.StatusOK, entryOut(p.Owner, v.EntryView))
}

var errChanged = errors.New("file changed while preparing preview; retry the request")

// fileContent streams a cloud-space file for inline preview or attachment
// download (download=1), supporting a single byte range and verifying that the
// entry token and file ID do not change between sniff and body read.
func (d *deps) fileContent(w http.ResponseWriter, r *http.Request) {
	p, ok := principal(w, r)
	if !ok {
		return
	}
	fileID, fp, v, ok := d.resolveEntryStat(w, r, p, r.PathValue("id"), true)
	if !ok {
		return
	}
	d.streamEntryContent(w, r, p.Owner, fileID, fp, v, r.URL.Query().Get("download") == "1")
}

func (d *deps) streamEntryContent(w http.ResponseWriter, r *http.Request, owner kernel.OwnerID, fileID domain.FileID, fp domain.Path, v app.ResolvedEntry, download bool) {
	if exp := strings.TrimSpace(r.URL.Query().Get("entry_token")); exp != "" && string(v.Token) != exp {
		d.readError(w, r, errChanged)
		return
	}
	if v.Size == 0 {
		contentType, disposition, ok := previewResponseType(fp, v.EntryView, nil, download)
		if !ok {
			writeError(w, http.StatusUnsupportedMediaType, "unsupported_preview_type", "file type cannot be previewed")
			return
		}
		rg, rgErr := domain.ParseRange(r.Header.Get("Range"), 0)
		if rgErr != nil {
			writeRangeNotSatisfiable(w, v.EntryView)
			return
		}
		h := w.Header()
		setEntryMetaHeaders(h, v.EntryView)
		setContentHeaders(h, contentType, disposition, fp.Base(), 0)
		w.WriteHeader(rg.Status)
		return
	}
	rg, rgErr := domain.ParseRange(r.Header.Get("Range"), v.Size)
	sniffLen := min(v.Size, int64(sniffBytes))
	if rgErr != nil {
		if !download {
			sample, err := d.readSniff(r.Context(), v, sniffLen)
			if err != nil {
				d.readError(w, r, err)
				return
			}
			if _, _, ok := previewResponseType(fp, v.EntryView, sample, false); !ok {
				writeError(w, http.StatusUnsupportedMediaType, "unsupported_preview_type", "file type cannot be previewed")
				return
			}
		}
		writeRangeNotSatisfiable(w, v.EntryView)
		return
	}
	if r.Method == http.MethodHead || rg.Length == 0 {
		sample, err := d.readSniff(r.Context(), v, sniffLen)
		if err != nil {
			d.readError(w, r, err)
			return
		}
		contentType, disposition, ok := previewResponseType(fp, v.EntryView, sample, download)
		if !ok {
			writeError(w, http.StatusUnsupportedMediaType, "unsupported_preview_type", "file type cannot be previewed")
			return
		}
		if err := d.verifyEntryUnchanged(r.Context(), owner, fileID, fp, v.EntryView); err != nil {
			d.readError(w, r, err)
			return
		}
		h := w.Header()
		setEntryMetaHeaders(h, v.EntryView)
		if rg.Status == http.StatusPartialContent {
			h.Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", rg.Offset, rg.Offset+rg.Length-1, v.Size))
		}
		setContentHeaders(h, contentType, disposition, fp.Base(), rg.Length)
		w.WriteHeader(rg.Status)
		return
	}
	var (
		sample   []byte
		src      io.Reader
		rc       io.ReadCloser
		drainRem int64
		err      error
	)
	if rg.Offset == 0 {
		readLen := max(rg.Length, sniffLen)
		rc, err = d.space.OpenEntry(r.Context(), v, 0, readLen)
		if err != nil {
			d.readError(w, r, err)
			return
		}
		defer rc.Close()
		br := bufio.NewReaderSize(rc, max(32<<10, sniffBytes))
		sample, err = br.Peek(int(sniffLen))
		if err != nil && !errors.Is(err, io.EOF) {
			d.readError(w, r, err)
			return
		}
		src = br
		drainRem = readLen - rg.Length
	} else {
		sample, err = d.readSniff(r.Context(), v, sniffLen)
		if err != nil {
			d.readError(w, r, err)
			return
		}
		rc, err = d.space.OpenEntry(r.Context(), v, rg.Offset, rg.Length)
		if err != nil {
			d.readError(w, r, err)
			return
		}
		defer rc.Close()
		src = rc
	}
	contentType, disposition, ok := previewResponseType(fp, v.EntryView, sample, download)
	if !ok {
		writeError(w, http.StatusUnsupportedMediaType, "unsupported_preview_type", "file type cannot be previewed")
		return
	}
	if err := d.verifyEntryUnchanged(r.Context(), owner, fileID, fp, v.EntryView); err != nil {
		d.readError(w, r, err)
		return
	}
	h := w.Header()
	setEntryMetaHeaders(h, v.EntryView)
	if rg.Status == http.StatusPartialContent {
		h.Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", rg.Offset, rg.Offset+rg.Length-1, v.Size))
	}
	setContentHeaders(h, contentType, disposition, fp.Base(), rg.Length)
	w.WriteHeader(rg.Status)
	if _, err := io.CopyN(w, src, rg.Length); err != nil {
		d.log.WarnContext(r.Context(), "files/httpapi: content cut short", "err", err)
		return
	}
	if drainRem > 0 {
		if _, err := io.CopyN(io.Discard, src, drainRem); err != nil && !errors.Is(err, io.EOF) {
			d.log.WarnContext(r.Context(), "files/httpapi: drain sniff remainder", "err", err)
		}
	}
}

func (d *deps) readSniff(ctx context.Context, v app.ResolvedEntry, sniffLen int64) ([]byte, error) {
	rc, err := d.space.OpenEntry(ctx, v, 0, sniffLen)
	if err != nil {
		return nil, err
	}
	defer rc.Close()
	return io.ReadAll(rc)
}

func (d *deps) verifyEntryUnchanged(ctx context.Context, owner kernel.OwnerID, fileID domain.FileID, fp domain.Path, v domain.EntryView) error {
	var (
		again domain.EntryView
		err   error
	)
	if fileID != "" {
		again, err = d.space.StatByFileID(ctx, owner, fileID)
	} else {
		again, err = d.space.Stat(ctx, owner, fp)
	}
	if err != nil {
		return err
	}
	if again.Token != v.Token || again.FileID != v.FileID {
		return errChanged
	}
	return nil
}

func previewResponseType(fp domain.Path, v domain.EntryView, sample []byte, download bool) (contentType, disposition string, ok bool) {
	pv := domain.SniffStoredPreview(fp.Base(), v.MediaType, sample)
	if !pv.Previewable && !download {
		return "", "", false
	}
	contentType = pv.ContentType
	if pv.Kind == domain.PreviewUnsupported {
		contentType = "application/octet-stream"
	}
	disposition = "inline"
	if download {
		disposition = "attachment"
	}
	return contentType, disposition, true
}

func setEntryMetaHeaders(h http.Header, v domain.EntryView) {
	if v.Token != "" {
		h.Set("X-Entry-Token", string(v.Token))
	}
	if v.FileID != "" {
		h.Set("X-File-Id", string(v.FileID))
	}
}

func writeRangeNotSatisfiable(w http.ResponseWriter, v domain.EntryView) {
	h := w.Header()
	setEntryMetaHeaders(h, v)
	h.Set("Accept-Ranges", "bytes")
	h.Set("Content-Range", fmt.Sprintf("bytes */%d", v.Size))
	writeError(w, http.StatusRequestedRangeNotSatisfiable, "range_not_satisfiable", "invalid or unsupported byte range")
}

func setContentHeaders(h http.Header, contentType, disposition, name string, length int64) {
	h.Set("Content-Type", contentType)
	h.Set("Content-Length", strconv.FormatInt(length, 10))
	h.Set("Content-Disposition", mime.FormatMediaType(disposition, map[string]string{"filename": name}))
	h.Set("Accept-Ranges", "bytes")
	h.Set("Cache-Control", "private, no-store")
	h.Set("X-Content-Type-Options", "nosniff")
}

func (d *deps) readError(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, errChanged):
		writeError(w, http.StatusConflict, "file_changed", errChanged.Error())
	case errors.Is(err, domain.ErrObjectDeleted):
		writeError(w, http.StatusGone, "attachment_deleted", "file was deleted")
	case errors.Is(err, domain.ErrNotFound):
		writeError(w, http.StatusNotFound, "file_not_found", "file not found")
	case errors.Is(err, domain.ErrTooLarge):
		writeError(w, http.StatusRequestEntityTooLarge, "file_too_large", "file exceeds size limit")
	case domain.IsFitLimitError(err), errors.Is(err, domain.ErrImageDecode):
		writeError(w, http.StatusUnprocessableEntity, "invalid_image", "image cannot be fitted for delivery")
	default:
		d.log.ErrorContext(r.Context(), "files/httpapi: read content", "err", err)
		writeError(w, http.StatusInternalServerError, "storage_error", "failed to read file")
	}
}
