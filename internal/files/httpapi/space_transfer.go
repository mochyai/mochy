package httpapi

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/mochyai/mochy/internal/files/domain"
)

const maxOnlineEditBytes int64 = 2 << 20

type spaceCommitRequest struct {
	ObjectIDs []string `json:"object_ids"`
}

type spaceCommitResponse struct {
	Files []fileOut `json:"files"`
}

type updateEntryContentRequest struct {
	Content        *string `json:"content"`
	ExpectedToken  string  `json:"expected_token"`
	ExpectedFileID string  `json:"expected_file_id"`
}

func flattenHeaders(h http.Header) map[string]string {
	out := make(map[string]string, len(h))
	for k := range h {
		out[k] = h.Get(k)
	}
	return out
}

func transferMode(publicReachable bool, signedURL string) string {
	if publicReachable && !strings.HasPrefix(signedURL, "/api/blob/") {
		return "direct"
	}
	return "proxy"
}

func (d *deps) spaceCommitUpload(w http.ResponseWriter, r *http.Request) {
	p, ok := principal(w, r)
	if !ok {
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxPlanBody)
	var req spaceCommitRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, codeInvalidInput, "invalid JSON body: "+err.Error())
		return
	}
	if len(req.ObjectIDs) == 0 || len(req.ObjectIDs) > domain.MaxPlanItems {
		writeError(w, http.StatusBadRequest, codeInvalidInput, fmt.Sprintf("1-%d object IDs are required", domain.MaxPlanItems))
		return
	}
	ids := make([]domain.ObjectID, 0, len(req.ObjectIDs))
	for _, raw := range req.ObjectIDs {
		id, err := domain.ParseObjectID(strings.TrimSpace(raw))
		if err != nil {
			writeError(w, http.StatusBadRequest, codeInvalidInput, "valid object_id is required")
			return
		}
		ids = append(ids, id)
	}
	views, err := d.space.CommitEntryUploads(r.Context(), p.Owner, ids)
	switch {
	case errors.Is(err, domain.ErrNotFound):
		writeError(w, http.StatusNotFound, "object_not_found", "upload not found")
		return
	case errors.Is(err, domain.ErrObjectExpired):
		writeError(w, http.StatusGone, "upload_expired", "upload has expired")
		return
	case errors.Is(err, domain.ErrProtectedPrefix):
		writeError(w, http.StatusForbidden, "protected_prefix", err.Error())
		return
	case errors.Is(err, domain.ErrContentMismatch), errors.Is(err, domain.ErrObjectNotReady), errors.Is(err, domain.ErrObjectMisbound):
		writeError(w, http.StatusBadRequest, codeInvalidInput, err.Error())
		return
	case errors.Is(err, domain.ErrTooLarge):
		writeError(w, http.StatusRequestEntityTooLarge, codeTooLarge, err.Error())
		return
	case errors.Is(err, domain.ErrVersionConflict):
		writeError(w, http.StatusConflict, "version_conflict", err.Error())
		return
	case err != nil:
		d.log.ErrorContext(r.Context(), "files/httpapi: space commit upload", "err", err)
		writeError(w, http.StatusInternalServerError, codeUploadFailed, "failed to commit upload")
		return
	}
	files := make([]fileOut, len(views))
	for i, v := range views {
		files[i] = entryOut(p.Owner, v)
	}
	writeJSON(w, http.StatusOK, spaceCommitResponse{Files: files})
}

func (d *deps) updateEntryContent(w http.ResponseWriter, r *http.Request) {
	p, ok := principal(w, r)
	if !ok {
		return
	}
	var (
		cur            domain.EntryView
		expectedFileID domain.FileID
		err            error
	)
	rawID := r.PathValue("id")
	if domain.IsFileID(rawID) {
		expectedFileID = domain.FileID(rawID)
		cur, err = d.space.StatByFileID(r.Context(), p.Owner, expectedFileID)
	} else {
		fp, ok := d.filePath(w, r, p)
		if !ok {
			return
		}
		cur, err = d.space.Stat(r.Context(), p.Owner, fp)
	}
	switch {
	case errors.Is(err, domain.ErrNotFound):
		writeError(w, http.StatusNotFound, "file_not_found", "file not found")
		return
	case err != nil:
		d.log.ErrorContext(r.Context(), "files/httpapi: stat entry for edit", "err", err)
		writeError(w, http.StatusInternalServerError, "storage_error", "failed to load file")
		return
	}
	if domain.IsAgentsPath(cur.Path) {
		writeError(w, http.StatusForbidden, "protected_prefix", "cannot edit protected .agents file")
		return
	}
	maxBytes := min(d.maxSize, maxOnlineEditBytes)
	// Allow JSON escaping headroom (newlines/quotes/unicode) on the HTTP body
	// while enforcing maxBytes strictly on the decoded UTF-8 content below.
	r.Body = http.MaxBytesReader(w, r.Body, maxBytes*2+multipartHeadroom)
	var req updateEntryContentRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		if errors.As(err, new(*http.MaxBytesError)) {
			writeError(w, http.StatusRequestEntityTooLarge, codeTooLarge, fmt.Sprintf("file too large: max %d bytes", maxBytes))
			return
		}
		writeError(w, http.StatusBadRequest, codeInvalidInput, "invalid JSON body: "+err.Error())
		return
	}
	expected := strings.TrimSpace(req.ExpectedToken)
	if req.Content == nil || expected == "" {
		writeError(w, http.StatusBadRequest, codeInvalidInput, "content and expected_token are required")
		return
	}
	reqFileID := domain.FileID(strings.TrimSpace(req.ExpectedFileID))
	if expectedFileID != "" {
		if reqFileID != "" && reqFileID != expectedFileID {
			writeError(w, http.StatusConflict, "version_conflict", "file was modified concurrently")
			return
		}
	} else if reqFileID != "" {
		if cur.FileID != reqFileID {
			writeError(w, http.StatusConflict, "version_conflict", "file was modified concurrently")
			return
		}
		expectedFileID = reqFileID
	} else {
		expectedFileID = cur.FileID
	}
	data := []byte(*req.Content)
	if int64(len(data)) > maxBytes {
		writeError(w, http.StatusRequestEntityTooLarge, codeTooLarge, fmt.Sprintf("file too large: max %d bytes", maxBytes))
		return
	}
	mt := cur.MediaType
	if mt == "" {
		mt = domain.PreviewFromName(cur.Path.Base()).ContentType
	}
	if mt == "" {
		mt = "text/plain; charset=utf-8"
	}
	ev, err := d.space.PutExpectedFile(r.Context(), p.Owner, cur.Path, data, mt, domain.EntryToken(expected), expectedFileID, nil)
	switch {
	case errors.Is(err, domain.ErrVersionConflict):
		writeError(w, http.StatusConflict, "version_conflict", "file was modified concurrently")
		return
	case errors.Is(err, domain.ErrProtectedPrefix):
		writeError(w, http.StatusForbidden, "protected_prefix", err.Error())
		return
	case errors.Is(err, domain.ErrNotFound):
		writeError(w, http.StatusNotFound, "file_not_found", "file not found")
		return
	case errors.Is(err, domain.ErrTooLarge):
		writeError(w, http.StatusRequestEntityTooLarge, codeTooLarge, fmt.Sprintf("file too large: max %d bytes", maxBytes))
		return
	case err != nil:
		d.log.ErrorContext(r.Context(), "files/httpapi: update entry content", "err", err)
		writeError(w, http.StatusInternalServerError, "storage_error", "failed to save file")
		return
	}
	writeJSON(w, http.StatusOK, entryOut(p.Owner, ev))
}
