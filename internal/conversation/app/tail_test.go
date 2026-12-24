package app

import (
	"context"
	"fmt"
	"testing"

	"github.com/mochyai/mochy/internal/conversation/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/msg/wire"
)

func answer(id, s string, incomplete bool, calls ...string) wire.Node {
	n := wire.Node{ID: kernel.NodeID(id), Role: wire.RoleAssistant, Incomplete: incomplete, Parts: wire.Parts{wire.Text{Text: s}}}
	for _, c := range calls {
		n.Parts = append(n.Parts, wire.ToolCall{CallID: c, Name: "t", Args: "{}"})
	}
	return n
}

func toolResult(id, call string) wire.Node {
	return wire.Node{ID: kernel.NodeID(id), Role: wire.RoleTool, Parts: wire.Parts{wire.ToolResult{CallID: call, Name: "t", Status: wire.ToolOK}}}
}

func hidden(id string) wire.Node {
	return wire.Node{ID: kernel.NodeID(id), Role: wire.RoleInjection, Parts: wire.Parts{wire.Text{Text: "reminder"}}}
}

// The tails behind CanContinue (chat rows 32, 37): injections and failures
// are skipped; an empty branch has none.
func TestTailOf(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name    string
		entries []wire.Entry
		want    domain.Tail
	}{
		{"empty branch", nil, domain.Tail{Empty: true}},
		{"only hidden", []wire.Entry{hidden("h")}, domain.Tail{Empty: true}},
		{"complete text", []wire.Entry{user("u", "q"), answer("a", "done", false)}, domain.Tail{Role: wire.RoleAssistant}},
		{"hidden after a complete answer", []wire.Entry{user("u", "q"), answer("a", "done", false), hidden("h")}, domain.Tail{Role: wire.RoleAssistant}},
		{"incomplete", []wire.Entry{user("u", "q"), answer("a", "ha", true)}, domain.Tail{Role: wire.RoleAssistant, Incomplete: true}},
		{"tool result", []wire.Entry{user("u", "q"), answer("a", "", false, "c"), toolResult("t", "c")}, domain.Tail{Role: wire.RoleTool}},
		{"user turn", []wire.Entry{user("u", "q")}, domain.Tail{Role: wire.RoleUser}},
		{"failure after a result", []wire.Entry{user("u", "q"), answer("a", "", false, "c"), toolResult("t", "c"),
			wire.Failure{Run: "r", OnNode: "t", Kind: "internal"}}, domain.Tail{Role: wire.RoleTool}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newFake()
			openRoot(t, f, "t1", "b")
			l := acquire(t, f, "b")
			if len(tt.entries) > 0 {
				if _, err := appendAs(f, "b", 1, &l, tt.entries...); err != nil {
					t.Fatal(err)
				}
			}
			got, err := TailOf(context.Background(), f.read(), "b")
			if err != nil || got != tt.want {
				t.Fatalf("TailOf = %+v, %v; want %+v", got, err, tt.want)
			}
		})
	}
}

// A tail behind more than one page and behind a fork point is found.
func TestTailOfReadsBackAcrossPagesAndForks(t *testing.T) {
	t.Parallel()
	f := newFake()
	openRoot(t, f, "t1", "a")
	l := acquire(t, f, "a")
	es := []wire.Entry{user("u", "q"), answer("a1", "half", true)}
	for i := range tailPage + 3 {
		es = append(es, hidden(fmt.Sprintf("h%d", i)))
	}
	if _, err := appendAs(f, "a", 1, &l, es...); err != nil {
		t.Fatal(err)
	}
	if got, err := TailOf(context.Background(), f.read(), "a"); err != nil || got != (domain.Tail{Role: wire.RoleAssistant, Incomplete: true}) {
		t.Fatalf("paged tail = %+v, %v", got, err)
	}
	if _, _, err := fork(f, ForkInput{Owner: "o", Parent: "a", At: "h0", Kind: wire.BranchUser, Child: "b", Time: t0}); err != nil {
		t.Fatal(err)
	}
	if got, err := TailOf(context.Background(), f.read(), "b"); err != nil || got != (domain.Tail{Role: wire.RoleAssistant, Incomplete: true}) {
		t.Fatalf("forked tail = %+v, %v", got, err)
	}
}

func TestRecentSegmentNodes(t *testing.T) {
	t.Parallel()
	f := newFake()
	openRoot(t, f, "t1", "a")
	l := acquire(t, f, "a")
	var es []wire.Entry
	for i := range 25 {
		es = append(es, user(fmt.Sprintf("u%d", i), fmt.Sprintf("msg %d", i)))
	}
	sup := answer("a-sup", "ignored", false)
	sup.Superseded = true
	es = append(es, sup, wire.ContextDeltaEntry{Text: "delta"})
	head, err := appendAs(f, "a", 1, &l, es...)
	if err != nil {
		t.Fatal(err)
	}

	// Reads at most maxNodes non-superseded wire.Node entries, oldest first.
	got, err := RecentSegmentNodes(context.Background(), f.read().Branches(), "a", 5)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 5 {
		t.Fatalf("len(got) = %d, want 5", len(got))
	}
	for i, wantID := range []kernel.NodeID{"u20", "u21", "u22", "u23", "u24"} {
		if got[i].ID != wantID {
			t.Fatalf("got[%d].ID = %q, want %q", i, got[i].ID, wantID)
		}
	}

	// Compaction segment stops the reverse scan at Segment.UpTo.
	upTo := wire.NodeRef{Branch: "a", Seq: 24} // u22 (seq 2 + 22)
	if _, err := appendAs(f, "a", head, &l, wire.Segment{UpTo: upTo, Summary: "sum"}); err != nil {
		t.Fatal(err)
	}
	got, err = RecentSegmentNodes(context.Background(), f.read().Branches(), "a", 20)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].ID != "u23" || got[1].ID != "u24" {
		t.Fatalf("post-segment tail = %+v, want [u23 u24]", got)
	}

	// Forked child without a segment crosses the fork point into parent history.
	if _, _, err := fork(f, ForkInput{Owner: "o", Parent: "a", At: "u22", Kind: wire.BranchUser, Child: "b", Time: t0}); err != nil {
		t.Fatal(err)
	}
	lb := acquire(t, f, "b")
	if _, err := appendAs(f, "b", 1, &lb, user("b0", "child")); err != nil {
		t.Fatal(err)
	}
	got, err = RecentSegmentNodes(context.Background(), f.read().Branches(), "b", 3)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 3 || got[0].ID != "u21" || got[1].ID != "u22" || got[2].ID != "b0" {
		t.Fatalf("forked tail = %+v, want [u21 u22 b0]", got)
	}
}

type readRangeCall struct {
	from, to kernel.Seq
}

type countingBranchRepo struct {
	BranchRepo
	ranges []readRangeCall
}

func (c *countingBranchRepo) ReadRange(ctx context.Context, b kernel.BranchID, from, to kernel.Seq) ([]wire.RawEntry, error) {
	c.ranges = append(c.ranges, readRangeCall{from: from, to: to})
	return c.BranchRepo.ReadRange(ctx, b, from, to)
}

func TestRecentSegmentNodesSingleQueryAndMultiStepFallback(t *testing.T) {
	t.Parallel()
	t.Run("single query for 48 nodes over more than 50 entries", func(t *testing.T) {
		f := newFake()
		openRoot(t, f, "t1", "a")
		l := acquire(t, f, "a")
		var es []wire.Entry
		for i := range 60 {
			es = append(es, user(fmt.Sprintf("u%d", i), fmt.Sprintf("msg %d", i)))
		}
		// Add 2 skipped entries in the tail window (within the +4 slack).
		sup := answer("a-sup", "ignored", false)
		sup.Superseded = true
		es = append(es, sup, wire.ContextDeltaEntry{Text: "delta"})
		if _, err := appendAs(f, "a", 1, &l, es...); err != nil {
			t.Fatal(err)
		}

		cbr := &countingBranchRepo{BranchRepo: f.read().Branches()}
		got, err := RecentSegmentNodes(context.Background(), cbr, "a", 48)
		if err != nil {
			t.Fatal(err)
		}
		if len(cbr.ranges) != 1 {
			t.Fatalf("ReadRange calls = %d (%+v), want 1", len(cbr.ranges), cbr.ranges)
		}
		if len(got) != 48 {
			t.Fatalf("len(got) = %d, want 48", len(got))
		}
		for i := range 48 {
			wantID := kernel.NodeID(fmt.Sprintf("u%d", 12+i))
			if got[i].ID != wantID {
				t.Fatalf("got[%d].ID = %q, want %q", i, got[i].ID, wantID)
			}
		}
	})

	t.Run("multi-step fallback when more than 4 skipped entries sit in tail window", func(t *testing.T) {
		f := newFake()
		openRoot(t, f, "t1", "a")
		l := acquire(t, f, "a")
		var es []wire.Entry
		for i := range 60 {
			es = append(es, user(fmt.Sprintf("u%d", i), fmt.Sprintf("msg %d", i)))
			// Interleave 7 skipped entries inside the tail window (u50..u59)
			// so the first 52-entry range cannot satisfy all 48 nodes.
			if i >= 50 && i < 57 {
				if i%2 == 0 {
					sup := answer(fmt.Sprintf("sup%d", i), "ignored", false)
					sup.Superseded = true
					es = append(es, sup)
				} else {
					es = append(es, wire.ContextDeltaEntry{Text: fmt.Sprintf("delta %d", i)})
				}
			}
		}
		if _, err := appendAs(f, "a", 1, &l, es...); err != nil {
			t.Fatal(err)
		}

		cbr := &countingBranchRepo{BranchRepo: f.read().Branches()}
		got, err := RecentSegmentNodes(context.Background(), cbr, "a", 48)
		if err != nil {
			t.Fatal(err)
		}
		if len(cbr.ranges) != 2 {
			t.Fatalf("ReadRange calls = %d (%+v), want 2", len(cbr.ranges), cbr.ranges)
		}
		if cbr.ranges[1].to != cbr.ranges[0].from-1 {
			t.Fatalf("non-contiguous ranges: %+v", cbr.ranges)
		}
		if len(got) != 48 {
			t.Fatalf("len(got) = %d, want 48", len(got))
		}
		for i := range 48 {
			wantID := kernel.NodeID(fmt.Sprintf("u%d", 12+i))
			if got[i].ID != wantID {
				t.Fatalf("got[%d].ID = %q, want %q", i, got[i].ID, wantID)
			}
		}
	})
}
