package data

import (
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

// V2Store provides transactional access to the Memory v2 lightweight state
// tables (memory_state, memory_cursors, memory_card_stats, memory_card_read_dedup)
// inside one store.Tx. All per-(owner, scope_id) state transitions serialize on
// memory_state via LockScope so PostgreSQL READ COMMITTED transactions never
// race on min(due_at), active_run_id, or reset_epoch.
type V2Store struct {
	h        store.Snapshot
	engine   store.Engine
	writable bool
}

// NewV2Store binds a V2Store to tx on engine.
func NewV2Store(tx store.Tx, engine store.Engine) *V2Store {
	return &V2Store{h: tx, engine: engine, writable: true}
}

// NewV2ReadStore binds a read-only V2Store to sn on engine.
func NewV2ReadStore(sn store.Snapshot, engine store.Engine) *V2Store {
	return &V2Store{h: sn, engine: engine, writable: false}
}

func (s *V2Store) q() query.Q { return query.Of(s.h) }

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
		activeRun     string
		activeBranch  string
		tokensJSON    string
		summariesJSON string
		handedJSON    string
		pendingJSON   string
	)
	err := s.q().QueryRow(`SELECT enabled_at, reset_epoch, active_run_id, active_branch, active_to_seq,
	last_tokens_json, last_generated_summaries_json, handed_edits_json, pending_publish_json,
	backoff_until, fail_count, last_run_at
FROM memory_state WHERE owner = ? AND scope_id = ?`, string(o), sc).Scan(
		&st.EnabledAt, &st.ResetEpoch, &activeRun, &activeBranch, &st.Active.ToSeq,
		&tokensJSON, &summariesJSON, &handedJSON, &pendingJSON,
		&st.BackoffUntil, &st.FailCount, &st.LastRunAt,
	)
	if errors.Is(err, store.ErrNotFound) {
		return st, false, nil
	}
	if err != nil {
		return domain.MemoryState{}, false, wrap("read memory state", err)
	}
	st.ActiveRunID = kernel.RunID(activeRun)
	st.Active.Branch = kernel.BranchID(activeBranch)
	if tokensJSON != "" && tokensJSON != "{}" {
		st.LastTokens = map[string]string{}
		if err := json.Unmarshal([]byte(tokensJSON), &st.LastTokens); err != nil {
			return domain.MemoryState{}, false, wrap("decode last_tokens_json", err)
		}
	}
	if summariesJSON != "" && summariesJSON != "{}" {
		st.LastGeneratedSummaries = map[string]string{}
		if err := json.Unmarshal([]byte(summariesJSON), &st.LastGeneratedSummaries); err != nil {
			return domain.MemoryState{}, false, wrap("decode last_generated_summaries_json", err)
		}
	}
	if handedJSON != "" && handedJSON != "{}" {
		st.HandedEdits = map[string]domain.HandedEdit{}
		if err := json.Unmarshal([]byte(handedJSON), &st.HandedEdits); err != nil {
			return domain.MemoryState{}, false, wrap("decode handed_edits_json", err)
		}
	}
	if pendingJSON != "" && pendingJSON != "{}" {
		st.PendingPublish = map[string]domain.PendingSummaryPublish{}
		if err := json.Unmarshal([]byte(pendingJSON), &st.PendingPublish); err != nil {
			return domain.MemoryState{}, false, wrap("decode pending_publish_json", err)
		}
	}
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

// TryAcquireActiveRun atomically claims active_run_id = runID with target and
// handed manual summary edits when no librarian run is active and reset_epoch
// matches expectedEpoch. Returns acquired=false without error when another run
// holds the slot or the epoch moved.
func (s *V2Store) TryAcquireActiveRun(o kernel.OwnerID, scopeID string, runID kernel.RunID, target domain.ActiveTarget, handed map[string]domain.HandedEdit, expectedEpoch int64) (bool, error) {
	if runID == "" {
		return false, fmt.Errorf("memory: acquire active run: empty run id")
	}
	sc := domain.NormalizeScopeID(scopeID)
	if err := s.LockScope(o, sc); err != nil {
		return false, err
	}
	// Preserve existing idle Adopted markers for paths not re-handed in this pass,
	// and carry Adopted forward when handing a follow-up edit over an adopted base.
	merged := map[string]domain.HandedEdit{}
	var curHandedJSON string
	if err := s.q().QueryRow(`SELECT handed_edits_json FROM memory_state WHERE owner = ? AND scope_id = ?`, string(o), sc).Scan(&curHandedJSON); err != nil {
		return false, wrap("read handed_edits_json", err)
	}
	if curHandedJSON != "" && curHandedJSON != "{}" {
		var existing map[string]domain.HandedEdit
		if err := json.Unmarshal([]byte(curHandedJSON), &existing); err != nil {
			return false, wrap("decode handed_edits_json", err)
		}
		for p, h := range existing {
			if h.RunID == "" && h.EffectiveAdoptedToken() != "" {
				merged[p] = h
			}
		}
	}
	for p, h := range handed {
		if err := domain.ValidateRelPath(p); err != nil {
			return false, fmt.Errorf("memory: handed edit path %q: %w", p, err)
		}
		h.Adopted = false
		h.AdoptedToken = ""
		if prev, ok := merged[p]; ok && prev.IsAdopted(h.BaseToken) {
			h.AdoptedToken = h.BaseToken
		}
		h.RunID = runID
		merged[p] = h
	}
	handedJSON := "{}"
	if len(merged) > 0 {
		b, err := json.Marshal(merged)
		if err != nil {
			return false, wrap("encode handed_edits_json", err)
		}
		handedJSON = string(b)
	}
	return s.affected("acquire active run", `UPDATE memory_state
SET active_run_id = ?, active_branch = ?, active_to_seq = ?, handed_edits_json = ?, dispatch_deadline = NULL
WHERE owner = ? AND scope_id = ? AND active_run_id = '' AND reset_epoch = ?`,
		string(runID), string(target.Branch), int64(target.ToSeq), handedJSON, string(o), sc, expectedEpoch)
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

// ReleaseActiveRun clears active_run_id, dispatch_deadline, and handed edits
// owned by runID (restoring any previously Adopted baseline marker) when
// active_run_id still matches runID, and updates last_run_at.
func (s *V2Store) ReleaseActiveRun(o kernel.OwnerID, scopeID string, runID kernel.RunID, at time.Time) (bool, error) {
	sc := domain.NormalizeScopeID(scopeID)
	var curHandedJSON string
	err := s.q().QueryRow(`SELECT handed_edits_json FROM memory_state WHERE owner = ? AND scope_id = ? AND active_run_id = ?`+query.Pick(s.engine, " FOR UPDATE", ""),
		string(o), sc, string(runID)).Scan(&curHandedJSON)
	if errors.Is(err, store.ErrNotFound) {
		return false, nil
	}
	if err != nil {
		return false, wrap("read handed edits on release", err)
	}
	keepJSON := "{}"
	if curHandedJSON != "" && curHandedJSON != "{}" {
		var existing map[string]domain.HandedEdit
		if err := json.Unmarshal([]byte(curHandedJSON), &existing); err != nil {
			return false, wrap("decode handed edits on release", err)
		}
		for p, h := range existing {
			if h.RunID != runID {
				continue
			}
			if adoptedTok := h.EffectiveAdoptedToken(); adoptedTok != "" {
				existing[p] = domain.HandedEdit{
					BaseToken:     adoptedTok,
					ObservedToken: adoptedTok,
					Adopted:       true,
					AdoptedToken:  adoptedTok,
				}
			} else {
				delete(existing, p)
			}
		}
		if len(existing) > 0 {
			b, err := json.Marshal(existing)
			if err != nil {
				return false, wrap("encode handed edits on release", err)
			}
			keepJSON = string(b)
		}
	}
	return s.affected("release active run", `UPDATE memory_state
SET active_run_id = '', active_branch = '', active_to_seq = 0,
	handed_edits_json = ?, dispatch_deadline = NULL, last_run_at = ?
WHERE owner = ? AND scope_id = ? AND active_run_id = ?`,
		keepJSON, at, string(o), sc, string(runID))
}

// SaveSummaryState atomically updates the non-nil JSON maps in patch under a
// single reset_epoch CAS (callers already hold LockScope). Every map key must
// be a valid relative path.
func (s *V2Store) SaveSummaryState(o kernel.OwnerID, scopeID string, expectedEpoch int64, patch domain.SummaryStatePatch) error {
	var (
		sets []string
		args []any
	)
	if patch.Tokens != nil {
		raw, err := marshalPathMap("last_tokens_json", patch.Tokens)
		if err != nil {
			return err
		}
		sets = append(sets, "last_tokens_json = ?")
		args = append(args, raw)
	}
	if patch.Summaries != nil {
		raw, err := marshalPathMap("last_generated_summaries_json", patch.Summaries)
		if err != nil {
			return err
		}
		sets = append(sets, "last_generated_summaries_json = ?")
		args = append(args, raw)
	}
	if patch.Pending != nil {
		raw, err := marshalPathMap("pending_publish_json", patch.Pending)
		if err != nil {
			return err
		}
		sets = append(sets, "pending_publish_json = ?")
		args = append(args, raw)
	}
	if patch.Handed != nil {
		raw, err := marshalPathMap("handed_edits_json", patch.Handed)
		if err != nil {
			return err
		}
		sets = append(sets, "handed_edits_json = ?")
		args = append(args, raw)
	}
	if len(sets) == 0 {
		return nil
	}
	sc := domain.NormalizeScopeID(scopeID)
	if expectedEpoch == 0 {
		if _, err := s.q().Exec(
			`INSERT INTO memory_state (owner, scope_id) VALUES (?, ?) ON CONFLICT (owner, scope_id) DO NOTHING`,
			string(o), sc,
		); err != nil {
			return wrap("seed memory state", err)
		}
	}
	args = append(args, string(o), sc, expectedEpoch)
	res, err := s.q().Exec(
		`UPDATE memory_state SET `+strings.Join(sets, ", ")+` WHERE owner = ? AND scope_id = ? AND reset_epoch = ?`,
		args...,
	)
	if err != nil {
		return wrap("save summary state", err)
	}
	if err := query.ExpectOne(res); err != nil {
		if errors.Is(err, store.ErrVersionConflict) {
			return domain.ErrEpochMismatch
		}
		return wrap("save summary state rows", err)
	}
	return nil
}

func marshalPathMap[V any](col string, m map[string]V) (string, error) {
	for p := range m {
		if err := domain.ValidateRelPath(p); err != nil {
			return "", fmt.Errorf("memory: %s path %q: %w", col, p, err)
		}
	}
	b, err := json.Marshal(m)
	if err != nil {
		return "", wrap("encode "+col, err)
	}
	return string(b), nil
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

// ResetScope atomically advances reset_epoch, clears active_run_id, baselines,
// and backoff state, wipes card stats, read dedup entries, vectors, and
// non-tainted cursors for (owner, scope_id), and resets progress on
// historically tainted cursors while preserving tainted=true so N-1 rollback
// remains lossless. Returns the new reset_epoch.
func (s *V2Store) ResetScope(o kernel.OwnerID, scopeID string) (int64, error) {
	sc := domain.NormalizeScopeID(scopeID)
	if err := s.LockScope(o, sc); err != nil {
		return 0, err
	}
	if _, err := s.q().Exec(`UPDATE memory_state
SET reset_epoch = reset_epoch + 1,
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
WHERE owner = ? AND scope_id = ?`, string(o), sc); err != nil {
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
		`DELETE FROM memory_cursors WHERE owner = ? AND scope_id = ? AND tainted = ?`,
		string(o), sc, false,
	); err != nil {
		return 0, wrap("clear untainted cursors", err)
	}
	if _, err := s.q().Exec(
		`UPDATE memory_cursors SET inherited_up_to_seq = 0, branch_up_to_seq = 0, due_at = NULL, reset_epoch = ?
WHERE owner = ? AND scope_id = ? AND tainted = ?`,
		epoch, string(o), sc, true,
	); err != nil {
		return 0, wrap("reset tainted cursors", err)
	}
	if _, err := s.q().Exec(
		`UPDATE memory_consolidation_progress SET max_thread_count = 0, phase2_not_before = 0, baseline = NULL, epoch = epoch + 1 WHERE owner = ?`,
		string(o),
	); err != nil {
		return 0, wrap("reset legacy progress", err)
	}
	if _, err := s.q().Exec(`DELETE FROM memory_stage1_outputs WHERE owner = ?`, string(o)); err != nil {
		return 0, wrap("clear stage1 outputs", err)
	}
	if _, err := s.q().Exec(`DELETE FROM memory_stage1_progress WHERE owner = ?`, string(o)); err != nil {
		return 0, wrap("clear stage1 progress", err)
	}
	for _, stmt := range []string{
		`DELETE FROM memory_card_stats WHERE owner = ? AND scope_id = ?`,
		`DELETE FROM memory_card_read_dedup WHERE owner = ? AND scope_id = ?`,
		`DELETE FROM memory_vectors WHERE owner = ? AND scope_id = ?`,
		`DELETE FROM memory_migrated WHERE owner = ? AND scope_id = ?`,
		`DELETE FROM memory_garden_state WHERE owner = ? AND scope_id = ?`,
		`DELETE FROM memory_summary_publish_state WHERE owner = ? AND scope_id = ?`,
		`DELETE FROM memory_epoch_anchors WHERE owner = ? AND scope_id = ?`,
	} {
		if _, err := s.q().Exec(stmt, string(o), sc); err != nil {
			return 0, wrap("clear v2 scope tables", err)
		}
	}
	return epoch, nil
}

// MarkMigrated records that the legacy item key became a card; it reports
// whether key was new, so a caller migrates each item once.
func (s *V2Store) MarkMigrated(o kernel.OwnerID, scopeID, key string, at time.Time) (bool, error) {
	return s.affected("mark migrated", `INSERT INTO memory_migrated (owner, scope_id, source_key, migrated_at)
VALUES (?, ?, ?, ?) ON CONFLICT (owner, scope_id, source_key) DO NOTHING`,
		string(o), domain.NormalizeScopeID(scopeID), key, at)
}

// Migrated reports whether the legacy item key was already migrated.
func (s *V2Store) Migrated(o kernel.OwnerID, scopeID, key string) (bool, error) {
	var one int64
	err := s.q().QueryRow(`SELECT 1 FROM memory_migrated WHERE owner = ? AND scope_id = ? AND source_key = ?`,
		string(o), domain.NormalizeScopeID(scopeID), key).Scan(&one)
	if errors.Is(err, store.ErrNotFound) {
		return false, nil
	}
	return err == nil, wrap("read migrated", err)
}

// UnmarkMigrated deletes a migration marker key from memory_migrated.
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

// GetResetEpoch reads only memory_state.reset_epoch (0 when absent) without
// loading or decoding JSON summary/edit columns.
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
