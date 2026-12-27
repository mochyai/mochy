package domain

import (
	"fmt"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

// Full tailText (ForegroundAccessGuide + a saturated 300-token Available
// Sections list) must stay <= 800 estimated tokens across both cloud and host
// deployments so EpochMaxTokens (5,200) always reserves >= 1,200 tokens for
// pinned sections after global's 3,200-token summary.
func TestTailTextBudgetUnder800Tokens(t *testing.T) {
	var secs []SectionInfo
	for i := range 25 {
		secs = append(secs, SectionInfo{
			Name:        fmt.Sprintf("project-section-%02d", i),
			Description: "Long-lived architecture notes, operational constraints, and conventions for this area.",
		})
	}
	fullMap := sectionMap(secs, secs, true, SectionsListMaxToks, EpochMaxLines)
	if mapToks := lineTokens(fullMap); mapToks > SectionsListMaxToks {
		t.Fatalf("sectionMap exceeded SectionsListMaxToks: %d > %d", mapToks, SectionsListMaxToks)
	}
	for name, root := range map[string]string{
		"cloud": "",
		"host":  "/home/user/.agents/memories",
	} {
		guide, opens := ForegroundAccessGuide(root, true, true)
		if !opens {
			t.Fatalf("%s guide opens = false", name)
		}
		tail := joinBlocks(fullMap, strings.TrimSpace(guide))
		if toks := EstimateTokens(tail); toks > 800 {
			t.Fatalf("%s tailText = %d estimated tokens, want <= 800:\n%s", name, toks, tail)
		}
		if ltoks := lineTokens(tail); ltoks > 800 {
			t.Fatalf("%s tailText lineTokens = %d, want <= 800", name, ltoks)
		}
	}

	// Very long CJK host root + saturated sections directory must still keep
	// tailText <= 800 tokens inside AssembleEpochSummary without starving pinned sections.
	longCJKRoot := "/home/u/" + strings.Repeat("长", 60) + "/.agents/memories"
	longGuide, opens := ForegroundAccessGuide(longCJKRoot, true, true)
	if !opens {
		t.Fatal("long CJK host guide opens = false")
	}
	pinnedSec := SectionInfo{
		Name:        "core-work",
		Description: "Core work rules",
		Summary:     ActiveCardsHeading + "\n" + strings.Repeat("- [Rule](sections/core-work/cards/r.md) — Keep deployments rollback-safe.\n", 8),
	}
	allSecs := append([]SectionInfo{pinnedSec}, secs...)
	globalMax := ActiveCardsHeading + "\n" + strings.Repeat("- [Global](global/cards/g.md) — Primary editor is Neovim with Go LSP and Conventional Commits in English.\n", 30)
	assembled := AssembleEpochSummary(globalMax, allSecs, []string{"core-work"}, longGuide, true, RecentSessions{})
	if toks := EstimateTokens(assembled); toks > EpochMaxTokens {
		t.Fatalf("long CJK root assembled epoch = %d tokens > EpochMaxTokens=%d", toks, EpochMaxTokens)
	}
	if !strings.Contains(assembled, "### Section: core-work") {
		t.Fatalf("long CJK root starved pinned section:\n%s", assembled)
	}
	// Verify dynamic mapBudget caps tailText to <= 800 tokens.
	trimmedGuide := strings.TrimSpace(longGuide)
	dynBudget := min(SectionsListMaxToks, max(800-lineTokens(trimmedGuide), 0))
	dynTail := joinBlocks(sectionMap(allSecs, allSecs, true, dynBudget, EpochMaxLines), trimmedGuide)
	if ltoks := lineTokens(dynTail); ltoks > 800 {
		t.Fatalf("long CJK root dynamic tailText = %d tokens, want <= 800", ltoks)
	}
}

// formatActiveCardLine collapses whitespace/newlines on both Title and Summary,
// escapes ']' in Title to prevent broken Markdown links, soft-truncates long
// summaries to MaxRenderedCardSummaryTokens (110) on valid UTF-8 boundaries
// (including "…"), and guarantees an abnormally huge first card never breaks
// RenderSummary into an empty string.
func TestFormatActiveCardLineSanitizationAndSoftTruncation(t *testing.T) {
	c := CardEntry{
		RelPath: "global/cards/tricky.md",
		Card: Card{
			ID:      "c-tricky",
			Title:   `Line1` + "\r\n" + `Line2` + "\t" + `[Tag] C:\path\` + "\n" + `Extra`,
			Summary: "First sentence.\nSecond\t\tsentence.\r\n" + strings.Repeat("重要规则与约束详情，", 30),
		},
	}
	line := formatActiveCardLine(c)
	if strings.ContainsAny(line, "\r\n\t") {
		t.Fatalf("rendered line contains control whitespace: %q", line)
	}
	if !strings.Contains(line, `\[Tag\] C:\\path\\`) {
		t.Fatalf("rendered line did not escape '\\', '[', and ']' in title: %q", line)
	}
	if !utf8.ValidString(line) {
		t.Fatalf("rendered line is not valid UTF-8: %q", line)
	}
	_, renderedSum, ok := strings.Cut(line, " — ")
	if !ok {
		t.Fatalf("rendered line missing summary separator: %q", line)
	}
	if !strings.HasSuffix(renderedSum, "…") {
		t.Fatalf("oversized summary not soft-truncated with ellipsis: %q", renderedSum)
	}
	if toks := EstimateTokens(renderedSum); toks > MaxRenderedCardSummaryTokens {
		t.Fatalf("rendered summary = %d tokens, want <= %d", toks, MaxRenderedCardSummaryTokens)
	}

	// Abnormally huge first card (5KB title + 10KB summary) must still render a
	// valid non-empty summary without breaking the entire frontpage empty.
	giant := []CardEntry{
		{
			RelPath: "global/cards/giant.md",
			Card: Card{
				ID:      "c-giant",
				Title:   strings.Repeat("超大标题]", 200),
				Summary: strings.Repeat("超长摘要正文内容。", 500),
			},
		},
		{
			RelPath: "global/cards/normal.md",
			Card: Card{
				ID:      "c-normal",
				Title:   "Normal",
				Summary: "Short useful fact.",
			},
		},
	}
	out := RenderSummary(giant, SummaryMaxTokens, SummaryMaxLines)
	if out == "" || !strings.Contains(out, "global/cards/giant.md") || !strings.Contains(out, "global/cards/normal.md") {
		t.Fatalf("RenderSummary dropped giant/normal cards:\n%s", out)
	}
}

// SelectActiveCards enforces maxPinnedSlots = 8: at most 8 pinned cards occupy
// the guaranteed pinned zone, and overflow pinned cards compete fairly by score
// against non-pinned cards in the remaining 16 slots so pinning 24+ cards
// cannot starve active non-pinned rotation.
func TestSelectActiveCardsMaxPinnedSlotsGuardrail(t *testing.T) {
	now := time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)
	var cards []CardEntry
	stats := map[string]CardStats{}
	// 12 pinned cards: first 8 are recent, last 4 are cold (old).
	for i := range 12 {
		rel := fmt.Sprintf("global/cards/pin-%02d.md", i)
		upd := now.Add(-time.Duration(i+1) * time.Hour)
		if i >= 8 {
			upd = now.Add(-120 * 24 * time.Hour)
		}
		cards = append(cards, CardEntry{
			RelPath: rel,
			Card:    Card{ID: fmt.Sprintf("c-pin-%02d", i), Title: rel, Summary: "pinned", Pinned: true, UpdatedAt: upd},
		})
		stats[rel] = CardStats{CreatedAt: upd}
	}
	// 20 active hot non-pinned cards.
	for i := range 20 {
		rel := fmt.Sprintf("global/cards/hot-%02d.md", i)
		upd := now.Add(-time.Duration(i+1) * time.Minute)
		cards = append(cards, CardEntry{
			RelPath: rel,
			Card:    Card{ID: fmt.Sprintf("c-hot-%02d", i), Title: rel, Summary: "hot", Pinned: false, UpdatedAt: upd},
		})
		stats[rel] = CardStats{CreatedAt: upd}
	}

	got := SelectActiveCards(cards, stats, now, 24)
	if len(got) != 24 {
		t.Fatalf("len(got) = %d, want 24", len(got))
	}
	pinnedCount := 0
	for i, c := range got {
		if i < 8 && !c.Card.Pinned {
			t.Fatalf("slot %d = %s (pinned=false), want top 8 pinned first", i, c.RelPath)
		}
		if c.Card.Pinned {
			pinnedCount++
		}
	}
	if pinnedCount != 8 {
		t.Fatalf("selected %d pinned cards, want exactly 8 (cold overflow pins must lose to hot non-pinned cards)", pinnedCount)
	}
}

// End-to-end full-line budget verification under SummaryMaxTokens = 3200 and
// EpochMaxTokens = 5200: 24 realistic 2-3 sentence hybrid summaries render into
// global/summary.md (~22-24 cards) and leave >= 1,200 tokens for pinned sections.
func TestFullLineBudgetForHybridSummariesAndPinnedSections(t *testing.T) {
	var cards []CardEntry
	for i := range 24 {
		sum := "Primary editor is Neovim with Go LSP and Vim keybindings everywhere. Commits use Conventional Commits in English. Open for plugin setup details."
		if i%2 == 1 {
			sum = "后端强制使用 GOWORK=off 与 Conventional Commits 英文提交，绝不直接推 main 分支。本地开发使用 SQLite，多实例云端使用 PostgreSQL。打开查看详细门禁命令。"
		}
		cards = append(cards, CardEntry{
			RelPath: fmt.Sprintf("global/cards/topic-card-%02d.md", i),
			Card: Card{
				ID:      fmt.Sprintf("c-topic-%02d", i),
				Title:   fmt.Sprintf("Workflow Rule %02d", i),
				Summary: sum,
			},
		})
	}
	rendered := RenderSummary(cards, SummaryMaxTokens, SummaryMaxLines)
	renderedCards := strings.Count(rendered, "\n- [")
	if renderedCards < 22 {
		t.Fatalf("rendered only %d/24 hybrid-summary cards under SummaryMaxTokens=%d (tokens=%d)", renderedCards, SummaryMaxTokens, EstimateTokens(rendered))
	}
	if toks := EstimateTokens(rendered); toks > SummaryMaxTokens {
		t.Fatalf("rendered summary = %d tokens > SummaryMaxTokens=%d", toks, SummaryMaxTokens)
	}

	pinnedBody := ActiveCardsHeading + "\n" + strings.Repeat("- [Pinned Card](sections/work/cards/p.md) — Key production deployment rule for this service.\n", 15)
	secs := []SectionInfo{
		{Name: "work", Description: "Work rules", Summary: pinnedBody},
		{Name: "personal", Description: "Personal notes", Summary: ActiveCardsHeading + "\n- [P](sections/personal/cards/a.md) — Note.\n"},
	}
	guide, _ := ForegroundAccessGuide("", true, true)
	assembled := AssembleEpochSummary(rendered, secs, []string{"work"}, guide, true, RecentSessions{})
	if toks := EstimateTokens(assembled); toks > EpochMaxTokens {
		t.Fatalf("assembled epoch = %d tokens > EpochMaxTokens=%d", toks, EpochMaxTokens)
	}
	if !strings.Contains(assembled, "### Section: work") || !strings.Contains(assembled, "Pinned Card") {
		t.Fatalf("assembled epoch starved pinned section:\n%s", assembled)
	}
}

func TestFirstLineSummary(t *testing.T) {
	if got := FirstLineSummary("", "fb"); got != "fb" {
		t.Fatalf("empty = %q, want fb", got)
	}
	if got := FirstLineSummary("  \r\n## Active Cards\r\n  ", "fb"); got != "fb" {
		t.Fatalf("heading-only = %q, want fb", got)
	}
	if got := FirstLineSummary("# Work notes\n- detail\n", ""); got != "Work notes" {
		t.Fatalf("heading = %q, want Work notes", got)
	}
	if got := FirstLineSummary("## Active Cards\n- [\\[Tag\\] Deploy](sections/w/cards/d.md) — Rollback safe\n", ""); got != "[Tag] Deploy — Rollback safe" {
		t.Fatalf("escaped link = %q", got)
	}
	longLine := "# " + strings.Repeat("a", 200)
	if got := FirstLineSummary(longLine, ""); utf8.RuneCountInString(got) != 140 {
		t.Fatalf("long line runes = %d, want 140", utf8.RuneCountInString(got))
	}
}

func TestSectionDescription(t *testing.T) {
	t.Run("empty and heading-only use fallback", func(t *testing.T) {
		if got := SectionDescription("", "fallback"); got != "fallback" {
			t.Fatalf("empty = %q, want fallback", got)
		}
		if got := SectionDescription("  \r\n## Active Cards\r\n  ", "fb"); got != "fb" {
			t.Fatalf("heading-only = %q, want fb", got)
		}
	})

	t.Run("free-form summaries without ActiveCardsHeading delegate to FirstLineSummary", func(t *testing.T) {
		if got := SectionDescription("# Work notes\n- work fact\n", ""); got != "Work notes" {
			t.Fatalf("heading = %q, want %q", got, "Work notes")
		}
		if got := SectionDescription("Home notes\n- details", ""); got != "Home notes" {
			t.Fatalf("plain = %q, want %q", got, "Home notes")
		}
		if got := SectionDescription("- [Guide](docs/g.md) explains release checklist", ""); got != "Guide explains release checklist" {
			t.Fatalf("free-form link = %q", got)
		}
		// Free-form markdown link list without "## Active Cards" must NOT trigger multi-card mode.
		freeLinkList := "- [First Doc](docs/1.md) — First summary.\n- [Second Doc](docs/2.md) — Second summary.\n"
		if got := SectionDescription(freeLinkList, ""); got != "First Doc — First summary." {
			t.Fatalf("free-form link list = %q, want first line only", got)
		}
		// Legacy inline prose above "## Active Cards" keeps prose first line.
		legacyProse := "# Work notes\n\n## Active Cards\n- [Card A](sections/w/cards/a.md) — A.\n- [Card B](sections/w/cards/b.md) — B.\n"
		if got := SectionDescription(legacyProse, ""); got != "Work notes" {
			t.Fatalf("legacy prose = %q, want Work notes", got)
		}
		longFree := "# " + strings.Repeat("a", 200)
		gotLong := SectionDescription(longFree, "")
		if utf8.RuneCountInString(gotLong) != 140 {
			t.Fatalf("long free-form runes = %d, want 140", utf8.RuneCountInString(gotLong))
		}
	})

	t.Run("single card bullet keeps title and summary up to 140 runes", func(t *testing.T) {
		body := "## Active Cards\n- [Go Runtime](sections/work/cards/go.md) — Uses Go 1.24 with GOWORK=off.\n"
		if got := SectionDescription(body, ""); got != "Go Runtime — Uses Go 1.24 with GOWORK=off." {
			t.Fatalf("single card = %q", got)
		}
		noSum := "## Active Cards\n- [Go Runtime](sections/work/cards/go.md)\n"
		if got := SectionDescription(noSum, ""); got != "Go Runtime" {
			t.Fatalf("title-only card = %q", got)
		}
		dashSep := "## Active Cards\n- [\\[Tag\\] Deploy](sections/work/cards/d.md) - Rollback-safe migrations.\n"
		if got := SectionDescription(dashSep, ""); got != "[Tag] Deploy — Rollback-safe migrations." {
			t.Fatalf("escaped title + hyphen sep = %q", got)
		}
		longSingle := "## Active Cards\n- [Architecture](sections/work/cards/a.md) — " + strings.Repeat("Detailed rule text. ", 15)
		gotSingle := SectionDescription(longSingle, "")
		if !strings.HasSuffix(gotSingle, "…") || utf8.RuneCountInString(gotSingle) > 140 {
			t.Fatalf("long single card = %q (runes=%d)", gotSingle, utf8.RuneCountInString(gotSingle))
		}
	})

	t.Run("multi-card summary leads with top card and appends up to 3 titles within 120 runes", func(t *testing.T) {
		body := strings.Join([]string{
			"## Active Cards",
			"- [Backend Architecture](sections/work/cards/arch.md) — Single Go codebase supporting desktop SQLite, standalone SQLite, and multi-instance PostgreSQL with strict layering.",
			"- [Release](sections/work/cards/rel.md) — Push via PR only.",
			"- [Testing](sections/work/cards/test.md) — Run make verify.",
			"- [Logging](sections/work/cards/obs.md) — Structured slog logs.",
			"- [Fifth](sections/work/cards/five.md) — Should be capped by max 3 extra titles.",
		}, "\r\n")
		got := SectionDescription(body, "")
		if !utf8.ValidString(got) {
			t.Fatalf("invalid UTF-8: %q", got)
		}
		if r := utf8.RuneCountInString(got); r > 120 {
			t.Fatalf("multi-card description = %d runes > 120: %q", r, got)
		}
		lead, extra, hasExtra := strings.Cut(got, " · ")
		if !hasExtra {
			t.Fatalf("expected extra card titles separated by ' · ', got: %q", got)
		}
		if lr := utf8.RuneCountInString(lead); lr > 75 {
			t.Fatalf("lead = %d runes > 75: %q", lr, lead)
		}
		if !strings.HasSuffix(lead, "…") {
			t.Fatalf("long lead should truncate with ellipsis: %q", lead)
		}
		if extra != "Release; Testing; Logging" {
			t.Fatalf("extra = %q, want %q", extra, "Release; Testing; Logging")
		}
		if strings.Contains(got, "Fifth") {
			t.Fatalf("should never append beyond 3 extra titles: %q", got)
		}

		// Verify title budget never cuts mid-title.
		tight := strings.Join([]string{
			"## Active Cards",
			"- [Lead Card](sections/s/cards/1.md) — " + strings.Repeat("x", 90),
			"- [Fits Nicely](sections/s/cards/2.md) — short",
			"- [" + strings.Repeat("TooLongTitle", 5) + "](sections/s/cards/3.md) — huge",
		}, "\n")
		gotTight := SectionDescription(tight, "")
		if utf8.RuneCountInString(gotTight) > 120 {
			t.Fatalf("tight description exceeded 120 runes: %q", gotTight)
		}
		if !strings.HasSuffix(gotTight, " · Fits Nicely") {
			t.Fatalf("expected clean stop before oversized title, got: %q", gotTight)
		}
	})

	t.Run("multiple CJK multi-card sections fit inside SectionsListMaxToks", func(t *testing.T) {
		var secs []SectionInfo
		for i := range 5 {
			secName := fmt.Sprintf("proj-%d", i)
			body := strings.Join([]string{
				"## Active Cards",
				fmt.Sprintf("- [架构规范](sections/%s/cards/1.md) — 单一代码库支持桌面、单机和云端三种形态，所有迁移必须兼容上一版本回滚且不修改既有行为。", secName),
				fmt.Sprintf("- [发布流程](sections/%s/cards/2.md) — 走 PR。", secName),
				fmt.Sprintf("- [测试门禁](sections/%s/cards/3.md) — 跑全量校验。", secName),
			}, "\n")
			desc := SectionDescription(body, "")
			if r := utf8.RuneCountInString(desc); r > 120 {
				t.Fatalf("CJK desc = %d runes > 120: %q", r, desc)
			}
			secs = append(secs, SectionInfo{Name: secName, Description: desc, Summary: body})
		}
		rendered := renderAvailableSections(secs, SectionsListMaxToks, EpochMaxLines)
		if toks := EstimateTokens(rendered); toks > SectionsListMaxToks {
			t.Fatalf("CJK rendered sections = %d tokens > %d:\n%s", toks, SectionsListMaxToks, rendered)
		}
		listed := strings.Count(rendered, "\n- `sections/")
		if listed < 2 {
			t.Fatalf("expected at least 2 CJK sections to fit in %d tokens, got %d:\n%s", SectionsListMaxToks, listed, rendered)
		}
	})

	t.Run("renderAvailableSections strictly accounts for newline bytes across 7 sections", func(t *testing.T) {
		// Construct 7 sections where each line is ~42 tokens so 1 heading + 7 lines
		// would exceed 300 tokens once joining '\n' bytes are counted.
		var secs []SectionInfo
		desc := strings.Repeat("abcd", 34) + "ab"
		for i := range 7 {
			secs = append(secs, SectionInfo{
				Name:        fmt.Sprintf("sec-%02d", i),
				Description: desc,
			})
		}
		for pad := range 4 {
			trial := make([]SectionInfo, len(secs))
			for i, s := range secs {
				s.Description = desc + strings.Repeat("x", pad)
				trial[i] = s
			}
			rendered := renderAvailableSections(trial, SectionsListMaxToks, EpochMaxLines)
			if toks := EstimateTokens(rendered); toks > SectionsListMaxToks {
				t.Fatalf("pad=%d: EstimateTokens(rendered) = %d > %d:\n%s", pad, toks, SectionsListMaxToks, rendered)
			}
		}
	})

	t.Run("SectionDescription fits cleanly inside AssembleEpochSummary budget", func(t *testing.T) {
		var secs []SectionInfo
		for i := range 10 {
			secName := fmt.Sprintf("area-%02d", i)
			cards := []CardEntry{
				{
					RelPath: fmt.Sprintf("sections/%s/cards/c1.md", secName),
					Card:    Card{ID: "c1", Title: "Core Rules", Summary: "Always validate schema migrations for N-1 rollback compatibility."},
				},
				{
					RelPath: fmt.Sprintf("sections/%s/cards/c2.md", secName),
					Card:    Card{ID: "c2", Title: "Deploy", Summary: "Deploy via CI."},
				},
				{
					RelPath: fmt.Sprintf("sections/%s/cards/c3.md", secName),
					Card:    Card{ID: "c3", Title: "Runbook", Summary: "Check metrics first."},
				},
			}
			sumBody := RenderSummary(cards, SummaryMaxTokens, SummaryMaxLines)
			secs = append(secs, SectionInfo{
				Name:        secName,
				Description: SectionDescription(sumBody, ""),
				Summary:     sumBody,
			})
		}
		guide, _ := ForegroundAccessGuide("", true, true)
		global := ActiveCardsHeading + "\n- [Profile](global/cards/p.md) — Prefers concise technical responses.\n"
		assembled := AssembleEpochSummary(global, secs, []string{"area-00"}, guide, true, RecentSessions{})
		if toks := EstimateTokens(assembled); toks > EpochMaxTokens {
			t.Fatalf("assembled epoch = %d tokens > %d", toks, EpochMaxTokens)
		}
		if !strings.Contains(assembled, "### Section: area-00") {
			t.Fatalf("pinned section missing:\n%s", assembled)
		}
		if !strings.Contains(assembled, "Core Rules — Always validate") || !strings.Contains(assembled, " · Deploy; Runbook") {
			t.Fatalf("available sections missing enriched SectionDescription:\n%s", assembled)
		}
	})
}
