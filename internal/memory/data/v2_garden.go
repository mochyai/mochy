package data

import (
	"errors"

	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/memory/domain"
	"github.com/mochyai/mochy/internal/store"
)

// GetGardenState reads the structured gardener scheduling metadata row from
// memory_garden_state for (owner, scope_id), returning the zero GardenState
// when absent.
func (s *V2Store) GetGardenState(o kernel.OwnerID, scopeID string) (domain.GardenState, error) {
	sc := domain.NormalizeScopeID(scopeID)
	var (
		st            domain.GardenState
		activeRunID   string
		baselineRunID string
	)
	err := s.q().QueryRow(`SELECT last_run_at, last_digest, next_due_at, active_run_id, baseline_run_id, failed
FROM memory_garden_state WHERE owner = ? AND scope_id = ?`, string(o), sc).Scan(
		&st.LastRunAt, &st.LastDigest, &st.NextDueAt, &activeRunID, &baselineRunID, &st.Failed,
	)
	if errors.Is(err, store.ErrNotFound) {
		return domain.GardenState{}, nil
	}
	if err != nil {
		return domain.GardenState{}, wrap("read garden state", err)
	}
	st.ActiveRunID = kernel.RunID(activeRunID)
	st.BaselineRunID = kernel.RunID(baselineRunID)
	normalizeGardenStateUTC(&st)
	return st, nil
}

// SaveGardenState upserts the structured gardener scheduling metadata row in
// memory_garden_state for (owner, scope_id). Passing a zero GardenState removes
// any stored row. Acquires LockScope so concurrent updates serialize cleanly.
func (s *V2Store) SaveGardenState(o kernel.OwnerID, scopeID string, st domain.GardenState) error {
	sc := domain.NormalizeScopeID(scopeID)
	if err := s.LockScope(o, sc); err != nil {
		return err
	}
	if st.LastRunAt == nil && st.LastDigest == "" && st.NextDueAt == nil &&
		st.ActiveRunID == "" && st.BaselineRunID == "" && !st.Failed {
		_, err := s.q().Exec(`DELETE FROM memory_garden_state WHERE owner = ? AND scope_id = ?`, string(o), sc)
		return wrap("clear garden state", err)
	}
	normalizeGardenStateUTC(&st)
	_, err := s.q().Exec(`INSERT INTO memory_garden_state
(owner, scope_id, last_run_at, last_digest, next_due_at, active_run_id, baseline_run_id, failed)
VALUES (?, ?, ?, ?, ?, ?, ?, ?)
ON CONFLICT (owner, scope_id) DO UPDATE SET
	last_run_at = excluded.last_run_at,
	last_digest = excluded.last_digest,
	next_due_at = excluded.next_due_at,
	active_run_id = excluded.active_run_id,
	baseline_run_id = excluded.baseline_run_id,
	failed = excluded.failed`,
		string(o), sc, st.LastRunAt, st.LastDigest, st.NextDueAt,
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
