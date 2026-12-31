package data

import (
	"errors"
	"fmt"
	"strings"

	"github.com/mochyai/mochy/internal/files/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/query"
)

// below is the path range of dir's subtree: [dir/, dir0), '0' being the
// byte after '/'; the root's is every path.
func below(dir domain.Path) (cond string, args []any) {
	if dir.IsRoot() {
		return ``, nil
	}
	return ` AND path >= ? AND path < ?`, []any{dir.String() + "/", dir.String() + "0"}
}

// likePrefix is p as a LIKE pattern that matches only p itself, '\' the
// escape character.
func likePrefix(p string) string {
	return strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(p)
}

// prefixOf is the string every path below dir starts with.
func prefixOf(dir domain.Path) string {
	if dir.IsRoot() {
		return ""
	}
	return dir.String() + "/"
}

// Level reads the entries directly in dir in path order and the direct
// subdirectories of dir: one skip-scan step per subdirectory that holds
// entries, plus the folders made below dir.
func (s txStore) Level(owner kernel.OwnerID, dir domain.Path) ([]domain.EntryView, []domain.Path, error) {
	cond, args := below(dir)
	pre := prefixOf(dir)
	deeper := likePrefix(pre) + `%/%`
	rows, err := query.Of(s.q).Query(`SELECT `+entryCols+` FROM files_entries WHERE owner = ?`+cond+
		` AND path NOT LIKE ? ESCAPE '\' ORDER BY path`, append(append([]any{string(owner)}, args...), deeper)...)
	if err != nil {
		return nil, nil, err
	}
	var es []domain.EntryView
	for rows.Next() {
		v, err := scanEntry(rows)
		if err != nil {
			rows.Close()
			return nil, nil, err
		}
		es = append(es, v)
	}
	if err := rows.Close(); err != nil {
		return nil, nil, err
	}
	seen := map[string]bool{}
	var dirs []domain.Path
	add := func(seg string) error {
		if seen[seg] {
			return nil
		}
		seen[seg] = true
		p, err := domain.ParsePath(pre + seg)
		if err == nil {
			dirs = append(dirs, p)
		}
		return err
	}
	// Each step finds the first path below the last subdirectory found
	// that lies deeper than dir, and jumps past that subdirectory.
	for lo := pre; ; {
		q := `SELECT path FROM files_entries WHERE owner = ? AND path >= ?`
		a := []any{string(owner), lo}
		if !dir.IsRoot() {
			q += ` AND path < ?`
			a = append(a, dir.String()+"0")
		}
		var p string
		err := query.Of(s.q).QueryRow(q+` AND path LIKE ? ESCAPE '\' ORDER BY path LIMIT 1`, append(a, deeper)...).Scan(&p)
		if errors.Is(err, store.ErrNotFound) {
			break
		}
		if err != nil {
			return nil, nil, err
		}
		seg, _, _ := strings.Cut(strings.TrimPrefix(p, pre), "/")
		if err := add(seg); err != nil {
			return nil, nil, err
		}
		lo = pre + seg + "0"
	}
	folders, err := s.Folders(owner, dir)
	if err != nil {
		return nil, nil, err
	}
	for _, f := range folders {
		seg, _, _ := strings.Cut(strings.TrimPrefix(f.String(), pre), "/")
		if err := add(seg); err != nil {
			return nil, nil, err
		}
	}
	return es, dirs, nil
}

// Folders reads the folders made below dir, in path order.
func (s txStore) Folders(owner kernel.OwnerID, dir domain.Path) ([]domain.Path, error) {
	cond, args := below(dir)
	rows, err := query.Of(s.q).Query(`SELECT path FROM files_folders WHERE owner = ?`+cond+` ORDER BY path`,
		append([]any{string(owner)}, args...)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []domain.Path
	for rows.Next() {
		var p string
		if err := rows.Scan(&p); err != nil {
			return nil, err
		}
		fp, err := domain.ParsePath(p)
		if err != nil {
			return nil, err
		}
		out = append(out, fp)
	}
	return out, rows.Err()
}

// PutFolder records a folder; one already recorded is kept.
func (s txStore) PutFolder(owner kernel.OwnerID, p domain.Path) error {
	r, err := query.Of(s.q).Exec(`INSERT INTO files_folders (owner, path) VALUES (?, ?) ON CONFLICT DO NOTHING`,
		string(owner), p.String())
	if err != nil {
		return err
	}
	n, err := r.RowsAffected()
	if err != nil {
		return err
	}
	if n > 0 {
		return s.emitSpaceChanged(owner)
	}
	return nil
}

// DropFolders forgets the folder dir and every folder below it.
func (s txStore) DropFolders(owner kernel.OwnerID, dir domain.Path) error {
	if dir.IsRoot() {
		return fmt.Errorf("%w: the root is no folder", domain.ErrInvalidPath)
	}
	r, err := query.Of(s.q).Exec(`DELETE FROM files_folders WHERE owner = ? AND (path = ? OR (path >= ? AND path < ?))`,
		string(owner), dir.String(), dir.String()+"/", dir.String()+"0")
	if err != nil {
		return err
	}
	n, err := r.RowsAffected()
	if err != nil {
		return err
	}
	if n > 0 {
		return s.emitSpaceChanged(owner)
	}
	return nil
}

// MoveFolders moves dir and every recorded folder below it to dstDir.
func (s txStore) MoveFolders(owner kernel.OwnerID, srcDir, dstDir domain.Path) error {
	if srcDir.IsRoot() || dstDir.IsRoot() {
		return fmt.Errorf("%w: the root is no folder", domain.ErrInvalidPath)
	}
	rows, err := query.Of(s.q).Query(`SELECT path FROM files_folders WHERE owner = ? AND (path = ? OR (path >= ? AND path < ?)) ORDER BY path`,
		string(owner), srcDir.String(), srcDir.String()+"/", srcDir.String()+"0")
	if err != nil {
		return err
	}
	var oldPaths []string
	for rows.Next() {
		var p string
		if err := rows.Scan(&p); err != nil {
			rows.Close()
			return err
		}
		oldPaths = append(oldPaths, p)
	}
	if err := rows.Close(); err != nil {
		return err
	}
	if len(oldPaths) == 0 {
		return nil
	}
	if err := s.DropFolders(owner, srcDir); err != nil {
		return err
	}
	prefix := srcDir.String()
	for _, old := range oldPaths {
		moved := dstDir.String() + strings.TrimPrefix(old, prefix)
		p, err := domain.ParsePath(moved)
		if err != nil {
			return err
		}
		if err := s.PutFolder(owner, p); err != nil {
			return err
		}
	}
	return nil
}
