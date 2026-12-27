package domain

import (
	"strings"
	"testing"
)

func sectionInfos(names ...string) []SectionInfo {
	out := make([]SectionInfo, len(names))
	for i, n := range names {
		out[i] = SectionInfo{Name: n, Description: n + " notes"}
	}
	return out
}

// withPinned is infos with the summaries of linked, by name.
func withPinned(infos, linked []SectionInfo) []SectionInfo {
	out := make([]SectionInfo, len(infos))
	for i, info := range infos {
		out[i] = info
		for _, l := range linked {
			if l.Name == info.Name {
				out[i].Summary = l.Summary
			}
		}
	}
	return out
}

func pinNames(linked []SectionInfo) []string {
	out := make([]string, len(linked))
	for i, l := range linked {
		out[i] = l.Name
	}
	return out
}

// writableGuide is the guide of a run that can write memory in the cloud space.
func writableGuide() string {
	g, _ := ForegroundAccessGuide("", true, true)
	return g
}

func listed(text, name string) bool {
	return strings.Contains(text, "sections/"+name+"/summary.md")
}

// With no linked section the block is what it was before sections could be
// linked: the global summary, then the list, then the guide.
func TestEpochWithoutLinkedSections(t *testing.T) {
	guide := writableGuide()
	got := AssembleEpochSummary("- global fact", sectionInfos("home", "work"), nil, guide, true, RecentSessions{})
	want := "- global fact\n\n" + AvailableSectionsHeading + "\n" +
		"- `sections/home/summary.md` — home notes\n" +
		"- `sections/work/summary.md` — work notes\n\n" + guide
	if got != want {
		t.Fatalf("epoch =\n%s\nwant\n%s", got, want)
	}
}

// Linked summaries follow the global one in name order, whatever order they
// were linked in, and a section loaded whole leaves the list.
func TestEpochLinkedSectionsByName(t *testing.T) {
	linked := []SectionInfo{{Name: "work", Summary: "- work fact"}, {Name: "home", Summary: "- home fact"}}
	got := AssembleEpochSummary("- global fact", withPinned(sectionInfos("home", "travel", "work"), linked), pinNames(linked), "guide", true, RecentSessions{})
	want := "- global fact\n\n### Section: home\n- home fact\n\n### Section: work\n- work fact\n\n" +
		AvailableSectionsHeading + "\n- `sections/travel/summary.md` — travel notes\n\nguide"
	if got != want {
		t.Fatalf("epoch =\n%s\nwant\n%s", got, want)
	}
	again := AssembleEpochSummary("- global fact", withPinned(sectionInfos("work", "travel", "home"), []SectionInfo{linked[1], linked[0]}), pinNames([]SectionInfo{linked[1], linked[0]}), "guide", true, RecentSessions{})
	if again != got {
		t.Fatalf("epoch depends on the input order:\n%s", again)
	}
}

// Every section linked and loaded: no list at all, the guide follows the
// summaries.
func TestEpochAllSectionsLinked(t *testing.T) {
	linked := []SectionInfo{{Name: "home", Summary: "- home fact"}, {Name: "work", Summary: "- work fact"}}
	got := AssembleEpochSummary("", withPinned(sectionInfos("home", "work"), linked), pinNames(linked), "guide", true, RecentSessions{})
	want := "### Section: home\n- home fact\n\n### Section: work\n- work fact\n\nguide"
	if got != want {
		t.Fatalf("epoch =\n%s\nwant\n%s", got, want)
	}
}

// A linked section with no summary loads nothing and stays listed.
func TestEpochLinkedSectionWithoutSummaryStaysListed(t *testing.T) {
	linked := []SectionInfo{{Name: "home", Summary: "  \n"}, {Name: "work", Summary: "- work fact"}}
	got := AssembleEpochSummary("- global fact", withPinned(sectionInfos("home", "work"), linked), pinNames(linked), "guide", true, RecentSessions{})
	if strings.Contains(got, "### Section: home") || !listed(got, "home") {
		t.Fatalf("empty linked summary rendered or unlisted:\n%s", got)
	}
	if !strings.Contains(got, "### Section: work\n- work fact") || listed(got, "work") {
		t.Fatalf("loaded section missing or still listed:\n%s", got)
	}
}

// The smallest summary takes its share first and loads whole; the larger
// ones split what is left, each within a summary's cap; the global summary
// keeps its place before them.
func TestEpochLinkedBudgetSmallFirst(t *testing.T) {
	global := strings.Repeat("- global fact line\n", 40)
	big := strings.Repeat("- big section fact that costs a few tokens\n", 300)
	small := "- the one small fact"
	linked := []SectionInfo{{Name: "a-big", Summary: big}, {Name: "b-big", Summary: big}, {Name: "small", Summary: small}}
	got := AssembleEpochSummary(global, withPinned(sectionInfos("a-big", "b-big", "small"), linked), pinNames(linked), "guide", true, RecentSessions{})
	if lineTokens(got) > EpochMaxTokens || countLines(got) > EpochMaxLines {
		t.Fatalf("epoch over budget: tokens=%d lines=%d", lineTokens(got), countLines(got))
	}
	if !strings.HasPrefix(got, strings.TrimSpace(global)) {
		t.Fatalf("global summary cut or moved:\n%s", got[:200])
	}
	if !strings.Contains(got, "### Section: small\n"+small) {
		t.Fatalf("small section not loaded whole:\n%s", got)
	}
	ia, ib, is := strings.Index(got, "### Section: a-big"), strings.Index(got, "### Section: b-big"), strings.Index(got, "### Section: small")
	if ia < 0 || ib < 0 || !(ia < ib && ib < is) {
		t.Fatalf("sections not all loaded in name order: a=%d b=%d small=%d", ia, ib, is)
	}
	a := got[ia:ib]
	b := got[ib:is]
	if d := countLines(a) - countLines(b); d < -1 || d > 1 {
		t.Fatalf("equal summaries got unequal shares: %d and %d lines", countLines(a), countLines(b))
	}
	for _, n := range []string{"a-big", "b-big", "small"} {
		if listed(got, n) {
			t.Fatalf("loaded section %s still listed", n)
		}
	}
	if !strings.HasSuffix(got, "guide") {
		t.Fatalf("guide cut from the epoch block")
	}
}

// A section left with room for its heading alone is not rendered and stays
// listed: loading an empty heading would hide it from the list for nothing.
// The first of equal summaries gets a third of what the global summary left,
// too little for a line of 700 tokens; it leaves its share to the other two.
func TestEpochLinkedSectionWithoutRoomStaysListed(t *testing.T) {
	global := strings.Repeat("- "+strings.Repeat("g", 126)+"\n", 400)
	line := "- " + strings.Repeat("x", 2800)
	body := line + "\n" + line
	linked := []SectionInfo{{Name: "s1", Summary: body}, {Name: "s2", Summary: body}, {Name: "s3", Summary: body}}
	got := AssembleEpochSummary(global, withPinned(sectionInfos("s1", "s2", "s3"), linked), pinNames(linked), "guide", true, RecentSessions{})
	if lineTokens(got) > EpochMaxTokens || countLines(got) > EpochMaxLines {
		t.Fatalf("epoch over budget: tokens=%d lines=%d", lineTokens(got), countLines(got))
	}
	if strings.Contains(got, "### Section: s1") || !listed(got, "s1") {
		t.Fatalf("s1 rendered with its heading alone, or unlisted")
	}
	for _, n := range []string{"s2", "s3"} {
		if !strings.Contains(got, "### Section: "+n+"\n"+line) || listed(got, n) {
			t.Fatalf("%s not loaded with a line, or still listed", n)
		}
	}
}

// Pinned summaries that fill the budget leave the list and the guide whole:
// what they spend is counted as the final cap counts it, line by line, so
// lines that each round up cannot push the tail out.
func TestEpochFullPinsKeepTheTail(t *testing.T) {
	ascii := "- " + strings.Repeat("g", 75)
	cjk := "- " + strings.Repeat("中", 37)
	guide := writableGuide()
	for name, line := range map[string]string{"ascii": ascii, "cjk": cjk} {
		global := strings.Repeat(line+"\n", 40)
		body := strings.Repeat(line+"\n", 100)
		linked := []SectionInfo{{Name: "home", Summary: body}, {Name: "work", Summary: body}}
		got := AssembleEpochSummary(global, withPinned(sectionInfos("home", "travel", "work"), linked), pinNames(linked), guide, true, RecentSessions{})
		if lineTokens(got) > EpochMaxTokens || countLines(got) > EpochMaxLines {
			t.Fatalf("%s: epoch over budget: tokens=%d lines=%d", name, lineTokens(got), countLines(got))
		}
		if !strings.HasSuffix(got, strings.TrimSpace(guide)) {
			t.Fatalf("%s: guide cut from the epoch block:\n%s", name, got[max(0, len(got)-300):])
		}
		if !listed(got, "travel") || !strings.Contains(got, "### Section: home\n"+line) || !strings.Contains(got, "### Section: work\n"+line) {
			t.Fatalf("%s: list or pinned sections missing", name)
		}
	}
}

// A pinned section that fills the budget, besides a list long enough to
// reach its own cap, still leaves the guide whole: the blank line before
// the tail is counted, and the list without the loaded section stays within
// the room measured for the whole list, even when short entries could fill
// what a long one left.
func TestEpochTailSurvivesAFullList(t *testing.T) {
	guide := writableGuide()
	global := strings.Repeat("- global fact line\n", 100)
	body := strings.Repeat("- pinned fact line\n", 100)
	var infos []SectionInfo
	infos = append(infos, SectionInfo{Name: "a-long", Description: strings.Repeat("long description ", 12)})
	for i := range 60 {
		infos = append(infos, SectionInfo{Name: "s" + strings.Repeat("x", i%3) + string(rune('a'+i%26)) + string(rune('a'+i/26))})
	}
	infos = append(infos, SectionInfo{Name: "z-work", Description: "work notes"})
	for _, pin := range []string{"a-long", "z-work"} {
		secs := withPinned(infos, []SectionInfo{{Name: pin, Summary: body}})
		got := AssembleEpochSummary(global, secs, []string{pin}, guide, true, RecentSessions{})
		if lineTokens(got) > EpochMaxTokens || countLines(got) > EpochMaxLines {
			t.Fatalf("pin %s: epoch over budget: tokens=%d lines=%d", pin, lineTokens(got), countLines(got))
		}
		if !strings.HasSuffix(got, strings.TrimSpace(guide)) {
			t.Fatalf("pin %s: guide cut from the epoch block:\n%s", pin, got[max(0, len(got)-300):])
		}
		if !strings.Contains(got, "### Section: "+pin+"\n") || listed(got, pin) {
			t.Fatalf("pin %s: not loaded, or still listed", pin)
		}
	}
}

// A leading underscore under sections/ names no section, so
// sections/_global/ is never taken for the global identity.
func TestReservedSectionNamesAreNoSection(t *testing.T) {
	for path, want := range map[string]string{
		"global/cards/a.md":           GlobalSectionID,
		"sections/work/cards/a.md":    "work",
		"sections/_global/cards/a.md": "",
		"sections/_x/summary.md":      "",
		"sections/a_b/summary.md":     "a_b",
		"sections/work:2026/x.md":     "",
	} {
		if got := SectionOfRelPath(path); got != want {
			t.Fatalf("SectionOfRelPath(%q) = %q, want %q", path, got, want)
		}
	}
	for path, want := range map[string]bool{
		"sections/work/cards/a.md":    true,
		"sections/_global/cards/a.md": false,
		"sections/_x/cards/a.md":      false,
	} {
		if got := IsCardRelPath(path); got != want {
			t.Fatalf("IsCardRelPath(%q) = %v, want %v", path, got, want)
		}
	}
}
