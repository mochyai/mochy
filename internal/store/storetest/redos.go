package storetest

import (
	"context"
	"errors"
	"sync/atomic"

	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/app"
	"github.com/mochyai/mochy/internal/store/query"
)

// Redos counts the write Txs that failed retryably, the failures InTx
// redoes while its redo budget lasts, by cause. A race test opens its stores over it and asserts the
// counts at the end, instead of reading pg_stat_database.deadlocks: that
// view is flushed lazily by each backend, so a deadlock during the race
// may not be in it yet, and it counts the whole database rather than the
// test's own stores.
//
//	var r storetest.Redos
//	matrix.Run(t, migs, func(t *testing.T, db store.DB) {
//		raceEndAgainstDelete(t, db) // two goroutines, many rounds
//		if c := r.Counts(); c.Deadlock != 0 {
//			t.Fatalf("redone after deadlocks: %+v", c)
//		}
//	}, matrix.Wrap(r.Wrap))
//
// It counts one failure per engine Tx: the first statement, row or COMMIT
// error that wraps store.ErrRetryable while the Tx's ctx is still live,
// or a BEGIN that fails so. A failure under an ended ctx (the Tx deadline
// or the caller's cancel) is not redone and not counted. Read Txs are not
// counted. Opened inside a CommitFault (matrix.Wrap(r.Wrap) before
// matrix.Fault(f)), it does not see the injected faults.
type Redos struct {
	deadlock, serialization, busy, other atomic.Int64
}

// RedoCounts is a snapshot of Redos by cause.
type RedoCounts struct {
	// Deadlock is PG's deadlock_detected (40P01).
	Deadlock int64
	// Serialization is PG's serialization_failure (40001).
	Serialization int64
	// Busy is SQLite's BUSY or LOCKED: another connection held the write
	// lock past busy_timeout.
	Busy int64
	// Other is every other retryable failure: PG lock_not_available
	// (55P03) and query_canceled (57014), an SQLite interrupt, or a
	// retryable error carrying no driver code (an injected one).
	Other int64
}

// Total is the sum of every cause.
func (c RedoCounts) Total() int64 { return c.Deadlock + c.Serialization + c.Busy + c.Other }

// Counts returns the counts so far.
func (r *Redos) Counts() RedoCounts {
	return RedoCounts{r.deadlock.Load(), r.serialization.Load(), r.busy.Load(), r.other.Load()}
}

// Wrap is the engine wrapper, for matrix.Wrap or a provider's OpenWrapped.
func (r *Redos) Wrap(e app.Engine) app.Engine { return redoEngine{e, r} }

// count adds err to its cause when it is a retryable failure under a live
// ctx, and reports whether it did.
func (r *Redos) count(ctx context.Context, err error) bool {
	if err == nil || ctx.Err() != nil || !errors.Is(err, store.ErrRetryable) {
		return false
	}
	switch causeOf(err) {
	case "40P01":
		r.deadlock.Add(1)
	case "40001":
		r.serialization.Add(1)
	case "busy":
		r.busy.Add(1)
	default:
		r.other.Add(1)
	}
	return true
}

// SQLite primary result codes.
const (
	sqliteBusy   = 5
	sqliteLocked = 6
)

// causeOf names err's driver cause without importing a driver: a PG
// SQLSTATE, "busy" for SQLite BUSY or LOCKED, else "".
func causeOf(err error) string {
	var pe interface{ SQLState() string }
	if errors.As(err, &pe) {
		return pe.SQLState()
	}
	var se interface{ Code() int }
	if errors.As(err, &se) {
		if c := se.Code() & 0xff; c == sqliteBusy || c == sqliteLocked {
			return "busy"
		}
	}
	return ""
}

type redoEngine struct {
	inner app.Engine
	r     *Redos
}

func (e redoEngine) BeginRead(ctx context.Context) (app.EngineTx, error) {
	return e.inner.BeginRead(ctx)
}
func (e redoEngine) Engine() store.Engine { return e.inner.Engine() }
func (e redoEngine) Close() error         { return e.inner.Close() }

func (e redoEngine) Begin(ctx context.Context) (app.EngineTx, error) {
	tx, err := e.inner.Begin(ctx)
	if err != nil {
		e.r.count(ctx, err)
		return nil, err
	}
	return &redoTx{inner: tx, ctx: ctx, r: e.r}, nil
}

// redoTx counts the first retryable failure of one engine Tx: the store
// aborts the Tx on it, so later errors repeat the same failure.
type redoTx struct {
	inner   app.EngineTx
	ctx     context.Context
	r       *Redos
	counted bool
}

func (t *redoTx) note(err error) error {
	if err != nil && !t.counted {
		t.counted = t.r.count(t.ctx, err)
	}
	return err
}

func (t *redoTx) Engine() store.Engine { return t.inner.Engine() }

func (t *redoTx) Exec(sql string, args ...any) (query.Result, error) {
	r, err := t.inner.Exec(sql, args...)
	return r, t.note(err)
}

func (t *redoTx) Query(sql string, args ...any) (query.Rows, error) {
	rs, err := t.inner.Query(sql, args...)
	if err != nil {
		return nil, t.note(err)
	}
	return redoRows{rs, t}, nil
}

func (t *redoTx) QueryRow(sql string, args ...any) query.Row {
	return redoRow{t.inner.QueryRow(sql, args...), t}
}

func (t *redoTx) Commit() error   { return t.note(t.inner.Commit()) }
func (t *redoTx) Rollback() error { return t.inner.Rollback() }

type redoRows struct {
	query.Rows
	t *redoTx
}

func (r redoRows) Scan(dest ...any) error { return r.t.note(r.Rows.Scan(dest...)) }
func (r redoRows) Err() error             { return r.t.note(r.Rows.Err()) }

type redoRow struct {
	query.Row
	t *redoTx
}

func (r redoRow) Scan(dest ...any) error { return r.t.note(r.Row.Scan(dest...)) }
