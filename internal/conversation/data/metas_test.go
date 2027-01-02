package data_test

import (
	"context"
	"fmt"
	syncatomic "sync/atomic"
	"testing"

	"github.com/mochyai/mochy/internal/conversation/app"
	conversationdata "github.com/mochyai/mochy/internal/conversation/data"
	"github.com/mochyai/mochy/internal/conversation/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/msg/wire"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/storetest/matrix"
)

type countingMetaDB struct {
	store.DB
	reads syncatomic.Int64
}

func (c *countingMetaDB) Read(ctx context.Context, fn func(context.Context, store.Snapshot) error) error {
	c.reads.Add(1)
	return c.DB.Read(ctx, fn)
}

func TestMetaTitlesBatchAndChunking(t *testing.T) {
	t.Parallel()
	matrix.Run(t, []store.Migrations{conversationdata.Migrations()}, func(t *testing.T, db store.DB) {
		ctx := t.Context()
		cdb := &countingMetaDB{DB: db}
		st := conversationdata.New(cdb, wire.NewRegistry())
		svc := app.NewService(st.Bind, st)

		if err := db.InTx(ctx, func(ctx context.Context, tx store.Tx) error {
			r := st.Bind(tx, nil)
			for i := range 3 {
				b := kernel.BranchID(fmt.Sprintf("b-titled-%d", i))
				m := domain.RestoreMeta(domain.MetaSnapshot{
					Branch:  b,
					Kind:    wire.BranchKind("user"),
					Title:   &domain.Title{Text: fmt.Sprintf("Chat %d", i), Source: wire.TitleUser},
					Version: 1,
				})
				if err := r.Metas().Insert(ctx, m); err != nil {
					return err
				}
			}
			// Branch with no title set (title_source == "").
			untitled := domain.RestoreMeta(domain.MetaSnapshot{
				Branch:  "b-untitled",
				Kind:    wire.BranchKind("user"),
				Version: 1,
			})
			return r.Metas().Insert(ctx, untitled)
		}); err != nil {
			t.Fatal(err)
		}

		// Span the 200-item chunk boundary with titled rows at index 0, 1, 204 and a cross-chunk duplicate.
		ids := make([]kernel.BranchID, 205)
		for i := range ids {
			ids[i] = kernel.BranchID(fmt.Sprintf("b-missing-%03d", i))
		}
		ids[0] = "b-titled-0"
		ids[1] = "b-titled-1"
		ids[2] = "b-untitled"
		ids[203] = "b-titled-0" // cross-chunk duplicate
		ids[204] = "b-titled-2"

		cdb.reads.Store(0)
		empty, err := svc.BranchTitles(ctx, nil)
		if err != nil || len(empty) != 0 || cdb.reads.Load() != 0 {
			t.Fatalf("empty BranchTitles = %+v, %v (reads=%d), want empty with 0 reads", empty, err, cdb.reads.Load())
		}

		got, err := svc.BranchTitles(ctx, ids)
		if err != nil {
			t.Fatalf("BranchTitles: %v", err)
		}
		if cdb.reads.Load() != 1 {
			t.Fatalf("BranchTitles reads = %d, want 1", cdb.reads.Load())
		}
		if len(got) != 3 || got["b-titled-0"] != "Chat 0" || got["b-titled-1"] != "Chat 1" || got["b-titled-2"] != "Chat 2" {
			t.Fatalf("BranchTitles = %+v, want Chat 0..2 only", got)
		}
		if _, hasUntitled := got["b-untitled"]; hasUntitled {
			t.Fatalf("untitled branch unexpectedly returned in %+v", got)
		}
	})
}
