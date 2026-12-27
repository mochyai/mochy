package data

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/memory/domain"
	"github.com/mochyai/mochy/internal/store"
)

// TouchCardUsed monotonically advances memory_card_stats.last_used_at for
// (owner, scope_id, rel_path). On insert, created_at is seeded with createdAt
// and retired columns rely on their schema defaults.
func (s *V2Store) TouchCardUsed(o kernel.OwnerID, scopeID, relPath string, usedAt, createdAt time.Time) error {
	if err := domain.ValidateRelPath(relPath); err != nil {
		return fmt.Errorf("memory: touch card used %q: %w", relPath, err)
	}
	sc := domain.NormalizeScopeID(scopeID)
	_, err := s.q().Exec(`INSERT INTO memory_card_stats
(owner, scope_id, rel_path, last_used_at, created_at)
VALUES (?, ?, ?, ?, ?)
ON CONFLICT (owner, scope_id, rel_path) DO UPDATE SET
	last_used_at = CASE
		WHEN memory_card_stats.last_used_at IS NULL OR excluded.last_used_at > memory_card_stats.last_used_at
		THEN excluded.last_used_at
		ELSE memory_card_stats.last_used_at
	END`,
		string(o), sc, relPath, usedAt, createdAt)
	return wrap("touch card last_used_at", err)
}

const statsBatchChunk = 100

// DeleteCardStatsForPaths deletes memory_card_stats rows for the specified
// rel_paths within (owner, scope_id). When olderThan is non-zero, the SQL
// predicate atomically requires created_at < olderThan AND (last_used_at IS
// NULL OR last_used_at < olderThan) so concurrent READ COMMITTED OnRead
// touches on PostgreSQL are never deleted by orphan pruning.
func (s *V2Store) DeleteCardStatsForPaths(o kernel.OwnerID, scopeID string, paths []string, olderThan time.Time) error {
	if len(paths) == 0 {
		return nil
	}
	sc := domain.NormalizeScopeID(scopeID)
	sorted := slices.Clone(paths)
	slices.Sort(sorted)
	sorted = slices.Compact(sorted)
	for i := 0; i < len(sorted); i += statsBatchChunk {
		chunk := sorted[i:min(i+statsBatchChunk, len(sorted))]
		args := make([]any, 0, len(chunk)+4)
		args = append(args, string(o), sc)
		where := `owner = ? AND scope_id = ?`
		if !olderThan.IsZero() {
			where += ` AND created_at < ? AND (last_used_at IS NULL OR last_used_at < ?)`
			args = append(args, olderThan, olderThan)
		}
		for _, p := range chunk {
			args = append(args, p)
		}
		stmt := `DELETE FROM memory_card_stats WHERE ` + where + ` AND rel_path IN (` +
			strings.Repeat("?,", len(chunk)-1) + `?)`
		if _, err := s.q().Exec(stmt, args...); err != nil {
			return wrap("delete card stats path", err)
		}
	}
	return nil
}

// ListCardStats returns all card stats rows for (owner, scope_id) ordered by rel_path.
func (s *V2Store) ListCardStats(o kernel.OwnerID, scopeID string) ([]domain.CardStats, error) {
	sc := domain.NormalizeScopeID(scopeID)
	rows, err := s.q().Query(`SELECT rel_path, last_used_at, created_at
FROM memory_card_stats WHERE owner = ? AND scope_id = ? ORDER BY rel_path ASC`,
		string(o), sc)
	if err != nil {
		return nil, wrap("list card stats", err)
	}
	defer rows.Close()
	var out []domain.CardStats
	for rows.Next() {
		st := domain.CardStats{Owner: o, ScopeID: sc}
		if err := rows.Scan(&st.RelPath, &st.LastUsedAt, &st.CreatedAt); err != nil {
			return nil, wrap("scan card stats", err)
		}
		out = append(out, st)
	}
	return out, wrap("list card stats", rows.Err())
}

// SettingsEnabled reports whether memory is currently enabled for o in
// memory_settings (default false when absent, matching domain.NewSettings).
func (s *V2Store) SettingsEnabled(_ context.Context, o kernel.OwnerID) (bool, error) {
	var enabled bool
	err := s.q().QueryRow(`SELECT enabled FROM memory_settings WHERE owner = ?`, string(o)).Scan(&enabled)
	if errors.Is(err, store.ErrNotFound) {
		return domain.NewSettings(o).Enabled(), nil
	}
	return enabled, wrap("read memory_settings enabled", err)
}
