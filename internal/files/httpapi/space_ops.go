package httpapi

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	"github.com/mochyai/mochy/internal/files/app"
	"github.com/mochyai/mochy/internal/files/domain"
	"github.com/mochyai/mochy/internal/httpkit"
	"github.com/mochyai/mochy/internal/kernel"
)

type moveRequest struct {
	DestPath string `json:"dest_path"`
}

type moveFolderResponse struct {
	Path       string  `json:"path"`
	MovedCount int     `json:"moved_count"`
	Folder     fileOut `json:"folder"`
}

type deleteConflictJSON struct {
	httpkit.ErrorBody
	Impact domain.DeleteImpact `json:"impact"`
}

// resolveFilePath resolves either a logical FileID ("f_...") or a legacy
// base64url path-encoded ID to the entry's current path.
func (d *deps) resolveFilePath(w http.ResponseWriter, r *http.Request, p kernel.Principal) (domain.Path, bool) {
	rawID := r.PathValue("id")
	if domain.IsFileID(rawID) {
		ev, err := d.space.StatByFileID(r.Context(), p.Owner, domain.FileID(rawID))
		switch {
		case errors.Is(err, domain.ErrNotFound):
			writeError(w, http.StatusNotFound, "file_not_found", "file not found")
			return domain.Path{}, false
		case err != nil:
			d.log.ErrorContext(r.Context(), "files/httpapi: resolve file id", "err", err)
			writeError(w, http.StatusInternalServerError, "storage_error", "failed to resolve file")
			return domain.Path{}, false
		}
		return ev.Path, true
	}
	return d.filePath(w, r, p)
}

func writeDeleteConflict(w http.ResponseWriter, ce *domain.DeleteConflictError) {
	code := "delete_confirmation_required"
	if ce.Drifted {
		code = "delete_impact_changed"
	}
	msg := ce.Error()
	if strings.TrimSpace(msg) == "" {
		msg = http.StatusText(http.StatusConflict)
	}
	writeJSON(w, http.StatusConflict, deleteConflictJSON{
		ErrorBody: httpkit.ErrorBody{Code: code, Message: msg},
		Impact:    ce.Impact,
	})
}

func parseForceDelete(r *http.Request) (force bool, impactToken string) {
	q := r.URL.Query()
	force = q.Get("force") == "true" || q.Get("force") == "1"
	impactToken = strings.TrimSpace(q.Get("impact_token"))
	return force, impactToken
}

func (d *deps) moveEntry(w http.ResponseWriter, r *http.Request) {
	p, ok := principal(w, r)
	if !ok {
		return
	}
	rawID := r.PathValue("id")
	var src domain.Path
	var expectedFileID domain.FileID
	if domain.IsFileID(rawID) {
		expectedFileID = domain.FileID(rawID)
	} else {
		var ok bool
		src, ok = d.filePath(w, r, p)
		if !ok {
			return
		}
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxJSONBody)
	var req moveRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, codeInvalidInput, "invalid JSON: "+err.Error())
		return
	}
	dst, err := domain.ParsePath(strings.Trim(req.DestPath, "/"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_path", err.Error())
		return
	}
	moved, err := d.space.MoveEntryWithOptions(r.Context(), p.Owner, src, dst, app.MoveOptions{ExpectedFileID: expectedFileID}, nil)
	switch {
	case errors.Is(err, domain.ErrNotFound):
		writeError(w, http.StatusNotFound, "file_not_found", "file not found")
		return
	case errors.Is(err, domain.ErrVersionConflict):
		writeError(w, http.StatusConflict, "conflict", "destination already exists or file changed")
		return
	case errors.Is(err, domain.ErrProtectedPrefix):
		writeError(w, http.StatusForbidden, "protected_prefix", err.Error())
		return
	case errors.Is(err, domain.ErrInvalidPath):
		writeError(w, http.StatusBadRequest, "invalid_path", err.Error())
		return
	case err != nil:
		d.log.ErrorContext(r.Context(), "files/httpapi: move entry", "err", err)
		writeError(w, http.StatusInternalServerError, "storage_error", "failed to move file")
		return
	}
	writeJSON(w, http.StatusOK, entryOut(p.Owner, moved))
}

func (d *deps) moveFolder(w http.ResponseWriter, r *http.Request) {
	p, ok := principal(w, r)
	if !ok {
		return
	}
	rel, err := decodeKey(p.Owner, r.PathValue("id"))
	switch {
	case errors.Is(err, errBadID):
		writeError(w, http.StatusBadRequest, "invalid_path", err.Error())
		return
	case err != nil:
		writeError(w, http.StatusForbidden, "forbidden", err.Error())
		return
	}
	srcDir, err := domain.ParseDir(rel)
	if err != nil || srcDir.IsRoot() {
		writeError(w, http.StatusBadRequest, "invalid_path", "invalid folder path")
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxJSONBody)
	var req moveRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, codeInvalidInput, "invalid JSON: "+err.Error())
		return
	}
	dstDir, err := domain.ParseDir(strings.Trim(req.DestPath, "/"))
	if err != nil || dstDir.IsRoot() {
		writeError(w, http.StatusBadRequest, "invalid_path", "invalid destination folder path")
		return
	}
	movedCount, err := d.space.MoveTree(r.Context(), p.Owner, srcDir, dstDir, nil)
	switch {
	case errors.Is(err, domain.ErrNotFound):
		writeError(w, http.StatusNotFound, "folder_not_found", "folder not found")
		return
	case errors.Is(err, domain.ErrVersionConflict):
		writeError(w, http.StatusConflict, "conflict", "destination folder already exists or is not empty")
		return
	case errors.Is(err, domain.ErrProtectedPrefix):
		writeError(w, http.StatusForbidden, "protected_prefix", err.Error())
		return
	case errors.Is(err, domain.ErrInvalidPath):
		writeError(w, http.StatusBadRequest, "invalid_path", err.Error())
		return
	case err != nil:
		d.log.ErrorContext(r.Context(), "files/httpapi: move folder", "err", err)
		writeError(w, http.StatusInternalServerError, "storage_error", "failed to move folder")
		return
	}
	writeJSON(w, http.StatusOK, moveFolderResponse{
		Path:       dstDir.String() + "/",
		MovedCount: movedCount,
		Folder:     folderOut(p.Owner, dstDir.String()),
	})
}

func (d *deps) entryDeleteImpact(w http.ResponseWriter, r *http.Request) {
	p, ok := principal(w, r)
	if !ok {
		return
	}
	rawID := r.PathValue("id")
	var impact domain.DeleteImpact
	var err error
	if domain.IsFileID(rawID) {
		impact, err = d.space.DeleteImpactByFileID(r.Context(), p.Owner, domain.FileID(rawID))
	} else {
		fp, ok := d.filePath(w, r, p)
		if !ok {
			return
		}
		impact, err = d.space.DeleteImpact(r.Context(), p.Owner, fp, false)
	}
	switch {
	case errors.Is(err, domain.ErrNotFound):
		writeError(w, http.StatusNotFound, "file_not_found", "file not found")
		return
	case err != nil:
		d.log.ErrorContext(r.Context(), "files/httpapi: entry delete impact", "err", err)
		writeError(w, http.StatusInternalServerError, "storage_error", "failed to inspect delete impact")
		return
	}
	writeJSON(w, http.StatusOK, impact)
}

func (d *deps) folderDeleteImpact(w http.ResponseWriter, r *http.Request) {
	p, ok := principal(w, r)
	if !ok {
		return
	}
	rel, err := decodeKey(p.Owner, r.PathValue("id"))
	switch {
	case errors.Is(err, errBadID):
		writeError(w, http.StatusBadRequest, "invalid_path", err.Error())
		return
	case err != nil:
		writeError(w, http.StatusForbidden, "forbidden", err.Error())
		return
	}
	dir, err := domain.ParseDir(rel)
	if err != nil || dir.IsRoot() {
		writeError(w, http.StatusBadRequest, "invalid_path", "invalid folder path")
		return
	}
	impact, err := d.space.DeleteImpact(r.Context(), p.Owner, dir, true)
	if err != nil {
		d.log.ErrorContext(r.Context(), "files/httpapi: folder delete impact", "err", err)
		writeError(w, http.StatusInternalServerError, "storage_error", "failed to inspect delete impact")
		return
	}
	writeJSON(w, http.StatusOK, impact)
}
