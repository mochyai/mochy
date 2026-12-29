package httpapi

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/mochyai/mochy/internal/files/app"
	"github.com/mochyai/mochy/internal/files/domain"
	"github.com/mochyai/mochy/internal/kernel"
)

const (
	// maxPlanBody bounds a batch upload-plan JSON body (up to 1000 items).
	maxPlanBody = 2 << 20
	// maxKeyBytes caps an entry's full owner-scoped object key length.
	maxKeyBytes = 1024

	planUpload    = "upload"
	planUnchanged = "unchanged"
	planRejected  = "rejected"
)

type folderRequest struct {
	Path string `json:"path"`
}

type planFile struct {
	Rel         string `json:"rel"`
	Size        int64  `json:"size"`
	MD5         string `json:"md5,omitempty"`
	SHA256      string `json:"sha256,omitempty"`
	ContentType string `json:"content_type,omitempty"`
}

type planRequest struct {
	Path  string     `json:"path"`
	Files []planFile `json:"files"`
}

type planEntry struct {
	Rel         string            `json:"rel"`
	Status      string            `json:"status"`
	S3Key       string            `json:"s3_key,omitempty"`
	ObjectID    string            `json:"object_id,omitempty"`
	UploadURL   string            `json:"upload_url,omitempty"`
	Headers     map[string]string `json:"headers,omitempty"`
	Mode        string            `json:"mode,omitempty"`
	ContentType string            `json:"content_type,omitempty"`
	Error       string            `json:"error,omitempty"`
}

type planResponse struct {
	Files     []planEntry `json:"files"`
	ExpiresIn int         `json:"expires_in"`
}

func (d *deps) createFolder(w http.ResponseWriter, r *http.Request) {
	p, ok := principal(w, r)
	if !ok {
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxJSONBody)
	var req folderRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, codeInvalidInput, "invalid JSON: "+err.Error())
		return
	}
	rel := strings.Trim(req.Path, "/")
	if strings.TrimSpace(rel) == "" {
		writeError(w, http.StatusBadRequest, "invalid_path", "path is required")
		return
	}
	for _, seg := range strings.Split(rel, "/") {
		if strings.TrimSpace(seg) == "" {
			writeError(w, http.StatusBadRequest, "invalid_path", "folder segment cannot be blank")
			return
		}
	}
	fp, err := domain.ParsePath(rel)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_path", err.Error())
		return
	}
	if err := d.space.MakeFolder(r.Context(), p.Owner, fp); err != nil {
		if errors.Is(err, domain.ErrProtectedPrefix) {
			writeError(w, http.StatusForbidden, "protected_prefix", err.Error())
			return
		}
		d.log.ErrorContext(r.Context(), "files/httpapi: create folder", "err", err)
		writeError(w, http.StatusInternalServerError, "storage_error", "failed to create folder")
		return
	}
	writeJSON(w, http.StatusCreated, folderOut(p.Owner, fp.String()))
}

func (d *deps) deleteFolder(w http.ResponseWriter, r *http.Request) {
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
	force, impactToken := parseForceDelete(r)
	if _, err := d.space.DeleteTreeWithImpact(r.Context(), p.Owner, dir, force, impactToken, nil); err != nil {
		var conflict *domain.DeleteConflictError
		if errors.As(err, &conflict) {
			writeDeleteConflict(w, conflict)
			return
		}
		if errors.Is(err, domain.ErrProtectedPrefix) {
			writeError(w, http.StatusForbidden, "protected_prefix", err.Error())
			return
		}
		d.log.ErrorContext(r.Context(), "files/httpapi: delete folder", "err", err)
		writeError(w, http.StatusInternalServerError, "storage_error", "failed to delete folder")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// uploadPlan compares a client manifest against current entries and mints
// signed server PUT grants under PutPath for items that need uploading.
func (d *deps) uploadPlan(w http.ResponseWriter, r *http.Request) {
	p, ok := principal(w, r)
	if !ok {
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxPlanBody)
	var req planRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, codeInvalidInput, "invalid JSON body: "+err.Error())
		return
	}
	if len(req.Files) == 0 || len(req.Files) > domain.MaxPlanItems {
		writeError(w, http.StatusBadRequest, codeInvalidInput, fmt.Sprintf("files must contain 1-%d entries", domain.MaxPlanItems))
		return
	}
	base := strings.Trim(req.Path, "/")
	if base != "" {
		if _, err := domain.ParsePath(base); err != nil {
			writeError(w, http.StatusBadRequest, "invalid_path", "invalid path")
			return
		}
	}
	out := make([]planEntry, len(req.Files))
	var items []domain.ManifestItem
	var at []int
	for i, f := range req.Files {
		out[i] = planEntry{Rel: f.Rel, Status: planRejected}
		rel := f.Rel
		if base != "" {
			rel = base + "/" + f.Rel
		}
		_, pathErr := domain.ParsePath(rel)
		sum, err := domain.ParseMD5(f.MD5)
		var sha domain.ContentHash
		var shaErr error
		if f.SHA256 != "" {
			sha, shaErr = domain.ParseContentHash(f.SHA256)
		}
		switch {
		case pathErr != nil || strings.HasPrefix(f.Rel, "/"):
			out[i].Error = "invalid path"
		case f.Size < 0 || f.Size > d.maxSize:
			out[i].Error = fmt.Sprintf("file too large: max %d bytes", d.maxSize)
		case err != nil:
			out[i].Error = "md5 must be 32 hex characters"
		case shaErr != nil:
			out[i].Error = "sha256 must be 64 hex characters"
		case len(keyOf(p.Owner, rel)) > maxKeyBytes:
			out[i].Error = "path too long"
		default:
			ct := f.ContentType
			if ct == "" {
				ct = "application/octet-stream"
			}
			items = append(items, domain.ManifestItem{Path: rel, Size: f.Size, Hash: sha, MD5: sum, MediaType: ct})
			at = append(at, i)
		}
	}
	expiresIn := int(d.space.GrantTTL() / time.Second)
	if len(items) > 0 {
		plans, err := d.space.PlanServerUpload(r.Context(), p.Owner, items)
		if err != nil {
			d.log.ErrorContext(r.Context(), "files/httpapi: upload plan", "err", err)
			writeError(w, http.StatusInternalServerError, "storage_error", "failed to plan upload")
			return
		}
		publicReachable := d.space.PublicURLReachable()
		directMin := 0
		for j, pl := range plans {
			out[at[j]] = planOut(p.Owner, req.Files[at[j]].Rel, items[j], pl, publicReachable)
			if pl.Upload != nil {
				if exp := d.expiresIn(pl.Upload.Signed); exp > 0 && (directMin == 0 || exp < directMin) {
					directMin = exp
				}
			}
		}
		if directMin > 0 && (expiresIn <= 0 || directMin < expiresIn) {
			expiresIn = directMin
		}
	}
	writeJSON(w, http.StatusOK, planResponse{
		Files:     out,
		ExpiresIn: expiresIn,
	})
}

func planOut(owner kernel.OwnerID, rel string, it domain.ManifestItem, pl app.ServerPlan, publicReachable bool) planEntry {
	e := planEntry{Rel: rel, S3Key: keyOf(owner, it.Path)}
	switch pl.Item.Verdict {
	case domain.Unchanged:
		e.Status = planUnchanged
	case domain.Upload:
		e.Status = planUpload
		e.ContentType = it.MediaType
		if pl.Upload != nil {
			e.ObjectID = string(pl.Upload.ID)
			e.UploadURL = pl.Upload.Signed.URL
			e.Headers = flattenHeaders(pl.Upload.Signed.Headers)
			e.Mode = transferMode(publicReachable, pl.Upload.Signed.URL)
		} else {
			e.UploadURL = PutPath + pl.Grant
			e.Mode = "proxy"
		}
	default:
		e.Status = planRejected
		e.S3Key = ""
		e.Error = rejection(pl.Item.Reason)
	}
	return e
}

func rejection(err error) string {
	switch {
	case errors.Is(err, domain.ErrTooLarge):
		return "file too large"
	case errors.Is(err, domain.ErrProtectedPrefix), errors.Is(err, domain.ErrNotFound):
		return "access denied"
	default:
		return "invalid path"
	}
}

// putGranted stores the body of an unauthenticated PUT authorized by a signed
// put grant, validating signature, expiry, Content-Type, and upload size.
func (d *deps) putGranted(w http.ResponseWriter, r *http.Request) {
	maxBytes := d.maxSize
	r.Body = http.MaxBytesReader(w, r.Body, maxBytes)
	_, err := d.space.PutGranted(r.Context(), r.PathValue("grant"), r.Header.Get("Content-Type"), r.Body)
	switch {
	case errors.Is(err, app.ErrBadGrant):
		http.Error(w, "invalid or expired upload URL", http.StatusForbidden)
	case errors.Is(err, domain.ErrTooLarge), errors.As(err, new(*http.MaxBytesError)):
		http.Error(w, fmt.Sprintf("file too large: max %d bytes", maxBytes), http.StatusRequestEntityTooLarge)
	case errors.Is(err, io.ErrUnexpectedEOF):
		// Client disconnected mid-body; nothing was stored and this is not a server error.
		http.Error(w, "incomplete upload", http.StatusBadRequest)
	case err != nil:
		d.log.ErrorContext(r.Context(), "files/httpapi: granted upload", "err", err)
		http.Error(w, "upload failed", http.StatusInternalServerError)
	default:
		w.WriteHeader(http.StatusOK)
	}
}
