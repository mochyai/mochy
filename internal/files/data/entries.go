package data

import (
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/mochyai/mochy/internal/files/app"
	"github.com/mochyai/mochy/internal/files/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/query"
)

const entryCols = `owner, path, file_id, object_id, version, size, hash, md5, media_type, created_at, modified_at`

func scanEntry(sc scanner) (domain.EntryView, error) {
	var owner, p, fileID, obj, hash, md, mt string
	var version, size, created, modified int64
	if err := sc.Scan(&owner, &p, &fileID, &obj, &version, &size, &hash, &md, &mt, &created, &modified); err != nil {
		return domain.EntryView{}, soft(err)
	}
	h, err := domain.ParseContentHash(hash)
	if err != nil {
		return domain.EntryView{}, fmt.Errorf("files: entry %s: %w", p, err)
	}
	m, err := domain.ParseMD5(md)
	if err != nil {
		return domain.EntryView{}, fmt.Errorf("files: entry %s: %w", p, err)
	}
	path, err := domain.ParsePath(p)
	if err != nil {
		return domain.EntryView{}, fmt.Errorf("files: entry %s: %w", p, err)
	}
	if version <= 0 {
		version = 1
	}
	objID := domain.ObjectID(obj)
	v := domain.EntryView{
		Owner:     kernel.OwnerID(owner),
		Path:      path,
		FileID:    domain.FileID(fileID),
		ObjectID:  objID,
		Version:   version,
		Token:     domain.FormatEntryToken(objID, version),
		Size:      size,
		Hash:      h,
		MD5:       m,
		MediaType: mt,
	}
	if created > 0 {
		v.CreatedAt = time.UnixMilli(created).UTC()
	}
	if modified > 0 {
		v.Modified = time.UnixMilli(modified).UTC()
	}
	return v, nil
}

// millis is t as the timestamp columns keep it, 0 for the zero time.
func millis(t time.Time) int64 {
	if t.IsZero() {
		return 0
	}
	return t.UnixMilli()
}

func (s txStore) Entry(owner kernel.OwnerID, p domain.Path) (domain.SpaceEntry, error) {
	v, err := scanEntry(query.Of(s.q).QueryRow(`SELECT `+entryCols+` FROM files_entries WHERE owner = ? AND path = ?`,
		string(owner), p.String()))
	if err != nil {
		return domain.SpaceEntry{}, err
	}
	return domain.RestoreEntry(v), nil
}

func (s txStore) EntryByFileID(owner kernel.OwnerID, id domain.FileID) (domain.SpaceEntry, error) {
	v, err := scanEntry(query.Of(s.q).QueryRow(`SELECT `+entryCols+` FROM files_entries WHERE owner = ? AND file_id = ?`,
		string(owner), string(id)))
	if err != nil {
		return domain.SpaceEntry{}, err
	}
	return domain.RestoreEntry(v), nil
}

func (s txStore) EntriesByFileIDs(owner kernel.OwnerID, ids []domain.FileID) (map[domain.FileID]domain.EntryView, error) {
	out := make(map[domain.FileID]domain.EntryView, len(ids))
	if len(ids) == 0 {
		return out, nil
	}
	args := make([]any, 0, len(ids)+1)
	args = append(args, string(owner))
	for _, id := range ids {
		args = append(args, string(id))
	}
	rows, err := query.Of(s.q).Query(`SELECT `+entryCols+` FROM files_entries WHERE owner = ? AND file_id IN (`+
		strings.TrimSuffix(strings.Repeat("?, ", len(ids)), ", ")+`)`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		v, err := scanEntry(rows)
		if err != nil {
			return nil, err
		}
		if v.FileID != "" {
			out[v.FileID] = v
		}
	}
	return out, rows.Err()
}

func (s txStore) FirstFileIDByObject(owner kernel.OwnerID, objID domain.ObjectID) (domain.FileID, error) {
	var fid string
	err := query.Of(s.q).QueryRow(`SELECT file_id FROM files_entries WHERE owner = ? AND object_id = ? ORDER BY path ASC LIMIT 1`,
		string(owner), string(objID)).Scan(&fid)
	if errors.Is(err, store.ErrNotFound) {
		return "", nil
	}
	return domain.FileID(fid), err
}

func (s txStore) Entries(owner kernel.OwnerID, ps []domain.Path) (map[domain.Path]domain.EntryView, error) {
	out := map[domain.Path]domain.EntryView{}
	if len(ps) == 0 {
		return out, nil
	}
	args := []any{string(owner)}
	for _, p := range ps {
		args = append(args, p.String())
	}
	rows, err := query.Of(s.q).Query(`SELECT `+entryCols+` FROM files_entries WHERE owner = ? AND path IN (`+
		strings.TrimSuffix(strings.Repeat("?, ", len(ps)), ", ")+`)`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		v, err := scanEntry(rows)
		if err != nil {
			return nil, err
		}
		out[v.Path] = v
	}
	return out, rows.Err()
}

// EntriesBelow returns every entry strictly below dir in path order.
func (s txStore) EntriesBelow(owner kernel.OwnerID, dir domain.Path) ([]domain.EntryView, error) {
	cond, args := below(dir)
	rows, err := query.Of(s.q).Query(`SELECT `+entryCols+` FROM files_entries WHERE owner = ?`+cond+` ORDER BY path`,
		append([]any{string(owner)}, args...)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []domain.EntryView
	for rows.Next() {
		v, err := scanEntry(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

// EntriesByPrefix pages entries across all owners whose path starts with
// prefix (exact case-sensitive match, non-empty and ending with '/'), ordered
// by (owner, path) strictly after (afterOwner, afterPath).
func (s txStore) EntriesByPrefix(prefix string, afterOwner kernel.OwnerID, afterPath string, limit int) ([]domain.EntryView, error) {
	if prefix == "" || !strings.HasSuffix(prefix, "/") || limit <= 0 {
		return nil, nil
	}
	q := `SELECT ` + entryCols + ` FROM files_entries WHERE substr(path, 1, ?) = ?`
	args := []any{utf8.RuneCountInString(prefix), prefix}
	if afterOwner != "" || afterPath != "" {
		q += ` AND (owner > ? OR (owner = ? AND path > ?))`
		args = append(args, string(afterOwner), string(afterOwner), afterPath)
	}
	q += ` ORDER BY owner, path LIMIT ?`
	args = append(args, limit)
	rows, err := query.Of(s.q).Query(q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []domain.EntryView
	for rows.Next() {
		v, err := scanEntry(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, domain.RestoreEntry(v).View())
	}
	return out, rows.Err()
}

func (s txStore) CountEntriesByObject(owner kernel.OwnerID, objID domain.ObjectID) (int, error) {
	var n int
	err := query.Of(s.q).QueryRow(`SELECT COUNT(*) FROM files_entries WHERE owner = ? AND object_id = ?`,
		string(owner), string(objID)).Scan(&n)
	return n, err
}

func (s txStore) CountEntriesByObjects(owner kernel.OwnerID, objIDs []domain.ObjectID) (map[domain.ObjectID]int, error) {
	out := make(map[domain.ObjectID]int, len(objIDs))
	if len(objIDs) == 0 {
		return out, nil
	}
	args := make([]any, 0, len(objIDs)+1)
	args = append(args, string(owner))
	for _, id := range objIDs {
		args = append(args, string(id))
	}
	rows, err := query.Of(s.q).Query(`SELECT object_id, COUNT(*) FROM files_entries WHERE owner = ? AND object_id IN (`+
		strings.TrimSuffix(strings.Repeat("?, ", len(objIDs)), ", ")+`) GROUP BY object_id`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		var cnt int
		if err := rows.Scan(&id, &cnt); err != nil {
			return nil, err
		}
		out[domain.ObjectID(id)] = cnt
	}
	return out, rows.Err()
}

// ListEntries pages the entries at or below dir by path; the cursor is the
// last path of the previous page. Paths compare bytewise on both engines
// (COLLATE "C" on PG), and '0' is the byte after '/', so [dir/, dir0) is
// exactly the subtree. Subdirectories are those of the entries on the page.
func (s txStore) ListEntries(owner kernel.OwnerID, dir domain.Path, cursor string, limit int) ([]domain.EntryView, []domain.Path, string, error) {
	if cursor != "" {
		if _, err := domain.ParsePath(cursor); err != nil {
			return nil, nil, "", fmt.Errorf("%w: cursor", domain.ErrInvalidPath)
		}
	}
	q := `SELECT ` + entryCols + ` FROM files_entries WHERE owner = ? AND path > ?`
	args := []any{string(owner), cursor}
	if !dir.IsRoot() {
		q += ` AND (path = ? OR (path >= ? AND path < ?))`
		args = append(args, dir.String(), dir.String()+"/", dir.String()+"0")
	}
	rows, err := query.Of(s.q).Query(q+` ORDER BY path LIMIT ?`, append(args, int64(limit)+1)...)
	if err != nil {
		return nil, nil, "", err
	}
	defer rows.Close()
	var es []domain.EntryView
	for rows.Next() {
		v, err := scanEntry(rows)
		if err != nil {
			return nil, nil, "", err
		}
		es = append(es, v)
	}
	if err := rows.Err(); err != nil {
		return nil, nil, "", err
	}
	var next string
	if len(es) > limit {
		es = es[:limit]
		next = es[limit-1].Path.String()
	}
	dirs, err := subdirs(dir, es)
	return es, dirs, next, err
}

func subdirs(dir domain.Path, es []domain.EntryView) ([]domain.Path, error) {
	var out []domain.Path
	seen := map[string]bool{}
	for _, e := range es {
		rest := strings.TrimPrefix(strings.TrimPrefix(e.Path.String(), dir.String()), "/")
		seg, _, ok := strings.Cut(rest, "/")
		if !ok || seen[seg] {
			continue
		}
		seen[seg] = true
		p, err := domain.ParsePath(strings.TrimPrefix(dir.String()+"/"+seg, "/"))
		if err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, nil
}

// writeEntry applies one entry CAS on the token (object_id and version).
func (s txStore) writeEntry(w app.EntryWrite) (string, bool, error) {
	var r query.Result
	var err error
	v := w.Entry
	switch {
	case w.Expected == "" && w.Delete:
		return "", false, s.expectNoEntry(w.Owner, w.Path)
	case w.Expected == "":
		objID := v.ObjectID
		if objID == "" {
			if parsed, _, ok := domain.ParseEntryToken(v.Token); ok || parsed != "" {
				objID = parsed
			}
		}
		ver := v.Version
		if ver <= 0 {
			ver = 1
		}
		fid := v.FileID
		if fid == "" {
			fid = domain.NewFileID()
		}
		created := v.CreatedAt
		if created.IsZero() {
			created = v.Modified
		}
		r, err = query.Of(s.q).Exec(`INSERT INTO files_entries (`+entryCols+`) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?) ON CONFLICT DO NOTHING`,
			string(w.Owner), w.Path.String(), string(fid), string(objID), ver, v.Size, v.Hash.String(), v.MD5.String(), v.MediaType, millis(created), millis(v.Modified))
	case w.Delete:
		expObj, expVer, hasVer := domain.ParseEntryToken(w.Expected)
		q := `DELETE FROM files_entries WHERE owner = ? AND path = ? AND object_id = ?`
		args := []any{string(w.Owner), w.Path.String(), string(expObj)}
		if hasVer {
			q += ` AND version = ?`
			args = append(args, expVer)
		}
		if w.ExpectedFileID != "" {
			q += ` AND file_id = ?`
			args = append(args, string(w.ExpectedFileID))
		}
		r, err = query.Of(s.q).Exec(q, args...)
	default:
		objID := v.ObjectID
		if objID == "" {
			if parsed, _, ok := domain.ParseEntryToken(v.Token); ok || parsed != "" {
				objID = parsed
			}
		}
		ver := v.Version
		if ver <= 0 {
			ver = 1
		}
		expObj, expVer, hasVer := domain.ParseEntryToken(w.Expected)
		q := `UPDATE files_entries SET object_id = ?, version = ?, size = ?, hash = ?, md5 = ?, media_type = ?, modified_at = ?
				WHERE owner = ? AND path = ? AND object_id = ?`
		args := []any{string(objID), ver, v.Size, v.Hash.String(), v.MD5.String(), v.MediaType, millis(v.Modified),
			string(w.Owner), w.Path.String(), string(expObj)}
		if hasVer {
			q += ` AND version = ?`
			args = append(args, expVer)
		}
		if w.ExpectedFileID != "" {
			q += ` AND file_id = ?`
			args = append(args, string(w.ExpectedFileID))
		}
		r, err = query.Of(s.q).Exec(q, args...)
	}
	if err != nil {
		return "", false, err
	}
	if err := soft(query.ExpectOne(r)); err != nil {
		return "", false, err
	}
	if w.Delete {
		return deleteEntryScope(w.Path.Dir()), true, nil
	}
	return upsertScope(w.Path.Dir()), true, nil
}

// MoveEntryRow moves an existing entry from src to dst in place, preserving
// file_id and created_at while incrementing version. Caller holds owner lock.
func (s txStore) MoveEntryRow(owner kernel.OwnerID, src, dst domain.Path, expected domain.EntryToken, expectedFileID domain.FileID, newVersion int64, now time.Time) error {
	if err := s.moveEntryRowNoHint(owner, src, dst, expected, expectedFileID, newVersion, now); err != nil {
		return err
	}
	if src.Dir() == dst.Dir() {
		return s.emitSpaceChanged(owner, upsertScope(dst.Dir()))
	}
	return s.emitSpaceChanged(owner, deleteEntryScope(src.Dir()), upsertScope(dst.Dir()))
}

func (s txStore) moveEntryRowNoHint(owner kernel.OwnerID, src, dst domain.Path, expected domain.EntryToken, expectedFileID domain.FileID, newVersion int64, now time.Time) error {
	if err := s.expectNoEntry(owner, dst); err != nil {
		return err
	}
	q := `UPDATE files_entries SET path = ?, version = ?, modified_at = ? WHERE owner = ? AND path = ?`
	args := []any{dst.String(), newVersion, millis(now), string(owner), src.String()}
	if expected != "" {
		expObj, expVer, hasVer := domain.ParseEntryToken(expected)
		q += ` AND object_id = ?`
		args = append(args, string(expObj))
		if hasVer {
			q += ` AND version = ?`
			args = append(args, expVer)
		}
	}
	if expectedFileID != "" {
		q += ` AND file_id = ?`
		args = append(args, string(expectedFileID))
	}
	r, err := query.Of(s.q).Exec(q, args...)
	if err != nil {
		return err
	}
	return soft(query.ExpectOne(r))
}

func (s txStore) expectNoEntry(owner kernel.OwnerID, p domain.Path) error {
	_, err := s.Entry(owner, p)
	if errors.Is(err, domain.ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	return fmt.Errorf("%w: entry %s exists", domain.ErrVersionConflict, p)
}
