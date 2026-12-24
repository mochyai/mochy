package app_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"

	einomodel "github.com/cloudwego/eino/components/model"
	"github.com/cloudwego/eino/schema"

	actapp "github.com/mochyai/mochy/internal/activity/app"
	activitydata "github.com/mochyai/mochy/internal/activity/data"
	agentdomain "github.com/mochyai/mochy/internal/agent/domain"
	convapp "github.com/mochyai/mochy/internal/conversation/app"
	convdomain "github.com/mochyai/mochy/internal/conversation/domain"
	"github.com/mochyai/mochy/internal/execenv"
	execapp "github.com/mochyai/mochy/internal/execution/app"
	"github.com/mochyai/mochy/internal/kernel"
	modelapp "github.com/mochyai/mochy/internal/model/app"
	"github.com/mochyai/mochy/internal/msg/wire"
	runapp "github.com/mochyai/mochy/internal/run/app"
	loop "github.com/mochyai/mochy/internal/run/app/loop"
	"github.com/mochyai/mochy/internal/run/domain"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/storetest"
	"github.com/mochyai/mochy/internal/tool"
	"github.com/mochyai/mochy/internal/toolrt"
)

func sessionReads(d fx) runapp.SessionReads {
	return runapp.SessionReads{DB: d.DB, Exec: d.Exec, Inbox: d.Stores.Inbox, Activity: actapp.NewGetSessions(activitydata.New(d.DB).SessionEntries), Conversation: d.Stores.Conversation}
}

func peerPark(t *testing.T, r *rig, w loop.Write, targets ...kernel.BranchID) {
	calls := make([]kernel.NodeID, len(targets))
	for i := range calls {
		calls[i] = kernel.NodeID(fmt.Sprintf("call-%d", i))
	}
	park := delegationPark(t, w.Ref.Run, calls...)
	for i, to := range targets {
		call := &park.Outcome.Delegations[i]
		call.Kind = tool.DeferSessionMessage
		var err error
		call.Intent, err = json.Marshal(runapp.MessageIntent{To: to, Message: "peer message", Call: string(calls[i])})
		if err != nil {
			t.Fatal(err)
		}
	}
	r.drive = func(loop.DriveInput) (loop.DriveResult, error) { return park, nil }
	res := r.attempt(t, runapp.Attempt{Run: w.Ref.Run, Lease: w.Ref.Lease})
	if res.Kind != runapp.ResultWait {
		t.Fatalf("send: %+v", res)
	}
	for _, call := range park.Outcome.Delegations {
		st, err := r.Exec.ReadResult(ctx, call.Exec)
		if err != nil || !strings.Contains(string(st.Result.Inline), `"success":true`) {
			t.Fatalf("receipt %s %v", st.Result.Inline, err)
		}
	}
}

func TestPeerSendAndSessionReads(t *testing.T) {
	t.Parallel()
	rigs(t, func(t *testing.T, r *rig) {
		a, b := answered(t, r.fx, "send-a"), answered(t, r.fx, "send-b")
		peerPark(t, r, a, b.Branch)
		peerPark(t, r, a, b.Branch)
		if r.pendingTurns(t, b.Branch) != 1 {
			t.Fatal("replayed send did not leave exactly one item")
		}
		reads := sessionReads(r.fx)
		limit := 1
		list, err := reads.List(ctx, owner, runapp.ListSessionOptions{Mode: "history", Limit: &limit})
		if err != nil {
			t.Fatal(err)
		}
		list2, err := reads.List(ctx, owner, runapp.ListSessionOptions{Mode: "history", Limit: &limit, Cursor: list["nextCursor"].(string)})
		if err != nil {
			t.Fatal(err)
		}
		if list["sessions"].([]runapp.SessionSummary)[0].ID == list2["sessions"].([]runapp.SessionSummary)[0].ID {
			t.Fatal("cursor repeated the session")
		}
		if _, err := reads.List(ctx, p2.Owner, runapp.ListSessionOptions{Mode: "history", Cursor: list["nextCursor"].(string)}); err == nil {
			t.Fatal("foreign cursor accepted")
		}
		if _, err := reads.Read(ctx, p2.Owner, runapp.ReadSessionOptions{Session: b.Branch}); err == nil {
			t.Fatal("foreign session visible")
		}
		if _, err := reads.List(ctx, owner, runapp.ListSessionOptions{}); err != nil {
			t.Fatal(err)
		}
		page, err := reads.Read(ctx, owner, runapp.ReadSessionOptions{Session: b.Branch})
		if err != nil {
			t.Fatal(err)
		}
		s := page["session"].(runapp.SessionSummary)
		if s.ID != b.Branch || s.Pending != 1 || s.Status != "running" {
			t.Fatalf("summary %+v", s)
		}
		if r.pendingTurns(t, b.Branch) != 1 {
			t.Fatal("read consumed the message")
		}
	})
}

// lastHidden is a run store under which branch has no run yet, as a
// branch from before runs were recorded has none.
type lastHidden struct {
	runapp.RunStore
	branch kernel.BranchID
}

func (s lastHidden) Last(ctx context.Context, b kernel.BranchID) (*domain.Record, error) {
	if b == s.branch {
		return nil, nil
	}
	return s.RunStore.Last(ctx, b)
}

// A message sent to a session with no run to take its config from is
// admitted under the built-in Chat preset, so it runs as a chat.
func TestPeerSendToASessionWithoutARunIsAChat(t *testing.T) {
	t.Parallel()
	rigs(t, func(t *testing.T, r *rig) {
		a, b := answered(t, r.fx, "chat-src"), answered(t, r.fx, "chat-target")
		r.runs = func(s runapp.RunStore) runapp.RunStore { return lastHidden{RunStore: s, branch: b.Branch} }
		peerPark(t, r, a, b.Branch)
		var sels []string
		for _, res := range r.resolved {
			if res.branch == b.Branch && res.sel != nil {
				sels = append(sels, string(res.sel.PresetID))
			}
		}
		if want := agentdomain.BuiltinPrefix + string(agentdomain.ModeChat); len(sels) != 1 || sels[0] != want {
			t.Fatalf("target resolved with %v, want [%s]", sels, want)
		}
	})
}

func TestCrossingSessionMessagesPG(t *testing.T) {
	t.Parallel()
	var redo storetest.Redos
	rs := pgProcesses(t, 2, &redo)
	a, b := answered(t, rs[0].fx, "a"), answered(t, rs[1].fx, "b")
	shared := answered(t, rs[0].fx, "shared")
	start := make(chan struct{})
	done := make(chan struct{}, 2)
	for _, pair := range []struct {
		r       *rig
		w       loop.Write
		targets []kernel.BranchID
	}{{rs[0], a, []kernel.BranchID{shared.Branch, b.Branch}}, {rs[1], b, []kernel.BranchID{a.Branch, shared.Branch}}} {
		go func() { defer func() { done <- struct{}{} }(); <-start; peerPark(t, pair.r, pair.w, pair.targets...) }()
	}
	close(start)
	<-done
	<-done
	if redo.Counts().Deadlock != 0 {
		t.Fatalf("crossing sends deadlocked: %+v", redo.Counts())
	}
	if rs[0].pendingTurns(t, shared.Branch) != 2 || rs[0].pendingTurns(t, a.Branch) != 1 || rs[0].pendingTurns(t, b.Branch) != 1 {
		t.Fatal("missing cross-session delivery")
	}
}

func TestPeerWakesAndRepliesToSource(t *testing.T) {
	t.Parallel()
	rigs(t, func(t *testing.T, r *rig) {
		a := answered(t, r.fx, "peer-source")
		target, lease := r.admitOn(t, "peer-target")
		b := runWrite(t, r.fx, target.Run, lease)
		open(t, r.fx, b)
		if err := r.Stores.EndRun(ctx, endPlan(t, r.fx, b.Ref.Run, b.Ref.Lease, domain.Completed())); err != nil {
			t.Fatal(err)
		}
		peerPark(t, r, a, b.Branch)
		if err := r.wakes().WakeOnFacts(ctx, runapp.WakeJob{Kind: runapp.WakeBranch, Owner: owner, Branch: b.Branch}, "peer-wake"); err != nil {
			t.Fatal(err)
		}
		run, err := r.Runs.Last(ctx, b.Branch)
		if err != nil || run == nil || run.Lineage.Parent != nil || run.Kind != domain.KindWake {
			t.Fatalf("wake: %+v %v", run, err)
		}
		reads := sessionReads(r.fx)
		page, err := reads.Read(ctx, owner, runapp.ReadSessionOptions{Session: b.Branch})
		if err != nil {
			t.Fatal(err)
		}
		raw, err := json.Marshal(page["turns"])
		if err != nil || !strings.Contains(string(raw), `"from_session_id":"`+string(a.Branch)+`"`) || !strings.Contains(string(raw), `"from_run_id":"`+string(a.Ref.Run)+`"`) {
			t.Fatalf("missing source: %s %v", raw, err)
		}
		cursor := page["page"].(map[string]any)["nextCursor"].(*string)
		if cursor == nil {
			t.Fatal("missing cursor")
		}
		older, err := reads.Read(ctx, owner, runapp.ReadSessionOptions{Session: b.Branch, Cursor: *cursor})
		if err != nil {
			t.Fatal(err)
		}
		raw, err = json.Marshal(older["turns"])
		if err != nil || !strings.Contains(string(raw), string(b.Ref.Run)) || strings.Contains(string(raw), "peer message") {
			t.Fatalf("older turns: %s %v", raw, err)
		}
		w := runWrite(t, r.fx, run.ID, r.lease(t, run.ID))
		peerPark(t, r, w, a.Branch)
		if r.pendingTurns(t, a.Branch) != 1 || len(notices(t, r.fx, a.Branch)) != 0 {
			t.Fatal("reply did not arrive as ordinary input")
		}
	})
}

func TestReadSessionPagesForkHistory(t *testing.T) {
	t.Parallel()
	rigs(t, func(t *testing.T, r *rig) {
		parent := answered(t, r.fx, "at-fork")
		child := spawn(t, r, parent, runapp.DelegationIntent{Task: "forked work", Title: "Fork", Fork: true, Background: true})
		reads := sessionReads(r.fx)
		read := func(cursor string) (string, string) {
			t.Helper()
			page, err := reads.Read(ctx, owner, runapp.ReadSessionOptions{Session: child.Branch, Cursor: cursor})
			if err != nil {
				t.Fatal(err)
			}
			turns, err := json.Marshal(page["turns"])
			if err != nil {
				t.Fatal(err)
			}
			next := page["page"].(map[string]any)["nextCursor"].(*string)
			if next == nil {
				return string(turns), ""
			}
			return string(turns), *next
		}
		first, cursor := read("")
		if !strings.Contains(first, string(child.ID)) || cursor == "" {
			t.Fatalf("latest fork page %s, cursor %q", first, cursor)
		}
		older, cursor := read(cursor)
		if !strings.Contains(older, "ok aat-fork") || !strings.Contains(older, `"status":"running"`) || cursor != "" {
			t.Fatalf("inherited page %s, cursor %q", older, cursor)
		}
	})
}

// TestConcurrentSendMessageLandsInCallOrder verifies end-to-end across
// loop.Driver -> run/app park() that two concurrent SendMessage calls in one
// turn finishing in reverse order still enqueue into the target branch's inbox
// in exact call order ("first", then "second").
func TestConcurrentSendMessageLandsInCallOrder(t *testing.T) {
	t.Parallel()
	rigs(t, func(t *testing.T, r *rig) {
		target := answered(t, r.fx, "dst")
		src, srcLease := r.admitOn(t, "src")

		firstArgs, err := json.Marshal(runapp.MessageIntent{To: target.Branch, Message: "first", Call: "c0"})
		if err != nil {
			t.Fatal(err)
		}
		secondArgs, err := json.Marshal(runapp.MessageIntent{To: target.Branch, Message: "second", Call: "c1"})
		if err != nil {
			t.Fatal(err)
		}
		idx0, idx1 := 0, 1
		calls := []schema.ToolCall{
			{Index: &idx0, ID: "c0", Function: schema.FunctionCall{Name: "SendMessage", Arguments: string(firstArgs)}},
			{Index: &idx1, ID: "c1", Function: schema.FunctionCall{Name: "SendMessage", Arguments: string(secondArgs)}},
		}

		snap, err := toolrt.SnapshotOf(&schema.ToolInfo{Name: "SendMessage", Desc: "send peer message"}, 0)
		if err != nil {
			t.Fatal(err)
		}
		traits := tool.Traits{Idempotent: tool.Yes, Yieldable: tool.No, ConcurrentSafe: tool.Yes, Defers: tool.DeferSessionMessage}
		tools := sendMsgTools{snap: snap, traits: traits}

		var entered atomic.Int32
		bothIn := make(chan struct{})
		secondDone := make(chan struct{})
		execFn := func(_ context.Context, inv toolrt.Invocation) (toolrt.Outcome, error) {
			if entered.Add(1) == 2 {
				close(bothIn)
			}
			<-bothIn
			// Finish in reverse call order: c1 completes before c0.
			if inv.Pos.Index == 0 {
				<-secondDone
			}
			d := tool.Deferred{Kind: tool.DeferSessionMessage, Exec: inv.Exec, Pos: inv.Pos, Intent: []byte(inv.Args)}
			if inv.Pos.Index == 1 {
				close(secondDone)
			}
			return toolrt.Outcome{Deferred: &d}, nil
		}

		var ids atomic.Int32
		driver := loop.NewDriver(loop.Ports{
			History:     r.fx.Stores.Conversation,
			Inputs:      r.fx.Stores.Inbox,
			Settlements: loop.Settlements{Inbox: r.fx.Stores.Inbox, Exec: r.fx.Exec},
			Tools:       tools,
			Worlds:      nilWorldResolver{},
			Execs:       execapp.NewToolExecs(r.fx.Exec),
			Models:      oneTurnModel{calls: calls},
			DB:          r.fx.DB,
		}, r.fx.Loop(), nil, execFn, loop.Options{
			NewNodeID: func() kernel.NodeID { return kernel.NodeID(fmt.Sprintf("sm-%d", ids.Add(1))) },
		})
		r.drive = func(in loop.DriveInput) (loop.DriveResult, error) {
			return driver.Drive(ctx, in)
		}

		res := r.attempt(t, runapp.Attempt{Run: src.Run, Lease: srcLease})
		if res.Kind != runapp.ResultWait {
			t.Fatalf("attempt = %+v, want ResultWait", res)
		}

		items, err := r.fx.Inbox.Queue(ctx, owner, target.Branch)
		if err != nil {
			t.Fatal(err)
		}
		if len(items) != 2 {
			t.Fatalf("target queue len = %d, want 2", len(items))
		}
		if got0, got1 := items[0].Content().Text, items[1].Content().Text; got0 != "first" || got1 != "second" {
			t.Fatalf("target queue order = [%q %q], want [\"first\" \"second\"]", got0, got1)
		}
	})
}

type sendMsgTools struct {
	snap   wire.ToolSnapshot
	traits tool.Traits
}

func (s sendMsgTools) Select(kernel.OwnerID, tool.Selection) ([]wire.ToolSnapshot, map[string]tool.Traits) {
	return []wire.ToolSnapshot{s.snap}, map[string]tool.Traits{s.snap.Name: s.traits}
}
func (s sendMsgTools) Snapshot(name string) (wire.ToolSnapshot, bool) {
	return s.snap, name == s.snap.Name
}
func (s sendMsgTools) Traits(name string) (tool.Traits, bool) {
	return s.traits, name == s.snap.Name
}
func (sendMsgTools) AbortDetached(kernel.ExecID) {}

type nilWorldResolver struct{}

func (nilWorldResolver) Do(context.Context, kernel.BranchID) (execenv.World, error) { return nil, nil }

type oneTurnModel struct{ calls []schema.ToolCall }

func (m oneTurnModel) Bind(context.Context, modelapp.CallSpec) (modelapp.Bound, error) {
	return modelapp.Bound{Model: m}, nil
}

func (m oneTurnModel) Generate(context.Context, []*schema.Message, ...einomodel.Option) (*schema.Message, error) {
	out := schema.AssistantMessage("", m.calls)
	out.ResponseMeta = &schema.ResponseMeta{FinishReason: "tool_calls"}
	return out, nil
}
func (m oneTurnModel) Stream(context.Context, []*schema.Message, ...einomodel.Option) (*schema.StreamReader[*schema.Message], error) {
	frames := make([]*schema.Message, 0, len(m.calls)+1)
	for _, c := range m.calls {
		frames = append(frames, &schema.Message{Role: schema.Assistant, ToolCalls: []schema.ToolCall{c}})
	}
	frames = append(frames, &schema.Message{Role: schema.Assistant, ResponseMeta: &schema.ResponseMeta{FinishReason: "tool_calls"}})
	return schema.StreamReaderFromArray(frames), nil
}

type noopSessionFacts struct{}

func (noopSessionFacts) Publish(context.Context, ...wire.Fact) error { return nil }

func (m oneTurnModel) WithTools([]*schema.ToolInfo) (einomodel.ToolCallingChatModel, error) {
	return m, nil
}

// ReadSession applies identical secret redaction across both turnLimit and
// from_seq/to_seq modes, preserves tool_result sources and session_message text,
// enforces exact rendered char-budget pagination, owner authorization, and
// hidden-branch exclusion on both SQLite and PostgreSQL.
func TestReadSessionSeqRangeChronologicalRedactionAndPagination(t *testing.T) {
	t.Parallel()
	both(t, func(t *testing.T, d fx) {
		imp := convapp.NewImport(convapp.Deps{Tx: d.DB, Bind: d.Conversation.Bind, Clock: d.Clock, Activity: d.Activity}, d.DB.Process(), 0)
		apiKey := "sk-" + "Ab3dEf6hIj9kLm2nOp5qRs8tUv1wXy4z"
		bearer := "Bearer " + "eyJhbGciOiJIUzI1NiJ9.payloadtoken123456.sig123456"
		seedNodes := []wire.Node{
			{ID: "n1", Role: wire.RoleUser, Parts: wire.Parts{wire.Text{Text: "use token " + apiKey}}},
			{ID: "n2", Role: wire.RoleAssistant, Parts: wire.Parts{wire.ToolCall{CallID: "c1", Name: "WebFetch", Args: `{"auth":"` + bearer + `"}`}}},
			{
				ID:          "n3",
				Role:        wire.RoleTool,
				Annotations: wire.Annotations{Sources: []wire.SourceID{"web:exec-1"}},
				Parts:       wire.Parts{wire.ToolResult{CallID: "c1", Name: "WebFetch", Content: `result password="top-secret-value" ok`}},
			},
			{
				ID:      "n4",
				Role:    wire.RoleUser,
				Display: json.RawMessage(`{"system_reminder":{"type":"monitor","monitor_id":"m1","description":"watch ` + apiKey + `","output":"alert password=\"notice-secret\" tail"}}`),
				Parts:   wire.Parts{wire.Text{Text: "notice fallback"}},
			},
			{
				ID:      "n5",
				Role:    wire.RoleUser,
				Display: json.RawMessage(`{"session_message":{"from_session_id":"b-peer","message":"peer payload password=\"peer-secret\" done"}}`),
				Parts:   wire.Parts{wire.Text{Text: `peer payload password="peer-secret" done`}},
			},
			{ID: "n6", Role: wire.RoleAssistant, Parts: wire.Parts{wire.Text{Text: "final reply"}}},
		}
		item := convapp.ImportItem{Key: "seq-range-session"}
		for _, n := range seedNodes {
			raw, err := wire.Encode(n)
			if err != nil {
				t.Fatal(err)
			}
			item.Raw = append(item.Raw, raw)
		}
		rows, err := imp.Do(ctx, p1, "import", 1, func(context.Context, int) (convapp.ImportItem, error) { return item, nil })
		if err != nil || len(rows) != 1 || rows[0].Err != nil {
			t.Fatalf("import: %+v, %v", rows, err)
		}
		br := rows[0].Branch
		reads := sessionReads(d)

		// 1. Both from_seq mode and turnLimit mode share ONE identical redaction and
		// metadata contract (sources on tool_result, redacted session_message text).
		from2, to7 := int64(2), int64(7)
		res, err := reads.Read(ctx, owner, runapp.ReadSessionOptions{
			Session:        br,
			FromSeq:        &from2,
			ToSeq:          &to7,
			IncludeOutputs: true,
		})
		if err != nil {
			t.Fatalf("read seq range: %v", err)
		}
		page := res["page"].(map[string]any)
		if page["order"] != "oldest_first" || page["hasMore"] != false {
			t.Fatalf("page = %+v, want oldest_first hasMore=false", page)
		}
		items := res["items"].([]map[string]any)
		if len(items) != 6 {
			t.Fatalf("items count = %d, want 6", len(items))
		}
		for i, wantSeq := range []int64{2, 3, 4, 5, 6, 7} {
			if items[i]["seq"] != wantSeq {
				t.Fatalf("item[%d] seq = %v, want %d", i, items[i]["seq"], wantSeq)
			}
			if items[i]["at"] == "" {
				t.Fatalf("item[%d] missing timestamp", i)
			}
		}
		turnLimit := 10
		turnRes, err := reads.Read(ctx, owner, runapp.ReadSessionOptions{
			Session:        br,
			TurnLimit:      &turnLimit,
			IncludeOutputs: true,
		})
		if err != nil {
			t.Fatalf("read turnLimit: %v", err)
		}
		for _, mode := range []struct {
			name string
			val  any
		}{
			{"from_seq", items},
			{"turnLimit", turnRes["turns"]},
		} {
			rawJSON, err := json.Marshal(mode.val)
			if err != nil {
				t.Fatal(err)
			}
			body := string(rawJSON)
			for _, leaked := range []string{"Ab3dEf6hIj9k", "eyJhbGciOiJIUzI1NiJ9", "top-secret-value", "notice-secret", "peer-secret"} {
				if strings.Contains(body, leaked) {
					t.Fatalf("%s mode leaked secret %q:\n%s", mode.name, leaked, body)
				}
			}
			for _, want := range []string{"[REDACTED_SECRET]", `"sources":["web:exec-1"]`, "peer payload", "final reply"} {
				if !strings.Contains(body, want) {
					t.Fatalf("%s mode missing %q:\n%s", mode.name, want, body)
				}
			}
		}

		// 2. includeOutputs=false omits tool/notice outputs while preserving
		// redacted peer message text from session_message.source.message.
		noOut, err := reads.Read(ctx, owner, runapp.ReadSessionOptions{
			Session:        br,
			FromSeq:        &from2,
			ToSeq:          &to7,
			IncludeOutputs: false,
		})
		if err != nil {
			t.Fatalf("read without outputs: %v", err)
		}
		for _, m := range noOut["items"].([]map[string]any) {
			if m["type"] == "tool_result" || m["type"] == "task_notification" {
				if _, has := m["output"]; has {
					t.Fatalf("includeOutputs=false still returned output on %+v", m)
				}
			}
			if m["type"] == "session_message" {
				txt, _ := m["text"].(string)
				if !strings.Contains(txt, "peer payload") || strings.Contains(txt, "peer-secret") || !strings.Contains(txt, "[REDACTED_SECRET]") {
					t.Fatalf("includeOutputs=false dropped or leaked session_message text: %+v", m)
				}
				if rawSrc, err := json.Marshal(m["source"]); err != nil || strings.Contains(string(rawSrc), "peer payload") {
					t.Fatalf("session_message.source still carries raw message payload: %s", rawSrc)
				}
			}
		}

		// 3. Hard 28KB JSON budget pagination returns exact nextFromSeq with zero
		// skipped items, keeping every marshaled page strictly <= 30,000 bytes
		// (including an oversized 42KB CJK single item).
		bigItem := convapp.ImportItem{Key: "seq-range-paginated"}
		for i := range 20 {
			text := fmt.Sprintf("MARKER_%02d ", i) + strings.Repeat("x", 4000)
			if i == 0 {
				text = "HUGE_CJK " + strings.Repeat("中", 14000) // ~42KB UTF-8
			}
			n := wire.Node{
				ID:    kernel.NodeID(fmt.Sprintf("big-%02d", i)),
				Role:  wire.RoleUser,
				Parts: wire.Parts{wire.Text{Text: text}},
			}
			raw, err := wire.Encode(n)
			if err != nil {
				t.Fatal(err)
			}
			bigItem.Raw = append(bigItem.Raw, raw)
		}
		bigRows, err := imp.Do(ctx, p1, "import", 1, func(context.Context, int) (convapp.ImportItem, error) { return bigItem, nil })
		if err != nil || len(bigRows) != 1 || bigRows[0].Err != nil {
			t.Fatalf("import big: %+v, %v", bigRows, err)
		}
		bigBr := bigRows[0].Branch
		// 3a. Lossless nextCursor pagination across oversized 42KB CJK item + 19 normal items.
		var (
			seenUnique      []int64
			seenSet         = map[int64]bool{}
			sawTruncatedCJK bool
			sawWholeSeqPtr  bool
			curTok          string
			curFrom         = int64(2)
			pages           = 0
		)
		for {
			pages++
			if pages > 16 {
				t.Fatalf("cursor pagination did not terminate after %d pages (seen=%d)", pages, len(seenUnique))
			}
			opts := runapp.ReadSessionOptions{Session: bigBr}
			if curTok == "" {
				opts.FromSeq = &curFrom
				opts.IncludeOutputs = true
			} else {
				opts.Cursor = curTok
			}
			p, err := reads.Read(ctx, owner, opts)
			if err != nil {
				t.Fatalf("page %d read: %v", pages, err)
			}
			marshaled, err := json.Marshal(p)
			if err != nil {
				t.Fatalf("marshal page %d: %v", pages, err)
			}
			if len(marshaled) > 28_000 {
				t.Fatalf("page %d marshaled to %d bytes > 28000 hard budget (must stay under 30000 spill cap)", pages, len(marshaled))
			}
			for _, m := range p["items"].([]map[string]any) {
				seq := m["seq"].(int64)
				if seq == 2 && m["textTruncated"] == true && strings.HasPrefix(m["text"].(string), "HUGE_CJK ") {
					sawTruncatedCJK = true
				}
				if !seenSet[seq] {
					seenSet[seq] = true
					seenUnique = append(seenUnique, seq)
				}
			}
			pageObj := p["page"].(map[string]any)
			nextCur := pageObj["nextCursor"].(*string)
			nextFrom := pageObj["nextFromSeq"].(*int64)
			if nextCur == nil {
				break
			}
			if nextFrom != nil {
				sawWholeSeqPtr = true
			}
			curTok = *nextCur
		}
		if pages < 2 || !sawTruncatedCJK || !sawWholeSeqPtr {
			t.Fatalf("expected seq-level pagination with truncated CJK and whole-seq nextFromSeq, got pages=%d trunc=%v wholePtr=%v", pages, sawTruncatedCJK, sawWholeSeqPtr)
		}
		if len(seenUnique) != 20 {
			t.Fatalf("paginated read saw %d unique seqs, want 20 (seqs=%v)", len(seenUnique), seenUnique)
		}
		for i := range 20 {
			if seenUnique[i] != int64(i+2) {
				t.Fatalf("paginated seq[%d] = %d, want %d (gap or duplicate)", i, seenUnique[i], i+2)
			}
		}

		// 3b. Whole-seq nextFromSeq pagination over normal items (seqs 3..21).
		var wholeSeen []int64
		wholeFrom := int64(3)
		wholePages := 0
		for {
			wholePages++
			if wholePages > 12 {
				t.Fatalf("whole-seq pagination did not terminate")
			}
			p, err := reads.Read(ctx, owner, runapp.ReadSessionOptions{
				Session:        bigBr,
				FromSeq:        &wholeFrom,
				IncludeOutputs: true,
			})
			if err != nil {
				t.Fatalf("whole page %d read: %v", wholePages, err)
			}
			for _, m := range p["items"].([]map[string]any) {
				wholeSeen = append(wholeSeen, m["seq"].(int64))
			}
			next := p["page"].(map[string]any)["nextFromSeq"].(*int64)
			if next == nil {
				break
			}
			wholeFrom = *next
		}
		if wholePages < 3 || len(wholeSeen) != 19 {
			t.Fatalf("whole-seq pagination got %d pages / %d items, want >=3 pages & 19 items", wholePages, len(wholeSeen))
		}

		// 4. Foreign owner and hidden maintenance branch (no activity row) are both rejected.
		if _, err := reads.Read(ctx, p2.Owner, runapp.ReadSessionOptions{Session: br, FromSeq: &from2}); !errors.Is(err, convdomain.ErrBranchNotFound) {
			t.Fatalf("foreign owner seq read err = %v, want ErrBranchNotFound", err)
		}
		hiddenBr := kernel.BranchID("b-hidden-maint")
		held, release := d.DB.Process().Hold(ctx, kernel.WriterKey(hiddenBr))
		defer release()
		if err := d.DB.InTx(held, func(ctx context.Context, tx store.Tx) error {
			r := d.Conversation.Bind(tx, noopSessionFacts{})
			return convapp.NewOpenRoot().Do(ctx, r, owner, kernel.TreeID("t-hidden-maint"), hiddenBr, d.Clock.Now())
		}); err != nil {
			t.Fatalf("open hidden branch: %v", err)
		}
		if _, err := reads.Read(ctx, owner, runapp.ReadSessionOptions{Session: hiddenBr, FromSeq: &from2}); !errors.Is(err, convdomain.ErrBranchNotFound) {
			t.Fatalf("hidden maintenance branch read err = %v, want ErrBranchNotFound", err)
		}

		// 5. Parameter validation rejects invalid seq ranges, negative to_seq, and mixed modes.
		zero := int64(0)
		neg := int64(-1)
		oneInt := 1
		if _, err := reads.Read(ctx, owner, runapp.ReadSessionOptions{Session: br, FromSeq: &zero}); err == nil {
			t.Fatal("from_seq=0 accepted")
		}
		if _, err := reads.Read(ctx, owner, runapp.ReadSessionOptions{Session: br, ToSeq: &to7}); err == nil {
			t.Fatal("to_seq without from_seq accepted")
		}
		if _, err := reads.Read(ctx, owner, runapp.ReadSessionOptions{Session: br, FromSeq: &from2, ToSeq: &neg}); err == nil {
			t.Fatal("negative to_seq accepted")
		}
		if _, err := reads.Read(ctx, owner, runapp.ReadSessionOptions{Session: br, FromSeq: &to7, ToSeq: &from2}); err == nil {
			t.Fatal("to_seq < from_seq accepted")
		}
		if _, err := reads.Read(ctx, owner, runapp.ReadSessionOptions{Session: br, FromSeq: &from2, TurnLimit: &oneInt}); err == nil {
			t.Fatal("from_seq combined with turnLimit accepted")
		}
		if _, err := reads.Read(ctx, owner, runapp.ReadSessionOptions{Session: br, FromSeq: &from2, Cursor: "abc"}); err == nil {
			t.Fatal("from_seq combined with cursor accepted")
		}
	})
}
