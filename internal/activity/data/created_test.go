package data_test

import (
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/activity/domain"
	"github.com/mochyai/mochy/internal/kernel"
)

// The stored entry keeps its branch's creation time and the title a user
// fork shares with its tree (s10, s11).
func TestEntryStoresCreationTimeAndForkTitle(t *testing.T) {
	t.Parallel()
	engines(t, func(t *testing.T, h *harness) {
		h.fork("main", "", 0, 0)
		h.say("main", "user", "Draft the release notes", nil)
		h.say("main", "assistant", "root answer", chat("m"))
		h.project(domain.TitleSet{Branch: "main", Title: "Draft the relea..."})
		h.fork("kept", "main", 1, 1)
		h.say("kept", "user", "keep this", nil)
		items := h.items()
		for _, b := range []kernel.BranchID{"main", "kept"} {
			it, ok := items[b]
			if !ok {
				t.Fatalf("%s not listed", b)
			}
			if !it.CreatedAt.Equal(t0) || it.CreatedAt.Location() != time.UTC {
				t.Errorf("%s CreatedAt = %v, want %v", b, it.CreatedAt, t0)
			}
		}
		if got := items["kept"].Title; got != "Draft the relea..." {
			t.Errorf("kept Title = %q", got)
		}
	})
}

// A run admitted to deliver a pending message is held across the
// admission and the claim, which commit apart: the new conversation first
// lists with its message, auto title and run (s10).
func TestAdmittedRunHeldUntilClaim(t *testing.T) {
	t.Parallel()
	engines(t, func(t *testing.T, h *harness) {
		h.fork("main", "", 0, 0)
		h.project(domain.InboxPending{Branch: "main", Item: "i1"}, domain.RunStarted{Branch: "main", Run: "r1", ClientRun: "c1", At: t0})
		h.want()
		h.project(domain.InboxSettled{Branch: "main", Item: "i1", Run: "r1"})
		h.say("main", "user", "Summarize the quarterly report", nil)
		h.project(domain.TitleSet{Branch: "main", Title: "Summarize the q..."})
		it, ok := h.items()["main"]
		if !ok {
			t.Fatal("main not listed after the claim")
		}
		if it.ActiveRun == nil || it.ActiveRun.ClientRun != "c1" || it.Title != "Summarize the q..." {
			t.Fatalf("item %+v", it)
		}
	})
}
