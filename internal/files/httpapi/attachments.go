package httpapi

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"strings"

	"github.com/mochyai/mochy/internal/files/app"
	"github.com/mochyai/mochy/internal/files/domain"
)

// multipartMemoryCap caps in-memory buffering of multipart uploads; larger
// parts spill to temporary files managed by ParseMultipartForm.
const multipartMemoryCap = 4 << 20

const (
	codeNoFile       = "no_file"
	codeTooLarge     = "file_too_large"
	codeUploadFailed = "upload_failed"
	codeInvalidInput = "invalid_input"
	codeDownloadURL  = "download_url_failed"
)

type presignRequest struct {
	Filename    string `json:"filename"`
	Name        string `json:"name"`
	ContentType string `json:"content_type"`
	Mime        string `json:"mime"`
	Path        string `json:"path"`
	Size        *int64 `json:"size"`
	SHA256      string `json:"sha256"`
	IdemKey     string `json:"idem_key"`
}

type presignResponse struct {
	UploadURL string            `json:"upload_url"`
	SignedURL string            `json:"signed_url"`
	UploadID  string            `json:"upload_id,omitempty"`
	ObjectID  string            `json:"object_id,omitempty"`
	S3Key     string            `json:"s3_key"`
	ExpiresIn int               `json:"expires_in"`
	Headers   map[string]string `json:"headers"`
	Mode      string            `json:"mode"`
}

type commitRequest struct {
	UploadID string `json:"upload_id"`
	ObjectID string `json:"object_id"`
}

type uploadMeta struct {
	Name        string `json:"name"`
	Size        int64  `json:"size"`
	ContentType string `json:"content_type"`
}

type uploadResponse struct {
	ObjectID string     `json:"object_id,omitempty"`
	S3Key    string     `json:"s3_key"`
	Name     string     `json:"name"`
	Mime     string     `json:"mime"`
	Size     int64      `json:"size"`
	Meta     uploadMeta `json:"meta"`
}

// presign mints a signed PUT for a client upload. Accepts both legacy
// filename/content_type and name/mime aliases plus idem_key.
func (d *deps) presign(w http.ResponseWriter, r *http.Request) {
	p, ok := principal(w, r)
	if !ok {
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxJSONBody)
	var req presignRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, codeInvalidInput, "invalid JSON body: "+err.Error())
		return
	}
	filename := req.Filename
	if filename == "" {
		filename = req.Name
	}
	if filename == "" {
		writeError(w, http.StatusBadRequest, codeInvalidInput, "filename is required")
		return
	}
	rawType := req.ContentType
	if rawType == "" {
		rawType = req.Mime
	}
	ct := rawType
	if ct == "" {
		ct = "application/octet-stream"
	}
	var pre app.Presigned
	var err error
	if req.Size == nil && req.SHA256 == "" {
		name := domain.CleanName(filename)
		if name == "" {
			name = "uploaded_file"
		}
		pre, err = d.keys.PresignNamed(r.Context(), p.Owner, req.Path, name, rawType)
	} else {
		hash, herr := domain.ParseContentHash(req.SHA256)
		if req.Size == nil || herr != nil {
			writeError(w, http.StatusBadRequest, codeInvalidInput, "size and sha256 are required for a signed upload")
			return
		}
		pre, err = d.keys.PresignIdem(r.Context(), p.Owner, domain.Declared{
			Size:      *req.Size,
			Hash:      hash,
			MediaType: ct,
			Name:      domain.SanitizeFilename(filename),
		}, strings.TrimSpace(req.IdemKey))
	}
	switch {
	case errors.Is(err, domain.ErrTooLarge):
		writeError(w, http.StatusRequestEntityTooLarge, codeTooLarge, err.Error())
		return
	case errors.Is(err, domain.ErrInvalidDeclaration), errors.Is(err, domain.ErrContentMismatch):
		writeError(w, http.StatusBadRequest, codeInvalidInput, err.Error())
		return
	case err != nil:
		d.log.ErrorContext(r.Context(), "files/httpapi: presign", "err", err)
		writeError(w, http.StatusInternalServerError, codeUploadFailed, "failed to generate presigned upload URL")
		return
	}
	headers := flattenHeaders(pre.Signed.Headers)
	mode := transferMode(d.keys.PublicURLReachable(), pre.Signed.URL)
	objID := string(pre.ObjectID)
	writeJSON(w, http.StatusOK, presignResponse{
		UploadURL: pre.Signed.URL,
		SignedURL: pre.Signed.URL,
		UploadID:  objID,
		ObjectID:  objID,
		S3Key:     pre.Key,
		ExpiresIn: d.expiresIn(pre.Signed),
		Headers:   headers,
		Mode:      mode,
	})
}

// commit verifies an uploaded blob's size and SHA-256 at ObjectKey(owner, id)
// and commits ONE files_objects row without creating any files_entries row yet.
func (d *deps) commit(w http.ResponseWriter, r *http.Request) {
	p, ok := principal(w, r)
	if !ok {
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxJSONBody)
	var req commitRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, codeInvalidInput, "invalid JSON body: "+err.Error())
		return
	}
	rawID := strings.TrimSpace(req.ObjectID)
	if rawID == "" {
		rawID = strings.TrimSpace(req.UploadID)
	}
	if req.ObjectID != "" && req.UploadID != "" && strings.TrimSpace(req.ObjectID) != strings.TrimSpace(req.UploadID) {
		writeError(w, http.StatusBadRequest, codeInvalidInput, "upload_id and object_id must match")
		return
	}
	id, err := domain.ParseObjectID(rawID)
	if err != nil {
		writeError(w, http.StatusBadRequest, codeInvalidInput, "valid object_id or upload_id is required")
		return
	}
	m, err := d.keys.Commit(r.Context(), p.Owner, id)
	switch {
	case errors.Is(err, domain.ErrNotFound):
		writeError(w, http.StatusNotFound, "object_not_found", "upload not found")
		return
	case errors.Is(err, domain.ErrObjectExpired):
		writeError(w, http.StatusGone, "upload_expired", "upload has expired")
		return
	case errors.Is(err, domain.ErrContentMismatch), errors.Is(err, domain.ErrObjectNotReady), errors.Is(err, domain.ErrObjectMisbound):
		writeError(w, http.StatusBadRequest, codeInvalidInput, err.Error())
		return
	case errors.Is(err, domain.ErrTooLarge):
		writeError(w, http.StatusRequestEntityTooLarge, codeTooLarge, err.Error())
		return
	case err != nil:
		d.log.ErrorContext(r.Context(), "files/httpapi: commit", "err", err)
		writeError(w, http.StatusInternalServerError, codeUploadFailed, "failed to commit upload")
		return
	}
	writeJSON(w, http.StatusOK, uploadResponse{
		ObjectID: string(m.ID),
		S3Key:    m.Key,
		Name:     m.Name,
		Mime:     m.MediaType,
		Size:     m.Size,
		Meta:     uploadMeta{Name: m.Name, Size: m.Size, ContentType: m.MediaType},
	})
}

type multipartFile struct {
	name      string
	dir       string
	idemKey   string
	mediaType string
	size      int64
	sniff     []byte
	body      multipart.File
	cleanup   func()
}

func (f multipartFile) Close() {
	if f.body != nil {
		_ = f.body.Close()
	}
	if f.cleanup != nil {
		f.cleanup()
	}
}

// readMultipartFile enforces the configured size cap, parses the multipart
// "file" field with bounded in-memory buffering, cleans the filename, and
// sniffs the media type from its leading bytes without reading the whole file
// into RAM. On failure it writes the HTTP error response and returns ok == false.
// Callers must invoke f.Close() when ok is true.
func (d *deps) readMultipartFile(w http.ResponseWriter, r *http.Request) (multipartFile, bool) {
	maxBytes := d.maxSize
	r.Body = http.MaxBytesReader(w, r.Body, maxBytes+multipartHeadroom)
	if err := r.ParseMultipartForm(min(maxBytes, multipartMemoryCap)); err != nil {
		if mbe := (*http.MaxBytesError)(nil); errors.As(err, &mbe) {
			writeError(w, http.StatusRequestEntityTooLarge, codeTooLarge, fmt.Sprintf("file too large: max %d bytes", maxBytes))
			return multipartFile{}, false
		}
		writeError(w, http.StatusBadRequest, codeNoFile, "failed to parse multipart form: "+err.Error())
		return multipartFile{}, false
	}
	cleanupForm := func() {
		if r.MultipartForm != nil {
			if err := r.MultipartForm.RemoveAll(); err != nil {
				d.log.WarnContext(r.Context(), "files/httpapi: cleanup multipart form", "err", err)
			}
		}
	}
	file, header, err := r.FormFile("file")
	if err != nil {
		cleanupForm()
		writeError(w, http.StatusBadRequest, codeNoFile, "file field is required: "+err.Error())
		return multipartFile{}, false
	}
	// Verify size without buffering the entire payload in memory, and capture
	// the leading sniffBytes for Content-Type and preview detection.
	sniffBuf := make([]byte, sniffBytes)
	sniffN, rerr := io.ReadFull(io.LimitReader(file, maxBytes+1), sniffBuf)
	if rerr != nil && !errors.Is(rerr, io.EOF) && !errors.Is(rerr, io.ErrUnexpectedEOF) {
		_ = file.Close()
		cleanupForm()
		if mbe := (*http.MaxBytesError)(nil); errors.As(rerr, &mbe) {
			writeError(w, http.StatusRequestEntityTooLarge, codeTooLarge, fmt.Sprintf("file too large: max %d bytes", maxBytes))
			return multipartFile{}, false
		}
		d.log.ErrorContext(r.Context(), "files/httpapi: read upload", "err", rerr)
		writeError(w, http.StatusInternalServerError, codeUploadFailed, "failed to read file")
		return multipartFile{}, false
	}
	sniff := sniffBuf[:sniffN]
	rest, cerr := io.Copy(io.Discard, io.LimitReader(file, maxBytes+1-int64(sniffN)))
	if cerr != nil {
		_ = file.Close()
		cleanupForm()
		if mbe := (*http.MaxBytesError)(nil); errors.As(cerr, &mbe) {
			writeError(w, http.StatusRequestEntityTooLarge, codeTooLarge, fmt.Sprintf("file too large: max %d bytes", maxBytes))
			return multipartFile{}, false
		}
		d.log.ErrorContext(r.Context(), "files/httpapi: read upload", "err", cerr)
		writeError(w, http.StatusInternalServerError, codeUploadFailed, "failed to read file")
		return multipartFile{}, false
	}
	size := int64(sniffN) + rest
	if size > maxBytes {
		_ = file.Close()
		cleanupForm()
		writeError(w, http.StatusRequestEntityTooLarge, codeTooLarge, fmt.Sprintf("file too large: max %d bytes", maxBytes))
		return multipartFile{}, false
	}
	if _, serr := file.Seek(0, io.SeekStart); serr != nil {
		_ = file.Close()
		cleanupForm()
		d.log.ErrorContext(r.Context(), "files/httpapi: rewind upload", "err", serr)
		writeError(w, http.StatusInternalServerError, codeUploadFailed, "failed to read file")
		return multipartFile{}, false
	}
	ct := header.Header.Get("Content-Type")
	if ct == "" {
		ct = http.DetectContentType(sniff)
	}
	name := domain.CleanName(header.Filename)
	if name == "" {
		name = "uploaded_file"
	}
	return multipartFile{
		name:      name,
		dir:       r.FormValue("path"),
		idemKey:   strings.TrimSpace(r.FormValue("idem_key")),
		mediaType: ct,
		size:      size,
		sniff:     sniff,
		body:      file,
		cleanup:   cleanupForm,
	}, true
}

// upload stores a multipart file through the server. When idem_key is supplied
// (app-relay fallback for single-write composer uploads), it stores ONE
// committed attachment at ObjectKey(owner, id) with zero space entries until
// message submission binds it. Legacy callers without idem_key preserve
// dual-write behavior when Cloud Space is configured.
func (d *deps) upload(w http.ResponseWriter, r *http.Request) {
	p, ok := principal(w, r)
	if !ok {
		return
	}
	f, ok := d.readMultipartFile(w, r)
	if !ok {
		return
	}
	defer f.Close()
	kind := app.UploadFile
	if _, image := domain.ImageMediaType(f.mediaType); image {
		kind = app.UploadImage
	}
	up := app.UploadRequest{
		Actor:     domain.Actor{Owner: p.Owner},
		Kind:      kind,
		Dir:       f.dir,
		Filename:  f.name,
		MediaType: f.mediaType,
		Body:      f.body,
	}
	var (
		m   app.ObjectMeta
		err error
	)
	switch {
	case f.idemKey != "":
		m, err = d.keys.UploadDraft(r.Context(), up, f.idemKey)
	case d.space != nil:
		m, err = d.space.Upload(r.Context(), up)
	default:
		m, err = d.keys.Upload(r.Context(), up)
	}
	switch {
	case errors.Is(err, domain.ErrTooLarge):
		writeError(w, http.StatusRequestEntityTooLarge, codeTooLarge, fmt.Sprintf("file too large: max %d bytes", d.maxSize))
		return
	case errors.Is(err, domain.ErrContentMismatch):
		writeError(w, http.StatusConflict, codeInvalidInput, err.Error())
		return
	case err != nil:
		d.log.ErrorContext(r.Context(), "files/httpapi: upload", "err", err)
		writeError(w, http.StatusInternalServerError, codeUploadFailed, "failed to upload file")
		return
	}
	mt := f.mediaType
	if mt == "" {
		mt = m.MediaType
	}
	writeJSON(w, http.StatusOK, uploadResponse{
		ObjectID: string(m.ID),
		S3Key:    m.Key,
		Name:     m.Name,
		Mime:     mt,
		Size:     m.Size,
		Meta:     uploadMeta{Name: m.Name, Size: m.Size, ContentType: mt},
	})
}

func (d *deps) downloadURL(w http.ResponseWriter, r *http.Request) {
	p, ok := principal(w, r)
	if !ok {
		return
	}
	key := strings.TrimSpace(r.URL.Query().Get("s3_key"))
	switch {
	case key == "":
		writeError(w, http.StatusBadRequest, codeInvalidInput, "s3_key query parameter is required")
		return
	case !domain.SafeKey(key):
		writeError(w, http.StatusBadRequest, codeInvalidInput, "unsafe s3_key: must not contain '..' or start with '/'")
		return
	}
	s, err := d.keys.Sign(r.Context(), p.Owner, key)
	switch {
	case errors.Is(err, domain.ErrForbiddenKey):
		writeError(w, http.StatusForbidden, "forbidden", "access denied: s3 key does not belong to caller")
		return
	case err != nil:
		d.log.ErrorContext(r.Context(), "files/httpapi: download url", "err", err)
		writeError(w, http.StatusInternalServerError, codeDownloadURL, "failed to generate download URL")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"url": s.URL, "expires_in": d.expiresIn(s)})
}
