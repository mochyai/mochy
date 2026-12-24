package app

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/activity/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/msg/wire"
	"github.com/mochyai/mochy/internal/store"
)

var t0 = time.Date(2026, 10, 30, 12, 0, 0, 0, time.UTC)

func fork(o kernel.OwnerID, tree kernel.TreeID, b kernel.BranchID, origin domain.Origin) domain.BranchForked {
	return domain.BranchForked{Branch: b, Owner: o, Tree: tree, Origin: origin, At: t0}
}

func forkAt(o kernel.OwnerID, tree kernel.TreeID, b, parent kernel.BranchID, at kernel.Seq) domain.BranchForked {
	f := fork(o, tree, b, domain.OriginUser)
	f.Parent, f.ForkAt = parent, wire.NodeRef{Branch: parent, Seq: at}
	return f
}

// say is one visible node at seq head; its message number is head.
func say(b kernel.BranchID, head kernel.Seq, role, text string, at time.Time) domain.MessageCommitted {
	return domain.MessageCommitted{Branch: b, Head: head, At: at,
		Nodes: []wire.CommittedNode{{No: int64(head), Role: wire.Role(role), Visible: true, Preview: text}}}
}

// listed is a root branch with one message: a fork and a commit.
func listed(o kernel.OwnerID, tree kernel.TreeID, b kernel.BranchID) []domain.Fact {
	return []domain.Fact{fork(o, tree, b, domain.OriginUser), say(b, 1, "user", "hi "+string(b), t0)}
}

func facts(groups ...[]domain.Fact) []domain.Fact { return slices.Concat(groups...) }

func mustProject(t *testing.T, s *fakeStore, facts ...domain.Fact) {
	t.Helper()
	if err := s.apply(facts...); err != nil {
		t.Fatal(err)
	}
}

// One writer Tx bumps each tree it changed once, however many changes it
// made, and registers one Hint per tree.
func TestApplyBumpsEachTreeOnce(t *testing.T) {
	t.Parallel()
	s := newFakeStore()
	mustProject(t, s,
		fork("o", "t", "b", domain.OriginUser),
		domain.RunStarted{Branch: "b", Run: "r1", At: t0},
		say("b", 1, "assistant", "hi", t0.Add(time.Second)),
		domain.QuestionAsked{Question: "q1", RootRun: "r1", RootBranch: "b"},
		domain.RunStarted{Branch: "b", Run: "r1"}, // duplicate: no change
	)
	if v := s.version("o", "t"); v != 1 || !slices.Equal(s.hints, []hint{{"o", "t"}}) {
		t.Fatalf("version = %d, hints = %v; want 1 and one hint", v, s.hints)
	}
	e := s.entries["b"]
	if domain.Status(e) != domain.StatusAwaitingInput || e.Preview.Text != "hi" || !e.Listed {
		t.Fatalf("entry = %+v", e)
	}
	mustProject(t, s, domain.RunStarted{Branch: "b", Run: "r1"})
	if v := s.version("o", "t"); v != 1 || len(s.hints) != 1 {
		t.Fatalf("a change that changes nothing bumped: version %d hints %v", v, s.hints)
	}
}

// Changes on a branch with no row write nothing (D-act-12). A delegated
// branch is projected like any other, so the list can mark it.
func TestApplyLateChangesAndDelegation(t *testing.T) {
	t.Parallel()
	s := newFakeStore()
	mustProject(t, s, domain.RunEnded{Branch: "gone", Run: "r9"}, say("gone", 1, "user", "x", t0))
	if len(s.entries) != 0 || len(s.trees) != 0 || len(s.hints) != 0 {
		t.Fatalf("late changes wrote: entries %v trees %v hints %v", s.entries, s.trees, s.hints)
	}
	sub := fork("o", "t", "sub", domain.OriginDelegation)
	sub.Spawn = &domain.Spawn{Task: "Explore auth"}
	mustProject(t, s, sub, say("sub", 1, "user", "verify", t0))
	if e := s.entries["sub"]; !e.Listed || e.Title != "Explore auth" {
		t.Fatalf("delegated entry %+v", e)
	}
}

// One change can relist other rows of its tree; the tree takes one Bump.
func TestApplyRelistsTheTree(t *testing.T) {
	t.Parallel()
	s := newFakeStore()
	mustProject(t, s, listed("o", "t", "main")...)
	mustProject(t, s, forkAt("o", "t", "grown", "main", 1), say("grown", 1, "user", "u2", t0))
	if s.entries["main"].Listed || !s.entries["grown"].Listed || s.version("o", "t") != 2 {
		t.Fatalf("main %+v grown %+v version %d", s.entries["main"], s.entries["grown"], s.version("o", "t"))
	}
	mustProject(t, s, domain.BranchDeleted{Branch: "grown"})
	if !s.entries["main"].Listed || s.version("o", "t") != 3 {
		t.Fatalf("after delete main %+v version %d", s.entries["main"], s.version("o", "t"))
	}
}

// A deleted tree loses its rows, their receipts and its version row; other
// trees are untouched, and a change after it in the same Tx folds into
// nothing.
func TestApplyTreeDeleted(t *testing.T) {
	t.Parallel()
	s := newFakeStore()
	mustProject(t, s, facts(listed("o", "t", "a"), listed("o", "t", "b"), listed("o", "t2", "c"))...)
	if err := NewMarkUnread(s, s.Bind).Do(t.Context(), kernel.Principal{Owner: "o"}, "a"); err != nil {
		t.Fatal(err)
	}
	s.hints = nil
	mustProject(t, s, domain.TreeDeleted{Tree: "t", Owner: "o"}, domain.RunStarted{Branch: "a", Run: "r"})
	if _, ok := s.entries["c"]; !ok || len(s.entries) != 1 {
		t.Fatalf("entries = %v; want only c", s.entries)
	}
	if _, ok := s.receipts[receiptKey{"o", "a"}]; ok {
		t.Fatal("receipt of removed branch kept")
	}
	if _, ok := s.trees[treeKey{"o", "t"}]; ok || s.version("o", "t2") != 1 || !slices.Equal(s.hints, []hint{{"o", "t"}}) {
		t.Fatalf("trees = %v hints = %v; want t dropped, t2 at 1, one hint for t", s.trees, s.hints)
	}
}

func TestApplyPerTree(t *testing.T) {
	t.Parallel()
	s := newFakeStore()
	mustProject(t, s, fork("o1", "t1", "a", domain.OriginUser), fork("o2", "t2", "b", domain.OriginUser),
		domain.TitleSet{Branch: "a", Title: "A"})
	if s.version("o1", "t1") != 1 || s.version("o2", "t2") != 1 {
		t.Fatalf("versions = %d, %d", s.version("o1", "t1"), s.version("o2", "t2"))
	}
	if !slices.Equal(s.hints, []hint{{"o1", "t1"}, {"o2", "t2"}}) {
		t.Fatalf("hints = %v", s.hints)
	}
}

func TestApplyQuestionRoutesToRootBranch(t *testing.T) {
	t.Parallel()
	s := newFakeStore()
	mustProject(t, s, fork("o", "t", "root", domain.OriginUser), fork("o", "t", "sub", domain.OriginDelegation),
		domain.RunStarted{Branch: "root", Run: "r1"},
		domain.QuestionAsked{Question: "q", RootRun: "r1", RootBranch: "root"})
	if got := s.entries["root"].PendingQuestions; !slices.Equal(got, []domain.QuestionID{"q"}) {
		t.Fatalf("pending = %v", got)
	}
}

// An error from the list fails the whole write: nothing of it stays.
func TestApplyErrorRollsBack(t *testing.T) {
	t.Parallel()
	s := newFakeStore()
	s.failBump = errors.New("boom")
	if err := s.apply(fork("o", "t", "b", domain.OriginUser)); err == nil {
		t.Fatal("Apply succeeded with a failing Bump")
	}
	if len(s.entries) != 0 || len(s.trees) != 0 || len(s.hints) != 0 {
		t.Fatalf("rolled back Tx left state: %v %v %v", s.entries, s.trees, s.hints)
	}
	s.failBump = nil
	mustProject(t, s, fork("o", "t", "b", domain.OriginUser))
	if s.version("o", "t") != 1 {
		t.Fatalf("retry version = %d", s.version("o", "t"))
	}
}

// A memory maintenance branch is never projected into activity_entries or
// activity_trees and publishes no tree hints across its entire lifecycle.
func TestApplySkipsMemoryMaintenanceBranch(t *testing.T) {
	t.Parallel()
	s := newFakeStore()
	mustProject(t, s,
		fork("o", "tm", "m1", domain.OriginHidden),
		domain.RunStarted{Branch: "m1", Run: "r1", At: t0},
		say("m1", 1, "user", "maintain", t0),
		domain.TitleSet{Branch: "m1", Title: "internal"},
		domain.RunEnded{Branch: "m1", Run: "r1", Outcome: domain.OutcomeCompleted},
	)
	if len(s.entries) != 0 || len(s.trees) != 0 || len(s.hints) != 0 {
		t.Fatalf("maintenance projection wrote state: entries=%v trees=%v hints=%v", s.entries, s.trees, s.hints)
	}
	mustProject(t, s, domain.BranchDeleted{Branch: "m1"}, domain.TreeDeleted{Tree: "tm", Owner: "o"})
	if len(s.entries) != 0 || len(s.trees) != 0 || len(s.hints) != 0 {
		t.Fatalf("maintenance deletion wrote state: entries=%v trees=%v hints=%v", s.entries, s.trees, s.hints)
	}

	// Listing.TagBranchOrigin rewrites a user-origin fork in the same Tx so
	// root creation on a hidden maintenance tree writes zero rows.
	err := s.InTx(t.Context(), func(ctx context.Context, tx store.Tx) error {
		l := Binder(s.Bind).Begin(tx)
		l.TagBranchOrigin("m2", domain.OriginHidden)
		l.Add(fork("o", "tm2", "m2", domain.OriginUser), say("m2", 1, "user", "hidden", t0))
		return l.Flush(ctx)
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(s.entries) != 0 || len(s.trees) != 0 || len(s.hints) != 0 {
		t.Fatalf("tagged maintenance branch wrote state: entries=%v trees=%v hints=%v", s.entries, s.trees, s.hints)
	}
}

// RunStarted / RunEnded facts targeting an unregistered (hidden) branch are
// always no-ops and never materialize rows or tree versions.
func TestUnregisteredBranchRunFactsAreNoop(t *testing.T) {
	t.Parallel()
	s := newFakeStore()
	mustProject(t, s,
		domain.RunStarted{Branch: "unregistered-hidden", Run: "r1", At: t0},
		domain.RunEnded{Branch: "unregistered-hidden", Run: "r1", Outcome: domain.OutcomeCompleted},
	)
	if len(s.entries) != 0 || len(s.trees) != 0 || len(s.hints) != 0 {
		t.Fatalf("unregistered branch run facts wrote state: entries=%v trees=%v hints=%v", s.entries, s.trees, s.hints)
	}
}
