package app

import (
	"context"
	"errors"
	"time"

	filesapp "github.com/mochyai/mochy/internal/files/app"
	filesdomain "github.com/mochyai/mochy/internal/files/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/msg/wire"
)

// BackfillNode is one legacy conversation node returned by BackfillScanner.
type BackfillNode struct {
	Owner     kernel.OwnerID
	TreeID    kernel.TreeID
	BranchID  kernel.BranchID
	NodeID    kernel.NodeID
	CreatedAt time.Time
	Parts     wire.Parts
}

// BackfillScanFunc pages committed conversation nodes in deterministic ID order,
// returning decoded nodes, the last scanned node cursor, and raw scanned row count.
type BackfillScanFunc func(ctx context.Context, cursor string, limit int) ([]BackfillNode, string, int, error)

const backfillBatchSize = 200

// RefBackfiller scans legacy pre-convergence conversation nodes in L3 and
// records their attachment references via L2 files/app.RefService, keeping a
// durable cursor and completion marker so incomplete backfills are never
// treated as zero references during delete-impact checks.
type RefBackfiller struct {
	scan BackfillScanFunc
	refs *filesapp.RefService
}

// NewRefBackfiller constructs a RefBackfiller over scan and refs.
func NewRefBackfiller(scan BackfillScanFunc, refs *filesapp.RefService) *RefBackfiller {
	return &RefBackfiller{scan: scan, refs: refs}
}

// Run scans remaining nodes from the persisted cursor until complete or ctx ends.
func (b *RefBackfiller) Run(ctx context.Context) error {
	if b == nil {
		return nil
	}
	if b.scan == nil {
		return errors.New("conversation: backfill scanner is required")
	}
	if b.refs == nil {
		return nil
	}
	cursor, completed, err := b.refs.BackfillState(ctx)
	if err != nil || completed {
		return err
	}
	// Mark backfill active before scanning so concurrent delete-impact checks
	// do not treat legacy entries as having zero references while scanning.
	if cursor == "" {
		if err := b.refs.SaveBackfillState(ctx, "0", false); err != nil {
			return err
		}
	}
	scanCursor := cursor
	if scanCursor == "0" {
		scanCursor = ""
	}
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		nodes, nextCursor, rawCount, err := b.scan(ctx, scanCursor, backfillBatchSize)
		if err != nil {
			return err
		}
		var batch []filesdomain.FileReference
		for _, n := range nodes {
			attach := wire.AttachmentIndices(n.Parts)
			for i, p := range n.Parts {
				var key, fid string
				switch pt := p.(type) {
				case wire.Image:
					if !pt.SourceRef.IsZero() {
						continue
					}
					key, fid = pt.Key, pt.FileID
				case wire.File:
					key, fid = pt.Key, pt.FileID
				default:
					continue
				}
				if key == "" {
					continue
				}
				objID, resolvedFileID, ok, err := b.refs.ResolveBackfillKey(ctx, n.Owner, key)
				if err != nil {
					return err
				}
				if !ok {
					// Legacy s3_key row with no files_objects row: skip cleanly.
					continue
				}
				fileID := filesdomain.FileID(fid)
				if fileID == "" {
					fileID = resolvedFileID
				}
				batch = append(batch, filesdomain.FileReference{
					Owner:     n.Owner,
					ObjectID:  objID,
					FileID:    fileID,
					RefKind:   filesdomain.RefKindConvNode,
					RefScope:  string(n.TreeID),
					BranchID:  n.BranchID,
					NodeID:    n.NodeID,
					RefID:     filesdomain.FormatConvRefID(n.BranchID, n.NodeID, attach[i]),
					CreatedAt: n.CreatedAt,
				})
			}
		}
		if err := b.refs.RecordBackfillRefs(ctx, batch); err != nil {
			return err
		}
		done := rawCount < backfillBatchSize
		persistCursor := nextCursor
		if persistCursor == "" {
			persistCursor = scanCursor
		}
		if err := b.refs.SaveBackfillState(ctx, persistCursor, done); err != nil {
			return err
		}
		if done {
			return nil
		}
		scanCursor = nextCursor
	}
}
