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
	Ref       resourceuri.AttachmentRef
	Key       string
	FileID    filesdomain.FileID
	Name      string
	Mime      string
	Size      int64
	IsImage   bool
	Image     wire.Image
	OriginKey string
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

// ResolvedAttachment is one reference ResolveAttachments found: the image
// and its wire.ImageOriginKey, a copy's original looked up on the same
// path. Deleted is true when the reference was revoked by user delete.
type ResolvedAttachment struct {
	Ref       resourceuri.AttachmentRef
	Image     wire.Image
	OriginKey string
	Deleted   bool
}

// ResolveAttachments is ResolveAttachment for each of refs, in their order,
// on one read snapshot. A reference that does not reach a stored image is
// left out; revoked references are returned with Deleted=true; only the
// branch's own errors fail the call.
func (s *Service) ResolveAttachments(ctx context.Context, owner kernel.OwnerID, branch kernel.BranchID, refs []resourceuri.AttachmentRef) ([]ResolvedAttachment, error) {
	type resolvedWithID struct {
		att   ResolvedAttachment
		refID string
	}
	var found []resolvedWithID
	err := s.view.View(ctx, func(ctx context.Context, r Reads) error {
		found = nil
		p, err := ownedPath(ctx, r.Branches(), owner, branch)
		if err != nil {
			return err
		}
		for _, ref := range refs {
			img, refID, err := p.imageWithRefID(ctx, ref)
			if errors.Is(err, ErrImageNotFound) {
				continue
			}
			if err != nil {
				return err
			}
			var lookupErr error
			origin := wire.ImageOriginKey(ref.Node, ref.Index, img, func(src resourceuri.AttachmentRef) (string, bool) {
				o, err := p.image(ctx, src)
				if err != nil && !errors.Is(err, ErrImageNotFound) {
					lookupErr = err
				}
				return o.Key, err == nil
			})
			if lookupErr != nil {
				return lookupErr
			}
			found = append(found, resolvedWithID{
				att:   ResolvedAttachment{Ref: ref, Image: img, OriginKey: origin},
				refID: refID,
			})
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	out := make([]ResolvedAttachment, 0, len(found))
	for _, item := range found {
		if s.refs != nil {
			if cerr := s.refs.CheckRefLive(ctx, owner, item.refID, filesdomain.FileID(item.att.Image.FileID), item.att.Image.Key); errors.Is(cerr, filesdomain.ErrObjectDeleted) {
				item.att.Deleted = true
			} else if cerr != nil {
				return nil, cerr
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
	onPath := make(map[kernel.NodeID]wire.Parts, len(rows))
	// A depth-first walk: ^i on the stack leaves row i, taking its node
	// off the path once every row below it is done.
	for len(stack) > 0 {
		i := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		if i < 0 {
			delete(onPath, rows[^i].Node.ID)
			continue
		}
		n := rows[i].Node
		onPath[n.ID] = n.Parts
		out[i] = textAttachments(n, onPath)
		stack = append(stack, ^i)
		stack = append(stack, children[i]...)
	}
	return out
}

// textAttachments are the stored images on onPath, n's path, that the
// references in assistant node n's text name.
func textAttachments(n wire.Node, onPath map[kernel.NodeID]wire.Parts) []ResolvedAttachment {
	if n.Role != wire.RoleAssistant {
		return nil
	}
	var texts []string
	for _, p := range n.Parts {
		if t, ok := p.(wire.Text); ok {
			texts = append(texts, t.Text)
		}
	}
	reach := func(ref resourceuri.AttachmentRef) (wire.Image, bool) {
		parts, on := onPath[ref.Node]
		img, err := storedImage(parts, ref.Index)
		return img, on && err == nil
	}
	origin := func(src resourceuri.AttachmentRef) (string, bool) {
		img, ok := reach(src)
		return img.Key, ok
	}
	var out []ResolvedAttachment
	for _, ref := range resourceuri.FindAttachments(strings.Join(texts, "\n")) {
		if img, ok := reach(ref); ok {
			out = append(out, ResolvedAttachment{Ref: ref, Image: img, OriginKey: wire.ImageOriginKey(ref.Node, ref.Index, img, origin)})
		}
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
// ref_id (following SourceRef to the root original's ref_id when applicable).
func (p *pathNodes) imageWithRefID(ctx context.Context, ref resourceuri.AttachmentRef) (wire.Image, string, error) {
	img, err := p.image(ctx, ref)
	if err != nil {
		return wire.Image{}, "", err
	}
	checkRef := ref
	if !img.SourceRef.IsZero() {
		if orig, oerr := p.image(ctx, img.SourceRef); oerr == nil {
			if img.FileID == "" {
				img.FileID = orig.FileID
			}
			checkRef = img.SourceRef
		}
	}
	return img, p.refIDFor(checkRef), nil
}

func (p *pathNodes) refIDFor(ref resourceuri.AttachmentRef) string {
	b := p.branches[ref.Node]
	if b == "" {
		return ""
	}
	return filesdomain.FormatConvRefID(b, ref.Node, ref.Index)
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
				Ref:    ref,
				Key:    v.Key,
				FileID: filesdomain.FileID(v.FileID),
				Name:   v.Name,
				Mime:   v.Mime,
				Size:   v.Size,
			}, p.refIDFor(ref), nil
		}
	case wire.Image:
		if v.Key == "" {
			break
		}
		target := v
		checkRef := ref
		if !v.SourceRef.IsZero() {
			orig, oerr := p.image(ctx, v.SourceRef)
			if oerr != nil {
				return AuthorizedAttachment{}, "", oerr
			}
			target = orig
			checkRef = v.SourceRef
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
			Ref:       ref,
			Key:       target.Key,
			FileID:    filesdomain.FileID(target.FileID),
			Mime:      target.Mime,
			Size:      target.Size,
			IsImage:   true,
			Image:     v,
			OriginKey: origin,
		}, p.refIDFor(checkRef), nil
	}
	return AuthorizedAttachment{}, "", ErrImageNotFound
}

// storedImage is the stored image attachment idx of parts is; a file there
// is ErrAttachmentNotImage, an inline-only image or no attachment
// ErrImageNotFound.
func storedImage(parts wire.Parts, idx int) (wire.Image, error) {
	part, _ := wire.AttachmentAt(parts, idx)
	switch v := part.(type) {
	case wire.File:
		return wire.Image{}, ErrAttachmentNotImage
	case wire.Image:
		if v.Key != "" {
			return v, nil
		}
	}
	return wire.Image{}, ErrImageNotFound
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
