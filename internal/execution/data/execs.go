package data

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/mochyai/mochy/internal/execution/app"
	"github.com/mochyai/mochy/internal/execution/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/runevent"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/query"
	workdomain "github.com/mochyai/mochy/internal/work/domain"
)

const execCols = `id, kind, parent, root, owner, branch, root_run, fence_key, work_item, delivery, state,
	cancel_reason, outcome_status, failure_kind, outcome_reason, result_inline, result_ref, ended_at, route,
	cancel_requested_at, read_offset, read_exit, reader`

// readCols are what scanExec reads: execCols and started_at, which Create
// takes from the DB clock.
const readCols = execCols + `, started_at, tool, call_id`

// mutableCols are rewritten by Save; Placement, kind and lineage never are.
var mutableCols = []string{"work_item", "delivery", "state", "cancel_reason", "outcome_status",
	"failure_kind", "outcome_reason", "result_inline", "result_ref", "ended_at", "route",
	"cancel_requested_at", "read_offset", "read_exit", "reader"}

type scanner interface{ Scan(...any) error }

func nullText(s string) any {
	if s == "" {
		return nil
	}
	return s
}

func nullTime(t time.Time) any {
	if t.IsZero() {
		return nil
	}
	return t.UTC()
}

func mutableArgs(s domain.Snapshot) []any {
	return []any{nullText(string(s.Work)), string(s.Delivery), string(s.State), string(s.CancelReason),
		string(s.Outcome.Status), string(s.Outcome.FailureKind), s.Outcome.Reason,
		kernel.SanitizeJSON(s.Result.Inline), s.Result.Ref, nullTime(s.EndedAt), string(s.Route),
		nullTime(s.CancelRequestedAt), s.Read.Offset, boolInt(s.Read.Exit), string(s.Read.Reader)}
}

func boolInt(b bool) int64 {
	if b {
		return 1
	}
	return 0
}

func scanExec(r scanner, extra ...any) (*domain.Execution, error) {
	var (
		s                        domain.Snapshot
		parent, work             *string
		kind, owner, branch, run string
		delivery, state, reason  string
		status, failure, route   string
		reader                   string
		readExit                 int64
		endedAt, cancelAt        *time.Time
	)
	dest := []any{&s.ID, &kind, &parent, &s.Root, &owner, &branch, &run, &s.FenceKey, &work, &delivery, &state,
		&reason, &status, &failure, &s.Outcome.Reason, &s.Result.Inline, &s.Result.Ref, &endedAt, &route,
		&cancelAt, &s.Read.Offset, &readExit, &reader, &s.StartedAt, &s.Label.Tool, &s.Label.Call}
	if err := r.Scan(append(dest, extra...)...); err != nil {
		return nil, mapErr(err)
	}
	s.Kind, s.Delivery, s.State = domain.Kind(kind), domain.Delivery(delivery), domain.State(state)
	s.Placement = domain.Placement{Owner: kernel.OwnerID(owner), Branch: kernel.BranchID(branch), RootRun: kernel.RunID(run)}
	s.CancelReason, s.Route = domain.CancelReason(reason), domain.Route(route)
	s.Outcome.Status, s.Outcome.FailureKind = domain.Status(status), runevent.FailureKind(failure)
	if parent != nil {
		s.Parent = kernel.ExecID(*parent)
	}
	if work != nil {
		s.Work = workdomain.ItemID(*work)
	}
	if endedAt != nil {
		s.EndedAt = endedAt.UTC()
	}
	if cancelAt != nil {
		s.CancelRequestedAt = cancelAt.UTC()
	}
	s.Read.Exit, s.Read.Reader = readExit != 0, kernel.ExecID(reader)
	s.StartedAt = s.StartedAt.UTC()
	return domain.Restore(s)
}

type execRepo struct{ u *unit }

func (r execRepo) Get(_ context.Context, id kernel.ExecID) (*domain.Execution, app.Version, error) {
	return r.one(`WHERE id = ?`, string(id))
}

func (r execRepo) Lock(_ context.Context, id kernel.ExecID) (*domain.Execution, app.Version, error) {
	return r.one(`WHERE id = ?`+query.Pick(r.u.s.db.Engine(), " FOR UPDATE", ""), string(id))
}

func (r execRepo) ByWorkItem(_ context.Context, item workdomain.ItemID) (*domain.Execution, app.Version, error) {
	return r.one(`WHERE work_item = ?`, string(item))
}

func (r execRepo) one(where string, args ...any) (*domain.Execution, app.Version, error) {
	var v int64
	e, err := scanExec(query.Of(r.u.tx).QueryRow(`SELECT `+readCols+`, version FROM execution_executions `+where, args...), &v)
	return e, app.Version(v), err
}

func (r execRepo) Create(_ context.Context, e *domain.Execution, _ domain.ExecutionStarted) error {
	s := e.Snapshot()
	args := append([]any{string(s.ID), string(s.Kind), nullText(string(s.Parent)), string(s.Root),
		string(s.Placement.Owner), string(s.Placement.Branch), string(s.Placement.RootRun), s.FenceKey},
		mutableArgs(s)...)
	args = append(args, s.Label.Tool, s.Label.Call)
	var startedAt time.Time
	err := query.Of(r.u.tx).QueryRow(`INSERT INTO execution_executions (`+execCols+`, tool, call_id, version, started_at)
		VALUES (?`+strings.Repeat(", ?", len(args)-1)+`, 1, `+dbNow(r.u.s.db.Engine())+`)
		ON CONFLICT DO NOTHING RETURNING started_at`, args...).Scan(&startedAt)
	if errors.Is(err, store.ErrNotFound) {
		return app.ErrExists
	}
	if err != nil {
		return err
	}
	e.SetStartedAt(startedAt.UTC())
	return r.u.hint(app.ExecTopic(s.ID))
}

func (r execRepo) Save(_ context.Context, e *domain.Execution, ifVersion app.Version, evs ...domain.Event) error {
	s := e.Snapshot()
	set := ""
	for i, c := range mutableCols {
		if i > 0 {
			set += ", "
		}
		set += c + " = ?"
	}
	args := append(mutableArgs(s), string(s.ID), int64(ifVersion))
	res, err := query.Of(r.u.tx).Exec(`UPDATE execution_executions SET `+set+`, version = version + 1
		WHERE id = ? AND version = ?`, args...)
	if err != nil {
		return err
	}
	if err := mapErr(query.ExpectOne(res)); err != nil {
		return err
	}
	for _, ev := range evs {
		if _, ok := ev.(domain.CancelRequested); ok {
			if err := r.u.s.db.Hints().Publish(r.u.tx, app.StopTopic, []byte(s.ID)); err != nil {
				return err
			}
		}
	}
	return r.u.hint(app.ExecTopic(s.ID))
}

func (r execRepo) SetHandle(_ context.Context, id kernel.ExecID, h []byte) error {
	res, err := query.Of(r.u.tx).Exec(`UPDATE execution_executions SET handle = ? WHERE id = ?`, h, string(id))
	if err != nil {
		return err
	}
	if query.ExpectOne(res) != nil {
		return app.ErrNotFound
	}
	return nil
}

func (r execRepo) Settlement(_ context.Context, id kernel.ExecID) (app.Settlement, error) {
	var handle []byte
	e, err := scanExec(query.Of(r.u.tx).QueryRow(`SELECT `+readCols+`, handle FROM execution_executions WHERE id = ?`, string(id)), &handle)
	if err != nil {
		return app.Settlement{}, err
	}
	st := app.Settlement{
		Result: e.Result(), Delivery: e.Delivery(),
		Delivered: e.State() == domain.StateDelivered, Handle: handle,
	}
	if e.IsEnded() {
		st.Ended = &domain.ExecutionEnded{
			ExecID: id, Parent: e.Parent(), Root: e.Root(),
			Outcome: e.Outcome(), Delivery: e.Delivery(), EndedAt: e.EndedAt(),
		}
	}
	return st, nil
}

func (r execRepo) Children(_ context.Context, parent kernel.ExecID) ([]*domain.Execution, error) {
	return r.many(`SELECT `+readCols+` FROM execution_executions WHERE parent = ? ORDER BY id`, string(parent))
}

// Descendants walks the parent edges below root, root excluded.
func (r execRepo) Descendants(_ context.Context, root kernel.ExecID) ([]domain.EdgeRow, error) {
	es, err := r.many(`WITH RECURSIVE d(id) AS (
			SELECT id FROM execution_executions WHERE parent = ?
			UNION SELECT x.id FROM execution_executions x JOIN d ON x.parent = d.id)
		SELECT `+readCols+` FROM execution_executions WHERE id IN (SELECT id FROM d) ORDER BY id`, string(root))
	if err != nil {
		return nil, err
	}
	rows := make([]domain.EdgeRow, len(es))
	for i, e := range es {
		rows[i] = e.Edge()
	}
	return rows, nil
}

func (r execRepo) many(sql string, args ...any) ([]*domain.Execution, error) {
	rows, err := query.Of(r.u.tx).Query(sql, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*domain.Execution
	for rows.Next() {
		e, err := scanExec(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

// Stopping reads the stopping ones of ids by primary key, in one query.
func (r execRepo) Stopping(_ context.Context, ids []kernel.ExecID) (map[kernel.ExecID]domain.CancelReason, error) {
	out := map[kernel.ExecID]domain.CancelReason{}
	if len(ids) == 0 {
		return out, nil
	}
	args := make([]any, 0, len(ids)+1)
	args = append(args, string(domain.StateStopping))
	for _, id := range ids {
		args = append(args, string(id))
	}
	rs, err := query.Of(r.u.tx).Query(`SELECT id, cancel_reason FROM execution_executions
		WHERE state = ? AND id IN (?`+strings.Repeat(", ?", len(ids)-1)+`)`, args...)
	if err != nil {
		return nil, err
	}
	defer rs.Close()
	for rs.Next() {
		var id, reason string
		if err := rs.Scan(&id, &reason); err != nil {
			return nil, err
		}
		out[kernel.ExecID(id)] = domain.CancelReason(reason)
	}
	return out, rs.Err()
}

func (r execRepo) ByIDs(_ context.Context, ids []kernel.ExecID) ([]*domain.Execution, error) {
	return byIDsQuery(query.Of(r.u.tx), ids)
}

func byIDsQuery(q query.Q, ids []kernel.ExecID) ([]*domain.Execution, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	args := make([]any, len(ids))
	for i, id := range ids {
		args[i] = string(id)
	}
	rows, err := q.Query(`SELECT `+readCols+` FROM execution_executions WHERE id IN (?`+strings.Repeat(", ?", len(ids)-1)+`) ORDER BY id`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*domain.Execution
	for rows.Next() {
		e, err := scanExec(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

func (r execRepo) LiveQuestions(_ context.Context) ([]kernel.ExecID, error) {
	rows, err := query.Of(r.u.tx).Query(`SELECT id FROM execution_executions
		WHERE kind = 'question' AND state IN ('live', 'stopping') ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []kernel.ExecID
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out = append(out, kernel.ExecID(id))
	}
	return out, rows.Err()
}
