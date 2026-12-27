package data

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/mochyai/mochy/internal/execution/app"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/query"
)

// purgeRepo implements app.PurgeStore on the execution tables.
type purgeRepo struct{ u *unit }

var _ app.PurgeStore = purgeRepo{}

func (u *unit) Purges() app.PurgeStore { return purgeRepo{u} }

// logTables are the rows a purged execution loses: its stream log.
var logTables = []string{"execution_stream", "execution_stream_heads"}

// PurgeStreams starts from the heads tables, which purging keeps small,
// rather than from every execution ever ended (old execution_commit.go
// purge joined execution_events the same way).
func (r purgeRepo) PurgeStreams(_ context.Context, endedBefore time.Time, limit int) (int, error) {
	cs, err := r.candidates(endedBefore, limit)
	if err != nil {
		return 0, err
	}
	var keys []any
	for _, c := range cs {
		ok, err := r.forget(kernel.ExecID(c.id), c.fence)
		if err != nil {
			return 0, err
		}
		if ok {
			keys = append(keys, c.id)
		}
	}
	if len(keys) == 0 {
		return 0, nil
	}
	in := "(?" + strings.Repeat(", ?", len(keys)-1) + ")"
	for _, t := range logTables {
		if _, err := query.Of(r.u.tx).Exec(`DELETE FROM `+t+` WHERE key IN `+in, keys...); err != nil {
			return 0, err
		}
	}
	return len(keys), nil
}

type candidate struct{ id, fence string }

func (r purgeRepo) candidates(endedBefore time.Time, limit int) ([]candidate, error) {
	rows, err := query.Of(r.u.tx).Query(`SELECT x.id, x.fence_key FROM execution_executions x
		WHERE x.id IN (SELECT key FROM execution_stream_heads)
		AND x.state IN ('ended', 'delivered') AND x.ended_at <= ?
		ORDER BY x.ended_at LIMIT ?`, endedBefore, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var cs []candidate
	for rows.Next() {
		var c candidate
		if err := rows.Scan(&c.id, &c.fence); err != nil {
			return nil, err
		}
		cs = append(cs, c)
	}
	return cs, rows.Err()
}

// forget drops an exec-key execution's lease row (D-int-30): the key is
// never acquired again once the execution ended. A lease still held keeps
// the execution for a later round. A WriterKey is conversation's to forget.
func (r purgeRepo) forget(id kernel.ExecID, fence string) (bool, error) {
	if fence != kernel.ExecFenceKey(id) {
		return true, nil
	}
	err := r.u.s.db.Leases().Forget(r.u.tx, fence)
	if errors.Is(err, store.ErrLeaseHeld) {
		return false, nil
	}
	return err == nil, err
}

func (r purgeRepo) PurgeStops(_ context.Context, age time.Duration, limit int) (int, error) {
	e := r.u.s.db.Engine()
	cutoff := query.Pick(e, "now() - ? * interval '1 microsecond'", dbNow(e)+" - ?")
	res, err := query.Of(r.u.tx).Exec(`DELETE FROM execution_early_stops WHERE (owner, exec_id) IN (
		SELECT owner, exec_id FROM execution_early_stops WHERE created_at <= `+cutoff+` LIMIT ?)`, age.Microseconds(), limit)
	if err != nil {
		return 0, err
	}
	n, err := res.RowsAffected()
	return int(n), err
}

// dbNow is the DB clock in the column type of each engine: timestamptz on
// PG, Unix microseconds on SQLite (the store's time encoding).
func dbNow(e store.Engine) string {
	return query.Pick(e, "now()", "CAST(unixepoch('subsec') * 1000000 AS INTEGER)")
}

// PurgeBranches deletes by branch through execution_executions_branch;
// any exec-key lease rows are forgotten first (preserving store_leases ->
// execution_* lock order), then dependent rows go keyed by the executions' ids.
func (r purgeRepo) PurgeBranches(_ context.Context, bs []kernel.BranchID) (int, error) {
	in := "(?" + strings.Repeat(", ?", len(bs)-1) + ")"
	args := make([]any, len(bs))
	for i, b := range bs {
		args[i] = string(b)
	}
	q := query.Of(r.u.tx)
	rows, err := q.Query(`SELECT id, fence_key FROM execution_executions WHERE branch IN `+in+` ORDER BY fence_key, id`, args...)
	if err != nil {
		return 0, err
	}
	var cs []candidate
	for rows.Next() {
		var c candidate
		if err := rows.Scan(&c.id, &c.fence); err != nil {
			rows.Close()
			return 0, err
		}
		cs = append(cs, c)
	}
	if err := rows.Close(); err != nil {
		return 0, err
	}
	if err := rows.Err(); err != nil {
		return 0, err
	}
	for _, c := range cs {
		if _, err := r.forget(kernel.ExecID(c.id), c.fence); err != nil {
			return 0, err
		}
	}
	ids := `SELECT id FROM execution_executions WHERE branch IN ` + in
	for _, s := range []string{
		`DELETE FROM execution_stream WHERE key IN (` + ids + `)`,
		`DELETE FROM execution_stream_heads WHERE key IN (` + ids + `)`,
		`DELETE FROM execution_early_stops WHERE exec_id IN (` + ids + `)`,
		`DELETE FROM execution_runs WHERE id IN (` + ids + `)`,
	} {
		if _, err := q.Exec(s, args...); err != nil {
			return 0, err
		}
	}
	res, err := q.Exec(`DELETE FROM execution_executions WHERE branch IN `+in, args...)
	if err != nil {
		return 0, err
	}
	n, err := res.RowsAffected()
	return int(n), err
}
