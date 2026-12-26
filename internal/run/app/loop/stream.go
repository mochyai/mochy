package loop

import (
	"context"

	"github.com/cloudwego/eino/schema"

	"github.com/mochyai/mochy/internal/msg/wire"
	domain "github.com/mochyai/mochy/internal/run/domain/loop"
	"github.com/mochyai/mochy/internal/runevent"
)

// streamState is what the open round has shown so far: whether text and
// reasoning are open, the reasoning text, the announced id of each started
// call, in start order and by stream index, and how long it has thought.
type streamState struct {
	text, reasoning bool
	thought         string
	calls           []string
	started         map[int]string
	think           thinkTimer
	timing          wire.ContentTiming
}

// holdThought ends the open thought as a try starts, so the wait for the
// next try is not counted in the time an earlier try thought.
func (a *attempt) holdThought() {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.endThinking()
}

// restartRound commits the replaced attempt for display before the new
// try's output opens a new message. Nothing shown, nothing archived.
func (a *attempt) restartRound(ctx context.Context) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.round == nil || len(a.got) == 0 {
		return nil
	}
	m := a.shown()
	if m != nil && !empty(m) {
		if err := a.archive(ctx, a.round.SealPartial(shapeOf(m), domain.StopFailed), m); err != nil {
			return err
		}
	} else {
		a.emit(runevent.RoundReset(a.view.Committed + 1))
	}
	a.openRound()
	return nil
}

// openRound starts the next round under a new node and opens it on the
// stream. Caller holds mu.
func (a *attempt) openRound() {
	a.round = domain.Open(a.d.newNode())
	a.stream, a.partial, a.got = streamState{}, "", nil
	a.cursor = a.d.w.OpenRound(a.ref, a.view.Committed+1, a.lastRound)
}

func (a *attempt) messageID() string { return string(a.round.Node()) }

func (a *attempt) reasoningID() string { return a.messageID() + ":reasoning" }

// chunk shows frame c and returns it as the round keeps it.
func (a *attempt) chunk(c *schema.Message) *schema.Message {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.round != nil && c != nil {
		c = a.untimed(c)
		a.got = append(a.got, c)
		a.show(c)
	}
	return c
}

func indexOf(i int, tc schema.ToolCall) int {
	if tc.Index != nil {
		return *tc.Index
	}
	return i
}

// show emits the events of chunk c. Reasoning closes before text, a call
// or a generated part starts; the thought's time follows the chunk's
// events. Caller holds mu.
func (a *attempt) show(c *schema.Message) {
	s, id := &a.stream, a.messageID()
	thought := a.tickThinking(c)
	defer a.emitThinking(id, thought)
	if c.ReasoningContent != "" {
		if !s.reasoning {
			s.reasoning = true
			a.emit(runevent.NewReasoningStart(id), runevent.NewReasoningMessageStart(a.reasoningID()))
		}
		s.thought += c.ReasoningContent
		a.emit(runevent.NewReasoningMessageContent(a.reasoningID(), c.ReasoningContent))
	}
	if text := replyText(c); text != "" {
		a.closeReasoning()
		if !s.text {
			s.text = true
			a.emit(runevent.NewTextMessageStart(id))
		}
		a.partial += text
		a.emit(runevent.NewTextMessageContent(id, text))
	}
	for i, tc := range c.ToolCalls {
		idx := indexOf(i, tc)
		call, ok := s.started[idx]
		if !ok {
			a.closeReasoning()
			if s.started == nil {
				s.started = map[int]string{}
			}
			call = a.round.Announce(idx, tc.ID)
			s.started[idx] = call
			s.calls = append(s.calls, call)
			a.emit(runevent.NewToolCallStart(call, tc.Function.Name, id))
		}
		if tc.Function.Arguments != "" {
			a.emit(runevent.NewToolCallArgs(call, tc.Function.Arguments))
		}
	}
	if len(c.AssistantGenMultiContent) > 0 {
		a.closeReasoning()
	}
}

// closeReasoning ends the open reasoning. Caller holds mu.
func (a *attempt) closeReasoning() {
	if a.stream.reasoning {
		a.stream.reasoning = false
		a.emit(runevent.NewReasoningMessageEnd(a.reasoningID()), runevent.NewReasoningEnd(a.messageID()))
	}
}

// closeStream ends what the open round opened on the stream: reasoning,
// then every call, then the text, which stays open through the round's
// calls. Caller holds mu.
func (a *attempt) closeStream() {
	a.closeReasoning()
	for _, call := range a.stream.calls {
		a.emit(runevent.NewToolCallEnd(call))
	}
	if a.stream.text {
		a.emit(runevent.NewTextMessageEnd(a.messageID()))
	}
	a.stream = streamState{}
}

// replyText is a chunk's text: Content, or its text parts when Content is
// empty, so text a provider sends both ways is shown once (chat row 48).
func replyText(c *schema.Message) string {
	if c.Content != "" {
		return c.Content
	}
	return partText(c)
}
