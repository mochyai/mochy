package httpapi

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"path"
	"strings"
	"time"

	"github.com/mochyai/mochy/internal/execenv"
	filesdomain "github.com/mochyai/mochy/internal/files/domain"
)

type saveToSpaceRequest struct {
	Path        string `json:"path"`
	DestDir     string `json:"dest_dir"`
	Filename    string `json:"filename"`
	ContentType string `json:"content_type"`
	Conflict    string `json:"conflict"`
}

type savedSpaceFileOut struct {
	ID          string                  `json:"id"`
	FileID      string                  `json:"file_id,omitempty"`
	EntryToken  string                  `json:"entry_token,omitempty"`
	Version     int64                   `json:"version,omitempty"`
	Name        string                  `json:"name"`
	Path        string                  `json:"path"`
	IsDir       bool                    `json:"is_dir"`
	Size        int64                   `json:"size"`
	ContentType string                  `json:"content_type"`
	CreatedAt   string                  `json:"created_at"`
	PreviewKind filesdomain.PreviewKind `json:"preview_kind"`
	Previewable bool                    `json:"previewable"`
}

// saveFileToSpace streams an environment file directly into the caller's Cloud
// Space on the server side without relaying the bytes through the browser.
func (h handler) saveFileToSpace(w http.ResponseWriter, r *http.Request) {
	p, ok := principal(w, r)
	if !ok {
		return
	}
	var req saveToSpaceRequest
	if !h.decodeStrict(w, r, &req) {
		return
	}
	reqPath := req.Path
	if reqPath == "" {
		writeError(w, http.StatusBadRequest, "invalid_path", "file path is required")
		return
	}
	conflict := strings.TrimSpace(req.Conflict)
	if conflict != "" && conflict != "rename" {
		writeError(w, http.StatusBadRequest, "invalid_input", "invalid conflict mode")
		return
	}
	dirPath, err := filesdomain.ParseDir(strings.Trim(strings.TrimSpace(req.DestDir), "/"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_path", err.Error())
		return
	}
	filename := req.Filename
	if filename != "" && strings.ContainsAny(filename, "/\\") {
		writeError(w, http.StatusBadRequest, "invalid_path", "invalid filename")
		return
	}

	b, err := h.u.Environments.Browser(r.Context(), p, r.PathValue("id"))
	if err != nil {
		h.fileError(w, r, err)
		return
	}
	bf, err := b.OpenFile(r.Context(), reqPath)
	if err != nil {
		h.fileError(w, r, err)
		return
	}
	defer func() {
		if cerr := bf.Close(); cerr != nil {
			h.logger().WarnContext(r.Context(), "environment: close save-to-space file", "err", cerr)
		}
	}()

	limit := h.uploadLimit()
	if bf.Entry.Size > limit {
		writeError(w, http.StatusRequestEntityTooLarge, "file_too_large", fmt.Sprintf("file too large: max %d bytes", limit))
		return
	}
	if filename == "" {
		filename = bf.Entry.Name
	}
	if filename == "" {
		filename = path.Base(reqPath)
	}

	br := bufio.NewReaderSize(bf, max(sniffBytes, 4096))
	sample, readErr := br.Peek(sniffBytes)
	if readErr != nil && !errors.Is(readErr, io.EOF) {
		if errors.Is(readErr, execenv.ErrVersionConflict) {
			writeError(w, http.StatusConflict, "file_changed", "file changed while saving to cloud space; retry the request")
			return
		}
		h.logger().ErrorContext(r.Context(), "environment: inspect file for save-to-space", "err", readErr)
		writeError(w, http.StatusInternalServerError, "file_read_failed", "failed to inspect environment file")
		return
	}

	mediaType := strings.TrimSpace(req.ContentType)
	if mediaType != "" {
		if _, _, perr := mime.ParseMediaType(mediaType); perr != nil {
			writeError(w, http.StatusBadRequest, "invalid_input", "invalid content_type")
			return
		}
	} else if len(sample) > 0 {
		mediaType = http.DetectContentType(sample)
	} else {
		mediaType = "application/octet-stream"
	}

	ev, err := h.u.Space.SaveReader(r.Context(), p.Owner, dirPath, filename, br, bf.Entry.Size, limit, mediaType, conflict == "rename")
	switch {
	case errors.Is(err, execenv.ErrVersionConflict), errors.Is(err, filesdomain.ErrVersionConflict):
		writeError(w, http.StatusConflict, "file_changed", "file changed while saving to cloud space; retry the request")
		return
	case errors.Is(err, filesdomain.ErrTooLarge):
		writeError(w, http.StatusRequestEntityTooLarge, "file_too_large", fmt.Sprintf("file too large: max %d bytes", limit))
		return
	case errors.Is(err, filesdomain.ErrProtectedPrefix):
		writeError(w, http.StatusForbidden, "protected_prefix", err.Error())
		return
	case errors.Is(err, filesdomain.ErrInvalidPath):
		writeError(w, http.StatusBadRequest, "invalid_path", err.Error())
		return
	case err != nil:
		h.logger().ErrorContext(r.Context(), "environment: save file to cloud space", "err", err)
		writeError(w, http.StatusInternalServerError, "save_failed", "failed to save file to cloud space")
		return
	}

	finalRel := ev.Path.String()
	finalName := ev.Path.Base()
	pv := filesdomain.SniffStoredPreview(finalName, mediaType, sample)
	createdAt := ""
	if !ev.Modified.IsZero() {
		createdAt = ev.Modified.UTC().Format(time.RFC3339)
	}
	writeJSON(w, http.StatusCreated, savedSpaceFileOut{
		ID:          filesdomain.EncodeEntryID(p.Owner, finalRel),
		FileID:      string(ev.FileID),
		EntryToken:  string(ev.Token),
		Version:     ev.Version,
		Name:        finalName,
		Path:        finalRel,
		IsDir:       false,
		Size:        ev.Size,
		ContentType: pv.ContentType,
		CreatedAt:   createdAt,
		PreviewKind: pv.Kind,
		Previewable: pv.Previewable,
	})
}
