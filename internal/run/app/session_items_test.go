package app

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	execapp "github.com/mochyai/mochy/internal/execution/app"
	"github.com/mochyai/mochy/internal/kernel"
	loop "github.com/mochyai/mochy/internal/run/domain/loop"
	"github.com/mochyai/mochy/internal/runevent"

	execdomain "github.com/mochyai/mochy/internal/execution/domain"
	inboxapp "github.com/mochyai/mochy/internal/inbox/app"
	inboxdomain "github.com/mochyai/mochy/internal/inbox/domain"
	"github.com/mochyai/mochy/internal/msg/wire"
)

func TestReadSessionResetAndOutputLimit(t *testing.T) {
	t.Parallel()
	node := wire.Node{ID: "committed", Role: wire.RoleAssistant, Parts: wire.Parts{wire.Text{Text: "original"}}}
	cs := []execdomain.Chunk{}
	for _, e := range []runevent.Event{
		{Type: runevent.TextMessageContent, MessageID: "committed", Delta: "duplicate"},
		{Type: runevent.TextMessageContent, MessageID: "live", Delta: "withdrawn"},
		runevent.RoundReset(2),
		{Type: runevent.ActivitySnapshot, Value: json.RawMessage(`{"message_id":2}`)},
		{Type: runevent.TextMessageContent, MessageID: "live", Delta: "new answer"},
		{Type: runevent.ToolCallStart, ToolName: "Read", ToolCallID: "read"},
		{Type: runevent.ToolCallArgs, ToolCallID: "read", Delta: "你好世界"},
		{Type: runevent.ToolCallResult, ToolCallID: "read", Content: "result"},
	} {
		b, err := json.Marshal(e)
		if err != nil {
			t.Fatal(err)
		}
		cs = append(cs, execdomain.Chunk{Round: 2, Gen: 3, Kind: execdomain.ChunkData, Payload: b})
	}
	for _, outputs := range []bool{false, true} {
		items, err := appendProgress(nodeItems(node, outputs, 2), cs, outputs, 2)
		if err != nil {
			t.Fatal(err)
		}
		if len(items) != 4 || items[1]["text"] != "new answer" || items[2]["arguments"] != "你好" || items[2]["argumentsLength"] != 4 {
			t.Fatalf("items %+v", items)
		}
		out, present := items[3]["output"]
		if present != outputs || present && out != "re" {
			t.Fatalf("output: %+v", items[3])
		}
	}
}

func TestReadSessionReusedWireCallID(t *testing.T) {
	t.Parallel()
	previous := wire.Node{ID: "first", Role: wire.RoleAssistant, Parts: wire.Parts{wire.ToolCall{CallID: "one", Name: "Read", Args: "old"}}}
	result := wire.Node{ID: "old-result", Role: wire.RoleTool, Parts: wire.Parts{wire.ToolResult{CallID: "one", Name: "Read", Content: "old result"}}}
	items := append(nodeItems(previous, true, 50), nodeItems(result, true, 50)...)
	var chunks []execdomain.Chunk
	for _, event := range []runevent.Event{
		runevent.NewToolCallStart("one", "Read", "first"), runevent.NewToolCallArgs("one", "duplicate"), runevent.NewToolCallResult("old-result", "one", "duplicate"),
		runevent.NewToolCallStart("one", "Read", "second"), runevent.NewToolCallArgs("one", "new"), runevent.NewToolCallResult("new-result", "one", "fresh result"),
	} {
		body, err := json.Marshal(event)
		if err != nil {
			t.Fatal(err)
		}
		chunks = append(chunks, execdomain.Chunk{Kind: execdomain.ChunkData, Gen: 2, Round: 2, Payload: body})
	}
	got, err := appendProgress(items, chunks, true, 50)
	if err != nil || len(got) != 4 || got[2]["id"] != "second" || got[2]["arguments"] != "new" || got[3]["id"] != "new-result" || got[3]["output"] != "fresh result" {
		t.Fatalf("replay and reused id: %+v, %v", got, err)
	}
}

func TestActiveToolStaysWithOriginalCall(t *testing.T) {
	t.Parallel()
	call := func(id kernel.NodeID) wire.Node {
		return wire.Node{ID: id, Origin: wire.Origin{Run: "run"}, Role: wire.RoleAssistant, Parts: wire.Parts{wire.ToolCall{CallID: "one", Name: "exec_command"}}}
	}
	items := append(nodeItems(call("first"), true, 10), nodeItems(call("second"), true, 10)...)
	items = append(items, nodeItems(wire.Node{ID: "final", Role: wire.RoleAssistant, Parts: wire.Parts{wire.Text{Text: "newer answer"}}}, true, 10)...)
	id := loop.ExecOf("run", loop.CallKey{Node: "first"})
	attachTools(items, []execapp.SessionTool{{ID: id, Call: "one", State: "live", Output: `saved password="live-secret"`, Truncated: true}}, true)
	if len(items) != 3 || items[0]["output"] != `saved password="[REDACTED_SECRET]"` || items[0]["outputLength"] != nil || items[1]["status"] != nil || items[2]["text"] != "newer answer" {
		t.Fatalf("running tool on wrong item or unredacted: %+v", items)
	}
}

func TestReadSessionTaskNoticeOutput(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct{ name, display, raw, want, taskID, status string }{
		{"completion", `{"system_reminder":{"type":"background_task","task_id":"x","status":"completed","output":"你好世界"}}`, "wrapped stdout", "你好", "x", "completed"},
		{"awaiting input", `{"system_reminder":{"type":"background_task_input","task_id":"x","tail":"password?"}}`, "prompt with output", "pa", "x", "running"},
		{"legacy", `{"system_reminder":true,"source":"background_task:x","status":"failed"}`, "failure", "fa", "x", "failed"},
		{"empty reminder object", `{"system_reminder":{}}`, "generic notice", "ge", "", ""},
		{"empty reminder with malformed sibling status", `{"system_reminder":{},"status":1}`, "generic notice", "ge", "", ""},
		{"reminder wins over sibling session_message", `{"system_reminder":{"type":"background_task","task_id":"x","status":"completed","output":"你好世界"},"session_message":{"from_session_id":"b1"}}`, "wrapped", "你好", "x", "completed"},
		{"unknown reminder type", `{"system_reminder":{"type":"future_kind","task_id":"f1","status":"queued"}}`, "future body", "fu", "f1", "queued"},
		{"monitor", `{"system_reminder":{"type":"monitor","monitor_id":"m1","description":"ci","status":"fired","output":"你好世界","exit":1}}`, "<system-reminder kind=\"monitor\">", "你好", "m1", "fired"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			node := wire.Node{ID: "received", Role: wire.RoleUser, Display: json.RawMessage(tt.display), Parts: wire.Parts{wire.Text{Text: tt.raw}}}
			for _, outputs := range []bool{false, true} {
				items := nodeItems(node, outputs, 2)
				if len(items) != 1 || items[0]["type"] != "task_notification" || items[0]["task_id"] != tt.taskID || items[0]["status"] != tt.status || items[0]["text"] != nil {
					t.Fatalf("notice: %+v", items)
				}
				body, present := items[0]["output"]
				if present != outputs || present && (body != tt.want || items[0]["outputTruncated"] != true) {
					t.Fatalf("outputs %t: %+v", outputs, items)
				}
			}
		})
	}
}

func TestReadSessionNoticeClassificationBoundaries(t *testing.T) {
	t.Parallel()
	t.Run("non-user reminder stays normal item", func(t *testing.T) {
		assistant := wire.Node{
			ID:      "a1",
			Role:    wire.RoleAssistant,
			Display: json.RawMessage(`{"system_reminder":true}`),
			Parts:   wire.Parts{wire.Text{Text: "reply"}},
		}
		items := nodeItems(assistant, true, 50)
		if len(items) != 1 || items[0]["type"] != "assistant_message" || items[0]["text"] != "reply" {
			t.Fatalf("assistant items = %+v, want assistant_message", items)
		}
		tool := wire.Node{
			ID:      "t1",
			Role:    wire.RoleTool,
			Display: json.RawMessage(`{"system_reminder":{"type":"background_task","task_id":"x"}}`),
			Parts:   wire.Parts{wire.ToolResult{CallID: "c1", Name: "Read", Status: wire.ToolOK, Content: "data"}},
		}
		items = nodeItems(tool, true, 50)
		if len(items) != 1 || items[0]["type"] != "tool_result" || items[0]["output"] != "data" {
			t.Fatalf("tool items = %+v, want tool_result", items)
		}
	})
	t.Run("user session_message still decodes", func(t *testing.T) {
		peer := wire.Node{
			ID:      "u-peer",
			Role:    wire.RoleUser,
			Display: json.RawMessage(`{"session_message":{"from_session_id":"b2","message":"hi"}}`),
			Parts:   wire.Parts{wire.Text{Text: "hi"}},
		}
		items := nodeItems(peer, true, 50)
		if len(items) != 1 || items[0]["type"] != "session_message" {
			t.Fatalf("peer items = %+v, want session_message", items)
		}
	})
	t.Run("non-notice reminder marker stays user_message", func(t *testing.T) {
		user := wire.Node{
			ID:      "u1",
			Role:    wire.RoleUser,
			Display: json.RawMessage(`{"system_reminder":false}`),
			Parts:   wire.Parts{wire.Text{Text: "hello"}},
		}
		items := nodeItems(user, true, 50)
		if len(items) != 1 || items[0]["type"] != "user_message" || items[0]["text"] != "hello" {
			t.Fatalf("user items = %+v, want user_message", items)
		}
	})
}

// ReadSession lists a monitor's notice as a task notification whose task
// id is the monitor's, which TaskStop takes, with its label and what it
// reported; the model text it was delivered as never stands in for an
// output it did not have.
func TestReadSessionMonitorNotice(t *testing.T) {
	t.Parallel()
	const id = "m0123456789abcdef0123456789abcdef"
	one := 1
	tests := []struct {
		name   string
		m      inboxdomain.MonitorNotice
		output string
		exit   any
	}{
		{"fired with check output", inboxdomain.MonitorNotice{ID: id, Description: "CI", Prompt: "fix",
			Status: inboxdomain.MonitorFired, Fire: 1, Exit: &one, Output: "failed"}, "failed", 1},
		{"fired without check command", inboxdomain.MonitorNotice{ID: id, Description: "CI", Prompt: "fix",
			Status: inboxdomain.MonitorFired, Fire: 1}, "", nil},
		{"check failing", inboxdomain.MonitorNotice{ID: id, Description: "CI", Prompt: "fix",
			Status: inboxdomain.MonitorCheckFailing, Error: "exit 127"}, "exit 127", nil},
		{"environment gone", inboxdomain.MonitorNotice{ID: id, Description: "CI",
			Status: inboxdomain.MonitorEnvironmentGone, Error: "gone"}, "gone", nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			it, _, err := inboxdomain.NewItem("i", "b", "o", inboxdomain.TaskNotice, inboxdomain.Queued,
				inboxdomain.MonitorContent(tt.m), "monitor:"+id+":1000", time.Now())
			if err != nil {
				t.Fatal(err)
			}
			node := wire.Node{ID: "received", Role: wire.RoleUser, Display: inboxapp.NoticeDisplay(it),
				Parts: wire.Parts{wire.Text{Text: it.ModelText()}}}
			for _, outputs := range []bool{false, true} {
				items := nodeItems(node, outputs, 50)
				if len(items) != 1 {
					t.Fatalf("items %+v", items)
				}
				got := items[0]
				if got["type"] != "task_notification" || got["task_id"] != id || got["status"] != tt.m.Status ||
					got["source"] != "monitor" || got["description"] != "CI" || got["text"] != nil {
					t.Fatalf("outputs %t: %+v", outputs, got)
				}
				body, present := got["output"]
				if present != outputs || present && body != tt.output {
					t.Fatalf("outputs %t: output %q, want %q", outputs, body, tt.output)
				}
				if exit, ok := got["exit"]; ok != (outputs && tt.exit != nil) || ok && exit != tt.exit {
					t.Fatalf("outputs %t: exit %v, want %v", outputs, got["exit"], tt.exit)
				}
			}
		})
	}
}

// capItemToFit must never panic and must keep marshaled item bytes <= budget
// on valid UTF-8 boundaries across dense HTML-escaped and multi-byte inputs.
func TestCapItemToFitBoundaryNoPanic(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name   string
		text   string
		budget int
	}{
		{"ascii over", strings.Repeat("a", 500), 200},
		{"escaped quote over", strings.Repeat(`a"`, 200), 200},
		{"html escaped <>& over", strings.Repeat("<>&", 200), 200},
		{"cjk over", strings.Repeat("中", 200), 200},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			obj := map[string]any{"type": "user_message", "text": tc.text}
			capItemToFit(obj, tc.budget)
			got := jsonByteLen(obj)
			if got > tc.budget {
				t.Fatalf("capped item bytes = %d > budget %d", got, tc.budget)
			}
			txt, _ := obj["text"].(string)
			if strings.ToValidUTF8(txt, "") != txt {
				t.Fatalf("capped text split mid-rune")
			}
			if obj["textTruncated"] != true {
				t.Fatalf("expected textTruncated=true, got %+v", obj)
			}
		})
	}
}

// ReadSession never shows the model's reasoning: neither from a settled node
// nor from the live progress of a running turn.
func TestReadSessionOmitsReasoning(t *testing.T) {
	t.Parallel()
	const private = "hidden content"
	const signature = "hidden signature"
	node := wire.Node{ID: "settled", Role: wire.RoleAssistant, Parts: wire.Parts{wire.Reasoning{Text: private, Signature: signature}, wire.Text{Text: "final answer"}}}
	var cs []execdomain.Chunk
	for _, e := range []runevent.Event{
		runevent.NewReasoningStart("live"),
		runevent.NewReasoningMessageStart("thinking"),
		runevent.NewReasoningMessageContent("thinking", private),
		runevent.NewReasoningMessageEnd("thinking"),
		runevent.NewReasoningEnd("live"),
		{Type: runevent.TextMessageContent, MessageID: "live", Delta: "live answer"},
	} {
		b, err := json.Marshal(e)
		if err != nil {
			t.Fatal(err)
		}
		cs = append(cs, execdomain.Chunk{Round: 1, Gen: 1, Kind: execdomain.ChunkData, Payload: b})
	}
	for _, outputs := range []bool{false, true} {
		settled := nodeItems(node, outputs, 1000)
		if len(settled) != 1 || settled[0]["type"] != "assistant_message" || settled[0]["text"] != "final answer" {
			t.Fatalf("outputs=%v settled items %+v", outputs, settled)
		}
		items, err := appendProgress(settled, cs, outputs, 1000)
		if err != nil {
			t.Fatal(err)
		}
		if len(items) != 2 || items[1]["type"] != "assistant_message" || items[1]["text"] != "live answer" {
			t.Fatalf("outputs=%v live items %+v", outputs, items)
		}
		b, err := json.Marshal(items)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(b), private) || strings.Contains(string(b), signature) || strings.Contains(string(b), "reasoning") {
			t.Fatalf("outputs=%v reasoning leaked: %s", outputs, b)
		}
	}
}
