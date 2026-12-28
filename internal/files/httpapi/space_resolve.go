package httpapi

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"

	"github.com/mochyai/mochy/internal/files/domain"
	"github.com/mochyai/mochy/internal/resourceuri"
)

const (
	maxResolvePathsBody = 128 << 10
	maxResolvePaths     = 64
)

type resolvePathsRequest struct {
	Paths []string `json:"paths"`
}

type resolvePathsResponse struct {
	Files map[string]fileOut `json:"files"`
}

// resolvePaths serves POST /cloud-space/resolve-paths: a read-only batched
// metadata lookup for up to 64 decoded space-relative paths in one snapshot.
func (d *deps) resolvePaths(w http.ResponseWriter, r *http.Request) {
	p, ok := principal(w, r)
	if !ok {
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxResolvePathsBody)
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	var req resolvePathsRequest
	if err := dec.Decode(&req); err != nil {
		if errors.As(err, new(*http.MaxBytesError)) {
			writeError(w, http.StatusRequestEntityTooLarge, "payload_too_large", "request body too large")
			return
		}
		writeError(w, http.StatusBadRequest, "invalid_request", "invalid JSON body: "+err.Error())
		return
	}
	var extra any
	if err := dec.Decode(&extra); err != io.EOF {
		if errors.As(err, new(*http.MaxBytesError)) {
			writeError(w, http.StatusRequestEntityTooLarge, "payload_too_large", "request body too large")
			return
		}
		writeError(w, http.StatusBadRequest, "invalid_request", "invalid JSON body: trailing data")
		return
	}
	if len(req.Paths) > maxResolvePaths {
		writeError(w, http.StatusBadRequest, "invalid_request", fmt.Sprintf("paths: max %d", maxResolvePaths))
		return
	}
	if len(req.Paths) == 0 {
		writeJSON(w, http.StatusOK, resolvePathsResponse{Files: map[string]fileOut{}})
		return
	}

	seen := make(map[domain.Path]bool, len(req.Paths))
	validPaths := make([]domain.Path, 0, len(req.Paths))
	for _, raw := range req.Paths {
		// Strip only an optional space scheme prefix; preserve spaces,
		// literal percent sequences, and exact segments without path.Clean,
		// URL-decoding, or TrimSpace.
		rel := raw
		if rest, ok := resourceuri.CutSpace(raw); ok {
			rel = rest
		}
		fp, err := domain.ParsePath(rel)
		if err != nil || fp.IsRoot() || domain.IsAgentsPath(fp) {
			continue
		}
		if seen[fp] {
			continue
		}
		seen[fp] = true
		validPaths = append(validPaths, fp)
	}
	if len(validPaths) == 0 {
		writeJSON(w, http.StatusOK, resolvePathsResponse{Files: map[string]fileOut{}})
		return
	}

	entries, err := d.space.Entries(r.Context(), p.Owner, validPaths)
	if err != nil {
		d.log.ErrorContext(r.Context(), "files/httpapi: resolve paths", "err", err)
		writeError(w, http.StatusInternalServerError, "storage_error", "failed to resolve paths")
		return
	}
	files := make(map[string]fileOut, len(entries))
	for _, view := range entries {
		if domain.IsAgentsPath(view.Path) {
			continue
		}
		files[view.Path.String()] = entryOut(p.Owner, view)
	}
	writeJSON(w, http.StatusOK, resolvePathsResponse{Files: files})
}
