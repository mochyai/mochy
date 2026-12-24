package data_test

import (
	"errors"
	"testing"

	"github.com/mochyai/mochy/internal/activity/app"
	"github.com/mochyai/mochy/internal/activity/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/msg/wire"
)

func forkRef(b kernel.BranchID, s kernel.Seq) wire.NodeRef { return wire.NodeRef{Branch: b, Seq: s} }

func (h *harness) treeVersion(tree kernel.TreeID) kernel.Seq {
	h.t.Helper()
	for _, tr := range h.snapshot().Trees {
		if tr.Tree == tree {
			return tr.Version
		}
	}
	return 0
}

// TestActivityLifecycleCrossClientAndReceipts and
// TestActivityManualReadState (rows 9, 10, 39) on both engines.
func TestActivityReadState(t *testing.T) {
	t.Parallel()
	engines(t, func(t *testing.T, h *harness) {
		ctx := t.Context()
		h.fork("s", "", 0, 0)
		h.say("s", "user", "hi", nil)
		bob := kernel.Principal{Owner: "bob"}
		if err := app.NewAckRuns(h.db, h.s.Bind).Do(ctx, bob, "t", []kernel.RunID{"one"}); !errors.Is(err, domain.ErrEntryNotFound) {
			t.Fatalf("cross-owner ack: %v", err)
		}
		if res, err := app.NewGetList(h.s).Do(ctx, bob); err != nil || len(res.Trees) != 0 {
			t.Fatalf("cross-owner snapshot %+v %v", res, err)
		}
		h.project(domain.RunStarted{Branch: "s", Run: "one", ClientRun: "c1"})
		if it := h.items()["s"]; it.Unread || it.ActiveRun == nil {
			t.Fatalf("running %+v", it)
		}
		h.say("s", "assistant", "done", nil)
		h.project(domain.RunEnded{Branch: "s", Run: "one", Outcome: domain.OutcomeCompleted})
		finished := h.treeVersion("t")
		if it := h.items()["s"]; !it.Unread || it.ActiveRun != nil || it.LatestRun.Status != domain.RunSucceeded {
			t.Fatalf("finished %+v", it)
		}
		if err := app.NewAckRuns(h.db, h.s.Bind).Do(ctx, alice, "t", []kernel.RunID{"one"}); err != nil {
			t.Fatal(err)
		}
		if it := h.items()["s"]; it.Unread || h.treeVersion("t") <= finished {
			t.Fatalf("ack: unread %v version %d after %d", it.Unread, h.treeVersion("t"), finished)
		}
		h.project(domain.RunStarted{Branch: "s", Run: "two"}, domain.RunEnded{Branch: "s", Run: "two", Outcome: domain.OutcomeFailed})
		if err := app.NewAckRuns(h.db, h.s.Bind).Do(ctx, alice, "t", []kernel.RunID{"one"}); err != nil {
			t.Fatal(err)
		}
		if it := h.items()["s"]; !it.Unread || len(it.UnreadRuns) != 1 || it.UnreadRuns[0].Run != "two" {
			t.Fatalf("old receipt cleared the new result: %+v", it)
		}
		if err := app.NewMarkUnread(h.db, h.s.Bind).Do(ctx, alice, "s"); err != nil {
			t.Fatal(err)
		}
		if err := app.NewAckRuns(h.db, h.s.Bind).Do(ctx, alice, "t", []kernel.RunID{"two"}); err != nil {
			t.Fatal(err)
		}
		if it := h.items()["s"]; !it.Unread || !it.ManualUnread || len(it.UnreadRuns) != 0 {
			t.Fatalf("ack cleared the manual mark: %+v", it)
		}
		h.project(domain.RunStarted{Branch: "s", Run: "three"})
		if err := app.NewMarkRead(h.db, h.s.Bind).Ended(ctx, alice, "s"); err != nil {
			t.Fatal(err)
		}
		if it := h.items()["s"]; it.Unread || it.ManualUnread {
			t.Fatalf("manual read %+v", it)
		}
		h.project(domain.RunEnded{Branch: "s", Run: "three", Outcome: domain.OutcomeCancelled})
		if it := h.items()["s"]; !it.Unread {
			t.Fatal("reading while a run was open acknowledged its result")
		}
		// Deleting the last branch removes the tree from the snapshot.
		h.project(domain.BranchDeleted{Branch: "s"})
		if trees := h.snapshot().Trees; len(trees) != 0 {
			t.Fatalf("deleted branch's tree in snapshot: %+v", trees)
		}
	})
}
