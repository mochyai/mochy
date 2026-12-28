package loop_test

import (
	"testing"

	inboxdomain "github.com/mochyai/mochy/internal/inbox/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/llm"
	"github.com/mochyai/mochy/internal/msg"
	app "github.com/mochyai/mochy/internal/run/app/loop"
	domain "github.com/mochyai/mochy/internal/run/domain/loop"
	"github.com/mochyai/mochy/internal/tool"
)

// A settled sibling does not let the model run while another question is
// pending. Each answer is consumed once across the successive attempts.
func TestTwoQuestionsOneAnswered(t *testing.T) {
	t.Parallel()
	harnesses(t, func(t *testing.T, newHarness harnessFactory) {
		h := newHarness(t, turn{calls: []llm.ToolCall{call("q1", "ask", "{}"), call("q2", "ask", "{}")}, stop: "tool_calls"},
			turn{text: "both answered", stop: "stop"})
		h.tool("ask", asker, deferring(tool.DeferQuestion))
		h.ports = func(p *app.Ports) { p.Settlements = app.Settlements{Inbox: h.mem.d.Stores.Inbox, Exec: h.mem.d.Exec} }
		h.mustDrive(app.Parked)
		node := h.mem.Nodes()[1].ID
		for i := range 2 {
			key := domain.CallKey{Node: node, Ordinal: i}
			id := inboxdomain.QuestionIDFor("r1", domain.CallID(key))
			if _, err := h.mem.d.Stores.Questions().Answer(t.Context(), kernel.Principal{Owner: "o1"}, id,
				inboxdomain.Answer{Selections: []inboxdomain.Selection{{Labels: []string{"a"}}}}); err != nil {
				t.Fatal(err)
			}
			want := app.Parked
			if i == 1 {
				want = app.Ended
			}
			h.mustDrive(want)
			if calls := h.model.calls(); calls != i+1 {
				t.Fatalf("answer %d: model calls %d, want %d", i+1, calls, i+1)
			}
		}
		counts := map[string]int{}
		for _, n := range h.mem.Nodes() {
			if n.Msg.Role == llm.Tool {
				counts[n.Msg.ToolCallID]++
			}
		}
		if counts["q1"] != 1 || counts["q2"] != 1 || len(counts) != 2 {
			t.Fatalf("answer counts %v", counts)
		}
	})
}

// A read's image must survive the question's parked attempt and be
// present when the next attempt rebuilds the model input.
func TestAskWithImageResultResumes(t *testing.T) {
	t.Parallel()
	harnesses(t, func(t *testing.T, newHarness harnessFactory) {
		h := newHarness(t, turn{calls: []llm.ToolCall{call("image", "read", "{}"), call("q", "ask", "{}")}}, turn{text: "answer"})
		const wantKey = "u/o1/images/read"
		h.tool("read", idem, readResult(msg.ToolImagePart(wantKey, "image/png")))
		h.tool("ask", asker, deferring(tool.DeferQuestion))
		h.mustDrive(app.Parked)
		key := domain.CallKey{Node: h.mem.Nodes()[1].ID, Ordinal: 1}
		h.mem.Answer(domain.Settlement{Key: key, Kind: domain.SettleAnswer, Intent: domain.IntentQuestion, Payload: "blue"})
		h.mustDrive(app.Ended)
		images := 0
		for _, m := range h.model.input(1) {
			if m.Role != llm.Tool || m.ToolCallID != "image" {
				continue
			}
			for _, part := range m.UserInputMultiContent {
				gotKey, ok := msg.InputBlobKey(part)
				if part.Image != nil && part.Image.URL == nil && ok && gotKey == wantKey && part.Image.MIMEType == "image/png" {
					images++
				}
			}
		}
		if images != 1 || h.execCount("read") != 1 || h.model.calls() != 2 {
			t.Fatalf("images %d, reads %d, model calls %d", images, h.execCount("read"), h.model.calls())
		}
	})
}
