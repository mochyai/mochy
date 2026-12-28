package matrix_test

import (
	"context"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/store"
	storedata "github.com/mochyai/mochy/internal/store/data"
	"github.com/mochyai/mochy/internal/store/query"
	"github.com/mochyai/mochy/internal/store/storetest/matrix"
)

// TestProcessesRegisterIdempotent verifies Processes.Register succeeds when
// retried for the same holder (e.g. after an unknown commit on SQLite or PG),
// keeping exactly one row and refreshing expires_at.
func TestProcessesRegisterIdempotent(t *testing.T) {
	t.Parallel()
	matrix.Run(t, nil, func(t *testing.T, db store.DB) {
		procs := storedata.NewRepos(db.Engine()).Processes
		const holder = "idempotent-holder-test"

		var firstExp, secondExp time.Time
		var count int64
		if err := db.InTx(t.Context(), func(_ context.Context, tx store.Tx) error {
			q := query.Of(tx)
			if err := procs.Register(q, holder, 10*time.Second); err != nil {
				return err
			}
			return q.QueryRow(`SELECT expires_at FROM store_processes WHERE holder = ?`, holder).Scan(&firstExp)
		}); err != nil {
			t.Fatalf("first Register: %v", err)
		}
		if err := db.InTx(t.Context(), func(_ context.Context, tx store.Tx) error {
			q := query.Of(tx)
			if err := procs.Register(q, holder, 60*time.Second); err != nil {
				return err
			}
			if err := q.QueryRow(`SELECT count(*), MAX(expires_at) FROM store_processes WHERE holder = ?`, holder).Scan(&count, &secondExp); err != nil {
				return err
			}
			return nil
		}); err != nil {
			t.Fatalf("second Register: %v", err)
		}
		if count != 1 {
			t.Fatalf("rows for %q = %d, want 1", holder, count)
		}
		if !secondExp.After(firstExp) {
			t.Fatalf("second expires_at %v not after first %v", secondExp, firstExp)
		}
	})
}
