// Package app holds the files use cases, one type each, and the ports they
// need: store.Transactor, Binder and Store for state, Blobs for bytes, Clock for
// time. Blob I/O never happens inside a transaction.
package app

import (
	"context"
	"io"
	"time"

	"github.com/mochyai/mochy/internal/blob"
	"github.com/mochyai/mochy/internal/files/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/store"
)

// txRepos runs fn in one Tx or Read snapshot of t with the Store b binds to it.
type txRepos struct {
	t store.Transactor
	b Binder
}

func (a txRepos) do(ctx context.Context, fn func(s Store) error) error {
	return a.t.InTx(ctx, func(ctx context.Context, tx store.Tx) error { return fn(a.b.Bind(ctx, tx)) })
}

func (a txRepos) doTx(ctx context.Context, fn func(tx store.Tx, s Store) error) error {
	return a.t.InTx(ctx, func(ctx context.Context, tx store.Tx) error { return fn(tx, a.b.Bind(ctx, tx)) })
}

func (a txRepos) read(ctx context.Context, fn func(s Store) error) error {
	if r, ok := a.t.(store.SnapshotReader); ok {
		return r.Read(ctx, func(_ context.Context, s store.Snapshot) error { return fn(a.b.Rows(s)) })
	}
	return a.do(ctx, fn)
}

func (a txRepos) readSnapshot(ctx context.Context, fn func(ctx context.Context, sn store.Snapshot, s Store) error) error {
	if r, ok := a.t.(store.SnapshotReader); ok {
		return r.Read(ctx, func(rCtx context.Context, sn store.Snapshot) error { return fn(rCtx, sn, a.b.Rows(sn)) })
	}
	return a.t.InTx(ctx, func(tCtx context.Context, tx store.Tx) error { return fn(tCtx, tx, a.b.Bind(tCtx, tx)) })
}

// Version is the CAS version of an object row. A new row is written with
// Expected 0 and starts at 1; each write adds 1.
type Version int64

// firstVersion is the version of a row just inserted.
const firstVersion Version = 1

// Store is bound to one transaction and takes no ctx. Another owner's rows
// read as domain.ErrNotFound. Every Apply write is a CAS: objects by
// Version, entries by EntryToken; a failed CAS or a unique clash is
// domain.ErrVersionConflict.
type Store interface {
	Object(owner kernel.OwnerID, id domain.ObjectID) (domain.Object, Version, error)
	ObjectByIdem(owner kernel.OwnerID, idemKey string) (domain.Object, Version, error)
	// ObjectByKey reads the named attachment stored under key; an
	// (owner, key) pair holds at most one, and an insert that clashes is
	// domain.ErrVersionConflict.
	ObjectByKey(owner kernel.OwnerID, key string) (domain.Object, Version, error)
	// ObjectsByKeys returns the objects matching keys by blob_key for owner.
	ObjectsByKeys(owner kernel.OwnerID, keys []string) (map[string]domain.Object, error)
	// Objects returns the rows found, in no order; missing IDs are skipped.
	Objects(owner kernel.OwnerID, ids []domain.ObjectID) ([]domain.Object, error)
	Entry(owner kernel.OwnerID, p domain.Path) (domain.SpaceEntry, error)
	// Entries returns the entries found among ps.
	Entries(owner kernel.OwnerID, ps []domain.Path) (map[domain.Path]domain.EntryView, error)
	// ListEntries pages the entries below dir in path order, and the direct
	// subdirectories of dir that hold entries.
	ListEntries(owner kernel.OwnerID, dir domain.Path, cursor string, limit int) ([]domain.EntryView, []domain.Path, string, error)
	// Level reads the entries directly in dir in path order, and dir's
	// direct subdirectories: those holding entries and those of a folder
	// made below dir.
	Level(owner kernel.OwnerID, dir domain.Path) ([]domain.EntryView, []domain.Path, error)
	// Folders reads the folders made below dir, in path order.
	Folders(owner kernel.OwnerID, dir domain.Path) ([]domain.Path, error)
	// PutFolder records an empty folder, idempotently; DropFolders forgets
	// dir and every folder below it.
	PutFolder(owner kernel.OwnerID, p domain.Path) error
	DropFolders(owner kernel.OwnerID, dir domain.Path) error
	// EnsureSpaceID returns owner's cloud space ID, creating it with
	// candidate at now when owner does not have one yet.
	EnsureSpaceID(owner kernel.OwnerID, candidate string, now time.Time) (string, error)
	// EnsureDefaultFolders seeds defaults once per owner when the owner's space
	// has not been initialized yet and holds no entries or folders.
	EnsureDefaultFolders(owner kernel.OwnerID, candidateSpaceID string, defaults []domain.Path, now time.Time) (bool, error)
	// MarkDefaultFoldersSeeded marks owner's space as initialized so future
	// root listings do not re-seed default folders.
	MarkDefaultFoldersSeeded(owner kernel.OwnerID, candidateSpaceID string, now time.Time) error
	// LockOwnerNamespace acquires owner's transaction-scoped namespace lock on
	// PG (no-op on SQLite). Must run AFTER any conversation or environment lock.
	LockOwnerNamespace(owner kernel.OwnerID) error

	EntryByFileID(owner kernel.OwnerID, id domain.FileID) (domain.SpaceEntry, error)
	EntriesByFileIDs(owner kernel.OwnerID, ids []domain.FileID) (map[domain.FileID]domain.EntryView, error)
	FirstFileIDByObject(owner kernel.OwnerID, objID domain.ObjectID) (domain.FileID, error)
	EntriesBelow(owner kernel.OwnerID, dir domain.Path) ([]domain.EntryView, error)
	// EntriesByPrefix pages entries across all owners whose path starts with
	// prefix (exact case-sensitive match), ordered by (owner, path) after
	// (afterOwner, afterPath).
	EntriesByPrefix(prefix string, afterOwner kernel.OwnerID, afterPath string, limit int) ([]domain.EntryView, error)
	CountEntriesByObject(owner kernel.OwnerID, objID domain.ObjectID) (int, error)
	CountEntriesByObjects(owner kernel.OwnerID, objIDs []domain.ObjectID) (map[domain.ObjectID]int, error)
	MoveEntryRow(owner kernel.OwnerID, src, dst domain.Path, expected domain.EntryToken, expectedFileID domain.FileID, newVersion int64, now time.Time) error
	MoveFolders(owner kernel.OwnerID, srcDir, dstDir domain.Path) error
	MoveSubtree(owner kernel.OwnerID, srcDir, dstDir domain.Path, moves []EntryMove, now time.Time) error
	UpdateObjectTarget(owner kernel.OwnerID, id domain.ObjectID, target domain.Path) error

	InsertReferences(refs []domain.FileReference) error
	ListReferencesByFiles(owner kernel.OwnerID, fileIDs []domain.FileID) ([]domain.FileReference, error)
	ReferencesByRefIDs(owner kernel.OwnerID, refIDs []string) ([]domain.FileReference, error)
	RevokedFileIDs(owner kernel.OwnerID, fileIDs []domain.FileID) (map[domain.FileID]bool, error)
	ListReferencesByBranch(owner kernel.OwnerID, branch kernel.BranchID) ([]domain.FileReference, error)
	CountActiveRefsByObject(owner kernel.OwnerID, objID domain.ObjectID) (int, error)
	HasActiveRefForFileObject(owner kernel.OwnerID, fileID domain.FileID, objID domain.ObjectID) (bool, error)
	HasRevokedRefForObject(owner kernel.OwnerID, objID domain.ObjectID) (bool, error)
	// RevokedObjectIDs returns the subset of objIDs that have at least one
	// revoked reference row for owner.
	RevokedObjectIDs(owner kernel.OwnerID, objIDs []domain.ObjectID) (map[domain.ObjectID]bool, error)
	CheckRefState(owner kernel.OwnerID, refID string, fileID domain.FileID) (found bool, revoked bool, err error)
	RevokeReferencesByFiles(owner kernel.OwnerID, fileIDs []domain.FileID, now time.Time) ([]domain.ObjectID, error)
	DeleteNodeRefs(owner kernel.OwnerID, branch kernel.BranchID, node kernel.NodeID) ([]domain.ObjectID, error)
	DeleteBranchRefs(owner kernel.OwnerID, branches []kernel.BranchID) ([]domain.ObjectID, error)

	SessionFolder(owner kernel.OwnerID, treeID kernel.TreeID) (domain.SessionFolder, bool, error)
	UploadTrees(owner kernel.OwnerID, dirs []domain.Path) (map[domain.Path]kernel.TreeID, error)
	UpsertSessionFolder(f domain.SessionFolder) error
	MoveSessionFolders(owner kernel.OwnerID, srcDir, dstDir domain.Path) (int, error)
	DropSessionFolders(owner kernel.OwnerID, dir domain.Path) error
	DeleteSessionFoldersByTrees(owner kernel.OwnerID, trees []kernel.TreeID) error
	// PendingEntryObjects returns uncommitted UseEntry objects in Pending state
	// for owner so callers holding LockOwnerNamespace can expire overlapping ones.
	PendingEntryObjects(owner kernel.OwnerID) ([]domain.Object, []Version, error)

	BackfillState(name string) (cursor string, completed bool, err error)
	SaveBackfillState(name, cursor string, completedAt *time.Time) error
	SaveBackfillStateCAS(name, expectedCursor, nextCursor string, completedAt *time.Time) (advanced bool, err error)

	Apply(ch Changes) error
}

// Changes is one atomic write set.
type Changes struct {
	Objects     []ObjectWrite
	Entries     []EntryWrite
	DropObjects []ObjectRef
	// Reclaim is queued by the Binder's Store after the rows, not written
	// by Rows; it is idempotent per (ID, Stage).
	Reclaim []ReclaimAt
}

// ObjectWrite inserts (Expected 0) or updates an object row. IdemKey is
// stored on insert only.
type ObjectWrite struct {
	Obj      domain.Object
	Expected Version
	IdemKey  string
}

// EntryMove describes one entry path relocation within a subtree move.
type EntryMove struct {
	Src            domain.Path
	Dst            domain.Path
	Expected       domain.EntryToken
	ExpectedFileID domain.FileID
	NewVersion     int64
}

// EntryWrite upserts Entry, or deletes the entry at (Owner, Path) when
// Delete is set, on condition that the entry is at Expected ("" = absent).
type EntryWrite struct {
	Owner          kernel.OwnerID
	Entry          domain.EntryView
	Path           domain.Path
	Expected       domain.EntryToken
	ExpectedFileID domain.FileID
	Delete         bool
}

// ObjectRef deletes an object row at Expected.
type ObjectRef struct {
	Owner    kernel.OwnerID
	ID       domain.ObjectID
	Expected Version
}

// Stage is which reclaim item a job runs.
type Stage string

const (
	StagePending  Stage = "pending"
	StageReleased Stage = "released"
	StageDraft    Stage = "draft"
)

// ReclaimAt schedules the reclaim job of (ID, Stage) at At.
type ReclaimAt struct {
	Owner kernel.OwnerID
	ID    domain.ObjectID
	Stage Stage
	At    time.Time
}

// Blobs is the subset of blob.Store files calls, method for method, so
// providers satisfy it directly.
type Blobs interface {
	Put(ctx context.Context, key string, r io.Reader, o blob.PutOpts) (blob.Info, error)
	Get(ctx context.Context, key string, o blob.GetOpts) (io.ReadCloser, blob.Info, error)
	Stat(ctx context.Context, key string) (blob.Info, error)
	Delete(ctx context.Context, key string) error
	SignedURL(ctx context.Context, key string, o blob.SignOpts) (blob.Signed, error)
	Capabilities() blob.Caps
}

var _ Blobs = blob.Store(nil)

// Clock is the part of kernel.Clock the use cases call.
type Clock interface{ Now() time.Time }
