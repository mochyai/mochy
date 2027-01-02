package data_test

import (
	"context"
	"fmt"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/activity/app"
	"github.com/mochyai/mochy/internal/activity/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/store"
)

type countingReadDB struct {
	store.DB
	reads atomic.Int64
}

func (c *countingReadDB) Read(ctx context.Context, fn func(context.Context, store.Snapshot) error) error {
	c.reads.Add(1)
	return c.DB.Read(ctx, fn)
}

func TestSessionEntriesBranchesFilterAndChunking(t *testing.T) {
	t.Parallel()
	engines(t, func(t *testing.T, h *harness) {
		entries := []domain.Entry{
			{Owner: "alice", Tree: "t1", Branch: "b-first", Title: "First", Listed: true, LastActivityAt: t0.Add(1 * time.Second)},
			{Owner: "alice", Tree: "t1", Branch: "b-mid", Title: "Mid", Listed: true, LastActivityAt: t0.Add(3 * time.Second)},
			{Owner: "alice", Tree: "t1", Branch: "b-last", Title: "Last", Listed: true, LastActivityAt: t0.Add(2 * time.Second)},
			{Owner: "alice", Tree: "t1", Branch: "b-deleg", Title: "Subagent", Listed: true, Origin: domain.OriginDelegation, LastActivityAt: t0.Add(4 * time.Second)},
			{Owner: "bob", Tree: "tb", Branch: "b-foreign", Title: "Bob", Listed: true, LastActivityAt: t0.Add(5 * time.Second)},
		}
		if err := h.db.InTx(t.Context(), func(ctx context.Context, tx store.Tx) error {
			for _, e := range entries {
				if err := h.s.Bind(tx).Entries.Put(ctx, e); err != nil {
					return err
				}
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}

		// Build a 205-branch slice spanning the 200-item chunk boundary, with real
		// rows at index 0 and index 204, cross-chunk duplicates, foreign and missing IDs.
		ids := make([]kernel.BranchID, 205)
		for i := range ids {
			ids[i] = kernel.BranchID(fmt.Sprintf("b-missing-%03d", i))
		}
		ids[0] = "b-first"
		ids[1] = "b-mid"
		ids[2] = "b-deleg"
		ids[3] = "b-foreign"
		ids[203] = "b-first" // cross-chunk duplicate
		ids[204] = "b-last"

		if err := h.db.Read(t.Context(), func(_ context.Context, sn store.Snapshot) error {
			got, err := h.s.ExistingBranches(sn, "alice", ids)
			if err != nil {
				return err
			}
			if len(got) != 4 || !got["b-first"] || !got["b-mid"] || !got["b-last"] || !got["b-deleg"] || got["b-foreign"] {
				t.Fatalf("ExistingBranches chunked got %+v, want {b-first, b-mid, b-last, b-deleg}", got)
			}
			empty, err := h.s.ExistingBranches(sn, "alice", []kernel.BranchID{"", ""})
			if err != nil || len(empty) != 0 {
				t.Fatalf("ExistingBranches empty-only got (%+v, %v), want empty", empty, err)
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}

		// BranchAccess.FilterExisting uses a single DB read snapshot with ExistingBranches.
		cdb := &countingReadDB{DB: h.db}
		access := app.NewBranchAccess(cdb, app.NewGetSessions(h.s.SessionEntries)).WithExisting(h.s.ExistingBranches)

		empty, err := access.FilterExisting(t.Context(), "alice", nil)
		if err != nil || len(empty) != 0 || cdb.reads.Load() != 0 {
			t.Fatalf("empty FilterExisting = %+v, %v (reads=%d), want empty with 0 reads", empty, err, cdb.reads.Load())
		}

		got, err := access.FilterExisting(t.Context(), "alice", ids)
		if err != nil {
			t.Fatal(err)
		}
		if cdb.reads.Load() != 1 {
			t.Fatalf("FilterExisting reads = %d, want 1", cdb.reads.Load())
		}
		if len(got) != 4 || !got["b-first"] || !got["b-mid"] || !got["b-last"] || !got["b-deleg"] || got["b-foreign"] {
			t.Fatalf("FilterExisting = %+v, want alice's 4 branches only", got)
		}
	})
}
