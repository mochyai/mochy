package matrix

import (
	"context"
	"errors"
	"testing"

	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/query"
	"github.com/mochyai/mochy/internal/store/storetest"
)

// TestMeter: a watched Tx counts as one Tx, each statement it runs as one
// statement and each row the caller reads as one row; a Tx under a ctx
// that is not watched, or watched by another Meter, counts for nothing; a
// Read counts like a write Tx. Statement counts are compared between Txs,
// so what the engine runs around the caller's own statements cancels.
func TestMeter(t *testing.T) {
	t.Parallel()
	var m, other storetest.Meter
	Run(t, suite, func(t *testing.T, db store.DB) {
		for _, k := range []string{"m1", "m2", "m3"} {
			mustPut(t, t.Context(), db, k, 1)
		}
		cost := func(ctx context.Context, fn func(q query.Q) error) storetest.MeterCounts {
			t.Helper()
			before := m.Counts()
			if err := db.InTx(ctx, func(_ context.Context, tx store.Tx) error { return fn(query.Of(tx)) }); err != nil {
				t.Fatalf("InTx: %v", err)
			}
			return m.Counts().Sub(before)
		}
		list := func(q query.Q) error {
			rs, err := q.Query("SELECT k FROM st_kv WHERE k LIKE 'm%'")
			if err != nil {
				return err
			}
			defer rs.Close()
			for rs.Next() {
				var k string
				if err := rs.Scan(&k); err != nil {
					return err
				}
			}
			return rs.Err()
		}
		listAndBump := func(q query.Q) error {
			if err := list(q); err != nil {
				return err
			}
			_, err := q.Exec("UPDATE st_kv SET version = version + 1 WHERE k = 'm1'")
			return err
		}
		one := cost(m.Watch(t.Context()), list)
		if one.Txs != 1 || one.Rows != 3 || one.Statements < 1 {
			t.Fatalf("a Tx listing 3 rows cost %+v, want 1 Tx, 3 rows", one)
		}
		two := cost(m.Watch(t.Context()), listAndBump)
		if two.Txs != 1 || two.Rows != 3 || two.Statements != one.Statements+1 {
			t.Fatalf("the same Tx with one more statement cost %+v, want %d statements and 3 rows", two, one.Statements+1)
		}
		row := func(k string) func(q query.Q) error {
			return func(q query.Q) error {
				var v int
				err := q.QueryRow("SELECT version FROM st_kv WHERE k = ?", k).Scan(&v)
				if err != nil && !errors.Is(err, store.ErrNotFound) {
					return err
				}
				return nil
			}
		}
		found, missing := cost(m.Watch(t.Context()), row("m1")), cost(m.Watch(t.Context()), row("nobody"))
		if found.Rows != 1 || missing.Rows != 0 || found.Statements != missing.Statements {
			t.Fatalf("QueryRow cost %+v when found and %+v when missing, want 1 and 0 rows and one cost in statements", found, missing)
		}
		if got := cost(t.Context(), listAndBump); got != (storetest.MeterCounts{}) {
			t.Fatalf("an unwatched Tx cost %+v, want nothing", got)
		}
		otherBefore := other.Counts()
		if got := cost(other.Watch(t.Context()), listAndBump); got != (storetest.MeterCounts{}) {
			t.Fatalf("a Tx watched by another Meter cost %+v here, want nothing", got)
		}
		if got := other.Counts().Sub(otherBefore); got.Txs != 1 || got.Rows != 3 || got.Statements != two.Statements {
			t.Fatalf("the other Meter counted %+v, want its own Tx: 1 Tx, 3 rows, %d statements", got, two.Statements)
		}
		before := m.Counts()
		err := db.Read(m.Watch(t.Context()), func(_ context.Context, q store.Snapshot) error { return list(query.Of(q)) })
		if got := m.Counts().Sub(before); err != nil || got.Txs != 1 || got.Rows != 3 {
			t.Fatalf("a Read cost %+v, %v; want 1 Tx and 3 rows", got, err)
		}
	}, Wrap(m.Wrap), Wrap(other.Wrap))
}
