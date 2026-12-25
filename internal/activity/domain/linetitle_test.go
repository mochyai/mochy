package domain

import (
	"slices"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/msg/wire"
)

func TestRecordPreviousTitle(t *testing.T) {
	got := RecordPreviousTitle(nil, "Initial", "Summarized")
	if !slices.Equal(got, []string{"Initial"}) {
		t.Fatalf("first change = %v", got)
	}
	got = RecordPreviousTitle(got, "Summarized", "Refined")
	if !slices.Equal(got, []string{"Summarized", "Initial"}) {
		t.Fatalf("second change = %v", got)
	}
	// Renaming back to an older title removes the now-current title and prepends old.
	got = RecordPreviousTitle(got, "Refined", "Initial")
	if !slices.Equal(got, []string{"Refined", "Summarized"}) {
		t.Fatalf("revert = %v", got)
	}
	// Cap at MaxPreviousTitles.
	var many []string
	cur := "t0"
	for i := 1; i <= MaxPreviousTitles+5; i++ {
		next := "t" + string(rune('a'+i))
		many = RecordPreviousTitle(many, cur, next)
		cur = next
	}
	if len(many) != MaxPreviousTitles {
		t.Fatalf("len = %d, want %d", len(many), MaxPreviousTitles)
	}
}

func TestFoldPreviousTitlesAndForkedLineTitlePriority(t *testing.T) {
	t0 := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	rows := map[kernel.BranchID]Entry{}
	fold := func(facts ...Fact) {
		in := make([]Entry, 0, len(rows))
		for _, e := range rows {
			in = append(in, e)
		}
		for _, c := range FoldAll(in, facts) {
			if c.Removed {
				delete(rows, c.Entry.Branch)
			} else {
				rows[c.Entry.Branch] = c.Entry
			}
		}
	}
	msg := func(b kernel.BranchID, seq int64, no int64, text string) Fact {
		return MessageCommitted{
			Branch: b,
			Head:   kernel.Seq(seq),
			At:     t0.Add(time.Duration(no) * time.Minute),
			Nodes: []wire.CommittedNode{{
				Node:    kernel.NodeID("n-" + string(b)),
				No:      no,
				Role:    wire.RoleUser,
				Visible: true,
				Preview: text,
				Turn:    true,
			}},
		}
	}

	// Root branch with 1 turn + auto title -> LLM title -> previous title recorded.
	fold(
		BranchForked{Branch: "main", Owner: "o", Tree: "t", Origin: OriginUser, At: t0},
		msg("main", 1, 1, "Initial message text here"),
		TitleSet{Branch: "main", Title: "Initial message...", Source: wire.TitleAuto},
	)
	fold(TitleSet{Branch: "main", Title: "Session naming", Source: wire.TitleAuto})
	if e := rows["main"]; e.Title != "Session naming" || e.TitleSource != wire.TitleAuto || !slices.Equal(e.PreviousTitles, []string{"Initial message..."}) {
		t.Fatalf("main after auto update = title:%q src:%q prev:%v", e.Title, e.TitleSource, e.PreviousTitles)
	}

	// Grow main past LineTurns first so main keeps line "0", then fork grows.
	fold(
		msg("main", 2, 2, "Main turn two"),
		msg("main", 3, 3, "Main turn three"),
		msg("main", 4, 4, "Main turn four"),
	)
	fold(
		BranchForked{Branch: "fork", Owner: "o", Tree: "t", Parent: "main", ForkAt: wire.NodeRef{Branch: "main", Seq: 1}, AtNo: 1, Origin: OriginUser, At: t0.Add(5 * time.Minute)},
		msg("fork", 2, 5, "First fork turn very long text"),
		msg("fork", 3, 6, "Second fork turn"),
	)
	// Before reaching 3 post-fork turns, fork is a non-primary branch under line "0":
	// AutoEligible must be false so it never triggers automatic summarization.
	if shortTarget, ok := InspectLineForTitle([]Entry{rows["main"], rows["fork"]}, "fork"); !ok || shortTarget.IsForkedLine || shortTarget.AutoEligible {
		t.Fatalf("short fork InspectLineForTitle = %+v, ok=%v", shortTarget, ok)
	}
	fold(msg("fork", 4, 7, "Third fork turn"))
	allRows := []Entry{rows["main"], rows["fork"]}
	target, ok := InspectLineForTitle(allRows, "fork")
	if !ok || !target.IsForkedLine || !target.AutoEligible || target.FirstTurnNo != 5 || target.LineTurns != 3 {
		t.Fatalf("InspectLineForTitle(fork) = %+v, ok=%v", target, ok)
	}
	if rows["fork"].LineTitle != "First fork turn..." {
		t.Fatalf("initial fork LineTitle = %q", rows["fork"].LineTitle)
	}

	// Auto LLM summary replaces 15-rune fork LineTitle and records previous title.
	fold(TitleSet{Branch: "fork", Title: "Fork topic", Source: wire.TitleAuto})
	if e := rows["fork"]; e.LineTitle != "Fork topic" || !slices.Equal(e.PreviousTitles, []string{"First fork turn..."}) {
		t.Fatalf("fork after auto TitleSet = line:%q prev:%v", e.LineTitle, e.PreviousTitles)
	}

	// Tool overrides auto; auto cannot overwrite tool.
	fold(TitleSet{Branch: "fork", Title: "Agent renamed fork", Source: wire.TitleTool})
	if e := rows["fork"]; e.LineTitle != "Agent renamed fork" || !slices.Equal(e.PreviousTitles, []string{"Fork topic", "First fork turn..."}) {
		t.Fatalf("fork after tool TitleSet = line:%q prev:%v", e.LineTitle, e.PreviousTitles)
	}
	fold(TitleSet{Branch: "fork", Title: "Auto rejected", Source: wire.TitleAuto})
	if rows["fork"].LineTitle != "Agent renamed fork" {
		t.Fatalf("auto overwrote tool LineTitle: %q", rows["fork"].LineTitle)
	}

	// User TitleSet on a non-primary sibling inside the forked line still updates
	// the forked line's TurnMark and locks it with TitleUser.
	fold(
		BranchForked{Branch: "fork_sub", Owner: "o", Tree: "t", Parent: "fork", ForkAt: wire.NodeRef{Branch: "fork", Seq: 3}, AtNo: 6, Origin: OriginUser, At: t0.Add(10 * time.Minute)},
		msg("fork_sub", 4, 8, "Short side turn"),
	)
	if !rows["fork_sub"].Primary || rows["fork"].Primary || rows["fork"].LineTitle != "" {
		t.Fatalf("expected fork_sub primary and fork non-primary in same forked line: fork=%+v fork_sub=%+v", rows["fork"], rows["fork_sub"])
	}
	fold(TitleSet{Branch: "fork", Title: "User custom fork", Source: wire.TitleUser})
	if rows["fork_sub"].LineTitle != "User custom fork" {
		t.Fatalf("user TitleSet on non-primary forked branch did not update line primary LineTitle: %q", rows["fork_sub"].LineTitle)
	}
	fold(TitleSet{Branch: "fork_sub", Title: "Tool rejected", Source: wire.TitleTool})
	if rows["fork_sub"].LineTitle != "User custom fork" {
		t.Fatalf("tool overwrote user LineTitle: %q", rows["fork_sub"].LineTitle)
	}
}

// TestFoldAllRelistsBeforeTitleSetOnFork verifies that when a forked branch
// becomes listed (crossing LineTurns) and receives TitleSet in the same
// FoldAll batch, relist runs before applyLineTitle so the forked line's
// TurnMark and LineTitle are updated rather than falling back to Entry.Title.
func TestFoldAllRelistsBeforeTitleSetOnFork(t *testing.T) {
	t0 := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	msg := func(b kernel.BranchID, seq int64, no int64, text string) Fact {
		return MessageCommitted{
			Branch: b,
			Head:   kernel.Seq(seq),
			At:     t0.Add(time.Duration(no) * time.Minute),
			Nodes: []wire.CommittedNode{{
				Node:    kernel.NodeID("n-" + string(b)),
				No:      no,
				Role:    wire.RoleUser,
				Visible: true,
				Preview: text,
				Turn:    true,
			}},
		}
	}
	base := FoldAll(nil, []Fact{
		BranchForked{Branch: "main", Owner: "o", Tree: "t", Origin: OriginUser, At: t0},
		msg("main", 1, 1, "Main turn 1"),
		msg("main", 2, 2, "Main turn 2"),
		msg("main", 3, 3, "Main turn 3"),
		msg("main", 4, 4, "Main turn 4"),
		TitleSet{Branch: "main", Title: "Main Tree Title", Source: wire.TitleUser},
	})
	rows := make([]Entry, 0, len(base))
	for _, c := range base {
		rows = append(rows, c.Entry)
	}

	// Single FoldAll batch: fork + 3 turns (creating an independent line) + TitleSet.
	changes := FoldAll(rows, []Fact{
		BranchForked{Branch: "fork", Owner: "o", Tree: "t", Parent: "main", ForkAt: wire.NodeRef{Branch: "main", Seq: 1}, AtNo: 1, Origin: OriginUser, At: t0.Add(5 * time.Minute)},
		msg("fork", 2, 5, "Fork turn 1"),
		msg("fork", 3, 6, "Fork turn 2"),
		msg("fork", 4, 7, "Fork turn 3"),
		TitleSet{Branch: "fork", Title: "Forked Line Title", Source: wire.TitleUser},
	})
	byBranch := map[kernel.BranchID]Entry{}
	for _, e := range rows {
		byBranch[e.Branch] = e
	}
	for _, c := range changes {
		byBranch[c.Entry.Branch] = c.Entry
	}
	fork := byBranch["fork"]
	if !fork.Listed {
		t.Fatalf("fork not listed: %+v", fork)
	}
	if fork.LineTitle != "Forked Line Title" {
		t.Fatalf("fork LineTitle = %q, want %q (Title=%q)", fork.LineTitle, "Forked Line Title", fork.Title)
	}
	if fork.Title != "Main Tree Title" {
		t.Fatalf("fork Entry.Title overwritten to %q, want %q", fork.Title, "Main Tree Title")
	}
}
