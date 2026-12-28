package storetest

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/app"
	"github.com/mochyai/mochy/internal/store/query"
)

// pgErr and sqliteErr stand in for the drivers' error types, which carry
// the cause the way Redos reads it.
type pgErr string

func (e pgErr) Error() string    { return "pg " + string(e) }
func (e pgErr) SQLState() string { return string(e) }

type sqliteErr int

func (e sqliteErr) Error() string { return fmt.Sprint("sqlite ", int(e)) }
func (e sqliteErr) Code() int     { return int(e) }

func retryable(cause error) error { return fmt.Errorf("%w: %w", store.ErrRetryable, cause) }

// fakeEngine's Txs fail every statement, row and COMMIT with err; begin,
// when set, fails BEGIN.
type fakeEngine struct{ err, begin error }

func (fakeEngine) BeginRead(context.Context) (app.EngineTx, error) { return nil, errors.ErrUnsupported }
func (fakeEngine) Engine() store.Engine                            { return store.EnginePG }
func (fakeEngine) Close() error                                    { return nil }

func (e fakeEngine) Begin(context.Context) (app.EngineTx, error) {
	if e.begin != nil {
		return nil, e.begin
	}
	return fakeTx{e.err}, nil
}

type fakeTx struct{ err error }

func (t fakeTx) Engine() store.Engine                      { return store.EnginePG }
func (t fakeTx) Exec(string, ...any) (query.Result, error) { return nil, t.err }
func (t fakeTx) Query(string, ...any) (query.Rows, error)  { return fakeRows(t), nil }
func (t fakeTx) QueryRow(string, ...any) query.Row         { return fakeRows(t) }
func (t fakeTx) Commit() error                             { return t.err }
func (t fakeTx) Rollback() error                           { return nil }

type fakeRows fakeTx

func (r fakeRows) Next() bool        { return false }
func (r fakeRows) Scan(...any) error { return r.err }
func (r fakeRows) Err() error        { return r.err }
func (r fakeRows) Close() error      { return nil }

// TestRedosCountsOnePerTxByCause: a Tx counts once however many of its
// statements, rows and COMMIT repeat the failure, under the cause its
// driver error names; a failure that is not retryable, or comes under an
// ended ctx, is not counted; a failed BEGIN counts.
func TestRedosCountsOnePerTxByCause(t *testing.T) {
	cancelled, cancel := context.WithCancel(t.Context())
	cancel()
	for _, tt := range []struct {
		name  string
		ctx   context.Context
		err   error
		begin error
		want  RedoCounts
	}{
		{name: "deadlock", err: retryable(pgErr("40P01")), want: RedoCounts{Deadlock: 1}},
		{name: "serialization", err: retryable(pgErr("40001")), want: RedoCounts{Serialization: 1}},
		{name: "lock timeout", err: retryable(pgErr("55P03")), want: RedoCounts{Other: 1}},
		{name: "sqlite busy", err: retryable(sqliteErr(5)), want: RedoCounts{Busy: 1}},
		{name: "sqlite locked, extended code", err: retryable(sqliteErr(6 | 1<<8)), want: RedoCounts{Busy: 1}},
		{name: "no driver code", err: retryable(errors.New("injected")), want: RedoCounts{Other: 1}},
		{name: "busy at BEGIN", begin: retryable(sqliteErr(5)), want: RedoCounts{Busy: 1}},
		{name: "not retryable", err: pgErr("23505")},
		{name: "ended ctx", ctx: cancelled, err: retryable(pgErr("40P01"))},
	} {
		t.Run(tt.name, func(t *testing.T) {
			ctx := tt.ctx
			if ctx == nil {
				ctx = t.Context()
			}
			var r Redos
			e := r.Wrap(fakeEngine{err: tt.err, begin: tt.begin})
			tx, err := e.Begin(ctx)
			if err != nil {
				if !errors.Is(err, tt.begin) {
					t.Fatalf("Begin: %v, want %v", err, tt.begin)
				}
			} else {
				_, execErr := tx.Exec("UPDATE x")
				rs, _ := tx.Query("SELECT x")
				// Every error reaches the caller unchanged.
				for i, err := range []error{execErr, tx.QueryRow("SELECT x").Scan(), rs.Scan(), rs.Err(), tx.Commit()} {
					if !errors.Is(err, tt.err) {
						t.Fatalf("call %d: %v, want %v", i, err, tt.err)
					}
				}
			}
			if got := r.Counts(); got != tt.want || got.Total() != tt.want.Total() {
				t.Fatalf("counts %+v, want %+v", got, tt.want)
			}
		})
	}
}
