package data

import (
	"context"
	"errors"
	"fmt"

	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/query"
	"github.com/mochyai/mochy/internal/usage/app"
	"github.com/mochyai/mochy/internal/usage/domain"
)

// recordCols is the column order of recordArgs and scanRecord.
const recordCols = `request_id, owner, tree_id, branch_id, run_id, root_run_id, parent_run_id,
	lease_key, lease_gen, purpose, catalog_model_id, channel_id, upstream_model, thinking_level,
	price_input, price_cached, price_cache_write, price_output, price_search, price_tiers,
	started_at, status, known, input, cached_input, cache_write, output, reasoning, searches, late, ended_at, logical_id, source_id, source_model, source_attempt, balance_id`

type records struct{ q query.Q }

func (r records) Get(_ context.Context, id domain.RequestID) (*domain.UsageRecord, int64, error) {
	row := r.q.QueryRow(`SELECT `+recordCols+`, version FROM usage_records WHERE request_id = ?`, string(id))
	var ver int64
	rec, err := scanRecord(row, &ver)
	if errors.Is(err, store.ErrNotFound) {
		return nil, 0, nil
	}
	if err != nil {
		return nil, 0, fmt.Errorf("usage: get record %s: %w", id, err)
	}
	return rec, ver, nil
}

func (r records) Insert(_ context.Context, rec *domain.UsageRecord) error {
	args, err := recordArgs(rec.Snapshot())
	if err != nil {
		return err
	}
	res, err := r.q.Exec(`INSERT INTO usage_records (`+recordCols+`, version)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 1)
		ON CONFLICT (request_id) DO NOTHING`, args...)
	if err != nil {
		return fmt.Errorf("usage: insert record %s: %w", rec.ID(), err)
	}
	if err := query.ExpectOne(res); errors.Is(err, store.ErrVersionConflict) {
		return fmt.Errorf("%w: %s", app.ErrExists, rec.ID())
	} else if err != nil {
		return err
	}
	return nil
}

// Save writes only the fields that change after Begin; Attribution and
// StartedAt are immutable.
func (r records) Save(_ context.Context, rec *domain.UsageRecord, expectedVersion int64) error {
	s := rec.Snapshot()
	u := s.Usage
	res, err := r.q.Exec(`UPDATE usage_records SET status = ?, known = ?, input = ?, cached_input = ?,
		cache_write = ?, output = ?, reasoning = ?, searches = ?, late = ?, ended_at = ?, version = version + 1
		WHERE request_id = ? AND version = ?`,
		string(s.Status), u.Known, u.Input, u.CachedInput, u.CacheWrite, u.Output, u.Reasoning, u.Searches,
		s.Late, nullTime(s.EndedAt), string(s.ID), expectedVersion)
	if err != nil {
		return fmt.Errorf("usage: save record %s: %w", s.ID, err)
	}
	return query.ExpectOne(res)
}

func (r records) OpenByAttempt(_ context.Context, a domain.AttemptID) ([]app.Versioned, error) {
	ref, ok := a.Lease()
	if !ok {
		return nil, fmt.Errorf("%w: attempt id %q", domain.ErrInvalidAttribution, a)
	}
	rows, err := r.q.Query(`SELECT `+recordCols+`, version FROM usage_records
		WHERE lease_key = ? AND lease_gen = ? AND status = 'open' ORDER BY request_id`, ref.Key, ref.Gen)
	if err != nil {
		return nil, fmt.Errorf("usage: open records of %s: %w", a, err)
	}
	defer rows.Close()
	var out []app.Versioned
	for rows.Next() {
		var ver int64
		rec, err := scanRecord(rows, &ver)
		if err != nil {
			return nil, fmt.Errorf("usage: open records of %s: %w", a, err)
		}
		out = append(out, app.Versioned{Record: rec, Version: ver})
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("usage: open records of %s: %w", a, err)
	}
	return out, nil
}
