package domain

import (
	"strings"
	"testing"
	"time"
)

func TestCardRoundTripAndValidation(t *testing.T) {
	now := time.Date(2026, 11, 20, 10, 0, 0, 0, time.UTC)
	c := Card{
		ID:      "c-go-style",
		Title:   "Go Style Preferences",
		Summary: "Prefers table-driven tests and explicit error handling.",
		Dimensions: CardDimensions{
			Topic:  []string{"go", "testing"},
			Kind:   "preference",
			Period: "2026-11",
		},
		Sources: []CardSource{
			{TreeID: "t1", BranchID: "b1", FromSeq: 2, ToSeq: 8, At: now.Format(time.RFC3339)},
			{TreeID: "t2", BranchID: "b2", FromSeq: 3, ToSeq: 5, NodeID: "n9", Idx: 0, HasAttach: true},
		},
		Links:      []string{"sections/work-mochy/cards/arch.md"},
		Supersedes: []string{"c-old-style"},
		Origin:     OriginExplicit,
		Pinned:     true,
		UpdatedAt:  now,
		Body:       "Always run tests with -race.",
	}
	raw, err := FormatCard(c)
	if err != nil {
		t.Fatalf("FormatCard: %v", err)
	}
	if strings.Contains(string(raw), "<!--") {
		t.Fatalf("card contains HTML comment: %s", raw)
	}
	got, err := ParseCard(raw)
	if err != nil {
		t.Fatalf("ParseCard: %v", err)
	}
	if got.ID != c.ID || got.Title != c.Title || got.Summary != c.Summary || !got.Pinned || got.Origin != OriginExplicit {
		t.Fatalf("parsed card mismatch: %+v", got)
	}
	if len(got.Sources) != 2 || got.Sources[0].BranchID != "b1" || got.Sources[1].NodeID != "n9" {
		t.Fatalf("parsed sources mismatch: %+v", got.Sources)
	}
	if len(got.Links) != 1 || got.Links[0] != "sections/work-mochy/cards/arch.md" {
		t.Fatalf("parsed links mismatch: %+v", got.Links)
	}
	if len(got.Supersedes) != 1 || got.Supersedes[0] != "c-old-style" {
		t.Fatalf("parsed supersedes mismatch: %+v", got.Supersedes)
	}

	// Reject oversized card (> 16 KiB).
	big := c
	big.Body = strings.Repeat("a", MaxCardBytes+10)
	if _, err := FormatCard(big); err == nil {
		t.Fatal("expected error for >16KiB card")
	}
	// Reject pseudo-URI in links or sources.
	badLink := c
	badLink.Links = []string{"memory:/global/cards/foo.md"}
	if _, err := FormatCard(badLink); err == nil {
		t.Fatal("expected error for pseudo-URI link")
	}
	badSrc := c
	badSrc.Sources = []CardSource{{TreeID: "space:/t1", BranchID: "b1", FromSeq: 1, ToSeq: 2}}
	if _, err := FormatCard(badSrc); err == nil {
		t.Fatal("expected error for pseudo-URI source")
	}
}

func TestSummarySelectionMarkerlessDiffAndBudgets(t *testing.T) {
	now := time.Date(2026, 11, 20, 12, 0, 0, 0, time.UTC)
	old := now.Add(-30 * 24 * time.Hour)
	recent := now.Add(-12 * time.Hour)

	cards := []CardEntry{
		{RelPath: "global/cards/hidden.md", Card: Card{ID: "c-0", Title: "Hidden", Summary: "hidden", UpdatedAt: recent, FrontpageHidden: true}},
		{RelPath: "global/cards/pinned.md", Card: Card{ID: "c-1", Title: "Pinned", Summary: "pinned card", UpdatedAt: old, Pinned: true}},
		{RelPath: "global/cards/hot.md", Card: Card{ID: "c-2", Title: "Hot", Summary: "frequently read", UpdatedAt: old}},
		{RelPath: "global/cards/brand-new.md", Card: Card{ID: "c-3", Title: "Brand New", Summary: "created today", UpdatedAt: recent}},
		{RelPath: "global/cards/cold.md", Card: Card{ID: "c-4", Title: "Cold", Summary: "old and unused", UpdatedAt: old}},
	}
	stats := map[string]CardStats{
		"global/cards/hot.md":       {LastUsedAt: &now, CreatedAt: old},
		"global/cards/brand-new.md": {CreatedAt: recent},
		"global/cards/cold.md":      {LastUsedAt: &old, CreatedAt: old},
	}

	selected := SelectActiveCards(cards, stats, now, 3)
	if len(selected) != 3 {
		t.Fatalf("selected len = %d, want 3", len(selected))
	}
	if selected[0].RelPath != "global/cards/pinned.md" {
		t.Fatalf("slot 0 = %s, want pinned", selected[0].RelPath)
	}
	seenPaths := map[string]bool{}
	for _, s := range selected {
		seenPaths[s.RelPath] = true
		if s.RelPath == "global/cards/hidden.md" {
			t.Fatal("frontpage_hidden card leaked into Active Cards")
		}
	}
	if !seenPaths["global/cards/hot.md"] || !seenPaths["global/cards/brand-new.md"] {
		t.Fatalf("expected hot and recent brand-new card in selection, got %v", seenPaths)
	}

	baseline := RenderSummary(selected, SummaryMaxTokens, SummaryMaxLines)
	if strings.Contains(baseline, "<!--") {
		t.Fatalf("summary must be markerless (zero HTML comments): %s", baseline)
	}

	// Epoch assembly enforces <= 5200 tokens and <= 200 lines.
	hugeGlobal := strings.Repeat("- core fact line\n", 150)
	assembled := AssembleEpochSummary(hugeGlobal, []SectionInfo{{Name: "work", Description: "Mochy backend"}}, nil, writableGuide(), true, RecentSessions{})
	if EstimateTokens(assembled) > EpochMaxTokens || countLines(assembled) > EpochMaxLines {
		t.Fatalf("epoch assembly exceeded budget: tokens=%d lines=%d", EstimateTokens(assembled), countLines(assembled))
	}
	if !strings.Contains(assembled, AvailableSectionsHeading) || !strings.Contains(assembled, "sections/work/summary.md") {
		t.Fatalf("missing Available Sections in epoch: %s", assembled)
	}
}

func TestSchedulingCoarseningAndPreRecallHelpers(t *testing.T) {
	if IdleDelay != 60*time.Minute {
		t.Fatalf("IdleDelay = %v, want 60m", IdleDelay)
	}
	if PickBatchOrder(1) || PickBatchOrder(2) || PickBatchOrder(3) || !PickBatchOrder(4) {
		t.Fatal("PickBatchOrder anti-starvation cadence mismatch")
	}
}

// An oversized global summary is cut to fit; the sections list and the access
// guide keep their place at the end of the Epoch block.
func TestEpochKeepsSectionsAndGuideOverAHugeSummary(t *testing.T) {
	huge := strings.Repeat("- core fact line that is long enough to cost tokens\n", 400)
	guide := writableGuide()
	got := AssembleEpochSummary(huge, []SectionInfo{{Name: "work", Description: "backend"}}, nil, guide, true, RecentSessions{})
	if EstimateTokens(got) > EpochMaxTokens || countLines(got) > EpochMaxLines {
		t.Fatalf("epoch over budget: tokens=%d lines=%d", EstimateTokens(got), countLines(got))
	}
	if !strings.Contains(got, "sections/work/summary.md") || !strings.HasSuffix(got, guide) {
		t.Fatalf("sections list or guide cut from the epoch block:\n%s", got[max(0, len(got)-600):])
	}
	if !strings.HasPrefix(got, "- core fact line") {
		t.Fatalf("epoch block does not start with the summary's leading facts")
	}
}

// Sources written as a flow list of maps are read like the block form, so a
// card's provenance does not depend on the YAML style.
func TestCardFlowStyleSources(t *testing.T) {
	raw := "---\nid: c-x\ntitle: X\nsummary: x\nsources: [{tree_id: t1, branch_id: b1, from_seq: 2, to_seq: 5}, {branch_id: b2}]\n---\nbody\n"
	c, err := ParseCard([]byte(raw))
	if err != nil {
		t.Fatal(err)
	}
	if len(c.Sources) != 2 || c.Sources[0].BranchID != "b1" || c.Sources[0].ToSeq != 5 || c.Sources[1].BranchID != "b2" {
		t.Fatalf("sources = %+v", c.Sources)
	}
}

// The deployment's default memory model is the previous release's
// consolidation model, else its extract model.
func TestDefaultMemoryModel(t *testing.T) {
	for _, c := range []struct{ extract, consolidate, want string }{
		{"", "", ""}, {"x", "", "x"}, {"x", "c", "c"}, {"", "c", "c"},
	} {
		if got := (Config{ExtractModel: c.extract, ConsolidationModel: c.consolidate}).DefaultMemoryModel(); got != c.want {
			t.Fatalf("DefaultMemoryModel(%q, %q) = %q, want %q", c.extract, c.consolidate, got, c.want)
		}
	}
}
