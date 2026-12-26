package httpapi

import (
	"context"
	"encoding/base64"
	"fmt"

	"github.com/mochyai/mochy/internal/conversation/app"
	"github.com/mochyai/mochy/internal/conversation/domain"
	filesapp "github.com/mochyai/mochy/internal/files/app"
	filesdomain "github.com/mochyai/mochy/internal/files/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/msg/wire"
	"github.com/mochyai/mochy/internal/resourceuri"
)

// encodeRows is rows as history shows them, each assistant row with what
// the references in its text reach (app.RowAttachments).
func (h *handler) encodeRows(ctx context.Context, owner kernel.OwnerID, rows []domain.Row) ([]rowJSON, error) {
	return h.encodeRowWindow(ctx, owner, rows, 0, len(rows))
}

type orderedNode struct {
	parts  wire.Parts
	branch kernel.BranchID
	ord    domain.PathOrd
	hasOrd bool
}

// canonicalImageRoot follows img.SourceRef iteratively through byID to the
// canonical root image (enforcing strict srcOrd < curOrd when enforceOrd is
// true, with cycle protection). Returns ok=true only when at least one hop
// resolved to an ancestor image.
func canonicalImageRoot(byID map[kernel.NodeID]orderedNode, nodeID kernel.NodeID, attachIdx int, img wire.Image, enforceOrd bool) (refCheckKey, bool) {
	if img.SourceRef.IsZero() || len(byID) == 0 {
		return refCheckKey{}, false
	}
	curNode := byID[nodeID]
	curOrd, curHasOrd := curNode.ord, curNode.hasOrd
	curImg := img
	var (
		rootBranch kernel.BranchID
		rootRef    resourceuri.AttachmentRef
		rootImg    wire.Image
		resolved   bool
	)
	seen := map[resourceuri.AttachmentRef]bool{{Node: nodeID, Index: attachIdx}: true}
	for !curImg.SourceRef.IsZero() {
		nextRef := curImg.SourceRef
		if seen[nextRef] {
			break
		}
		seen[nextRef] = true
		src, ok := byID[nextRef.Node]
		if !ok {
			break
		}
		if enforceOrd && (!curHasOrd || !src.hasOrd || src.ord.Compare(curOrd) >= 0) {
			break
		}
		simg, ok := wire.ImagePartAt(src.parts, nextRef.Index)
		if !ok || simg.Key == "" {
			break
		}
		rootBranch, rootRef, rootImg, resolved = src.branch, nextRef, simg, true
		curImg, curOrd, curHasOrd = simg, src.ord, src.hasOrd
	}
	if !resolved {
		return refCheckKey{}, false
	}
	refID := ""
	if rootBranch != "" && rootRef.Valid() {
		refID = filesdomain.FormatConvRefID(rootBranch, rootRef.Node, rootRef.Index)
	}
	return refCheckKey{refID: refID, fileID: filesdomain.FileID(rootImg.FileID), key: rootImg.Key}, true
}

// encodeBranchWindow encodes a bounded BranchWindow using its fetched visible
// ancestors for cross-page origin_key and resolved_attachments resolution and
// one batched CheckRefsDeleted snapshot for all attachments in the page.
func (h *handler) encodeBranchWindow(ctx context.Context, owner kernel.OwnerID, win app.BranchWindow) ([]rowJSON, error) {
	if len(win.Rows) == 0 {
		return []rowJSON{}, nil
	}
	byID := make(map[kernel.NodeID]orderedNode, len(win.Ancestors)+len(win.Rows))
	for _, a := range win.Ancestors {
		ord, hasOrd := win.Path.Ord(a.Ref)
		byID[a.Node.ID] = orderedNode{parts: a.Node.Parts, branch: a.Ref.Branch, ord: ord, hasOrd: hasOrd}
	}
	for _, row := range win.Rows {
		ord, hasOrd := win.Path.Ord(row.Ref)
		byID[row.Node.ID] = orderedNode{parts: row.Node.Parts, branch: physicalBranch(row), ord: ord, hasOrd: hasOrd}
	}
	reached := app.BranchRowAttachments(win.Path, win.Ancestors, win.Rows)
	deleted, err := h.batchCheckRowAttachments(ctx, owner, win.Rows, reached, byID, true)
	if err != nil {
		return nil, err
	}
	out := make([]rowJSON, len(win.Rows))
	remaining := h.maxInlineBytes
	for i, row := range win.Rows {
		rOrd, rHasOrd := win.Path.Ord(row.Ref)
		origin := func(src resourceuri.AttachmentRef) (string, bool) {
			e, ok := byID[src.Node]
			if !ok || !rHasOrd || !e.hasOrd || e.ord.Compare(rOrd) >= 0 {
				return "", false
			}
			img, ok := wire.ImagePartAt(e.parts, src.Index)
			return img.Key, ok && img.Key != ""
		}
		srcBranch := physicalBranch(row)
		out[i] = rowJSON{
			No:           row.No,
			ParentNo:     row.ParentNo,
			BranchID:     row.Branch,
			CreatedAt:    formatRowTime(row.At),
			StartsBranch: row.StartsBranch,
			Siblings:     siblingsOf(row.Siblings),
			Node:         h.encodeNode(ctx, owner, srcBranch, row.Node, &remaining, origin, deleted),
		}
		out[i].Node.View.ResolvedAttachments = h.resolvedByRef(ctx, owner, srcBranch, reached[i], &remaining, deleted)
	}
	return out, nil
}

// encodeRowWindow encodes rows[start:end] while resolving image origins and
// attachment references against the full rows slice, checking attachment
// revocation in a single batched read snapshot.
func (h *handler) encodeRowWindow(ctx context.Context, owner kernel.OwnerID, rows []domain.Row, start, end int) ([]rowJSON, error) {
	if start >= end {
		return []rowJSON{}, nil
	}
	entries := make([]wire.PathEntry, len(rows))
	byID := make(map[kernel.NodeID]orderedNode, len(rows))
	for i, row := range rows {
		entries[i] = wire.PathEntry{Entry: row.Node}
		byID[row.Node.ID] = orderedNode{parts: row.Node.Parts, branch: physicalBranch(row)}
	}
	origin := wire.OriginLookup(entries)
	reachedAll := app.RowAttachments(rows)
	window := rows[start:end]
	reached := reachedAll[start:end]
	deleted, err := h.batchCheckRowAttachments(ctx, owner, window, reached, byID, false)
	if err != nil {
		return nil, err
	}
	out := make([]rowJSON, len(window))
	remaining := h.maxInlineBytes
	for i, row := range window {
		srcBranch := physicalBranch(row)
		out[i] = rowJSON{
			No:           row.No,
			ParentNo:     row.ParentNo,
			BranchID:     row.Branch,
			CreatedAt:    formatRowTime(row.At),
			StartsBranch: row.StartsBranch,
			Siblings:     siblingsOf(row.Siblings),
			Node:         h.encodeNode(ctx, owner, srcBranch, row.Node, &remaining, origin, deleted),
		}
		out[i].Node.View.ResolvedAttachments = h.resolvedByRef(ctx, owner, srcBranch, reached[i], &remaining, deleted)
	}
	return out, nil
}

func physicalBranch(row domain.Row) kernel.BranchID {
	if row.Ref.Branch != "" {
		return row.Ref.Branch
	}
	return row.Branch
}

type refCheckKey struct {
	refID  string
	fileID filesdomain.FileID
	key    string
}

func (h *handler) batchCheckRowAttachments(ctx context.Context, owner kernel.OwnerID, rows []domain.Row, reached [][]app.ResolvedAttachment, byID map[kernel.NodeID]orderedNode, enforceOrd bool) (map[refCheckKey]bool, error) {
	if h.files == nil {
		return nil, nil
	}
	seen := make(map[refCheckKey]struct{})
	var items []filesapp.RefCheckItem
	// aliasRoot maps an attachment's own refCheckKey to its canonical SourceRef
	// root refCheckKey so revoking the root propagates to all scaled copies.
	var aliasRoot map[refCheckKey]refCheckKey
	add := func(k refCheckKey) {
		if k.key == "" {
			return
		}
		if _, ok := seen[k]; ok {
			return
		}
		seen[k] = struct{}{}
		items = append(items, filesapp.RefCheckItem{RefID: k.refID, FileID: k.fileID, Key: k.key})
	}
	addWithRoot := func(own refCheckKey, nodeID kernel.NodeID, attachIdx int, img wire.Image) {
		add(own)
		if rootKey, ok := canonicalImageRoot(byID, nodeID, attachIdx, img, enforceOrd); ok && rootKey != own {
			add(rootKey)
			if aliasRoot == nil {
				aliasRoot = make(map[refCheckKey]refCheckKey)
			}
			aliasRoot[own] = rootKey
		}
	}
	for i, row := range rows {
		srcBranch := physicalBranch(row)
		attach := wire.AttachmentIndices(row.Node.Parts)
		for pi, p := range row.Node.Parts {
			if f, ok := p.(wire.File); ok && f.Internal {
				continue
			}
			refID := ""
			if attach[pi] >= 0 && srcBranch != "" {
				refID = filesdomain.FormatConvRefID(srcBranch, row.Node.ID, attach[pi])
			}
			switch pt := p.(type) {
			case wire.Image:
				own := refCheckKey{refID: refID, fileID: filesdomain.FileID(pt.FileID), key: pt.Key}
				addWithRoot(own, row.Node.ID, attach[pi], pt)
			case wire.File:
				add(refCheckKey{refID: refID, fileID: filesdomain.FileID(pt.FileID), key: pt.Key})
			}
		}
		if i < len(reached) {
			for _, a := range reached[i] {
				if a.Deleted {
					continue
				}
				attBranch := a.SourceBranch
				if attBranch == "" {
					attBranch = srcBranch
				}
				refID := ""
				if attBranch != "" && a.Ref.Valid() {
					refID = filesdomain.FormatConvRefID(attBranch, a.Ref.Node, a.Ref.Index)
				}
				own := refCheckKey{refID: refID, fileID: filesdomain.FileID(a.Image.FileID), key: a.Image.Key}
				addWithRoot(own, a.Ref.Node, a.Ref.Index, a.Image)
			}
		}
	}
	out, err := h.batchCheckItems(ctx, owner, items)
	if err != nil {
		return nil, err
	}
	for own, rootKey := range aliasRoot {
		if out[rootKey] {
			out[own] = true
		}
	}
	return out, nil
}

func (h *handler) batchCheckItems(ctx context.Context, owner kernel.OwnerID, items []filesapp.RefCheckItem) (map[refCheckKey]bool, error) {
	if h.files == nil || len(items) == 0 {
		return nil, nil
	}
	flags, err := h.files.Refs().CheckRefsDeleted(ctx, owner, items)
	if err != nil {
		return nil, err
	}
	if len(flags) != len(items) {
		return nil, fmt.Errorf("conversation/httpapi: batch ref check returned %d flags for %d items", len(flags), len(items))
	}
	out := make(map[refCheckKey]bool, len(items))
	for i, it := range items {
		if flags[i] {
			out[refCheckKey{refID: it.RefID, fileID: it.FileID, key: it.Key}] = true
		}
	}
	return out, nil
}

// encodeNode is n as history shows it; origin finds the originals of its
// scaled copies among the rows shown with it.
func (h *handler) encodeNode(ctx context.Context, owner kernel.OwnerID, branch kernel.BranchID, n wire.Node, inlineRemaining *int64,
	origin func(resourceuri.AttachmentRef) (string, bool), deleted map[refCheckKey]bool) messageNodeJSON {
	var parts []messagePartJSON
	if len(n.Parts) > 0 {
		parts = make([]messagePartJSON, 0, len(n.Parts))
		attach := wire.AttachmentIndices(n.Parts)
		for i, p := range n.Parts {
			if f, ok := p.(wire.File); ok && f.Internal {
				continue
			}
			refID := ""
			if attach[i] >= 0 && branch != "" {
				refID = filesdomain.FormatConvRefID(branch, n.ID, attach[i])
			}
			out := h.encodePart(ctx, owner, refID, p, inlineRemaining, deleted)
			switch pt := p.(type) {
			case wire.Image:
				imageRefs(&out, n.ID, attach[i], pt, origin)
			case wire.File:
				if pt.Key != "" {
					out.Ref = resourceuri.FormatAttachment(n.ID, attach[i])
				}
			}
			parts = append(parts, out)
		}
	}
	return messageNodeJSON{
		ID:           n.ID,
		Role:         n.Role,
		Parts:        parts,
		Origin:       n.Origin,
		Incomplete:   n.Incomplete,
		Superseded:   n.Superseded,
		ClientID:     n.ClientID,
		ContinuesRun: n.ContinuesRun,
		Usage:        n.Usage,
		FinishReason: n.FinishReason,
		ReasoningMs:  n.ReasoningMs,
		Timing:       n.Timing,
		Display:      n.Display,
		View:         viewOf(n),
	}
}

// imageRefs writes out the references of img, attachment idx of node. An image
// kept only inline has none.
func imageRefs(out *messagePartJSON, node kernel.NodeID, idx int, img wire.Image,
	origin func(resourceuri.AttachmentRef) (string, bool)) {
	if img.Key == "" {
		return
	}
	out.Ref = resourceuri.FormatAttachment(node, idx)
	out.SourceRef = img.SourceRef.Format()
	out.QuotedRef = img.QuotedRef.Format()
	out.OriginKey = wire.ImageOriginKey(node, idx, img, origin)
}

// viewOf is the view of n by the server's rules.
func viewOf(n wire.Node) nodeViewJSON {
	v := nodeViewJSON{UID: wire.NodeUID(n)}
	if n.Role == wire.RoleUser {
		v.Notice = wire.IsNotice(n.Display)
		if seq, ok := wire.InboxSeq(n.ClientID); ok {
			v.InboxSeq = seq
		}
	}
	return v
}

// encodePart projects p onto its public HTTP shape, attaching an image's
// preview or revocation state. Part is a closed union: unknown types log a
// warning and render as an empty part.
func (h *handler) encodePart(ctx context.Context, owner kernel.OwnerID, refID string, p wire.Part, inlineRemaining *int64, deleted map[refCheckKey]bool) messagePartJSON {
	switch pt := p.(type) {
	case wire.Text:
		return messagePartJSON{T: "text", Text: pt.Text}
	case wire.Reasoning:
		return messagePartJSON{T: "reasoning", Text: pt.Text}
	case wire.Image:
		out := messagePartJSON{T: "image", Key: pt.Key, FileID: pt.FileID, Size: pt.Size, Mime: pt.Mime, Data: pt.Data}
		if pt.Key != "" && deleted[refCheckKey{refID: refID, fileID: filesdomain.FileID(pt.FileID), key: pt.Key}] {
			out.Deleted = true
			out.Data = ""
			return out
		}
		h.previewImage(ctx, owner, &out, inlineRemaining)
		return out
	case wire.File:
		out := messagePartJSON{T: "file", Key: pt.Key, FileID: pt.FileID, Name: pt.Name, Mime: pt.Mime, Size: pt.Size}
		if pt.Key != "" && deleted[refCheckKey{refID: refID, fileID: filesdomain.FileID(pt.FileID), key: pt.Key}] {
			out.Deleted = true
		}
		return out
	case wire.ToolCall:
		return messagePartJSON{T: "tool_call", CallID: pt.CallID, Name: pt.Name, Args: pt.Args, Index: pt.Index}
	case wire.ToolResult:
		return messagePartJSON{T: "tool_result", CallID: pt.CallID, Name: pt.Name, Status: pt.Status, Text: pt.Content}
	default:
		h.log.WarnContext(ctx, "conversation/httpapi: encode part", "part_type", fmt.Sprintf("%T", p))
		return messagePartJSON{}
	}
}

// previewImage keeps the durable blob key and attaches its preview.
func (h *handler) previewImage(ctx context.Context, owner kernel.OwnerID, out *messagePartJSON, inlineRemaining *int64) {
	if out.Key == "" || h.files == nil {
		return
	}
	p := h.preview(ctx, owner, out.Key, inlineRemaining)
	out.Data, out.URL = p.data, p.url
}

// preview is how a client shows a stored image: its bytes, or a signed URL
// and the whole seconds it still has (none when the store does not say).
type preview struct {
	data, url string
	expiresIn *int
}

// preview inlines the image at key as base64 when the deployment does not
// serve public signed URLs and it fits the response's remaining inline
// budget (nil: inline nothing), and signs a GET URL otherwise. An unreadable
// or over-budget image falls back to a signed URL; an unsignable image has
// neither.
func (h *handler) preview(ctx context.Context, owner kernel.OwnerID, key string, inlineRemaining *int64) preview {
	if key == "" || h.files == nil {
		return preview{}
	}
	if inlineRemaining != nil && *inlineRemaining > 0 {
		data, err := h.files.HistoryBytesBounded(ctx, owner, key, *inlineRemaining)
		if err != nil {
			h.log.WarnContext(ctx, "conversation/httpapi: inline image", "key", key, "err", err)
		} else if data != nil {
			*inlineRemaining -= int64(len(data))
			return preview{data: base64.StdEncoding.EncodeToString(data)}
		}
	}
	signed, err := h.files.Sign(ctx, owner, key)
	if err != nil {
		h.log.WarnContext(ctx, "conversation/httpapi: sign image", "key", key, "err", err)
		return preview{}
	}
	p := preview{url: signed.URL}
	if h.clock != nil && !signed.ExpiresAt.IsZero() {
		left := int(max(0, signed.ExpiresAt.Sub(h.clock.Now()).Seconds()))
		p.expiresIn = &left
	}
	return p
}
