// Package data holds the portable side of both store providers: the
// app.EngineTx adapter over database/sql, the four repositories written
// once in portable SQL, and the store's own migrations. Engine differences
// come only through query.Pick and the Dialect a provider passes in.
package data

import (
	"context"
	stdsql "database/sql"
	"errors"
	"sync"

	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/app"
	"github.com/mochyai/mochy/internal/store/query"
)

// Dialect is what a provider adds to the shared adapter: its engine and
// the classification of its driver's errors.
type Dialect struct {
	Engine store.Engine
	// Classify maps a statement error: retryable failures wrap
	// store.ErrRetryable, others pass through.
	Classify func(err error) error
	// ClassifyCommit maps a COMMIT error: a lost connection wraps
	// store.ErrCommitUnknown.
	ClassifyCommit func(err error) error
}

func (d Dialect) classify(err error) error {
	if err == nil {
		return nil
	}
	return d.Classify(err)
}

// BeginTx opens a database/sql transaction bound to ctx and wraps it as an
// app.EngineTx.
func BeginTx(ctx context.Context, db *stdsql.DB, opts *stdsql.TxOptions, d Dialect) (app.EngineTx, error) {
	t, err := db.BeginTx(ctx, opts)
	if err != nil {
		return nil, d.classify(err)
	}
	return &engineTx{tx: t, ctx: ctx, d: d}, nil
}

type engineTx struct {
	tx  *stdsql.Tx
	ctx context.Context
	d   Dialect
}

func (t *engineTx) prepare(query string, args []any) (string, []any, error) {
	conv, err := convertArgs(t.d.Engine, args)
	if err != nil {
		return "", nil, err
	}
	if len(args) > 0 && t.d.Engine == store.EnginePG {
		query = rebindPG(query)
	}
	return query, conv, nil
}

func (t *engineTx) Engine() store.Engine { return t.d.Engine }

func (t *engineTx) Exec(query string, args ...any) (query.Result, error) {
	q, conv, err := t.prepare(query, args)
	if err != nil {
		return nil, err
	}
	r, err := t.tx.ExecContext(t.ctx, q, conv...)
	if err != nil {
		return nil, t.d.classify(err)
	}
	return r, nil
}

func (t *engineTx) Query(query string, args ...any) (query.Rows, error) {
	q, conv, err := t.prepare(query, args)
	if err != nil {
		return nil, err
	}
	rs, err := t.tx.QueryContext(t.ctx, q, conv...)
	if err != nil {
		return nil, t.d.classify(err)
	}
	return &rows{rs: rs, d: t.d}, nil
}

func (t *engineTx) QueryRow(query string, args ...any) query.Row {
	q, conv, err := t.prepare(query, args)
	if err != nil {
		return errRow{err}
	}
	return row{r: t.tx.QueryRowContext(t.ctx, q, conv...), d: t.d}
}

func (t *engineTx) Commit() error {
	if err := t.tx.Commit(); err != nil {
		return t.d.ClassifyCommit(err)
	}
	return nil
}

// Rollback of a Tx database/sql already ended (ctx cancelled) is a no-op.
func (t *engineTx) Rollback() error {
	if err := t.tx.Rollback(); err != nil && !errors.Is(err, stdsql.ErrTxDone) {
		return err
	}
	return nil
}

type rows struct {
	rs   *stdsql.Rows
	d    Dialect
	once sync.Once
	cerr error
}

func (r *rows) Next() bool { return r.rs.Next() }
func (r *rows) Err() error { return r.d.classify(r.rs.Err()) }
func (r *rows) Scan(dest ...any) error {
	return r.d.classify(r.rs.Scan(wrapDest(dest)...))
}

func (r *rows) Close() error {
	r.once.Do(func() { r.cerr = r.rs.Close() })
	return r.cerr
}

type row struct {
	r *stdsql.Row
	d Dialect
}

func (r row) Scan(dest ...any) error {
	err := r.r.Scan(wrapDest(dest)...)
	if errors.Is(err, stdsql.ErrNoRows) {
		return store.ErrNotFound
	}
	return r.d.classify(err)
}

type errRow struct{ err error }

func (r errRow) Scan(...any) error { return r.err }
