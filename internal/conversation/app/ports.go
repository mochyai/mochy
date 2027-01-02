// Package app holds the conversation use cases and the ports they need.
// Use cases that join an outer Tx take Repos bound to it; standalone
// commands open their own through Deps.
package app

import (
	"context"
	"time"

	"github.com/mochyai/mochy/internal/conversation/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/msg/wire"
	"github.com/mochyai/mochy/internal/store"
)

// Repos are repositories bound to one store Tx; they commit or roll back
// together. The Tx itself is never seen here.
type Repos interface {
	Reads
	Leases() WriterLeases
	Imports() ImportRepo
	Purges() PurgeRepo
	Facts() FactSink
}

// Reads are repositories bound to one read snapshot.
type Reads interface {
	Trees() TreeRepo
	Branches() BranchRepo
	Metas() MetaRepo
	Snapshots() SnapshotRepo
	Snapshot() store.Snapshot
}

// SnapshotRepo stores immutable content-addressed tool declarations keyed by
// canonical sha256 hash. Put is INSERT ... ON CONFLICT (hash) DO NOTHING and
// leaves the Tx usable; Get returns every requested hash that exists (missing
// hashes are omitted from the map).
type SnapshotRepo interface {
	Put(ctx context.Context, snaps []wire.ToolSnapshot, now time.Time) error
	Get(ctx context.Context, hashes []string) (map[string]wire.ToolSnapshot, error)
}

// TreeRepo: Insert is INSERT … ON CONFLICT DO NOTHING on the primary key;
// a conflict leaves the Tx usable. MarkDeleted sets the tree's deleted_at
// and drops the receipts of the imports that wrote into it, so the same
// import may run again; its branches, logs and metas stay. Get does not
// see a deleted tree. LockOf locks the tree b belongs to for the rest of
// the Tx, so the Txs that delete from one tree take turns; a branch with
// no row locks nothing. SQLite's one writer already is the lock.
type TreeRepo interface {
	Get(ctx context.Context, id kernel.TreeID) (domain.Tree, error)
	LockOf(ctx context.Context, b kernel.BranchID) error
	Insert(ctx context.Context, t domain.Tree) (inserted bool, err error)
	MarkDeleted(ctx context.Context, id kernel.TreeID, at time.Time) error
}

// BranchRepo:
//   - WriteView reads in O(1); a missing row is ErrBranchDeleted.
//   - LockBranch locks the row for the rest of the Tx, so writers that
//     read then write state keyed by the branch take turns on it; a
//     missing row locks nothing. SQLite's one writer already is the lock.
//   - ForkPoint locates a node by id with its closed mark; an unknown node
//     is ErrForkPointInvalid.
//   - Genesis creates the stream bound to WriterKey(branch) first; an
//     existing stream returns existed=true and writes nothing.
//   - Append updates the row WHERE head=expected AND NOT deleted, telling
//     ErrBranchDeleted from ErrSeqConflict, appends with the fence and
//     writes the node index from the Committed closed marks.
//   - ReadRange reads seqs from..to inclusive.
//   - MarkDeleted keeps the row, its log and node index (a soft delete),
//     records at as its deleted_at with purge_at domain.PurgeDue(at), and
//     is conditioned on child_epoch: ErrForkRace when it moved.
//   - Map fills each row's LeafSeq and LeafAt from the node index, and
//     DeletedAt and PurgeAt from its purge schedule.
//   - NextNos allocates n message numbers, increasing, never reused; Append
//     writes each node's Committed.No to the node index.
//   - Point and PointByNo locate a node by id or by No; an unknown one is
//     ErrForkPointInvalid.
//   - LastNodeAt finds b's last node at or before seq upTo in the node
//     index, with its No; ok is false when there is none.
//   - ReadLog reads seqs from..to inclusive with each entry's No and
//     write time.
//   - NodeIndex reads every committed node of the tree's branches from the
//     node index, in no order, without bodies.
type BranchRepo interface {
	WriteView(ctx context.Context, b kernel.BranchID) (domain.WriteView, error)
	ReadView(ctx context.Context, b kernel.BranchID) (domain.WriteView, error)
	LockBranch(ctx context.Context, b kernel.BranchID) error
	ForkPoint(ctx context.Context, n kernel.NodeID) (ref wire.NodeRef, closed bool, err error)
	Map(ctx context.Context, t kernel.TreeID) (domain.TreeMap, map[kernel.BranchID]int64, error)
	Genesis(ctx context.Context, row domain.BranchRow, e wire.Entry, v domain.WriteView) (existed bool, err error)
	BumpChildEpoch(ctx context.Context, parent kernel.BranchID) error
	Append(ctx context.Context, b kernel.BranchID, expected kernel.Seq, lease *kernel.LeaseRef, next domain.WriteView, c []wire.Committed) ([]int64, error)
	ReadRange(ctx context.Context, b kernel.BranchID, from, to kernel.Seq) ([]wire.RawEntry, error)
	MarkDeleted(ctx context.Context, b kernel.BranchID, ifEpoch int64, at time.Time) error
	NextNos(ctx context.Context, n int) ([]int64, error)
	Point(ctx context.Context, n kernel.NodeID) (NodePoint, error)
	PointByNo(ctx context.Context, no int64) (NodePoint, error)
	LastNodeAt(ctx context.Context, b kernel.BranchID, upTo kernel.Seq) (seq kernel.Seq, no int64, ok bool, err error)
	ReadLog(ctx context.Context, b kernel.BranchID, from, to kernel.Seq) ([]domain.LogEntry, error)
	ReadWindowNodes(ctx context.Context, b kernel.BranchID, from, to kernel.Seq) ([]domain.LogEntry, error)
	ReadContextEntriesDesc(ctx context.Context, b kernel.BranchID, from, to kernel.Seq, limit int) ([]domain.LogEntry, error)
	ReadContextDeltas(ctx context.Context, b kernel.BranchID, from, to kernel.Seq) ([]domain.LogEntry, error)
	SumUsageBefore(ctx context.Context, prefixes []domain.PrefixRef) (domain.UsageSummary, error)
	ReadNodesByID(ctx context.Context, prefixes []domain.PrefixRef, ids []kernel.NodeID) ([]domain.AncestorNode, error)
	NodeIndex(ctx context.Context, t kernel.TreeID) ([]domain.IndexNode, error)
	ReadPhysicalRange(ctx context.Context, owner kernel.OwnerID, b kernel.BranchID, from, to kernel.Seq) (domain.PhysicalSlice, error)
}

// PurgedNode identifies one conversation node deleted by PurgeRepo.Cut so
// downstream contexts can remove its file references in the same Tx.
type PurgedNode struct {
	Owner    kernel.OwnerID
	BranchID kernel.BranchID
	NodeID   kernel.NodeID
}

// PurgeRepo is the purge of deleted branches, in the Repos Tx.
//   - Due lists, up to limit, the trees with a branch whose purge_at is at
//     or before now, and whether each tree is deleted.
//   - Cut deletes the log entries and node index of b above keep, at most
//     n, from the top, and moves the head down to match; it returns how
//     many entries it deleted, the head left, and the exact purged nodes.
//   - Drop removes branches whose log Cut emptied: their log head, node
//     index, meta, row and import receipts, and forgets their writer key
//     unless a process still holds it.
//   - DropTree removes a tree row whose branches are dropped.
//   - Schedule writes each branch's deleted_at and purge_at, zero as NULL.
type PurgeRepo interface {
	Due(ctx context.Context, now time.Time, limit int) ([]DueTree, error)
	LockTree(ctx context.Context, t kernel.TreeID) (exists bool, deleted bool, err error)
	Cut(ctx context.Context, b kernel.BranchID, keep kernel.Seq, n int) (int, kernel.Seq, []PurgedNode, []string, error)
	Drop(ctx context.Context, t kernel.TreeID, bs []kernel.BranchID) error
	DropTree(ctx context.Context, t kernel.TreeID) error
	Schedule(ctx context.Context, ts []domain.PurgeTime) error
	PurgeUnusedSnapshots(ctx context.Context, hashes []string, olderThan time.Time) (int, error)
}

// DueTree is a tree with a deleted branch due for its purge.
type DueTree struct {
	Tree    kernel.TreeID
	Owner   kernel.OwnerID
	Deleted bool
}

// NodePoint is a committed node's place: its ref, message number and
// whether no tool call is open after it.
type NodePoint struct {
	ID     kernel.NodeID
	Ref    wire.NodeRef
	No     int64
	Closed bool
}

// WriterLeases forwards to store.Leases on the Repos Tx; keys are only
// kernel.WriterKey(branch), held by the process identity, Held first. The
// adapter wraps store.ErrLeaseHeld as ErrLeaseHeld and passes every other
// error through.
type WriterLeases interface {
	Acquire(ctx context.Context, key string) (kernel.LeaseRef, error)
	Release(ctx context.Context, ref kernel.LeaseRef) error
	Forget(ctx context.Context, key string) error
}

// ImportRepo holds the import receipts and the per-owner import counter.
//   - Find reads owner's receipt of (source, key); found is false without one.
//   - Insert writes r unless the owner has a receipt of its (source, key)
//     already, then writes nothing and leaves the Tx usable.
//   - Take counts one import request of owner at now against limit per
//     window, in one conditional write: a window opens with the first
//     request and the count restarts once it is over. ok is false, and
//     nothing counted, when the window already holds limit requests.
type ImportRepo interface {
	Find(ctx context.Context, owner kernel.OwnerID, source, key string) (r domain.ImportReceipt, found bool, err error)
	Insert(ctx context.Context, r domain.ImportReceipt) (inserted bool, err error)
	Take(ctx context.Context, owner kernel.OwnerID, now time.Time, window time.Duration, limit int) (ok bool, err error)
}

// MetaRepo: Save CASes on the version and returns
// domain.ErrMetaVersionConflict on a mismatch. AutoTitle sets t only on a
// live branch with no title, in one conditional write that never races a
// CAS, and reports whether it did.
type MetaRepo interface {
	Get(ctx context.Context, b kernel.BranchID) (domain.BranchMeta, error)
	Titles(ctx context.Context, ids []kernel.BranchID) (map[kernel.BranchID]string, error)
	Insert(ctx context.Context, m domain.BranchMeta) error
	Save(ctx context.Context, m domain.BranchMeta) error
	AutoTitle(ctx context.Context, b kernel.BranchID, t domain.Title) (bool, error)
}

// FactSink receives conversation's facts in the current Tx; Listed folds
// them into the list in that Tx (D-r1-4).
type FactSink interface {
	Publish(ctx context.Context, facts ...wire.Fact) error
}
