// Package app implements Memory use cases on top of the database single source
// of truth: CardService (CRUD, lexical search, lazy one-time upgrade seeding),
// Epoch fragment assembly, RunEnded dual-segment cursor updates, single-owner
// background librarian & gardener dispatch, inline DB garden reconciliation,
// reset epoch fencing, and optional async desktop mirroring.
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
	// ErrVersionConflict is a lost settings CAS.
	ErrVersionConflict = errors.New("memory: version conflict")
	// ErrBusy is a reset refused while another reset of the owner runs.
	ErrBusy = errors.New("memory reset is already running")
	// ErrOff is a memory operation invoked when memory is disabled.
	ErrOff = errors.New("memory is off for this run")
)

// Repos are memory's tables bound to one Tx.
type Repos struct {
	Settings SettingsRepo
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

// SeedFile is one read-only legacy file discovered during one-time upgrade
// seeding (from either a desktop directory or Cloud Space).
type SeedFile struct {
	RelPath string
	Data    []byte
	ModTime time.Time
}

// SeedSource reads legacy memory files from an external pre-upgrade root
// (desktop ~/.agents/memories or Cloud Space .agents/memories) strictly
// read-only during one-time per-scope seeding.
type SeedSource interface {
	ReadAll(ctx context.Context, o kernel.OwnerID) ([]SeedFile, error)
}

// V2ReadRepo is the read-only subset of V2Repo safe to bind to a store.Snapshot.
type V2ReadRepo interface {
	SettingsEnabled(ctx context.Context, o kernel.OwnerID) (bool, error)
	GetState(o kernel.OwnerID, scopeID string) (domain.MemoryState, bool, error)
	GetCursors(o kernel.OwnerID, scopeID string, branches []kernel.BranchID) (map[kernel.BranchID]domain.Cursor, error)
	GetCard(o kernel.OwnerID, scopeID, relPath string) (domain.CardRecord, bool, error)
	ListCards(o kernel.OwnerID, scopeID, section string) ([]domain.CardRecord, error)
	ListCardsPage(o kernel.OwnerID, scopeID, section string, limit int) ([]domain.CardRecord, int, error)
	SearchCards(o kernel.OwnerID, scopeID, queryText, section string, limit int) ([]domain.SearchHit, error)
	CountCards(o kernel.OwnerID, scopeID string) (int, error)
	CountSectionCards(o kernel.OwnerID, scopeID, section string) (int, error)
	GetGardenState(o kernel.OwnerID, scopeID string) (domain.GardenState, error)
	ReadMirrorSnapshot(o kernel.OwnerID, scopeID string) (domain.MirrorSnapshot, error)
}

// V2Repo is the transactional Memory repository bound to one store.Tx.
// memory/data.V2Store is its production implementation.
type V2Repo interface {
	V2ReadRepo
	LockScope(o kernel.OwnerID, scopeID string) error
	GetResetEpoch(o kernel.OwnerID, scopeID string) (int64, error)
	EnsureEnabledAt(o kernel.OwnerID, scopeID string, at time.Time) (time.Time, error)
	TryAcquireActiveRun(o kernel.OwnerID, scopeID string, runID kernel.RunID, target domain.ActiveTarget, expectedEpoch int64) (bool, error)
	ReleaseActiveRun(o kernel.OwnerID, scopeID string, runID kernel.RunID, at time.Time) (bool, error)
	RecordRunSuccess(o kernel.OwnerID, scopeID string, at time.Time) error
	RecordRunFailure(o kernel.OwnerID, scopeID string, backoffUntil, at time.Time) (int64, error)
	ResetScope(o kernel.OwnerID, scopeID string) (int64, error)
	MarkSeeded(o kernel.OwnerID, scopeID string, bumped bool) error
	BumpRevisions(o kernel.OwnerID, scopeID string) (cardsRev, exportRev int64, err error)
	PutCard(rec domain.CardRecord, expectedHash string) (domain.CardRecord, error)
	SeedCardIfAbsent(rec domain.CardRecord) (bool, error)
	DeleteCard(o kernel.OwnerID, scopeID, relPath, expectedHash string) error
	TouchCardUsed(o kernel.OwnerID, scopeID string, docID int64, contentHash string, usedAt time.Time) error
	GetCursor(o kernel.OwnerID, scopeID string, branchID kernel.BranchID) (domain.Cursor, bool, error)
	InitForkCursor(o kernel.OwnerID, scopeID string, childBranch, forkBranch kernel.BranchID, forkSeq kernel.Seq) (domain.Cursor, error)
	ScheduleBranchDue(o kernel.OwnerID, scopeID string, branchID kernel.BranchID, dueAt time.Time) (*time.Time, error)
	AdvanceCursor(o kernel.OwnerID, scopeID string, branchID kernel.BranchID, newBranchUpToSeq kernel.Seq, nextDueAt *time.Time, expectedEpoch int64) (*time.Time, error)
	MarkCursorClosed(o kernel.OwnerID, scopeID string, branchID kernel.BranchID) (*time.Time, error)
	MinDueAt(o kernel.OwnerID, scopeID string) (*time.Time, error)
	ListDueCursors(o kernel.OwnerID, scopeID string, asOf time.Time, oldestFirst bool, limit int) ([]domain.Cursor, error)
	ListOpenCursors(o kernel.OwnerID, scopeID string) ([]kernel.BranchID, error)
	DeleteBranchCursors(o kernel.OwnerID, branches []kernel.BranchID) error
	Migrated(o kernel.OwnerID, scopeID, key string) (bool, error)
	MarkMigrated(o kernel.OwnerID, scopeID, key string, at time.Time) (bool, error)
	UnmarkMigrated(o kernel.OwnerID, scopeID, key string) error
	SaveGardenState(o kernel.OwnerID, scopeID string, st domain.GardenState) error
	ListLegacyStage1Outputs(o kernel.OwnerID) ([]domain.Stage1Output, map[string]kernel.BranchID, error)
	ListLegacyCardStats(o kernel.OwnerID, scopeID string) (map[string]domain.CardStats, error)
	PopLegacyGardenState(o kernel.OwnerID, scopeID string) (domain.GardenState, bool, error)
}
