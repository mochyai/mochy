package domain

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

func TestRenderRecentSessionsBudgetAndSanitization(t *testing.T) {
	now := time.Date(2026, 12, 13, 10, 32, 0, 0, time.UTC)
	items := make([]RecentSession, 0, 10)
	for i := range 10 {
		items = append(items, RecentSession{
			SessionID: fmt.Sprintf("b-%02d", i),
			Title:     fmt.Sprintf("Line1\nLine2\tSession %d %s", i, strings.Repeat("x", 80)),
			UpdatedAt: now.Add(-time.Duration(i) * time.Minute),
			FromSeq:   2,
			ToSeq:     int64(20 + i),
			Updated:   i%2 == 1,
		})
	}
	out := RenderRecentSessions(items, false, RecentSessionsMaxTokens, RecentSessionsMaxLines)
	if !strings.Contains(out, RecentSessionsHeading) {
		t.Fatalf("missing heading: %s", out)
	}
	if !strings.Contains(out, "more sessions omitted") {
		t.Fatalf("expected omission line when > %d items:\n%s", RecentSessionsMaxItems, out)
	}
	if strings.Contains(out, "Line1\nLine2") {
		t.Fatalf("title newlines were not flattened:\n%s", out)
	}
	if lineTokens(out) > RecentSessionsMaxTokens || countLines(out) > RecentSessionsMaxLines {
		t.Fatalf("exceeded recent budget: tokens=%d lines=%d", lineTokens(out), countLines(out))
	}
	if strings.Count(out, "ReadSession(") > RecentSessionsMaxItems {
		t.Fatalf("rendered too many items: %d", strings.Count(out, "ReadSession("))
	}
}

func TestAssembleEpochSummaryWithRecentPreservesGlobalBudget(t *testing.T) {
	now := time.Date(2026, 12, 13, 10, 32, 0, 0, time.UTC)
	recent := RecentSessions{
		Items: []RecentSession{
			{SessionID: "b1", Title: "Memory Wave 1", UpdatedAt: now, FromSeq: 2, ToSeq: 30, Updated: false},
			{SessionID: "b2", Title: "Prod Triage", UpdatedAt: now.Add(-time.Hour), FromSeq: 40, ToSeq: 58, Updated: true},
		},
		More: true,
	}

	hugeGlobal := strings.Repeat("- Fact line with enough words to fill the entire epoch budget quickly.\n", 260)
	guide, _ := ForegroundAccessGuide("", true, true)
	got := AssembleEpochSummary(hugeGlobal, []SectionInfo{{Name: "qqbot", Description: "QQ group bot"}}, nil, guide, true, recent)

	if EstimateTokens(got) > EpochMaxTokens || lineTokens(got) > EpochMaxTokens || countLines(got) > EpochMaxLines {
		t.Fatalf("exceeded epoch cap: whole=%d line=%d lines=%d", EstimateTokens(got), lineTokens(got), countLines(got))
	}
	if !strings.Contains(got, RecentSessionsHeading) || !strings.Contains(got, `ReadSession(session_id: "b1", from_seq: 2, to_seq: 30)`) {
		t.Fatalf("recent sessions tail missing or truncated:\n%s", got)
	}
	if strings.Index(got, "Memory root:") > strings.Index(got, RecentSessionsHeading) {
		t.Fatalf("expected recent sessions block after access guide:\n%s", got)
	}
}
