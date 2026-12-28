package loop_test

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	actapp "github.com/mochyai/mochy/internal/activity/app"
	convapp "github.com/mochyai/mochy/internal/conversation/app"
	execapp "github.com/mochyai/mochy/internal/execution/app"
	execdomain "github.com/mochyai/mochy/internal/execution/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/llm"
	"github.com/mochyai/mochy/internal/msg"
	"github.com/mochyai/mochy/internal/msg/wire"
	runapp "github.com/mochyai/mochy/internal/run/app"
	app "github.com/mochyai/mochy/internal/run/app/loop"
	domain "github.com/mochyai/mochy/internal/run/domain/loop"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/tool"
	"github.com/mochyai/mochy/internal/toolrt"
	toolsdomain "github.com/mochyai/mochy/internal/tools/domain"
	workapp "github.com/mochyai/mochy/internal/work/app"
	workdomain "github.com/mochyai/mochy/internal/work/domain"
)

// seedEntries appends raw log entries (including native ContextEpochEntry and
// ContextDeltaEntry) and any referenced CAS tool snapshots to h's branch under
// the current writer lease.
func seedEntries(t *testing.T, h *harness, snaps []wire.ToolSnapshot, entries ...wire.Entry) []wire.Committed {
	t.Helper()
	h.mem.mu.Lock()
	l := h.mem.lease
	h.mem.mu.Unlock()
	if l.Gen == 0 {
		l = h.mem.TakeLease()
	}
	hist, err := h.mem.d.Stores.Conversation.ReadMessages(t.Context(), h.mem.branch)
	if err != nil {
		t.Fatalf("ReadMessages(%s): %v", h.mem.branch, err)
	}
	var committed []wire.Committed
	var head kernel.Seq
	h.mem.tx(func(ctx context.Context, _ store.Tx, li *actapp.Listing) error {
		committed, head = nil, 0
		if len(snaps) > 0 {
			if err := convapp.PutSnapshots(ctx, h.mem.conv(li), snaps, h.clock.Now()); err != nil {
				return err
			}
		}
		var err error
		committed, head, err = h.mem.stores().AppendEntries(ctx, li, h.mem.branch, hist.View.Head, &l, entries)
		return err
	})
	h.mem.seeded = head
	return committed
}

type contextCounts struct {
	legacyEpochs int
	legacyDeltas int
	nativeEpochs int
	nativeDeltas int
}

func countContextEntries(entries []wire.PathEntry) contextCounts {
	var c contextCounts
	for _, pe := range entries {
		switch e := pe.Entry.(type) {
		case wire.ContextEpochEntry:
			c.nativeEpochs++
		case wire.ContextDeltaEntry:
			c.nativeDeltas++
		case wire.Node:
			if e.Role == wire.RoleInjection && e.ContextEpoch != nil {
				c.legacyEpochs++
			}
			if e.Role == wire.RoleInjection && e.ContextDelta != nil {
				c.legacyDeltas++
			}
		}
	}
	return c
}

func mustSnapshot(t *testing.T, h *harness, name string) wire.ToolSnapshot {
	t.Helper()
	snap, ok := h.Snapshot(name)
	if !ok {
		t.Fatalf("tool snapshot %q not registered", name)
	}
	return snap
}

// acquireBranchRun starts run/exec on branch (separate from the harness's
// default b1/r1) and acquires its writer lease.
func acquireBranchRun(t *testing.T, m *mem, branch kernel.BranchID, exec kernel.ExecID, run, root kernel.RunID) kernel.LeaseRef {
	t.Helper()
	m.tx(func(ctx context.Context, tx store.Tx, _ *actapp.Listing) error {
		p, err := runapp.EncodeAttempt(runapp.AttemptPayload{Run: run, Exec: exec, Branch: branch})
		if err != nil {
			return err
		}
		item, _, err := m.d.Stores.Work.EnqueueTx(ctx, tx, workapp.EnqueueReq{
			Kind: runapp.KindAttempt, Key: workdomain.DedupeKey(run), Payload: p,
		})
		if err != nil {
			return err
		}
		_, _, err = m.d.Exec.StartIn(ctx, m.d.Exec.Unit(tx), execapp.StartCmd{
			ID: exec, Kind: execdomain.KindRun, Delivery: execdomain.Foreground,
			Work: workdomain.ItemID(item), Owner: "o1", Branch: branch, RootRun: root,
		})
		return err
	})
	it, _, err := m.d.Work.Get(t.Context(), workapp.RefKey(runapp.KindAttempt, workdomain.DedupeKey(run)))
	if err != nil {
		t.Fatalf("Work.Get(%s): %v", run, err)
	}
	s, _ := itemKinds(runapp.KindAttempt)
	held, done := m.d.DB.Process().Hold(t.Context(), it.FenceKey())
	t.Cleanup(done)
	in, err := m.d.Work.Acquire(held, it.ID(), time.Now(), s)
	if err != nil {
		t.Fatalf("Work.Acquire(%s): %v", run, err)
	}
	return in.Lease
}

// Reconciler normalizes NUL bytes in live skills, presets, and instructions
// before diffing (and before truncating skill descriptions), so NUL-bearing
// live inputs commit one ContextEpoch at the first boundary and never trigger
// a spurious ContextDelta on subsequent rounds or fresh runs.
func TestReconcilerNULNormalizationNoSpuriousDelta(t *testing.T) {
	t.Parallel()
	harnessesBoth(t, func(t *testing.T, newHarness harnessFactory) {
		t.Run("skill description", func(t *testing.T) {
			t.Parallel()
			cat := &fakeLiveCatalog{
				skills: []wire.SkillSummary{{Name: "deploy", Description: "deploy\x00to\x00prod"}},
			}
			h := newHarness(t,
				turn{calls: []llm.ToolCall{call("c1", "lookup", "{}")}, stop: "tool_calls"},
				turn{text: "run1 done", stop: "stop"},
			)
			h.catalog = cat
			h.spec = func(s *app.AttemptSpec) { s.Config.Selection.Skills = []string{"deploy"} }
			h.tool("activate_skill", idem, reply("ok"))
			h.tool("lookup", idem, reply("found"))
			h.mustDrive(app.Ended)

			if h.model.calls() != 2 {
				t.Fatalf("run 1 model calls = %d, want 2", h.model.calls())
			}
			hist1 := h.mem.History()
			if got := countContextEntries(hist1.View.Entries); got != (contextCounts{nativeEpochs: 1}) {
				t.Fatalf("after run 1 context counts = %+v, want 1 native epoch and 0 deltas", got)
			}
			ep, ok := findFirstNativeEpoch(hist1.View.Entries)
			if !ok || len(ep.Env.Skills) != 1 || ep.Env.Skills[0].Description != "deploy\uFFFDto\uFFFDprod" {
				t.Fatalf("epoch skills = %+v, want sanitized description", ep.Env.Skills)
			}
			if r1 := strings.Join(render(h.model.input(0)), "\n"); !strings.Contains(r1, "deploy\uFFFDto\uFFFDprod") || strings.Contains(r1, "\x00") {
				t.Fatalf("round 1 request did not sanitize skill description:\n%s", r1)
			}

			// Second run on the same branch reloads from store and must add no Delta.
			h.mem.Seed(msg.Node{ID: "u2", Meta: msg.NodeMeta{Kind: wire.RoleUser}, Msg: llm.UserMessage("again")})
			h.model.turns = []turn{{text: "run2 done", stop: "stop"}}
			if res, err := h.driveRun(t.Context(), "r2", false); err != nil || res.Kind != app.Ended {
				t.Fatalf("driveRun r2 = %+v, %v", res, err)
			}
			if got := countContextEntries(h.mem.History().View.Entries); got != (contextCounts{nativeEpochs: 1}) {
				t.Fatalf("after run 2 context counts = %+v, want 1 native epoch and 0 deltas", got)
			}
		})

		t.Run("skill description exceeding truncation budget", func(t *testing.T) {
			t.Parallel()
			budgetBytes := domain.MaxSkillDescTokens * toolsdomain.BytesPerToken
			// nearCap is <= budgetBytes raw but exceeds budgetBytes after NUL -> U+FFFD
			// expansion, proving sanitization runs before truncation.
			nearCap := strings.Repeat("x", budgetBytes-60) + strings.Repeat("\x00", 30) + "TAIL"
			overCap := strings.Repeat("a\x00", budgetBytes)
			cat := &fakeLiveCatalog{
				skills: []wire.SkillSummary{
					{Name: "near-cap", Description: nearCap},
					{Name: "over-cap", Description: overCap},
				},
			}
			h := newHarness(t,
				turn{calls: []llm.ToolCall{call("c1", "lookup", "{}")}, stop: "tool_calls"},
				turn{text: "run1 done", stop: "stop"},
			)
			h.catalog = cat
			h.spec = func(s *app.AttemptSpec) { s.Config.Selection.Skills = []string{"near-cap", "over-cap"} }
			h.tool("activate_skill", idem, reply("ok"))
			h.tool("lookup", idem, reply("found"))
			h.mustDrive(app.Ended)

			if h.model.calls() != 2 {
				t.Fatalf("run 1 model calls = %d, want 2", h.model.calls())
			}
			hist1 := h.mem.History()
			if got := countContextEntries(hist1.View.Entries); got != (contextCounts{nativeEpochs: 1}) {
				t.Fatalf("after run 1 context counts = %+v, want 1 native epoch and 0 deltas", got)
			}
			ep, ok := findFirstNativeEpoch(hist1.View.Entries)
			if !ok || len(ep.Env.Skills) != 2 {
				t.Fatalf("epoch skills = %+v, want 2 truncated skills", ep.Env.Skills)
			}
			for _, sk := range ep.Env.Skills {
				if len(sk.Description) > budgetBytes || !strings.HasSuffix(sk.Description, "…") || strings.Contains(sk.Description, "\x00") {
					t.Fatalf("skill %s description len=%d suffix=%q containsNUL=%v, want truncated sanitized <= %d bytes",
						sk.Name, len(sk.Description), sk.Description[max(0, len(sk.Description)-6):], strings.Contains(sk.Description, "\x00"), budgetBytes)
				}
			}

			// Fresh load on run 2 must still reconcile to Noop.
			h.mem.Seed(msg.Node{ID: "u2", Meta: msg.NodeMeta{Kind: wire.RoleUser}, Msg: llm.UserMessage("again")})
			h.model.turns = []turn{{text: "run2 done", stop: "stop"}}
			if res, err := h.driveRun(t.Context(), "r2", false); err != nil || res.Kind != app.Ended {
				t.Fatalf("driveRun r2 = %+v, %v", res, err)
			}
			if got := countContextEntries(h.mem.History().View.Entries); got != (contextCounts{nativeEpochs: 1}) {
				t.Fatalf("after run 2 context counts = %+v, want 1 native epoch and 0 deltas", got)
			}
		})

		t.Run("preset name", func(t *testing.T) {
			t.Parallel()
			cat := &fakeLiveCatalog{
				presets: []wire.PresetSummary{{ID: "p1", Name: "Code\x00Reviewer", Description: "checks\x00diffs"}},
			}
			h := newHarness(t,
				turn{calls: []llm.ToolCall{call("c1", "lookup", "{}")}, stop: "tool_calls"},
				turn{text: "run1 done", stop: "stop"},
			)
			h.catalog = cat
			h.tool("Agent", delegator, reply("ok"))
			h.tool("lookup", idem, reply("found"))
			h.mustDrive(app.Ended)

			if h.model.calls() != 2 {
				t.Fatalf("run 1 model calls = %d, want 2", h.model.calls())
			}
			hist1 := h.mem.History()
			if got := countContextEntries(hist1.View.Entries); got != (contextCounts{nativeEpochs: 1}) {
				t.Fatalf("after run 1 context counts = %+v, want 1 native epoch and 0 deltas", got)
			}
			ep, ok := findFirstNativeEpoch(hist1.View.Entries)
			if !ok || len(ep.Env.SavedAgents) != 1 || ep.Env.SavedAgents[0].Name != "Code\uFFFDReviewer" {
				t.Fatalf("epoch saved agents = %+v, want sanitized preset name", ep.Env.SavedAgents)
			}

			h.mem.Seed(msg.Node{ID: "u2", Meta: msg.NodeMeta{Kind: wire.RoleUser}, Msg: llm.UserMessage("again")})
			h.model.turns = []turn{{text: "run2 done", stop: "stop"}}
			if res, err := h.driveRun(t.Context(), "r2", false); err != nil || res.Kind != app.Ended {
				t.Fatalf("driveRun r2 = %+v, %v", res, err)
			}
			if got := countContextEntries(h.mem.History().View.Entries); got != (contextCounts{nativeEpochs: 1}) {
				t.Fatalf("after run 2 context counts = %+v, want 1 native epoch and 0 deltas", got)
			}
		})

		t.Run("instructions", func(t *testing.T) {
			t.Parallel()
			h := newHarness(t,
				turn{calls: []llm.ToolCall{call("c1", "lookup", "{}")}, stop: "tool_calls"},
				turn{text: "run1 done", stop: "stop"},
			)
			h.system = "be\x00concise"
			h.tool("lookup", idem, reply("found"))
			h.mustDrive(app.Ended)

			if h.model.calls() != 2 {
				t.Fatalf("run 1 model calls = %d, want 2", h.model.calls())
			}
			hist1 := h.mem.History()
			if got := countContextEntries(hist1.View.Entries); got != (contextCounts{nativeEpochs: 1}) {
				t.Fatalf("after run 1 context counts = %+v, want 1 native epoch and 0 deltas", got)
			}
			wantSys := "be\uFFFDconcise"
			wantHash := wire.InstructionsHash(wantSys)
			ep, ok := findFirstNativeEpoch(hist1.View.Entries)
			if !ok || ep.Instructions != wantSys || ep.InstructionsHash != wantHash {
				t.Fatalf("epoch instructions = (%q, %q), want (%q, %q)", ep.Instructions, ep.InstructionsHash, wantSys, wantHash)
			}
			if got := h.model.input(0)[0]; got.Role != llm.System || got.Content != wantSys {
				t.Fatalf("round 1 system message = %+v, want %q", got, wantSys)
			}
			if hashes := contextStateHashes(t, h); !slices.Equal(hashes, []string{wantHash}) {
				t.Fatalf("context_state hashes = %v, want [%s]", hashes, wantHash)
			}

			h.mem.Seed(msg.Node{ID: "u2", Meta: msg.NodeMeta{Kind: wire.RoleUser}, Msg: llm.UserMessage("again")})
			h.model.turns = []turn{{text: "run2 done", stop: "stop"}}
			if res, err := h.driveRun(t.Context(), "r2", false); err != nil || res.Kind != app.Ended {
				t.Fatalf("driveRun r2 = %+v, %v", res, err)
			}
			if got := countContextEntries(h.mem.History().View.Entries); got != (contextCounts{nativeEpochs: 1}) {
				t.Fatalf("after run 2 context counts = %+v, want 1 native epoch and 0 deltas", got)
			}
		})
	})
}

func findFirstNativeEpoch(entries []wire.PathEntry) (wire.ContextEpoch, bool) {
	for _, pe := range entries {
		if ep, ok := pe.Entry.(wire.ContextEpochEntry); ok {
			return ep.ContextEpoch, true
		}
	}
	return wire.ContextEpoch{}, false
}

func findLastNativeEpoch(entries []wire.PathEntry) (wire.ContextEpoch, bool) {
	for i := len(entries) - 1; i >= 0; i-- {
		if ep, ok := entries[i].Entry.(wire.ContextEpochEntry); ok {
			return ep.ContextEpoch, true
		}
	}
	return wire.ContextEpoch{}, false
}

// Native ContextEpochEntry and ContextDeltaEntry seeded directly into the store
// compile their frozen Text into user messages, the epoch's as the snapshot
// at the head and the delta's at its committed position,
// resolve their CAS tool snapshots, reconcile to Noop when live state matches,
// and replay identically across crash takeover with zero Layer-1 prefix drift.
func TestSeededNativeContextEntriesContinueAndTakeover(t *testing.T) {
	t.Parallel()
	harnesses(t, func(t *testing.T, newHarness harnessFactory) {
		ctx, cancel := context.WithCancelCause(t.Context())
		h := newHarness(t,
			turn{calls: []llm.ToolCall{call("c1", "write", "{}")}, stop: "tool_calls"},
			turn{hook: func() { cancel(errGiveUp) }, err: errInfra},
		)
		var drifts atomic.Int32
		h.onPrefixDrift = func(pd app.PrefixDrift) {
			drifts.Add(1)
			t.Errorf("unexpected prefix drift in run %s: %+v", pd.Run, pd.Check)
		}
		h.system = "native sys"
		h.tool("read", idem, reply("read-ok"))
		h.tool("write", idem, reply("write-ok"))
		readSnap := mustSnapshot(t, h, "read")
		writeSnap := mustSnapshot(t, h, "write")

		const (
			epochText = "<system-reminder>\nNative epoch baseline.\n</system-reminder>"
			deltaText = "<system-reminder>\nAdded tools now available: write.\n</system-reminder>"
		)
		committed := seedEntries(t, h, []wire.ToolSnapshot{readSnap, writeSnap},
			wire.ContextEpochEntry{
				ContextEpoch: wire.ContextEpoch{
					Tools:            []wire.ToolRef{{Name: "read", Hash: readSnap.Hash}},
					Instructions:     "native sys",
					InstructionsHash: wire.InstructionsHash("native sys"),
					Notes:            []string{wire.ContextNoteUntrustedData, wire.ContextNoteChatFileLinks},
					Reason:           wire.EpochReasonInitial,
					Layout:           domain.ContextLayout,
				},
				Text: epochText,
			},
			wire.Node{
				ID:     "a1",
				Role:   wire.RoleAssistant,
				Origin: wire.Origin{Run: "r0"},
				Parts:  wire.Parts{wire.Text{Text: "first answer"}},
			},
			wire.Node{
				ID:    "u1",
				Role:  wire.RoleUser,
				Parts: wire.Parts{wire.Text{Text: "follow up"}},
			},
			wire.ContextDeltaEntry{
				ContextDelta: wire.ContextDelta{
					AddTools: []wire.ToolRef{{Name: "write", Hash: writeSnap.Hash}},
				},
				Text: deltaText,
			},
		)
		if committed[0].No != 0 || committed[3].No != 0 {
			t.Fatalf("native context entries consumed node numbers: epoch=%d delta=%d", committed[0].No, committed[3].No)
		}

		// First attempt executes round 1 and crashes before round 2 completes.
		if _, err := h.drive(ctx, false); !errors.Is(err, errGiveUp) {
			t.Fatalf("first attempt err = %v, want errGiveUp", err)
		}
		if h.model.calls() != 2 {
			t.Fatalf("first attempt model calls = %d, want 2", h.model.calls())
		}
		wantReq0 := []string{
			"system:native sys",
			"developer:" + epochText,
			"user:hello",
			"assistant:first answer",
			"user:follow up",
			"developer:" + deltaText,
		}
		if got := render(h.model.input(0)); !slices.Equal(got, wantReq0) {
			t.Fatalf("continue request = %v\nwant             = %v", got, wantReq0)
		}
		if got := toolNames(h.model.toolsAt(0)); !slices.Equal(got, []string{"read", "write"}) {
			t.Fatalf("continue tools = %v, want [read write]", got)
		}
		if got := countContextEntries(h.mem.History().View.Entries); got != (contextCounts{nativeEpochs: 1, nativeDeltas: 1}) {
			t.Fatalf("after continue context counts = %+v, want only seeded native epoch + delta", got)
		}

		reqBeforeCrash := withoutEinoIDs(h.model.input(1))
		toolsBeforeCrash := toolNames(h.model.toolsAt(1))

		// Takeover attempt reloads from store and must compile the exact same
		// request, then run another tool round without prefix drift.
		h.model.turns = []turn{
			{calls: []llm.ToolCall{call("c2", "read", "{}")}, stop: "tool_calls"},
			{text: "done after takeover", stop: "stop"},
		}
		h.mustDrive(app.Ended)

		reqAfterTakeover := withoutEinoIDs(h.model.input(2))
		wantJSON, err := json.Marshal(reqBeforeCrash)
		if err != nil {
			t.Fatal(err)
		}
		gotJSON, err := json.Marshal(reqAfterTakeover)
		if err != nil {
			t.Fatal(err)
		}
		if string(gotJSON) != string(wantJSON) {
			t.Fatalf("takeover request drifted:\ngot  %s\nwant %s", gotJSON, wantJSON)
		}
		if got := toolNames(h.model.toolsAt(2)); !slices.Equal(got, toolsBeforeCrash) {
			t.Fatalf("takeover tools = %v, want %v", got, toolsBeforeCrash)
		}
		if got := countContextEntries(h.mem.History().View.Entries); got != (contextCounts{nativeEpochs: 1, nativeDeltas: 1}) {
			t.Fatalf("after takeover context counts = %+v, want only seeded native epoch + delta", got)
		}
		if drifts.Load() != 0 {
			t.Fatalf("prefix drifts = %d, want 0", drifts.Load())
		}
	})
}

// Compaction whose cut lands immediately after a native ContextDeltaEntry
// records that entry's NodeRef in Segment.UpTo, and the post-compaction retry
// hides both the covered epoch and native delta while keeping the tail.
func TestCompactionUpToNativeContextDelta(t *testing.T) {
	t.Parallel()
	harnesses(t, func(t *testing.T, newHarness harnessFactory) {
		h := newHarness(t,
			turn{err: overflow()},
			turn{text: "<summary>compacted native delta</summary>", stop: "stop"},
			turn{text: "after compact", stop: "stop"},
		)
		h.system = "compact sys"
		h.tool("read", idem, reply("ok"))
		h.tool("write", idem, reply("ok"))
		readSnap := mustSnapshot(t, h, "read")
		writeSnap := mustSnapshot(t, h, "write")

		const (
			epochText = "<system-reminder>\nNative epoch before cut.\n</system-reminder>"
			deltaText = "<system-reminder>\nNative delta right before cut.\n</system-reminder>"
		)
		committed := seedEntries(t, h, []wire.ToolSnapshot{readSnap, writeSnap},
			wire.ContextEpochEntry{
				ContextEpoch: wire.ContextEpoch{
					Tools:            []wire.ToolRef{{Name: "read", Hash: readSnap.Hash}},
					Instructions:     "compact sys",
					InstructionsHash: wire.InstructionsHash("compact sys"),
					Notes:            []string{wire.ContextNoteUntrustedData, wire.ContextNoteChatFileLinks},
					Reason:           wire.EpochReasonInitial,
					Layout:           domain.ContextLayout,
				},
				Text: epochText,
			},
			wire.ContextDeltaEntry{
				ContextDelta: wire.ContextDelta{
					AddTools: []wire.ToolRef{{Name: "write", Hash: writeSnap.Hash}},
				},
				Text: deltaText,
			},
			wire.Node{
				ID:     "a_keep",
				Role:   wire.RoleAssistant,
				Origin: wire.Origin{Run: "r0"},
				Parts:  wire.Parts{wire.Text{Text: "kept reply"}},
			},
			wire.Node{
				ID:    "u_tail",
				Role:  wire.RoleUser,
				Parts: wire.Parts{wire.Text{Text: "continue"}},
			},
		)
		deltaRef := committed[1].Ref

		res := h.mustDrive(app.Ended)
		if res.Outcome.Kind != domain.OutcomeDone {
			t.Fatalf("outcome = %+v, want OutcomeDone", res.Outcome)
		}
		if h.model.calls() != 3 {
			t.Fatalf("model calls = %d, want 3 (overflow, summary, retry)", h.model.calls())
		}

		hist := h.mem.History()
		if hist.Segment == nil {
			t.Fatal("expected committed Segment after compaction, got nil")
		}
		if hist.Segment.UpTo != deltaRef {
			t.Fatalf("Segment.UpTo = %v, want native delta ref %v", hist.Segment.UpTo, deltaRef)
		}
		if hist.Segment.Summary != "compacted native delta" {
			t.Fatalf("Segment.Summary = %q, want %q", hist.Segment.Summary, "compacted native delta")
		}

		// Summary request saw the native delta; retried request hides it.
		if !hasContent(h.model.input(1), deltaText) {
			t.Fatalf("summary request missing native delta before cut: %v", render(h.model.input(1)))
		}
		retry := h.model.input(2)
		if hasContent(retry, deltaText) || hasContent(retry, epochText) {
			t.Fatalf("post-compaction request leaked hidden native context entries: %v", render(retry))
		}
		if !hasContent(retry, domain.Handoff("compacted native delta")) || !hasContent(retry, "kept reply") || !hasContent(retry, "continue") {
			t.Fatalf("post-compaction request missing handoff or kept tail: %v", render(retry))
		}
		if got := countContextEntries(hist.View.Entries); got != (contextCounts{nativeEpochs: 2, nativeDeltas: 1}) {
			t.Fatalf("post-compaction context counts = %+v, want 2 native epochs, 1 native delta, 0 legacy", got)
		}
		ep, ok := findLastNativeEpoch(hist.View.Entries)
		if !ok || ep.Reason != wire.EpochReasonCompaction || ep.SegmentID != hist.Segment.ID {
			t.Fatalf("post-compaction epoch = %+v (ok=%v), want reason=%q segment_id=%q",
				ep, ok, wire.EpochReasonCompaction, hist.Segment.ID)
		}
	})
}

// Delegate fork:true forks at the parent's LastClosed even when it is a native
// ContextEpochEntry or ContextDeltaEntry: the child path inherits that native
// entry, and driving the child with unchanged live state reconciles to Noop.
func TestDelegateForkAtNativeLastClosed(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name      string
		withDelta bool
	}{
		{name: "native epoch at LastClosed", withDelta: false},
		{name: "native delta at LastClosed", withDelta: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			harnesses(t, func(t *testing.T, newHarness harnessFactory) {
				h := newHarness(t, turn{
					calls: []llm.ToolCall{call("c_agent", "Agent", `{"description":"check","prompt":"inspect","fork":true}`)},
					stop:  "tool_calls",
				})
				h.system = "fork sys"
				h.tool("Agent", delegator, deferring(tool.DeferDelegation))
				h.tool("read", idem, reply("ok"))
				agentSnap := mustSnapshot(t, h, "Agent")
				readSnap := mustSnapshot(t, h, "read")

				const (
					epochText = "<system-reminder>\nParent native epoch.\n</system-reminder>"
					deltaText = "<system-reminder>\nParent native delta.\n</system-reminder>"
				)
				var toSeed []wire.Entry
				if tc.withDelta {
					toSeed = []wire.Entry{
						wire.ContextEpochEntry{
							ContextEpoch: wire.ContextEpoch{
								Tools:            []wire.ToolRef{{Name: "Agent", Hash: agentSnap.Hash}},
								Instructions:     "fork sys",
								InstructionsHash: wire.InstructionsHash("fork sys"),
								Notes:            []string{wire.ContextNoteUntrustedData, wire.ContextNoteChatFileLinks},
								Reason:           wire.EpochReasonInitial,
								Layout:           domain.ContextLayout,
							},
							Text: epochText,
						},
						wire.ContextDeltaEntry{
							ContextDelta: wire.ContextDelta{
								AddTools: []wire.ToolRef{{Name: "read", Hash: readSnap.Hash}},
							},
							Text: deltaText,
						},
					}
				} else {
					toSeed = []wire.Entry{
						wire.ContextEpochEntry{
							ContextEpoch: wire.ContextEpoch{
								Tools: []wire.ToolRef{
									{Name: "Agent", Hash: agentSnap.Hash},
									{Name: "read", Hash: readSnap.Hash},
								},
								Instructions:     "fork sys",
								InstructionsHash: wire.InstructionsHash("fork sys"),
								Notes:            []string{wire.ContextNoteUntrustedData, wire.ContextNoteChatFileLinks},
								Reason:           wire.EpochReasonInitial,
								Layout:           domain.ContextLayout,
							},
							Text: epochText,
						},
					}
				}
				committed := seedEntries(t, h, []wire.ToolSnapshot{agentSnap, readSnap}, toSeed...)
				wantLastClosed := committed[len(committed)-1].Ref

				// Parent calls Agent(fork:true) and parks with the open call;
				// LastClosed stays on the native entry immediately before it.
				h.mustDrive(app.Parked)
				parentHist := h.mem.History()
				if parentHist.View.LastClosed != wantLastClosed {
					t.Fatalf("parent LastClosed = %v, want native ref %v", parentHist.View.LastClosed, wantLastClosed)
				}

				// Fork the delegate child branch from the parent.
				const (
					childBranch kernel.BranchID = "b_child"
					childRun    kernel.RunID    = "r_child"
					childExec   kernel.ExecID   = "rx_child"
				)
				var fact wire.BranchForked
				h.mem.tx(func(ctx context.Context, _ store.Tx, li *actapp.Listing) error {
					fact = wire.BranchForked{}
					var err error
					fact, _, err = convapp.NewForkBranch().Do(ctx, h.mem.conv(li), convapp.ForkInput{
						Owner:  "o1",
						Parent: "b1",
						Kind:   wire.BranchDelegate,
						Child:  childBranch,
						Run:    childRun,
						Time:   h.clock.Now(),
					})
					return err
				})
				u0Ref := refOf(parentHist.View.Entries, "u0")
				if fact.At != u0Ref || fact.AtNo != parentHist.View.Entries[0].No {
					t.Fatalf("BranchForked fact = (%v, no=%d), want last numbered node (%v, no=%d)",
						fact.At, fact.AtNo, u0Ref, parentHist.View.Entries[0].No)
				}

				childBefore, err := h.mem.d.Stores.Conversation.ReadMessages(t.Context(), childBranch)
				if err != nil {
					t.Fatalf("ReadMessages(%s): %v", childBranch, err)
				}
				if childBefore.View.LastClosed != wantLastClosed {
					t.Fatalf("child LastClosed = %v, want %v", childBefore.View.LastClosed, wantLastClosed)
				}
				if !slices.ContainsFunc(childBefore.View.Entries, func(pe wire.PathEntry) bool { return pe.Ref == wantLastClosed }) {
					t.Fatalf("child path missing native LastClosed %v: %+v", wantLastClosed, childBefore.View.Entries)
				}
				beforeCounts := countContextEntries(childBefore.View.Entries)

				// Drive the child branch with unchanged live state: first boundary
				// must reconcile to Noop and reuse the inherited native context.
				childLease := acquireBranchRun(t, h.mem, childBranch, childExec, childRun, "r1")
				h.mem.tx(func(ctx context.Context, _ store.Tx, li *actapp.Listing) error {
					_, _, err := h.mem.stores().AppendEntries(ctx, li, childBranch, childBefore.View.Head, &childLease, []wire.Entry{
						wire.Node{ID: "u_child", Role: wire.RoleUser, Parts: wire.Parts{wire.Text{Text: "inspect"}}},
					})
					return err
				})
				h.model.turns = []turn{{text: "child done", stop: "stop"}}
				childSpec := app.AttemptSpec{
					Run: childRun, Exec: childExec, Owner: "o1", Tree: "t1", Branch: childBranch,
					RootRun: "r1", RootBranch: "b1", Lease: childLease,
					Config: app.AttemptConfig{Instructions: h.system},
				}
				res, err := h.driver().Drive(t.Context(), app.DriveInput{Spec: childSpec})
				if err != nil || res.Kind != app.Ended || res.Outcome.Kind != domain.OutcomeDone {
					t.Fatalf("child Drive = %+v, %v, want Ended/OutcomeDone", res, err)
				}

				childAfter, err := h.mem.d.Stores.Conversation.ReadMessages(t.Context(), childBranch)
				if err != nil {
					t.Fatalf("ReadMessages(%s) after drive: %v", childBranch, err)
				}
				if got := countContextEntries(childAfter.View.Entries); got != beforeCounts {
					t.Fatalf("child context counts after unchanged-state run = %+v, want %+v (ReconcileNoop)", got, beforeCounts)
				}
				childReq := render(h.model.input(1))
				wantReq := []string{"system:fork sys", "developer:" + epochText, "user:hello"}
				if tc.withDelta {
					wantReq = append(wantReq, "developer:"+deltaText)
				}
				wantReq = append(wantReq, "user:inspect")
				if !slices.Equal(childReq, wantReq) {
					t.Fatalf("child request = %v\nwant          = %v", childReq, wantReq)
				}
			})
		})
	}
}

// Raw history reads via convapp.NewReadHistory return seeded native
// ContextEpochEntry and ContextDeltaEntry with their native EntryTypes, and
// wire.Encode produces type.kind "context_epoch" and "context_delta".
func TestReadHistoryNativeContextEntriesWireEncode(t *testing.T) {
	t.Parallel()
	harnesses(t, func(t *testing.T, newHarness harnessFactory) {
		h := newHarness(t)
		h.tool("read", idem, reply("ok"))
		h.tool("write", idem, reply("ok"))
		readSnap := mustSnapshot(t, h, "read")
		writeSnap := mustSnapshot(t, h, "write")

		nextInstr := "updated sys"
		const (
			epochText = "<system-reminder>\nRaw history epoch.\n</system-reminder>"
			deltaText = "<system-reminder>\nRaw history delta.\n</system-reminder>"
		)
		committed := seedEntries(t, h, []wire.ToolSnapshot{readSnap, writeSnap},
			wire.ContextEpochEntry{
				ContextEpoch: wire.ContextEpoch{
					Tools:            []wire.ToolRef{{Name: "read", Hash: readSnap.Hash}},
					Instructions:     "initial sys",
					InstructionsHash: wire.InstructionsHash("initial sys"),
					Reason:           wire.EpochReasonInitial,
					Layout:           domain.ContextLayout,
				},
				Text: epochText,
			},
			wire.ContextDeltaEntry{
				ContextDelta: wire.ContextDelta{
					AddTools:         []wire.ToolRef{{Name: "write", Hash: writeSnap.Hash}},
					SetInstructions:  &nextInstr,
					InstructionsHash: wire.InstructionsHash(nextInstr),
				},
				Text: deltaText,
			},
		)
		epochRef, deltaRef := committed[0].Ref, committed[1].Ref

		var (
			entries   []wire.PathEntry
			instrHash string
		)
		err := h.mem.d.Stores.Conversation.View(t.Context(), func(ctx context.Context, rd convapp.Reads) error {
			rh := convapp.NewReadHistory(rd.Branches())
			got, next, err := rh.Do(ctx, "o1", "b1", wire.NodeRef{}, 50)
			if err != nil {
				return err
			}
			if next != nil {
				t.Fatalf("unexpected pagination cursor %v", *next)
			}
			entries = got

			cursor, err := rh.From(ctx, "o1", "b1", wire.NodeRef{})
			if err != nil {
				return err
			}
			page, more, err := cursor.Read(ctx, 50)
			if err != nil {
				return err
			}
			instrHash, _, err = cursor.ContextState(ctx, page, more != nil)
			return err
		})
		if err != nil {
			t.Fatalf("ReadHistory: %v", err)
		}
		if instrHash != wire.InstructionsHash(nextInstr) {
			t.Fatalf("InstructionsHash = %q, want %q", instrHash, wire.InstructionsHash(nextInstr))
		}

		var gotEpoch, gotDelta *wire.PathEntry
		for i := range entries {
			switch entries[i].Entry.(type) {
			case wire.ContextEpochEntry:
				gotEpoch = &entries[i]
			case wire.ContextDeltaEntry:
				gotDelta = &entries[i]
			}
		}
		if gotEpoch == nil || gotEpoch.Ref != epochRef || gotEpoch.No != 0 {
			t.Fatalf("ReadHistory epoch entry = %+v, want ref=%v no=0", gotEpoch, epochRef)
		}
		if gotDelta == nil || gotDelta.Ref != deltaRef || gotDelta.No != 0 {
			t.Fatalf("ReadHistory delta entry = %+v, want ref=%v no=0", gotDelta, deltaRef)
		}

		for _, tc := range []struct {
			entry    wire.Entry
			wantKind string
			wantText string
		}{
			{entry: gotEpoch.Entry, wantKind: wire.KindContextEpoch, wantText: epochText},
			{entry: gotDelta.Entry, wantKind: wire.KindContextDelta, wantText: deltaText},
		} {
			raw, err := wire.Encode(tc.entry)
			if err != nil {
				t.Fatalf("wire.Encode(%T): %v", tc.entry, err)
			}
			if raw.Type != (wire.EntryType{Kind: tc.wantKind, Version: 1}) {
				t.Fatalf("Encode(%T).Type = %+v, want {Kind:%q Version:1}", tc.entry, raw.Type, tc.wantKind)
			}
			encoded, err := json.Marshal(raw)
			if err != nil {
				t.Fatalf("json.Marshal(raw): %v", err)
			}
			var decoded struct {
				Type struct {
					Kind string `json:"kind"`
					V    int    `json:"v"`
				} `json:"type"`
				Body struct {
					Text string `json:"text"`
				} `json:"body"`
			}
			if err := json.Unmarshal(encoded, &decoded); err != nil {
				t.Fatalf("json.Unmarshal(encoded): %v", err)
			}
			if decoded.Type.Kind != tc.wantKind || decoded.Type.V != 1 || decoded.Body.Text != tc.wantText {
				t.Fatalf("encoded JSON = %s, want type.kind=%q v=1 body.text=%q", encoded, tc.wantKind, tc.wantText)
			}
			roundTripped, err := wire.Upcast(raw)
			if err != nil {
				t.Fatalf("wire.Upcast(%s): %v", tc.wantKind, err)
			}
			if roundTripped.Type() != raw.Type {
				t.Fatalf("Upcast type = %+v, want %+v", roundTripped.Type(), raw.Type)
			}
		}
	})
}

// The model loop writes only native ContextEpochEntry and ContextDeltaEntry
// across initial epoch, mid-run delta, instructions-only delta, and compaction
// re-bake: zero wire.Node carrying ContextEpoch or ContextDelta is emitted.
func TestLoopWritesNativeContextEntriesOnly(t *testing.T) {
	t.Parallel()
	harnesses(t, func(t *testing.T, newHarness harnessFactory) {
		cat := &fakeLiveCatalog{
			skills: []wire.SkillSummary{{Name: "deploy", Description: "v1 deploy"}},
		}
		h := newHarness(t,
			turn{calls: []llm.ToolCall{call("c1", "read", "{}")}, stop: "tool_calls"},
			turn{text: "run1 done", stop: "stop"},
		)
		h.system = "sys v1"
		h.catalog = cat
		h.spec = func(s *app.AttemptSpec) { s.Config.Selection.Skills = []string{"deploy"} }
		h.tool("activate_skill", idem, reply("ok"))
		h.tool("read", idem, func(ctx context.Context, inv toolrt.Invocation) (toolrt.Outcome, error) {
			h.tool("write", idem, reply("written"))
			cat.setSkills([]wire.SkillSummary{{Name: "deploy", Description: "v2 deploy"}})
			return reply("read ok")(ctx, inv)
		})
		h.mustDrive(app.Ended)

		// Run 2 changes instructions only -> text-free native ContextDeltaEntry.
		h.system = "sys v2"
		h.mem.Seed(msg.Node{ID: "u2", Meta: msg.NodeMeta{Kind: wire.RoleUser}, Msg: llm.UserMessage("second")})
		h.model.turns = []turn{{text: "run2 done", stop: "stop"}}
		if res, err := h.driveRun(t.Context(), "r2", false); err != nil || res.Kind != app.Ended {
			t.Fatalf("driveRun r2 = %+v, %v", res, err)
		}

		// Run 3 overflows -> compaction Segment + native compaction ContextEpochEntry.
		h.mem.Seed(msg.Node{ID: "u3", Meta: msg.NodeMeta{Kind: wire.RoleUser}, Msg: llm.UserMessage("compact me")})
		h.model.turns = []turn{
			{err: overflow()},
			{text: "<summary>compact summary</summary>", stop: "stop"},
			{text: "run3 done", stop: "stop"},
		}
		if res, err := h.driveRun(t.Context(), "r3", false); err != nil || res.Kind != app.Ended {
			t.Fatalf("driveRun r3 = %+v, %v", res, err)
		}

		hist := h.mem.History()
		counts := countContextEntries(hist.View.Entries)
		if counts != (contextCounts{nativeEpochs: 2, nativeDeltas: 2}) {
			t.Fatalf("context counts = %+v, want 2 native epochs, 2 native deltas, 0 legacy", counts)
		}
		for _, pe := range hist.View.Entries {
			switch e := pe.Entry.(type) {
			case wire.ContextEpochEntry, wire.ContextDeltaEntry:
				if pe.No != 0 {
					t.Fatalf("native context entry %T at %v got No=%d, want 0", e, pe.Ref, pe.No)
				}
			case wire.Node:
				if e.ContextEpoch != nil || e.ContextDelta != nil {
					t.Fatalf("loop emitted legacy context node at %v: %+v", pe.Ref, e)
				}
			}
		}
	})
}
