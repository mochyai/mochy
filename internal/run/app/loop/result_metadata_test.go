package loop_test

import (
	"context"
	"encoding/json"
	"log/slog"
	"regexp"
	"strings"
	"testing"
	"time"

	actapp "github.com/mochyai/mochy/internal/activity/app"
	execdomain "github.com/mochyai/mochy/internal/execution/domain"
	inboxapp "github.com/mochyai/mochy/internal/inbox/app"
	inboxdomain "github.com/mochyai/mochy/internal/inbox/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/llm"
	"github.com/mochyai/mochy/internal/msg"
	"github.com/mochyai/mochy/internal/msg/wire"
	loopapp "github.com/mochyai/mochy/internal/run/app/loop"
	loopdomain "github.com/mochyai/mochy/internal/run/domain/loop"
	"github.com/mochyai/mochy/internal/runevent"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/storetest"
	"github.com/mochyai/mochy/internal/store/storetest/matrix"
	"github.com/mochyai/mochy/internal/toolrt"
	toolsapp "github.com/mochyai/mochy/internal/tools/app"
)

// meta is a tool_result_metadata event of call.
func meta(t *testing.T, call string) *runevent.Event {
	t.Helper()
	ev, err := runevent.NewCustom(runevent.ToolResultMetadataName,
		runevent.ToolResultMetadata{ToolCallID: call, WebFetch: json.RawMessage(`{"host":"e.x"}`)})
	if err != nil {
		t.Fatal(err)
	}
	return &ev
}

// encoded is ev as a chunk stores it.
func encoded(t *testing.T, ev *runevent.Event) string {
	t.Helper()
	b, err := json.Marshal(ev)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// shown is the type and name of each data chunk of cs, with its payload.
func shown(t *testing.T, cs []execdomain.Chunk) (names []string, payloads [][]byte) {
	t.Helper()
	for _, c := range cs {
		if c.Kind != execdomain.ChunkData {
			continue
		}
		var ev runevent.Event
		if err := json.Unmarshal(c.Payload, &ev); err != nil {
			t.Fatal(err)
		}
		names = append(names, strings.TrimSpace(string(ev.Type)+" "+ev.Name))
		payloads = append(payloads, c.Payload)
	}
	return names, payloads
}

// unflushed is how far the stream of w's run reaches past what is durable:
// the chunks the batcher has yet to write.
func unflushed(t *testing.T, d fx, w loopapp.Write) int64 {
	t.Helper()
	id := kernel.ExecOf(w.Ref.Run)
	all, err := d.Exec.Head(ctx, kernel.Principal{Owner: owner}, id)
	if err != nil {
		t.Fatal(err)
	}
	var durable execdomain.StreamHead
	if err := d.DB.InTx(ctx, func(ctx context.Context, tx store.Tx) error {
		durable, err = d.ExecStore.Bind(tx).Stream().Head(ctx, id)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	return all.Tail - durable.Tail
}

// A result's metadata commits in the cut that commits the result: once
// RecordResults returns, a durable read already has the status, the tool's
// events, the result and its metadata, next to each other and in that
// order, with the metadata as given; nothing is left for a later flush.
func TestRecordResultCommitsItsMetadata(t *testing.T) {
	t.Parallel()
	both(t, func(t *testing.T, d fx) {
		w := write(t, d, "1")
		rs := adopted(t, d, &w, 1)
		r := &rs[0]
		r.Effect, r.Node, r.WireID = loopapp.EffectEnd, result(w, *r, "done", false), "call_1"
		r.Status = json.RawMessage(`{"tool_call_id":"call_1","status":"answered"}`)
		progress, err := runevent.NewCustom("tool_progress", map[string]string{"tool_call_id": "call_1"})
		if err != nil {
			t.Fatal(err)
		}
		r.Events, r.Metadata = []runevent.Event{progress}, meta(t, "call_1")
		before := len(chunks(t, d, w))
		if _, err := writes(d).RecordResults(ctx, w, rs); err != nil {
			t.Fatal(err)
		}
		cs := chunks(t, d, w)[before:]
		names, payloads := shown(t, cs)
		want := []string{"CUSTOM ask_user_question", "CUSTOM tool_progress", "TOOL_CALL_RESULT", "CUSTOM tool_result_metadata"}
		if strings.Join(names, ",") != strings.Join(want, ",") {
			t.Fatalf("committed %v, want %v", names, want)
		}
		// shown skips control chunks: with none among cs, the four are next
		// to each other.
		if len(names) != len(cs) {
			t.Fatalf("%d of %d chunks are data: a control chunk sits between the events", len(names), len(cs))
		}
		if want := encoded(t, r.Metadata); string(payloads[3]) != want {
			t.Fatalf("metadata %s, want %s", payloads[3], want)
		}
		if n := unflushed(t, d, w); n != 0 {
			t.Fatalf("%d chunks left for the batcher after the commit", n)
		}
	})
}

// A batch streams each result whole before the next: its status, its
// result, its metadata, as a stop that closes two questions writes them.
func TestRecordResultsKeepEachMetadataWithItsResult(t *testing.T) {
	t.Parallel()
	both(t, func(t *testing.T, d fx) {
		w := write(t, d, "1")
		rs := adopted(t, d, &w, 2)
		for i := range rs {
			r := &rs[i]
			r.Effect, r.Node = loopapp.EffectEnd, result(w, *r, "closed", false)
			res, _ := r.Node.Result()
			r.Status = json.RawMessage(`{"tool_call_id":"` + res.CallID + `","status":"cancelled"}`)
			r.Metadata = meta(t, res.CallID)
		}
		before := len(chunks(t, d, w))
		if _, err := writes(d).RecordResults(ctx, w, rs); err != nil {
			t.Fatal(err)
		}
		cs := chunks(t, d, w)[before:]
		names, payloads := shown(t, cs)
		one := []string{"CUSTOM ask_user_question", "TOOL_CALL_RESULT", "CUSTOM tool_result_metadata"}
		if want := append(one, one...); strings.Join(names, ",") != strings.Join(want, ",") {
			t.Fatalf("committed %v, want %v", names, want)
		}
		if len(names) != len(cs) {
			t.Fatalf("%d of %d chunks are data: a control chunk sits between the events", len(names), len(cs))
		}
		for i, r := range rs {
			res, _ := r.Node.Result()
			var ev runevent.Event
			if err := json.Unmarshal(payloads[3*i+1], &ev); err != nil || ev.ToolCallID != res.CallID ||
				string(payloads[3*i+2]) != encoded(t, r.Metadata) {
				t.Fatalf("result %d: %s then %s, want call %s and its metadata", i, payloads[3*i+1], payloads[3*i+2], res.CallID)
			}
		}
	})
}

// recordCost is what RecordResults of n results costs, each with metadata
// or without, on store d of its own.
func recordCost(t *testing.T, d fx, m *storetest.Meter, n int, withMeta bool) storetest.MeterCounts {
	t.Helper()
	w := write(t, d, "1")
	rs := adopted(t, d, &w, n)
	for i := range rs {
		rs[i].Effect, rs[i].Node = loopapp.EffectEnd, result(w, rs[i], "done", false)
		if withMeta {
			rs[i].Metadata = meta(t, loopdomain.CallID(rs[i].Key))
		}
	}
	before := m.Counts()
	if _, err := writes(d).RecordResults(m.Watch(ctx), w, rs); err != nil {
		t.Fatal(err)
	}
	cost := m.Counts().Sub(before)
	if q := unflushed(t, d, w); q != 0 {
		t.Fatalf("%d chunks left for the batcher after the commit", q)
	}
	return cost
}

// Metadata rides the result's own cut: RecordResults runs as many Txs and
// statements with it as without, for one result and for a batch.
func TestRecordResultMetadataCostsNoStatement(t *testing.T) {
	t.Parallel()
	var m storetest.Meter
	matrix.Fresh(t, migrations, func(t *testing.T, fresh func(*testing.T) store.DB) {
		for _, n := range []int{1, 2} {
			without := recordCost(t, newFx(t, fresh(t)), &m, n, false)
			with := recordCost(t, newFx(t, fresh(t)), &m, n, true)
			if with.Txs != without.Txs || with.Statements != without.Statements {
				t.Fatalf("%d results: with metadata %+v, without %+v", n, with, without)
			}
		}
	}, matrix.Wrap(m.Wrap))
}

// The metadata the loop writes for a result is what the stream always
// carried: the display with the call's id and the stored images, in one
// chunk right after the result; a result with neither display nor image
// has none; a display that is not an object leaves the result without
// metadata and says so in the log.
func TestResultMetadataFollowsItsResult(t *testing.T) {
	t.Parallel()
	harnesses(t, func(t *testing.T, newHarness harnessFactory) {
		logs := &lockedLog{}
		h := newHarness(t, turn{calls: []llm.ToolCall{call("c1", "Fetch", `{}`), call("c2", "Plain", `{}`), call("c3", "Odd", `{}`)}},
			turn{text: "done"})
		h.log = slog.New(slog.NewTextHandler(logs, nil))
		h.tool("Fetch", idem, func(context.Context, toolrt.Invocation) (toolrt.Outcome, error) {
			o, err := readResult(msg.ToolImagePart("u/o1/images/a", "image/png"))(ctx, toolrt.Invocation{})
			o.Display = json.RawMessage(`{"web_fetch":{"host":"e.x"}}`)
			return o, err
		})
		h.tool("Plain", idem, reply("ok"))
		h.tool("Odd", idem, func(context.Context, toolrt.Invocation) (toolrt.Outcome, error) {
			o, err := reply("odd")(ctx, toolrt.Invocation{})
			o.Display = json.RawMessage(`["not","an","object"]`)
			return o, err
		})
		h.mustDrive(loopapp.Ended)
		cs := h.mem.Chunks()
		after := map[string]string{} // call -> the event right after its result
		var metas int
		for i, c := range cs {
			if c.Event.Type == runevent.Custom && c.Event.Name == runevent.ToolResultMetadataName {
				metas++
			}
			if c.Event.Type != runevent.ToolCallResult {
				continue
			}
			if i+1 < len(cs) && cs[i+1].Cursor.Offset == c.Cursor.Offset+1 {
				next, _ := json.Marshal(cs[i+1].Event)
				after[c.Event.ToolCallID] = string(next)
			}
		}
		want := `{"type":"CUSTOM","name":"tool_result_metadata","value":{"tool_call_id":"c1","web_fetch":{"host":"e.x"},` +
			`"images":[{"mime_type":"image/png","key":"u/o1/images/a","attach":{"node":"<node>","idx":0}}]}}`
		// The place names the result node, whose id the run mints.
		if got := refNode.ReplaceAllString(after["c1"], `"attach":{"node":"<node>","idx":0}`); got != want {
			t.Fatalf("after c1's result: %s\nwant %s", after["c1"], want)
		}
		if metas != 1 {
			t.Fatalf("%d tool_result_metadata events, want c1's only", metas)
		}
		if got := logs.String(); !strings.Contains(got, "tool_result_metadata not written") || !strings.Contains(got, "not an object") {
			t.Fatalf("the display that is not an object was not reported: %q", got)
		}
		if res := h.results(); len(res) != 3 {
			t.Fatalf("results %q, want all three", res)
		}
	})
}

// Duplicate activate_skill elision replaces the model-facing content with a
// short pointer while preserving skill display metadata so the frontend card
// still shows it.
func TestDuplicateSkillElisionPreservesSkillDisplay(t *testing.T) {
	t.Parallel()
	harnesses(t, func(t *testing.T, newHarness harnessFactory) {
		h := newHarness(t,
			turn{calls: []llm.ToolCall{call("c1", "activate_skill", `{"name":"pdf"}`)}, stop: "tool_calls"},
			turn{calls: []llm.ToolCall{call("c2", "activate_skill", `{"name":"pdf"}`)}, stop: "tool_calls"},
			turn{text: "done", stop: "stop"},
		)
		h.tool("activate_skill", idem, func(context.Context, toolrt.Invocation) (toolrt.Outcome, error) {
			return toolrt.Outcome{
				Result:  &llm.ToolResult{Parts: []llm.ToolOutputPart{{Type: llm.ToolPartTypeText, Text: "<skill_content name=\"pdf\">\nfull body\n</skill_content>"}}},
				Display: json.RawMessage(`{"skill":{"target":"pdf","directory":"/skills/pdf","has_bundle":true,"resources":["a.py"]}}`),
			}, nil
		})
		h.mustDrive(loopapp.Ended)

		var foundElided, foundMetadata bool
		for _, c := range h.mem.Chunks() {
			if c.Event.Type == runevent.ToolCallResult && c.Event.ToolCallID == "c2" {
				if strings.Contains(c.Event.Content, "already loaded above") {
					foundElided = true
				}
			}
			if c.Event.Type == runevent.Custom && c.Event.Name == runevent.ToolResultMetadataName {
				var m runevent.ToolResultMetadata
				if err := json.Unmarshal(c.Event.Value, &m); err != nil {
					t.Fatal(err)
				}
				if m.ToolCallID == "c2" {
					foundMetadata = true
					if !strings.Contains(string(m.Skill), `"target":"pdf"`) {
						t.Fatalf("c2 skill display lost on elision: %s", m.Skill)
					}
					if strings.Contains(string(c.Event.Value), `"tool_display"`) || strings.Contains(string(c.Event.Value), `"kind"`) {
						t.Fatalf("c2 metadata emitted legacy wrapper or wire kind: %s", c.Event.Value)
					}
				}
			}
		}
		if !foundElided {
			t.Fatalf("expected c2 skill content to be elided; results=%v", h.results())
		}
		if !foundMetadata {
			t.Fatal("expected c2 tool_result_metadata event to be emitted")
		}
	})
}

// When a real enqueued TaskNotice is already withdrawn before the tool result
// commits, the NoticeWithdraw fallback must construct a fresh display without
// leaking stale command display metadata from the superseded outcome.
func TestNoticeWithdrawFailureDoesNotLeakStaleCommandDisplay(t *testing.T) {
	t.Parallel()
	harnessesBoth(t, func(t *testing.T, newHarness harnessFactory) {
		h := newHarness(t,
			turn{calls: []llm.ToolCall{call("c1", "RunCmd", `{}`)}, stop: "tool_calls"},
			turn{text: "done", stop: "stop"},
		)
		h.tool("RunCmd", idem, func(ctx context.Context, _ toolrt.Invocation) (toolrt.Outcome, error) {
			var noticeID inboxdomain.ItemID
			if err := h.mem.d.Stores.Loop().InTx(ctx, func(ctx context.Context, tx store.Tx, l *actapp.Listing) error {
				it, _, err := inboxapp.EnqueueIn(ctx, h.mem.d.Inbox.Bind(tx, inboxapp.Listed{List: l}), time.Unix(1000, 0).UTC(), inboxapp.NewItem{
					Owner:   "o1",
					Branch:  h.mem.branch,
					Kind:    inboxdomain.TaskNotice,
					Mode:    inboxdomain.NextCall,
					Key:     "notice-race-1",
					Content: inboxdomain.Content{Text: "done", Notice: toolsapp.TaskNotice("exec-race-1", execdomain.Completed)},
				})
				if err != nil {
					return err
				}
				noticeID = it.ID()
				return nil
			}); err != nil {
				return toolrt.Outcome{}, err
			}
			if err := h.mem.d.Stores.Loop().InTx(ctx, func(ctx context.Context, tx store.Tx, l *actapp.Listing) error {
				ok, err := inboxapp.WithdrawNoticeIn(ctx, h.mem.d.Inbox.Bind(tx, inboxapp.Listed{List: l}), "o1", h.mem.branch, noticeID)
				if err != nil {
					return err
				}
				if !ok {
					t.Errorf("WithdrawNotice did not withdraw %s", noticeID)
				}
				return nil
			}); err != nil {
				return toolrt.Outcome{}, err
			}
			return toolrt.Outcome{
				Result:  &llm.ToolResult{Parts: []llm.ToolOutputPart{{Type: llm.ToolPartTypeText, Text: "stale output"}}},
				Display: json.RawMessage(`{"command":{"exited":true,"exit_code":0}}`),
				WithdrawNotice: &toolrt.NoticeWithdraw{
					Item:     string(noticeID),
					Fallback: `{"error":"backgrounded fallback"}`,
				},
			}, nil
		})
		h.mustDrive(loopapp.Ended)

		for _, c := range h.mem.Chunks() {
			if c.Event.Type == runevent.Custom && c.Event.Name == runevent.ToolResultMetadataName {
				var m runevent.ToolResultMetadata
				if err := json.Unmarshal(c.Event.Value, &m); err != nil {
					t.Fatal(err)
				}
				if m.ToolCallID == "c1" && len(m.Command) != 0 {
					t.Fatalf("stale command display leaked onto WithdrawNotice fallback: %s", m.Command)
				}
			}
		}
		for _, e := range h.mem.RawEntries() {
			if n, ok := e.Entry.(wire.Node); ok && n.Role == wire.RoleTool && (strings.Contains(string(n.Display), `"command"`) || strings.Contains(string(n.Display), "tool_display")) {
				t.Fatalf("persisted fallback tool node leaked stale command display: %s", n.Display)
			}
		}
		if res := h.results(); len(res) != 1 || !strings.Contains(res[0], "backgrounded fallback") {
			t.Fatalf("results = %v, want fallback text", res)
		}
	})
}

var refNode = regexp.MustCompile(`"attach":\{"node":"[A-Za-z0-9_-]+","idx":0\}`)
