package data

import (
	"errors"
	"fmt"
	"time"

	"github.com/mochyai/mochy/internal/files/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/query"
)

// EnsureSpaceID inserts candidate for owner when absent and returns the
// stored space_id, so concurrent first reads converge on the winning row.
func (s txStore) EnsureSpaceID(owner kernel.OwnerID, candidate string, now time.Time) (string, error) {
	q := query.Of(s.q)
	if _, err := q.Exec(`INSERT INTO files_spaces (owner, space_id, created_at) VALUES (?, ?, ?) ON CONFLICT (owner) DO NOTHING`,
		string(owner), candidate, now); err != nil {
		return "", err
	}
	var id string
	if err := q.QueryRow(`SELECT space_id FROM files_spaces WHERE owner = ?`, string(owner)).Scan(&id); err != nil {
		return "", fmt.Errorf("files: space id for %s: %w", owner, err)
	}
	return id, nil
}

// EnsureDefaultFolders seeds defaults at most once per owner when the owner has
// not been initialized yet and currently has zero entries and zero folders.
// Once marked initialized, deleted default folders are never re-created.
func (s txStore) EnsureDefaultFolders(owner kernel.OwnerID, candidateSpaceID string, defaults []domain.Path, now time.Time) (bool, error) {
	q := query.Of(s.q)
	if _, err := q.Exec(`INSERT INTO files_spaces (owner, space_id, created_at) VALUES (?, ?, ?) ON CONFLICT (owner) DO NOTHING`,
		string(owner), candidateSpaceID, now); err != nil {
		return false, err
	}
	res, err := q.Exec(`UPDATE files_spaces SET default_folders_seeded = 1 WHERE owner = ? AND default_folders_seeded = 0`, string(owner))
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, err
	}
	if n == 0 {
		return false, nil
	}
	var one int
	if err := q.QueryRow(`SELECT 1 FROM files_entries WHERE owner = ? LIMIT 1`, string(owner)).Scan(&one); err == nil {
		return false, nil
	} else if !errors.Is(err, store.ErrNotFound) {
		return false, err
	}
	if err := q.QueryRow(`SELECT 1 FROM files_folders WHERE owner = ? LIMIT 1`, string(owner)).Scan(&one); err == nil {
		return false, nil
	} else if !errors.Is(err, store.ErrNotFound) {
		return false, err
	}
	for _, dir := range defaults {
		if err := s.PutFolder(owner, dir); err != nil {
			return false, err
		}
	}
	return true, nil
}

// MarkDefaultFoldersSeeded marks owner's space as initialized so future root
// listings do not seed default folders after explicit folder management.
func (s txStore) MarkDefaultFoldersSeeded(owner kernel.OwnerID, candidateSpaceID string, now time.Time) error {
	q := query.Of(s.q)
	if _, err := q.Exec(`INSERT INTO files_spaces (owner, space_id, created_at, default_folders_seeded) VALUES (?, ?, ?, 1) ON CONFLICT (owner) DO UPDATE SET default_folders_seeded = 1`,
		string(owner), candidateSpaceID, now); err != nil {
		return err
	}
	return nil
}
