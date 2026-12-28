package loop

import (
	"maps"
	"time"

	"github.com/mochyai/mochy/internal/llm"
	"github.com/mochyai/mochy/internal/msg"
	"github.com/mochyai/mochy/internal/runevent"
)

// thinkTimer is how long the open round has thought (main #163). It is
// measured once, as the model's frames arrive, so the live stream, history
// and any replay read the same value. A thought runs from its first
// reasoning frame to the first frame of anything else (text, a call, a
// generated part); one that resumes adds to the same total. An untimed
// round (a reply cut into frames after the fact) records nothing.
type thinkTimer struct {
	since   time.Time
	totalMs int64
	untimed bool
}

// untimed takes the simulated-stream mark off frame c. The frame's own
// Extra is not modified; a marked frame is returned as a copy without it.
func (a *attempt) untimed(c *llm.Message) *llm.Message {
	if _, ok := c.Extra[msg.UntimedStreamKey]; !ok {
		return c
	}
	a.stream.think.untimed = true
	out := *c
	out.Extra = maps.Clone(c.Extra)
	delete(out.Extra, msg.UntimedStreamKey)
	return &out
}

// tickThinking advances the timer for frame c and returns the round's
// total when c ends a thought, 0 otherwise. Caller holds mu.
func (a *attempt) tickThinking(c *llm.Message) int64 {
	t := &a.stream.think
	if t.untimed {
		return 0
	}
	if c.ReasoningContent != "" && t.since.IsZero() {
		t.since = a.d.clock.Now()
	}
	if replyText(c) == "" && len(c.ToolCalls) == 0 && len(c.AssistantGenMultiContent) == 0 {
		return 0
	}
	return a.endThinking()
}

// endThinking ends the open thought and returns the round's total, 0 when
// no thought was open. Caller holds mu.
func (a *attempt) endThinking() int64 {
	t := &a.stream.think
	if t.since.IsZero() {
		return 0
	}
	t.totalMs += a.d.clock.Now().Sub(t.since).Milliseconds()
	t.since = time.Time{}
	return t.totalMs
}

// emitThinking sends reasoning_duration for the thought that just ended,
// after its REASONING_END; a thought with no measurable time sends none.
// Caller holds mu.
func (a *attempt) emitThinking(id string, ms int64) {
	if ms <= 0 {
		return
	}
	ev, err := runevent.NewCustom(runevent.ReasoningDurationName, runevent.ReasoningDuration{MessageID: id, DurationMS: ms})
	if err != nil {
		a.d.log.Warn("reasoning_duration not encodable; not sent", "run", a.spec.Run, "err", err)
		return
	}
	a.emit(ev)
}
