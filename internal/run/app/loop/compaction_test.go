package loop_test

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/cloudwego/eino/schema"

	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/msg"
	"github.com/mochyai/mochy/internal/msg/wire"
	app "github.com/mochyai/mochy/internal/run/app/loop"
	domain "github.com/mochyai/mochy/internal/run/domain/loop"
	"github.com/mochyai/mochy/internal/runevent"
	"github.com/mochyai/mochy/internal/tool"
	"github.com/mochyai/mochy/internal/toolrt"
)

func bulk(size int) toolFunc {
	return func(context.Context, toolrt.Invocation) (toolrt.Outcome, error) {
		return toolrt.Outcome{Result: &schema.ToolResult{Parts: []schema.ToolOutputPart{
			{Type: schema.ToolPartTypeText, Text: strings.Repeat("r", size)}}}}, nil
	}
}

// Old TestAutoCompactionOverflowRetriesOnSummary and
// TestAutoCompactionRunningAgent: a tool result overflows the next
// request. The path before the latest reply is summarized with the run's
// own instructions and tools, a segment commits, and the request is sent
// again with the summary and the reply on: the run finishes there, and
// later rounds keep the compacted context. Raw history is unchanged, and
// every request is its own model call: the refused one, the summary
// (Purpose compaction) and the retry.
func TestOverflowCompactsAndRetries(t *testing.T) {
	t.Parallel()
	harnesses(t, func(t *testing.T, newHarness harnessFactory) {
		big := strings.Repeat("u", 30000)
		h := newHarness(t)
		seedPath(h, "u:"+big)
		h.system = "SYS"
		h.tool("bulk", tool.Traits{ConcurrentSafe: tool.Yes}, bulk(35000))
		h.tool("small", tool.Traits{ConcurrentSafe: tool.Yes}, reply("ok"))
		m := &windowModel{window: 50000, replies: []turn{
			{calls: []schema.ToolCall{call("c1", "bulk", `{}`)}},
			{calls: []schema.ToolCall{call("c2", "small", `{}`)}},
			{text: "finished", stop: "stop"},
		}}
		var purposes []string
		windowed(h, m, nil, &purposes)
		res := h.mustDrive(app.Ended)
		if res.Outcome.Kind != domain.OutcomeDone {
			t.Fatalf("outcome %+v", res.Outcome)
		}
		if want := []string{"run", "compaction", "run"}; !slices.Equal(purposes, want) {
			t.Fatalf("purposes %v, want %v", purposes, want)
		}
		sums := m.summaryRequests()
		if len(sums) != 1 {
			t.Fatalf("%d summary requests", len(sums))
		}
		s := sums[0]
		if s[0].Role != schema.System || s[0].Content != "SYS" || !hasContent(s, big) || hasContent(s, "rrrr") ||
			s[len(s)-1].Content != domain.CompactionPrompt {
			t.Fatalf("summary request lost the session prefix: %v", short(s))
		}
		// c1, the refused request, the summary, its retry (c2), the final reply.
		all := m.requests()
		if n := len(all); n != 5 || !isSummary(all[2]) {
			t.Fatalf("%d requests", n)
		}
		retry, last := all[3], all[4]
		for _, in := range [][]*schema.Message{retry, last} {
			if len(in) < 3 || in[0].Content != "SYS" || in[1].Content != baseEpochText() || in[2].Content != domain.Handoff("goal: big task") || hasContent(in, big) {
				t.Fatalf("a later request resent the compacted context: %v", short(in))
			}
		}
		if len(retry) != 5 || retry[3].ToolCalls[0].ID != "c1" || retry[4].Content != strings.Repeat("r", 35000) {
			t.Fatalf("retry %v", short(retry))
		}
		nodes := h.mem.Nodes()
		if len(nodes) != 6 || nodes[0].Msg.Content != big || nodes[5].Msg.Content != "finished" {
			t.Fatalf("raw history %v", h.roles())
		}
		hist, err := h.mem.d.Stores.Conversation.ReadMessages(t.Context(), "b1")
		if err != nil || hist.Segment == nil || hist.Segment.Summary != "goal: big task" {
			t.Fatalf("segment %+v %v", hist.Segment, err)
		}
		keepIdx := nodeIndex(hist.View.Entries, nodes[1].ID)
		if keepIdx < 1 || hist.Segment.UpTo != hist.View.Entries[keepIdx-1].Ref {
			t.Fatalf("segment UpTo = %v, keepIdx = %d, nodes = %+v", hist.Segment.UpTo, keepIdx, hist.View.Entries)
		}
		var keep app.ContextStart
		snaps := 0
		for _, c := range h.mem.Chunks() {
			if c.Event.Type == runevent.ActivitySnapshot {
				snaps++
				if err := json.Unmarshal(c.Event.Value, &keep); err != nil || c.Event.MessageID != app.ContextCompaction {
					t.Fatal(err)
				}
			}
		}
		if snaps != 1 || keep.UID != string(nodes[1].ID) || keep.MessageID != hist.View.Entries[keepIdx].No {
			t.Fatalf("context start %+v of %d, kept node %v", keep, snaps, hist.View.Entries[keepIdx])
		}
	})
}

// Old TestAutoCompactionReportsProgress: streaming clients see the step
// after the results the request held and before the retried reply, the
// context start marked inside it; it ends even when compaction fails.
func TestCompactionReportsProgress(t *testing.T) {
	t.Parallel()
	harnesses(t, func(t *testing.T, newHarness harnessFactory) {
		t.Run("committed", func(t *testing.T) {
			t.Parallel()
			h := newHarness(t)
			seedPath(h, "u:"+strings.Repeat("u", 30000))
			h.tool("bulk", tool.Traits{ConcurrentSafe: tool.Yes}, bulk(35000))
			m := &windowModel{window: 50000, replies: []turn{{calls: []schema.ToolCall{call("c1", "bulk", `{}`)}}, {text: "finished"}}}
			var purposes []string
			windowed(h, m, nil, &purposes)
			h.mustDrive(app.Ended)
			nodes := h.mem.Nodes()
			hist, _ := h.mem.d.Stores.Conversation.ReadMessages(t.Context(), "b1")
			keepIdx := nodeIndex(hist.View.Entries, nodes[1].ID)
			if keepIdx < 0 {
				t.Fatalf("kept node %q not found in history", nodes[1].ID)
			}
			want := fmt.Sprintf(`result start start@{"message_id":%d,"message_uid":%q,"summary":"goal: big task"} done text`, hist.View.Entries[keepIdx].No, nodes[1].ID)
			if got := steps(h); got != want {
				t.Fatalf("trace %s\nwant  %s", got, want)
			}
			var started []runevent.CompactionStarted
			for i, c := range h.mem.Chunks() {
				if c.Event.Type == runevent.Custom && c.Event.Name == runevent.CompactionStartedName {
					if i == 0 || h.mem.Chunks()[i-1].Event.Type != runevent.StepStarted || h.mem.Chunks()[i-1].Event.StepName != app.ContextCompaction {
						t.Fatalf("compaction_started must immediately follow STEP_STARTED, got prev=%+v", h.mem.Chunks()[max(0, i-1)].Event)
					}
					var v runevent.CompactionStarted
					if err := json.Unmarshal(c.Event.Value, &v); err != nil {
						t.Fatal(err)
					}
					started = append(started, v)
				}
			}
			if len(started) != 1 || started[0].MessageID != hist.View.Entries[keepIdx].No || started[0].UID != string(nodes[1].ID) {
				t.Fatalf("compaction_started = %+v, want [{MessageID:%d UID:%q}]", started, hist.View.Entries[keepIdx].No, nodes[1].ID)
			}
		})
		t.Run("failed", func(t *testing.T) {
			t.Parallel()
			h := newHarness(t)
			seedPath(h, "u:"+strings.Repeat("u", 600), "a:ok", "u:"+strings.Repeat("v", 600))
			m := &windowModel{window: 1000, summaries: []turn{{calls: []schema.ToolCall{call("s1", "bulk", `{}`)}}}}
			h.tool("bulk", tool.Traits{ConcurrentSafe: tool.Yes}, bulk(1))
			var purposes []string
			windowed(h, m, nil, &purposes)
			res := h.mustDrive(app.Ended)
			if got := steps(h); got != "start done" || res.Outcome.Kind != domain.OutcomeFailed {
				t.Fatalf("trace %q, outcome %+v", got, res.Outcome)
			}
		})
	})
}

// Old TestAutoCompactionStillOverflowing: what must stay raw already
// exceeds the window, so one compaction cannot help. An overflow is
// compaction's to answer, not a failed call to retry: the request still
// too long after compacting ends the run after three calls (the request,
// its summary, the compacted request), with the upstream's rejection in
// the text and no retry notice.
func TestOverflowStillOverflowing(t *testing.T) {
	t.Parallel()
	harnesses(t, func(t *testing.T, newHarness harnessFactory) {
		h := newHarness(t)
		seedPath(h, "u:old", "a:ok", "u:"+strings.Repeat("u", 2000))
		m := &windowModel{window: 1000}
		var purposes []string
		windowed(h, m, nil, &purposes)
		res := h.mustDrive(app.Ended)
		o := res.Outcome
		if o.Kind != domain.OutcomeFailed || o.Failure != runevent.FailureContextOverflow ||
			o.Reason != "context still exceeds the model window after compaction: "+overflowText {
			t.Fatalf("outcome %+v", o)
		}
		if n := len(m.requests()); n != 3 || len(customs(h, app.RunRetryName)) != 0 {
			t.Fatalf("%d requests, retries %s", n, customs(h, app.RunRetryName))
		}
	})
}

// Old TestCompactionSingleMessage: a first request that alone exceeds the
// window has nothing to summarize; no summary is asked for. The run ends
// as the old one did: an upstream error (context_overflow) with the old
// text, no upstream text in it.
func TestOverflowWithNothingToCompact(t *testing.T) {
	t.Parallel()
	harnesses(t, func(t *testing.T, newHarness harnessFactory) {
		h := newHarness(t)
		seedPath(h, "u:"+strings.Repeat("x", 2000))
		m := &windowModel{window: 1000}
		var purposes []string
		windowed(h, m, nil, &purposes)
		res := h.mustDrive(app.Ended)
		if o := res.Outcome; o.Failure != runevent.FailureContextOverflow ||
			o.Reason != "compact context: invalid compaction boundary: no completed request to summarize" {
			t.Fatalf("outcome %+v", o)
		}
		if !slices.Equal(purposes, []string{"run"}) || steps(h) != "" {
			t.Fatalf("purposes %v, steps %q", purposes, steps(h))
		}
	})
}

// Old TestAutoCompactionIgnoresOtherErrors: other failures are retried by
// the model context without compacting.
func TestOtherFailuresDoNotCompact(t *testing.T) {
	t.Parallel()
	harnesses(t, func(t *testing.T, newHarness harnessFactory) {
		h := newHarness(t)
		m := &windowModel{window: 1000, replies: []turn{{err: fmt.Errorf("429 Too Many Requests: rate limit reached")}}}
		var purposes []string
		windowed(h, m, nil, &purposes)
		res := h.mustDrive(app.Ended)
		if res.Outcome.Kind != domain.OutcomeDone || !slices.Equal(purposes, []string{"run"}) || len(m.summaryRequests()) != 0 {
			t.Fatalf("outcome %+v, purposes %v", res.Outcome, purposes)
		}
	})
}

// Old TestAutoCompactionRetryKeepsCompactedContext and
// TestAutoCompactionFallbackReloadsCompactedContext: a call that fails
// after its compaction committed is retried with the compacted input, on
// its channel and on the next, never compacting again.
func TestRetryAfterCompactionSendsCompactedInput(t *testing.T) {
	t.Parallel()
	harnesses(t, func(t *testing.T, newHarness harnessFactory) {
		for _, switched := range []bool{false, true} {
			t.Run(fmt.Sprintf("switched=%v", switched), func(t *testing.T) {
				t.Parallel()
				big := strings.Repeat("u", 1600)
				h := newHarness(t)
				seedPath(h, "u:"+big, "a:ok", "u:"+strings.Repeat("v", 1000))
				first := &windowModel{window: 2000, replies: []turn{{err: fmt.Errorf("502 Bad Gateway: upstream unavailable")}}}
				var next *windowModel
				if switched {
					first.fail = fmt.Errorf("502 Bad Gateway: upstream unavailable")
					next = &windowModel{window: 2000}
				}
				var purposes []string
				windowed(h, first, next, &purposes)
				if res := h.mustDrive(app.Ended); res.Outcome.Kind != domain.OutcomeDone {
					t.Fatalf("outcome %+v", res.Outcome)
				}
				served := first
				if switched {
					served = next
				}
				reqs := served.requests()
				last := reqs[len(reqs)-1]
				if len(first.summaryRequests()) != 1 || hasContent(last, big) || !hasContent(last, "goal: big task") {
					t.Fatalf("summaries %d, last %v", len(first.summaryRequests()), short(last))
				}
				if switched && len(reqs) != 1 {
					t.Fatalf("next channel got %d requests", len(reqs))
				}
			})
		}
	})
}

// Live compaction emits the kept node's public UID via wire.NodeUID: empty for
// an imported unnamed reply (matching history reload), and its ID for a named
// reply, while keeping the internal node ID for CommitSegment.
func TestCompactionContextStartUID(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name    string
		replyID kernel.NodeID
		wantUID string
	}{
		{"unnamed reply", wire.UnnamedReplyPrefix + "9", ""},
		{"named reply", "reply-1", "reply-1"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			harnesses(t, func(t *testing.T, newHarness harnessFactory) {
				h := newHarness(t)
				h.mem = newMemOf(h.t, h.mem.d.DB.Engine())
				h.mem.Seed(
					msg.Node{ID: "u0", Meta: msg.NodeMeta{Kind: wire.RoleUser}, Msg: schema.UserMessage(strings.Repeat("u", 1000))},
					msg.Node{ID: tc.replyID, Meta: msg.NodeMeta{Kind: wire.RoleAssistant, Origin: wire.Origin{Run: "r0"}}, Msg: schema.AssistantMessage("ok", nil)},
					msg.Node{ID: "u2", Meta: msg.NodeMeta{Kind: wire.RoleUser}, Msg: schema.UserMessage(strings.Repeat("v", 500))},
				)
				m := &windowModel{window: 1200}
				var purposes []string
				windowed(h, m, nil, &purposes)
				if res := h.mustDrive(app.Ended); res.Outcome.Kind != domain.OutcomeDone {
					t.Fatalf("outcome %+v", res.Outcome)
				}
				hist, err := h.mem.d.Stores.Conversation.ReadMessages(t.Context(), "b1")
				if err != nil || hist.Segment == nil || hist.Segment.UpTo != refOf(hist.View.Entries, "u0") {
					t.Fatalf("segment %+v, err %v", hist.Segment, err)
				}
				keepIdx := nodeIndex(hist.View.Entries, tc.replyID)
				if keepIdx < 0 {
					t.Fatalf("kept node %q not found in history", tc.replyID)
				}
				var (
					keep  app.ContextStart
					raw   json.RawMessage
					snaps int
				)
				for _, c := range h.mem.Chunks() {
					if c.Event.Type == runevent.ActivitySnapshot && c.Event.MessageID == app.ContextCompaction {
						snaps++
						raw = c.Event.Value
						if err := json.Unmarshal(raw, &keep); err != nil {
							t.Fatal(err)
						}
					}
				}
				if snaps != 1 || keep.MessageID != hist.View.Entries[keepIdx].No || keep.UID != tc.wantUID {
					t.Fatalf("context start %+v (raw %s) of %d, want no=%d uid=%q", keep, raw, snaps, hist.View.Entries[keepIdx].No, tc.wantUID)
				}
				if tc.wantUID == "" && strings.Contains(string(raw), "message_uid") {
					t.Fatalf("unnamed reply emitted message_uid in %s", raw)
				}
			})
		})
	}
}
