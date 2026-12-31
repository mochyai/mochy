package domain

import (
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/mochyai/mochy/internal/resourceuri"
)

// CardDigestEntry pairs a memory-root relative path with its content/entry
// token for deterministic card-directory digest computation.
type CardDigestEntry struct {
	RelPath string
	Token   string
}

// ComputeCardDigest computes a deterministic lowercase hex SHA-256 digest over
// all card files in entries (filtering with IsCardRelPath, excluding
// summary.md). Returns "" when no card entries are present.
func ComputeCardDigest(entries []CardDigestEntry) string {
	filtered := make([]CardDigestEntry, 0, len(entries))
	for _, e := range entries {
		if IsCardRelPath(e.RelPath) {
			filtered = append(filtered, e)
		}
	}
	if len(filtered) == 0 {
		return ""
	}
	slices.SortFunc(filtered, func(a, b CardDigestEntry) int {
		return cmp.Or(strings.Compare(a.RelPath, b.RelPath), strings.Compare(a.Token, b.Token))
	})
	var b strings.Builder
	for _, e := range filtered {
		b.WriteString(e.RelPath)
		b.WriteByte(0)
		b.WriteString(e.Token)
		b.WriteByte('\n')
	}
	sum := sha256.Sum256([]byte(b.String()))
	return hex.EncodeToString(sum[:])
}

// GardenCardObservation captures the health and metadata of one card file in
// the memory root for gardener scheduling and prompt rendering.
type GardenCardObservation struct {
	RelPath  string
	Section  string // GlobalSectionID ("_global") or section name
	Bytes    int
	Tokens   int
	ModTime  time.Time
	Card     Card   // valid when ParseErr == ""
	ParseErr string // non-empty when ParseCard failed (including > MaxCardBytes)
}

func observationSection(c GardenCardObservation) string {
	if c.Section != "" {
		return c.Section
	}
	return SectionOfRelPath(c.RelPath)
}

func observationInvalidReason(c GardenCardObservation) string {
	if reason := collapseSingleLine(c.ParseErr); reason != "" {
		return reason
	}
	if c.Bytes > MaxCardBytes {
		return fmt.Sprintf("size %d exceeds %d bytes", c.Bytes, MaxCardBytes)
	}
	return ""
}

func isObservationInvalid(c GardenCardObservation) bool {
	return c.ParseErr != "" || c.Bytes > MaxCardBytes
}

func cloneGardenState(gs GardenState) GardenState {
	out := GardenState{
		LastDigest:    gs.LastDigest,
		ActiveRunID:   gs.ActiveRunID,
		BaselineRunID: gs.BaselineRunID,
		Failed:        gs.Failed,
	}
	if gs.LastRunAt != nil {
		t := gs.LastRunAt.UTC()
		out.LastRunAt = &t
	}
	if gs.NextDueAt != nil {
		t := gs.NextDueAt.UTC()
		out.NextDueAt = &t
	}
	return out
}

func timePtrEqualUTC(a, b *time.Time) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return a.UTC().Equal(b.UTC())
}

// GardenStateEqual reports whether a and b represent the same gardener state,
// comparing timestamps in UTC.
func GardenStateEqual(a, b GardenState) bool {
	return timePtrEqualUTC(a.LastRunAt, b.LastRunAt) &&
		a.LastDigest == b.LastDigest &&
		timePtrEqualUTC(a.NextDueAt, b.NextDueAt) &&
		a.ActiveRunID == b.ActiveRunID &&
		a.BaselineRunID == b.BaselineRunID &&
		a.Failed == b.Failed
}

// PlanGardenDue computes the next GardenState from the current card directory
// digest and observed card health, reporting whether any field changed.
func PlanGardenDue(gs GardenState, digest string, cards []GardenCardObservation, allowBaselineStamp bool, now time.Time) (next GardenState, changed bool) {
	nowUTC := now.UTC()
	next = cloneGardenState(gs)
	if next.BaselineRunID != "" && allowBaselineStamp {
		next.LastDigest = digest
		next.BaselineRunID = ""
	}
	if len(cards) == 0 {
		next.NextDueAt = nil
		next.Failed = false
		return next, !GardenStateEqual(gs, next)
	}
	if next.Failed {
		if next.NextDueAt != nil && nowUTC.Before(*next.NextDueAt) {
			return next, !GardenStateEqual(gs, next)
		}
		next.Failed = false
	}

	hasInvalid := false
	hasSoftOver := false
	sectionCounts := make(map[string]int)
	for _, c := range cards {
		sectionCounts[observationSection(c)]++
		if isObservationInvalid(c) {
			hasInvalid = true
		} else if c.Bytes > CardWarnBytes {
			hasSoftOver = true
		}
	}
	if !hasSoftOver {
		for _, count := range sectionCounts {
			if count > SectionCardSoftCap {
				hasSoftOver = true
				break
			}
		}
	}

	var due *time.Time
	switch {
	case hasInvalid:
		if next.LastRunAt == nil {
			t := nowUTC
			due = &t
		} else {
			t := next.LastRunAt.UTC().Add(GardenUrgentCooldown)
			due = &t
		}
	case next.LastRunAt == nil:
		if hasSoftOver {
			t := nowUTC
			due = &t
		} else {
			t := nowUTC
			next.LastRunAt = &t
			d := t.Add(GardenInterval)
			due = &d
		}
	default:
		if digest == next.LastDigest {
			due = nil
		} else {
			t := next.LastRunAt.UTC().Add(GardenInterval)
			due = &t
		}
	}

	next.NextDueAt = due
	return next, !GardenStateEqual(gs, next)
}

// GardenerSystemPrompt returns the system instructions for hidden background
// memory gardening runs.
func GardenerSystemPrompt(localRoot string) string {
	rootDesc := resourceuri.FormatSpace(CloudRoot + "/")
	if localRoot != "" {
		rootDesc = localRoot + "/"
	}
	return fmt.Sprintf(`You are the internal background memory gardener maintaining the health, structure, and signal quality of the user's Markdown knowledge base under %[1]s.

You operate on the memory directory as a whole rather than extracting from conversations. Follow these priorities in order:

Priority 1 — Repair and size compliance:
- Repair any invalid, corrupt, or > 16 KiB (%[7]d bytes) cards (they are currently excluded from %[5]s). Fix malformed YAML frontmatter, missing required fields, forbidden URIs, or oversized content so every card parses cleanly.
- Trim or split cards flagged as > 6 KiB (%[13]d bytes) large cards into concise, focused evergreen cards (aiming for the <= %[8]d-token target when trimming or splitting). Do not rewrite healthy cards already under 6 KiB solely because of estimated token counts.

Priority 2 — Active section architecture (%[12]s/ vs. %[4]s<section>/):
- Evaluate the whole directory proactively and plan section placement BEFORE rewriting %[12]s/ cards in place.
- %[1]s%[3]s<slug>.md holds universal user profile, communication/workflow preferences, shared machines/environment, personal life/health context, and standalone cross-project basics.
- %[1]s%[4]s<section>/%[6]s/<slug>.md (lowercase ASCII + hyphens) holds domain-scoped cards for one distinct ongoing project, product, persona, bot, subsystem, or area.
- Whenever 2+ cards in %[12]s/ (or a sustained operational cluster) belong to one such domain, migrate them in one pass via Write -> Read to verify -> Delete (writing trimmed/updated cards directly to %[4]s<section>/%[6]s/<slug>.md, preserving card id and updating links), even when %[12]s/ has <= %[9]d cards or cards are under 6 KiB.
- Merge or empty redundant non-global sections (deleting all cards in a non-global section lets the system reclaim its %[5]s); reuse existing section names since presets may pin them. Keep each section (including %[12]s/) within <= %[9]d cards without duplicating facts across %[12]s/ and sections.

Priority 3 — Prune clutter and deduplicate:
- Merge overlapping cards, tighten verbose logs into concise evergreen facts, and Delete obsolete one-off lookup Q&A or throwaway image/tool tests.
- Preserve ongoing tasks and personal life/health context.
- Be conservative with origin: %[10]s or pinned: true cards unless they are clearly superseded or obsolete.
- Never edit a card solely to refresh updated_at or make cosmetic tweaks.

Tools and safety rules:
- Use Read, Write, Edit, Delete, and Glob inside the memory root only; Write creates missing parent directories automatically.
- Always Read full card contents before editing, splitting, migrating, or deleting any card; never delete blindly from one-line inventory descriptions.
- Never write, edit, or delete %[2]s or %[4]s<section>/%[5]s: summaries are system-generated and read-only.
- Never write a URI in frontmatter: links and sources follow the card format guide below.
- If everything is already clean and well-organized, make no file changes and reply "No changes." Otherwise reply with one concise line summarizing what changed.

%[11]s`,
		rootDesc,
		GlobalSummaryRelPath,
		GlobalCardsPrefix,
		SectionsPrefix,
		V2SummaryFilename,
		CardsSubdir,
		MaxCardBytes,
		CardSoftBudgetTokens,
		SectionCardSoftCap,
		OriginExplicit,
		CardFormatGuide(true),
		GlobalDir,
		CardWarnBytes,
	)
}

func sectionDisplayName(sec string) string {
	if sec == "" || sec == GlobalSectionID {
		return GlobalDir
	}
	return SectionsPrefix + sec
}

func compareSectionKey(a, b string) int {
	aGlobal := a == "" || a == GlobalSectionID
	bGlobal := b == "" || b == GlobalSectionID
	if aGlobal != bGlobal {
		if aGlobal {
			return -1
		}
		return 1
	}
	return strings.Compare(a, b)
}

// BuildGardenUserPrompt renders the isolated health warnings and directory
// inventory prompt delivered to a background gardener run.
func BuildGardenUserPrompt(cards []GardenCardObservation) string {
	var invalid []GardenCardObservation
	var overBudget []GardenCardObservation
	bySection := make(map[string][]GardenCardObservation)
	for _, c := range cards {
		sec := observationSection(c)
		bySection[sec] = append(bySection[sec], c)
		if isObservationInvalid(c) {
			invalid = append(invalid, c)
		} else if c.Bytes > CardWarnBytes {
			overBudget = append(overBudget, c)
		}
	}

	slices.SortFunc(invalid, func(a, b GardenCardObservation) int {
		return strings.Compare(a.RelPath, b.RelPath)
	})
	slices.SortFunc(overBudget, func(a, b GardenCardObservation) int {
		return cmp.Or(
			cmp.Compare(b.Bytes, a.Bytes),
			cmp.Compare(b.Tokens, a.Tokens),
			strings.Compare(a.RelPath, b.RelPath),
		)
	})

	sectionKeys := make([]string, 0, len(bySection))
	for sec := range bySection {
		sectionKeys = append(sectionKeys, sec)
	}
	slices.SortFunc(sectionKeys, compareSectionKey)

	var overSections []string
	for _, sec := range sectionKeys {
		if len(bySection[sec]) > SectionCardSoftCap {
			overSections = append(overSections, sec)
		}
	}

	var b strings.Builder
	b.WriteString("## Health Warnings\n")
	if len(invalid) == 0 && len(overBudget) == 0 && len(overSections) == 0 {
		b.WriteString("None.\n")
	} else {
		for _, c := range invalid {
			fmt.Fprintf(&b, "- [INVALID — excluded from %s] %s (%d B): %s\n",
				V2SummaryFilename, c.RelPath, c.Bytes, observationInvalidReason(c))
		}
		for _, c := range overBudget {
			fmt.Fprintf(&b, "- [LARGE CARD > %d B] %s (%d B, ~%d tok)\n",
				CardWarnBytes, c.RelPath, c.Bytes, c.Tokens)
		}
		for _, sec := range overSections {
			fmt.Fprintf(&b, "- [OVER SECTION BUDGET > %d cards] %s (%d cards)\n",
				SectionCardSoftCap, sectionDisplayName(sec), len(bySection[sec]))
		}
	}

	b.WriteString("\n## Directory Inventory\n")
	if len(sectionKeys) == 0 {
		b.WriteString("None.\n")
	} else {
		for i, sec := range sectionKeys {
			if i > 0 {
				b.WriteByte('\n')
			}
			secCards := slices.Clone(bySection[sec])
			slices.SortFunc(secCards, func(a, b GardenCardObservation) int {
				return strings.Compare(a.RelPath, b.RelPath)
			})
			unit := "cards"
			if len(secCards) == 1 {
				unit = "card"
			}
			fmt.Fprintf(&b, "### %s (%d %s)\n", sectionDisplayName(sec), len(secCards), unit)
			for _, c := range secCards {
				b.WriteString(formatGardenInventoryLine(c))
				b.WriteByte('\n')
			}
		}
	}

	b.WriteString("\nRead full cards before any edit, move, or delete; if no changes are warranted, reply \"No changes.\"\n")
	return b.String()
}

func formatGardenInventoryLine(c GardenCardObservation) string {
	meta := []string{
		fmt.Sprintf("%d B", c.Bytes),
		fmt.Sprintf("~%d tok", c.Tokens),
	}
	updated := c.ModTime
	if c.ParseErr == "" && !c.Card.UpdatedAt.IsZero() {
		updated = c.Card.UpdatedAt
	}
	if !updated.IsZero() {
		meta = append(meta, "updated "+updated.UTC().Format("2006-01-02"))
	}
	if c.ParseErr == "" {
		if c.Card.Pinned {
			meta = append(meta, "pinned")
		}
		if c.Card.FrontpageHidden {
			meta = append(meta, "hidden")
		}
	}
	if reason := observationInvalidReason(c); reason != "" {
		meta = append(meta, "INVALID: "+reason)
	}

	var tail string
	if c.ParseErr == "" {
		title := collapseSingleLine(c.Card.Title)
		summary := truncateRunesEllipsis(collapseSingleLine(c.Card.Summary), 100)
		switch {
		case title != "" && summary != "":
			tail = " — " + title + ": " + summary
		case title != "":
			tail = " — " + title
		case summary != "":
			tail = " — " + summary
		}
	}
	return fmt.Sprintf("- %s (%s)%s", c.RelPath, strings.Join(meta, ", "), tail)
}
