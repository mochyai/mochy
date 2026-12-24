package app

import (
	"context"
	"errors"
	"testing"

	"github.com/mochyai/mochy/internal/activity/domain"
	"github.com/mochyai/mochy/internal/kernel"
)

// readTree: main, edit and retry are listed leaves of tree t.
func readTree(t *testing.T) *fakeStore {
	t.Helper()
	s := newFakeStore()
	mustProject(t, s, facts(listed("o", "t", "main"),
		[]domain.Fact{forkAt("o", "t", "edit", "main", 0), say("edit", 1, "user", "edit", t0),
			forkAt("o", "t", "retry", "main", 0), say("retry", 1, "user", "retry", t0)})...)
	return s
}

func item(t *testing.T, s *fakeStore, b kernel.BranchID) domain.ListItem {
	t.Helper()
	res, err := NewGetList(s).Do(context.Background(), alice)
	if err != nil {
		t.Fatal(err)
	}
	for _, tr := range res.Trees {
		for _, it := range tr.Items {
			if it.Branch == b {
				return it
			}
		}
	}
	t.Fatalf("missing branch %s", b)
	return domain.ListItem{}
}

func run(t *testing.T, s *fakeStore, b kernel.BranchID, r kernel.RunID) {
	t.Helper()
	mustProject(t, s, domain.RunStarted{Branch: b, Run: r, ClientRun: "c-" + string(r)}, domain.RunEnded{Branch: b, Run: r, Outcome: domain.OutcomeCompleted})
}

// TestActivityManualReadState: marks touch one entry and do not move it; an
// automatic receipt keeps a manual unread mark; reading while a run is open
// does not acknowledge its later result.
func TestActivityManualReadState(t *testing.T) {
	t.Parallel()
	s := readTree(t)
	ctx := context.Background()
	if err := NewMarkUnread(s, s.Bind).Do(ctx, kernel.Principal{Owner: "bob"}, "main"); !errors.Is(err, domain.ErrEntryNotFound) {
		t.Fatalf("cross-owner mark: %v", err)
	}
	before, version := item(t, s, "main"), s.version("o", "t")
	if err := NewMarkUnread(s, s.Bind).Do(ctx, alice, "main"); err != nil {
		t.Fatal(err)
	}
	main := item(t, s, "main")
	if !main.ManualUnread || !main.Unread || len(main.UnreadRuns) != 0 || s.version("o", "t") <= version ||
		!main.LastActivityAt.Equal(before.LastActivityAt) {
		t.Fatalf("manual unread: %+v", main)
	}
	if item(t, s, "edit").Unread || item(t, s, "retry").Unread {
		t.Fatal("changed a sibling's read state")
	}
	run(t, s, "main", "main-run")
	run(t, s, "edit", "edit-run")
	if err := NewAckRuns(s, s.Bind).Do(ctx, alice, "t", []kernel.RunID{"main-run"}); err != nil {
		t.Fatal(err)
	}
	if !item(t, s, "main").Unread {
		t.Fatal("automatic receipt removed the manual mark")
	}
	if err := NewMarkRead(s, s.Bind).Ended(ctx, alice, "main"); err != nil {
		t.Fatal(err)
	}
	if main := item(t, s, "main"); main.Unread || main.ManualUnread || len(main.UnreadRuns) != 0 {
		t.Fatalf("manual read: %+v", main)
	}
	if !item(t, s, "edit").Unread {
		t.Fatal("read cleared a sibling's run")
	}
	// A repeated unread mark writes nothing; a read to a mark below the
	// receipt's clears the flag and moves the tree once.
	if err := NewMarkUnread(s, s.Bind).Do(ctx, alice, "main"); err != nil {
		t.Fatal(err)
	}
	marked := s.version("o", "t")
	if err := NewMarkUnread(s, s.Bind).Do(ctx, alice, "main"); err != nil || s.version("o", "t") != marked {
		t.Fatalf("repeated unread: %v, version %d, want %d", err, s.version("o", "t"), marked)
	}
	if err := NewMarkRead(s, s.Bind).Do(ctx, alice, "main", 0); err != nil {
		t.Fatal(err)
	}
	if main := item(t, s, "main"); main.ManualUnread || main.Unread || s.version("o", "t") != marked+1 {
		t.Fatalf("read below the mark: %+v, version %d, want %d", main, s.version("o", "t"), marked+1)
	}
	mustProject(t, s, domain.RunStarted{Branch: "main", Run: "next"})
	if err := NewMarkRead(s, s.Bind).Ended(ctx, alice, "main"); err != nil {
		t.Fatal(err)
	}
	mustProject(t, s, domain.RunEnded{Branch: "main", Run: "next", Outcome: domain.OutcomeFailed})
	if main := item(t, s, "main"); !main.Unread || len(main.UnreadRuns) != 1 || main.UnreadRuns[0].Status != domain.RunFailed {
		t.Fatalf("read while running acknowledged the later result: %+v", main)
	}
}

// AckRuns acknowledges only the named ended runs, never an open one; it
// answers ErrEntryNotFound for another owner's or an unknown tree.
func TestAckRuns(t *testing.T) {
	t.Parallel()
	s := readTree(t)
	ctx := context.Background()
	run(t, s, "edit", "e1")
	run(t, s, "retry", "r1")
	mustProject(t, s, domain.RunStarted{Branch: "main", Run: "open"})
	version := s.version("o", "t")
	if err := NewAckRuns(s, s.Bind).Do(ctx, alice, "t", []kernel.RunID{"e1", "open", "unknown"}); err != nil {
		t.Fatal(err)
	}
	if item(t, s, "edit").Unread || !item(t, s, "retry").Unread || s.version("o", "t") != version+1 {
		t.Fatalf("edit %v retry %v version %d", item(t, s, "edit").Unread, item(t, s, "retry").Unread, s.version("o", "t"))
	}
	if err := NewAckRuns(s, s.Bind).Do(ctx, alice, "t", []kernel.RunID{"e1"}); err != nil || s.version("o", "t") != version+1 {
		t.Fatalf("repeated ack: %v version %d", err, s.version("o", "t"))
	}
	for _, c := range []struct {
		p    kernel.Principal
		tree kernel.TreeID
	}{{kernel.Principal{Owner: "bob"}, "t"}, {alice, "nope"}} {
		if err := NewAckRuns(s, s.Bind).Do(ctx, c.p, c.tree, []kernel.RunID{"r1"}); !errors.Is(err, domain.ErrEntryNotFound) {
			t.Errorf("ack %+v %s: %v", c.p, c.tree, err)
		}
	}
}

// 钉待定行为：F:conversation#5 — acknowledging a run acknowledges every run
// that ended before it, named or not, since the read mark is a high-water
// mark; whether an earlier run the client never showed should count as read
// is undecided, so only today's behavior is pinned.
func TestAckRunsAcknowledgesEarlierRunsToo(t *testing.T) {
	t.Parallel()
	s := readTree(t)
	run(t, s, "edit", "first")
	run(t, s, "edit", "second")
	run(t, s, "edit", "third")
	if got := len(item(t, s, "edit").UnreadRuns); got != 3 {
		t.Fatalf("%d unread runs before the ack, want 3", got)
	}
	if err := NewAckRuns(s, s.Bind).Do(context.Background(), alice, "t", []kernel.RunID{"second"}); err != nil {
		t.Fatal(err)
	}
	left := item(t, s, "edit").UnreadRuns
	if len(left) != 1 || left[0].Run != "third" {
		t.Fatalf("unread runs after acknowledging the second: %+v, want only the third", left)
	}
}
