package data

import (
	"errors"
	"fmt"

	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/memory/app"
	"github.com/mochyai/mochy/internal/memory/domain"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/query"
)

// state implements app.StateRepo inside one Tx for Release 1 rollback
// compatibility and legacy migration reads.
type state struct {
	tx     store.Tx
	engine store.Engine
}

var _ app.StateRepo = state{}

func (r state) q() query.Q { return query.Of(r.tx) }

func wrap(what string, err error) error {
	if err == nil {
		return nil
	}
	return fmt.Errorf("memory: %s: %w", what, err)
}

// LockUser seeds and locks the owner's legacy progress row.
func (r state) LockUser(o kernel.OwnerID) error {
	if _, err := r.q().Exec(`INSERT INTO memory_consolidation_progress (owner) VALUES (?) ON CONFLICT DO NOTHING`, string(o)); err != nil {
		return wrap("seed progress", err)
	}
	var one int64
	err := r.q().QueryRow(`SELECT 1 FROM memory_consolidation_progress WHERE owner = ?`+query.Pick(r.engine, " FOR UPDATE", ""), string(o)).Scan(&one)
	return wrap("lock owner", err)
}

func (r state) MaxThreadCount(o kernel.OwnerID) (int, error) {
	var v int64
	err := r.q().QueryRow(`SELECT max_thread_count FROM memory_consolidation_progress WHERE owner = ?`, string(o)).Scan(&v)
	if errors.Is(err, store.ErrNotFound) {
		return 0, nil
	}
	return int(v), wrap("read max_thread_count", err)
}

// Clear clears legacy pipeline state alongside V2Store.ResetScope for rollback parity.
func (r state) Clear(o kernel.OwnerID) error {
	for _, q := range []string{
		`UPDATE memory_consolidation_progress SET max_thread_count = 0, phase2_not_before = 0, baseline = NULL, epoch = epoch + 1 WHERE owner = ?`,
		`DELETE FROM memory_stage1_outputs WHERE owner = ?`,
		`DELETE FROM memory_stage1_progress WHERE owner = ?`,
	} {
		if _, err := r.q().Exec(q, string(o)); err != nil {
			return wrap("clear state", err)
		}
	}
	return nil
}

// ListLegacyOutputs lists the legacy stage-1 outputs the last consolidation
// has not taken in (never selected, or selected at an older version of the
// session), leaving out sessions the previous release marked disabled.
func (r state) ListLegacyOutputs(o kernel.OwnerID) ([]domain.Stage1Output, error) {
	rows, err := r.q().Query(`SELECT thread_id, source_updated_at, raw_memory, rollout_summary, rollout_slug, generated_at
FROM memory_stage1_outputs
WHERE owner = ?
	AND (selected_for_phase2 = 0 OR selected_for_phase2_source_updated_at IS NULL
		OR selected_for_phase2_source_updated_at <> source_updated_at)
	AND thread_id NOT IN (SELECT source FROM memory_threads WHERE owner = ? AND mode = ?)
ORDER BY source_updated_at ASC, thread_id ASC`, string(o), string(o), app.ModeDisabled)
	if err != nil {
		return nil, wrap("list legacy outputs", err)
	}
	defer rows.Close()
	var out []domain.Stage1Output
	for rows.Next() {
		var (
			item domain.Stage1Output
			slug *string
		)
		if err := rows.Scan(&item.ThreadID, &item.SourceUpdatedAt, &item.RawMemory, &item.Summary, &slug, &item.GeneratedAt); err != nil {
			return nil, wrap("scan legacy output", err)
		}
		if slug != nil {
			item.Slug = *slug
		}
		out = append(out, item)
	}
	return out, wrap("list legacy outputs", rows.Err())
}
