package data

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/query"
	"github.com/mochyai/mochy/internal/usage/app"
	"github.com/mochyai/mochy/internal/usage/domain"
)

// views reads committed data, one store.DB.Read snapshot per query.
type views struct{ db store.DB }

func (v views) read(ctx context.Context, what string, fn func(q query.Q) error) error {
	err := v.db.Read(ctx, func(_ context.Context, rh store.Snapshot) error {
		q := query.Of(rh)
		return fn(q)
	})
	if err != nil {
		return fmt.Errorf("usage: read %s: %w", what, err)
	}
	return nil
}

func counterDest(c *domain.Counts, t *domain.Tokens) []any {
	return []any{&c.Open, &c.Interrupted, &c.Completed, &c.Failed, &c.Cancelled,
		&t.Input, &t.CachedInput, &t.CacheWrite, &t.Output, &t.Reasoning}
}

// Each public rollup keeps the physical tokens and counts only the last
// known outcome of a logical request. Site diagnostics retain all attempts.
const publicHours = `(SELECT owner,hour,catalog_model_id,channel_id,` + counterCols + ` FROM usage_owner_hourly
 UNION ALL SELECT owner,hour,catalog_model_id,channel_id,
 CASE WHEN status='open' THEN delta ELSE 0 END, CASE WHEN status='interrupted' THEN delta ELSE 0 END,
 CASE WHEN status='completed' THEN delta ELSE 0 END, CASE WHEN status='failed' THEN delta ELSE 0 END,
 CASE WHEN status='cancelled' THEN delta ELSE 0 END, 0,0,0,0,0 FROM usage_source_hour_counts) r`

const publicTrees = `(SELECT owner,tree_id,catalog_model_id,` + counterCols + ` FROM usage_tree
 UNION ALL SELECT owner,tree_id,catalog_model_id,` + counterCols + ` FROM usage_prior_source_attempts) r`

const publicRuns = `(SELECT owner,run_id,scope,` + counterCols + ` FROM usage_run
 UNION ALL SELECT owner,run_id,'self',` + counterCols + ` FROM usage_prior_source_attempts
 UNION ALL SELECT owner,root_run_id,'lineage',` + counterCols + ` FROM usage_prior_source_attempts) r`

func (v views) OwnerHourly(ctx context.Context, o kernel.OwnerID, from, to time.Time) ([]app.HourRow, error) {
	var out []app.HourRow
	err := v.read(ctx, "hourly stats", func(q query.Q) error {
		out = nil
		rows, err := q.Query(`SELECT hour, catalog_model_id, channel_id, `+sumCols+`
			FROM `+publicHours+` WHERE owner = ? AND hour >= ? AND hour < ?
			GROUP BY hour,catalog_model_id,channel_id ORDER BY hour, catalog_model_id, channel_id`, string(o), from, to)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var r app.HourRow
			if err := rows.Scan(append([]any{&r.Hour, &r.CatalogModelID, &r.ChannelID},
				counterDest(&r.Counts, &r.Tokens)...)...); err != nil {
				return err
			}
			out = append(out, r)
		}
		return rows.Err()
	})
	return out, err
}

func (v views) Tree(ctx context.Context, o kernel.OwnerID, t kernel.TreeID) ([]app.TreeRow, error) {
	var out []app.TreeRow
	err := v.read(ctx, "tree usage", func(q query.Q) error {
		out = nil
		rows, err := q.Query(`SELECT catalog_model_id, `+sumCols+`
			FROM `+publicTrees+` WHERE owner = ? AND tree_id = ? GROUP BY catalog_model_id ORDER BY catalog_model_id`, string(o), string(t))
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var r app.TreeRow
			if err := rows.Scan(append([]any{&r.CatalogModelID}, counterDest(&r.Counts, &r.Tokens)...)...); err != nil {
				return err
			}
			out = append(out, r)
		}
		return rows.Err()
	})
	return out, err
}

func (v views) Run(ctx context.Context, o kernel.OwnerID, r kernel.RunID, s domain.Scope) (app.RunTotals, error) {
	var t app.RunTotals
	err := v.read(ctx, "run usage", func(q query.Q) error {
		t = app.RunTotals{}
		err := q.QueryRow(`SELECT `+sumCols+` FROM `+publicRuns+` WHERE owner = ? AND run_id = ? AND scope = ?`,
			string(o), string(r), string(s)).Scan(counterDest(&t.Counts, &t.Tokens)...)
		if errors.Is(err, store.ErrNotFound) {
			return nil
		}
		return err
	})
	return t, err
}

func (v views) HasRun(ctx context.Context, o kernel.OwnerID, r kernel.RunID) (bool, error) {
	var n int64
	err := v.read(ctx, "run known", func(q query.Q) error {
		n = 0
		return q.QueryRow(`SELECT COUNT(*) FROM usage_run WHERE owner = ? AND run_id = ? AND scope = 'self'`,
			string(o), string(r)).Scan(&n)
	})
	return n > 0, err
}

func (v views) RunRequests(ctx context.Context, o kernel.OwnerID, r kernel.RunID, purpose string) (domain.Counts, error) {
	var c domain.Counts
	err := v.read(ctx, "run requests", func(q query.Q) error {
		c = domain.Counts{}
		return q.QueryRow(`SELECT
 COALESCE(SUM(CASE WHEN status='open' THEN 1 ELSE 0 END),0), COALESCE(SUM(CASE WHEN status='interrupted' THEN 1 ELSE 0 END),0),
 COALESCE(SUM(CASE WHEN status='completed' THEN 1 ELSE 0 END),0), COALESCE(SUM(CASE WHEN status='failed' THEN 1 ELSE 0 END),0),
 COALESCE(SUM(CASE WHEN status='cancelled' THEN 1 ELSE 0 END),0)
 FROM usage_records WHERE owner = ? AND run_id = ? AND purpose = ?`, string(o), string(r), purpose).
			Scan(&c.Open, &c.Interrupted, &c.Completed, &c.Failed, &c.Cancelled)
	})
	return c, err
}

// SiteHourly reads across owners, for the admin's site summary only.
func (v views) SiteHourly(ctx context.Context, from, to time.Time) ([]app.SiteRow, error) {
	var out []app.SiteRow
	err := v.read(ctx, "site stats", func(q query.Q) error {
		out = nil
		rows, err := q.Query(`SELECT owner, catalog_model_id, `+sumCols+`
			FROM usage_owner_hourly r WHERE hour >= ? AND hour < ?
			GROUP BY owner, catalog_model_id ORDER BY owner, catalog_model_id`, from, to)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var r app.SiteRow
			if err := rows.Scan(append([]any{&r.Owner, &r.CatalogModelID}, counterDest(&r.Counts, &r.Tokens)...)...); err != nil {
				return err
			}
			out = append(out, r)
		}
		return rows.Err()
	})
	return out, err
}

// subtreeSQL walks the Self rows from the run down along parent_run_id.
// UNION (not UNION ALL) visits each run once.
const subtreeSQL = `WITH RECURSIVE sub(run_id) AS (
		SELECT CAST(? AS TEXT)
		UNION
		SELECT r.run_id FROM usage_run r JOIN sub ON r.parent_run_id = sub.run_id
		WHERE r.owner = ? AND r.scope = 'self'
	)
	SELECT ` + sumCols + ` FROM ` + publicRuns + ` WHERE r.owner = ? AND r.scope = 'self' AND r.run_id IN (SELECT run_id FROM sub)`

const sumCols = `CAST(COALESCE(SUM(r.n_open), 0) AS BIGINT), CAST(COALESCE(SUM(r.n_interrupted), 0) AS BIGINT),
	CAST(COALESCE(SUM(r.n_completed), 0) AS BIGINT), CAST(COALESCE(SUM(r.n_failed), 0) AS BIGINT),
	CAST(COALESCE(SUM(r.n_cancelled), 0) AS BIGINT), CAST(COALESCE(SUM(r.input), 0) AS BIGINT),
	CAST(COALESCE(SUM(r.cached_input), 0) AS BIGINT), CAST(COALESCE(SUM(r.cache_write), 0) AS BIGINT),
	CAST(COALESCE(SUM(r.output), 0) AS BIGINT), CAST(COALESCE(SUM(r.reasoning), 0) AS BIGINT)`

func (v views) Subtree(ctx context.Context, o kernel.OwnerID, r kernel.RunID) (app.RunTotals, error) {
	var t app.RunTotals
	err := v.read(ctx, "subtree usage", func(q query.Q) error {
		t = app.RunTotals{}
		return q.QueryRow(subtreeSQL, string(r), string(o), string(o)).Scan(counterDest(&t.Counts, &t.Tokens)...)
	})
	return t, err
}

// Requests pages in (started_at, request_id) order (descending when f.Desc
// is set) on the (owner, started_at, request_id) index; it reads one row
// past limit to learn whether another page follows.
func (v views) Requests(ctx context.Context, o kernel.OwnerID, f app.Filter, c app.Cursor, limit int) ([]app.RequestRow, app.Cursor, error) {
	where := `owner = ? AND started_at >= ? AND started_at < ?`
	args := []any{string(o), f.From, f.To}
	for _, opt := range []struct{ col, v string }{
		{"purpose", f.Purpose}, {"tree_id", string(f.TreeID)}, {"run_id", string(f.RunID)}, {"channel_id", f.ChannelID},
	} {
		if opt.v != "" {
			where += ` AND ` + opt.col + ` = ?`
			args = append(args, opt.v)
		}
	}
	pageOrder := `started_at,request_id`
	outerOrder := `head_time,head_id,source_attempt`
	if f.Desc {
		pageOrder = `started_at DESC, request_id DESC`
		// Keep source_attempt ascending so folding applies physical attempts 1..N in chronological order.
		outerOrder = `head_time DESC, head_id DESC, source_attempt ASC`
	}
	if c != (app.Cursor{}) {
		if f.Desc {
			where += ` AND (started_at < ? OR (started_at = ? AND request_id < ?))`
		} else {
			where += ` AND (started_at > ? OR (started_at = ? AND request_id > ?))`
		}
		args = append(args, c.StartedAt, c.StartedAt, string(c.RequestID))
	}
	args = append(args, int64(limit+1))
	var out []app.RequestRow
	err := v.read(ctx, "requests", func(q query.Q) error {
		out = nil
		rows, err := q.Query(`WITH page AS (
 SELECT request_id AS head_id, logical_id AS group_id, started_at AS head_time, owner AS head_owner FROM usage_records h
 WHERE `+where+` AND (logical_id='' OR NOT EXISTS (SELECT 1 FROM usage_records prior
 WHERE prior.logical_id<>'' AND prior.owner=h.owner AND prior.logical_id=h.logical_id AND prior.source_attempt<h.source_attempt))
 ORDER BY `+pageOrder+` LIMIT ?)
 SELECT `+recordCols+`, head_id FROM page JOIN usage_records r ON
 (r.request_id=head_id OR (r.logical_id<>'' AND group_id<>'' AND r.owner=head_owner AND r.logical_id=group_id))
 ORDER BY `+outerOrder, args...)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var head string
			rec, err := scanRecord(rows, &head)
			if err != nil {
				return err
			}
			row := rec.Snapshot()
			row.Attribution.LogicalID, row.Attribution.SourceID, row.Attribution.SourceModel = "", "", ""
			row.Attribution.SourceAttempt = 0
			if len(out) > 0 && string(out[len(out)-1].ID) == head {
				prev := &out[len(out)-1]
				prev.Status, prev.EndedAt = row.Status, row.EndedAt
				prev.Late = prev.Late || row.Late
				prev.Usage.Known = prev.Usage.Known || row.Usage.Known
				prev.Usage.Input += row.Usage.Input
				prev.Usage.CachedInput += row.Usage.CachedInput
				prev.Usage.CacheWrite += row.Usage.CacheWrite
				prev.Usage.Output += row.Usage.Output
				prev.Usage.Reasoning += row.Usage.Reasoning
				prev.Usage.Searches += row.Usage.Searches
				prev.CostMicro += row.CostMicro
			} else {
				out = append(out, row)
			}
		}
		return rows.Err()
	})
	if err != nil || len(out) <= limit {
		return out, app.Cursor{}, err
	}
	out = out[:limit]
	last := out[limit-1]
	return out, app.Cursor{StartedAt: last.StartedAt, RequestID: last.ID}, nil
}

func (v views) PositiveCreditedChannels(ctx context.Context, sn store.Snapshot, o kernel.OwnerID) ([]string, error) {
	scan := func(q query.Q) ([]string, error) {
		rows, err := q.Query(`SELECT b.channel_id
			FROM usage_balances b
			WHERE b.owner = ?
			  AND b.balance > 0
			  AND EXISTS (
			    SELECT 1 FROM usage_credits c
			    WHERE c.owner = b.owner AND c.channel_id = b.channel_id
			  )
			ORDER BY b.channel_id`, string(o))
		if err != nil {
			return nil, err
		}
		defer rows.Close()
		var out []string
		for rows.Next() {
			var ch string
			if err := rows.Scan(&ch); err != nil {
				return nil, err
			}
			out = append(out, ch)
		}
		return out, rows.Err()
	}
	if sn != nil {
		out, err := scan(query.Of(sn))
		if err != nil {
			return nil, fmt.Errorf("usage: read positive credited channels: %w", err)
		}
		return out, nil
	}
	var out []string
	err := v.read(ctx, "positive credited channels", func(q query.Q) error {
		var err error
		out, err = scan(q)
		return err
	})
	return out, err
}
