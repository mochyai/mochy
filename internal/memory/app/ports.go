// Package app implements pure file-first Memory v2 use cases over one unified
// FileTree port: Epoch summary assembly, RunScopeContributor policies,
// dual-segment cursor tracking, single-owner background maintenance dispatch,
// markerless manual-edit absorption, exact reset-sweep reconciliation, and
// idempotent legacy migration / restore bridging.
package app

import (
	"context"
	"errors"
	"time"

	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/memory/domain"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/toolrt"
)

var (
	// ErrVersionConflict is a lost switch CAS.
	ErrVersionConflict = errors.New("memory: version conflict")
	// ErrBusy is a reset refused while another reset of the owner runs.
	ErrBusy = errors.New("memory reset is already running")
	// ErrOff is a memory operation invoked when memory is disabled.
	ErrOff = errors.New("memory is off for this run")
	// ErrConflict is a write/publish whose expected token, node, epoch, or slot
	// precondition no longer holds.
	ErrConflict = errors.New("memory: file changed")
)

// RootSpec describes the physical location and matching rules of a FileTree.
type RootSpec struct {
	DisplayRoot  string           // "space:/.agents/memories" or canonical host abs path
	Space        toolrt.PathSpace // PathSpaceCloud or PathSpaceWorld
	Prefix       string           // ".agents/memories" or canonical host abs path
	SweepRootDir string           // "" on cloud space; canonical root dir on desktop host
	FoldCase     bool             // false on cloud space; true on desktop host root
}

// WriteFence guards a FileTree Write or Delete against concurrent resets and
// maintenance slot loss.
type WriteFence struct {
	ScopeID       string
	ExpectedEpoch int64
	RunID         kernel.RunID
	Gardener      bool
}

// ReadResult holds the full bytes, version token, and stable underlying node
// identity returned by FileTree.ReadMeta. NodeID is files_entries.file_id on
// cloud space and stable across in-place overwrites on desktop hosts (dev:ino /
// vol:idx).
type ReadResult struct {
	Data   []byte
	Token  string
	NodeID string
}

// EpochReader is the read view passed into FileTree.ReadForEpoch callbacks. On
// desktop it reads directly from the already-locked os.Root handle without
// re-acquiring the directory RWMutex.
type EpochReader interface {
	List(ctx context.Context, o kernel.OwnerID) (map[string]domain.ListedFile, error)
	ReadMeta(ctx context.Context, o kernel.OwnerID, relPath string) (ReadResult, error)
}

// SummaryPublishReq requests atomic publication of a derived summary.md file
// together with its generated baseline commit.
type SummaryPublishReq struct {
	Owner          kernel.OwnerID
	ScopeID        string
	RelPath        string
	ExpectedEpoch  int64
	ObservedBase   string // expected prior generated baseline token ("" if none)
	FileExpected   string // expected current on-disk/cloud token ("" if absent)
	ExpectedNodeID string // expected stable on-disk node ID ("" if absent or cloud)
	NewText        string
	// PreCheck, when non-nil, runs in the cloud publish tx (before
	// LockOwnerNamespace) or under the desktop root lock before rename.
	PreCheck func(ctx context.Context, tx store.Tx) error
	// CommitBaseline persists the newly published (token, text) baseline inside
	// tx (called in the same ACID tx on cloud, or in Tx2 on desktop).
	CommitBaseline func(ctx context.Context, tx store.Tx, newToken string) error
	// Now supplies the timestamp for publish metadata.
	Now time.Time
}

// SummaryRemoveReq requests atomic removal of an empty non-global section's
// summary.md file together with clearing its stored summary baselines.
type SummaryRemoveReq struct {
	Owner          kernel.OwnerID
	ScopeID        string
	RelPath        string
	ExpectedEpoch  int64
	ObservedBase   string
	ExpectedFile   string
	ExpectedNodeID string
	FileExists     bool
}

// SummaryRecoveryOutcome reports what RecoverPendingSummary did for one pending
// publish record.
type SummaryRecoveryOutcome uint8

const (
	// SummaryRecoveryNone means no pending record existed or nothing changed.
	SummaryRecoveryNone SummaryRecoveryOutcome = iota
	// SummaryRecoveryCommitted means the target summary landed (or was already
	// on disk) and its baseline was committed and pending cleared.
	SummaryRecoveryCommitted
	// SummaryRecoveryCleared means a stale cross-root or absent create-only
	// pending record was cleared without writing disk so Refresh rebuilds from
	// current cards.
	SummaryRecoveryCleared
	// SummaryRecoveryHandedToAdmin means a concurrent user edit was preserved on
	// disk and CandidateTargetText remains stored for librarian reconciliation.
	SummaryRecoveryHandedToAdmin
)

// FileTree is the unified authoritative storage port for Memory v2.
// SpaceTree (cloud/server) and LocalTree (desktop) implement every method so
// memory/app contains zero deployment-mode branches.
type FileTree interface {
	Root() RootSpec
	// EnsureRoot idempotently creates the backing root directory when the
	// adapter uses a local host directory (no-op on cloud space).
	EnsureRoot(ctx context.Context, o kernel.OwnerID) error
	List(ctx context.Context, o kernel.OwnerID) (map[string]domain.ListedFile, error)
	Read(ctx context.Context, o kernel.OwnerID, relPath string) (data []byte, token string, err error)
	ReadMeta(ctx context.Context, o kernel.OwnerID, relPath string) (ReadResult, error)
	// ReadForEpoch runs readFn while bracketing reads against concurrent Reset
	// (on desktop, holding a single memRoot.RLock() and passing a lock-free
	// EpochReader; on cloud, checking !sweep.active && reset_epoch ==
	// expectedEpoch in two distinct DB.Read snapshots before and after readFn).
	ReadForEpoch(ctx context.Context, o kernel.OwnerID, scopeID string, expectedEpoch int64, readFn func(ctx context.Context, rd EpochReader) error) error
	Write(ctx context.Context, o kernel.OwnerID, relPath string, data []byte, expectedToken string, fence WriteFence) (newToken string, err error)
	Delete(ctx context.Context, o kernel.OwnerID, relPath string, expectedToken string, fence WriteFence) error
	PublishSummary(ctx context.Context, req SummaryPublishReq) (newToken string, err error)
	RemoveSectionSummary(ctx context.Context, req SummaryRemoveReq) error
	RecoverPendingSummary(ctx context.Context, o kernel.OwnerID, scopeID, relPath string, expectedEpoch int64, p domain.PendingSummaryPublish, meta domain.SummaryPublishMeta, hasMeta bool) (SummaryRecoveryOutcome, error)
	BeginReset(ctx context.Context, o kernel.OwnerID, scopeID string,
		commitInTx func(ctx context.Context, tx store.Tx, rootDir string, victims []domain.ResetVictim) (newEpoch int64, active bool, err error)) error
	ReconcileResetVictim(ctx context.Context, lease *kernel.LeaseRef, o kernel.OwnerID, scopeID string,
		expectedEpoch int64, v domain.ResetVictim,
		settleInTx func(tx store.Tx) (sweepDone bool, err error)) error
	WithDispatchBarrier(ctx context.Context, fn func(context.Context, EpochReader) error) error
}

// Repos are memory's tables bound to one Tx.
type Repos struct {
	Settings SettingsRepo
	State    StateRepo
	Threads  ThreadsRepo
	V2       V2Repo
}

// Binder returns the Repos bound to tx; memory/data's Binder is one.
type Binder func(tx store.Tx) Repos

// ReadBinder binds a read-only V2ReadRepo to a store.Snapshot (from store.DB.Read).
type ReadBinder func(sn store.Snapshot) V2ReadRepo

type txRepos struct {
	db store.DB
	b  Binder
}

func (a txRepos) do(ctx context.Context, fn func(Repos) error) error {
	return a.db.InTx(ctx, func(ctx context.Context, tx store.Tx) error { return fn(a.b(tx)) })
}

// SettingsRepo reads a missing row as domain.NewSettings. Save is a
// version CAS (ErrVersionConflict) and emits the account-pref-changed
// Hint in the same Tx.
type SettingsRepo interface {
	Get(ctx context.Context, o kernel.OwnerID) (domain.MemorySettings, uint64, error)
	Save(ctx context.Context, s domain.MemorySettings, base uint64) error
}

// Thread is the legacy memory_threads row kept during Release 1 for rollback
// compatibility, disabled-session inheritance on upgrade, and legacy restore.
type Thread struct {
	Owner    kernel.OwnerID
	Branch   kernel.BranchID
	Source   string
	Mode     string
	Delegate bool
	Context  []string
}

// Legacy thread modes.
const (
	ModeEnabled  = "enabled"
	ModeDisabled = "disabled"
)

// ThreadsRepo exposes legacy memory_threads reads/cleanup.
type ThreadsRepo interface {
	Get(o kernel.OwnerID, b kernel.BranchID) (Thread, bool, error)
	List(o kernel.OwnerID) ([]Thread, error)
	DeleteBranches(o kernel.OwnerID, branches []kernel.BranchID) error
}

// StateRepo holds the Release 1 legacy compatibility queries (kept so rollback
// to the previous binary and idempotent upgrade work cleanly).
type StateRepo interface {
	LockUser(o kernel.OwnerID) error
	MaxThreadCount(o kernel.OwnerID) (int, error)
	Clear(o kernel.OwnerID) error
	ListLegacyOutputs(o kernel.OwnerID) ([]domain.Stage1Output, error)
}

// V2ReadRepo is the read-only subset of V2Repo safe to bind to a store.Snapshot.
type V2ReadRepo interface {
	GetState(o kernel.OwnerID, scopeID string) (domain.MemoryState, bool, error)
	GetScopeRoot(o kernel.OwnerID, scopeID string) (string, bool, error)
	GetResetEpoch(o kernel.OwnerID, scopeID string) (int64, error)
	GetResetSweep(o kernel.OwnerID, scopeID, rootDir string) (domain.ResetSweep, error)
	GetGardenState(o kernel.OwnerID, scopeID string, resetEpoch int64) (domain.GardenState, error)
	GetSummaryPublishMeta(o kernel.OwnerID, scopeID, relPath string) (domain.SummaryPublishMeta, bool, error)
	GetEpochAnchor(o kernel.OwnerID, scopeID string, branch kernel.BranchID, seq kernel.Seq) (int64, bool, error)
	GetCursors(o kernel.OwnerID, scopeID string, branches []kernel.BranchID) (map[kernel.BranchID]domain.Cursor, error)
	LegacyDisabledBranches(o kernel.OwnerID, branches []kernel.BranchID) (map[kernel.BranchID]bool, error)
	SettingsEnabled(ctx context.Context, o kernel.OwnerID) (bool, error)
}

// V2Repo is the transactional Memory v2 lightweight state repository bound to
// one store.Tx. memory/data.V2Store is its production implementation.
type V2Repo interface {
	V2ReadRepo
	LockScope(o kernel.OwnerID, scopeID string) error
	EnsureEnabledAt(o kernel.OwnerID, scopeID string, at time.Time) (time.Time, error)
	TryAcquireActiveRun(o kernel.OwnerID, scopeID string, runID kernel.RunID, target domain.ActiveTarget, handed map[string]domain.HandedEdit, expectedEpoch int64) (bool, error)
	ReleaseActiveRun(o kernel.OwnerID, scopeID string, runID kernel.RunID, at time.Time) (bool, error)
	SaveSummaryState(o kernel.OwnerID, scopeID string, expectedEpoch int64, patch domain.SummaryStatePatch) error
	RecordRunSuccess(o kernel.OwnerID, scopeID string, at time.Time) error
	RecordRunFailure(o kernel.OwnerID, scopeID string, backoffUntil, at time.Time) (int64, error)
	ResetScope(o kernel.OwnerID, scopeID string) (int64, error)
	SetScopeRoot(o kernel.OwnerID, scopeID, rootDir string) error
	ClearScopeRootState(o kernel.OwnerID, scopeID string, now time.Time) (prevLib kernel.RunID, prevGarden kernel.RunID, err error)
	GetCursor(o kernel.OwnerID, scopeID string, branchID kernel.BranchID) (domain.Cursor, bool, error)
	InitForkCursor(o kernel.OwnerID, scopeID string, childBranch, forkBranch kernel.BranchID, forkSeq kernel.Seq) (domain.Cursor, error)
	ScheduleBranchDue(o kernel.OwnerID, scopeID string, branchID kernel.BranchID, dueAt time.Time) (*time.Time, error)
	AdvanceCursor(o kernel.OwnerID, scopeID string, branchID kernel.BranchID, newBranchUpToSeq kernel.Seq, nextDueAt *time.Time, expectedEpoch int64) (*time.Time, error)
	MarkCursorClosed(o kernel.OwnerID, scopeID string, branchID kernel.BranchID) (*time.Time, error)
	MinDueAt(o kernel.OwnerID, scopeID string) (*time.Time, error)
	ListDueCursors(o kernel.OwnerID, scopeID string, asOf time.Time, oldestFirst bool, limit int) ([]domain.Cursor, error)
	ListOpenCursors(o kernel.OwnerID, scopeID string) ([]kernel.BranchID, error)
	DeleteBranchCursors(o kernel.OwnerID, branches []kernel.BranchID) error
	TouchCardUsed(o kernel.OwnerID, scopeID, relPath string, usedAt, createdAt time.Time) error
	DeleteCardStatsForPaths(o kernel.OwnerID, scopeID string, paths []string, olderThan time.Time) error
	ListCardStats(o kernel.OwnerID, scopeID string) ([]domain.CardStats, error)
	MoveGlobalRows(o kernel.OwnerID, scopeID string, expectedEpoch int64) error
	Migrated(o kernel.OwnerID, scopeID, key string) (bool, error)
	MarkMigrated(o kernel.OwnerID, scopeID, key string, at time.Time) (bool, error)
	UnmarkMigrated(o kernel.OwnerID, scopeID, key string) error
	SaveGardenState(o kernel.OwnerID, scopeID string, resetEpoch int64, st domain.GardenState, now time.Time) error
	UpsertResetSweep(o kernel.OwnerID, scopeID, rootDir string, epoch int64, active bool) error
	SetResetSweepActive(o kernel.OwnerID, scopeID, rootDir string, epoch int64, active bool) error
	PutResetVictims(o kernel.OwnerID, scopeID, rootDir string, epoch int64, victims []domain.ResetVictim) error
	ListResetVictims(o kernel.OwnerID, scopeID, rootDir string, epoch int64, limit int) ([]domain.ResetVictim, error)
	DeleteResetVictim(o kernel.OwnerID, scopeID, rootDir string, epoch int64, relPath string) (remaining int64, err error)
	ClearOldResetVictims(o kernel.OwnerID, scopeID, rootDir string, epoch int64) error
	UpsertSummaryPublishMeta(m domain.SummaryPublishMeta) error
	DeleteSummaryPublishMeta(o kernel.OwnerID, scopeID, relPath string) error
	ClearSummaryPublishMeta(o kernel.OwnerID, scopeID string) error
	PutEpochAnchor(o kernel.OwnerID, scopeID string, branch kernel.BranchID, seq kernel.Seq, resetEpoch int64) error
	DeleteBranchEpochAnchors(o kernel.OwnerID, branches []kernel.BranchID) error
}
