package data_test

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/inbox/app"
	inboxdata "github.com/mochyai/mochy/internal/inbox/data"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/query"
	"github.com/mochyai/mochy/internal/store/storetest/matrix"
)

// TestPurgeBatches checks that one Purge call deletes at most one batch per
// table, a full batch signals that more may remain, and repeated calls
// drain the expired rows.
func TestPurgeBatches(t *testing.T) {
	t.Parallel()
	ended := t0.Add(-time.Hour)
	for _, c := range []struct {
		name  string
		table string
		seed  func(q query.Q, i int) error
		purge func(r app.Repos) (int, error)
	}{
		{"items", "inbox_items", func(q query.Q, i int) error {
			_, err := q.Exec(`INSERT INTO inbox_items (id, owner, branch, kind, mode, content, idem_key, state,
				claimed_by, queued_at, ended_at, version) VALUES (?, 'o1', 'b1', 'turn', 'queued', '{}', ?, 'withdrawn', '', ?, ?, 1)`,
				fmt.Sprintf("i%d", i), fmt.Sprintf("k%d", i), ended, ended)
			return err
		}, func(r app.Repos) (int, error) { return r.Items.PurgeTerminal(context.Background(), t0) }},
		{"presence", "inbox_presence", func(q query.Q, i int) error {
			_, err := q.Exec(`INSERT INTO inbox_presence (owner, root_run, client, seq, expires_at) VALUES ('o1', ?, 'tab', 0, ?)`,
				fmt.Sprintf("r%d", i), ended)
			return err
		}, func(r app.Repos) (int, error) { return r.Presence.PurgeExpired(context.Background(), t0) }},
	} {
		t.Run(c.name, func(t *testing.T) {
			matrix.Run(t, []store.Migrations{inboxdata.Migrations()}, func(t *testing.T, db store.DB) {
				h := newHarness(t, db)
				total := inboxdata.PurgeBatch + 7
				must(t, "seed", db.InTx(context.Background(), func(_ context.Context, tx store.Tx) error {
					for i := range total {
						if err := c.seed(query.Of(tx), i); err != nil {
							return err
						}
					}
					return nil
				}))
				var got []int
				for range 3 {
					var n int
					must(t, "purge", h.tx(func(r app.Repos) error {
						var err error
						n, err = c.purge(r)
						return err
					}))
					got = append(got, n)
				}
				want := []int{inboxdata.PurgeBatch, 7, 0}
				if fmt.Sprint(got) != fmt.Sprint(want) {
					t.Fatalf("deleted per call = %v, want %v", got, want)
				}
				var left int
				must(t, "count", db.Read(context.Background(), func(_ context.Context, rh store.Snapshot) error {
					q := query.Of(rh)

					return q.QueryRow(`SELECT COUNT(*) FROM ` + c.table).Scan(&left)
				}))
				if left != 0 {
					t.Fatalf("%d rows left after draining", left)
				}
			})
		})
	}
}
