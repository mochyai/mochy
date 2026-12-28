package data_test

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/mochyai/mochy/internal/conversation/app"
	conversationdata "github.com/mochyai/mochy/internal/conversation/data"
	"github.com/mochyai/mochy/internal/conversation/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/msg/wire"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/storetest/matrix"
)

type captureFacts struct {
	facts []wire.Fact
}

func (c *captureFacts) Publish(_ context.Context, fs ...wire.Fact) error {
	c.facts = append(c.facts, fs...)
	return nil
}

// TestAppendBatchEdgeCases verifies dual-engine (SQLite + PG) behavior of
// conversation Append consolidation:
//  1. 101 unnumbered nodes (> convNodeBatchSize=100) allocate strictly
//     increasing numbers matching DB conv_nodes, returned committed slice, and
//     published MessageCommitted facts.
//  2. Non-nil empty/zero nos slice still stamps committed & facts.
//  3. Mixed numbered + unnumbered nodes in one batch are rejected cleanly.
//  4. Duplicate node ID combined with lease-lost or seq-conflict returns the
//     lease/seq error before touching conv_nodes PK.
func TestAppendBatchEdgeCases(t *testing.T) {
	t.Parallel()
	matrix.Run(t, []store.Migrations{conversationdata.Migrations()}, func(t *testing.T, db store.DB) {
		ctx := t.Context()
		f := newFixture(db, "batch")

		// 1. 101 unnumbered nodes (> convNodeBatchSize=100)
		tree, root := f.tree("t101"), f.branch("b101")
		f.openRoot(t, tree, root)
		lease := f.acquire(t, root)
		entries := make([]wire.Entry, 101)
		for i := range entries {
			entries[i] = user(kernel.NodeID(fmt.Sprintf("n101-%03d", i)), fmt.Sprintf("msg %d", i))
		}
		var (
			committed []wire.Committed
			sink      captureFacts
		)
		if err := db.InTx(ctx, func(ctx context.Context, tx store.Tx) error {
			sink.facts = nil
			r := f.st.Bind(tx, &sink)
			var err error
			committed, _, err = app.NewAppendEntries().Do(ctx, r, root, 1, &lease, entries)
			return err
		}); err != nil {
			t.Fatalf("append 101 nodes: %v", err)
		}
		if len(committed) != 101 {
			t.Fatalf("len(committed) = %d, want 101", len(committed))
		}
		var msgFact *wire.MessageCommitted
		for _, fact := range sink.facts {
			if m, ok := fact.(wire.MessageCommitted); ok {
				cp := m
				msgFact = &cp
			}
		}
		if msgFact == nil || len(msgFact.Nodes) != 101 {
			t.Fatalf("MessageCommitted fact nodes = %v, want 101", msgFact)
		}
		var idx []domain.IndexNode
		if err := f.st.View(ctx, func(ctx context.Context, r app.Reads) error {
			var err error
			idx, err = r.Branches().NodeIndex(ctx, tree)
			return err
		}); err != nil {
			t.Fatal(err)
		}
		bySeq := make(map[kernel.Seq]int64, len(idx))
		for _, in := range idx {
			if in.Ref.Branch == root {
				bySeq[in.Ref.Seq] = in.No
			}
		}
		for i, c := range committed {
			if c.No <= 0 {
				t.Fatalf("committed[%d].No = %d, want > 0", i, c.No)
			}
			if i > 0 && c.No <= committed[i-1].No {
				t.Fatalf("non-increasing nos at %d: %d <= %d", i, c.No, committed[i-1].No)
			}
			if msgFact.Nodes[i].No != c.No {
				t.Fatalf("fact[%d].No = %d != committed[%d].No = %d", i, msgFact.Nodes[i].No, i, c.No)
			}
			if dbNo := bySeq[c.Ref.Seq]; dbNo != c.No {
				t.Fatalf("db conv_nodes seq=%d num=%d != committed.No=%d", c.Ref.Seq, dbNo, c.No)
			}
		}

		// 2. Non-nil empty/zero nos slice via RestoreTree/Import path vs direct BranchRepo.Append
		// Also test mixed numbered + unnumbered rejection directly on BranchRepo.Append.
		tree2, b2 := f.tree("t-mix"), f.branch("b-mix")
		f.openRoot(t, tree2, b2)
		l2 := f.acquire(t, b2)
		err := db.InTx(ctx, func(ctx context.Context, tx store.Tx) error {
			r := f.st.Bind(tx, nil)
			v, err := r.Branches().WriteView(ctx, b2)
			if err != nil {
				return err
			}
			next, cs, _, err := v.AppendNumbered(1, &l2, []wire.Entry{
				user(f.node("m1"), "one"),
				user(f.node("m2"), "two"),
			}, nil, []int64{42, 0})
			if err != nil {
				return err
			}
			_, err = r.Branches().Append(ctx, b2, 1, &l2, next, cs)
			return err
		})
		if err == nil {
			t.Fatal("mixed numbered + unnumbered nodes in Append succeeded, want error")
		}

		// Non-nil zero nos slice allocates & stamps numbers cleanly.
		var zeroNos []int64
		if err := db.InTx(ctx, func(ctx context.Context, tx store.Tx) error {
			r := f.st.Bind(tx, nil)
			v, err := r.Branches().WriteView(ctx, b2)
			if err != nil {
				return err
			}
			next, cs, facts, err := v.AppendNumbered(1, &l2, []wire.Entry{
				user(f.node("z1"), "one"),
				user(f.node("z2"), "two"),
			}, nil, []int64{0, 0})
			if err != nil {
				return err
			}
			zeroNos, err = r.Branches().Append(ctx, b2, 1, &l2, next, cs)
			if err != nil {
				return err
			}
			domain.StampNos(cs, facts, zeroNos)
			if cs[0].No != zeroNos[0] || cs[1].No != zeroNos[1] || zeroNos[0] <= 0 || zeroNos[1] <= zeroNos[0] {
				t.Fatalf("zero nos not stamped: cs=%+v assigned=%v", cs, zeroNos)
			}
			return nil
		}); err != nil {
			t.Fatalf("non-nil zero nos append: %v", err)
		}

		// 3. Error priority: duplicate node ID + stale seq -> ErrSeqConflict;
		// duplicate node ID + lost lease -> ErrLeaseLost (never PK error).
		dupNode := user(f.node("z1"), "duplicate")
		if _, err := f.append(b2, 1, &l2, dupNode); !errors.Is(err, domain.ErrSeqConflict) {
			t.Fatalf("duplicate node ID + stale seq = %v, want ErrSeqConflict", err)
		}
		f.release(t, l2)
		_ = f.acquire(t, b2)
		if _, err := f.append(b2, 3, &l2, dupNode); !errors.Is(err, store.ErrLeaseLost) {
			t.Fatalf("duplicate node ID + lost lease = %v, want ErrLeaseLost", err)
		}
	})
}
