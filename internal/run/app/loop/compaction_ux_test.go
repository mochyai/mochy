package loop_test

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"reflect"
	"strings"
	"testing"

	einomodel "github.com/cloudwego/eino/components/model"
	"github.com/cloudwego/eino/schema"

	modelapp "github.com/mochyai/mochy/internal/model/app"
	"github.com/mochyai/mochy/internal/msg"
	"github.com/mochyai/mochy/internal/msg/wire"
	app "github.com/mochyai/mochy/internal/run/app/loop"
	domain "github.com/mochyai/mochy/internal/run/domain/loop"
	"github.com/mochyai/mochy/internal/runevent"
	"github.com/mochyai/mochy/internal/tool"
	"github.com/mochyai/mochy/internal/toolrt"
)

func TestCompactionStartedAndSummaryEvents(t *testing.T) {
	t.Parallel()

	t.Run("manual compaction emits compaction_started and summary in snapshot", func(t *testing.T) {
		t.Parallel()
		harnesses(t, func(t *testing.T, newHarness harnessFactory) {
			h := newHarness(t)
			h.spec = func(s *app.AttemptSpec) {
				s.Kind = "compact"
				s.CompactOnly = true
			}
			seedPath(h, "u:turn 1", "a:answer 1", "u:turn 2", "a:answer 2")
			m := &windowModel{
				window:    1_000_000,
				summaries: []turn{{text: "<summary>manual summary body</summary>", stop: "stop"}},
			}
			h.bindFn = func(_ context.Context, _ modelapp.CallSpec) (modelapp.Bound, error) {
				var cm einomodel.ToolCallingChatModel = m
				return modelapp.Bound{Model: cm}, nil
			}
			res := h.mustDrive(app.Ended)
			if res.Outcome.Kind != domain.OutcomeDone {
				t.Fatalf("outcome = %+v, want done", res.Outcome)
			}
			hist, err := h.mem.d.Stores.Conversation.ReadMessages(t.Context(), "b1")
			if err != nil {
				t.Fatal(err)
			}
			keepIdx := nodeIndex(hist.View.Entries, "s3")
			if keepIdx < 0 {
				t.Fatalf("kept node s3 not found in %+v", hist.View.Entries)
			}
			keepNo := hist.View.Entries[keepIdx].No

			chunks := h.mem.Chunks()
			var (
				startedIdx  = -1
				customIdx   = -1
				snapshotIdx = -1
				finishedIdx = -1
				startedVal  runevent.CompactionStarted
				snapVal     app.ContextStart
			)
			for i, c := range chunks {
				switch {
				case c.Event.Type == runevent.StepStarted && c.Event.StepName == app.ContextCompaction:
					startedIdx = i
				case c.Event.Type == runevent.Custom && c.Event.Name == runevent.CompactionStartedName:
					customIdx = i
					if err := json.Unmarshal(c.Event.Value, &startedVal); err != nil {
						t.Fatal(err)
					}
				case c.Event.Type == runevent.ActivitySnapshot && c.Event.ActivityType == app.ContextCompaction:
					snapshotIdx = i
					if err := json.Unmarshal(c.Event.Value, &snapVal); err != nil {
						t.Fatal(err)
					}
				case c.Event.Type == runevent.StepFinished && c.Event.StepName == app.ContextCompaction:
					finishedIdx = i
				}
			}
			if startedIdx < 0 || customIdx != startedIdx+1 || snapshotIdx <= customIdx || finishedIdx <= snapshotIdx {
				t.Fatalf("unexpected ordering: started=%d custom=%d snapshot=%d finished=%d", startedIdx, customIdx, snapshotIdx, finishedIdx)
			}
			if startedVal.MessageID != keepNo || startedVal.UID != "s3" {
				t.Fatalf("compaction_started = %+v, want MessageID=%d UID=s3", startedVal, keepNo)
			}
			if snapVal.MessageID != keepNo || snapVal.UID != "s3" || snapVal.Summary != "manual summary body" {
				t.Fatalf("activity snapshot = %+v, want MessageID=%d UID=s3 Summary=%q", snapVal, keepNo, "manual summary body")
			}
		})
	})

	t.Run("proactive compaction on same-run committed reply carries its No", func(t *testing.T) {
		t.Parallel()
		h := newMemHarness(t,
			turn{
				raw: []*schema.Message{{
					Role:      schema.Assistant,
					ToolCalls: []schema.ToolCall{call("c1", "bulk", `{}`)},
					ResponseMeta: &schema.ResponseMeta{
						FinishReason: "tool_calls",
						Usage:        &schema.TokenUsage{PromptTokens: 49_000, CompletionTokens: 1_500, TotalTokens: 50_500},
					},
				}},
			},
			turn{text: "<summary>mid-run summary</summary>", stop: "stop"},
			turn{text: "completed after proactive compact", stop: "stop"},
		)
		h.spec = func(s *app.AttemptSpec) {
			s.Config.CompactionThreshold = 50_000
		}
		h.tool("bulk", tool.Traits{ConcurrentSafe: tool.Yes}, bulk(1200))
		res := h.mustDrive(app.Ended)
		if res.Outcome.Kind != domain.OutcomeDone {
			t.Fatalf("outcome = %+v, want done", res.Outcome)
		}
		hist, err := h.mem.d.Stores.Conversation.ReadMessages(t.Context(), "b1")
		if err != nil {
			t.Fatal(err)
		}
		var firstAssistant wire.PathEntry
		for _, pe := range hist.View.Entries {
			if n, ok := pe.Entry.(wire.Node); ok && n.Role == wire.RoleAssistant {
				firstAssistant = pe
				break
			}
		}
		if firstAssistant.No == 0 {
			t.Fatalf("expected committed same-run assistant reply with non-zero No: %+v", hist.View.Entries)
		}
		aNode := firstAssistant.Entry.(wire.Node)

		var started runevent.CompactionStarted
		var snap app.ContextStart
		foundStarted, foundSnap := false, false
		for _, c := range h.mem.Chunks() {
			if c.Event.Type == runevent.Custom && c.Event.Name == runevent.CompactionStartedName {
				foundStarted = true
				if err := json.Unmarshal(c.Event.Value, &started); err != nil {
					t.Fatal(err)
				}
			}
			if c.Event.Type == runevent.ActivitySnapshot && c.Event.ActivityType == app.ContextCompaction {
				foundSnap = true
				if err := json.Unmarshal(c.Event.Value, &snap); err != nil {
					t.Fatal(err)
				}
			}
		}
		if !foundStarted || started.MessageID != firstAssistant.No || started.UID != string(aNode.ID) {
			t.Fatalf("compaction_started = %+v (found=%v), want MessageID=%d UID=%q", started, foundStarted, firstAssistant.No, aNode.ID)
		}
		if !foundSnap || snap.MessageID != firstAssistant.No || snap.UID != string(aNode.ID) || snap.Summary != "mid-run summary" {
			t.Fatalf("snapshot = %+v (found=%v), want MessageID=%d UID=%q Summary=%q", snap, foundSnap, firstAssistant.No, aNode.ID, "mid-run summary")
		}
	})

	t.Run("legacy unnamed kept reply emits message_id without message_uid", func(t *testing.T) {
		t.Parallel()
		h := newMemHarness(t)
		h.spec = func(s *app.AttemptSpec) {
			s.Kind = "compact"
			s.CompactOnly = true
		}
		const unnamedID = wire.UnnamedReplyPrefix + "99"
		h.mem.Seed(
			msg.Node{ID: "u1", Meta: msg.NodeMeta{Kind: wire.RoleUser}, Msg: schema.UserMessage("first")},
			msg.Node{ID: "a1", Meta: msg.NodeMeta{Kind: wire.RoleAssistant, Origin: wire.Origin{Run: "r0"}}, Msg: schema.AssistantMessage("reply 1", nil)},
			msg.Node{ID: "u2", Meta: msg.NodeMeta{Kind: wire.RoleUser}, Msg: schema.UserMessage("second")},
			msg.Node{ID: unnamedID, Meta: msg.NodeMeta{Kind: wire.RoleAssistant, Origin: wire.Origin{Run: "r0"}}, Msg: schema.AssistantMessage("legacy reply", nil)},
		)
		m := &windowModel{
			window:    1_000_000,
			summaries: []turn{{text: "<summary>legacy summary</summary>", stop: "stop"}},
		}
		h.bindFn = func(_ context.Context, _ modelapp.CallSpec) (modelapp.Bound, error) {
			var cm einomodel.ToolCallingChatModel = m
			return modelapp.Bound{Model: cm}, nil
		}
		res := h.mustDrive(app.Ended)
		if res.Outcome.Kind != domain.OutcomeDone {
			t.Fatalf("outcome = %+v, want done", res.Outcome)
		}
		hist, err := h.mem.d.Stores.Conversation.ReadMessages(t.Context(), "b1")
		if err != nil {
			t.Fatal(err)
		}
		keepIdx := nodeIndex(hist.View.Entries, unnamedID)
		keepNo := hist.View.Entries[keepIdx].No

		for _, c := range h.mem.Chunks() {
			if c.Event.Type == runevent.Custom && c.Event.Name == runevent.CompactionStartedName {
				if bytes.Contains(c.Event.Value, []byte("message_uid")) {
					t.Fatalf("unnamed reply should omit message_uid: %s", c.Event.Value)
				}
				var started runevent.CompactionStarted
				if err := json.Unmarshal(c.Event.Value, &started); err != nil {
					t.Fatal(err)
				}
				if started.MessageID != keepNo || started.UID != "" {
					t.Fatalf("compaction_started = %+v, want MessageID=%d UID=''", started, keepNo)
				}
				return
			}
		}
		t.Fatal("missing compaction_started event")
	})

	t.Run("backoff partial commit then final failure emits no activity snapshot", func(t *testing.T) {
		t.Parallel()
		h, _ := refusing(t, func(n int, _ []*schema.Message) turn {
			switch n {
			case 1:
				return turn{err: overflow()}
			case 2:
				return turn{text: "partial prefix summary", stop: "stop"}
			default:
				return turn{text: "", stop: "stop"}
			}
		})
		res := h.mustDrive(app.Ended)
		if res.Outcome.Kind != domain.OutcomeFailed {
			t.Fatalf("outcome = %+v, want failed", res.Outcome)
		}
		var hasStarted, hasCompactionStarted, hasFinished, hasSnapshot bool
		for _, c := range h.mem.Chunks() {
			switch {
			case c.Event.Type == runevent.StepStarted && c.Event.StepName == app.ContextCompaction:
				hasStarted = true
			case c.Event.Type == runevent.Custom && c.Event.Name == runevent.CompactionStartedName:
				hasCompactionStarted = true
			case c.Event.Type == runevent.StepFinished && c.Event.StepName == app.ContextCompaction:
				hasFinished = true
			case c.Event.Type == runevent.ActivitySnapshot && c.Event.ActivityType == app.ContextCompaction:
				hasSnapshot = true
			}
		}
		if !hasStarted || !hasCompactionStarted || !hasFinished || hasSnapshot {
			t.Fatalf("flags started=%v compaction_started=%v finished=%v snapshot=%v", hasStarted, hasCompactionStarted, hasFinished, hasSnapshot)
		}
	})
}

func TestLiveSkillUpdateEmitsContextNotice(t *testing.T) {
	t.Parallel()

	t.Run("mid-run skill delta emits context_notice anchored to non-tool node", func(t *testing.T) {
		t.Parallel()
		cat := &fakeLiveCatalog{skills: []wire.SkillSummary{
			{Name: "alpha", Description: "alpha v1"},
			{Name: "beta", Description: "beta v1"},
		}}
		h := newMemHarness(t,
			turn{calls: []schema.ToolCall{call("c1", "lookup", "{}")}, stop: "tool_calls"},
			turn{text: "run done", stop: "stop"},
		)
		h.catalog = cat
		h.log = slog.New(slog.NewTextHandler(io.Discard, nil))
		h.spec = func(s *app.AttemptSpec) { s.Config.Selection.Skills = []string{"alpha", "beta", "gamma"} }
		h.tool("activate_skill", idem, reply("ok"))
		h.tool("lookup", idem, func(ctx context.Context, inv toolrt.Invocation) (toolrt.Outcome, error) {
			cat.setSkills([]wire.SkillSummary{
				{Name: "alpha", Description: "alpha v2"},
				{Name: "gamma", Description: "gamma v1"},
			})
			return reply("ok")(ctx, inv)
		})
		h.mustDrive(app.Ended)

		hist, err := h.mem.d.Stores.Conversation.ReadMessages(t.Context(), "b1")
		if err != nil {
			t.Fatal(err)
		}
		var (
			assistantNo int64
			deltaRef    wire.NodeRef
			deltaText   string
		)
		for _, pe := range hist.View.Entries {
			if n, ok := pe.Entry.(wire.Node); ok && n.Role == wire.RoleAssistant && assistantNo == 0 {
				assistantNo = pe.No
			}
			if d, ok := pe.Entry.(wire.ContextDeltaEntry); ok {
				deltaRef = pe.Ref
				deltaText = d.Text
			}
		}
		if assistantNo == 0 || deltaRef == (wire.NodeRef{}) || deltaText == "" {
			t.Fatalf("missing committed assistant (%d) or delta (%+v, text=%q)", assistantNo, deltaRef, deltaText)
		}

		var notices []runevent.ContextNotice
		for _, c := range h.mem.Chunks() {
			if c.Event.Type == runevent.Custom && c.Event.Name == runevent.ContextNoticeName {
				var cn runevent.ContextNotice
				if err := json.Unmarshal(c.Event.Value, &cn); err != nil {
					t.Fatal(err)
				}
				notices = append(notices, cn)
			}
		}
		if len(notices) != 1 {
			t.Fatalf("got %d context_notice events, want 1: %+v", len(notices), notices)
		}
		n := notices[0]
		if n.ID != "ctx:"+wire.FormatRef(deltaRef) || n.Kind != runevent.ContextNoticeSkillUpdate ||
			n.AfterNo != assistantNo || n.Text != deltaText || n.CreatedAt == "" ||
			n.Skills == nil ||
			!reflect.DeepEqual(n.Skills.Added, []string{"gamma"}) ||
			!reflect.DeepEqual(n.Skills.Updated, []string{"alpha"}) ||
			!reflect.DeepEqual(n.Skills.Removed, []string{"beta"}) {
			t.Fatalf("context_notice = %+v, want id=%q after_no=%d", n, "ctx:"+wire.FormatRef(deltaRef), assistantNo)
		}
	})

	t.Run("non-skill delta emits no context_notice", func(t *testing.T) {
		t.Parallel()
		cat := &fakeLiveCatalog{skills: []wire.SkillSummary{
			{Name: "alpha", Description: "alpha v1"},
		}}
		h := newMemHarness(t, turn{text: "run1 done", stop: "stop"})
		h.system = "instructions v1"
		h.catalog = cat
		h.log = slog.New(slog.NewTextHandler(io.Discard, nil))
		h.spec = func(s *app.AttemptSpec) { s.Config.Selection.Skills = []string{"alpha"} }
		h.tool("activate_skill", idem, reply("ok"))
		h.mustDrive(app.Ended)

		// Second run changes only system instructions (non-skill ContextDeltaEntry).
		h.system = "instructions v2"
		h.mem.Seed(msg.Node{ID: "u2", Meta: msg.NodeMeta{Kind: wire.RoleUser}, Msg: schema.UserMessage("follow up")})
		h.model.turns = []turn{{text: "run2 done", stop: "stop"}}
		if _, err := h.driveRun(t.Context(), "r2", false); err != nil {
			t.Fatalf("driveRun r2: %v", err)
		}

		var sawDelta bool
		for _, e := range h.mem.RawEntries() {
			if d, ok := e.Entry.(wire.ContextDeltaEntry); ok && d.SetInstructions != nil {
				sawDelta = true
			}
		}
		if !sawDelta {
			t.Fatal("expected a non-skill SetInstructions ContextDeltaEntry to commit")
		}
		for _, c := range h.mem.Chunks() {
			if c.Event.Type == runevent.Custom && c.Event.Name == runevent.ContextNoticeName {
				t.Fatalf("unexpected context_notice for non-skill delta: %s", c.Event.Value)
			}
		}
	})

	t.Run("post-compaction epoch absorbing skill changes emits no context_notice", func(t *testing.T) {
		t.Parallel()
		cat := &fakeLiveCatalog{skills: []wire.SkillSummary{
			{Name: "alpha", Description: "alpha v1"},
		}}
		h := newMemHarness(t)
		h.catalog = cat
		h.log = slog.New(slog.NewTextHandler(io.Discard, nil))
		h.spec = func(s *app.AttemptSpec) {
			s.Config.CompactionThreshold = 50_000
			s.Config.Selection.Skills = []string{"alpha", "beta"}
		}
		h.tool("activate_skill", idem, reply("ok"))
		h.mem.Seed(
			msg.Node{ID: "u1", Meta: msg.NodeMeta{Kind: wire.RoleUser}, Msg: schema.UserMessage("earlier")},
			msg.Node{
				ID: "a1",
				Meta: msg.NodeMeta{
					Kind:   wire.RoleAssistant,
					Origin: wire.Origin{Run: "r0"},
					Usage:  &wire.TokenUsage{Input: 48_000, Output: 2_500},
				},
				Msg: schema.AssistantMessage("earlier reply", nil),
			},
			msg.Node{ID: "u2", Meta: msg.NodeMeta{Kind: wire.RoleUser}, Msg: schema.UserMessage(strings.Repeat("x", 2400))},
		)
		m := &windowModel{
			window: 1_000_000,
			summaries: []turn{{
				text: "<summary>compacted</summary>",
				stop: "stop",
				hook: func() {
					// Skill changes arrive while compaction runs; next call opens a new Epoch.
					cat.setSkills([]wire.SkillSummary{
						{Name: "alpha", Description: "alpha v2"},
						{Name: "beta", Description: "beta v1"},
					})
				},
			}},
			replies: []turn{{text: "after compact", stop: "stop"}},
		}
		var purposes []string
		windowed(h, m, nil, &purposes)
		res := h.mustDrive(app.Ended)
		if res.Outcome.Kind != domain.OutcomeDone {
			t.Fatalf("outcome = %+v, want done", res.Outcome)
		}
		for _, c := range h.mem.Chunks() {
			if c.Event.Type == runevent.Custom && c.Event.Name == runevent.ContextNoticeName {
				t.Fatalf("unexpected context_notice when post-compaction Epoch absorbs skill changes: %s", c.Event.Value)
			}
		}
	})
}
