package data

import (
	"errors"
	"strings"
	"time"

	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/memory/domain"
	"github.com/mochyai/mochy/internal/store"
)

// GetScopeRoot reads the canonical desktop root_dir last bound to (owner, scope_id).
func (s *V2Store) GetScopeRoot(o kernel.OwnerID, scopeID string) (string, bool, error) {
	sc := domain.NormalizeScopeID(scopeID)
	var rootDir string
	err := s.q().QueryRow(
		`SELECT root_dir FROM memory_scope_roots WHERE owner = ? AND scope_id = ?`,
		string(o), sc,
	).Scan(&rootDir)
	if errors.Is(err, store.ErrNotFound) {
		return "", false, nil
	}
	return rootDir, err == nil, wrap("read scope root", err)
}

// SetScopeRoot records the canonical desktop root_dir bound to (owner, scope_id).
func (s *V2Store) SetScopeRoot(o kernel.OwnerID, scopeID, rootDir string) error {
	sc := domain.NormalizeScopeID(scopeID)
	_, err := s.q().Exec(`INSERT INTO memory_scope_roots (owner, scope_id, root_dir)
VALUES (?, ?, ?)
ON CONFLICT (owner, scope_id) DO UPDATE SET
	root_dir = excluded.root_dir`,
		string(o), sc, rootDir,
	)
	return wrap("set scope root", err)
}

// ClearScopeRootState clears maintenance slots, summary baselines, handed edits,
// and pending summary-publish records when desktop switches --memories-dir
// under the same stateDir, preserving reset_epoch, cursors, and per-root_dir
// reset sweeps/victims. Returns any previously active librarian and gardener
// run IDs so the caller can cancel them after releasing LockScope.
func (s *V2Store) ClearScopeRootState(o kernel.OwnerID, scopeID string, now time.Time) (prevLib, prevGarden kernel.RunID, err error) {
	sc := domain.NormalizeScopeID(scopeID)
	if err := s.LockScope(o, sc); err != nil {
		return "", "", err
	}
	st, found, err := s.GetState(o, sc)
	if err != nil {
		return "", "", err
	}
	prevLib = st.ActiveRunID
	gs, err := s.GetGardenState(o, sc, st.ResetEpoch)
	if err != nil {
		return "", "", err
	}
	prevGarden = gs.ActiveRunID
	if found {
		if _, err := s.q().Exec(`UPDATE memory_state
SET active_run_id = '',
	active_branch = '',
	active_to_seq = 0,
	last_tokens_json = '{}',
	last_generated_summaries_json = '{}',
	handed_edits_json = '{}',
	pending_publish_json = '{}',
	dispatch_deadline = NULL
WHERE owner = ? AND scope_id = ?`, string(o), sc); err != nil {
			return "", "", wrap("clear scope root state", err)
		}
	}
	if gs.ActiveRunID != "" || gs.BaselineRunID != "" {
		gs.ActiveRunID = ""
		gs.BaselineRunID = ""
		if err := s.SaveGardenState(o, sc, st.ResetEpoch, gs, now); err != nil {
			return "", "", err
		}
	}
	if err := s.ClearSummaryPublishMeta(o, sc); err != nil {
		return "", "", err
	}
	return prevLib, prevGarden, nil
}

// GetResetSweep reads the current reset sweep row for (owner, scope_id, root_dir).
func (s *V2Store) GetResetSweep(o kernel.OwnerID, scopeID, rootDir string) (domain.ResetSweep, error) {
	sc := domain.NormalizeScopeID(scopeID)
	out := domain.ResetSweep{Owner: o, ScopeID: sc, RootDir: rootDir}
	err := s.q().QueryRow(
		`SELECT reset_epoch, active FROM memory_reset_sweeps WHERE owner = ? AND scope_id = ? AND root_dir = ?`,
		string(o), sc, rootDir,
	).Scan(&out.ResetEpoch, &out.Active)
	if errors.Is(err, store.ErrNotFound) {
		return out, nil
	}
	if err != nil {
		return domain.ResetSweep{}, wrap("read reset sweep", err)
	}
	out.Found = true
	return out, nil
}

// UpsertResetSweep records the reset sweep epoch and active state for (owner, scope_id, root_dir).
func (s *V2Store) UpsertResetSweep(o kernel.OwnerID, scopeID, rootDir string, epoch int64, active bool) error {
	sc := domain.NormalizeScopeID(scopeID)
	_, err := s.q().Exec(`INSERT INTO memory_reset_sweeps (owner, scope_id, root_dir, reset_epoch, active)
VALUES (?, ?, ?, ?, ?)
ON CONFLICT (owner, scope_id, root_dir) DO UPDATE SET
	reset_epoch = excluded.reset_epoch,
	active = excluded.active`,
		string(o), sc, rootDir, epoch, active,
	)
	return wrap("upsert reset sweep", err)
}

// SetResetSweepActive updates active only if reset_epoch still matches epoch.
func (s *V2Store) SetResetSweepActive(o kernel.OwnerID, scopeID, rootDir string, epoch int64, active bool) error {
	sc := domain.NormalizeScopeID(scopeID)
	_, err := s.q().Exec(
		`UPDATE memory_reset_sweeps SET active = ? WHERE owner = ? AND scope_id = ? AND root_dir = ? AND reset_epoch = ?`,
		active, string(o), sc, rootDir, epoch,
	)
	return wrap("set reset sweep active", err)
}

// PutResetVictims persists the exact snapshot list of files to delete for epoch and rootDir.
func (s *V2Store) PutResetVictims(o kernel.OwnerID, scopeID, rootDir string, epoch int64, victims []domain.ResetVictim) error {
	if len(victims) == 0 {
		return nil
	}
	sc := domain.NormalizeScopeID(scopeID)
	for _, v := range victims {
		if _, err := s.q().Exec(`INSERT INTO memory_reset_victims (owner, scope_id, root_dir, reset_epoch, rel_path, file_id, token)
VALUES (?, ?, ?, ?, ?, ?, ?)
ON CONFLICT (owner, scope_id, root_dir, reset_epoch, rel_path) DO UPDATE SET
	file_id = excluded.file_id,
	token = excluded.token`,
			string(o), sc, rootDir, epoch, v.RelPath, v.FileID, v.Token,
		); err != nil {
			return wrap("put reset victim", err)
		}
	}
	return nil
}

// ListResetVictims lists pending reset victims for (owner, scope_id, root_dir, epoch).
func (s *V2Store) ListResetVictims(o kernel.OwnerID, scopeID, rootDir string, epoch int64, limit int) ([]domain.ResetVictim, error) {
	sc := domain.NormalizeScopeID(scopeID)
	q := `SELECT rel_path, file_id, token FROM memory_reset_victims
WHERE owner = ? AND scope_id = ? AND root_dir = ? AND reset_epoch = ?
ORDER BY rel_path ASC`
	args := []any{string(o), sc, rootDir, epoch}
	if limit > 0 {
		q += ` LIMIT ?`
		args = append(args, int64(limit))
	}
	rows, err := s.q().Query(q, args...)
	if err != nil {
		return nil, wrap("list reset victims", err)
	}
	defer rows.Close()
	var out []domain.ResetVictim
	for rows.Next() {
		v := domain.ResetVictim{RootDir: rootDir}
		if err := rows.Scan(&v.RelPath, &v.FileID, &v.Token); err != nil {
			return nil, wrap("scan reset victim", err)
		}
		out = append(out, v)
	}
	return out, wrap("iterate reset victims", rows.Err())
}

// DeleteResetVictim removes one reconciled victim row and returns the count of
// remaining victims for (owner, scope_id, root_dir, epoch).
func (s *V2Store) DeleteResetVictim(o kernel.OwnerID, scopeID, rootDir string, epoch int64, relPath string) (remaining int64, err error) {
	sc := domain.NormalizeScopeID(scopeID)
	if _, err := s.q().Exec(
		`DELETE FROM memory_reset_victims WHERE owner = ? AND scope_id = ? AND root_dir = ? AND reset_epoch = ? AND rel_path = ?`,
		string(o), sc, rootDir, epoch, relPath,
	); err != nil {
		return 0, wrap("delete reset victim", err)
	}
	var exists int64
	err = s.q().QueryRow(
		`SELECT 1 FROM memory_reset_victims WHERE owner = ? AND scope_id = ? AND root_dir = ? AND reset_epoch = ? LIMIT 1`,
		string(o), sc, rootDir, epoch,
	).Scan(&exists)
	if errors.Is(err, store.ErrNotFound) {
		return 0, nil
	}
	return exists, wrap("check remaining reset victims", err)
}

// ClearOldResetVictims deletes victim rows from reset epochs older than epoch for rootDir.
func (s *V2Store) ClearOldResetVictims(o kernel.OwnerID, scopeID, rootDir string, epoch int64) error {
	sc := domain.NormalizeScopeID(scopeID)
	_, err := s.q().Exec(
		`DELETE FROM memory_reset_victims WHERE owner = ? AND scope_id = ? AND root_dir = ? AND reset_epoch < ?`,
		string(o), sc, rootDir, epoch,
	)
	return wrap("clear old reset victims", err)
}

// GetSummaryPublishMeta reads desktop publish metadata for (owner, scope_id, rel_path).
func (s *V2Store) GetSummaryPublishMeta(o kernel.OwnerID, scopeID, relPath string) (domain.SummaryPublishMeta, bool, error) {
	sc := domain.NormalizeScopeID(scopeID)
	m := domain.SummaryPublishMeta{Owner: o, ScopeID: sc, RelPath: relPath}
	err := s.q().QueryRow(`SELECT reset_epoch, target_token, root_dir, expected_node_id, candidate_target_text
FROM memory_summary_publish_state WHERE owner = ? AND scope_id = ? AND rel_path = ?`,
		string(o), sc, relPath,
	).Scan(&m.ResetEpoch, &m.TargetToken, &m.RootDir, &m.ExpectedNodeID, &m.CandidateTargetText)
	if errors.Is(err, store.ErrNotFound) {
		return domain.SummaryPublishMeta{}, false, nil
	}
	return m, err == nil, wrap("read summary publish meta", err)
}

// UpsertSummaryPublishMeta writes or replaces desktop publish metadata for m.
func (s *V2Store) UpsertSummaryPublishMeta(m domain.SummaryPublishMeta) error {
	sc := domain.NormalizeScopeID(m.ScopeID)
	_, err := s.q().Exec(`INSERT INTO memory_summary_publish_state
(owner, scope_id, rel_path, reset_epoch, target_token, root_dir, expected_node_id, candidate_target_text)
VALUES (?, ?, ?, ?, ?, ?, ?, ?)
ON CONFLICT (owner, scope_id, rel_path) DO UPDATE SET
	reset_epoch = excluded.reset_epoch,
	target_token = excluded.target_token,
	root_dir = excluded.root_dir,
	expected_node_id = excluded.expected_node_id,
	candidate_target_text = excluded.candidate_target_text`,
		string(m.Owner), sc, m.RelPath, m.ResetEpoch, m.TargetToken, m.RootDir, m.ExpectedNodeID, m.CandidateTargetText,
	)
	return wrap("upsert summary publish meta", err)
}

// DeleteSummaryPublishMeta removes desktop publish metadata for (owner, scope_id, rel_path).
func (s *V2Store) DeleteSummaryPublishMeta(o kernel.OwnerID, scopeID, relPath string) error {
	sc := domain.NormalizeScopeID(scopeID)
	_, err := s.q().Exec(
		`DELETE FROM memory_summary_publish_state WHERE owner = ? AND scope_id = ? AND rel_path = ?`,
		string(o), sc, relPath,
	)
	return wrap("delete summary publish meta", err)
}

// ClearSummaryPublishMeta removes all desktop publish metadata rows for (owner, scope_id).
func (s *V2Store) ClearSummaryPublishMeta(o kernel.OwnerID, scopeID string) error {
	sc := domain.NormalizeScopeID(scopeID)
	_, err := s.q().Exec(
		`DELETE FROM memory_summary_publish_state WHERE owner = ? AND scope_id = ?`,
		string(o), sc,
	)
	return wrap("clear summary publish meta", err)
}

// GetEpochAnchor reads the reset_epoch recorded for the ContextEpochEntry at
// (branch, seq), returning found=false when no anchor row exists.
func (s *V2Store) GetEpochAnchor(o kernel.OwnerID, scopeID string, branch kernel.BranchID, seq kernel.Seq) (int64, bool, error) {
	sc := domain.NormalizeScopeID(scopeID)
	var ep int64
	err := s.q().QueryRow(
		`SELECT reset_epoch FROM memory_epoch_anchors WHERE owner = ? AND scope_id = ? AND epoch_branch = ? AND epoch_seq = ?`,
		string(o), sc, string(branch), int64(seq),
	).Scan(&ep)
	if errors.Is(err, store.ErrNotFound) {
		return 0, false, nil
	}
	return ep, err == nil, wrap("read epoch anchor", err)
}

// PutEpochAnchor records resetEpoch for the ContextEpochEntry at (branch, seq).
func (s *V2Store) PutEpochAnchor(o kernel.OwnerID, scopeID string, branch kernel.BranchID, seq kernel.Seq, resetEpoch int64) error {
	sc := domain.NormalizeScopeID(scopeID)
	_, err := s.q().Exec(`INSERT INTO memory_epoch_anchors (owner, scope_id, epoch_branch, epoch_seq, reset_epoch)
VALUES (?, ?, ?, ?, ?)
ON CONFLICT (owner, scope_id, epoch_branch, epoch_seq) DO UPDATE SET
	reset_epoch = excluded.reset_epoch`,
		string(o), sc, string(branch), int64(seq), resetEpoch,
	)
	return wrap("put epoch anchor", err)
}

// DeleteBranchEpochAnchors removes memory_epoch_anchors rows for permanently
// purged branches of owner.
func (s *V2Store) DeleteBranchEpochAnchors(o kernel.OwnerID, branches []kernel.BranchID) error {
	if len(branches) == 0 {
		return nil
	}
	args := make([]any, 0, 1+len(branches))
	args = append(args, string(o))
	marks := make([]string, len(branches))
	for i, b := range branches {
		marks[i] = "?"
		args = append(args, string(b))
	}
	_, err := s.q().Exec(
		`DELETE FROM memory_epoch_anchors WHERE owner = ? AND epoch_branch IN (`+strings.Join(marks, ",")+`)`,
		args...,
	)
	return wrap("delete branch epoch anchors", err)
}
