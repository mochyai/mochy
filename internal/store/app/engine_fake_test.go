package app

import (
	"context"
	"errors"
	"maps"
	"sync"

	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/query"
)

var errSQL = errors.New("fake: sql error")

// fakeEngine is an in-memory key-value engine. Statements: "PUT" (k, v),
// "FAIL" (an SQL error), anything else is a no-op; QueryRow "GET" (k).
type fakeEngine struct {
	mu        sync.Mutex
	kind      store.Engine
	kv        map[string]string
	commitErr error
	// faults fail the next COMMITs in order; see commitFault.
	faults []commitFault
	// mark is called at every Begin and discard at a COMMIT that did not
	// apply, so the repo fakes undo that Tx's writes.
	mark, discard func()
	beginErr      error
	beginReadErr  error
	sqlErr        error
	commits       int
	rollbacks     int
	sqls          []string
	lastBegin     context.Context
	beginReads    int
}

func newFakeEngine(kind store.Engine) *fakeEngine {
	return &fakeEngine{kind: kind, kv: map[string]string{}}
}

// commitFault fails one COMMIT with err. apply says whether the writes
// landed anyway (an unknown outcome that committed); then runs after.
type commitFault struct {
	err   error
	apply bool
	then  func()
}

func (e *fakeEngine) Begin(ctx context.Context) (EngineTx, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.beginErr != nil {
		return nil, e.beginErr
	}
	e.lastBegin = ctx
	if e.mark != nil {
		e.mark()
	}
	return &fakeTx{e: e, ctx: ctx, writes: map[string]string{}}, nil
}

func (e *fakeEngine) BeginRead(ctx context.Context) (EngineTx, error) {
	e.mu.Lock()
	e.beginReads++
	err := e.beginReadErr
	e.mu.Unlock()
	if err != nil {
		return nil, err
	}
	return &fakeTx{e: e, ctx: ctx, writes: map[string]string{}}, nil
}

func (e *fakeEngine) failErr() error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.sqlErr != nil {
		return e.sqlErr
	}
	return errSQL
}

func (e *fakeEngine) Engine() store.Engine { return e.kind }
func (e *fakeEngine) Close() error         { return nil }

func (e *fakeEngine) get(k string) (string, bool) {
	e.mu.Lock()
	defer e.mu.Unlock()
	v, ok := e.kv[k]
	return v, ok
}

type fakeTx struct {
	e      *fakeEngine
	ctx    context.Context
	writes map[string]string
}

type fakeResult int64

func (r fakeResult) RowsAffected() (int64, error) { return int64(r), nil }

func (t *fakeTx) Exec(sql string, args ...any) (query.Result, error) {
	if err := t.ctx.Err(); err != nil {
		return nil, err
	}
	t.e.mu.Lock()
	t.e.sqls = append(t.e.sqls, sql)
	t.e.mu.Unlock()
	switch sql {
	case "FAIL":
		return nil, t.e.failErr()
	case "PUT":
		t.writes[args[0].(string)] = args[1].(string)
	}
	return fakeResult(1), nil
}

func (t *fakeTx) Engine() store.Engine { return t.e.Engine() }

func (t *fakeTx) Query(sql string, _ ...any) (query.Rows, error) {
	if sql == "FAIL" {
		return nil, t.e.failErr()
	}
	return &fakeRows{err: map[bool]error{true: t.e.failErr()}[sql == "ROWSFAIL"]}, nil
}

func (t *fakeTx) QueryRow(sql string, args ...any) query.Row {
	k := args[0].(string)
	if v, ok := t.writes[k]; ok {
		return fakeRow{v: v}
	}
	if v, ok := t.e.get(k); ok {
		return fakeRow{v: v}
	}
	return fakeRow{err: store.ErrNotFound}
}

func (t *fakeTx) Commit() error {
	t.e.mu.Lock()
	defer t.e.mu.Unlock()
	if len(t.e.faults) > 0 {
		f := t.e.faults[0]
		t.e.faults = t.e.faults[1:]
		if f.apply {
			maps.Copy(t.e.kv, t.writes)
		} else if t.e.discard != nil {
			t.e.discard()
		}
		if f.then != nil {
			f.then()
		}
		return f.err
	}
	if t.e.commitErr != nil {
		return t.e.commitErr
	}
	t.e.commits++
	maps.Copy(t.e.kv, t.writes)
	return nil
}

func (t *fakeTx) Rollback() error {
	t.e.mu.Lock()
	defer t.e.mu.Unlock()
	t.e.rollbacks++
	return nil
}

type fakeRows struct{ err error }

func (r *fakeRows) Next() bool        { return false }
func (r *fakeRows) Scan(...any) error { return nil }
func (r *fakeRows) Err() error        { return r.err }
func (r *fakeRows) Close() error      { return nil }

type fakeRow struct {
	v   string
	err error
}

func (r fakeRow) Scan(dest ...any) error {
	if r.err != nil {
		return r.err
	}
	*dest[0].(*string) = r.v
	return nil
}
