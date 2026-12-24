package data_test

import (
	"testing"

	activitydata "github.com/mochyai/mochy/internal/activity/data"
	"github.com/mochyai/mochy/internal/activity/domain"
	"github.com/mochyai/mochy/internal/store/storetest"
)

// A writer Tx whose changes alter no row moves neither the tree's version
// nor anything a client listens to: a run start that is already on, a title
// or pin set to what it is, the end of a run that is not the active one.
// Only the end of a call that went to the background
// (TaskChanged) moves the version without changing a row, and then by one
// with a tree Hint, so a client rereads the task list.
func TestChangesThatChangeNothingMoveNothing(t *testing.T) {
	t.Parallel()
	engines(t, func(t *testing.T, h *harness) {
		h.branchTree()
		h.project(domain.RunStarted{Branch: "main", Run: "r1", At: t0})
		before := h.treeVersion("t")
		main := h.items()["main"]
		hints := storetest.Subscribe(t, t.Context(), h.db, activitydata.TreeTopic, sentinelTopic)

		for _, c := range []struct {
			name string
			fact domain.Fact
		}{
			{"a run start that is on", domain.RunStarted{Branch: "main", Run: "r1"}},
			{"the title it has", domain.TitleSet{Branch: "main", Title: main.Title}},
			{"the pin it has", domain.PinSet{Branch: "main", Pinned: main.Pinned}},
			{"the end of a run that is not active", domain.RunEnded{Branch: "main", Run: "r0"}},
		} {
			h.project(c.fact)
			if got := feedHints(t, h.db, hints); len(got) != 0 {
				t.Errorf("%s published %v", c.name, got)
			}
			if got := h.treeVersion("t"); got != before {
				t.Errorf("%s moved the tree version to %d, want %d", c.name, got, before)
				before = got
			}
		}

		h.project(domain.TaskChanged{Branch: "main"})
		if got := feedHints(t, h.db, hints); len(got) == 0 || got[0]["tree"] != "t" {
			t.Fatalf("a task change published %v, want a Hint for tree t", got)
		}
		if got := h.treeVersion("t"); got != before+1 {
			t.Fatalf("tree version %d after a task change, want %d", got, before+1)
		}
		if h.items()["main"].Entry.HeadSeq != main.Entry.HeadSeq {
			t.Fatal("a task change moved a row")
		}
	})
}
