package domain

import (
	"errors"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/mochyai/mochy/internal/kernel"
)

func TestValidateRelPath(t *testing.T) {
	valid := []string{
		"global/summary.md",
		"global/cards/go-style.md",
		"sections/work-mochy/summary.md",
		"sections/work-mochy/cards/db-store.md",
		"summary.md",
	}
	for _, p := range valid {
		if err := ValidateRelPath(p); err != nil {
			t.Errorf("ValidateRelPath(%q) = %v, want nil", p, err)
		}
	}

	invalid := []string{
		"",
		"/",
		"/abs/path.md",
		"global/",
		"memory:/global/summary.md",
		"space:/.agents/memories/global/summary.md",
		"space:/.agents/memories/global/summary.md",
		"attachment://abc",
		"../escape.md",
		"global/../secret.md",
		"global/./summary.md",
		"global//summary.md",
		"global\\summary.md",
		"global/bad\x00.md",
		".",
		"..",
	}
	for _, p := range invalid {
		if err := ValidateRelPath(p); !errors.Is(err, ErrInvalidRelPath) {
			t.Errorf("ValidateRelPath(%q) = %v, want ErrInvalidRelPath", p, err)
		}
	}
}

func TestForkCursorDualSegment(t *testing.T) {
	owner := kernel.OwnerID("u1")
	parent := &Cursor{
		Owner:         owner,
		ScopeID:       DefaultScopeID,
		BranchID:      "parent",
		BranchUpToSeq: 10,
		ResetEpoch:    3,
	}

	// Fork at seq 6 when parent extracted up to 10: clamp inherited to 6, child starts at 0.
	c1 := ForkCursor(parent, owner, "", "child1", "parent", 6, 3)
	if c1.ScopeID != DefaultScopeID {
		t.Fatalf("ScopeID = %q, want %q", c1.ScopeID, DefaultScopeID)
	}
	if c1.InheritedParentBranch != "parent" || c1.InheritedUpToSeq != 6 || c1.BranchUpToSeq != 0 {
		t.Fatalf("unexpected child1 cursor: %+v", c1)
	}

	// Fork at seq 15 when parent only extracted up to 10: inherited stays 10.
	c2 := ForkCursor(parent, owner, "s1", "child2", "parent", 15, 3)
	if c2.InheritedUpToSeq != 10 || c2.BranchUpToSeq != 0 {
		t.Fatalf("unexpected child2 cursor: %+v", c2)
	}

	// Across a reset epoch mismatch, stale coverage does not propagate.
	c3 := ForkCursor(parent, owner, "s1", "child3", "parent", 8, 4)
	if c3.InheritedUpToSeq != 0 || c3.BranchUpToSeq != 0 || c3.ResetEpoch != 4 {
		t.Fatalf("unexpected child3 cursor: %+v", c3)
	}

	// Nil parent starts clean.
	c4 := ForkCursor(nil, owner, "s1", "child4", "parent", 8, 4)
	if c4.InheritedUpToSeq != 0 || c4.BranchUpToSeq != 0 || c4.InheritedParentBranch != "parent" {
		t.Fatalf("unexpected child4 cursor: %+v", c4)
	}

	// Closed status always propagates across forks, even across reset epochs.
	closedParent := &Cursor{Owner: owner, ScopeID: "s1", BranchID: "p-closed", Closed: true, ResetEpoch: 1}
	c5 := ForkCursor(closedParent, owner, "s1", "child5", "p-closed", 4, 2)
	if !c5.Closed {
		t.Fatalf("closed parent did not propagate Closed=true to child: %+v", c5)
	}
}

// A card another card supersedes never reaches the front page, however hot.
func TestSelectActiveCardsLeavesOutSupersededCards(t *testing.T) {
	now := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	old := CardEntry{RelPath: "global/cards/old.md", Card: Card{ID: "c-old", UpdatedAt: now}}
	fix := CardEntry{RelPath: "global/cards/new.md", Card: Card{ID: "c-new", UpdatedAt: now, Supersedes: []string{"c-old"}}}
	self := CardEntry{RelPath: "global/cards/self.md", Card: Card{ID: "c-self", UpdatedAt: now, Supersedes: []string{"c-self"}}}
	stats := map[string]CardStats{old.RelPath: {LastUsedAt: &now, CreatedAt: now}}
	got := SelectActiveCards([]CardEntry{old, fix, self}, stats, now, 10)
	var paths []string
	for _, c := range got {
		paths = append(paths, c.RelPath)
	}
	if slices.Contains(paths, old.RelPath) || !slices.Contains(paths, fix.RelPath) || !slices.Contains(paths, self.RelPath) {
		t.Fatalf("front page = %v, want the correction and the self-referencing card without the superseded one", paths)
	}
}

// A first line over the budget is cut to what the token estimate allows,
// CJK text included.
func TestTrimToBudgetCutsALongLineByTheEstimate(t *testing.T) {
	for _, line := range []string{strings.Repeat("记", 5000), strings.Repeat("a", 20000)} {
		got := trimToBudget(line, 2000, 10)
		if n := EstimateTokens(got); n > 2000 || n < 1990 {
			t.Fatalf("cut line estimates %d tokens, want just within 2000", n)
		}
		if !utf8.ValidString(got) {
			t.Fatal("cut line is not valid UTF-8")
		}
	}
}
