package data

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/mochyai/mochy/internal/environment/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/query"
)

// WorldsRepo stores environment_worlds and environment_world_holds on both
// PostgreSQL and SQLite with a deadlock-free canonical lock order.
type WorldsRepo struct {
	db     store.DB
	engine store.Engine
}

// NewWorldsRepo constructs a WorldsRepo backed by db.
func NewWorldsRepo(db store.DB) *WorldsRepo {
	return &WorldsRepo{db: db, engine: db.Engine()}
}

const worldCols = `id, owner, provider, daemon_id, world_key, name, source_tree_id, source_branch_id, container_name, handle,
	trust, boundary_id, persistent, is_default, capability_tier, profile,
	network_mode, image, home_dir, startup_cmd, machine_id, mac_address, volume_name,
	legacy_no_volume, creating_by, creating_at, stopping_by, stopping_at, reclaiming_by, reclaiming_at,
	last_active_at, stopped_at, reclaimed_at, created_at, updated_at`

func nullTime(t time.Time) any {
	if t.IsZero() {
		return nil
	}
	return t.UTC()
}

func timeOf(p *time.Time) time.Time {
	if p == nil {
		return time.Time{}
	}
	return p.UTC()
}

func scanWorld(row interface{ Scan(...any) error }) (domain.World, error) {
	var (
		w                                                     domain.World
		owner, sourceTree, sourceBranch                       string
		trust, capTier, profile                               string
		creatingAt, stoppingAt, reclaimingAt, stoppedAt, recl *time.Time
	)
	err := row.Scan(
		&w.ID, &owner, &w.Provider, &w.DaemonID, &w.WorldKey, &w.Name, &sourceTree, &sourceBranch, &w.ContainerName, &w.Handle,
		&trust, &w.BoundaryID, &w.Persistent, &w.IsDefault, &capTier, &profile,
		&w.NetworkMode, &w.Image, &w.HomeDir, &w.StartupCmd, &w.MachineID, &w.MacAddress, &w.VolumeName,
		&w.LegacyNoVolume, &w.CreatingBy, &creatingAt, &w.StoppingBy, &stoppingAt, &w.ReclaimingBy, &reclaimingAt,
		&w.LastActiveAt, &stoppedAt, &recl, &w.CreatedAt, &w.UpdatedAt,
	)
	if err != nil {
		return domain.World{}, err
	}
	w.Owner = kernel.OwnerID(owner)
	w.SourceTreeID = kernel.TreeID(sourceTree)
	w.SourceBranchID = kernel.BranchID(sourceBranch)
	w.Trust = domain.Trust(trust)
	w.CapabilityTier = domain.CapabilityTier(capTier)
	w.Profile = domain.Profile(profile)
	w.CreatingAt = timeOf(creatingAt)
	w.StoppingAt = timeOf(stoppingAt)
	w.ReclaimingAt = timeOf(reclaimingAt)
	w.StoppedAt = timeOf(stoppedAt)
	w.ReclaimedAt = timeOf(recl)
	w.LastActiveAt = w.LastActiveAt.UTC()
	w.CreatedAt = w.CreatedAt.UTC()
	w.UpdatedAt = w.UpdatedAt.UTC()
	return w, nil
}

func worldInsertDefaults(w domain.World) domain.World {
	if w.CapabilityTier == "" {
		w.CapabilityTier = domain.TierStandard
	}
	if w.Profile == "" {
		w.Profile = domain.ProfileDefault
	}
	return w
}

func insertWorldIgnoreConflict(q query.Q, w domain.World) (bool, error) {
	w = worldInsertDefaults(w)
	if err := w.Validate(); err != nil {
		return false, err
	}
	res, err := q.Exec(`INSERT INTO environment_worlds (
	id, owner, provider, daemon_id, world_key, name, source_tree_id, source_branch_id, container_name, handle,
	trust, boundary_id, persistent, is_default, capability_tier, profile,
	network_mode, image, home_dir, startup_cmd, machine_id, mac_address, volume_name,
	legacy_no_volume, creating_by, creating_at, stopping_by, stopping_at, reclaiming_by, reclaiming_at,
	last_active_at, stopped_at, reclaimed_at, created_at, updated_at
) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
ON CONFLICT DO NOTHING`,
		w.ID, string(w.Owner), w.Provider, w.DaemonID, w.WorldKey, w.Name, string(w.SourceTreeID), string(w.SourceBranchID), w.ContainerName, w.Handle,
		string(w.Trust), w.BoundaryID, w.Persistent, w.IsDefault, string(w.CapabilityTier), string(w.Profile),
		w.NetworkMode, w.Image, w.HomeDir, w.StartupCmd, w.MachineID, w.MacAddress, w.VolumeName,
		w.LegacyNoVolume, w.CreatingBy, nullTime(w.CreatingAt), w.StoppingBy, nullTime(w.StoppingAt), w.ReclaimingBy, nullTime(w.ReclaimingAt),
		w.LastActiveAt.UTC(), nullTime(w.StoppedAt), nullTime(w.ReclaimedAt), w.CreatedAt.UTC(), w.UpdatedAt.UTC(),
	)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n == 1, err
}

// EnsureDefaultPrimary idempotently converges on the owner's single live
// default persistent personal world via the partial unique index.
func (r *WorldsRepo) EnsureDefaultPrimary(ctx context.Context, w domain.World) (domain.World, bool, error) {
	var (
		got     domain.World
		created bool
	)
	err := r.db.InTx(ctx, func(_ context.Context, tx store.Tx) error {
		row, ins, err := r.EnsureDefaultPrimaryIn(tx, w)
		if err != nil {
			return err
		}
		tx.OnCommit(func() {
			got = row
			created = ins
		})
		return nil
	})
	return got, created, err
}

// EnsureDefaultPrimaryIn runs EnsureDefaultPrimary inside tx.
func (r *WorldsRepo) EnsureDefaultPrimaryIn(tx store.Tx, w domain.World) (domain.World, bool, error) {
	if !w.IsPrimary() || !w.ReclaimedAt.IsZero() {
		return domain.World{}, false, fmt.Errorf("%w: EnsureDefaultPrimary requires live primary personal persistent world", domain.ErrInvalidWorld)
	}
	q := query.Of(tx)
	inserted, err := insertWorldIgnoreConflict(q, w)
	if err != nil {
		return domain.World{}, false, fmt.Errorf("environment: ensure primary world: %w", err)
	}
	if inserted {
		got, err := r.GetIn(tx, w.ID)
		return got, true, err
	}
	got, err := defaultPrimary(tx, w.Owner)
	if err != nil {
		return domain.World{}, false, fmt.Errorf("environment: read existing primary world: %w", err)
	}
	return got, false, nil
}

// DefaultPrimary reads the live workspace selected by EnsureDefaultPrimary.
func (r *WorldsRepo) DefaultPrimary(ctx context.Context, owner kernel.OwnerID) (domain.World, error) {
	var got domain.World
	err := r.db.Read(ctx, func(_ context.Context, sn store.Snapshot) error {
		var err error
		got, err = defaultPrimary(sn, owner)
		return err
	})
	return got, err
}

func (r *WorldsRepo) DefaultPrimaryIn(h store.Snapshot, owner kernel.OwnerID) (domain.World, error) {
	return defaultPrimary(h, owner)
}

func defaultPrimary(sn store.Snapshot, owner kernel.OwnerID) (domain.World, error) {
	return scanWorld(query.Of(sn).QueryRow(
		`SELECT `+worldCols+` FROM environment_worlds WHERE owner = ? AND trust = ? AND persistent = ? AND is_default = ? AND reclaimed_at IS NULL`,
		string(owner), string(domain.TrustPersonal), true, true,
	))
}

// CreateOrGet inserts w or returns the already-existing live world matching
// (provider, world_key) (or primary uniqueness if primary).
func (r *WorldsRepo) CreateOrGet(ctx context.Context, w domain.World) (domain.World, bool, error) {
	var (
		got     domain.World
		created bool
	)
	err := r.db.InTx(ctx, func(_ context.Context, tx store.Tx) error {
		row, ins, err := r.CreateOrGetIn(tx, w)
		if err != nil {
			return err
		}
		tx.OnCommit(func() {
			got = row
			created = ins
		})
		return nil
	})
	return got, created, err
}

// CreateOrGetIn runs CreateOrGet inside tx.
func (r *WorldsRepo) CreateOrGetIn(tx store.Tx, w domain.World) (domain.World, bool, error) {
	q := query.Of(tx)
	inserted, err := insertWorldIgnoreConflict(q, w)
	if err != nil {
		return domain.World{}, false, fmt.Errorf("environment: create world: %w", err)
	}
	if inserted {
		got, err := r.GetIn(tx, w.ID)
		return got, true, err
	}
	got, err := r.GetByKeyIn(tx, w.Provider, w.WorldKey)
	if err == nil {
		return got, false, nil
	}
	if errors.Is(err, store.ErrNotFound) && w.IsPrimary() {
		got, err = defaultPrimary(tx, w.Owner)
		if err == nil {
			return got, false, nil
		}
	}
	if errors.Is(err, store.ErrNotFound) {
		got, err = r.GetIn(tx, w.ID)
		if err == nil {
			return got, false, nil
		}
	}
	return domain.World{}, false, fmt.Errorf("environment: read conflicted world: %w", err)
}

// Get reads one world by id, or returns store.ErrNotFound.
func (r *WorldsRepo) Get(ctx context.Context, id string) (domain.World, error) {
	var got domain.World
	err := r.db.Read(ctx, func(_ context.Context, h store.Snapshot) error {
		var err error
		got, err = r.GetIn(h, id)
		return err
	})
	return got, err
}

// GetIn reads one world by id on snapshot h.
func (r *WorldsRepo) GetIn(h store.Snapshot, id string) (domain.World, error) {
	w, err := scanWorld(query.Of(h).QueryRow(`SELECT `+worldCols+` FROM environment_worlds WHERE id = ?`, id))
	if err != nil {
		return domain.World{}, fmt.Errorf("environment: get world %s: %w", id, err)
	}
	return w, nil
}

// GetByKey reads the live (non-reclaimed) world matching (provider, worldKey).
func (r *WorldsRepo) GetByKey(ctx context.Context, provider, worldKey string) (domain.World, error) {
	var got domain.World
	err := r.db.Read(ctx, func(_ context.Context, h store.Snapshot) error {
		var err error
		got, err = r.GetByKeyIn(h, provider, worldKey)
		return err
	})
	return got, err
}

// GetByKeyIn reads the live world matching (provider, worldKey) on snapshot h.
func (r *WorldsRepo) GetByKeyIn(h store.Snapshot, provider, worldKey string) (domain.World, error) {
	w, err := scanWorld(query.Of(h).QueryRow(
		`SELECT `+worldCols+` FROM environment_worlds WHERE provider = ? AND world_key = ? AND reclaimed_at IS NULL`,
		provider, worldKey,
	))
	if err != nil {
		return domain.World{}, fmt.Errorf("environment: get world by key %s/%s: %w", provider, worldKey, err)
	}
	return w, nil
}

func listWorlds(q query.Q, sql string, args ...any) ([]domain.World, error) {
	rows, err := q.Query(sql, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []domain.World
	for rows.Next() {
		w, err := scanWorld(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, w)
	}
	return out, rows.Err()
}

// ListByOwner lists an owner's worlds ordered by creation time.
func (r *WorldsRepo) ListByOwner(ctx context.Context, owner kernel.OwnerID, includeReclaimed bool) ([]domain.World, error) {
	var out []domain.World
	err := r.db.Read(ctx, func(_ context.Context, h store.Snapshot) error {
		var err error
		out, err = r.ListByOwnerIn(h, owner, includeReclaimed)
		return err
	})
	return out, err
}

// ListByOwnerIn lists an owner's worlds on snapshot h.
func (r *WorldsRepo) ListByOwnerIn(h store.Snapshot, owner kernel.OwnerID, includeReclaimed bool) ([]domain.World, error) {
	sql := `SELECT ` + worldCols + ` FROM environment_worlds WHERE owner = ?`
	if !includeReclaimed {
		sql += ` AND reclaimed_at IS NULL`
	}
	sql += ` ORDER BY created_at, id`
	out, err := listWorlds(query.Of(h), sql, string(owner))
	if err != nil {
		return nil, fmt.Errorf("environment: list worlds by owner: %w", err)
	}
	return out, nil
}

// ListActiveForSweep lists live, non-stopped worlds whose last_active_at is
// strictly before idleCutoff, oldest first.
func (r *WorldsRepo) ListActiveForSweep(ctx context.Context, idleCutoff time.Time, limit int) ([]domain.World, error) {
	var out []domain.World
	err := r.db.Read(ctx, func(_ context.Context, h store.Snapshot) error {
		var err error
		out, err = r.ListActiveForSweepIn(h, idleCutoff, limit)
		return err
	})
	return out, err
}

// ListActiveForSweepIn runs ListActiveForSweep on snapshot h.
func (r *WorldsRepo) ListActiveForSweepIn(h store.Snapshot, idleCutoff time.Time, limit int) ([]domain.World, error) {
	sql := `SELECT ` + worldCols + ` FROM environment_worlds WHERE reclaimed_at IS NULL AND stopped_at IS NULL AND last_active_at < ? ORDER BY last_active_at, id`
	args := []any{idleCutoff.UTC()}
	if limit > 0 {
		sql += ` LIMIT ?`
		args = append(args, int64(limit))
	}
	out, err := listWorlds(query.Of(h), sql, args...)
	if err != nil {
		return nil, fmt.Errorf("environment: list active worlds for sweep: %w", err)
	}
	return out, nil
}

// ListFenced lists live worlds currently holding any operation fence
// (creating_by, stopping_by, or reclaiming_by) for recovery sweeps.
func (r *WorldsRepo) ListFenced(ctx context.Context, limit int) ([]domain.World, error) {
	var out []domain.World
	err := r.db.Read(ctx, func(_ context.Context, h store.Snapshot) error {
		var err error
		out, err = r.ListFencedIn(h, limit)
		return err
	})
	return out, err
}

// ListFencedIn runs ListFenced on snapshot h.
func (r *WorldsRepo) ListFencedIn(h store.Snapshot, limit int) ([]domain.World, error) {
	sql := `SELECT ` + worldCols + ` FROM environment_worlds WHERE reclaimed_at IS NULL AND (creating_by <> '' OR stopping_by <> '' OR reclaiming_by <> '') ORDER BY updated_at, id`
	var args []any
	if limit > 0 {
		sql += ` LIMIT ?`
		args = append(args, int64(limit))
	}
	out, err := listWorlds(query.Of(h), sql, args...)
	if err != nil {
		return nil, fmt.Errorf("environment: list fenced worlds: %w", err)
	}
	return out, nil
}

// ListReclaimCandidates lists non-persistent (ephemeral) worlds stopped before
// stoppedCutoff, regardless of trust domain.
func (r *WorldsRepo) ListReclaimCandidates(ctx context.Context, stoppedCutoff time.Time, limit int) ([]domain.World, error) {
	var out []domain.World
	err := r.db.Read(ctx, func(_ context.Context, h store.Snapshot) error {
		var err error
		out, err = r.ListReclaimCandidatesIn(h, stoppedCutoff, limit)
		return err
	})
	return out, err
}

// ListReclaimCandidatesIn runs ListReclaimCandidates on snapshot h.
func (r *WorldsRepo) ListReclaimCandidatesIn(h store.Snapshot, stoppedCutoff time.Time, limit int) ([]domain.World, error) {
	sql := `SELECT ` + worldCols + ` FROM environment_worlds WHERE reclaimed_at IS NULL AND persistent = ? AND stopped_at IS NOT NULL AND stopped_at < ? ORDER BY stopped_at, id`
	args := []any{false, stoppedCutoff.UTC()}
	if limit > 0 {
		sql += ` LIMIT ?`
		args = append(args, int64(limit))
	}
	out, err := listWorlds(query.Of(h), sql, args...)
	if err != nil {
		return nil, fmt.Errorf("environment: list reclaim candidates: %w", err)
	}
	return out, nil
}
