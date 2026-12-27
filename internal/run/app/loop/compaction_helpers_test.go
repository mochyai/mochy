package loop_test

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"

	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/llm"
	modelapp "github.com/mochyai/mochy/internal/model/app"
	modeldomain "github.com/mochyai/mochy/internal/model/domain"
	"github.com/mochyai/mochy/internal/msg"
	"github.com/mochyai/mochy/internal/msg/wire"
	app "github.com/mochyai/mochy/internal/run/app/loop"
	domain "github.com/mochyai/mochy/internal/run/domain/loop"
	"github.com/mochyai/mochy/internal/runevent"
)

// overflowText is a real relay's rejection of an over-long request, in
// the Anthropic format.
const overflowText = `400 {"type":"error","error":{"type":"invalid_request_error","message":"Context window is full. Reduce conversation history, system prompt, or tools."}}`

// overflow is how the model context ends a call refused as too long.
func overflow() error {
	return &modelapp.CallError{Class: modeldomain.FailContextOverflow, Status: 400, Err: errors.New(overflowText)}
}

// windowModel refuses a request whose content, the compaction prompt
// left out, exceeds window characters, and answers a summary request with
// summarize when set, else summaries in turn ("goal: big task" when none
// is left). An ordinary request that fits is answered with replies in turn
// ("done" when none is left); fail, when set, fails it instead.
type windowModel struct {
	window    int
	replies   []turn
	summaries []turn
	summarize func(n int, in []*llm.Message) turn
	fail      error
	summaried int

	mu     sync.Mutex
	inputs [][]*llm.Message
}

func isSummary(in []*llm.Message) bool {
	return len(in) > 0 && in[len(in)-1].Content == domain.CompactionPrompt
}

// size is the content a request carries besides the compaction prompt.
func size(in []*llm.Message) int {
	n := 0
	for _, m := range in {
		if m.Content != domain.CompactionPrompt {
			n += len(m.Content)
		}
	}
	return n
}

func (m *windowModel) next(in []*llm.Message) (turn, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.inputs = append(m.inputs, in)
	if size(in) > m.window {
		return turn{}, overflow()
	}
	q := &m.replies
	if isSummary(in) && m.summarize != nil {
		m.summaried++
		t := m.summarize(m.summaried, in)
		return t, t.err
	}
	if isSummary(in) {
		q = &m.summaries
		if len(*q) == 0 {
			return turn{text: "<analysis>a</analysis><summary>goal: big task</summary>", stop: "stop"}, nil
		}
	} else if m.fail != nil {
		return turn{}, m.fail
	}
	if len(*q) == 0 {
		return turn{text: "done", stop: "stop"}, nil
	}
	t := (*q)[0]
	*q = (*q)[1:]
	if t.hook != nil {
		t.hook()
	}
	return t, t.err
}

func (m *windowModel) Generate(_ context.Context, in []*llm.Message, _ ...llm.ModelOption) (*llm.Message, error) {
	t, err := m.next(in)
	if err != nil {
		return nil, err
	}
	out := llm.AssistantMessage(t.text, t.calls)
	out.ResponseMeta = &llm.ResponseMeta{FinishReason: t.stop}
	return out, nil
}

func (m *windowModel) Stream(ctx context.Context, in []*llm.Message, opts ...llm.ModelOption) (*llm.StreamReader[*llm.Message], error) {
	out, err := m.Generate(ctx, in, opts...)
	if err != nil {
		return nil, err
	}
	return llm.StreamReaderFromArray([]*llm.Message{out}), nil
}

func (m *windowModel) WithTools([]*llm.ToolInfo) (llm.ToolCallingChatModel, error) {
	return m, nil
}

func (m *windowModel) requests() [][]*llm.Message {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([][]*llm.Message(nil), m.inputs...)
}

// summaryRequests are the summary requests m was sent, in order.
func (m *windowModel) summaryRequests() [][]*llm.Message {
	var out [][]*llm.Message
	for _, in := range m.requests() {
		if isSummary(in) {
			out = append(out, in)
		}
	}
	return out
}

// windowed binds m as the model context would: every call of either
// purpose recorded in purposes, a failure other than a CallError retried
// on next (m when nil), a CallError ending the call.
func windowed(h *harness, m, next *windowModel, purposes *[]string) {
	if next == nil {
		next = m
	}
	h.ports = func(p *app.Ports) {
		p.Models = binderFunc(func(_ context.Context, s modelapp.CallSpec) (modelapp.Bound, error) {
			*purposes = append(*purposes, s.Purpose)
			retries := 0
			again := func(_ context.Context, _ *llm.Message, err error) bool {
				var ce *modelapp.CallError
				if errors.As(err, &ce) || retries >= 4 {
					return false
				}
				retries++
				return true
			}
			move := func(context.Context, uint, error) (llm.BaseChatModel, error) {
				return next, nil
			}
			return modelapp.Bound{Model: m, Failover: &modelapp.ModelFailover{
				ShouldFailover: again, Next: move}}, nil
		})
	}
}

// seedPath replaces the harness's history with nodes of the given
// "role:text" pairs, assistants of an earlier run; "a:+c1+c2" is an
// assistant calling c1 and c2, "t:c1:text" the result of c1.
func seedPath(h *harness, spec ...string) {
	h.mem = newMemOf(h.t, h.mem.d.DB.Engine())
	var ns []msg.Node
	for i, s := range spec {
		role, text, _ := strings.Cut(s, ":")
		id := kernel.NodeID(fmt.Sprint("s", i))
		switch role {
		case "u":
			ns = append(ns, msg.Node{ID: id, Meta: msg.NodeMeta{Kind: wire.RoleUser}, Msg: llm.UserMessage(text)})
		case "a":
			var calls []llm.ToolCall
			if rest, ok := strings.CutPrefix(text, "+"); ok {
				for _, c := range strings.Split(rest, "+") {
					calls = append(calls, call(c, "bulk", `{}`))
				}
				text = ""
			}
			ns = append(ns, msg.Node{ID: id, Meta: msg.NodeMeta{Kind: wire.RoleAssistant, Origin: wire.Origin{Run: "r0"}},
				Msg: llm.AssistantMessage(text, calls)})
		case "t":
			c, body, _ := strings.Cut(text, ":")
			ns = append(ns, msg.Node{ID: id, Msg: llm.ToolMessage(body, c, llm.WithToolName("bulk"))})
		}
	}
	h.mem.Seed(ns...)
}

// steps is the compaction trace of the stream: start, the context start
// it marked, done; with tool results and texts between.
func steps(h *harness) string {
	var out []string
	for _, c := range h.mem.Chunks() {
		e := c.Event
		switch {
		case e.Type == runevent.StepStarted && e.StepName == app.ContextCompaction:
			out = append(out, "start")
		case e.Type == runevent.StepFinished && e.StepName == app.ContextCompaction:
			out = append(out, "done")
		case e.Type == runevent.ActivitySnapshot:
			out = append(out, "start@"+string(e.Value))
		case e.Type == runevent.ToolCallResult:
			out = append(out, "result")
		case e.Type == runevent.TextMessageStart:
			out = append(out, "text")
		}
	}
	return strings.Join(out, " ")
}

// contents are the texts of in, the system message and the compaction
// prompt left out.
func contents(in []*llm.Message) []string {
	var out []string
	for _, m := range in {
		if m.Role != llm.System && m.Content != domain.CompactionPrompt {
			out = append(out, m.Content)
		}
	}
	return out
}

// short is a request as role:text tokens, each text cut to 40 bytes.
func short(in []*llm.Message) []string {
	out := render(in)
	for i, s := range out {
		if len(s) > 40 {
			out[i] = s[:40] + "…"
		}
	}
	return out
}

func hasContent(in []*llm.Message, sub string) bool {
	for _, m := range in {
		if strings.Contains(m.Content, sub) {
			return true
		}
	}
	return false
}
