// Package app holds the environment use cases, the ports they call and the
// one-to-one conversion between domain values and the execenv seam.
package app

import (
	"context"
	"errors"
	"time"

	"github.com/mochyai/mochy/internal/environment/domain"
	"github.com/mochyai/mochy/internal/execenv"
	"github.com/mochyai/mochy/internal/kernel"
	machinedomain "github.com/mochyai/mochy/internal/machine/domain"
	"github.com/mochyai/mochy/internal/store"
)

// ErrAlreadyApplied: the approval was already applied once.
var ErrAlreadyApplied = errors.New("environment: approval already applied")

// Hint topics published on commit for cross-process coordination.
const (
	BranchHintTopic  = "environment.branch"
	WorldHintPrefix  = "env:world:"
	PreviewHintTopic = "env:preview"
)

// WorldHintTopic returns the per-world hint topic for id.
func WorldHintTopic(worldID string) string { return WorldHintPrefix + worldID }

// StartStopResult describes the outcome of WorldsStore.TryStartStop / TryStartStopIn.
type StartStopResult struct {
	World          domain.World
	Started        bool
	AlreadyStopped bool
	Busy           bool
	BlockingHolds  []domain.HoldKind
}

// StartReclaimResult describes the outcome of WorldsStore.TryStartReclaim / TryStartReclaimIn.
type StartReclaimResult struct {
	World         domain.World
	Started       bool
	Busy          bool
	HasHolds      bool
	BlockingHolds []domain.HoldKind
}

// ProviderStateStore persists the single-row daemon binding per sandbox provider.
type ProviderStateStore interface {
	BindOrCheck(ctx context.Context, provider, daemonID string, now time.Time) (string, error)
	BindOrCheckIn(tx store.Tx, provider, daemonID string, now time.Time) (string, error)
	Get(ctx context.Context, provider string) (string, error)
	GetIn(h store.Snapshot, provider string) (string, error)
}

// WorldsStore persists environment_worlds and environment_world_holds.
type WorldsStore interface {
	DefaultPrimary(ctx context.Context, owner kernel.OwnerID) (domain.World, error)
	DefaultPrimaryIn(h store.Snapshot, owner kernel.OwnerID) (domain.World, error)
	EnsureDefaultPrimary(ctx context.Context, w domain.World) (domain.World, bool, error)
	EnsureDefaultPrimaryIn(tx store.Tx, w domain.World) (domain.World, bool, error)
	CreateOrGet(ctx context.Context, w domain.World) (domain.World, bool, error)
	CreateOrGetIn(tx store.Tx, w domain.World) (domain.World, bool, error)
	Get(ctx context.Context, id string) (domain.World, error)
	GetIn(h store.Snapshot, id string) (domain.World, error)
	GetByKey(ctx context.Context, provider, worldKey string) (domain.World, error)
	GetByKeyIn(h store.Snapshot, provider, worldKey string) (domain.World, error)
	ListByOwner(ctx context.Context, owner kernel.OwnerID, includeReclaimed bool) ([]domain.World, error)
	ListActiveForSweep(ctx context.Context, idleCutoff time.Time, limit int) ([]domain.World, error)
	ListFenced(ctx context.Context, limit int) ([]domain.World, error)
	ListReclaimCandidates(ctx context.Context, stoppedCutoff time.Time, limit int) ([]domain.World, error)
	UpdateHandle(ctx context.Context, id, handle, containerName, daemonID string, now time.Time) error
	UpdateHandleIn(tx store.Tx, id, handle, containerName, daemonID string, now time.Time) error
	UpdateSpec(ctx context.Context, id string, profile domain.Profile, tier domain.CapabilityTier, image, startupCmd string, now time.Time) error
	UpdateSpecIn(tx store.Tx, id string, profile domain.Profile, tier domain.CapabilityTier, image, startupCmd string, now time.Time) error
	Rename(ctx context.Context, id, name string, now time.Time) error
	RenameIn(tx store.Tx, id, name string, now time.Time) error
	TouchActive(ctx context.Context, id string, now time.Time) error
	TouchActiveIn(tx store.Tx, id string, now time.Time) error
	ClearCreating(ctx context.Context, id, holder, handle, containerName, daemonID string, now time.Time) error
	ClearCreatingIn(tx store.Tx, id, holder, handle, containerName, daemonID string, now time.Time) error
	MarkStopped(ctx context.Context, id, holder string, now time.Time) error
	MarkStoppedIn(tx store.Tx, id, holder string, now time.Time) error
	AbortStop(ctx context.Context, id, holder string, now time.Time) error
	AbortStopIn(tx store.Tx, id, holder string, now time.Time) error
	MarkReclaimed(ctx context.Context, id, holder string, now time.Time) error
	MarkReclaimedIn(tx store.Tx, id, holder string, now time.Time) error
	AbortReclaim(ctx context.Context, id, holder string, now time.Time) error
	AbortReclaimIn(tx store.Tx, id, holder string, now time.Time) error
	// TakeoverFence atomically transfers a dead holder's fence ("creating",
	// "stopping", or "reclaiming") from fromHolder to toHolder before any
	// external container/volume recovery work runs.
	TakeoverFence(ctx context.Context, id, fenceKind, fromHolder, toHolder string, now time.Time) (bool, error)
	AcquireHold(ctx context.Context, worldID string, hold domain.Hold, now time.Time) (domain.World, error)
	AcquireHoldIn(tx store.Tx, worldID string, hold domain.Hold, now time.Time) (domain.World, error)
	AcquireHoldReplacingDead(ctx context.Context, worldID string, hold domain.Hold, liveHolders []string, now time.Time) (domain.World, error)
	AcquireHoldReplacingDeadIn(tx store.Tx, worldID string, hold domain.Hold, liveHolders []string, now time.Time) (domain.World, error)
	ReleaseHold(ctx context.Context, worldID, holdKey, attemptID string, now time.Time) (bool, error)
	ReleaseHoldIn(tx store.Tx, worldID, holdKey, attemptID string, now time.Time) (bool, error)
	TryStartStop(ctx context.Context, worldID, holder string, cutoff time.Time, forceManual bool, now time.Time) (StartStopResult, error)
	TryStartStopExcluding(ctx context.Context, worldID, holder, excludeHoldKey string, cutoff time.Time, forceManual bool, now time.Time) (StartStopResult, error)
	TryStartStopIn(tx store.Tx, worldID, holder string, cutoff time.Time, forceManual bool, now time.Time) (StartStopResult, error)
	TryStartStopExcludingIn(tx store.Tx, worldID, holder, excludeHoldKey string, cutoff time.Time, forceManual bool, now time.Time) (StartStopResult, error)
	TryStartUpgradeFence(ctx context.Context, worldID, holder, excludeHoldKey string, now time.Time) (StartStopResult, error)
	TryStartReclaim(ctx context.Context, worldID, holder string, cutoff, now time.Time) (StartReclaimResult, error)
	TryStartReclaimForDelete(ctx context.Context, worldID, holder string, now time.Time) (StartReclaimResult, error)
	TryStartReclaimIn(tx store.Tx, worldID, holder string, cutoff, now time.Time) (StartReclaimResult, error)
	PruneDeadHolds(ctx context.Context, liveHolders []string) (int64, error)
	PruneDeadHoldsIn(tx store.Tx, liveHolders []string) (int64, error)
	ListProcessHolds(ctx context.Context) ([]domain.Hold, error)
	DeleteExactProcessHold(ctx context.Context, worldID, holdKey, holder, attemptID string) (bool, error)
	ListHolds(ctx context.Context, worldID string) ([]domain.Hold, error)
	ListHoldsIn(h store.Snapshot, worldID string) ([]domain.Hold, error)
}

// PreviewsStore persists environment_previews and environment_preview_tickets.
type PreviewsStore interface {
	Open(ctx context.Context, g domain.PreviewGrant) (domain.PreviewGrant, error)
	Create(ctx context.Context, g domain.PreviewGrant) error
	CreateIn(tx store.Tx, g domain.PreviewGrant) error
	Get(ctx context.Context, id string) (domain.PreviewGrant, error)
	GetIn(h store.Snapshot, id string) (domain.PreviewGrant, error)
	ListByWorld(ctx context.Context, worldID string, now time.Time, includeInactive bool) ([]domain.PreviewGrant, error)
	ListByMachine(ctx context.Context, owner kernel.OwnerID, id kernel.MachineID, now time.Time) ([]domain.PreviewGrant, error)
	ListByOwner(ctx context.Context, owner kernel.OwnerID, now time.Time, includeInactive bool) ([]domain.PreviewGrant, error)
	Revoke(ctx context.Context, id string, owner kernel.OwnerID, now time.Time) (bool, error)
	RevokeIn(tx store.Tx, id string, owner kernel.OwnerID, now time.Time) (bool, error)
	RevokeByWorldIn(tx store.Tx, worldID string, now time.Time) (int64, error)
	CreateTicket(ctx context.Context, t domain.PreviewTicket) error
	CreateTicketIn(tx store.Tx, t domain.PreviewTicket) error
	ConsumeTicket(ctx context.Context, nonce, previewID string, now time.Time) (domain.PreviewTicket, error)
	ConsumeTicketIn(tx store.Tx, nonce, previewID string, now time.Time) (domain.PreviewTicket, error)
	PurgeExpired(ctx context.Context, before time.Time, limit int) (int64, error)
	PurgeExpiredIn(tx store.Tx, before time.Time, limit int) (int64, error)
}

// BackfillFocusFunc pins legacy environment_branches rows whose
// focus_sandbox_key matches sandboxKey to worldID.
type BackfillFocusFunc func(tx store.Tx, sandboxKey, worldID string) (int64, error)

// BranchEnvRepo stores one row per branch. Rows are created only by
// admission (Save with expectedVersion 0, which fails with
// store.ErrVersionConflict when the row exists); owner and tree never change.
// Get on a missing row returns an error matching store.ErrNotFound. Save and
// ApplyApproval are version CAS and return store.ErrVersionConflict on a
// conflict. ApplyApproval also registers ref, unique, and returns
// ErrAlreadyApplied when ref is registered.
type BranchEnvRepo interface {
	Get(ctx context.Context, b kernel.BranchID) (*domain.BranchEnv, int64, error)
	// GetIn reads branch b inside an existing read-only snapshot (0 extra tx).
	GetIn(h store.Snapshot, b kernel.BranchID) (*domain.BranchEnv, int64, error)
	// LockShared reads branch b's row inside an active write transaction with
	// FOR SHARE on PostgreSQL (plain SELECT on SQLite) so concurrent live
	// env_locked toggles serialize strictly before or after commit.
	LockShared(ctx context.Context, b kernel.BranchID) (*domain.BranchEnv, error)
	Save(ctx context.Context, e *domain.BranchEnv, expectedVersion int64) (int64, error)
	ApplyApproval(ctx context.Context, e *domain.BranchEnv, expectedVersion int64, ref domain.ApprovalRef) (int64, error)
}

// CrossSessionRepo keeps which trees the agent granted the owner's other
// conversations: it listed all of them (the old cross_session_auth). A
// grant is never withdrawn.
type CrossSessionRepo interface {
	CrossSession(ctx context.Context, t kernel.TreeID) (bool, error)
	GrantCrossSession(ctx context.Context, t kernel.TreeID) error
}

// Repos is either bound to one store.Tx (environment/data.Bind) or runs
// each call in its own transaction (environment/data.New).
type Repos struct {
	Branches BranchEnvRepo
	Trees    CrossSessionRepo
	Defaults DefaultsRepo
}

// DefaultsRepo keeps each owner's default machine: where a branch whose
// environment starts empty starts. set is false while the owner never
// chose one; "" is a choice of none.
type DefaultsRepo interface {
	Default(ctx context.Context, o kernel.OwnerID) (m kernel.MachineID, set bool, err error)
	SetDefault(ctx context.Context, o kernel.OwnerID, m kernel.MachineID, at time.Time) error
}

// Transactor opens a use case's own short transaction; store.DB is one. It
// fails with store.ErrNestedTx on a ctx that already carries one (D-r3-3).
type Transactor interface {
	InTx(ctx context.Context, fn func(ctx context.Context, tx store.Tx) error, opts ...store.TxOption) error
}

// Binder returns the Repos bound to tx; environment/data.Binder is one.
type Binder func(tx store.Tx) Repos

// ReadBinder returns read-only Repos bound to a snapshot; environment/data.ReadBinder is one.
type ReadBinder func(sn store.Snapshot) Repos

// Worlds is keyed by provider id; the values are the providers' own
// execenv.Provisioner, used directly: MachineProvider, and the deployment's
// sandbox provider when it has one.
type Worlds map[string]execenv.Provisioner

// Provisioner is the part of execenv.Provisioner world resolution uses.
type Provisioner interface {
	Ensure(ctx context.Context, key execenv.WorldKey, spec execenv.Spec) (execenv.Ref, error)
	Open(ctx context.Context, ref execenv.Ref) (execenv.World, error)
}

var _ Provisioner = execenv.Provisioner(nil)

// MachineProvider is the Worlds key of the paired-machine provider. For a
// machine, Ensure(MachineKey(m), Spec{Owner}) returns ErrNotFound when the
// owner does not match or the pairing was revoked.
const MachineProvider = "machine"

// Machines is machine's pairing reads, machine/app.Service's, narrowed for
// this package's fakes. Machine returns an error matching
// store.ErrNotFound for an unknown machine. MachineAt and OwnedMachinesAt
// read on snapshot sn (or outside a Tx when sn is nil).
type Machines interface {
	Machine(ctx context.Context, id kernel.MachineID) (*machinedomain.Machine, error)
	OwnedMachines(ctx context.Context, o kernel.OwnerID) ([]*machinedomain.Machine, error)
	MachineAt(ctx context.Context, sn store.Snapshot, id kernel.MachineID) (*machinedomain.Machine, error)
	OwnedMachinesAt(ctx context.Context, sn store.Snapshot, o kernel.OwnerID) ([]*machinedomain.Machine, error)
}

// machineInfo is what a mount reads of machine id.
func machineInfo(ctx context.Context, ms Machines, id kernel.MachineID) (domain.MachineInfo, error) {
	m, err := ms.Machine(ctx, id)
	if err != nil {
		return domain.MachineInfo{}, err
	}
	return infoOf(m), nil
}

// paired is the owner's machines that are not revoked.
func paired(ctx context.Context, ms Machines, o kernel.OwnerID) ([]domain.MachineInfo, error) {
	all, err := ms.OwnedMachines(ctx, o)
	if err != nil {
		return nil, err
	}
	var out []domain.MachineInfo
	for _, m := range all {
		if !m.Revoked() {
			out = append(out, infoOf(m))
		}
	}
	return out, nil
}

func infoOf(m *machinedomain.Machine) domain.MachineInfo {
	return domain.MachineInfo{Machine: m.ID(), Owner: m.Owner(), Revoked: m.Revoked(), Host: m.Origin() == machinedomain.OriginLocal}
}

// MountSettle is one approved mount to apply: applying once rests on
// ApplyApproval's unique ref.
type MountSettle struct {
	Ref     domain.ApprovalRef
	Owner   kernel.OwnerID
	Branch  kernel.BranchID
	Machine kernel.MachineID
}

// retries bounds the re-read-and-redo loop on a version conflict.
const retries = 3

// retryCAS runs fn until it does not fail with store.ErrVersionConflict.
func retryCAS(fn func() error) error {
	return kernel.RetryConflict(retries, store.ErrVersionConflict, fn)
}
