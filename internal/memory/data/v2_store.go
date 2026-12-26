package data

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/memory/domain"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/query"
)

// V2Store provides transactional and read-only access to memory's DB tables
// (memory_state, memory_cards, memory_garden_state, memory_cursors,
// memory_settings, memory_migrated). All per-(owner, scope_id) write
// transitions serialize on memory_state via LockScope so PostgreSQL READ
// COMMITTED transactions never race on cards_rev, active_run_id, or reset_epoch.
type V2Store struct {
	h      store.Snapshot
	engine store.Engine
}

// NewV2Store binds a V2Store to tx on engine.
func NewV2Store(tx store.Tx, engine store.Engine) *V2Store {
	return &V2Store{h: tx, engine: engine}
}

// NewV2ReadStore binds a read-only V2Store to sn on engine.
func NewV2ReadStore(sn store.Snapshot, engine store.Engine) *V2Store {
	return &V2Store{h: sn, engine: engine}
}

func (s *V2Store) q() query.Q { return query.Of(s.h) }

// SettingsEnabled reads memory_settings.enabled inside s's snapshot without
// opening a write transaction. A missing row is disabled (false).
func (s *V2Store) SettingsEnabled(_ context.Context, o kernel.OwnerID) (bool, error) {
	var on bool
	err := s.q().QueryRow(`SELECT enabled FROM memory_settings WHERE owner = ?`, string(o)).Scan(&on)
	if errors.Is(err, store.ErrNotFound) {
		return false, nil
	}
	return on, wrap("read settings enabled", err)
}

// LockScope seeds the (owner, scope_id) row in memory_state if absent and takes
// a row-level FOR UPDATE lock on PostgreSQL (SQLite serializes writers natively).
func (s *V2Store) LockScope(o kernel.OwnerID, scopeID string) error {
	sc := domain.NormalizeScopeID(scopeID)
	if _, err := s.q().Exec(
		`INSERT INTO memory_state (owner, scope_id) VALUES (?, ?) ON CONFLICT (owner, scope_id) DO NOTHING`,
		string(o), sc,
	); err != nil {
		return wrap("seed memory state", err)
	}
	var one int64
	err := s.q().QueryRow(
		`SELECT 1 FROM memory_state WHERE owner = ? AND scope_id = ?`+query.Pick(s.engine, " FOR UPDATE", ""),
		string(o), sc,
	).Scan(&one)
	return wrap("lock memory scope", err)
}

// GetState reads the memory_state row for (owner, scope_id). When absent,
// found is false and the returned state carries zero defaults for that key.
func (s *V2Store) GetState(o kernel.OwnerID, scopeID string) (domain.MemoryState, bool, error) {
	sc := domain.NormalizeScopeID(scopeID)
	st := domain.MemoryState{Owner: o, ScopeID: sc}
	var (
		activeRun    string
		activeBranch string
	)
	err := s.q().QueryRow(`SELECT enabled_at, reset_epoch, active_run_id, active_branch, active_to_seq,
	backoff_until, fail_count, last_run_at, seeded, cards_rev, export_rev
FROM memory_state WHERE owner = ? AND scope_id = ?`, string(o), sc).Scan(
		&st.EnabledAt, &st.ResetEpoch, &activeRun, &activeBranch, &st.Active.ToSeq,
		&st.BackoffUntil, &st.FailCount, &st.LastRunAt, &st.Seeded, &st.CardsRev, &st.ExportRev,
	)
	if errors.Is(err, store.ErrNotFound) {
		return st, false, nil
	}
	if err != nil {
		return domain.MemoryState{}, false, wrap("read memory state", err)
	}
	st.ActiveRunID = kernel.RunID(activeRun)
	st.Active.Branch = kernel.BranchID(activeBranch)
	return st, true, nil
}

// EnsureEnabledAt records the first time memory was enabled for (owner, scope_id)
// without overwriting an existing enabled_at timestamp, returning the stored value.
func (s *V2Store) EnsureEnabledAt(o kernel.OwnerID, scopeID string, at time.Time) (time.Time, error) {
	sc := domain.NormalizeScopeID(scopeID)
	if err := s.LockScope(o, sc); err != nil {
		return time.Time{}, err
	}
	if _, err := s.q().Exec(
		`UPDATE memory_state SET enabled_at = COALESCE(enabled_at, ?) WHERE owner = ? AND scope_id = ?`,
		at, string(o), sc,
	); err != nil {
		return time.Time{}, wrap("ensure enabled_at", err)
	}
	var enabledAt time.Time
	if err := s.q().QueryRow(
		`SELECT enabled_at FROM memory_state WHERE owner = ? AND scope_id = ?`,
		string(o), sc,
	).Scan(&enabledAt); err != nil {
		return time.Time{}, wrap("read enabled_at", err)
	}
	return enabledAt, nil
}

// TryAcquireActiveRun atomically claims active_run_id = runID with target when
// no maintenance run is active and reset_epoch matches expectedEpoch.
func (s *V2Store) TryAcquireActiveRun(o kernel.OwnerID, scopeID string, runID kernel.RunID, target domain.ActiveTarget, expectedEpoch int64) (bool, error) {
	if runID == "" {
		return false, fmt.Errorf("memory: acquire active run: empty run id")
	}
	sc := domain.NormalizeScopeID(scopeID)
	if err := s.LockScope(o, sc); err != nil {
		return false, err
	}
	return s.affected("acquire active run", `UPDATE memory_state
SET active_run_id = ?, active_branch = ?, active_to_seq = ?, dispatch_deadline = NULL
WHERE owner = ? AND scope_id = ? AND active_run_id = '' AND reset_epoch = ?`,
		string(runID), string(target.Branch), int64(target.ToSeq), string(o), sc, expectedEpoch)
}

func (s *V2Store) affected(what, stmt string, args ...any) (bool, error) {
	res, err := s.q().Exec(stmt, args...)
	if err != nil {
		return false, wrap(what, err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, wrap(what+" rows", err)
	}
	return n == 1, nil
}

// ReleaseActiveRun clears active_run_id and dispatch_deadline when active_run_id
// still matches runID, and updates last_run_at.
func (s *V2Store) ReleaseActiveRun(o kernel.OwnerID, scopeID string, runID kernel.RunID, at time.Time) (bool, error) {
	sc := domain.NormalizeScopeID(scopeID)
	return s.affected("release active run", `UPDATE memory_state
SET active_run_id = '', active_branch = '', active_to_seq = 0,
	dispatch_deadline = NULL, last_run_at = ?
WHERE owner = ? AND scope_id = ? AND active_run_id = ?`,
		at, string(o), sc, string(runID))
}

// RecordRunSuccess clears failure backoff counters and records last_run_at.
func (s *V2Store) RecordRunSuccess(o kernel.OwnerID, scopeID string, at time.Time) error {
	sc := domain.NormalizeScopeID(scopeID)
	_, err := s.q().Exec(`INSERT INTO memory_state (owner, scope_id, fail_count, backoff_until, last_run_at)
VALUES (?, ?, 0, NULL, ?)
ON CONFLICT (owner, scope_id) DO UPDATE SET
	fail_count = 0,
	backoff_until = NULL,
	last_run_at = excluded.last_run_at`,
		string(o), sc, at)
	return wrap("record run success", err)
}

// RecordRunFailure increments fail_count, sets backoff_until and last_run_at,
// and returns the new fail_count.
func (s *V2Store) RecordRunFailure(o kernel.OwnerID, scopeID string, backoffUntil, at time.Time) (int64, error) {
	sc := domain.NormalizeScopeID(scopeID)
	if err := s.LockScope(o, sc); err != nil {
		return 0, err
	}
	if _, err := s.q().Exec(
		`UPDATE memory_state SET fail_count = fail_count + 1, backoff_until = ?, last_run_at = ? WHERE owner = ? AND scope_id = ?`,
		backoffUntil, at, string(o), sc,
	); err != nil {
		return 0, wrap("record run failure", err)
	}
	var count int64
	if err := s.q().QueryRow(
		`SELECT fail_count FROM memory_state WHERE owner = ? AND scope_id = ?`,
		string(o), sc,
	).Scan(&count); err != nil {
		return 0, wrap("read fail_count", err)
	}
	return count, nil
}

// MarkSeeded sets memory_state.seeded = true (and bumps cards_rev & export_rev
// when bumped is true). Caller holds LockScope.
func (s *V2Store) MarkSeeded(o kernel.OwnerID, scopeID string, bumped bool) error {
	sc := domain.NormalizeScopeID(scopeID)
	if bumped {
		_, err := s.q().Exec(
			`UPDATE memory_state SET seeded = ?, cards_rev = cards_rev + 1, export_rev = export_rev + 1 WHERE owner = ? AND scope_id = ?`,
			true, string(o), sc,
		)
		return wrap("mark seeded bumped", err)
	}
	_, err := s.q().Exec(
		`UPDATE memory_state SET seeded = ? WHERE owner = ? AND scope_id = ?`,
		true, string(o), sc,
	)
	return wrap("mark seeded", err)
}

// BumpRevisions atomically increments cards_rev and export_rev for (owner, scope_id)
// under LockScope and returns the updated values.
func (s *V2Store) BumpRevisions(o kernel.OwnerID, scopeID string) (cardsRev, exportRev int64, err error) {
	sc := domain.NormalizeScopeID(scopeID)
	if err := s.LockScope(o, sc); err != nil {
		return 0, 0, err
	}
	if _, err := s.q().Exec(
		`UPDATE memory_state SET cards_rev = cards_rev + 1, export_rev = export_rev + 1 WHERE owner = ? AND scope_id = ?`,
		string(o), sc,
	); err != nil {
		return 0, 0, wrap("bump revisions", err)
	}
	err = s.q().QueryRow(
		`SELECT cards_rev, export_rev FROM memory_state WHERE owner = ? AND scope_id = ?`,
		string(o), sc,
	).Scan(&cardsRev, &exportRev)
	return cardsRev, exportRev, wrap("read revisions", err)
}

// ResetScope atomically advances reset_epoch, marks seeded=true (so legacy
// files are never resurrected after a reset), bumps cards_rev and export_rev,
// clears active_run_id, baselines, backoff, memory_cards, memory_garden_state,
// and legacy tables while preserving closed and historically tainted cursor
// rows (with progress zeroed). Returns the new reset_epoch.
func (s *V2Store) ResetScope(o kernel.OwnerID, scopeID string) (int64, error) {
	sc := domain.NormalizeScopeID(scopeID)
	if err := s.LockScope(o, sc); err != nil {
		return 0, err
	}
	if _, err := s.q().Exec(`UPDATE memory_state
SET reset_epoch = reset_epoch + 1,
	seeded = ?,
	cards_rev = cards_rev + 1,
	export_rev = export_rev + 1,
	active_run_id = '',
	active_branch = '',
	active_to_seq = 0,
	last_tokens_json = '{}',
	last_generated_summaries_json = '{}',
	handed_edits_json = '{}',
	pending_publish_json = '{}',
	dispatch_deadline = NULL,
	backoff_until = NULL,
	fail_count = 0
WHERE owner = ? AND scope_id = ?`, true, string(o), sc); err != nil {
		return 0, wrap("advance reset_epoch", err)
	}
	var epoch int64
	if err := s.q().QueryRow(
		`SELECT reset_epoch FROM memory_state WHERE owner = ? AND scope_id = ?`,
		string(o), sc,
	).Scan(&epoch); err != nil {
		return 0, wrap("read reset_epoch", err)
	}
	if _, err := s.q().Exec(
		`DELETE FROM memory_cursors WHERE owner = ? AND scope_id = ? AND tainted = ? AND closed = ?`,
		string(o), sc, false, false,
	); err != nil {
		return 0, wrap("clear open cursors", err)
	}
	if _, err := s.q().Exec(
		`UPDATE memory_cursors SET inherited_up_to_seq = 0, branch_up_to_seq = 0, due_at = NULL, reset_epoch = ?
WHERE owner = ? AND scope_id = ? AND (tainted = ? OR closed = ?)`,
		epoch, string(o), sc, true, true,
	); err != nil {
		return 0, wrap("reset preserved cursors", err)
	}
	for _, stmt := range []string{
		`DELETE FROM memory_cards WHERE owner = ? AND scope_id = ?`,
		`DELETE FROM memory_garden_state WHERE owner = ? AND scope_id = ?`,
		`DELETE FROM memory_card_stats WHERE owner = ? AND scope_id = ?`,
		`DELETE FROM memory_card_read_dedup WHERE owner = ? AND scope_id = ?`,
		`DELETE FROM memory_vectors WHERE owner = ? AND scope_id = ?`,
		`DELETE FROM memory_migrated WHERE owner = ? AND scope_id = ?`,
	} {
		if _, err := s.q().Exec(stmt, string(o), sc); err != nil {
			return 0, wrap("clear scope tables", err)
		}
	}
	// Also clear legacy v1 pipeline tables for this owner.
	for _, stmt := range []string{
		`DELETE FROM memory_stage1_outputs WHERE owner = ?`,
		`DELETE FROM memory_stage1_progress WHERE owner = ?`,
		`DELETE FROM memory_consolidation_progress WHERE owner = ?`,
	} {
		if _, err := s.q().Exec(stmt, string(o)); err != nil {
			return 0, wrap("clear legacy tables", err)
		}
	}
	return epoch, nil
}

// MarkMigrated records a durable marker key in memory_migrated; returns whether
// the key was newly inserted.
func (s *V2Store) MarkMigrated(o kernel.OwnerID, scopeID, key string, at time.Time) (bool, error) {
	return s.affected("mark migrated", `INSERT INTO memory_migrated (owner, scope_id, source_key, migrated_at)
VALUES (?, ?, ?, ?) ON CONFLICT (owner, scope_id, source_key) DO NOTHING`,
		string(o), domain.NormalizeScopeID(scopeID), key, at)
}

// Migrated reports whether key is recorded in memory_migrated.
func (s *V2Store) Migrated(o kernel.OwnerID, scopeID, key string) (bool, error) {
	var one int64
	err := s.q().QueryRow(`SELECT 1 FROM memory_migrated WHERE owner = ? AND scope_id = ? AND source_key = ?`,
		string(o), domain.NormalizeScopeID(scopeID), key).Scan(&one)
	if errors.Is(err, store.ErrNotFound) {
		return false, nil
	}
	return err == nil, wrap("read migrated", err)
}

// UnmarkMigrated deletes a marker key from memory_migrated.
func (s *V2Store) UnmarkMigrated(o kernel.OwnerID, scopeID, key string) error {
	_, err := s.q().Exec(`DELETE FROM memory_migrated WHERE owner = ? AND scope_id = ? AND source_key = ?`,
		string(o), domain.NormalizeScopeID(scopeID), key)
	return wrap("unmark migrated", err)
}

// ListOpenCursors returns every non-closed branch_id tracked in memory_cursors
// for (owner, scope_id) in ascending branch_id order.
func (s *V2Store) ListOpenCursors(o kernel.OwnerID, scopeID string) ([]kernel.BranchID, error) {
	rows, err := s.q().Query(`SELECT branch_id FROM memory_cursors WHERE owner = ? AND scope_id = ? AND closed = ? ORDER BY branch_id ASC`,
		string(o), domain.NormalizeScopeID(scopeID), false)
	if err != nil {
		return nil, wrap("list open cursors", err)
	}
	defer rows.Close()
	var out []kernel.BranchID
	for rows.Next() {
		var b string
		if err := rows.Scan(&b); err != nil {
			return nil, wrap("scan open cursor", err)
		}
		out = append(out, kernel.BranchID(b))
	}
	return out, wrap("list open cursors", rows.Err())
}

// GetResetEpoch reads only memory_state.reset_epoch (0 when absent).
func (s *V2Store) GetResetEpoch(o kernel.OwnerID, scopeID string) (int64, error) {
	return s.currentEpoch(o, domain.NormalizeScopeID(scopeID))
}

func (s *V2Store) currentEpoch(o kernel.OwnerID, scopeID string) (int64, error) {
	var epoch int64
	err := s.q().QueryRow(
		`SELECT reset_epoch FROM memory_state WHERE owner = ? AND scope_id = ?`,
		string(o), scopeID,
	).Scan(&epoch)
	if errors.Is(err, store.ErrNotFound) {
		return 0, nil
	}
	return epoch, wrap("read reset_epoch", err)
}

// ListLegacyStage1Outputs reads unmerged, non-disabled legacy
// memory_stage1_outputs and the legacy source -> branch map from
// memory_threads during one-time seeding.
func (s *V2Store) ListLegacyStage1Outputs(o kernel.OwnerID) ([]domain.Stage1Output, map[string]kernel.BranchID, error) {
	rows, err := s.q().Query(`SELECT thread_id, source_updated_at, raw_memory, rollout_summary, COALESCE(rollout_slug, ''), generated_at
FROM memory_stage1_outputs
WHERE owner = ?
	AND (selected_for_phase2 = 0 OR selected_for_phase2_source_updated_at IS NULL
		OR selected_for_phase2_source_updated_at <> source_updated_at)
	AND thread_id NOT IN (SELECT source FROM memory_threads WHERE owner = ? AND mode = 'disabled')
ORDER BY source_updated_at ASC, thread_id ASC`, string(o), string(o))
	if err != nil {
		return nil, nil, wrap("list legacy stage1 outputs", err)
	}
	defer rows.Close()
	var outs []domain.Stage1Output
	for rows.Next() {
		var r domain.Stage1Output
		if err := rows.Scan(&r.ThreadID, &r.SourceUpdatedAt, &r.RawMemory, &r.Summary, &r.Slug, &r.GeneratedAt); err != nil {
			return nil, nil, wrap("scan legacy stage1 output", err)
		}
		outs = append(outs, r)
	}
	if err := rows.Err(); err != nil {
		return nil, nil, wrap("iterate legacy stage1 outputs", err)
	}
	if len(outs) == 0 {
		return nil, nil, nil
	}
	trows, err := s.q().Query(`SELECT source, branch FROM memory_threads WHERE owner = ?`, string(o))
	if err != nil {
		return nil, nil, wrap("list legacy thread map", err)
	}
	defer trows.Close()
	branchOf := map[string]kernel.BranchID{}
	for trows.Next() {
		var src, br string
		if err := trows.Scan(&src, &br); err != nil {
			return nil, nil, wrap("scan legacy thread map", err)
		}
		branchOf[src] = kernel.BranchID(br)
	}
	return outs, branchOf, wrap("iterate legacy thread map", trows.Err())
}

// ListLegacyCardStats reads legacy memory_card_stats rows during one-time
// seeding so last_used_at and created_at are preserved into memory_cards.
func (s *V2Store) ListLegacyCardStats(o kernel.OwnerID, scopeID string) (map[string]domain.CardStats, error) {
	sc := domain.NormalizeScopeID(scopeID)
	rows, err := s.q().Query(
		`SELECT rel_path, last_used_at, created_at FROM memory_card_stats WHERE owner = ? AND scope_id = ?`,
		string(o), sc,
	)
	if err != nil {
		return nil, wrap("list legacy card stats", err)
	}
	defer rows.Close()
	out := map[string]domain.CardStats{}
	for rows.Next() {
		var st domain.CardStats
		st.Owner, st.ScopeID = o, sc
		if err := rows.Scan(&st.RelPath, &st.LastUsedAt, &st.CreatedAt); err != nil {
			return nil, wrap("scan legacy card stats", err)
		}
		out[st.RelPath] = st
	}
	return out, wrap("iterate legacy card stats", rows.Err())
}

// PopLegacyGardenState reads any legacy sys:garden:* row from memory_migrated,
// removes it, and returns the decoded GardenState for one-time migration into
// memory_garden_state. Caller holds LockScope.
func (s *V2Store) PopLegacyGardenState(o kernel.OwnerID, scopeID string) (domain.GardenState, bool, error) {
	const prefix = "sys:garden:"
	sc := domain.NormalizeScopeID(scopeID)
	var rawKey string
	err := s.q().QueryRow(
		`SELECT source_key FROM memory_migrated WHERE owner = ? AND scope_id = ? AND substr(source_key, 1, ?) = ? ORDER BY source_key ASC LIMIT 1`,
		string(o), sc, len(prefix), prefix,
	).Scan(&rawKey)
	if errors.Is(err, store.ErrNotFound) {
		return domain.GardenState{}, false, nil
	}
	if err != nil {
		return domain.GardenState{}, false, wrap("read legacy garden state", err)
	}
	var st domain.GardenState
	if err := json.Unmarshal([]byte(strings.TrimPrefix(rawKey, prefix)), &st); err != nil {
		return domain.GardenState{}, false, wrap("decode legacy garden state", err)
	}
	if _, err := s.q().Exec(
		`DELETE FROM memory_migrated WHERE owner = ? AND scope_id = ? AND substr(source_key, 1, ?) = ?`,
		string(o), sc, len(prefix), prefix,
	); err != nil {
		return domain.GardenState{}, false, wrap("delete legacy garden state", err)
	}
	normalizeGardenStateUTC(&st)
	return st, true, nil
}
