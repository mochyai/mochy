package data

import (
	"encoding/json"
	"errors"
	"time"

	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/memory/domain"
	"github.com/mochyai/mochy/internal/store"
)

const legacyGardenPrefix = "sys:garden:"

// GetGardenState reads gardener scheduling metadata from memory_garden_state
// and reconciles against the single-row legacy memory_migrated sys:garden:*
// mirror using (reset_epoch, mirrored_key):
//   - If memory_garden_state has reset_epoch != resetEpoch (a rollback binary
//     ran Reset without clearing the extension table), the stale row is ignored.
//   - If memory_garden_state is absent or currentSysGardenKey != mirrored_key
//     (a rollback binary updated or cleared sys:garden:*), state hydrates from
//     currentSysGardenKey (zero GardenState when empty).
func (s *V2Store) GetGardenState(o kernel.OwnerID, scopeID string, resetEpoch int64) (domain.GardenState, error) {
	sc := domain.NormalizeScopeID(scopeID)
	var (
		st            domain.GardenState
		rowEpoch      int64
		mirroredKey   string
		activeRunID   string
		baselineRunID string
		hasRow        bool
		staleEpoch    bool
	)
	err := s.q().QueryRow(`SELECT reset_epoch, mirrored_key, last_run_at, last_digest, next_due_at, active_run_id, baseline_run_id, failed
FROM memory_garden_state WHERE owner = ? AND scope_id = ?`, string(o), sc).Scan(
		&rowEpoch, &mirroredKey, &st.LastRunAt, &st.LastDigest, &st.NextDueAt, &activeRunID, &baselineRunID, &st.Failed,
	)
	if err == nil {
		if rowEpoch == resetEpoch {
			hasRow = true
			st.ActiveRunID = kernel.RunID(activeRunID)
			st.BaselineRunID = kernel.RunID(baselineRunID)
			normalizeGardenStateUTC(&st)
		} else {
			staleEpoch = true
		}
	} else if !errors.Is(err, store.ErrNotFound) {
		return domain.GardenState{}, wrap("read garden state", err)
	}

	var curKey string
	lerr := s.q().QueryRow(
		`SELECT source_key FROM memory_migrated WHERE owner = ? AND scope_id = ? AND substr(source_key, 1, 11) = 'sys:garden:' ORDER BY migrated_at DESC, source_key DESC LIMIT 1`,
		string(o), sc,
	).Scan(&curKey)
	if lerr != nil && !errors.Is(lerr, store.ErrNotFound) {
		return domain.GardenState{}, wrap("read legacy garden state", lerr)
	}

	if staleEpoch || !hasRow || curKey != mirroredKey {
		var hydrated domain.GardenState
		valid := false
		if len(curKey) > len(legacyGardenPrefix) {
			if uerr := json.Unmarshal([]byte(curKey[len(legacyGardenPrefix):]), &hydrated); uerr == nil {
				normalizeGardenStateUTC(&hydrated)
				valid = true
			}
		}
		if s.writable {
			if !valid {
				if _, derr := s.q().Exec(`DELETE FROM memory_garden_state WHERE owner = ? AND scope_id = ?`, string(o), sc); derr != nil {
					return domain.GardenState{}, wrap("clear stale garden state", derr)
				}
			} else {
				if _, uerr := s.q().Exec(`INSERT INTO memory_garden_state
(owner, scope_id, reset_epoch, mirrored_key, last_run_at, last_digest, next_due_at, active_run_id, baseline_run_id, failed)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
ON CONFLICT (owner, scope_id) DO UPDATE SET
	reset_epoch = excluded.reset_epoch,
	mirrored_key = excluded.mirrored_key,
	last_run_at = excluded.last_run_at,
	last_digest = excluded.last_digest,
	next_due_at = excluded.next_due_at,
	active_run_id = excluded.active_run_id,
	baseline_run_id = excluded.baseline_run_id,
	failed = excluded.failed`,
					string(o), sc, resetEpoch, curKey, hydrated.LastRunAt, hydrated.LastDigest, hydrated.NextDueAt,
					string(hydrated.ActiveRunID), string(hydrated.BaselineRunID), hydrated.Failed,
				); uerr != nil {
					return domain.GardenState{}, wrap("hydrate garden state", uerr)
				}
			}
		}
		return hydrated, nil
	}
	return st, nil
}

// SaveGardenState upserts memory_garden_state with (resetEpoch, mirroredKey)
// and atomically replaces the single-row legacy sys:garden:* mirror in
// memory_migrated so rolling back to N-1 preserves the latest garden schedule
// without unbounded row growth. Passing a zero GardenState removes both rows.
func (s *V2Store) SaveGardenState(o kernel.OwnerID, scopeID string, resetEpoch int64, st domain.GardenState, now time.Time) error {
	sc := domain.NormalizeScopeID(scopeID)
	if err := s.LockScope(o, sc); err != nil {
		return err
	}
	if _, err := s.q().Exec(
		`DELETE FROM memory_migrated WHERE owner = ? AND scope_id = ? AND substr(source_key, 1, 11) = 'sys:garden:'`,
		string(o), sc,
	); err != nil {
		return wrap("clear legacy garden mirror", err)
	}
	if st.LastRunAt == nil && st.LastDigest == "" && st.NextDueAt == nil &&
		st.ActiveRunID == "" && st.BaselineRunID == "" && !st.Failed {
		_, err := s.q().Exec(`DELETE FROM memory_garden_state WHERE owner = ? AND scope_id = ?`, string(o), sc)
		return wrap("clear garden state", err)
	}
	normalizeGardenStateUTC(&st)
	encoded, err := json.Marshal(st)
	if err != nil {
		return wrap("marshal garden state mirror", err)
	}
	mirroredKey := legacyGardenPrefix + string(encoded)
	if _, err := s.q().Exec(
		`INSERT INTO memory_migrated (owner, scope_id, source_key, migrated_at) VALUES (?, ?, ?, ?)`,
		string(o), sc, mirroredKey, now.UTC(),
	); err != nil {
		return wrap("write legacy garden mirror", err)
	}
	_, err = s.q().Exec(`INSERT INTO memory_garden_state
(owner, scope_id, reset_epoch, mirrored_key, last_run_at, last_digest, next_due_at, active_run_id, baseline_run_id, failed)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
ON CONFLICT (owner, scope_id) DO UPDATE SET
	reset_epoch = excluded.reset_epoch,
	mirrored_key = excluded.mirrored_key,
	last_run_at = excluded.last_run_at,
	last_digest = excluded.last_digest,
	next_due_at = excluded.next_due_at,
	active_run_id = excluded.active_run_id,
	baseline_run_id = excluded.baseline_run_id,
	failed = excluded.failed`,
		string(o), sc, resetEpoch, mirroredKey, st.LastRunAt, st.LastDigest, st.NextDueAt,
		string(st.ActiveRunID), string(st.BaselineRunID), st.Failed,
	)
	return wrap("save garden state", err)
}

func normalizeGardenStateUTC(st *domain.GardenState) {
	if st.LastRunAt != nil {
		t := st.LastRunAt.UTC()
		st.LastRunAt = &t
	}
	if st.NextDueAt != nil {
		t := st.NextDueAt.UTC()
		st.NextDueAt = &t
	}
}
