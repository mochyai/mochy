package app

import (
	"context"
	"iter"

	"github.com/mochyai/mochy/internal/conversation/domain"
	filesapp "github.com/mochyai/mochy/internal/files/app"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/msg/wire"
	"github.com/mochyai/mochy/internal/store"
)

// History is a branch path folded in one snapshot: Segment is the segment
// in effect (SegmentOf), nil for none, View.Head the expected seq of
// the next append, and Snapshots holds every content-addressed ToolSnapshot
// referenced by any context entry on the path. Its entries are as stored;
// a reader that shows them to a model converts them itself.
type History struct {
	Kind      wire.BranchKind
	View      wire.PathView
	Segment   *domain.SegmentView
	Snapshots map[string]wire.ToolSnapshot
}

// Viewer supplies conversation reads in a fresh or an already-open snapshot.
type Viewer interface {
	View(ctx context.Context, fn func(context.Context, Reads) error) error
	ReadBind(store.Snapshot) Reads
}

// Service is conversation for the contexts above it: Bind joins a Tx the
// caller opened, View reads one snapshot, and the reads below are its
// queries outside a Tx.
type Service struct {
	bind              Binder
	view              Viewer
	refs              *filesapp.RefService
	disableCloudSpace bool
}

func NewService(bind Binder, view Viewer) *Service {
	return &Service{bind: bind, view: view}
}

// WithFiles attaches files' RefService so appendTo binds uploads in-tx and
// attachment resolution enforces centralized revocation before key access.
func (s *Service) WithFiles(refs *filesapp.RefService, disableCloudSpace bool) *Service {
	s.refs = refs
	s.disableCloudSpace = disableCloudSpace
	return s
}

// WithFilesIfUnset returns a shallow copy of s with refs attached when s has
// no RefService wired yet, preserving s unchanged when refs are already wired.
func (s *Service) WithFilesIfUnset(refs *filesapp.RefService, disableCloudSpace bool) *Service {
	if s == nil || refs == nil || s.refs != nil {
		return s
	}
	return &Service{bind: s.bind, view: s.view, refs: refs, disableCloudSpace: disableCloudSpace}
}

// Bind returns conversation's Repos in tx, publishing to facts.
func (s *Service) Bind(tx store.Tx, facts FactSink) Repos {
	r := s.bind(tx, facts)
	if s.refs != nil {
		return boundWithFiles{Repos: r, tx: tx, refs: s.refs, disableCloudSpace: s.disableCloudSpace}
	}
	return r
}

type boundWithFiles struct {
	Repos
	tx                store.Tx
	refs              *filesapp.RefService
	disableCloudSpace bool
}

func (b boundWithFiles) bindUploads(ctx context.Context, req filesapp.BindUploadsRequest) ([]filesapp.BoundUpload, error) {
	req.DisableCloudSpace = b.disableCloudSpace
	return b.refs.BindConversationUploadsInTx(ctx, b.tx, req)
}

// View runs fn on one read snapshot.
func (s *Service) View(ctx context.Context, fn func(ctx context.Context, r Reads) error) error {
	if s.refs == nil {
		return s.view.View(ctx, fn)
	}
	return s.view.View(ctx, func(ctx context.Context, r Reads) error {
		return fn(ctx, readsWithFiles{Reads: r, refs: s.refs})
	})
}

type readsWithFiles struct {
	Reads
	refs *filesapp.RefService
}

func (r readsWithFiles) fileRefs() *filesapp.RefService { return r.refs }

// ReadBind binds conversation reads to an already-open read snapshot so a
// caller can read conversation tables atomically alongside its own tables
// under DB.Read without opening a write transaction.
func (s *Service) ReadBind(sn store.Snapshot) Reads {
	r := s.view.ReadBind(sn)
	if s.refs != nil {
		return readsWithFiles{Reads: r, refs: s.refs}
	}
	return r
}

// HistoryAt reads the visible path from the same snapshot as a caller's other facts.
func (s *Service) HistoryAt(sn store.Snapshot) ReadHistory {
	return NewReadHistory(s.view.ReadBind(sn).Branches())
}

// BranchTitles returns the current title text for each branch in ids that has
// one set, in a single read snapshot. Missing or unset titles are omitted.
func (s *Service) BranchTitles(ctx context.Context, ids []kernel.BranchID) (map[kernel.BranchID]string, error) {
	if len(ids) == 0 {
		return map[kernel.BranchID]string{}, nil
	}
	var out map[kernel.BranchID]string
	err := s.View(ctx, func(ctx context.Context, r Reads) error {
		out = nil
		titles, err := r.Metas().Titles(ctx, ids)
		if err != nil {
			return err
		}
		out = titles
		return nil
	})
	if err != nil {
		return nil, err
	}
	if out == nil {
		return map[kernel.BranchID]string{}, nil
	}
	return out, nil
}

// ReadMessages folds b from the root in one read snapshot.
func (s *Service) ReadMessages(ctx context.Context, b kernel.BranchID) (History, error) {
	var h History
	err := s.view.View(ctx, func(ctx context.Context, r Reads) (err error) {
		h, err = s.history(ctx, r, b)
		return err
	})
	return h, err
}

// Range yields the nodes of owner's branch b, read in one snapshot that is
// closed before the first yield. A branch of another owner fails as a
// missing tree.
func (s *Service) Range(ctx context.Context, owner kernel.OwnerID, b kernel.BranchID) iter.Seq2[wire.Node, error] {
	return func(yield func(wire.Node, error) bool) {
		var view wire.PathView
		err := s.view.View(ctx, func(ctx context.Context, r Reads) error {
			v, err := r.Branches().WriteView(ctx, b)
			if err != nil {
				return err
			}
			if err := v.Authorize(owner); err != nil {
				return err
			}
			view, err = NewFoldBranch(r.Branches()).Do(ctx, b)
			return err
		})
		if err != nil {
			yield(wire.Node{}, err)
			return
		}
		for _, e := range view.Entries {
			n, ok := e.Entry.(wire.Node)
			if !ok {
				continue
			}
			if !yield(n, nil) {
				return
			}
		}
	}
}

// Status returns b's owner, tree and deleted mark; a purged branch is
// ErrBranchDeleted.
func (s *Service) Status(ctx context.Context, b kernel.BranchID) (st domain.BranchStatus, err error) {
	err = s.view.View(ctx, func(ctx context.Context, r Reads) (err error) {
		st, err = BranchStatusOf(ctx, r, b)
		return err
	})
	return st, err
}

// TreeOwner returns tree's owner; a missing or deleted tree is
// ErrTreeNotFound.
func (s *Service) TreeOwner(ctx context.Context, tree kernel.TreeID) (o kernel.OwnerID, err error) {
	err = s.view.View(ctx, func(ctx context.Context, r Reads) (err error) {
		o, err = TreeOwnerOf(ctx, r, tree)
		return err
	})
	return o, err
}

// Tail returns the last visible node of b's path.
func (s *Service) Tail(ctx context.Context, b kernel.BranchID) (tail domain.Tail, err error) {
	err = s.view.View(ctx, func(ctx context.Context, r Reads) (err error) {
		tail, err = TailOf(ctx, r, b)
		return err
	})
	return tail, err
}

// Leaf returns the last node on b's path.
func (s *Service) Leaf(ctx context.Context, b kernel.BranchID) (leaf kernel.NodeID, err error) {
	err = s.view.View(ctx, func(ctx context.Context, r Reads) (err error) {
		leaf, err = LeafOf(ctx, r, b)
		return err
	})
	return leaf, err
}

// Dangling returns the positions of run's calls still open on b.
func (s *Service) Dangling(ctx context.Context, b kernel.BranchID, run kernel.RunID) (ps []kernel.Pos, err error) {
	err = s.view.View(ctx, func(ctx context.Context, r Reads) (err error) {
		ps, err = DanglingOf(ctx, r, b, run)
		return err
	})
	return ps, err
}

// BranchRows is ReadBranchRows on one read snapshot.
func (s *Service) BranchRows(ctx context.Context, owner kernel.OwnerID, b kernel.BranchID) (h domain.History, err error) {
	err = s.view.View(ctx, func(ctx context.Context, r Reads) (err error) {
		h, err = NewReadBranchRows(r.Branches()).Do(ctx, owner, b)
		return err
	})
	return h, err
}

// BranchTreeRows is ReadBranchTreeRows on one read snapshot.
func (s *Service) BranchTreeRows(ctx context.Context, owner kernel.OwnerID, b kernel.BranchID) (rows []domain.Row, err error) {
	err = s.view.View(ctx, func(ctx context.Context, r Reads) (err error) {
		rows, err = NewReadBranchTreeRows(r.Branches()).Do(ctx, owner, b)
		return err
	})
	return rows, err
}

// BranchLeaf is ResolveLeaf on one read snapshot; running is read before
// it, so a run starting or ending in between only changes which branch
// opens.
func (s *Service) BranchLeaf(ctx context.Context, owner kernel.OwnerID, b kernel.BranchID, running map[kernel.BranchID]bool) (leaf kernel.BranchID, err error) {
	err = s.view.View(ctx, func(ctx context.Context, r Reads) (err error) {
		leaf, err = NewResolveLeaf(r.Branches()).Do(ctx, owner, b, running)
		return err
	})
	return leaf, err
}

// LastActiveBranch is LastActiveBranchIn on one read snapshot.
func (s *Service) LastActiveBranch(ctx context.Context, owner kernel.OwnerID, tree kernel.TreeID) (b kernel.BranchID, err error) {
	err = s.view.View(ctx, func(ctx context.Context, r Reads) (err error) {
		b, err = LastActiveBranchIn(ctx, r, owner, tree)
		return err
	})
	return b, err
}

func (s *Service) history(ctx context.Context, r Reads, b kernel.BranchID) (History, error) {
	wv, err := r.Branches().WriteView(ctx, b)
	if err != nil {
		return History{}, err
	}
	v, err := foldPrefixes(ctx, r.Branches(), wv.Path)
	if err != nil {
		return History{}, err
	}
	var snaps map[string]wire.ToolSnapshot
	if hashes := collectSnapshotHashes(v.Entries); len(hashes) > 0 {
		snaps, err = r.Snapshots().Get(ctx, hashes)
		if err != nil {
			return History{}, err
		}
	}
	return History{Kind: wv.Kind, View: v, Segment: SegmentOf(v), Snapshots: snaps}, nil
}
