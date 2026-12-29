package data

import (
	"database/sql"
	"errors"
	"strings"
	"time"

	"github.com/mochyai/mochy/internal/files/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/query"
)

const refCols = `owner, object_id, file_id, ref_kind, ref_scope, branch_id, node_id, ref_id, created_at, revoked_at`

func scanReference(sc scanner) (domain.FileReference, error) {
	var owner, objID, fileID, refKind, refScope, branchID, nodeID, refID string
	var created int64
	var revoked sql.NullInt64
	if err := sc.Scan(&owner, &objID, &fileID, &refKind, &refScope, &branchID, &nodeID, &refID, &created, &revoked); err != nil {
		return domain.FileReference{}, soft(err)
	}
	r := domain.FileReference{
		Owner:    kernel.OwnerID(owner),
		ObjectID: domain.ObjectID(objID),
		FileID:   domain.FileID(fileID),
		RefKind:  refKind,
		RefScope: refScope,
		BranchID: kernel.BranchID(branchID),
		NodeID:   kernel.NodeID(nodeID),
		RefID:    refID,
	}
	if created > 0 {
		r.CreatedAt = time.UnixMilli(created).UTC()
	}
	if revoked.Valid {
		t := time.UnixMilli(revoked.Int64).UTC()
		r.RevokedAt = &t
	}
	return r, nil
}

// InsertReferences inserts reference rows idempotently.
func (s txStore) InsertReferences(refs []domain.FileReference) error {
	for _, r := range refs {
		var revoked any
		if r.RevokedAt != nil {
			revoked = millis(*r.RevokedAt)
		}
		_, err := query.Of(s.q).Exec(`INSERT INTO files_references (`+refCols+`)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?) ON CONFLICT DO NOTHING`,
			string(r.Owner), string(r.ObjectID), string(r.FileID), r.RefKind, r.RefScope,
			string(r.BranchID), string(r.NodeID), r.RefID, millis(r.CreatedAt), revoked)
		if err != nil {
			return err
		}
	}
	return nil
}

// ListReferencesByFiles returns active references for fileIDs ordered by creation time.
func (s txStore) ListReferencesByFiles(owner kernel.OwnerID, fileIDs []domain.FileID) ([]domain.FileReference, error) {
	if len(fileIDs) == 0 {
		return nil, nil
	}
	args := make([]any, 0, len(fileIDs)+1)
	args = append(args, string(owner))
	for _, id := range fileIDs {
		args = append(args, string(id))
	}
	rows, err := query.Of(s.q).Query(`SELECT `+refCols+` FROM files_references
		WHERE owner = ? AND revoked_at IS NULL AND file_id IN (`+
		strings.TrimSuffix(strings.Repeat("?, ", len(fileIDs)), ", ")+`) ORDER BY created_at DESC, ref_id ASC`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []domain.FileReference
	for rows.Next() {
		r, err := scanReference(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

const refBatchSize = 200

// ReferencesByRefIDs returns all conversation references (active or revoked)
// matching refIDs for owner in batched queries.
func (s txStore) ReferencesByRefIDs(owner kernel.OwnerID, refIDs []string) ([]domain.FileReference, error) {
	if len(refIDs) == 0 {
		return nil, nil
	}
	seen := make(map[string]struct{}, len(refIDs))
	uniq := make([]string, 0, len(refIDs))
	for _, id := range refIDs {
		if _, dup := seen[id]; dup {
			continue
		}
		seen[id] = struct{}{}
		uniq = append(uniq, id)
	}
	out := make([]domain.FileReference, 0, len(uniq))
	for start := 0; start < len(uniq); start += refBatchSize {
		chunk := uniq[start:min(start+refBatchSize, len(uniq))]
		args := make([]any, 0, len(chunk)+2)
		args = append(args, string(owner), domain.RefKindConvNode)
		for _, id := range chunk {
			args = append(args, id)
		}
		rows, err := query.Of(s.q).Query(`SELECT `+refCols+` FROM files_references
			WHERE owner = ? AND ref_kind = ? AND ref_id IN (`+
			strings.TrimSuffix(strings.Repeat("?, ", len(chunk)), ", ")+`)`, args...)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			r, err := scanReference(rows)
			if err != nil {
				rows.Close()
				return nil, err
			}
			out = append(out, r)
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return nil, err
		}
		if err := rows.Close(); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// RevokedFileIDs returns the subset of fileIDs that have at least one revoked
// reference row for owner.
func (s txStore) RevokedFileIDs(owner kernel.OwnerID, fileIDs []domain.FileID) (map[domain.FileID]bool, error) {
	out := make(map[domain.FileID]bool)
	if len(fileIDs) == 0 {
		return out, nil
	}
	for start := 0; start < len(fileIDs); start += refBatchSize {
		chunk := fileIDs[start:min(start+refBatchSize, len(fileIDs))]
		args := make([]any, 0, len(chunk)+1)
		args = append(args, string(owner))
		for _, id := range chunk {
			args = append(args, string(id))
		}
		rows, err := query.Of(s.q).Query(`SELECT DISTINCT file_id FROM files_references
			WHERE owner = ? AND revoked_at IS NOT NULL AND file_id IN (`+
			strings.TrimSuffix(strings.Repeat("?, ", len(chunk)), ", ")+`)`, args...)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var fid string
			if err := rows.Scan(&fid); err != nil {
				rows.Close()
				return nil, err
			}
			out[domain.FileID(fid)] = true
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return nil, err
		}
		if err := rows.Close(); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// ListReferencesByBranch returns all references (active or revoked) recorded on branch.
func (s txStore) ListReferencesByBranch(owner kernel.OwnerID, branch kernel.BranchID) ([]domain.FileReference, error) {
	rows, err := query.Of(s.q).Query(`SELECT `+refCols+` FROM files_references
		WHERE owner = ? AND branch_id = ? ORDER BY created_at DESC, ref_id ASC`,
		string(owner), string(branch))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []domain.FileReference
	for rows.Next() {
		r, err := scanReference(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func (s txStore) CountActiveRefsByObject(owner kernel.OwnerID, objID domain.ObjectID) (int, error) {
	var n int
	err := query.Of(s.q).QueryRow(`SELECT COUNT(*) FROM files_references WHERE owner = ? AND object_id = ? AND revoked_at IS NULL`,
		string(owner), string(objID)).Scan(&n)
	return n, err
}

func (s txStore) HasActiveRefForFileObject(owner kernel.OwnerID, fileID domain.FileID, objID domain.ObjectID) (bool, error) {
	if fileID == "" || objID == "" {
		return false, nil
	}
	var one int
	err := query.Of(s.q).QueryRow(`SELECT 1 FROM files_references
		WHERE owner = ? AND file_id = ? AND object_id = ? AND revoked_at IS NULL LIMIT 1`,
		string(owner), string(fileID), string(objID)).Scan(&one)
	if errors.Is(err, store.ErrNotFound) {
		return false, nil
	}
	return err == nil, err
}

func (s txStore) HasRevokedRefForObject(owner kernel.OwnerID, objID domain.ObjectID) (bool, error) {
	var one int
	err := query.Of(s.q).QueryRow(`SELECT 1 FROM files_references WHERE owner = ? AND object_id = ? AND revoked_at IS NOT NULL LIMIT 1`,
		string(owner), string(objID)).Scan(&one)
	if errors.Is(err, store.ErrNotFound) {
		return false, nil
	}
	return err == nil, err
}

// RevokedObjectIDs returns the subset of objIDs that have at least one revoked
// reference row for owner.
func (s txStore) RevokedObjectIDs(owner kernel.OwnerID, objIDs []domain.ObjectID) (map[domain.ObjectID]bool, error) {
	out := make(map[domain.ObjectID]bool)
	if len(objIDs) == 0 {
		return out, nil
	}
	for start := 0; start < len(objIDs); start += refBatchSize {
		chunk := objIDs[start:min(start+refBatchSize, len(objIDs))]
		args := make([]any, 0, len(chunk)+1)
		args = append(args, string(owner))
		for _, id := range chunk {
			args = append(args, string(id))
		}
		rows, err := query.Of(s.q).Query(`SELECT DISTINCT object_id FROM files_references
			WHERE owner = ? AND revoked_at IS NOT NULL AND object_id IN (`+
			strings.TrimSuffix(strings.Repeat("?, ", len(chunk)), ", ")+`)`, args...)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var oid string
			if err := rows.Scan(&oid); err != nil {
				rows.Close()
				return nil, err
			}
			out[domain.ObjectID(oid)] = true
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return nil, err
		}
		if err := rows.Close(); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// CheckRefState inspects revocation state for a specific ref_id or logical file_id.
func (s txStore) CheckRefState(owner kernel.OwnerID, refID string, fileID domain.FileID) (found bool, revoked bool, err error) {
	if refID != "" {
		var rev sql.NullInt64
		err = query.Of(s.q).QueryRow(`SELECT revoked_at FROM files_references WHERE owner = ? AND ref_kind = ? AND ref_id = ? ORDER BY (revoked_at IS NOT NULL) DESC LIMIT 1`,
			string(owner), domain.RefKindConvNode, refID).Scan(&rev)
		if err == nil {
			return true, rev.Valid, nil
		}
		if !errors.Is(err, store.ErrNotFound) {
			return false, false, err
		}
	}
	if fileID != "" {
		var one int
		err = query.Of(s.q).QueryRow(`SELECT 1 FROM files_references WHERE owner = ? AND file_id = ? AND revoked_at IS NOT NULL LIMIT 1`,
			string(owner), string(fileID)).Scan(&one)
		if err == nil {
			return true, true, nil
		}
		if !errors.Is(err, store.ErrNotFound) {
			return false, false, err
		}
		err = query.Of(s.q).QueryRow(`SELECT 1 FROM files_references WHERE owner = ? AND file_id = ? AND revoked_at IS NULL LIMIT 1`,
			string(owner), string(fileID)).Scan(&one)
		if err == nil {
			return true, false, nil
		}
		if !errors.Is(err, store.ErrNotFound) {
			return false, false, err
		}
	}
	return false, false, nil
}

// RevokeReferencesByFiles marks active references for fileIDs as revoked at
// now and returns the deduplicated object IDs whose active references were
// revoked so callers can release historical edited objects.
func (s txStore) RevokeReferencesByFiles(owner kernel.OwnerID, fileIDs []domain.FileID, now time.Time) ([]domain.ObjectID, error) {
	if len(fileIDs) == 0 {
		return nil, nil
	}
	seenFile := make(map[domain.FileID]struct{}, len(fileIDs))
	uniqFiles := make([]domain.FileID, 0, len(fileIDs))
	for _, id := range fileIDs {
		if id == "" {
			continue
		}
		if _, dup := seenFile[id]; dup {
			continue
		}
		seenFile[id] = struct{}{}
		uniqFiles = append(uniqFiles, id)
	}
	if len(uniqFiles) == 0 {
		return nil, nil
	}
	seenObj := make(map[domain.ObjectID]struct{})
	var revokedObjIDs []domain.ObjectID
	for start := 0; start < len(uniqFiles); start += refBatchSize {
		chunk := uniqFiles[start:min(start+refBatchSize, len(uniqFiles))]
		in := strings.TrimSuffix(strings.Repeat("?, ", len(chunk)), ", ")
		selArgs := make([]any, 0, len(chunk)+1)
		selArgs = append(selArgs, string(owner))
		for _, id := range chunk {
			selArgs = append(selArgs, string(id))
		}
		rows, err := query.Of(s.q).Query(`SELECT DISTINCT object_id FROM files_references
			WHERE owner = ? AND revoked_at IS NULL AND file_id IN (`+in+`)`, selArgs...)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var oid string
			if err := rows.Scan(&oid); err != nil {
				rows.Close()
				return nil, err
			}
			id := domain.ObjectID(oid)
			if _, dup := seenObj[id]; !dup {
				seenObj[id] = struct{}{}
				revokedObjIDs = append(revokedObjIDs, id)
			}
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return nil, err
		}
		if err := rows.Close(); err != nil {
			return nil, err
		}
		updArgs := make([]any, 0, len(chunk)+2)
		updArgs = append(updArgs, millis(now), string(owner))
		for _, id := range chunk {
			updArgs = append(updArgs, string(id))
		}
		if _, err := query.Of(s.q).Exec(`UPDATE files_references SET revoked_at = ?
			WHERE owner = ? AND revoked_at IS NULL AND file_id IN (`+in+`)`, updArgs...); err != nil {
			return nil, err
		}
	}
	return revokedObjIDs, nil
}

// DeleteNodeRefs removes all references owned by (owner, branch, node) and
// returns the distinct object_ids that lost references.
func (s txStore) DeleteNodeRefs(owner kernel.OwnerID, branch kernel.BranchID, node kernel.NodeID) ([]domain.ObjectID, error) {
	rows, err := query.Of(s.q).Query(`SELECT DISTINCT object_id FROM files_references
		WHERE owner = ? AND ref_kind = ? AND branch_id = ? AND node_id = ?`,
		string(owner), domain.RefKindConvNode, string(branch), string(node))
	if err != nil {
		return nil, err
	}
	var ids []domain.ObjectID
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return nil, err
		}
		ids = append(ids, domain.ObjectID(id))
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}
	if len(ids) == 0 {
		return nil, nil
	}
	_, err = query.Of(s.q).Exec(`DELETE FROM files_references WHERE owner = ? AND ref_kind = ? AND branch_id = ? AND node_id = ?`,
		string(owner), domain.RefKindConvNode, string(branch), string(node))
	return ids, err
}

// DeleteBranchRefs removes all references for branches owned by owner and
// returns the distinct object_ids that lost references.
func (s txStore) DeleteBranchRefs(owner kernel.OwnerID, branches []kernel.BranchID) ([]domain.ObjectID, error) {
	if len(branches) == 0 {
		return nil, nil
	}
	in := strings.TrimSuffix(strings.Repeat("?, ", len(branches)), ", ")
	args := make([]any, 0, len(branches)+2)
	args = append(args, string(owner), domain.RefKindConvNode)
	for _, b := range branches {
		args = append(args, string(b))
	}
	rows, err := query.Of(s.q).Query(`SELECT DISTINCT object_id FROM files_references
		WHERE owner = ? AND ref_kind = ? AND branch_id IN (`+in+`)`, args...)
	if err != nil {
		return nil, err
	}
	var ids []domain.ObjectID
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return nil, err
		}
		ids = append(ids, domain.ObjectID(id))
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}
	if len(ids) == 0 {
		return nil, nil
	}
	_, err = query.Of(s.q).Exec(`DELETE FROM files_references WHERE owner = ? AND ref_kind = ? AND branch_id IN (`+in+`)`, args...)
	return ids, err
}

func (s txStore) BackfillState(name string) (cursor string, completed bool, err error) {
	var cur string
	var completedAt sql.NullInt64
	err = query.Of(s.q).QueryRow(`SELECT cursor, completed_at FROM files_backfill_state WHERE name = ?`, name).Scan(&cur, &completedAt)
	if errors.Is(err, store.ErrNotFound) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	return cur, completedAt.Valid, nil
}

// SaveBackfillState advances the durable backfill cursor monotonically without
// ever overwriting an already-completed row (completed_at IS NOT NULL) or
// regressing cursor backwards under concurrent runners.
func (s txStore) SaveBackfillState(name, cursor string, completedAt *time.Time) error {
	var comp any
	if completedAt != nil {
		comp = millis(*completedAt)
	}
	_, err := query.Of(s.q).Exec(`INSERT INTO files_backfill_state (name, cursor, completed_at)
		VALUES (?, ?, ?)
		ON CONFLICT (name) DO UPDATE SET
			cursor = CASE WHEN excluded.cursor > files_backfill_state.cursor THEN excluded.cursor ELSE files_backfill_state.cursor END,
			completed_at = COALESCE(files_backfill_state.completed_at, excluded.completed_at)
		WHERE files_backfill_state.completed_at IS NULL`,
		name, cursor, comp)
	return err
}

// SaveBackfillStateCAS atomically advances cursor (and optionally sets
// completed_at) only when the row is absent or still uncompleted at
// expectedCursor. Returns advanced=true iff this call inserted or updated the
// row, independent of database text collation.
func (s txStore) SaveBackfillStateCAS(name, expectedCursor, nextCursor string, completedAt *time.Time) (bool, error) {
	var comp any
	if completedAt != nil {
		comp = millis(*completedAt)
	}
	res, err := query.Of(s.q).Exec(`INSERT INTO files_backfill_state (name, cursor, completed_at)
		VALUES (?, ?, ?)
		ON CONFLICT (name) DO UPDATE SET
			cursor = excluded.cursor,
			completed_at = COALESCE(files_backfill_state.completed_at, excluded.completed_at)
		WHERE files_backfill_state.completed_at IS NULL
		  AND files_backfill_state.cursor = ?`,
		name, nextCursor, comp, expectedCursor)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, err
	}
	return n > 0, nil
}
