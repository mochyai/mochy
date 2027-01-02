package app

import (
	"context"
	"path"
	"strings"
	"time"

	"github.com/mochyai/mochy/internal/conversation/domain"
	filesapp "github.com/mochyai/mochy/internal/files/app"
	filesdomain "github.com/mochyai/mochy/internal/files/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/msg/wire"
	"github.com/mochyai/mochy/internal/resourceuri"
)

// BranchFile is one uploaded, delivered, or referenced attachment visible on
// a branch's path, enriched with batched revocation and Cloud Space metadata.
type BranchFile struct {
	ID        string
	FileID    string
	Ref       string
	Name      string
	Path      string
	Mime      string
	Size      int64
	Source    string
	NodeID    kernel.NodeID
	Deleted   bool
	CreatedAt time.Time
}

// ListBranchFiles collects all attachment parts visible on owner's branch b and
// resolves their revocation state and current Cloud Space paths in one batched
// transaction (instead of 2N per-item transactions).
func (s *Service) ListBranchFiles(ctx context.Context, owner kernel.OwnerID, b kernel.BranchID, refs *filesapp.RefService, includeSpace bool) ([]BranchFile, error) {
	var hist domain.History
	err := s.view.View(ctx, func(ctx context.Context, rd Reads) error {
		st, err := BranchStatusOf(ctx, rd, b)
		if err != nil {
			return err
		}
		if st.Deleted {
			return domain.ErrBranchDeleted
		}
		if st.Owner != owner {
			return domain.ErrForbidden
		}
		hist, err = NewReadBranchRows(rd.Branches()).Do(ctx, owner, b)
		return err
	})
	if err != nil {
		return nil, err
	}
	if refs == nil {
		refs = s.refs
	}

	type rawItem struct {
		file  BranchFile
		refID string
		key   string
	}
	items := make([]rawItem, 0)
	queries := make([]filesapp.BranchAttachmentQuery, 0)
	seenRef := make(map[string]bool)
	for _, row := range hist.Rows {
		n := row.Node
		attach := wire.AttachmentIndices(n.Parts)
		for i, p := range n.Parts {
			var key, fid, name, mimeType string
			var size int64
			switch pt := p.(type) {
			case wire.Image:
				if pt.Key == "" || !pt.SourceRef.IsZero() {
					continue
				}
				key, fid, mimeType, size = pt.Key, pt.FileID, pt.Mime, pt.Size
				name = path.Base(pt.Key)
			case wire.File:
				if pt.Key == "" || pt.Internal {
					continue
				}
				key, fid, name, mimeType, size = pt.Key, pt.FileID, pt.Name, pt.Mime, pt.Size
				if name == "" {
					name = path.Base(pt.Key)
				}
			default:
				continue
			}
			ref := resourceuri.FormatAttachment(n.ID, attach[i])
			if seenRef[ref] {
				continue
			}
			seenRef[ref] = true
			source := "uploaded"
			if n.Role == wire.RoleAssistant || n.Role == wire.RoleTool {
				source = "delivered"
			}
			physBranch := row.Ref.Branch
			if physBranch == "" {
				physBranch = row.Branch
			}
			refID := filesdomain.FormatConvRefID(physBranch, n.ID, attach[i])
			id := ref
			if fid != "" {
				id = fid
			}
			if mimeType == "" {
				mimeType = "application/octet-stream"
			}
			items = append(items, rawItem{
				file: BranchFile{
					ID:        id,
					FileID:    fid,
					Ref:       ref,
					Name:      name,
					Mime:      mimeType,
					Size:      size,
					Source:    source,
					NodeID:    n.ID,
					CreatedAt: row.At,
				},
				refID: refID,
				key:   key,
			})
			queries = append(queries, filesapp.BranchAttachmentQuery{
				RefID:  refID,
				FileID: filesdomain.FileID(fid),
				Key:    key,
			})
		}
	}

	var statuses map[string]filesapp.BranchAttachmentStatus
	if refs != nil && len(queries) > 0 {
		statuses, err = refs.ResolveBranchAttachments(ctx, owner, queries, includeSpace)
		if err != nil {
			return nil, err
		}
	}

	out := make([]BranchFile, 0, len(items))
	for _, it := range items {
		bf := it.file
		if st, ok := statuses[it.refID]; ok {
			bf.Deleted = st.Deleted
			if !st.Deleted && st.SpacePath != "" {
				bf.Path = st.SpacePath
				if bf.Name == "" || strings.HasPrefix(bf.Name, "o/") {
					bf.Name = st.BaseName
				}
				if bf.Size == 0 || bf.FileID != "" {
					bf.Size = st.Size
				}
			}
		}
		out = append(out, bf)
	}
	return out, nil
}
