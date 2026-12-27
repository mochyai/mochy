package data

import (
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/mochyai/mochy/internal/files/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/query"
)

const sessionFolderCols = `owner, tree_id, folder_path, user_moved, created_at`

func scanSessionFolder(sc scanner) (domain.SessionFolder, error) {
	var owner, treeID, folderPath string
	var userMoved bool
	var created int64
	if err := sc.Scan(&owner, &treeID, &folderPath, &userMoved, &created); err != nil {
		return domain.SessionFolder{}, soft(err)
	}
	p, err := domain.ParsePath(folderPath)
	if err != nil {
		return domain.SessionFolder{}, err
	}
	sf := domain.SessionFolder{
		Owner:      kernel.OwnerID(owner),
		TreeID:     kernel.TreeID(treeID),
		FolderPath: p,
		UserMoved:  userMoved,
	}
	if created > 0 {
		sf.CreatedAt = time.UnixMilli(created).UTC()
	}
	return sf, nil
}

func (s txStore) SessionFolder(owner kernel.OwnerID, treeID kernel.TreeID) (domain.SessionFolder, bool, error) {
	sf, err := scanSessionFolder(query.Of(s.q).QueryRow(`SELECT `+sessionFolderCols+` FROM files_session_folders WHERE owner = ? AND tree_id = ?`,
		string(owner), string(treeID)))
	if errors.Is(err, domain.ErrNotFound) || errors.Is(err, store.ErrNotFound) {
		return domain.SessionFolder{}, false, nil
	}
	return sf, err == nil, err
}

// Folders moved or renamed by the owner keep their chosen names.
func (s txStore) UploadTrees(owner kernel.OwnerID, dirs []domain.Path) (map[domain.Path]kernel.TreeID, error) {
	if len(dirs) == 0 {
		return nil, nil
	}
	args := []any{string(owner)}
	for _, dir := range dirs {
		args = append(args, dir.String())
	}
	in := strings.TrimSuffix(strings.Repeat("?, ", len(dirs)), ", ")
	rows, err := query.Of(s.q).Query(`SELECT folder_path, tree_id FROM files_session_folders
		WHERE owner = ? AND NOT user_moved AND folder_path IN (`+in+`)`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make(map[domain.Path]kernel.TreeID)
	for rows.Next() {
		var raw string
		var tree kernel.TreeID
		if err := rows.Scan(&raw, &tree); err != nil {
			return nil, err
		}
		p, err := domain.ParsePath(raw)
		if err != nil {
			return nil, err
		}
		out[p] = tree
	}
	return out, rows.Err()
}

func (s txStore) UpsertSessionFolder(f domain.SessionFolder) error {
	_, err := query.Of(s.q).Exec(`INSERT INTO files_session_folders (`+sessionFolderCols+`)
		VALUES (?, ?, ?, ?, ?)
		ON CONFLICT (owner, tree_id) DO UPDATE SET folder_path = excluded.folder_path, user_moved = excluded.user_moved`,
		string(f.Owner), string(f.TreeID), f.FolderPath.String(), f.UserMoved, millis(f.CreatedAt))
	return err
}

// MoveSessionFolders updates any session folder matching srcDir or below it
// and marks user_moved = true so future uploads follow the user's new location.
// It returns the number of moved session folder bindings.
func (s txStore) MoveSessionFolders(owner kernel.OwnerID, srcDir, dstDir domain.Path) (int, error) {
	rows, err := query.Of(s.q).Query(`SELECT `+sessionFolderCols+` FROM files_session_folders
		WHERE owner = ? AND (folder_path = ? OR (folder_path >= ? AND folder_path < ?)) ORDER BY folder_path`,
		string(owner), srcDir.String(), srcDir.String()+"/", srcDir.String()+"0")
	if err != nil {
		return 0, err
	}
	var matches []domain.SessionFolder
	for rows.Next() {
		sf, err := scanSessionFolder(rows)
		if err != nil {
			rows.Close()
			return 0, err
		}
		matches = append(matches, sf)
	}
	if err := rows.Close(); err != nil {
		return 0, err
	}
	prefix := srcDir.String()
	for _, sf := range matches {
		moved := dstDir.String() + strings.TrimPrefix(sf.FolderPath.String(), prefix)
		p, err := domain.ParsePath(moved)
		if err != nil {
			return 0, err
		}
		if _, err := query.Of(s.q).Exec(`UPDATE files_session_folders SET folder_path = ?, user_moved = ? WHERE owner = ? AND tree_id = ?`,
			p.String(), true, string(owner), string(sf.TreeID)); err != nil {
			return 0, err
		}
	}
	return len(matches), nil
}

// DropSessionFolders removes any session folder binding at dir or below it so
// deleting a cloud-space directory does not leave stale path rows that break
// subsequent MoveTree operations into the freed path.
func (s txStore) DropSessionFolders(owner kernel.OwnerID, dir domain.Path) error {
	if dir.IsRoot() {
		return fmt.Errorf("%w: the root is no folder", domain.ErrInvalidPath)
	}
	_, err := query.Of(s.q).Exec(`DELETE FROM files_session_folders
		WHERE owner = ? AND (folder_path = ? OR (folder_path >= ? AND folder_path < ?))`,
		string(owner), dir.String(), dir.String()+"/", dir.String()+"0")
	return err
}

// DeleteSessionFoldersByTrees removes session folder bindings owned by purged
// conversation trees.
func (s txStore) DeleteSessionFoldersByTrees(owner kernel.OwnerID, trees []kernel.TreeID) error {
	if len(trees) == 0 {
		return nil
	}
	args := make([]any, 0, 1+len(trees))
	args = append(args, string(owner))
	for _, t := range trees {
		args = append(args, string(t))
	}
	in := strings.TrimSuffix(strings.Repeat("?, ", len(trees)), ", ")
	_, err := query.Of(s.q).Exec(`DELETE FROM files_session_folders WHERE owner = ? AND tree_id IN (`+in+`)`, args...)
	return err
}
