package data_test

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/activity/app"
	"github.com/mochyai/mochy/internal/activity/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/msg/wire"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/storetest"
	"github.com/mochyai/mochy/internal/store/storetest/matrix"
	"github.com/mochyai/mochy/internal/testkit"
)

// reached waits for a hook of the test to signal. Production code that never
// reaches the hook would otherwise leave the test blocked until the package
// timeout; this fails it after testkit.Patience, as LockWaits.Await does.
func reached(t *testing.T, what string, ch <-chan struct{}) {
	t.Helper()
	select {
	case <-ch:
	case <-time.After(testkit.Patience):
		t.Fatalf("%s was never reached", what)
	}
}

// Two writer Txs fold the same tree at once: the second has applied
// nothing when the first has folded but not committed. The test releases the
// first only once the second is blocked on the lock the first holds (a
// watched Tx waiting on PG's tree row, or on SQLite's one writer), so the
// second really waited and read the tree after the first committed. Both
// changes survive, on the same branch and on its sibling, and the tree
// version counts both.
func TestConcurrentWritersOfOneTree(t *testing.T) {
	t.Parallel()
	var lw storetest.LockWaits
	engines(t, func(t *testing.T, h *harness) {
		h.branchTree()
		before := h.treeVersion("t")
		for _, second := range []domain.Fact{
			domain.PinSet{Branch: "main", Pinned: true},
			domain.PinSet{Branch: "retry", Pinned: true},
		} {
			first := domain.TitleSet{Branch: "main", Title: "first " + string(second.(domain.PinSet).Branch)}
			folded, release := make(chan struct{}), make(chan struct{})
			free := sync.OnceFunc(func() { close(release) })
			t.Cleanup(free)
			done := make(chan error, 2)
			go func() {
				done <- h.db.InTx(t.Context(), func(ctx context.Context, tx store.Tx) error {
					if err := app.NewApply().Do(ctx, h.s.Bind(tx), []domain.Fact{first}); err != nil {
						return err
					}
					close(folded)
					<-release
					return nil
				})
			}()
			reached(t, "the first writer folding its change", folded)
			go func() {
				done <- h.db.InTx(lw.Watch(t.Context()), func(ctx context.Context, tx store.Tx) error {
					return app.NewApply().Do(ctx, h.s.Bind(tx), []domain.Fact{second})
				})
			}()
			lw.Await(t, 1)
			free()
			for range 2 {
				if err := <-done; err != nil {
					t.Fatalf("writer: %v", err)
				}
			}
			items := h.items()
			pinned := second.(domain.PinSet).Branch
			if items["main"].Title != first.Title || !items[pinned].Pinned {
				t.Fatalf("after %v and %v: main %+v, %s %+v", first, second, items["main"].Entry, pinned, items[pinned].Entry)
			}
		}
		if got := h.treeVersion("t"); got != before+4 {
			t.Fatalf("tree version %d, want %d: one bump per writer", got, before+4)
		}
	}, matrix.Wrap(lw.Wrap))
}

type pauseFirstEntryRead struct {
	app.EntryRepo
	once   *sync.Once
	read   chan struct{}
	resume chan struct{}
}

func (r pauseFirstEntryRead) Get(ctx context.Context, b kernel.BranchID) (domain.Entry, bool, error) {
	e, found, err := r.EntryRepo.Get(ctx, b)
	r.once.Do(func() {
		close(r.read)
		<-r.resume
	})
	return e, found, err
}

type pauseAfterTreeLock struct {
	app.TreeRepo
	once   *sync.Once
	locked chan struct{}
	resume chan struct{}
}

func (r pauseAfterTreeLock) Lock(ctx context.Context, o kernel.OwnerID, t kernel.TreeID) (bool, error) {
	ok, err := r.TreeRepo.Lock(ctx, o, t)
	r.once.Do(func() {
		close(r.locked)
		<-r.resume
	})
	return ok, err
}

func assertNoReceipt(t *testing.T, h *harness, o kernel.OwnerID, b kernel.BranchID) {
	t.Helper()
	err := h.db.InTx(t.Context(), func(ctx context.Context, tx store.Tx) error {
		_, rev, err := h.s.Bind(tx).Receipts.Get(ctx, o, b)
		if err != nil {
			return err
		}
		if rev != 0 {
			t.Fatalf("orphan receipt for %s/%s at rev %d", o, b, rev)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

// A first read/unread mark or automatic run acknowledgement racing with tree
// or branch deletion neither recreates a dropped tree version row nor leaves
// an orphan receipt row behind.
func TestConcurrentReceiptMarksAndDeletion(t *testing.T) {
	t.Parallel()
	var lw storetest.LockWaits
	engines(t, func(t *testing.T, h *harness) {
		if h.db.Engine() != store.EnginePG {
			t.Skip("requires concurrent PG transactions")
		}

		t.Run("tree deleted after initial entry read", func(t *testing.T) {
			h.project(domain.BranchForked{Branch: "b1", Owner: "alice", Tree: "t-del-1", Origin: domain.OriginUser, At: t0},
				domain.MessageCommitted{Branch: "b1", Head: 2, At: t0,
					Nodes: []wire.CommittedNode{{No: 1, Role: wire.RoleUser, Visible: true, Preview: "hello"}}})
			read, resume := make(chan struct{}), make(chan struct{})
			free := sync.OnceFunc(func() { close(resume) })
			t.Cleanup(free)
			var once sync.Once
			binder := func(tx store.Tx) app.Repos {
				r := h.s.Bind(tx)
				r.Entries = pauseFirstEntryRead{EntryRepo: r.Entries, once: &once, read: read, resume: resume}
				return r
			}
			done := make(chan error, 1)
			go func() {
				done <- app.NewMarkUnread(h.db, binder).Do(t.Context(), alice, "b1")
			}()
			reached(t, "the mark reading its entry", read)
			h.project(domain.TreeDeleted{Tree: "t-del-1", Owner: "alice"})
			free()
			if err := <-done; !errors.Is(err, domain.ErrEntryNotFound) {
				t.Fatalf("mark err = %v; want ErrEntryNotFound", err)
			}
			if stamps, err := h.s.Stamps(t.Context(), "alice"); err != nil || len(stamps) != 0 {
				t.Fatalf("stamps = %+v, err = %v; want empty", stamps, err)
			}
			assertNoReceipt(t, h, "alice", "b1")
		})

		t.Run("tree deletion waits on locked ack and cleans up", func(t *testing.T) {
			h.project(domain.BranchForked{Branch: "b2", Owner: "alice", Tree: "t-del-2", Origin: domain.OriginUser, At: t0},
				domain.RunStarted{Branch: "b2", Run: "r1", At: t0},
				domain.RunEnded{Branch: "b2", Run: "r1", Outcome: domain.OutcomeCompleted})
			locked, resume := make(chan struct{}), make(chan struct{})
			free := sync.OnceFunc(func() { close(resume) })
			t.Cleanup(free)
			var once sync.Once
			binder := func(tx store.Tx) app.Repos {
				r := h.s.Bind(tx)
				r.Trees = pauseAfterTreeLock{TreeRepo: r.Trees, once: &once, locked: locked, resume: resume}
				return r
			}
			ackDone := make(chan error, 1)
			go func() {
				ackDone <- app.NewAckRuns(h.db, binder).Do(t.Context(), alice, "t-del-2", []kernel.RunID{"r1"})
			}()
			reached(t, "the ack taking the tree row", locked)
			delDone := make(chan error, 1)
			go func() {
				delDone <- h.db.InTx(lw.Watch(t.Context()), func(ctx context.Context, tx store.Tx) error {
					return app.NewApply().Do(ctx, h.s.Bind(tx), []domain.Fact{domain.TreeDeleted{Tree: "t-del-2", Owner: "alice"}})
				})
			}()
			lw.Await(t, 1)
			free()
			if err := <-ackDone; err != nil {
				t.Fatalf("ack err = %v", err)
			}
			if err := <-delDone; err != nil {
				t.Fatalf("delete err = %v", err)
			}
			if stamps, err := h.s.Stamps(t.Context(), "alice"); err != nil || len(stamps) != 0 {
				t.Fatalf("stamps = %+v, err = %v; want empty", stamps, err)
			}
			assertNoReceipt(t, h, "alice", "b2")
		})

		t.Run("branch deleted from live tree after initial entry read", func(t *testing.T) {
			h.project(domain.BranchForked{Branch: "keep", Owner: "alice", Tree: "t-keep", Origin: domain.OriginUser, At: t0},
				domain.MessageCommitted{Branch: "keep", Head: 2, At: t0,
					Nodes: []wire.CommittedNode{{No: 1, Role: wire.RoleUser, Visible: true, Preview: "keep"}}},
				domain.BranchForked{Branch: "drop", Owner: "alice", Tree: "t-keep", Parent: "keep", AtNo: 1, Origin: domain.OriginUser, At: t0},
				domain.MessageCommitted{Branch: "drop", Head: 2, At: t0,
					Nodes: []wire.CommittedNode{{No: 2, Role: wire.RoleUser, Visible: true, Preview: "drop"}}})
			read, resume := make(chan struct{}), make(chan struct{})
			free := sync.OnceFunc(func() { close(resume) })
			t.Cleanup(free)
			var once sync.Once
			binder := func(tx store.Tx) app.Repos {
				r := h.s.Bind(tx)
				r.Entries = pauseFirstEntryRead{EntryRepo: r.Entries, once: &once, read: read, resume: resume}
				return r
			}
			done := make(chan error, 1)
			go func() {
				done <- app.NewMarkRead(h.db, binder).Do(t.Context(), alice, "drop", 1)
			}()
			reached(t, "the mark reading its entry", read)
			h.project(domain.BranchDeleted{Branch: "drop"})
			wantVer := h.treeVersion("t-keep")
			free()
			if err := <-done; !errors.Is(err, domain.ErrEntryNotFound) {
				t.Fatalf("mark err = %v; want ErrEntryNotFound", err)
			}
			if got := h.treeVersion("t-keep"); got != wantVer {
				t.Fatalf("tree version = %d; want %d", got, wantVer)
			}
			assertNoReceipt(t, h, "alice", "drop")
			h.project(domain.TreeDeleted{Tree: "t-keep", Owner: "alice"})
		})
	}, matrix.Wrap(lw.Wrap))
}
