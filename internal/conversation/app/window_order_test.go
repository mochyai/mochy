package app

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/mochyai/mochy/internal/conversation/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/msg/wire"
	"github.com/mochyai/mochy/internal/resourceuri"
)

// TestReadBranchWindowSourceRefOrderingAndCycles verifies strict per-hop
// targetOrd < sourceOrd enforcement across:
//   - forward SourceRef (earlier node pointing to later node),
//   - self-loop and 2-node cycle SourceRef,
//   - dual legal/illegal SourceRef targeting the SAME ancestor node B (earlier
//     node A -> B is rejected while later node C -> B is accepted!).
func TestReadBranchWindowSourceRefOrderingAndCycles(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newFake()
	openRoot(t, f, "t1", "b1")
	l1 := acquire(t, f, "b1")

	_, err := appendAs(f, "b1", 1, &l1,
		// ord 1: nA points forward to nB (illegal) AND self-loop on img 1 (illegal)
		wire.Node{
			ID: "nA", Role: wire.RoleUser,
			Parts: wire.Parts{
				wire.Image{Key: "u/o/img-A", Mime: "image/png", SourceRef: resourceuri.AttachmentRef{Node: "nB", Index: 0}},
				wire.Image{Key: "u/o/img-self", Mime: "image/png", SourceRef: resourceuri.AttachmentRef{Node: "nA", Index: 1}},
			},
		},
		// ord 2: nB points backward to nA (forming a 2-node cycle with nA -> nB)
		wire.Node{
			ID: "nB", Role: wire.RoleUser,
			Parts: wire.Parts{
				wire.Image{Key: "u/o/img-B", Mime: "image/png", SourceRef: resourceuri.AttachmentRef{Node: "nA", Index: 0}},
			},
		},
		// ord 3: nC points legally backward to nB (ord 2 < ord 3)
		wire.Node{
			ID: "nC", Role: wire.RoleUser,
			Parts: wire.Parts{
				wire.Image{Key: "u/o/img-C", Mime: "image/png", SourceRef: resourceuri.AttachmentRef{Node: "nB", Index: 0}},
			},
		},
		// ord 4: nD is a forward-only target (only pointed to by nF below, not by window)
		wire.Node{
			ID: "nFwdTarget", Role: wire.RoleUser,
			Parts: wire.Parts{
				wire.Image{Key: "u/o/img-fwd", Mime: "image/png"},
			},
		},
		// ord 5: filler
		wire.Node{ID: "u-mid", Role: wire.RoleUser, Parts: wire.Parts{wire.Text{Text: "mid"}}},
		// ord 6 (in tail window limit=1): assistant references nA/0, nA/1, nC/0
		wire.Node{
			ID: "a-tail", Role: wire.RoleAssistant,
			Parts: wire.Parts{
				wire.Text{Text: "refs attachment:/nA/0 attachment:/nA/1 attachment:/nC/0"},
			},
		},
	)
	if err != nil {
		t.Fatal(err)
	}

	win, err := NewReadBranchWindow(f.read().Branches()).Do(ctx, "o", "b1", 0, 1)
	if err != nil {
		t.Fatal(err)
	}
	if len(win.Rows) != 1 || win.Rows[0].Node.ID != "a-tail" {
		t.Fatalf("unexpected window rows: %+v", win.Rows)
	}
	got := BranchRowAttachments(win.Path, win.Ancestors, win.Rows)
	if len(got) != 1 || len(got[0]) != 3 {
		t.Fatalf("resolved attachments = %+v, want 3", got)
	}
	// nA/0 points forward to nB (illegal!) -> MUST NOT resolve u/o/img-B (falls back to ref:attachment:/nB/0).
	if got[0][0].OriginKey != "ref:attachment:/nB/0" {
		t.Fatalf("forward SourceRef nA/0 -> nB resolved OriginKey=%q, want unresolved fallback ref:attachment:/nB/0", got[0][0].OriginKey)
	}
	// nA/1 points to itself (illegal!) -> MUST NOT resolve u/o/img-self (falls back to ref:attachment:/nA/1).
	if got[0][1].OriginKey != "ref:attachment:/nA/1" {
		t.Fatalf("self-loop SourceRef nA/1 -> nA/1 resolved OriginKey=%q, want unresolved fallback ref:attachment:/nA/1", got[0][1].OriginKey)
	}
	// nC/0 points legally backward to nB/0 (ord 2 < ord 3) -> MUST resolve to key:u/o/img-B!
	if got[0][2].OriginKey != "key:u/o/img-B" {
		t.Fatalf("legal backward SourceRef nC/0 -> nB/0 resolved OriginKey=%q, want key:u/o/img-B", got[0][2].OriginKey)
	}
}

// countingBranches wraps branches to count ReadContextEntriesDesc calls and
// simulate malformed/missing out-of-window ContextStart log rows.
type countingBranches struct {
	BranchRepo
	descCalls int
	dropSeq   kernel.Seq
}

func (c *countingBranches) ReadContextEntriesDesc(ctx context.Context, b kernel.BranchID, from, to kernel.Seq, limit int) ([]domain.LogEntry, error) {
	c.descCalls++
	return c.BranchRepo.ReadContextEntriesDesc(ctx, b, from, to, limit)
}

func (c *countingBranches) ReadLog(ctx context.Context, b kernel.BranchID, from, to kernel.Seq) ([]domain.LogEntry, error) {
	if c.dropSeq > 0 && from == c.dropSeq && to == c.dropSeq {
		return nil, nil
	}
	return c.BranchRepo.ReadLog(ctx, b, from, to)
}

// TestReadBranchWindowContextBatchingAndMalformedContextStart verifies:
//  1. resolveContextState pages ReadContextEntriesDesc in batches of 64 and
//     stops on the first batch once the latest ContextEpoch is found, even when
//     > 100 older context entries precede it.
//  2. Out-of-window ContextStart returns wire.ErrMalformedEntry when its log
//     entry is missing (matching FillWindow).
func TestReadBranchWindowContextBatchingAndMalformedContextStart(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newFake()
	openRoot(t, f, "t1", "b1")
	l1 := acquire(t, f, "b1")

	entries := make([]wire.Entry, 0, 110)
	// 100 old context deltas before the latest epoch.
	for i := range 100 {
		s := fmt.Sprintf("old-%d", i)
		entries = append(entries, wire.ContextDeltaEntry{
			ContextDelta: wire.ContextDelta{SetInstructions: &s, InstructionsHash: wire.InstructionsHash(s)},
		})
	}
	latestHash := wire.InstructionsHash("latest-epoch")
	entries = append(entries,
		wire.ContextEpochEntry{ContextEpoch: wire.ContextEpoch{
			Instructions:     "latest-epoch",
			InstructionsHash: latestHash,
			MemoryFragments:  []string{"mem"},
			Reason:           wire.EpochReasonInitial,
		}},
		wire.Node{ID: "u1", Role: wire.RoleUser, Parts: wire.Parts{wire.Text{Text: "one"}}},
		wire.Node{ID: "a1", Role: wire.RoleAssistant, Parts: wire.Parts{wire.Text{Text: "two"}}},
		wire.Node{ID: "u2", Role: wire.RoleUser, Parts: wire.Parts{wire.Text{Text: "three"}}},
	)
	head, err := appendAs(f, "b1", 1, &l1, entries...)
	if err != nil {
		t.Fatal(err)
	}
	// Genesis is seq 1; 100 deltas are seq 2..101; epoch is seq 102; u1 is seq 103; a1 is seq 104.
	u1Ref := wire.NodeRef{Branch: "b1", Seq: 103}
	a1Seq := kernel.Seq(104)
	if _, err := appendAs(f, "b1", head, &l1, wire.Segment{UpTo: u1Ref, Summary: "sum"}); err != nil {
		t.Fatal(err)
	}

	cb := &countingBranches{BranchRepo: f.read().Branches()}
	win, err := NewReadBranchWindow(cb).Do(ctx, "o", "b1", 0, 1)
	if err != nil {
		t.Fatal(err)
	}
	if win.InstructionsHash != latestHash || !win.EpochHasMemory {
		t.Fatalf("context state = (%q, %v), want (%q, true)", win.InstructionsHash, win.EpochHasMemory, latestHash)
	}
	if cb.descCalls != 1 {
		t.Fatalf("ReadContextEntriesDesc called %d times, want 1 (stopped on first batch of 64)", cb.descCalls)
	}
	if win.ContextStartUID != "a1" || win.ContextSummary != "sum" {
		t.Fatalf("ContextStart = (%q, %q), want (a1, sum)", win.ContextStartUID, win.ContextSummary)
	}

	// Missing out-of-window ContextStart log entry must return wire.ErrMalformedEntry.
	cb.dropSeq = a1Seq
	if _, err := NewReadBranchWindow(cb).Do(ctx, "o", "b1", 0, 1); !errors.Is(err, wire.ErrMalformedEntry) {
		t.Fatalf("missing out-of-window ContextStart err = %v, want wire.ErrMalformedEntry", err)
	}
}
