// Package data stores push device and branch live-activity tokens on the
// portable store seam (PostgreSQL and SQLite).
package data

import (
	"context"
	"embed"
	"fmt"
	"io/fs"

	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/push/app"
	"github.com/mochyai/mochy/internal/push/domain"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/query"
)

//go:embed migrations
var migrationFiles embed.FS

// Migrations returns the push tables, one directory per engine.
func Migrations() store.Migrations {
	return store.Migrations{Component: "push", PG: sub("migrations/pg"), SQLite: sub("migrations/sqlite")}
}

func sub(dir string) fs.FS {
	f, err := fs.Sub(migrationFiles, dir)
	if err != nil {
		panic(err) // the embedded tree is fixed at build time
	}
	return f
}

// Store implements app.Store on push_devices and push_live_activities.
type Store struct{ db store.DB }

var _ app.Store = (*Store)(nil)

// New returns a Store backed by db.
func New(db store.DB) *Store { return &Store{db: db} }

func (s *Store) UpsertDevice(ctx context.Context, reg domain.DeviceRegistration) error {
	err := s.db.InTx(ctx, func(_ context.Context, tx store.Tx) error {
		_, err := query.Of(tx).Exec(`INSERT INTO push_devices (owner_id, device_id, platform, environment, device_token, session_id, updated_at)
			VALUES (?, ?, ?, ?, ?, ?, ?)
			ON CONFLICT (owner_id, device_id) DO UPDATE SET
				platform = excluded.platform,
				environment = excluded.environment,
				device_token = excluded.device_token,
				session_id = excluded.session_id,
				updated_at = excluded.updated_at`,
			string(reg.Owner), string(reg.DeviceID), string(reg.Platform), string(reg.Environment),
			string(reg.DeviceToken), reg.SessionID, reg.UpdatedAt)
		return err
	})
	if err != nil {
		return fmt.Errorf("push/data: upsert device: %w", err)
	}
	return nil
}

func (s *Store) DeleteDevice(ctx context.Context, owner kernel.OwnerID, deviceID domain.DeviceID) error {
	err := s.db.InTx(ctx, func(_ context.Context, tx store.Tx) error {
		if _, err := query.Of(tx).Exec(`DELETE FROM push_live_activities WHERE owner_id = ? AND device_id = ?`,
			string(owner), string(deviceID)); err != nil {
			return err
		}
		_, err := query.Of(tx).Exec(`DELETE FROM push_devices WHERE owner_id = ? AND device_id = ?`,
			string(owner), string(deviceID))
		return err
	})
	if err != nil {
		return fmt.Errorf("push/data: delete device: %w", err)
	}
	return nil
}

func (s *Store) DeleteDeviceIfToken(ctx context.Context, owner kernel.OwnerID, deviceID domain.DeviceID, token domain.DeviceToken) error {
	err := s.db.InTx(ctx, func(_ context.Context, tx store.Tx) error {
		_, err := query.Of(tx).Exec(`DELETE FROM push_devices WHERE owner_id = ? AND device_id = ? AND device_token = ?`,
			string(owner), string(deviceID), string(token))
		return err
	})
	if err != nil {
		return fmt.Errorf("push/data: delete device token: %w", err)
	}
	return nil
}

func (s *Store) DeleteBySession(ctx context.Context, sessionID string) error {
	if sessionID == "" {
		return nil
	}
	err := s.db.InTx(ctx, func(_ context.Context, tx store.Tx) error {
		if _, err := query.Of(tx).Exec(`DELETE FROM push_live_activities WHERE session_id = ?`, sessionID); err != nil {
			return err
		}
		_, err := query.Of(tx).Exec(`DELETE FROM push_devices WHERE session_id = ?`, sessionID)
		return err
	})
	if err != nil {
		return fmt.Errorf("push/data: delete by session: %w", err)
	}
	return nil
}

func (s *Store) ListByOwner(ctx context.Context, owner kernel.OwnerID) ([]domain.DeviceRegistration, error) {
	var out []domain.DeviceRegistration
	err := s.db.Read(ctx, func(_ context.Context, sn store.Snapshot) error {
		out = nil
		rows, err := query.Of(sn).Query(`SELECT owner_id, device_id, platform, environment, device_token, session_id, updated_at
			FROM push_devices WHERE owner_id = ? ORDER BY device_id`, string(owner))
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var (
				ownerID, deviceID, platform, env, token, sessionID string
				reg                                                domain.DeviceRegistration
			)
			if err := rows.Scan(&ownerID, &deviceID, &platform, &env, &token, &sessionID, &reg.UpdatedAt); err != nil {
				return err
			}
			reg.Owner = kernel.OwnerID(ownerID)
			reg.DeviceID = domain.DeviceID(deviceID)
			reg.Platform = domain.Platform(platform)
			reg.Environment = domain.Environment(env)
			reg.DeviceToken = domain.DeviceToken(token)
			reg.SessionID = sessionID
			out = append(out, reg)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, fmt.Errorf("push/data: list devices: %w", err)
	}
	return out, nil
}

func (s *Store) UpsertBranchActivity(ctx context.Context, reg domain.BranchActivityRegistration) error {
	err := s.db.InTx(ctx, func(_ context.Context, tx store.Tx) error {
		_, err := query.Of(tx).Exec(`INSERT INTO push_live_activities (owner_id, branch_id, device_id, environment, activity_token, session_id, updated_at)
			VALUES (?, ?, ?, ?, ?, ?, ?)
			ON CONFLICT (owner_id, branch_id, device_id) DO UPDATE SET
				environment = excluded.environment,
				activity_token = excluded.activity_token,
				session_id = excluded.session_id,
				updated_at = excluded.updated_at`,
			string(reg.Owner), string(reg.Branch), string(reg.DeviceID), string(reg.Environment),
			string(reg.ActivityToken), reg.SessionID, reg.UpdatedAt)
		return err
	})
	if err != nil {
		return fmt.Errorf("push/data: upsert branch activity: %w", err)
	}
	return nil
}

func (s *Store) ListBranchActivities(ctx context.Context, owner kernel.OwnerID, branch kernel.BranchID) ([]domain.BranchActivityRegistration, error) {
	var out []domain.BranchActivityRegistration
	err := s.db.Read(ctx, func(_ context.Context, sn store.Snapshot) error {
		out = nil
		rows, err := query.Of(sn).Query(`SELECT owner_id, branch_id, device_id, environment, activity_token, session_id, updated_at
			FROM push_live_activities WHERE owner_id = ? AND branch_id = ? ORDER BY device_id`,
			string(owner), string(branch))
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var (
				ownerID, branchID, deviceID, env, token, sessionID string
				reg                                                domain.BranchActivityRegistration
			)
			if err := rows.Scan(&ownerID, &branchID, &deviceID, &env, &token, &sessionID, &reg.UpdatedAt); err != nil {
				return err
			}
			reg.Owner = kernel.OwnerID(ownerID)
			reg.Branch = kernel.BranchID(branchID)
			reg.DeviceID = domain.DeviceID(deviceID)
			reg.Environment = domain.Environment(env)
			reg.ActivityToken = domain.DeviceToken(token)
			reg.SessionID = sessionID
			out = append(out, reg)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, fmt.Errorf("push/data: list branch activities: %w", err)
	}
	return out, nil
}

func (s *Store) DeleteBranchActivity(ctx context.Context, owner kernel.OwnerID, branch kernel.BranchID, deviceID domain.DeviceID, token domain.DeviceToken) error {
	err := s.db.InTx(ctx, func(_ context.Context, tx store.Tx) error {
		_, err := query.Of(tx).Exec(`DELETE FROM push_live_activities
			WHERE owner_id = ? AND branch_id = ? AND device_id = ? AND activity_token = ?`,
			string(owner), string(branch), string(deviceID), string(token))
		return err
	})
	if err != nil {
		return fmt.Errorf("push/data: delete branch activity: %w", err)
	}
	return nil
}

func (s *Store) HasTargetsIn(_ context.Context, tx store.Tx, owner kernel.OwnerID, branch kernel.BranchID) (bool, error) {
	var exists bool
	err := query.Of(tx).QueryRow(`SELECT EXISTS(SELECT 1 FROM push_devices WHERE owner_id = ?) OR EXISTS(SELECT 1 FROM push_live_activities WHERE owner_id = ? AND branch_id = ?)`,
		string(owner), string(owner), string(branch)).Scan(&exists)
	if err != nil {
		return false, fmt.Errorf("push/data: check targets: %w", err)
	}
	return exists, nil
}
