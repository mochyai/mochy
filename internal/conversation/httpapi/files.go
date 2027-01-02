package httpapi

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/mochyai/mochy/internal/conversation/domain"
	filesapp "github.com/mochyai/mochy/internal/files/app"
	filesdomain "github.com/mochyai/mochy/internal/files/domain"
	"github.com/mochyai/mochy/internal/httpkit"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/resourceuri"
)

type branchFileJSON struct {
	ID          string `json:"id"`
	FileID      string `json:"file_id,omitempty"`
	Ref         string `json:"ref,omitempty"`
	Name        string `json:"name"`
	Path        string `json:"path,omitempty"`
	Mime        string `json:"mime"`
	ContentType string `json:"content_type"`
	Size        int64  `json:"size"`
	Source      string `json:"source"`
	NodeID      string `json:"node_id,omitempty"`
	Deleted     bool   `json:"deleted,omitempty"`
	CreatedAt   string `json:"created_at,omitempty"`
}

type branchFilesResponseJSON struct {
	Files []branchFileJSON `json:"files"`
}

type entryReferenceJSON struct {
	TreeID    string `json:"tree_id"`
	BranchID  string `json:"branch_id"`
	Title     string `json:"title"`
	NodeID    string `json:"node_id"`
	CreatedAt string `json:"created_at"`
}

type entryReferencesResponseJSON struct {
	References []entryReferenceJSON `json:"references"`
}

type saveAttachmentRequestJSON struct {
	BranchID string `json:"branch_id"`
	Ref      string `json:"ref"`
	DestPath string `json:"dest_path"`
	Conflict string `json:"conflict"`
}

type savedFileOutJSON struct {
	ID          string                  `json:"id"`
	FileID      string                  `json:"file_id,omitempty"`
	Name        string                  `json:"name"`
	Path        string                  `json:"path"`
	IsDir       bool                    `json:"is_dir"`
	Size        int64                   `json:"size"`
	ContentType string                  `json:"content_type"`
	CreatedAt   string                  `json:"created_at"`
	PreviewKind filesdomain.PreviewKind `json:"preview_kind"`
	Previewable bool                    `json:"previewable"`
}

// branchFiles serves GET /branches/{id}/files: uploaded, delivered, and
// referenced space files visible on owner's branch.
func (h *handler) branchFiles(w http.ResponseWriter, r *http.Request) {
	o, ok := owner(w, r)
	if !ok {
		return
	}
	b, err := kernel.ParseID[kernel.BranchID](r.PathValue("id"))
	if err != nil {
		h.writeError(w, r, domain.ErrBranchNotFound)
		return
	}
	var refs *filesapp.RefService
	if h.files != nil {
		refs = h.files.Refs()
	} else if h.space != nil {
		refs = h.space.Refs()
	}
	items, err := h.reads.ListBranchFiles(r.Context(), o, b, refs, h.space != nil)
	if err != nil {
		h.writeError(w, r, err)
		return
	}
	if err := h.requireVisibleBranch(r.Context(), o, b); err != nil {
		h.writeError(w, r, err)
		return
	}
	files := make([]branchFileJSON, 0, len(items))
	for _, it := range items {
		files = append(files, branchFileJSON{
			ID:          it.ID,
			FileID:      it.FileID,
			Ref:         it.Ref,
			Name:        it.Name,
			Path:        it.Path,
			Mime:        it.Mime,
			ContentType: it.Mime,
			Size:        it.Size,
			Source:      it.Source,
			NodeID:      string(it.NodeID),
			Deleted:     it.Deleted,
			CreatedAt:   formatRowTime(it.CreatedAt),
		})
	}
	writeJSON(w, http.StatusOK, branchFilesResponseJSON{Files: files})
}

// entryReferences serves GET /cloud-space/entries/{id}/references, combining
// L2 files/app active references with L3 conversation branch titles and
// visibility checks.
func (h *handler) entryReferences(w http.ResponseWriter, r *http.Request) {
	o, ok := owner(w, r)
	if !ok {
		return
	}
	rawID := r.PathValue("id")
	var (
		refs []filesdomain.FileReference
		err  error
	)
	if filesdomain.IsFileID(rawID) {
		refs, err = h.space.ListEntryReferencesByFileID(r.Context(), o, filesdomain.FileID(rawID))
	} else {
		fp, ok := h.decodeSpaceFilePath(w, o, rawID)
		if !ok {
			return
		}
		refs, err = h.space.ListEntryReferences(r.Context(), o, fp)
	}
	if errors.Is(err, filesdomain.ErrNotFound) {
		httpkit.WriteError(w, http.StatusNotFound, "file_not_found", "file not found")
		return
	}
	if err != nil {
		h.writeError(w, r, err)
		return
	}
	if len(refs) == 0 {
		writeJSON(w, http.StatusOK, entryReferencesResponseJSON{References: []entryReferenceJSON{}})
		return
	}
	seen := make(map[kernel.BranchID]struct{}, len(refs))
	branchIDs := make([]kernel.BranchID, 0, len(refs))
	for _, ref := range refs {
		if ref.BranchID == "" {
			continue
		}
		if _, dup := seen[ref.BranchID]; dup {
			continue
		}
		seen[ref.BranchID] = struct{}{}
		branchIDs = append(branchIDs, ref.BranchID)
	}
	var visible map[kernel.BranchID]bool
	if h.branches != nil {
		if v, verr := h.branches.FilterExisting(r.Context(), o, branchIDs); verr == nil {
			visible = v
		} else {
			h.log.WarnContext(r.Context(), "conversation/httpapi: filter visible branches", "err", verr)
			visible = map[kernel.BranchID]bool{}
		}
	}
	visibleIDs := branchIDs
	if h.branches != nil {
		visibleIDs = make([]kernel.BranchID, 0, len(visible))
		for _, id := range branchIDs {
			if visible[id] {
				visibleIDs = append(visibleIDs, id)
			}
		}
	}
	var titles map[kernel.BranchID]string
	if len(visibleIDs) > 0 {
		var terr error
		titles, terr = h.reads.BranchTitles(r.Context(), visibleIDs)
		if terr != nil {
			h.log.WarnContext(r.Context(), "conversation/httpapi: load branch titles", "err", terr)
			titles = map[kernel.BranchID]string{}
		}
	}
	out := make([]entryReferenceJSON, 0, len(refs))
	for _, ref := range refs {
		if h.branches != nil && !visible[ref.BranchID] {
			continue
		}
		out = append(out, entryReferenceJSON{
			TreeID:    ref.RefScope,
			BranchID:  string(ref.BranchID),
			Title:     titles[ref.BranchID],
			NodeID:    string(ref.NodeID),
			CreatedAt: formatRFC3339(ref.CreatedAt),
		})
	}
	writeJSON(w, http.StatusOK, entryReferencesResponseJSON{References: out})
}

// saveAttachment serves POST /cloud-space/save-attachment: authorizes the
// branch attachment (enforcing revocation -> 410 Gone) and saves it to
// space:/dest_path in O(1) metadata for post-convergence objects.
func (h *handler) saveAttachment(w http.ResponseWriter, r *http.Request) {
	o, ok := owner(w, r)
	if !ok {
		return
	}
	var req saveAttachmentRequestJSON
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10))
	if err := dec.Decode(&req); err != nil {
		h.writeError(w, r, fmt.Errorf("%w: %v", errBadRequest, err))
		return
	}
	b, err := kernel.ParseID[kernel.BranchID](strings.TrimSpace(req.BranchID))
	if err != nil {
		h.writeError(w, r, fmt.Errorf("%w: invalid branch_id", errBadRequest))
		return
	}
	parsedRef, err := resourceuri.Parse(strings.TrimSpace(req.Ref))
	if err != nil || parsedRef.Kind != resourceuri.KindAttachment {
		h.writeError(w, r, fmt.Errorf("%w: invalid attachment ref", errBadRequest))
		return
	}
	dst, err := filesdomain.ParsePath(strings.Trim(req.DestPath, "/"))
	if err != nil {
		h.writeError(w, r, fmt.Errorf("%w: invalid dest_path", errBadRequest))
		return
	}
	conflict := strings.TrimSpace(req.Conflict)
	if conflict != "" && conflict != "rename" {
		h.writeError(w, r, fmt.Errorf("%w: invalid conflict mode", errBadRequest))
		return
	}
	ctx := r.Context()
	auth, err := h.reads.AuthorizeAttachmentRef(ctx, o, b, parsedRef.Attachment.Node, parsedRef.Attachment.Index)
	if err != nil {
		h.writeError(w, r, err)
		return
	}
	if err := h.requireVisibleBranch(ctx, o, b); err != nil {
		h.writeError(w, r, err)
		return
	}
	var ev filesdomain.EntryView
	if conflict == "rename" {
		ev, err = h.space.CopyAttachmentUnique(ctx, o, auth.Key, dst, nil)
	} else {
		ev, err = h.space.CopyAttachment(ctx, o, auth.Key, dst, nil)
	}
	if err != nil {
		if errors.Is(err, filesdomain.ErrProtectedPrefix) {
			httpkit.WriteError(w, http.StatusForbidden, "protected_prefix", err.Error())
			return
		}
		if errors.Is(err, filesdomain.ErrInvalidPath) {
			httpkit.WriteError(w, http.StatusBadRequest, "invalid_path", err.Error())
			return
		}
		h.writeError(w, r, err)
		return
	}
	pv := filesdomain.PreviewFromName(ev.Path.Base())
	writeJSON(w, http.StatusCreated, savedFileOutJSON{
		ID:          filesdomain.EncodeEntryID(o, ev.Path.String()),
		FileID:      string(ev.FileID),
		Name:        ev.Path.Base(),
		Path:        ev.Path.String(),
		Size:        ev.Size,
		ContentType: pv.ContentType,
		CreatedAt:   formatRFC3339(ev.Modified),
		PreviewKind: pv.Kind,
		Previewable: pv.Previewable,
	})
}

func (h *handler) decodeSpaceFilePath(w http.ResponseWriter, o kernel.OwnerID, rawID string) (filesdomain.Path, bool) {
	b, err := base64.RawURLEncoding.DecodeString(rawID)
	if err != nil {
		httpkit.WriteError(w, http.StatusBadRequest, "invalid_path", "invalid file id")
		return filesdomain.Path{}, false
	}
	rel, ok := strings.CutPrefix(string(b), filesdomain.OwnerPrefix(o))
	if !ok {
		httpkit.WriteError(w, http.StatusForbidden, "forbidden", "access denied")
		return filesdomain.Path{}, false
	}
	fp, err := filesdomain.ParsePath(rel)
	if err != nil {
		httpkit.WriteError(w, http.StatusBadRequest, "invalid_path", err.Error())
		return filesdomain.Path{}, false
	}
	return fp, true
}

func formatRFC3339(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.UTC().Format(time.RFC3339)
}
