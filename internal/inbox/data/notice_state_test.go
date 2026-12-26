package data_test

import (
	"context"
	"testing"

	"github.com/mochyai/mochy/internal/inbox/app"
	"github.com/mochyai/mochy/internal/inbox/domain"
	"github.com/mochyai/mochy/internal/kernel"
)

func testNoticeStatesHandlesEmptyRunsOrBranches(t *testing.T, h *harness) {
	ctx := context.Background()
	n1, _ := h.enqueue(taskNotice("o1", "b1", "exec-1"))
	if n1.Seq() <= 0 {
		t.Fatalf("enqueued notice seq = %d", n1.Seq())
	}

	// Regression: len(runs) == 0 must NOT drop pending task_notices on bs.
	var states []app.NoticeState
	must(t, "notice states empty runs", h.tx(func(r app.Repos) error {
		var err error
		states, err = r.Items.NoticeStates(ctx, []kernel.BranchID{"b1"}, nil)
		return err
	}))
	if len(states) != 1 || states[0].Branch != "b1" || !states[0].Pending || states[0].Newest != int64(n1.Seq()) {
		t.Fatalf("NoticeStates(bs=[b1], runs=nil) = %+v, want pending notice at seq %d", states, n1.Seq())
	}

	// Claim the notice under run-1 and query with len(bs) == 0, len(runs) > 0.
	must(t, "claim", h.tx(func(r app.Repos) error {
		_, err := app.ClaimIn(ctx, r, "b1", "run-1", domain.Admission)
		return err
	}))
	must(t, "notice states empty branches", h.tx(func(r app.Repos) error {
		var err error
		states, err = r.Items.NoticeStates(ctx, nil, []kernel.RunID{"run-1"})
		return err
	}))
	if len(states) != 1 || states[0].ClaimedBy != "run-1" || states[0].Pending || states[0].Newest != int64(n1.Seq()) {
		t.Fatalf("NoticeStates(bs=nil, runs=[run-1]) = %+v, want claimed run-1 at seq %d", states, n1.Seq())
	}

	// Both empty returns nil without error.
	must(t, "notice states both empty", h.tx(func(r app.Repos) error {
		var err error
		states, err = r.Items.NoticeStates(ctx, nil, nil)
		return err
	}))
	if len(states) != 0 {
		t.Fatalf("NoticeStates(nil, nil) = %+v, want empty", states)
	}
}
