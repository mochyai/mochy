package httpapi

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"mime"
	"net/http"
	"strconv"
	"strings"

	"github.com/mochyai/mochy/internal/conversation/app"
	"github.com/mochyai/mochy/internal/conversation/domain"
	filesapp "github.com/mochyai/mochy/internal/files/app"
	filesdomain "github.com/mochyai/mochy/internal/files/domain"
	"github.com/mochyai/mochy/internal/httpkit"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/resourceuri"
)

// resolvedAttachmentJSON is what one reference shows: either an image with its
// preview (Data only in history, within the response's inline budget) and
// origin key, or a non-image file attachment from attachment:/.
type resolvedAttachmentJSON struct {
	Kind      string `json:"kind,omitempty"`
	Key       string `json:"key,omitempty"`
	FileID    string `json:"file_id,omitempty"`
	Name      string `json:"name,omitempty"`
	Mime      string `json:"mime,omitempty"`
	Size      int64  `json:"size,omitempty"`
	SpacePath string `json:"space_path,omitempty"`
	URL       string `json:"url,omitempty"`
	Data      string `json:"data,omitempty"`
	SourceRef string `json:"source_ref,omitempty"`
	OriginKey string `json:"origin_key,omitempty"`
	ExpiresIn *int   `json:"expires_in,omitempty"`
	Deleted   bool   `json:"deleted,omitempty"`
}

func (h *handler) resolved(ctx context.Context, owner kernel.OwnerID, fallbackBranch kernel.BranchID, a app.ResolvedAttachment, inlineRemaining *int64, deleted map[refCheckKey]bool, pre *presignedImages) resolvedAttachmentJSON {
	attBranch := a.SourceBranch
	if attBranch == "" {
		attBranch = fallbackBranch
	}
	refID := ""
	if attBranch != "" && a.Ref.Valid() {
		refID = filesdomain.FormatConvRefID(attBranch, a.Ref.Node, a.Ref.Index)
	}
	if a.IsFile {
		out := resolvedAttachmentJSON{
			Kind:      "file",
			Key:       a.File.Key,
			FileID:    a.File.FileID,
			Name:      a.File.Name,
			Mime:      a.File.Mime,
			Size:      a.File.Size,
			SpacePath: a.SpacePath,
		}
		if a.Deleted || deleted[refCheckKeyOf(refID, a.File.FileID, a.File.Key)] {
			out.Deleted = true
			return out
		}
		if mt, isImg := filesdomain.ImageMediaType(a.File.Mime); isImg && a.File.Key != "" {
			out.Kind = "image"
			out.Mime = mt
			out.OriginKey = a.File.Key
			p := h.preview(ctx, owner, a.File.Key, inlineRemaining, pre)
			out.URL = p.url
			out.Data = p.data
			out.ExpiresIn = p.expiresIn
		}
		return out
	}
	out := resolvedAttachmentJSON{
		Kind:      "image",
		Key:       a.Image.Key,
		FileID:    a.Image.FileID,
		Mime:      a.Image.Mime,
		Size:      a.Image.Size,
		SpacePath: a.SpacePath,
		SourceRef: a.Image.SourceRef.Format(),
		OriginKey: a.OriginKey,
	}
	if a.Deleted || deleted[refCheckKeyOf(refID, a.Image.FileID, a.Image.Key)] {
		out.Deleted = true
		out.Data = ""
		return out
	}
	p := h.preview(ctx, owner, a.Image.Key, inlineRemaining, pre)
	out.URL = p.url
	out.Data = p.data
	out.ExpiresIn = p.expiresIn
	return out
}

// resolvedByRef is found as a messages response shows it: keyed by the
// reference written lower case, nil when nothing resolved.
func (h *handler) resolvedByRef(ctx context.Context, owner kernel.OwnerID, fallbackBranch kernel.BranchID, found []app.ResolvedAttachment, inlineRemaining *int64, deleted map[refCheckKey]bool, pre *presignedImages) map[string]resolvedAttachmentJSON {
	if len(found) == 0 {
		return nil
	}
	out := make(map[string]resolvedAttachmentJSON, len(found))
	for _, a := range found {
		out[a.Ref.Format()] = h.resolved(ctx, owner, fallbackBranch, a, inlineRemaining, deleted, pre)
	}
	return out
}

// maxResolveRefs bounds the references of one resolve request; a client
// sends more in several.
const maxResolveRefs = 64

type resolveRequestJSON struct {
	Refs []string `json:"refs"`
}

type resolveResponseJSON struct {
	Resolved map[string]resolvedAttachmentJSON `json:"resolved"`
}

// resolveAttachments serves POST /branches/{id}/attachments/resolve: what
// each of 1..64 references resolves to on the branch's path, with a fresh
// URL (or deleted:true when revoked).
func (h *handler) resolveAttachments(w http.ResponseWriter, r *http.Request) {
	o, ok := owner(w, r)
	if !ok {
		return
	}
	b, err := kernel.ParseID[kernel.BranchID](r.PathValue("id"))
	if err != nil {
		h.writeError(w, r, domain.ErrBranchNotFound)
		return
	}
	var req resolveRequestJSON
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&req); err != nil {
		h.writeError(w, r, fmt.Errorf("%w: %v", errBadRequest, err))
		return
	}
	if len(req.Refs) == 0 || len(req.Refs) > maxResolveRefs {
		h.writeError(w, r, fmt.Errorf("%w: refs: want 1..%d, got %d", errBadRequest, maxResolveRefs, len(req.Refs)))
		return
	}
	found, err := h.reads.ResolveAttachments(r.Context(), o, b, attachmentRefs(req.Refs))
	if err != nil {
		h.writeError(w, r, err)
		return
	}
	if err := h.requireVisibleBranch(r.Context(), o, b); err != nil {
		h.writeError(w, r, err)
		return
	}
	var checks []filesapp.RefCheckItem
	for _, a := range found {
		if a.Deleted {
			continue
		}
		attBranch := a.SourceBranch
		if attBranch == "" {
			attBranch = b
		}
		refID := ""
		if attBranch != "" && a.Ref.Valid() {
			refID = filesdomain.FormatConvRefID(attBranch, a.Ref.Node, a.Ref.Index)
		}
		if a.IsFile {
			if a.File.Key == "" {
				continue
			}
			checks = append(checks, filesapp.RefCheckItem{RefID: refID, FileID: filesdomain.FileID(a.File.FileID), Key: a.File.Key})
			continue
		}
		if a.Image.Key == "" {
			continue
		}
		checks = append(checks, filesapp.RefCheckItem{RefID: refID, FileID: filesdomain.FileID(a.Image.FileID), Key: a.Image.Key})
	}
	deleted, err := h.batchCheckItems(r.Context(), o, checks)
	if err != nil {
		h.writeError(w, r, err)
		return
	}
	pre := h.batchSignImageKeys(r.Context(), o, collectResolvedImageKeys(b, found, deleted))
	out := resolveResponseJSON{Resolved: h.resolvedByRef(r.Context(), o, b, found, nil, deleted, pre)}
	if out.Resolved == nil {
		out.Resolved = map[string]resolvedAttachmentJSON{}
	}
	writeJSON(w, http.StatusOK, out)
}

// attachmentContent streams an authorized branch attachment (image inline,
// PDF inline when ?inline=1 is requested, other non-image files as attachment),
// supporting HTTP byte Range requests (206 Partial Content). Revoked/deleted
// attachments return 410 Gone before touching storage or caches.
func (h *handler) attachmentContent(w http.ResponseWriter, r *http.Request) {
	o, ok := owner(w, r)
	if !ok {
		return
	}
	b, err := kernel.ParseID[kernel.BranchID](r.PathValue("id"))
	if err != nil {
		h.writeError(w, r, domain.ErrBranchNotFound)
		return
	}
	p, err := resourceuri.Parse(r.URL.Query().Get("ref"))
	if err != nil || p.Kind != resourceuri.KindAttachment {
		h.writeError(w, r, errBadRequest)
		return
	}
	ctx := r.Context()
	auth, err := h.reads.AuthorizeAttachmentRef(ctx, o, b, p.Attachment.Node, p.Attachment.Index)
	if err != nil {
		h.writeError(w, r, err)
		return
	}
	if err := h.requireVisibleBranch(ctx, o, b); err != nil {
		h.writeError(w, r, err)
		return
	}
	if h.files == nil {
		h.writeError(w, r, app.ErrImageNotFound)
		return
	}
	openKey := auth.Key
	if auth.IsImage && auth.Image.Key != "" {
		openKey = auth.Image.Key
	}
	isImage := auth.IsImage
	attName := auth.Name
	attMime := auth.Mime

	m, err := h.files.ResolveObject(ctx, o, openKey)
	if err != nil {
		h.writeError(w, r, err)
		return
	}
	size := m.Size
	rangeHdr := r.Header.Get("Range")
	headers := w.Header()

	if size == 0 {
		if isImage {
			h.writeError(w, r, app.ErrImageNotFound)
			return
		}
		setAttachmentHeaders(headers, r, m.ObjectMeta, false, attName, attMime, nil)
		rg, rerr := filesdomain.ParseRange(rangeHdr, 0)
		if rerr != nil {
			headers.Set("Accept-Ranges", "bytes")
			headers.Set("Content-Range", "bytes */0")
			httpkit.WriteError(w, http.StatusRequestedRangeNotSatisfiable, "range_not_satisfiable", "invalid or unsupported byte range")
			return
		}
		setAttachmentTransferHeaders(headers, rg, 0)
		w.WriteHeader(rg.Status)
		return
	}

	rg, rerr := filesdomain.ParseRange(rangeHdr, size)
	sniffLen := min(int64(512), size)
	needSniff := isImage || attMime == ""
	readSniff := func() ([]byte, error) {
		rc, oerr := h.files.OpenResolved(ctx, m, 0, sniffLen)
		if oerr != nil {
			return nil, oerr
		}
		defer rc.Close()
		return io.ReadAll(io.LimitReader(rc, sniffLen))
	}

	if rerr != nil {
		if needSniff {
			sample, serr := readSniff()
			if serr != nil {
				h.writeError(w, r, serr)
				return
			}
			if isImage {
				if _, ok := filesdomain.ImageMediaType(http.DetectContentType(sample)); !ok {
					h.writeError(w, r, app.ErrImageNotFound)
					return
				}
			}
		}
		headers.Set("Accept-Ranges", "bytes")
		headers.Set("Content-Range", fmt.Sprintf("bytes */%d", size))
		httpkit.WriteError(w, http.StatusRequestedRangeNotSatisfiable, "range_not_satisfiable", "invalid or unsupported byte range")
		return
	}

	if r.Method == http.MethodHead || rg.Length == 0 {
		var sample []byte
		if needSniff {
			sample, err = readSniff()
			if err != nil {
				h.writeError(w, r, err)
				return
			}
		}
		if !setAttachmentHeaders(headers, r, m.ObjectMeta, isImage, attName, attMime, sample) {
			h.writeError(w, r, app.ErrImageNotFound)
			return
		}
		setAttachmentTransferHeaders(headers, rg, size)
		w.WriteHeader(rg.Status)
		return
	}

	if rg.Offset == 0 {
		readLen := rg.Length
		if needSniff {
			readLen = max(readLen, sniffLen)
		}
		rc, oerr := h.files.OpenResolved(ctx, m, 0, readLen)
		if oerr != nil {
			h.writeError(w, r, oerr)
			return
		}
		defer rc.Close()
		br := bufio.NewReader(rc)
		var sample []byte
		if needSniff {
			sample, err = br.Peek(int(sniffLen))
			if err != nil && err != io.EOF {
				h.writeError(w, r, err)
				return
			}
		}
		if !setAttachmentHeaders(headers, r, m.ObjectMeta, isImage, attName, attMime, sample) {
			h.writeError(w, r, app.ErrImageNotFound)
			return
		}
		setAttachmentTransferHeaders(headers, rg, size)
		w.WriteHeader(rg.Status)
		if _, err := io.CopyN(w, br, rg.Length); err != nil {
			h.log.WarnContext(ctx, "conversation/httpapi: attachment cut short", "err", err)
			return
		}
		if rem := readLen - rg.Length; rem > 0 {
			if _, err := io.CopyN(io.Discard, br, rem); err != nil && err != io.EOF {
				h.log.WarnContext(ctx, "conversation/httpapi: drain attachment sample remainder", "err", err)
			}
		}
		return
	}

	var sample []byte
	if needSniff {
		sample, err = readSniff()
		if err != nil {
			h.writeError(w, r, err)
			return
		}
	}
	if !setAttachmentHeaders(headers, r, m.ObjectMeta, isImage, attName, attMime, sample) {
		h.writeError(w, r, app.ErrImageNotFound)
		return
	}
	rangeBody, oerr := h.files.OpenResolved(ctx, m, rg.Offset, rg.Length)
	if oerr != nil {
		h.writeError(w, r, oerr)
		return
	}
	defer rangeBody.Close()
	setAttachmentTransferHeaders(headers, rg, size)
	w.WriteHeader(rg.Status)
	if _, err := io.CopyN(w, rangeBody, rg.Length); err != nil {
		h.log.WarnContext(ctx, "conversation/httpapi: attachment range cut short", "err", err)
	}
}

func setAttachmentHeaders(headers http.Header, r *http.Request, m filesapp.ObjectMeta, isImage bool, attName, attMime string, sample []byte) bool {
	if isImage {
		mt, ok := filesdomain.ImageMediaType(http.DetectContentType(sample))
		if !ok {
			return false
		}
		headers.Set("Content-Type", mt)
		headers.Set("Content-Disposition", "inline")
		return true
	}
	name := attName
	if name == "" {
		name = m.Name
	}
	if name == "" {
		name = "attachment"
	}
	ct := safeAttachmentContentType(attMime, sample)
	disp := "attachment"
	if ct == "application/pdf" && (r.URL.Query().Get("inline") == "1" || r.URL.Query().Get("inline") == "true") {
		disp = "inline"
	}
	headers.Set("Content-Type", ct)
	headers.Set("Content-Disposition", mime.FormatMediaType(disp, map[string]string{"filename": name}))
	return true
}

func setAttachmentTransferHeaders(headers http.Header, rg filesdomain.ByteRange, size int64) {
	if rg.Status == http.StatusPartialContent {
		headers.Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", rg.Offset, rg.Offset+rg.Length-1, size))
	}
	headers.Set("Accept-Ranges", "bytes")
	headers.Set("Content-Length", strconv.FormatInt(rg.Length, 10))
	headers.Set("Cache-Control", "private, no-store")
	headers.Set("X-Content-Type-Options", "nosniff")
	headers.Set("Content-Security-Policy", "sandbox; default-src 'none'")
}

func safeAttachmentContentType(declared string, sample []byte) string {
	raw := declared
	if raw == "" && len(sample) > 0 {
		raw = http.DetectContentType(sample)
	}
	if mt, _, err := mime.ParseMediaType(raw); err == nil {
		if _, image := filesdomain.ImageMediaType(mt); image || mt == "application/pdf" || mt == "text/plain" ||
			strings.HasPrefix(mt, "audio/") || strings.HasPrefix(mt, "video/") {
			return mt
		}
	}
	return "application/octet-stream"
}

// attachmentRefs are the attachment references among raw, each once.
func attachmentRefs(raw []string) []resourceuri.AttachmentRef {
	var out []resourceuri.AttachmentRef
	seen := make(map[resourceuri.AttachmentRef]bool, len(raw))
	for _, s := range raw {
		p, err := resourceuri.Parse(s)
		if err != nil || p.Kind != resourceuri.KindAttachment || seen[p.Attachment] {
			continue
		}
		seen[p.Attachment] = true
		out = append(out, p.Attachment)
	}
	return out
}
