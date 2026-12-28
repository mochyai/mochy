package data_test

import (
	"context"
	"sync/atomic"
	"testing"

	"github.com/mochyai/mochy/internal/activity/app"
	activitydata "github.com/mochyai/mochy/internal/activity/data"
	"github.com/mochyai/mochy/internal/activity/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/msg/wire"
	"github.com/mochyai/mochy/internal/store"
)

type countingDB struct {
	store.DB
	txCount   atomic.Int64
	readCount atomic.Int64
}

func (c *countingDB) InTx(ctx context.Context, fn func(context.Context, store.Tx) error, opts ...store.TxOption) error {
	c.txCount.Add(1)
	return c.DB.InTx(ctx, fn, opts...)
}

func (c *countingDB) Read(ctx context.Context, fn func(context.Context, store.Snapshot) error) error {
	c.readCount.Add(1)
	return c.DB.Read(ctx, fn)
}

func TestLineTitlesInspectUsesReadSnapshotNotInTx(t *testing.T) {
	t.Parallel()
	engines(t, func(t *testing.T, h *harness) {
		h.fork("main", "", 0, 0)
		h.say("main", "user", "hello world", nil)
		h.project(domain.TitleSet{Branch: "main", Title: "Greeting", Source: wire.TitleAuto})

		cdb := &countingDB{DB: h.db}
		lt := app.NewLineTitles(cdb, h.s.Bind, h.s.BindRead)

		target, ok, err := lt.Inspect(t.Context(), "alice", "main")
		if err != nil || !ok || target.CurrentTitle != "Greeting" {
			t.Fatalf("Inspect = (%+v, %v, %v)", target, ok, err)
		}
		if got := cdb.txCount.Load(); got != 0 {
			t.Fatalf("LineTitles.Inspect opened %d write InTx transactions, want 0", got)
		}
		if got := cdb.readCount.Load(); got != 1 {
			t.Fatalf("LineTitles.Inspect opened %d db.Read snapshots, want 1", got)
		}
	})
}

func TestActivityFoldBatchPutAndRemove(t *testing.T) {
	t.Parallel()
	engines(t, func(t *testing.T, h *harness) {
		// Create multiple branches in one tree, then delete the whole tree
		// so both PutMany and RemoveMany paths run on both engines.
		h.project(
			domain.BranchForked{Branch: "b1", Owner: "alice", Tree: "t-batch", Origin: domain.OriginUser, At: t0},
			domain.MessageCommitted{Branch: "b1", Head: 1, At: t0, Nodes: []wire.CommittedNode{{No: 1, Role: wire.RoleUser, Visible: true, Preview: "one", Turn: true}}},
			domain.BranchForked{Branch: "b2", Owner: "alice", Tree: "t-batch", Parent: "b1", ForkAt: wire.NodeRef{Branch: "b1", Seq: 1}, AtNo: 1, Origin: domain.OriginUser, At: t0},
			domain.MessageCommitted{Branch: "b2", Head: 2, At: t0, Nodes: []wire.CommittedNode{{No: 2, Role: wire.RoleUser, Visible: true, Preview: "two", Turn: true}}},
			domain.BranchForked{Branch: "b3", Owner: "alice", Tree: "t-batch", Parent: "b1", ForkAt: wire.NodeRef{Branch: "b1", Seq: 1}, AtNo: 1, Origin: domain.OriginUser, At: t0},
			domain.MessageCommitted{Branch: "b3", Head: 2, At: t0, Nodes: []wire.CommittedNode{{No: 3, Role: wire.RoleUser, Visible: true, Preview: "three", Turn: true}}},
		)
		snap, err := h.s.All(t.Context(), "alice")
		if err != nil || len(snap.Trees) != 1 || len(snap.Trees[0].Items) != 2 {
			t.Fatalf("after batch put: snap=%+v err=%v", snap, err)
		}
		// Mark receipts on both listed branches, then delete the whole tree.
		mr := app.NewMarkRead(h.db, h.s.Bind)
		for _, b := range []kernel.BranchID{"b2", "b3"} {
			if err := mr.Do(t.Context(), alice, b, 2); err != nil {
				t.Fatalf("mark read %s: %v", b, err)
			}
		}
		h.project(domain.TreeDeleted{Owner: "alice", Tree: "t-batch"})
		snap, err = h.s.All(t.Context(), "alice")
		if err != nil || len(snap.Trees) != 0 {
			t.Fatalf("after batch delete: snap=%+v err=%v", snap, err)
		}
		st, err := activitydata.New(h.db).Stamps(t.Context(), "alice")
		if err != nil || len(st) != 0 {
			t.Fatalf("stamps after tree delete: %+v %v", st, err)
		}
	})
}
