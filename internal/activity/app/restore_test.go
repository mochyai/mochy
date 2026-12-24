package app

import (
	"context"
	"testing"

	"github.com/mochyai/mochy/internal/activity/domain"
	"github.com/mochyai/mochy/internal/kernel"
)

// RestoreRuns puts each run on its branch as started and ended, with the
// last message recorded for it; the branch is read through its runs up to
// the first unread one, and stays unread as marked.
func TestRestoreRuns(t *testing.T) {
	t.Parallel()
	s := newFakeStore()
	mustProject(t, s, fork("o", "t", "a", domain.OriginUser), fork("o", "t", "b", domain.OriginUser))
	runs := []RestoredRun{
		{Branch: "a", Run: "r1", ClientRun: "c1", Outcome: domain.OutcomeCompleted, FinalNo: 4, At: t0, Read: true},
		{Branch: "a", Run: "r2", Outcome: domain.OutcomeFailed, FinalNo: 6, At: t0},
		{Branch: "a", Run: "r3", Outcome: domain.OutcomeCompleted, FinalNo: 8, At: t0, Read: true},
		{Branch: "b", Run: "r4", Outcome: domain.OutcomeInterrupted, At: t0, Read: true},
	}
	if err := NewRestoreRuns(s, s.Bind).Do(context.Background(), "o", runs, []kernel.BranchID{"b"}); err != nil {
		t.Fatal(err)
	}
	a := s.entries["a"]
	if len(a.Runs) != 3 || a.Runs[0].ClientRun != "c1" || a.Runs[1].Status != domain.RunFailed || a.Runs[1].FinalNo != 6 ||
		a.LastEndedSeq != 3 || a.ActiveRunID != "" {
		t.Fatalf("entry a %+v", a)
	}
	if rc := s.receipt("o", "a"); rc.ReadSeq != 1 || rc.ManualUnread {
		t.Fatalf("receipt a %+v: read through r1, r2 unread", rc)
	}
	if rc := s.receipt("o", "b"); rc.ReadSeq != 1 || !rc.ManualUnread {
		t.Fatalf("receipt b %+v", rc)
	}
}
