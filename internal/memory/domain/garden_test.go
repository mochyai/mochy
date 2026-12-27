package domain

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/resourceuri"
)

func TestComputeCardDigest(t *testing.T) {
	if got := ComputeCardDigest(nil); got != "" {
		t.Fatalf("empty entries digest = %q, want empty", got)
	}
	nonCards := []CardDigestEntry{
		{RelPath: GlobalSummaryRelPath, Token: "tok-s1"},
		{RelPath: "sections/work/summary.md", Token: "tok-s2"},
		{RelPath: "sections/_global/cards/bad.md", Token: "tok-bad"},
		{RelPath: "notes.md", Token: "tok-note"},
	}
	if got := ComputeCardDigest(nonCards); got != "" {
		t.Fatalf("non-card entries digest = %q, want empty", got)
	}

	a := []CardDigestEntry{
		{RelPath: "sections/work/cards/b.md", Token: "t2"},
		{RelPath: "global/summary.md", Token: "summary-v1"},
		{RelPath: "global/cards/a.md", Token: "t1"},
	}
	b := []CardDigestEntry{
		{RelPath: "global/cards/a.md", Token: "t1"},
		{RelPath: "sections/work/summary.md", Token: "summary-v2"},
		{RelPath: "sections/work/cards/b.md", Token: "t2"},
	}
	origFirst := a[0].RelPath
	da := ComputeCardDigest(a)
	db := ComputeCardDigest(b)
	if a[0].RelPath != origFirst {
		t.Fatalf("ComputeCardDigest mutated input slice order")
	}
	if da != db {
		t.Fatalf("order/summary-only difference changed digest: %q != %q", da, db)
	}
	wantRaw := "global/cards/a.md\x00t1\nsections/work/cards/b.md\x00t2\n"
	sum := sha256.Sum256([]byte(wantRaw))
	want := hex.EncodeToString(sum[:])
	if da != want {
		t.Fatalf("digest = %q, want %q", da, want)
	}

	c := []CardDigestEntry{
		{RelPath: "global/cards/a.md", Token: "t1-changed"},
		{RelPath: "sections/work/cards/b.md", Token: "t2"},
	}
	if dc := ComputeCardDigest(c); dc == da {
		t.Fatalf("token change produced identical digest %q", dc)
	}
}

func healthyCard(rel, section string, tokens int) GardenCardObservation {
	return GardenCardObservation{
		RelPath: rel,
		Section: section,
		Bytes:   tokens * 4,
		Tokens:  tokens,
		Card: Card{
			ID:      CardIDFromSeed(rel),
			Title:   "Title " + rel,
			Summary: "Concise summary for " + rel,
		},
	}
}

func TestPlanGardenDue(t *testing.T) {
	now := time.Date(2026, 12, 17, 10, 0, 0, 0, time.UTC)
	healthy := []GardenCardObservation{healthyCard("global/cards/a.md", GlobalSectionID, 200)}
	digest := "digest-v1"

	t.Run("empty directory clears due, failed flag, and stamps baseline when allowed", func(t *testing.T) {
		prevDue := now.Add(time.Hour)
		gs := GardenState{
			NextDueAt:     &prevDue,
			BaselineRunID: kernel.RunID("run-g1"),
			LastDigest:    "old",
			Failed:        true,
		}
		next, changed := PlanGardenDue(gs, "", nil, true, now)
		if !changed {
			t.Fatal("expected changed=true")
		}
		if next.NextDueAt != nil || next.BaselineRunID != "" || next.LastDigest != "" || next.Failed {
			t.Fatalf("unexpected next state: %+v", next)
		}
		again, changed2 := PlanGardenDue(next, "", nil, true, now.Add(time.Minute))
		if changed2 || again.NextDueAt != nil {
			t.Fatalf("second empty call should be no-op: changed=%v next=%+v", changed2, again)
		}
	})

	t.Run("cold start healthy seeds clock without immediate run", func(t *testing.T) {
		next, changed := PlanGardenDue(GardenState{}, digest, healthy, false, now)
		if !changed {
			t.Fatal("expected changed=true on cold start")
		}
		if next.LastRunAt == nil || !next.LastRunAt.Equal(now) {
			t.Fatalf("LastRunAt = %v, want %v", next.LastRunAt, now)
		}
		if next.LastDigest != "" {
			t.Fatalf("LastDigest = %q, want empty so initial 24h pass runs", next.LastDigest)
		}
		wantDue := now.Add(GardenInterval)
		if next.NextDueAt == nil || !next.NextDueAt.Equal(wantDue) {
			t.Fatalf("NextDueAt = %v, want %v", next.NextDueAt, wantDue)
		}
		// Subsequent calls before 24h must not churn state.
		next2, changed2 := PlanGardenDue(next, digest, healthy, false, now.Add(time.Hour))
		if changed2 {
			t.Fatalf("expected changed=false on repeat check, got next=%+v", next2)
		}
	})

	t.Run("cold start healthy 4KB CJK card over 800 estimated tokens seeds clock without false soft-over", func(t *testing.T) {
		cjkCard := GardenCardObservation{
			RelPath: "sections/work/cards/cjk.md",
			Section: "work",
			Bytes:   4096,
			Tokens:  1200,
			Card:    Card{ID: "c-cjk", Title: "CJK Card", Summary: "Healthy 4 KiB card."},
		}
		next, changed := PlanGardenDue(GardenState{}, digest, []GardenCardObservation{cjkCard}, false, now)
		if !changed {
			t.Fatal("expected changed=true on cold start")
		}
		if next.LastRunAt == nil || !next.LastRunAt.Equal(now) {
			t.Fatalf("LastRunAt = %v, want %v (4KB card must not trigger immediate soft-over)", next.LastRunAt, now)
		}
		wantDue := now.Add(GardenInterval)
		if next.NextDueAt == nil || !next.NextDueAt.Equal(wantDue) {
			t.Fatalf("NextDueAt = %v, want %v", next.NextDueAt, wantDue)
		}
	})

	t.Run("cold start large card over CardWarnBytes schedules immediately", func(t *testing.T) {
		over := []GardenCardObservation{{
			RelPath: "global/cards/big.md",
			Section: GlobalSectionID,
			Bytes:   7 * 1024,
			Tokens:  1600,
			Card:    Card{ID: "c-big", Title: "Big Card", Summary: "Large 7 KiB card."},
		}}
		next, changed := PlanGardenDue(GardenState{}, digest, over, false, now)
		if !changed {
			t.Fatal("expected changed=true")
		}
		if next.LastRunAt != nil {
			t.Fatalf("LastRunAt = %v, want nil", next.LastRunAt)
		}
		if next.NextDueAt == nil || !next.NextDueAt.Equal(now) {
			t.Fatalf("NextDueAt = %v, want %v", next.NextDueAt, now)
		}
	})

	t.Run("cold start soft over section cap schedules immediately", func(t *testing.T) {
		cards := make([]GardenCardObservation, SectionCardSoftCap+1)
		for i := range cards {
			cards[i] = healthyCard(fmt.Sprintf("sections/work/cards/c-%02d.md", i), "work", 100)
		}
		next, changed := PlanGardenDue(GardenState{}, digest, cards, false, now)
		if !changed || next.LastRunAt != nil || next.NextDueAt == nil || !next.NextDueAt.Equal(now) {
			t.Fatalf("unexpected state for over-cap section: changed=%v next=%+v", changed, next)
		}
	})

	t.Run("cold start invalid card schedules immediately", func(t *testing.T) {
		invalid := []GardenCardObservation{{
			RelPath:  "global/cards/bad.md",
			Section:  GlobalSectionID,
			Bytes:    512,
			ParseErr: "missing YAML frontmatter",
		}}
		next, changed := PlanGardenDue(GardenState{}, digest, invalid, false, now)
		if !changed || next.LastRunAt != nil || next.NextDueAt == nil || !next.NextDueAt.Equal(now) {
			t.Fatalf("unexpected state for cold invalid card: changed=%v next=%+v", changed, next)
		}
	})

	t.Run("warm invalid card uses urgent 1h cooldown even when digest matches", func(t *testing.T) {
		lastRun := now.Add(-30 * time.Minute)
		gs := GardenState{LastRunAt: &lastRun, LastDigest: digest}
		for name, obs := range map[string]GardenCardObservation{
			"parse_err": {RelPath: "global/cards/bad.md", Section: GlobalSectionID, Bytes: 200, ParseErr: "bad yaml"},
			"oversize":  {RelPath: "global/cards/huge.md", Section: GlobalSectionID, Bytes: MaxCardBytes + 1, Tokens: 4000},
		} {
			next, changed := PlanGardenDue(gs, digest, []GardenCardObservation{obs}, false, now)
			wantDue := lastRun.Add(GardenUrgentCooldown)
			if !changed || next.NextDueAt == nil || !next.NextDueAt.Equal(wantDue) {
				t.Fatalf("%s: changed=%v NextDueAt=%v, want %v", name, changed, next.NextDueAt, wantDue)
			}
		}
	})

	t.Run("warm unchanged digest skips completely with nil due", func(t *testing.T) {
		lastRun := now.Add(-25 * time.Hour)
		prevDue := lastRun.Add(GardenInterval)
		gs := GardenState{LastRunAt: &lastRun, LastDigest: digest, NextDueAt: &prevDue}
		// Even a large card (> CardWarnBytes) does not re-trigger when directory digest is unchanged.
		softOver := []GardenCardObservation{{
			RelPath: "global/cards/big.md",
			Section: GlobalSectionID,
			Bytes:   CardWarnBytes + 512,
			Tokens:  1500,
			Card:    Card{ID: "c-big", Title: "Big", Summary: "Large card."},
		}}
		next, changed := PlanGardenDue(gs, digest, softOver, false, now)
		if !changed || next.NextDueAt != nil {
			t.Fatalf("expected NextDueAt=nil on unchanged digest, got changed=%v next=%+v", changed, next)
		}
	})

	t.Run("warm changed digest schedules at LastRunAt + 24h", func(t *testing.T) {
		lastRun := now.Add(-5 * time.Hour)
		gs := GardenState{LastRunAt: &lastRun, LastDigest: "old-digest"}
		next, changed := PlanGardenDue(gs, digest, healthy, false, now)
		wantDue := lastRun.Add(GardenInterval)
		if !changed || next.NextDueAt == nil || !next.NextDueAt.Equal(wantDue) {
			t.Fatalf("changed=%v NextDueAt=%v, want %v", changed, next.NextDueAt, wantDue)
		}
	})

	t.Run("baseline run ID respects allowBaselineStamp", func(t *testing.T) {
		lastRun := now.Add(-10 * time.Minute)
		gs := GardenState{
			LastRunAt:     &lastRun,
			LastDigest:    "old-digest",
			BaselineRunID: kernel.RunID("run-g2"),
		}

		blocked, changedBlocked := PlanGardenDue(gs, digest, healthy, false, now)
		if blocked.BaselineRunID != kernel.RunID("run-g2") || blocked.LastDigest != "old-digest" {
			t.Fatalf("allowBaselineStamp=false modified baseline: %+v", blocked)
		}
		if !changedBlocked || blocked.NextDueAt == nil || !blocked.NextDueAt.Equal(lastRun.Add(GardenInterval)) {
			t.Fatalf("unexpected blocked schedule: changed=%v next=%+v", changedBlocked, blocked)
		}

		stamped, changedStamped := PlanGardenDue(gs, digest, healthy, true, now)
		if !changedStamped || stamped.BaselineRunID != "" || stamped.LastDigest != digest || stamped.NextDueAt != nil {
			t.Fatalf("allowBaselineStamp=true should stamp digest and idle: changed=%v next=%+v", changedStamped, stamped)
		}
	})

	t.Run("failed cooldown preserves NextDueAt until expiry then recomputes", func(t *testing.T) {
		lastRun := now.Add(-2 * time.Hour)
		cooldownUntil := now.Add(15 * time.Minute)
		invalid := []GardenCardObservation{{
			RelPath:  "global/cards/bad.md",
			Section:  GlobalSectionID,
			Bytes:    256,
			ParseErr: "missing YAML frontmatter",
		}}
		gs := GardenState{
			LastRunAt:  &lastRun,
			LastDigest: digest,
			NextDueAt:  &cooldownUntil,
			Failed:     true,
		}
		// Before cooldown expires, NextDueAt is preserved even with an invalid card.
		held, changedHeld := PlanGardenDue(gs, digest, invalid, false, now)
		if changedHeld || !held.Failed || held.NextDueAt == nil || !held.NextDueAt.Equal(cooldownUntil) {
			t.Fatalf("cooldown should hold NextDueAt untouched: changed=%v next=%+v", changedHeld, held)
		}
		// At/after cooldown expiry, Failed clears and normal scheduling resumes.
		after, changedAfter := PlanGardenDue(gs, digest, invalid, false, cooldownUntil)
		wantUrgent := lastRun.Add(GardenUrgentCooldown)
		if !changedAfter || after.Failed || after.NextDueAt == nil || !after.NextDueAt.Equal(wantUrgent) {
			t.Fatalf("expired cooldown should clear Failed and recompute urgent due: changed=%v next=%+v", changedAfter, after)
		}
		// Expired cooldown with healthy unchanged digest clears Failed and goes idle.
		idle, changedIdle := PlanGardenDue(gs, digest, healthy, false, cooldownUntil.Add(time.Second))
		if !changedIdle || idle.Failed || idle.NextDueAt != nil {
			t.Fatalf("expired cooldown on unchanged healthy dir should go idle: changed=%v next=%+v", changedIdle, idle)
		}
	})

	t.Run("GardenStateEqual checks all fields and normalizes UTC", func(t *testing.T) {
		loc := time.FixedZone("UTC+8", 8*3600)
		t1 := now.In(loc)
		t2 := now.UTC()
		a := GardenState{
			LastRunAt:     &t1,
			LastDigest:    "d1",
			NextDueAt:     &t1,
			ActiveRunID:   kernel.RunID("r-act"),
			BaselineRunID: kernel.RunID("r-base"),
			Failed:        true,
		}
		b := GardenState{
			LastRunAt:     &t2,
			LastDigest:    "d1",
			NextDueAt:     &t2,
			ActiveRunID:   kernel.RunID("r-act"),
			BaselineRunID: kernel.RunID("r-base"),
			Failed:        true,
		}
		if !GardenStateEqual(a, b) {
			t.Fatal("expected UTC-equivalent states to be equal")
		}
		b.ActiveRunID = kernel.RunID("r-other")
		if GardenStateEqual(a, b) {
			t.Fatal("different ActiveRunID should not be equal")
		}
		b.ActiveRunID = a.ActiveRunID
		b.BaselineRunID = ""
		if GardenStateEqual(a, b) {
			t.Fatal("different BaselineRunID should not be equal")
		}
		b.BaselineRunID = a.BaselineRunID
		b.Failed = false
		if GardenStateEqual(a, b) {
			t.Fatal("different Failed should not be equal")
		}
	})

	t.Run("does not alias input pointers and normalizes timezone for equality", func(t *testing.T) {
		loc := time.FixedZone("UTC+8", 8*3600)
		lastRun := now.Add(-2 * time.Hour).In(loc)
		due := lastRun.Add(GardenInterval).In(loc)
		gs := GardenState{LastRunAt: &lastRun, LastDigest: "old", NextDueAt: &due}
		next, changed := PlanGardenDue(gs, digest, healthy, false, now.In(loc))
		if changed {
			t.Fatalf("timezone-only difference should not mark changed=true: next=%+v", next)
		}
		if next.LastRunAt == gs.LastRunAt || next.NextDueAt == gs.NextDueAt {
			t.Fatal("returned GardenState aliased input timestamp pointers")
		}
		*next.LastRunAt = now.Add(99 * time.Hour)
		if gs.LastRunAt.Equal(*next.LastRunAt) {
			t.Fatal("mutating next.LastRunAt mutated input gs.LastRunAt")
		}
	})
}

func TestGardenerSystemPrompt(t *testing.T) {
	cloudPrompt := GardenerSystemPrompt("")
	wantCloudRoot := resourceuri.FormatSpace(CloudRoot + "/")
	if !strings.Contains(cloudPrompt, wantCloudRoot) {
		t.Fatalf("cloud gardener prompt missing cloud root %q", wantCloudRoot)
	}

	localPrompt := GardenerSystemPrompt("/home/user/.agents/memories")
	if !strings.Contains(localPrompt, "/home/user/.agents/memories/") {
		t.Fatalf("local gardener prompt missing local root")
	}

	for name, p := range map[string]string{"cloud": cloudPrompt, "local": localPrompt} {
		if !strings.HasSuffix(p, CardFormatGuide(true)) {
			t.Fatalf("%s prompt does not end with CardFormatGuide(true)", name)
		}
		for _, forbidden := range []string{"ReadSession", "ListSessions", "Explicit Manual Summary Edits"} {
			if strings.Contains(p, forbidden) {
				t.Fatalf("%s gardener prompt must not mention %q", name, forbidden)
			}
		}
		for _, required := range []string{
			"16 KiB",
			"6 KiB",
			"800",
			"20",
			"Write -> Read to verify -> Delete",
			"BEFORE rewriting global/ cards in place",
			"No changes.",
			GlobalSummaryRelPath,
			"origin: explicit",
			"pinned: true",
		} {
			if !strings.Contains(p, required) {
				t.Fatalf("%s gardener prompt missing %q", name, required)
			}
		}
	}
}

func TestBuildGardenUserPrompt(t *testing.T) {
	t.Run("healthy directory has None warnings and grouped inventory", func(t *testing.T) {
		upd := time.Date(2026, 12, 10, 8, 0, 0, 0, time.UTC)
		longSum := strings.Repeat("重要背景规则和约束说明。", 15)
		cards := []GardenCardObservation{
			{
				RelPath: "sections/zeta/cards/z.md",
				Section: "zeta",
				Bytes:   300,
				Tokens:  75,
				Card:    Card{ID: "c-z", Title: "Zeta Rule", Summary: "Short zeta note.", FrontpageHidden: true},
			},
			{
				RelPath: "global/cards/profile.md",
				Section: GlobalSectionID,
				Bytes:   420,
				Tokens:  110,
				Card:    Card{ID: "c-p", Title: "User Profile", Summary: longSum, Pinned: true, UpdatedAt: upd},
			},
			{
				RelPath: "sections/alpha/cards/a.md",
				Section: "alpha",
				Bytes:   4096,
				Tokens:  1200,
				ModTime: time.Date(2026, 12, 11, 0, 0, 0, 0, time.UTC),
				Card:    Card{ID: "c-a", Title: "Alpha Setup", Summary: "Alpha details."},
			},
		}
		got := BuildGardenUserPrompt(cards)
		if !strings.Contains(got, "## Health Warnings\nNone.\n") {
			t.Fatalf("expected None warnings:\n%s", got)
		}
		if !utf8.ValidString(got) {
			t.Fatal("prompt is not valid UTF-8")
		}
		idxGlobal := strings.Index(got, "### global (1 card)")
		idxAlpha := strings.Index(got, "### sections/alpha (1 card)")
		idxZeta := strings.Index(got, "### sections/zeta (1 card)")
		if idxGlobal < 0 || idxAlpha < 0 || idxZeta < 0 || !(idxGlobal < idxAlpha && idxAlpha < idxZeta) {
			t.Fatalf("wrong section ordering:\n%s", got)
		}
		if !strings.Contains(got, "- global/cards/profile.md (420 B, ~110 tok, updated 2026-12-10, pinned) — User Profile: ") {
			t.Fatalf("missing formatted profile line:\n%s", got)
		}
		if !strings.Contains(got, "- sections/zeta/cards/z.md (300 B, ~75 tok, hidden) — Zeta Rule: Short zeta note.") {
			t.Fatalf("zero updated time was not cleanly omitted:\n%s", got)
		}
		if !strings.Contains(got, "- sections/alpha/cards/a.md (4096 B, ~1200 tok, updated 2026-12-11) — Alpha Setup: Alpha details.") {
			t.Fatalf("expected ModTime fallback for updated date:\n%s", got)
		}
		if !strings.Contains(got, "…") {
			t.Fatalf("expected long summary to be truncated with ellipsis:\n%s", got)
		}
		if !strings.Contains(got, "Read") || !strings.Contains(got, "No changes.") {
			t.Fatalf("missing closing Read / No changes instruction:\n%s", got)
		}
	})

	t.Run("health warnings report invalid, large cards (>6 KiB) largest-first, and over-cap sections", func(t *testing.T) {
		cards := []GardenCardObservation{
			{
				RelPath:  "global/cards/corrupt.md",
				Section:  GlobalSectionID,
				Bytes:    120,
				Tokens:   30,
				ParseErr: "missing YAML frontmatter",
			},
			{
				RelPath: "global/cards/oversize.md",
				Section: GlobalSectionID,
				Bytes:   MaxCardBytes + 100,
				Tokens:  4200,
			},
			{
				RelPath: "global/cards/healthy-4k-cjk.md",
				Section: GlobalSectionID,
				Bytes:   4096,
				Tokens:  1200,
				Card:    Card{ID: "c-4k", Title: "Healthy 4KB", Summary: "Under 6 KiB threshold."},
			},
			{
				RelPath: "global/cards/medium-large.md",
				Section: GlobalSectionID,
				Bytes:   7 * 1024,
				Tokens:  1600,
				Card:    Card{ID: "c-7k", Title: "Medium Large", Summary: "7 KiB card."},
			},
			{
				RelPath: "global/cards/biggest-large.md",
				Section: GlobalSectionID,
				Bytes:   9 * 1024,
				Tokens:  1500,
				Card:    Card{ID: "c-9k", Title: "Biggest Large", Summary: "9 KiB card."},
			},
		}
		for i := range SectionCardSoftCap + 1 {
			cards = append(cards, healthyCard(fmt.Sprintf("sections/ops/cards/c-%02d.md", i), "ops", 100))
		}
		got := BuildGardenUserPrompt(cards)
		if strings.Contains(got, "## Health Warnings\nNone.") {
			t.Fatalf("expected warnings, got None:\n%s", got)
		}
		if !strings.Contains(got, "- [INVALID — excluded from summary.md] global/cards/corrupt.md (120 B): missing YAML frontmatter") {
			t.Fatalf("missing corrupt invalid warning:\n%s", got)
		}
		if !strings.Contains(got, fmt.Sprintf("- [INVALID — excluded from summary.md] global/cards/oversize.md (%d B): size %d exceeds %d bytes", MaxCardBytes+100, MaxCardBytes+100, MaxCardBytes)) {
			t.Fatalf("missing oversize invalid warning:\n%s", got)
		}
		// Oversize card is already INVALID and should not duplicate under LARGE CARD.
		if strings.Contains(got, "[LARGE CARD > 6144 B] global/cards/oversize.md") {
			t.Fatalf("invalid oversize card should not also appear under LARGE CARD:\n%s", got)
		}
		// Healthy 4 KiB card (> 800 estimated tokens) must NOT trigger LARGE CARD warning.
		if strings.Contains(got, "[LARGE CARD > 6144 B] global/cards/healthy-4k-cjk.md") {
			t.Fatalf("healthy 4 KiB card falsely flagged as LARGE CARD:\n%s", got)
		}
		idxBiggest := strings.Index(got, "- [LARGE CARD > 6144 B] global/cards/biggest-large.md (9216 B, ~1500 tok)")
		idxMedium := strings.Index(got, "- [LARGE CARD > 6144 B] global/cards/medium-large.md (7168 B, ~1600 tok)")
		if idxBiggest < 0 || idxMedium < 0 || idxBiggest >= idxMedium {
			t.Fatalf("large-card warnings not sorted by Bytes desc:\n%s", got)
		}
		if !strings.Contains(got, fmt.Sprintf("- [OVER SECTION BUDGET > 20 cards] sections/ops (%d cards)", SectionCardSoftCap+1)) {
			t.Fatalf("missing over-section warning:\n%s", got)
		}
		if !strings.Contains(got, "INVALID: missing YAML frontmatter") {
			t.Fatalf("inventory line missing INVALID marker:\n%s", got)
		}
	})
}
