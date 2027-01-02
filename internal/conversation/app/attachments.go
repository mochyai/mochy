package app

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/mochyai/mochy/internal/conversation/domain"
	filesapp "github.com/mochyai/mochy/internal/files/app"
	filesdomain "github.com/mochyai/mochy/internal/files/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/msg/wire"
	"github.com/mochyai/mochy/internal/resourceuri"
	"github.com/mochyai/mochy/internal/store"
)

// An attachment:/<node_id>/<n> reference reaches a node's attachment only
// from a branch whose path holds that node: its owner's branch, not
// deleted, the node at or before the branch's head (or a fork's cut). A
// sibling branch's node, another owner's and a node past the cut are not
// found, the same as one that does not exist, so a reference tells nothing
// about what it cannot reach. Only a stored image resolves: a file, and an
// image kept only inline, which has no reference, do not.

// AuthorizedAttachment is a branch-authorized, revocation-verified attachment
// (image or arbitrary file) resolved on a branch's visible path.
type AuthorizedAttachment struct {
	Ref          resourceuri.AttachmentRef
	CheckRef     resourceuri.AttachmentRef
	SourceBranch kernel.BranchID
	Key          string
	FileID       filesdomain.FileID
	Name         string
	Mime         string
	Size         int64
	IsImage      bool
	Image        wire.Image
	OriginKey    string
}

// AuthorizeAttachmentRef is the centralized attachment authorization entry
// point: it verifies branch ownership, ancestor path visibility, and reference
// revocation / live object state BEFORE returning any physical storage key.
// Returns filesdomain.ErrObjectDeleted if the attachment was deleted by the user.
func (s *Service) AuthorizeAttachmentRef(ctx context.Context, owner kernel.OwnerID, branch kernel.BranchID, node kernel.NodeID, idx int) (AuthorizedAttachment, error) {
	ref := resourceuri.AttachmentRef{Node: node, Index: idx}
	var out AuthorizedAttachment
	var refID string
	err := s.view.View(ctx, func(ctx context.Context, r Reads) error {
		out, refID = AuthorizedAttachment{}, ""
		p, err := ownedPath(ctx, r.Branches(), owner, branch)
		if err != nil {
			return err
		}
		a, rid, err := p.authorizedAttachment(ctx, ref)
		if err != nil {
			return err
		}
		out, refID = a, rid
		return nil
	})
	if err != nil {
		return AuthorizedAttachment{}, err
	}
	if s.refs != nil {
		if err := s.refs.CheckRefLive(ctx, owner, refID, out.FileID, out.Key); err != nil {
			return AuthorizedAttachment{}, err
		}
	}
	return out, nil
}

// ResolveAttachment is the image the reference {node, idx} names on
// branch's path. A branch that is not owner's is domain.ErrForbidden, a
// deleted one domain.ErrBranchDeleted; a reference that does not reach a
// stored image is ErrImageNotFound; a revoked attachment is filesdomain.ErrObjectDeleted.
func (s *Service) ResolveAttachment(ctx context.Context, owner kernel.OwnerID, branch kernel.BranchID, node kernel.NodeID, idx int) (wire.Image, error) {
	var img wire.Image
	var refID string
	err := s.view.View(ctx, func(ctx context.Context, r Reads) error {
		img, refID = wire.Image{}, ""
		p, err := ownedPath(ctx, r.Branches(), owner, branch)
		if err != nil {
			return err
		}
		got, rid, err := p.imageWithRefID(ctx, resourceuri.AttachmentRef{Node: node, Index: idx})
		if err != nil {
			return err
		}
		img, refID = got, rid
		return nil
	})
	if err != nil {
		return wire.Image{}, err
	}
	if s.refs != nil {
		if err := s.refs.CheckRefLive(ctx, owner, refID, filesdomain.FileID(img.FileID), img.Key); err != nil {
			return wire.Image{}, err
		}
	}
	return img, nil
}

// StoredAttachment is a stored conversation attachment (image or file) resolved
// on a branch path. For a scaled image copy whose SourceRef points to the root
// original, Key and Mime refer to that root original.
type StoredAttachment struct {
	Key    string
	FileID filesdomain.FileID
	Name   string
	Mime   string
	Size   int64
}

// ResolveStoredAttachment resolves any stored conversation attachment (image or
// file) named by {node, idx} on branch's path, enforcing owner, ancestor
// visibility, and centralized revocation. Scaled image copies resolve one hop
// to their root original.
func (s *Service) ResolveStoredAttachment(ctx context.Context, owner kernel.OwnerID, branch kernel.BranchID, node kernel.NodeID, idx int) (StoredAttachment, error) {
	auth, err := s.AuthorizeAttachmentRef(ctx, owner, branch, node, idx)
	if err != nil {
		return StoredAttachment{}, err
	}
	return StoredAttachment{
		Key:    auth.Key,
		FileID: auth.FileID,
		Name:   auth.Name,
		Mime:   auth.Mime,
		Size:   auth.Size,
	}, nil
}

// ResolvedAttachment is one reference ResolveAttachments found: an image (with
// its wire.ImageOriginKey) or a non-image file attachment on the same branch
// path, plus SourceBranch (the physical branch where the referenced node lives,
// used for files_references revocation checks across forks). SpacePath carries
// the current File Space path when bound; Deleted is true when the reference
// was revoked by user delete.
type ResolvedAttachment struct {
	Ref          resourceuri.AttachmentRef
	SourceBranch kernel.BranchID
	IsFile       bool
	Image        wire.Image
	File         wire.File
	OriginKey    string
	SpacePath    string
	Deleted      bool
}

// ResolveAttachments resolves each stored image or file attachment named by
// refs, in their order, on one read snapshot. A reference that does not reach
// a stored attachment is left out; revoked references are returned with
// Deleted=true; only the branch's own errors fail the call.
func (s *Service) ResolveAttachments(ctx context.Context, owner kernel.OwnerID, branch kernel.BranchID, refs []resourceuri.AttachmentRef) ([]ResolvedAttachment, error) {
	type resolvedWithID struct {
		att        ResolvedAttachment
		ownRefID   string
		ownFileID  filesdomain.FileID
		ownKey     string
		rootRefID  string
		rootFileID filesdomain.FileID
		rootKey    string
	}
	var found []resolvedWithID
	err := s.view.View(ctx, func(ctx context.Context, r Reads) error {
		found = nil
		p, err := ownedPath(ctx, r.Branches(), owner, branch)
		if err != nil {
			return err
		}
		if err := p.prefetchNodes(ctx, refs); err != nil {
			return err
		}
		for _, ref := range refs {
			att, ownRefID, ownFID, ownKey, rootRefID, rootFID, rootKey, err := p.resolveAnyAttachment(ctx, ref)
			if errors.Is(err, ErrImageNotFound) {
				continue
			}
			if err != nil {
				return err
			}
			found = append(found, resolvedWithID{
				att:        att,
				ownRefID:   ownRefID,
				ownFileID:  ownFID,
				ownKey:     ownKey,
				rootRefID:  rootRefID,
				rootFileID: rootFID,
				rootKey:    rootKey,
			})
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	var statuses []filesapp.BranchAttachmentStatus
	if s.refs != nil && len(found) > 0 {
		queries := make([]filesapp.BranchAttachmentQuery, 0, len(found))
		for _, item := range found {
			queries = append(queries, filesapp.BranchAttachmentQuery{
				RefID:      item.ownRefID,
				FileID:     item.ownFileID,
				Key:        item.ownKey,
				RootRefID:  item.rootRefID,
				RootFileID: item.rootFileID,
				RootKey:    item.rootKey,
			})
		}
		statuses, err = s.refs.ResolveBranchAttachments(ctx, owner, queries, !s.disableCloudSpace)
		if err != nil {
			return nil, err
		}
	}
	out := make([]ResolvedAttachment, 0, len(found))
	for i, item := range found {
		if i < len(statuses) {
			st := statuses[i]
			if st.Deleted {
				item.att.Deleted = true
			} else if st.SpacePath != "" {
				item.att.SpacePath = st.SpacePath
				if item.att.IsFile {
					if item.att.File.Name == "" {
						item.att.File.Name = st.BaseName
					}
					if item.att.File.Size == 0 {
						item.att.File.Size = st.Size
					}
				}
			}
		}
		out = append(out, item.att)
	}
	return out, nil
}

// Quote is what an image a message quotes stands for: Image, the stored
// original, and Root, the attachment that names that picture first in the
// conversation. A scaled copy a tool made stands for the original it was
// made from, and a quote of a quote for what that one quoted.
type Quote struct {
	Image wire.Image
	Root  resourceuri.AttachmentRef
}

// ResolveQuotes is, in r's snapshot, the Quote each of refs stands for on
// owner's branch b's path, cut at node at when at is set: a fork of b at
// at, which does not exist yet, has only at and what is before it. A
// branch that is not owner's is domain.ErrForbidden, a deleted one
// domain.ErrBranchDeleted; a reference that does not reach a stored image
// is ErrImageNotFound, naming it. When r carries file reference checking on
// its snapshot, revoked or deleted backing objects are rejected with
// filesdomain.ErrObjectDeleted.
func ResolveQuotes(ctx context.Context, r Reads, owner kernel.OwnerID, b kernel.BranchID, at kernel.NodeID,
	refs []resourceuri.AttachmentRef) ([]Quote, error) {
	p, err := ownedPath(ctx, r.Branches(), owner, b)
	if err != nil {
		return nil, err
	}
	if at != "" {
		site, err := p.refOf(ctx, at)
		if err != nil {
			return nil, err
		}
		cut, ok := domain.CutPath(p.path, site)
		if !ok {
			return nil, fmt.Errorf("fork site %s: %w", at, ErrImageNotFound)
		}
		p.path = cut
	}
	var (
		fileRefs *filesapp.RefService
		sn       store.Snapshot
	)
	if rf, ok := r.(readsWithFiles); ok {
		fileRefs, sn = rf.fileRefs(), rf.Snapshot()
	}
	out := make([]Quote, 0, len(refs))
	for _, ref := range refs {
		q, refID, err := p.quote(ctx, ref)
		if err != nil {
			return nil, err
		}
		if fileRefs != nil {
			if sn == nil {
				return nil, errors.New("conversation: snapshot unavailable for attachment liveness check")
			}
			if err := fileRefs.CheckRefLiveInSnapshot(sn, owner, refID, filesdomain.FileID(q.Image.FileID), q.Image.Key); err != nil {
				return nil, err
			}
		}
		out = append(out, q)
	}
	return out, nil
}

// quote is the Quote ref stands for on the path, together with the physical
// owning branch's files_references ref_id for liveness checks.
func (p *pathNodes) quote(ctx context.Context, ref resourceuri.AttachmentRef) (Quote, string, error) {
	img, err := p.image(ctx, ref)
	checkRef := ref
	if err == nil && !img.SourceRef.IsZero() {
		ref = img.SourceRef
		checkRef = ref
		img, err = p.image(ctx, ref)
	}
	if errors.Is(err, ErrImageNotFound) {
		return Quote{}, "", fmt.Errorf("quoted image %s: %w", ref.Format(), err)
	}
	if err != nil {
		return Quote{}, "", err
	}
	if !img.QuotedRef.IsZero() {
		ref = img.QuotedRef
	}
	return Quote{Image: img, Root: ref}, p.refIDFor(checkRef), nil
}

type pathPartEntry struct {
	parts  wire.Parts
	branch kernel.BranchID
	ord    domain.PathOrd
	hasOrd bool
	depth  int
}

// RowAttachments is, for each of rows, what the attachment references in
// its text resolve to when it is an assistant message: the stored images
// on its own path, itself and the rows its ParentNo chain passes, in the
// order the text names them, each with its OriginKey looked up on the same
// path. rows are the visible messages of a branch's path or of a tree
// (domain.Row), so a node the branches share is reached and a sibling
// branch's never is. It reads nothing and visits each row once.
func RowAttachments(rows []domain.Row) [][]ResolvedAttachment {
	byNo := make(map[int64]int, len(rows))
	for i, r := range rows {
		byNo[r.No] = i
	}
	children := make([][]int, len(rows))
	var stack []int
	for i, r := range rows {
		if j, ok := byNo[r.ParentNo]; ok && j != i {
			children[j] = append(children[j], i)
		} else {
			stack = append(stack, i)
		}
	}
	out := make([][]ResolvedAttachment, len(rows))
	onPath := make(map[kernel.NodeID]pathPartEntry, len(rows))
	depth := 0
	// A depth-first walk: ^i on the stack leaves row i, taking its node
	// off the path once every row below it is done.
	for len(stack) > 0 {
		i := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		if i < 0 {
			delete(onPath, rows[^i].Node.ID)
			depth--
			continue
		}
		depth++
		n := rows[i].Node
		onPath[n.ID] = pathPartEntry{parts: n.Parts, branch: rowSourceBranch(rows[i]), depth: depth}
		out[i] = textAttachments(n, onPath, domain.PathOrd{}, false)
		stack = append(stack, ^i)
		stack = append(stack, children[i]...)
	}
	return out
}

// BranchRowAttachments resolves assistant text attachment references for a
// single-branch linear window without requiring intermediate rows between
// fetched visible ancestors and window[0]. ancestors must contain only visible
// nodes strictly preceding window[0] on path; every SourceRef hop enforces
// strict targetOrd < sourceOrd so later ancestors cannot be resolved by
// earlier nodes.
func BranchRowAttachments(path domain.Path, ancestors []domain.AncestorNode, window []domain.Row) [][]ResolvedAttachment {
	out := make([][]ResolvedAttachment, len(window))
	if len(window) == 0 {
		return out
	}
	onPath := make(map[kernel.NodeID]pathPartEntry, len(ancestors)+len(window))
	for _, a := range ancestors {
		ord, hasOrd := path.Ord(a.Ref)
		onPath[a.Node.ID] = pathPartEntry{parts: a.Node.Parts, branch: a.Ref.Branch, ord: ord, hasOrd: hasOrd}
	}
	for i, r := range window {
		rOrd, hasOrd := path.Ord(r.Ref)
		onPath[r.Node.ID] = pathPartEntry{parts: r.Node.Parts, branch: rowSourceBranch(r), ord: rOrd, hasOrd: hasOrd}
		out[i] = textAttachments(r.Node, onPath, rOrd, hasOrd)
	}
	return out
}

func rowSourceBranch(r domain.Row) kernel.BranchID {
	if r.Ref.Branch != "" {
		return r.Ref.Branch
	}
	return r.Branch
}

// textAttachments are the stored images on onPath, n's path, that the
// references in assistant node n's text name.
func textAttachments(n wire.Node, onPath map[kernel.NodeID]pathPartEntry, nOrd domain.PathOrd, nHasOrd bool) []ResolvedAttachment {
	if n.Role != wire.RoleAssistant {
		return nil
	}
	var texts []string
	for _, p := range n.Parts {
		if t, ok := p.(wire.Text); ok {
			texts = append(texts, t.Text)
		}
	}
	var out []ResolvedAttachment
	for _, ref := range resourceuri.FindAttachments(strings.Join(texts, "\n")) {
		entry, on := onPath[ref.Node]
		if !on {
			continue
		}
		if nHasOrd && entry.hasOrd && entry.ord.Compare(nOrd) > 0 {
			continue
		}
		img, err := storedImage(entry.parts, ref.Index)
		if err != nil {
			continue
		}
		origin := func(src resourceuri.AttachmentRef) (string, bool) {
			srcEntry, ok := onPath[src.Node]
			if !ok {
				return "", false
			}
			if entry.hasOrd && srcEntry.hasOrd {
				if srcEntry.ord.Compare(entry.ord) >= 0 {
					return "", false
				}
			} else if entry.depth > 0 && srcEntry.depth > 0 && srcEntry.depth >= entry.depth {
				return "", false
			}
			simg, err := storedImage(srcEntry.parts, src.Index)
			return simg.Key, err == nil
		}
		out = append(out, ResolvedAttachment{
			Ref:          ref,
			SourceBranch: entry.branch,
			Image:        img,
			OriginKey:    wire.ImageOriginKey(ref.Node, ref.Index, img, origin),
		})
	}
	return out
}

// pathNodes reads the nodes of one branch path, each node once.
type pathNodes struct {
	br       BranchRepo
	path     domain.Path
	nodes    map[kernel.NodeID]*wire.Node // nil: not on the path
	branches map[kernel.NodeID]kernel.BranchID
}

// ownedPath is the path of owner's live branch b. A deleted branch is
// domain.ErrBranchDeleted whoever owns it, as the messages read says.
func ownedPath(ctx context.Context, br BranchRepo, owner kernel.OwnerID, b kernel.BranchID) (*pathNodes, error) {
	v, err := br.WriteView(ctx, b)
	if err != nil {
		return nil, err
	}
	if v.Deleted {
		return nil, domain.ErrBranchDeleted
	}
	if v.Owner != owner {
		return nil, domain.ErrForbidden
	}
	return &pathNodes{br: br, path: v.Path, nodes: map[kernel.NodeID]*wire.Node{}, branches: map[kernel.NodeID]kernel.BranchID{}}, nil
}

// refOf is where node n is, ErrImageNotFound when nowhere.
func (p *pathNodes) refOf(ctx context.Context, n kernel.NodeID) (wire.NodeRef, error) {
	pt, err := p.br.Point(ctx, n)
	if errors.Is(err, domain.ErrForkPointInvalid) {
		return wire.NodeRef{}, ErrImageNotFound
	}
	return pt.Ref, err
}

// image is the stored image ref names on the path; a file there is
// ErrAttachmentNotImage.
func (p *pathNodes) image(ctx context.Context, ref resourceuri.AttachmentRef) (wire.Image, error) {
	if !ref.Valid() {
		return wire.Image{}, ErrImageNotFound
	}
	n, err := p.node(ctx, ref.Node)
	if err != nil {
		return wire.Image{}, err
	}
	if n == nil {
		return wire.Image{}, ErrImageNotFound
	}
	return storedImage(n.Parts, ref.Index)
}

// imageWithRefID resolves a stored image and its canonical files_references
// ref_id (following SourceRef chains iteratively to the root original).
func (p *pathNodes) imageWithRefID(ctx context.Context, ref resourceuri.AttachmentRef) (wire.Image, string, error) {
	img, err := p.image(ctx, ref)
	if err != nil {
		return wire.Image{}, "", err
	}
	root, checkRef, _ := p.resolveImageRoot(ctx, ref, img, false) // strict=false never returns an error
	if img.FileID == "" {
		img.FileID = root.FileID
	}
	return img, p.refIDFor(checkRef), nil
}

// resolveImageRoot follows img.SourceRef iteratively to the canonical root
// image on the path with cycle protection. When strict is true, a broken
// SourceRef returns its error; otherwise it stops at the last reachable image.
func (p *pathNodes) resolveImageRoot(ctx context.Context, ref resourceuri.AttachmentRef, img wire.Image, strict bool) (wire.Image, resourceuri.AttachmentRef, error) {
	curImg, curRef := img, ref
	seen := map[resourceuri.AttachmentRef]bool{ref: true}
	for !curImg.SourceRef.IsZero() {
		nextRef := curImg.SourceRef
		if seen[nextRef] {
			break
		}
		seen[nextRef] = true
		orig, oerr := p.image(ctx, nextRef)
		if oerr != nil {
			if strict {
				return wire.Image{}, resourceuri.AttachmentRef{}, oerr
			}
			break
		}
		curImg, curRef = orig, nextRef
	}
	return curImg, curRef, nil
}

func (p *pathNodes) refIDFor(ref resourceuri.AttachmentRef) string {
	b := p.branches[ref.Node]
	if b == "" {
		return ""
	}
	return filesdomain.FormatConvRefID(b, ref.Node, ref.Index)
}

// resolveAnyAttachment resolves either a stored image or a stored file
// attachment at ref on the branch path, returning own and optional canonical
// root ref_id/file_id/key tuples for batched revocation and File Space checks.
func (p *pathNodes) resolveAnyAttachment(ctx context.Context, ref resourceuri.AttachmentRef) (ResolvedAttachment, string, filesdomain.FileID, string, string, filesdomain.FileID, string, error) {
	if !ref.Valid() {
		return ResolvedAttachment{}, "", "", "", "", "", "", ErrImageNotFound
	}
	n, err := p.node(ctx, ref.Node)
	if err != nil {
		return ResolvedAttachment{}, "", "", "", "", "", "", err
	}
	if n == nil {
		return ResolvedAttachment{}, "", "", "", "", "", "", ErrImageNotFound
	}
	part, _ := wire.AttachmentAt(n.Parts, ref.Index)
	switch v := part.(type) {
	case wire.File:
		if v.Key == "" {
			return ResolvedAttachment{}, "", "", "", "", "", "", ErrImageNotFound
		}
		return ResolvedAttachment{
			Ref:          ref,
			SourceBranch: p.branches[ref.Node],
			IsFile:       true,
			File:         v,
		}, p.refIDFor(ref), filesdomain.FileID(v.FileID), v.Key, "", "", "", nil
	case wire.Image:
		if v.Key == "" {
			return ResolvedAttachment{}, "", "", "", "", "", "", ErrImageNotFound
		}
		root, checkRef, _ := p.resolveImageRoot(ctx, ref, v, false) // strict=false never returns an error
		var rootRefID, rootKey string
		var rootFileID filesdomain.FileID
		if checkRef != ref {
			rootRefID = p.refIDFor(checkRef)
			rootFileID = filesdomain.FileID(root.FileID)
			rootKey = root.Key
		}
		if v.FileID == "" {
			v.FileID = root.FileID
		}
		var lookupErr error
		origin := wire.ImageOriginKey(ref.Node, ref.Index, v, func(src resourceuri.AttachmentRef) (string, bool) {
			o, err := p.image(ctx, src)
			if err != nil && !errors.Is(err, ErrImageNotFound) {
				lookupErr = err
			}
			return o.Key, err == nil
		})
		if lookupErr != nil {
			return ResolvedAttachment{}, "", "", "", "", "", "", lookupErr
		}
		return ResolvedAttachment{
			Ref:          ref,
			SourceBranch: p.branches[ref.Node],
			Image:        v,
			OriginKey:    origin,
		}, p.refIDFor(ref), filesdomain.FileID(v.FileID), v.Key, rootRefID, rootFileID, rootKey, nil
	}
	return ResolvedAttachment{}, "", "", "", "", "", "", ErrImageNotFound
}

// authorizedAttachment resolves any stored image or file attachment on the path
// together with its canonical files_references ref_id.
func (p *pathNodes) authorizedAttachment(ctx context.Context, ref resourceuri.AttachmentRef) (AuthorizedAttachment, string, error) {
	if !ref.Valid() {
		return AuthorizedAttachment{}, "", ErrImageNotFound
	}
	n, err := p.node(ctx, ref.Node)
	if err != nil {
		return AuthorizedAttachment{}, "", err
	}
	if n == nil {
		return AuthorizedAttachment{}, "", ErrImageNotFound
	}
	part, _ := wire.AttachmentAt(n.Parts, ref.Index)
	switch v := part.(type) {
	case wire.File:
		if v.Key != "" {
			return AuthorizedAttachment{
				Ref:          ref,
				CheckRef:     ref,
				SourceBranch: p.branches[ref.Node],
				Key:          v.Key,
				FileID:       filesdomain.FileID(v.FileID),
				Name:         v.Name,
				Mime:         v.Mime,
				Size:         v.Size,
			}, p.refIDFor(ref), nil
		}
	case wire.Image:
		if v.Key == "" {
			break
		}
		target, checkRef, oerr := p.resolveImageRoot(ctx, ref, v, true)
		if oerr != nil {
			return AuthorizedAttachment{}, "", oerr
		}
		var lookupErr error
		origin := wire.ImageOriginKey(ref.Node, ref.Index, v, func(src resourceuri.AttachmentRef) (string, bool) {
			o, err := p.image(ctx, src)
			if err != nil && !errors.Is(err, ErrImageNotFound) {
				lookupErr = err
			}
			return o.Key, err == nil
		})
		if lookupErr != nil {
			return AuthorizedAttachment{}, "", lookupErr
		}
		return AuthorizedAttachment{
			Ref:          ref,
			CheckRef:     checkRef,
			SourceBranch: p.branches[checkRef.Node],
			Key:          target.Key,
			FileID:       filesdomain.FileID(target.FileID),
			Mime:         target.Mime,
			Size:         target.Size,
			IsImage:      true,
			Image:        v,
			OriginKey:    origin,
		}, p.refIDFor(checkRef), nil
	}
	return AuthorizedAttachment{}, "", ErrImageNotFound
}

// storedImage is the stored image attachment idx of parts is; an image-typed
// wire.File attachment is promoted to a wire.Image so quoting and resolution
// agree; a non-image file is ErrAttachmentNotImage, an inline-only image or no
// attachment ErrImageNotFound.
func storedImage(parts wire.Parts, idx int) (wire.Image, error) {
	part, _ := wire.AttachmentAt(parts, idx)
	switch v := part.(type) {
	case wire.File:
		if mt, ok := filesdomain.ImageMediaType(v.Mime); ok && v.Key != "" {
			return wire.Image{Key: v.Key, FileID: v.FileID, Mime: mt, Size: v.Size}, nil
		}
		return wire.Image{}, ErrAttachmentNotImage
	case wire.Image:
		if v.Key != "" {
			return v, nil
		}
	}
	return wire.Image{}, ErrImageNotFound
}

// prefetchNodes batch-loads the nodes named by refs (and up to 4 hops of
// wire.Image.SourceRef ancestors) via ReadNodesByID, marking every queried ID
// as nil first so missing or off-path nodes never fall back to per-node Point.
func (p *pathNodes) prefetchNodes(ctx context.Context, refs []resourceuri.AttachmentRef) error {
	var frontier []kernel.NodeID
	seen := make(map[kernel.NodeID]struct{}, len(refs))
	enqueue := func(id kernel.NodeID) {
		if id == "" {
			return
		}
		if _, cached := p.nodes[id]; cached {
			return
		}
		if _, dup := seen[id]; dup {
			return
		}
		seen[id] = struct{}{}
		frontier = append(frontier, id)
	}
	for _, ref := range refs {
		if ref.Valid() {
			enqueue(ref.Node)
		}
	}
	const maxHops = 4
	for hop := 0; hop <= maxHops && len(frontier) > 0; hop++ {
		batch := frontier
		frontier = nil
		for _, id := range batch {
			p.nodes[id] = nil
		}
		fetched, err := p.br.ReadNodesByID(ctx, p.path, batch)
		if err != nil {
			return err
		}
		for i := range fetched {
			n := fetched[i].Node
			if _, ok := p.path.Ord(fetched[i].Ref); !ok {
				continue
			}
			p.nodes[n.ID] = &n
			p.branches[n.ID] = fetched[i].Ref.Branch
			if hop == maxHops {
				continue
			}
			for _, part := range n.Parts {
				if img, ok := part.(wire.Image); ok && !img.SourceRef.IsZero() {
					enqueue(img.SourceRef.Node)
				}
			}
		}
	}
	return nil
}

// node is node id when it is on the path, nil when it is not.
func (p *pathNodes) node(ctx context.Context, id kernel.NodeID) (*wire.Node, error) {
	if n, seen := p.nodes[id]; seen {
		return n, nil
	}
	n, err := p.read(ctx, id)
	if err != nil {
		return nil, err
	}
	p.nodes[id] = n
	return n, nil
}

func (p *pathNodes) read(ctx context.Context, id kernel.NodeID) (*wire.Node, error) {
	ref, err := p.refOf(ctx, id)
	if errors.Is(err, ErrImageNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if _, ok := p.path.Ord(ref); !ok {
		return nil, nil
	}
	p.branches[id] = ref.Branch
	raw, err := p.br.ReadRange(ctx, ref.Branch, ref.Seq, ref.Seq)
	if err != nil {
		return nil, err
	}
	if len(raw) != 1 {
		return nil, nil
	}
	e, err := wire.Upcast(raw[0])
	if err != nil {
		return nil, err
	}
	n, ok := e.(wire.Node)
	if !ok || n.ID != id {
		return nil, nil
	}
	return &n, nil
}
