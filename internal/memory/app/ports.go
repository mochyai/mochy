// Package app implements Memory v2 use cases: Epoch L0 summary assembly,
// per-run PathPolicy resolution, RunEnded dual-segment cursor updates,
// single-owner background librarian dispatch, markerless manual-edit
// absorption, reset epoch fencing, and idempotent legacy migration / restore
// bridging.
package app

import (
	"context"
	"errors"
	"time"

	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/memory/domain"
	"github.com/mochyai/mochy/internal/store"
)

var (
	// ErrVersionConflict is a lost switch CAS.
	ErrVersionConflict = errors.New("memory: version conflict")
	// ErrBusy is a reset refused while another reset of the owner runs.
	ErrBusy = errors.New("memory reset is already running")
	// ErrOff is a memory operation invoked when memory is disabled.
	ErrOff = errors.New("memory is off for this run")
	// ErrConflict is a cloud write whose expected token no longer holds.
	ErrConflict = errors.New("memory: cloud entry changed")
)

// Repos are memory's tables bound to one Tx.
type Repos struct {
	Settings SettingsRepo
	State    StateRepo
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

// StateRepo holds the Release 1 legacy compatibility queries (kept so rollback
// to the previous binary and idempotent upgrade work cleanly).
type StateRepo interface {
	LockUser(o kernel.OwnerID) error
	MaxThreadCount(o kernel.OwnerID) (int, error)
	Clear(o kernel.OwnerID) error
	Thread(o kernel.OwnerID, b kernel.BranchID) (Thread, bool, error)
	ListLegacyOutputs(o kernel.OwnerID) ([]domain.Stage1Output, error)
	ListLegacyThreads(o kernel.OwnerID) ([]Thread, error)
	DeleteBranchThreads(o kernel.OwnerID, branches []kernel.BranchID) error
}

// V2ReadRepo is the read-only subset of V2Repo safe to bind to a store.Snapshot.
type V2ReadRepo interface {
	GetState(o kernel.OwnerID, scopeID string) (domain.MemoryState, bool, error)
	GetCursors(o kernel.OwnerID, scopeID string, branches []kernel.BranchID) (map[kernel.BranchID]domain.Cursor, error)
	LegacyDisabledBranches(o kernel.OwnerID, branches []kernel.BranchID) (map[kernel.BranchID]bool, error)
	SettingsEnabled(ctx context.Context, o kernel.OwnerID) (bool, error)
}

// V2Repo is the transactional Memory v2 lightweight state repository bound to
// one store.Tx. memory/data.V2Store is its production implementation.
type V2Repo interface {
	V2ReadRepo
	LockScope(o kernel.OwnerID, scopeID string) error
	GetResetEpoch(o kernel.OwnerID, scopeID string) (int64, error)
	EnsureEnabledAt(o kernel.OwnerID, scopeID string, at time.Time) (time.Time, error)
	TryAcquireActiveRun(o kernel.OwnerID, scopeID string, runID kernel.RunID, target domain.ActiveTarget, handed map[string]domain.HandedEdit, expectedEpoch int64) (bool, error)
	ReleaseActiveRun(o kernel.OwnerID, scopeID string, runID kernel.RunID, at time.Time) (bool, error)
	SaveSummaryState(o kernel.OwnerID, scopeID string, expectedEpoch int64, patch domain.SummaryStatePatch) error
	RecordRunSuccess(o kernel.OwnerID, scopeID string, at time.Time) error
	RecordRunFailure(o kernel.OwnerID, scopeID string, backoffUntil, at time.Time) (int64, error)
	ResetScope(o kernel.OwnerID, scopeID string) (int64, error)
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
	// MoveGlobalRows re-keys the scope's card stats, vectors and summary
	// baselines from the old global directory to global/, and points the
	// baseline summaries' links there, fenced by reset_epoch ==
	// expectedEpoch. Where both paths have an entry, the new one stays.
	MoveGlobalRows(o kernel.OwnerID, scopeID string, expectedEpoch int64) error
	Migrated(o kernel.OwnerID, scopeID, key string) (bool, error)
	MarkMigrated(o kernel.OwnerID, scopeID, key string, at time.Time) (bool, error)
	UnmarkMigrated(o kernel.OwnerID, scopeID, key string) error
	GetGardenState(o kernel.OwnerID, scopeID string) (domain.GardenState, error)
	SaveGardenState(o kernel.OwnerID, scopeID string, st domain.GardenState) error
}

// CloudWrite publishes prepared bytes inside the caller's fenced transaction.
type CloudWrite func(context.Context, store.Tx) error

// Cloud is the owner's memory root: whole-file reads, conditional writes and
// deletes by entry token ("" is absent), recursive listing, and LocalRoot (the
// host directory path when backed by local disk, or "" when backed by cloud space).
type Cloud interface {
	LocalRoot() string
	PrepareWrite(ctx context.Context, o kernel.OwnerID, p string, data []byte, expected string) (CloudWrite, string, error)
	// WriteIf runs preCheck and writes p under strict CAS. On the local
	// filesystem adapter (LocalRoot != ""), preCheck and the atomic rename run
	// serialized under Local.mu; preCheck must perform read-only checks only.
	WriteIf(ctx context.Context, o kernel.OwnerID, p string, data []byte, expected string, preCheck func(context.Context) error) error
	List(ctx context.Context, o kernel.OwnerID) (map[string]domain.ListedFile, error)
	Read(ctx context.Context, o kernel.OwnerID, p string) ([]byte, string, error)
	Write(ctx context.Context, o kernel.OwnerID, p string, data []byte, expected string) error
	Delete(ctx context.Context, o kernel.OwnerID, p string, expected string) error
	// DeleteIf runs preCheck and deletes p under strict CAS. On the local
	// filesystem adapter (LocalRoot != ""), preCheck and the delete run
	// serialized under Local.mu outside any DB write Tx; preCheck must perform
	// read-only checks only.
	DeleteIf(ctx context.Context, o kernel.OwnerID, p string, expected string, preCheck func(context.Context) error) error
	DeleteIn(ctx context.Context, tx store.Tx, o kernel.OwnerID, p string, expected string) error
}
