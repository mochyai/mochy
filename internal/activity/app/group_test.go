package app

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/mochyai/mochy/internal/activity/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/msg/wire"
)

// node commits one message of b at seq head with message number no.
func node(b kernel.BranchID, head kernel.Seq, no int64, role, text string) domain.MessageCommitted {
	n := wire.CommittedNode{No: no, Role: wire.Role(role), Visible: true, Preview: text, Turn: role == "user"}
	return domain.MessageCommitted{Branch: b, Head: head, At: t0, Nodes: []wire.CommittedNode{n}}
}

// lineTree: main asks one question (1, 2) and goes on for three turns
// (3-8); work forks after the first answer and has two turns (9-12).
func lineTree(t *testing.T, s *fakeStore) {
	t.Helper()
	fs := []domain.Fact{fork("o", "t", "main", domain.OriginUser), domain.TitleSet{Branch: "main", Title: "tree"}}
	for i := range int64(8) {
		role := []string{"user", "assistant"}[i%2]
		fs = append(fs, node("main", kernel.Seq(i+1), i+1, role, "m"))
	}
	work := forkAt("o", "t", "work", "main", 2)
	work.AtNo = 2
	fs = append(fs, work, domain.TitleSet{Branch: "work", Title: "tree"},
		node("work", 1, 9, "user", "work one"), node("work", 2, 10, "assistant", "a"),
		node("work", 3, 11, "user", "work two"), node("work", 4, 12, "assistant", "a"))
	mustProject(t, s, fs...)
}

func itemsOf(s domain.Snapshot) map[kernel.BranchID]domain.ListItem {
	out := map[kernel.BranchID]domain.ListItem{}
	for _, tr := range s.Trees {
		for _, it := range tr.Items {
			out[it.Branch] = it
		}
	}
	return out
}

func snapshotOf(t *testing.T, s *fakeStore) domain.Snapshot {
	t.Helper()
	res, err := NewGetList(s).Do(context.Background(), alice)
	if err != nil {
		t.Fatalf("snapshot %+v %v", res, err)
	}
	return res
}

// A third user turn on a branch regroups its tree in the same write: the
// branch becomes a line of its own, titled after its first turn, and the
// tree's line keeps its key; one more turn keeps the new key. The tree
// goes whole, so its other entries carry their lines as read.
func TestThirdTurnRegroupsTheTree(t *testing.T) {
	t.Parallel()
	s := newFakeStore()
	lineTree(t, s)
	before := snapshotOf(t, s)
	if m, w := itemsOf(before)["main"], itemsOf(before)["work"]; m.Group != "0" || !m.Primary || w.Group != "0" || w.Primary {
		t.Fatalf("before: main %q %v, work %q %v", m.Group, m.Primary, w.Group, w.Primary)
	}
	mustProject(t, s, node("work", 5, 13, "user", "work three"))
	now := snapshotOf(t, s)
	w := itemsOf(now)["work"]
	if w.Group != "9" || !w.Primary || domain.DisplayTitle(w.Entry) != "work one" {
		t.Fatalf("work after: %q %v %q", w.Group, w.Primary, domain.DisplayTitle(w.Entry))
	}
	if m := itemsOf(now)["main"]; m.Group != "0" || !m.Primary || m.Title != "tree" {
		t.Fatalf("main after: %q %v %q", m.Group, m.Primary, m.Title)
	}
	if now.Trees[0].Version != before.Trees[0].Version+1 {
		t.Fatalf("version %d -> %d, want one bump", before.Trees[0].Version, now.Trees[0].Version)
	}
	mustProject(t, s, node("work", 6, 14, "assistant", "a"), node("work", 7, 15, "user", "work four"))
	if w := itemsOf(snapshotOf(t, s))["work"]; w.Group != "9" || !w.Primary {
		t.Fatalf("work grown: %q %v", w.Group, w.Primary)
	}
}

// Row 59: an entry folded into a line stays listed while it runs and once
// its result is unread.
func TestFoldedEntryStaysVisible(t *testing.T) {
	t.Parallel()
	s := newFakeStore()
	lineTree(t, s)
	mustProject(t, s, domain.RunStarted{Branch: "work", Run: "r1", At: t0})
	w, ok := itemsOf(snapshotOf(t, s))["work"]
	if !ok || w.Group != "0" || w.Primary || w.ActiveRunID != "r1" {
		t.Fatalf("running: listed %v %+v", ok, w)
	}
	mustProject(t, s, domain.RunEnded{Branch: "work", Run: "r1", Outcome: domain.OutcomeCompleted})
	w, ok = itemsOf(snapshotOf(t, s))["work"]
	if !ok || w.Group != "0" || w.Primary || !w.Unread {
		t.Fatalf("unread: listed %v %+v", ok, w)
	}
}

// Row 38: a delegated entry carries neither group nor primary, and
// primary=false is left out.
func TestItemViewOmitsGroupAndPrimary(t *testing.T) {
	t.Parallel()
	s := newFakeStore()
	lineTree(t, s)
	sub := domain.BranchForked{Branch: "sub", Owner: "o", Tree: "t", Origin: domain.OriginDelegation,
		Spawn: &domain.Spawn{Task: "Explore auth"}, At: t0}
	mustProject(t, s, sub, node("sub", 1, 20, "user", "go"))
	items := itemsOf(snapshotOf(t, s))
	for _, c := range []struct {
		branch      kernel.BranchID
		has, hasnot []string
	}{
		{"sub", nil, []string{`"group"`, `"primary"`}},
		{"work", []string{`"group":"0"`}, []string{`"primary"`}},
		{"main", []string{`"group":"0"`, `"primary":true`, `"title":"tree"`}, nil},
	} {
		raw, err := json.Marshal(ItemView(items[c.branch]))
		if err != nil {
			t.Fatal(err)
		}
		for _, k := range c.has {
			if !strings.Contains(string(raw), k) {
				t.Errorf("%s: %s lacks %s", c.branch, raw, k)
			}
		}
		for _, k := range c.hasnot {
			if strings.Contains(string(raw), k) {
				t.Errorf("%s: %s has %s", c.branch, raw, k)
			}
		}
	}
}
