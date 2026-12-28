package app

import (
	"context"
	"slices"
	"time"

	"github.com/mochyai/mochy/internal/conversation/domain"
	filesapp "github.com/mochyai/mochy/internal/files/app"
	filesdomain "github.com/mochyai/mochy/internal/files/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/msg/wire"
)

// AppendEntries appends to a branch inside the caller's Tx (claim, round
// commit, run end or an import batch). There is no owner check: only the
// attempt holding the branch's writer lease can append. ErrSeqConflict,
// ErrBranchDeleted and the store's ErrLeaseLost pass through.
type AppendEntries struct{}

func NewAppendEntries() AppendEntries { return AppendEntries{} }

func (AppendEntries) Do(ctx context.Context, r Repos, b kernel.BranchID, expected kernel.Seq, lease *kernel.LeaseRef, entries []wire.Entry) ([]wire.Committed, kernel.Seq, error) {
	br := r.Branches()
	v, err := br.WriteView(ctx, b)
	if err != nil {
		return nil, 0, err
	}
	return appendTo(ctx, r, v, expected, lease, entries, nil, nil, true)
}

// DoAtHead appends entries at the branch's current head with a single
// WriteView lock inside the caller's Tx.
func (AppendEntries) DoAtHead(ctx context.Context, r Repos, b kernel.BranchID, lease *kernel.LeaseRef, entries []wire.Entry) ([]wire.Committed, kernel.Seq, error) {
	v, err := r.Branches().WriteView(ctx, b)
	if err != nil {
		return nil, 0, err
	}
	return appendTo(ctx, r, v, v.Head, lease, entries, nil, nil, true)
}

// appendTo appends entries to v; at, when given, is the time each entry
// records, else they record the time of the write; nos, when given, are the
// nodes' message numbers, else the allocator's. title lets the first user
// turn name an untitled branch; a restore keeps the title as written.
func appendTo(ctx context.Context, r Repos, v domain.WriteView, expected kernel.Seq, lease *kernel.LeaseRef, entries []wire.Entry,
	at []time.Time, nos []int64, title bool) ([]wire.Committed, kernel.Seq, error) {
	br := r.Branches()
	points, err := segmentPoints(ctx, br, v, entries)
	if err != nil {
		return nil, 0, err
	}
	next, committed, facts, err := v.AppendNumbered(expected, lease, entries, points, nos)
	if err != nil {
		return nil, 0, err
	}
	if len(committed) == 0 {
		return nil, v.Head, nil
	}
	for i := range at {
		committed[i].At = at[i]
	}
	if err := bindCommittedUploads(ctx, r, v, committed); err != nil {
		return nil, 0, err
	}
	assignedNos, err := br.Append(ctx, v.Branch, expected, lease, next, committed)
	if err != nil {
		return nil, 0, err
	}
	if len(assignedNos) > 0 {
		domain.StampNos(committed, facts, assignedNos)
	}
	if title && v.Kind == wire.BranchUser {
		if t, ok := domain.AutoTitle(committed); ok {
			set, err := r.Metas().AutoTitle(ctx, v.Branch, t)
			if err != nil {
				return nil, 0, err
			}
			if set {
				facts = append(facts, wire.TitleSet{Branch: v.Branch, Text: t.Text, Source: t.Source})
			}
		}
	}
	if l, ok := r.Facts().(Listed); ok && l.List != nil {
		l.List.NoteRoute(v.Branch, v.Owner, v.Tree)
	}
	if err := r.Facts().Publish(ctx, facts...); err != nil {
		return nil, 0, err
	}
	return committed, next.Head, nil
}

// AppendSegment commits seg, a compaction of b's path through entry
// seg.UpTo, after expected, inside the caller's Tx and under its lease, and
// returns the head and the message number of keep, the first node the
// compaction leaves raw. seg.UpTo must be a closed node or a context entry
// on b's path before the head and past the segment in effect
// (domain.ErrSegmentRange otherwise); a keep not committed is
// domain.ErrForkPointInvalid.
func AppendSegment(ctx context.Context, r Repos, b kernel.BranchID, expected kernel.Seq, lease *kernel.LeaseRef,
	seg wire.Segment, keep kernel.NodeID) (kernel.Seq, int64, error) {
	kept, err := r.Branches().Point(ctx, keep)
	if err != nil {
		return 0, 0, err
	}
	_, head, err := NewAppendEntries().Do(ctx, r, b, expected, lease, []wire.Entry{seg})
	return head, kept.No, err
}

// bindCommittedUploads is the sole caller of files/app.BindConversationUploadsInTx.
// It is a zero-SQL no-op when committed contains no keyed image or file parts.
func bindCommittedUploads(ctx context.Context, r Repos, v domain.WriteView, committed []wire.Committed) error {
	ub, ok := r.(interface {
		bindUploads(ctx context.Context, req filesapp.BindUploadsRequest) ([]filesapp.BoundUpload, error)
	})
	if !ok {
		return nil
	}
	type partSlot struct {
		commitIdx int
		partIdx   int
	}
	var items []filesapp.UploadBindItem
	var slots []partSlot
	for ci, c := range committed {
		n, isNode := c.Entry.(wire.Node)
		if !isNode {
			continue
		}
		attach := wire.AttachmentIndices(n.Parts)
		for pi, p := range n.Parts {
			switch pt := p.(type) {
			case wire.Image:
				if pt.Key == "" || !pt.SourceRef.IsZero() {
					continue
				}
				items = append(items, filesapp.UploadBindItem{
					Key:       pt.Key,
					FileID:    filesdomain.FileID(pt.FileID),
					MediaType: pt.Mime,
					Size:      pt.Size,
					RefID:     filesdomain.FormatConvRefID(v.Branch, n.ID, attach[pi]),
					NodeID:    n.ID,
					PartIndex: len(slots),
				})
				slots = append(slots, partSlot{commitIdx: ci, partIdx: pi})
			case wire.File:
				if pt.Key == "" {
					continue
				}
				items = append(items, filesapp.UploadBindItem{
					Key:       pt.Key,
					FileID:    filesdomain.FileID(pt.FileID),
					Name:      pt.Name,
					MediaType: pt.Mime,
					Size:      pt.Size,
					RefID:     filesdomain.FormatConvRefID(v.Branch, n.ID, attach[pi]),
					NodeID:    n.ID,
					PartIndex: len(slots),
					Internal:  pt.Internal,
				})
				slots = append(slots, partSlot{commitIdx: ci, partIdx: pi})
			}
		}
	}
	if len(items) == 0 {
		return nil
	}
	bound, err := ub.bindUploads(ctx, filesapp.BindUploadsRequest{
		Owner:    v.Owner,
		TreeID:   v.Tree,
		BranchID: v.Branch,
		Items:    items,
	})
	if err != nil {
		return err
	}
	for _, b := range bound {
		if b.PartIndex < 0 || b.PartIndex >= len(slots) {
			continue
		}
		sl := slots[b.PartIndex]
		n, isNode := committed[sl.commitIdx].Entry.(wire.Node)
		if !isNode {
			continue
		}
		parts := slices.Clone(n.Parts)
		switch pt := parts[sl.partIdx].(type) {
		case wire.Image:
			if b.FileID != "" && pt.FileID == "" {
				pt.FileID = string(b.FileID)
			}
			if b.Size > 0 && pt.Size == 0 {
				pt.Size = b.Size
			}
			parts[sl.partIdx] = pt
		case wire.File:
			if b.FileID != "" && pt.FileID == "" {
				pt.FileID = string(b.FileID)
			}
			if b.Size > 0 && pt.Size == 0 {
				pt.Size = b.Size
			}
			parts[sl.partIdx] = pt
		}
		n.Parts = parts
		committed[sl.commitIdx].Entry = n
	}
	return nil
}
