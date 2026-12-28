package loop_test

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/llm"
	modelapp "github.com/mochyai/mochy/internal/model/app"
	"github.com/mochyai/mochy/internal/msg"
	"github.com/mochyai/mochy/internal/msg/wire"
	app "github.com/mochyai/mochy/internal/run/app/loop"
	domain "github.com/mochyai/mochy/internal/run/domain/loop"
)

// TestProactiveCompactionTriggersBeforeCall verifies that when estimated
// context tokens reach CompactionThreshold, the loop proactively runs
// StepCompact before the model call (without waiting for an upstream overflow),
// does not repeat compaction right after committing the segment, and sends the
// compacted history on the subsequent model call.
func TestProactiveCompactionTriggersBeforeCall(t *testing.T) {
	t.Parallel()
	harnesses(t, func(t *testing.T, newHarness harnessFactory) {
		h := newHarness(t)
		h.system = "SYS"
		h.spec = func(s *app.AttemptSpec) {
			s.Config.CompactionThreshold = 50_000
		}

		// Seed a completed turn with real upstream usage (49_500 tokens) plus a
		// new user turn whose rough byte/4 estimate pushes context >= 50_000.
		h.mem.Seed(
			msg.Node{ID: "seed1", Msg: llm.UserMessage("earlier question")},
			msg.Node{
				ID: "seed2",
				Meta: msg.NodeMeta{
					Kind:   wire.RoleAssistant,
					Origin: wire.Origin{Run: "r0"},
					Usage:  &wire.TokenUsage{Input: 45_000, Output: 4_500},
				},
				Msg: llm.AssistantMessage("earlier answer", nil),
			},
			msg.Node{
				ID:   "seed3",
				Meta: msg.NodeMeta{Kind: wire.RoleUser, Origin: wire.Origin{Run: "r1"}},
				Msg:  llm.UserMessage(strings.Repeat("q", 2400)),
			},
		)

		m := &windowModel{
			window:    1_000_000, // Never overflows passively.
			summaries: []turn{{text: "<summary>proactive summary</summary>", stop: "stop"}},
			replies:   []turn{{text: "after compact reply", stop: "stop"}},
		}
		var purposes []string
		windowed(h, m, nil, &purposes)

		res := h.mustDrive(app.Ended)
		if res.Outcome.Kind != domain.OutcomeDone {
			t.Fatalf("outcome = %+v, want done", res.Outcome)
		}
		// Must compact first, then make a single run call (no repeat compaction).
		if want := []string{"compaction", "run"}; !slices.Equal(purposes, want) {
			t.Fatalf("purposes = %v, want %v", purposes, want)
		}
		all := m.requests()
		if len(all) != 2 || !isSummary(all[0]) || isSummary(all[1]) {
			t.Fatalf("requests = %d, want [summary, reply]", len(all))
		}
		if !hasContent(all[1], domain.Handoff("proactive summary")) || hasContent(all[1], "earlier question") {
			t.Fatalf("reply request did not use compacted context: %v", short(all[1]))
		}
		hist, err := h.mem.d.Stores.Conversation.ReadMessages(t.Context(), "b1")
		if err != nil || hist.Segment == nil || hist.Segment.Summary != "proactive summary" {
			t.Fatalf("segment = %+v, err = %v", hist.Segment, err)
		}
	})
}

// TestManualCompactionAndCrashIdempotency verifies a CompactOnly run summarizes
// history up to PrevCut, emits compaction step/activity events, finishes
// without sending a reply call, and that a crash-retry Drive after segment
// commit immediately finishes cleanly without re-summarizing.
func TestManualCompactionAndCrashIdempotency(t *testing.T) {
	t.Parallel()
	harnesses(t, func(t *testing.T, newHarness harnessFactory) {
		h := newHarness(t)
		h.system = "SYS"
		h.spec = func(s *app.AttemptSpec) {
			s.Kind = "compact"
			s.CompactOnly = true
		}

		seedPath(h, "u:turn 1", "a:answer 1", "u:turn 2", "a:answer 2")

		m := &windowModel{
			window:    1_000_000,
			summaries: []turn{{text: "<summary>manual handoff</summary>", stop: "stop"}},
		}
		var purposes []string
		h.bindFn = func(_ context.Context, spec modelapp.CallSpec) (modelapp.Bound, error) {
			purposes = append(purposes, spec.Purpose)
			var cm llm.ToolCallingChatModel = m
			return modelapp.Bound{Model: cm}, nil
		}

		res := h.mustDrive(app.Ended)
		if res.Outcome.Kind != domain.OutcomeDone {
			t.Fatalf("manual compact outcome = %+v, want done", res.Outcome)
		}
		if want := []string{"compaction"}; !slices.Equal(purposes, want) {
			t.Fatalf("purposes = %v, want %v", purposes, want)
		}
		hist, err := h.mem.d.Stores.Conversation.ReadMessages(t.Context(), "b1")
		if err != nil || hist.Segment == nil || hist.Segment.Summary != "manual handoff" {
			t.Fatalf("segment = %+v, err = %v", hist.Segment, err)
		}
		if trace := steps(h); !strings.Contains(trace, "start") || !strings.Contains(trace, "done") || !strings.Contains(trace, "start@{") {
			t.Fatalf("expected compaction step and activity events, got %q", trace)
		}

		// Simulate a crash after segment commit and retry of the same CompactOnly run:
		// PrevCut is now -1, so Drive finishes immediately with zero model calls.
		purposes = nil
		h.spec = func(s *app.AttemptSpec) {
			s.Run = kernel.RunID("r2")
			s.Kind = "compact"
			s.CompactOnly = true
		}
		res2 := h.mustDrive(app.Ended)
		if res2.Outcome.Kind != domain.OutcomeDone {
			t.Fatalf("retry outcome = %+v, want done", res2.Outcome)
		}
		if len(purposes) != 0 {
			t.Fatalf("retry made unexpected model calls: %v", purposes)
		}
	})
}
