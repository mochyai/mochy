package data

import (
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/memory/domain"
	"github.com/mochyai/mochy/internal/store"
)

// gardenStateKeyPrefix namespaces per-scope gardener scheduling metadata inside
// memory_migrated so it persists without schema changes and clears on ResetScope.
// Queries match with substr(source_key, 1, len) = prefix rather than LIKE (ASCII
// case-insensitive on SQLite) or >=/< ranges (broken under glibc en_US.UTF-8
// collation on PostgreSQL where punctuation is ignored at the primary level).
const gardenStateKeyPrefix = "sys:garden:"

// GetGardenState reads the gardener scheduling metadata stored for
// (owner, scope_id), returning the zero GardenState when absent.
func (s *V2Store) GetGardenState(o kernel.OwnerID, scopeID string) (domain.GardenState, error) {
	sc := domain.NormalizeScopeID(scopeID)
	var rawKey string
	err := s.q().QueryRow(
		`SELECT source_key FROM memory_migrated WHERE owner = ? AND scope_id = ? AND substr(source_key, 1, ?) = ? ORDER BY source_key ASC LIMIT 1`,
		string(o), sc, len(gardenStateKeyPrefix), gardenStateKeyPrefix,
	).Scan(&rawKey)
	if errors.Is(err, store.ErrNotFound) {
		return domain.GardenState{}, nil
	}
	if err != nil {
		return domain.GardenState{}, wrap("read garden state", err)
	}
	var st domain.GardenState
	if err := json.Unmarshal([]byte(strings.TrimPrefix(rawKey, gardenStateKeyPrefix)), &st); err != nil {
		return domain.GardenState{}, wrap("decode garden state", err)
	}
	normalizeGardenStateUTC(&st)
	return st, nil
}

// SaveGardenState replaces the gardener scheduling metadata row for
// (owner, scope_id). Passing a zero GardenState removes any stored row.
//
// Acquires LockScope on (owner, scope_id) in the same transaction so the
// DELETE + INSERT pair on memory_migrated (where the JSON payload is part of
// primary key source_key) is serialized under PostgreSQL READ COMMITTED.
func (s *V2Store) SaveGardenState(o kernel.OwnerID, scopeID string, st domain.GardenState) error {
	sc := domain.NormalizeScopeID(scopeID)
	if err := s.LockScope(o, sc); err != nil {
		return err
	}
	if _, err := s.q().Exec(
		`DELETE FROM memory_migrated WHERE owner = ? AND scope_id = ? AND substr(source_key, 1, ?) = ?`,
		string(o), sc, len(gardenStateKeyPrefix), gardenStateKeyPrefix,
	); err != nil {
		return wrap("clear garden state", err)
	}
	if st.LastRunAt == nil && st.LastDigest == "" && st.NextDueAt == nil &&
		st.ActiveRunID == "" && st.BaselineRunID == "" && !st.Failed {
		return nil
	}
	normalizeGardenStateUTC(&st)
	b, err := json.Marshal(st)
	if err != nil {
		return wrap("encode garden state", err)
	}
	key := gardenStateKeyPrefix + string(b)
	at := time.Unix(0, 0).UTC()
	if st.LastRunAt != nil {
		at = *st.LastRunAt
	} else if st.NextDueAt != nil {
		at = *st.NextDueAt
	}
	if _, err := s.q().Exec(
		`INSERT INTO memory_migrated (owner, scope_id, source_key, migrated_at) VALUES (?, ?, ?, ?)`,
		string(o), sc, key, at,
	); err != nil {
		return wrap("save garden state", err)
	}
	return nil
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
