// Package query is the SQL surface of a store handle. Only the data layer
// of each context and the store providers import it (D-r3-2): an app holds
// a store.Tx or store.Snapshot and passes it on, but cannot run SQL on it.
package query

import (
	"fmt"

	"github.com/mochyai/mochy/internal/store"
)

// Q runs SQL on one handle. SQL always uses ? placeholders; the provider
// rewrites them for its engine. Arguments and scan targets are Value
// types: time.Time (UTC microseconds), bool, int64, string, []byte, NULL
// (nil, or a pointer for scanning) and JSON text.
type Q interface {
	Engine() store.Engine
	Exec(sql string, args ...any) (Result, error)
	Query(sql string, args ...any) (Rows, error)
	QueryRow(sql string, args ...any) Row
}

// Result is the outcome of Exec.
type Result interface {
	RowsAffected() (int64, error)
}

// Rows iterates a Query result. Close is safe to call more than once.
type Rows interface {
	Next() bool
	Scan(dest ...any) error
	Err() error
	Close() error
}

// Row is a QueryRow result. Scan returns store.ErrNotFound when there is no
// row, a soft result.
type Row interface {
	Scan(dest ...any) error
}

// Of returns the query surface of h. A handle from Read is read-only. Every
// handle the store hands out has one, so another type is a programming
// error.
func Of(h store.Snapshot) Q {
	q, ok := h.(Q)
	if !ok {
		panic(fmt.Sprintf("store/query: handle of type %T has no query surface", h))
	}
	return q
}

// ExpectOne is the version CAS check: an affected-row count other than one
// returns the soft store.ErrVersionConflict.
func ExpectOne(r Result) error {
	n, err := r.RowsAffected()
	if err != nil {
		return err
	}
	if n != 1 {
		return fmt.Errorf("%w: %d rows affected", store.ErrVersionConflict, n)
	}
	return nil
}

// Pick returns the SQL fragment of engine e; it is the only dialect hook.
// An engine other than pg or sqlite is a programming error.
func Pick(e store.Engine, pg, sqlite string) string {
	switch e {
	case store.EnginePG:
		return pg
	case store.EngineSQLite:
		return sqlite
	}
	panic(fmt.Sprintf("store: Pick on unknown engine %q", e))
}
