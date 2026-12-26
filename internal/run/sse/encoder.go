package sse

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"iter"
	"slices"

	execapp "github.com/mochyai/mochy/internal/execution/app"
	execdomain "github.com/mochyai/mochy/internal/execution/domain"
	"github.com/mochyai/mochy/internal/httpkit"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/run/agui"
	ldomain "github.com/mochyai/mochy/internal/run/domain/loop"
	"github.com/mochyai/mochy/internal/runevent"
)

// Native stream CUSTOM event names emitted by run/sse.
const (
	ReplayEndName    = "replay_end"
	RoundDiscardName = "round_discard"
	StreamResetName  = "stream_reset"
	toolProgressName = "tool_progress"
	toolOutputName   = "tool_output"
)

// errUndecodable: a stored chunk does not decode; stream ends with RUN_ERROR.
var errUndecodable = errors.New("run/sse: undecodable chunk")

// errRestarted: Follow restarted from zero because the cursor turned invalid mid-stream.
var errRestarted = errors.New("run/sse: cursor invalidated")

// maxCoalesceBytes caps the Profile 3 per-batch frame coalescing buffer so
// bursty replay and live batches merge into fewer flushes without holding an
// unbounded buffer or delaying frames indefinitely.
const maxCoalesceBytes = 16 << 10

type emitFn func(id string, ev any) error

type heldEvent struct {
	id string
	ev runevent.Event
}

type progCall struct {
	name string
	call string
}

type encoder struct {
	write  emitFn
	frame  func([]byte) error
	buf    []byte
	silent bool
	// more is set while the chunk at hand has a successor Follow yields
	// without waiting (FollowItem.More): only then may a frame wait for it.
	more        bool
	sign        func(key string) (string, error)
	prog        *progress
	pendingProg []progCall

	asked  []runevent.AskUserQuestion
	called bool
	held   *heldEvent

	seen      bool
	gen       int64
	round     int // round of the most recent data chunk
	msg       string
	reasoning string
	text      bool
	calls     []string

	// p3 streams track what is open (see opens); restated is set once the
	// first shown event has restated it. remnant is set when the client asked
	// for ?profile=3&remnant=1 and handles mochy.round_remnant directly.
	p3       bool
	remnant  bool
	opened   opens
	restated bool
}

func (h *handler) streamRun(
	ctx context.Context,
	out *writer,
	p kernel.Principal,
	execID kernel.ExecID,
	meta startedMeta,
	plan Plan,
	remnant bool,
	follow func(context.Context, kernel.Cursor) iter.Seq2[execapp.FollowItem, error],
) (retErr error) {
	e := &encoder{
		write:   out.event,
		frame:   out.Frame,
		prog:    newProgress(ctx, h.exec, p, execID, out.event, h.log),
		p3:      out.profile == profile3,
		remnant: out.profile == profile3 && remnant,
	}
	if e.p3 {
		e.write = e.appendFrame3
	}
	defer func() {
		if ferr := e.flushBuf(); ferr != nil {
			if errors.Is(ferr, httpkit.ErrWrite) {
				retErr = ferr
			} else if retErr == nil {
				retErr = ferr
			} else {
				h.log.WarnContext(ctx, "run/sse: flush coalesced frames on exit", "exec", execID, "err", ferr)
			}
		}
		e.prog.stop()
	}()
	if h.files != nil {
		e.sign = func(key string) (string, error) {
			s, err := h.files.Sign(ctx, p.Owner, key)
			if err != nil && ctx.Err() == nil {
				h.log.WarnContext(ctx, "run/sse: blob not signed; its image is left out", "exec", execID, "err", err)
			}
			return s.URL, err
		}
	}
	pending := plan.Resumed
	marker := func(seq int64) error {
		if !pending || seq < plan.LiveSeq {
			return nil
		}
		pending = false
		if err := e.flush(true); err != nil {
			return err
		}
		if err := e.flushBuf(); err != nil {
			return err
		}
		return out.event("", runevent.Event{Type: runevent.Custom, Name: ReplayEndName})
	}
	if err := marker(plan.ShowFrom - 1); err != nil {
		return err
	}
	for it, err := range follow(ctx, plan.Cursor) {
		if err != nil {
			return err
		}
		if it.Chunk == nil {
			return errRestarted
		}
		c := *it.Chunk
		if e.seen && c.Kind == execdomain.ChunkGenStart && c.Gen > e.gen && c.Seq < plan.ShowFrom {
			return errRestarted
		}
		e.silent, e.more = c.Seq < plan.ShowFrom, it.More
		id := FormatCursor(kernel.Cursor{Gen: c.Gen, Offset: c.Seq})
		if c.Kind == execdomain.ChunkSeal {
			e.pendingProg = nil
			if err := e.flush(c.Outcome.Status == execdomain.Completed); err != nil {
				return err
			}
			if err := marker(c.Seq); err != nil {
				return err
			}
			if err := e.flushBuf(); err != nil {
				return err
			}
			e.prog.stop()
			if err := e.closeAll(); err != nil {
				return err
			}
			if err := e.flushBuf(); err != nil {
				return err
			}
			return out.terminal(id, c.Outcome, meta.Thread, meta.Run)
		}
		if err := e.chunk(c, id); errors.Is(err, errUndecodable) {
			return e.undecodable(out, err)
		} else if err != nil {
			return err
		}
		if !e.silent || (c.Seq >= plan.ShowFrom-1 && !e.more) {
			if err := e.flushProg(); err != nil {
				return err
			}
		}
		if !e.silent {
			if err := marker(c.Seq); err != nil {
				return err
			}
		}
		if !it.MoreInBatch {
			if err := e.flushBuf(); err != nil {
				return err
			}
		}
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return errNoSeal
}

func (e *encoder) chunk(c execdomain.Chunk, id string) error {
	if c.Kind == execdomain.ChunkData {
		e.round = c.Round
	}
	if e.held != nil && e.held.ev.Type == runevent.ToolCallResult && c.Kind == execdomain.ChunkData {
		return e.afterResult(c.Payload, id)
	}
	if err := e.flush(true); err != nil {
		return err
	}
	first := !e.seen
	if first {
		e.seen, e.gen = true, c.Gen
	}
	switch c.Kind {
	case execdomain.ChunkGenStart:
		restarting := !first && c.Gen > e.gen
		if c.Kept != "" {
			keptID := id
			// PreservedRound resets open message/tool state, so restart emits
			// follow-up frames only when pending questions remain.
			if restarting && len(e.asked) > 0 {
				keptID = ""
			}
			if err := e.event(runevent.PreservedRound(c.Round, string(c.Kept)), keptID); err != nil {
				return err
			}
		}
		if !restarting {
			return nil
		}
		e.gen = c.Gen
		return e.restart(id, c.Round)
	case execdomain.ChunkRound:
		e.msg = ""
	case execdomain.ChunkData:
		return e.data(c.Payload, id)
	}
	return nil
}

func (e *encoder) data(payload []byte, id string) error {
	var ev runevent.Event
	if err := json.Unmarshal(payload, &ev); err != nil {
		return fmt.Errorf("%w: payload: %w", errUndecodable, err)
	}
	return e.event(ev, id)
}

func (e *encoder) event(ev runevent.Event, id string) error {
	switch ev.Type {
	case runevent.ReasoningStart:
		e.open(ev.MessageID)
	case runevent.ReasoningMessageStart:
		e.reasoning = ev.MessageID
	case runevent.ReasoningMessageEnd, runevent.ReasoningEnd:
		e.reasoning = ""
	case runevent.TextMessageStart:
		e.open(ev.MessageID)
		e.text = true
	case runevent.TextMessageEnd:
		hold := !e.called && !e.silent
		e.text = false
		e.settle()
		if hold {
			e.held = &heldEvent{id: id, ev: ev}
			return nil
		}
	case runevent.ToolCallStart:
		e.called = true
		e.open(ev.ParentID)
		if !slices.Contains(e.calls, ev.ToolCallID) {
			e.calls = append(e.calls, ev.ToolCallID)
		}
	case runevent.ToolCallEnd:
		e.calls = slices.DeleteFunc(e.calls, func(c string) bool { return c == ev.ToolCallID })
		e.settle()
	case runevent.ToolCallResult:
		e.settleAsk(ev.ToolCallID)
		e.pendingProg = slices.DeleteFunc(e.pendingProg, func(pc progCall) bool { return pc.call == ev.ToolCallID })
		if err := e.flushBuf(); err != nil {
			return err
		}
		e.prog.settle(ev.ToolCallID)
		if slices.Contains(e.calls, ev.ToolCallID) {
			// Omit id on the synthetic close so a disconnect before the
			// TOOL_CALL_RESULT frame cannot advance the client's cursor past it.
			if err := e.out("", runevent.NewToolCallEnd(ev.ToolCallID)); err != nil {
				return err
			}
			e.calls = slices.DeleteFunc(e.calls, func(c string) bool { return c == ev.ToolCallID })
		}
		if e.p3 && e.more && !e.silent {
			// Follow holds the next chunk already; when it is the call's
			// metadata, afterResult writes the two as one frame.
			e.held = &heldEvent{id: id, ev: ev}
			return nil
		}
	case runevent.Custom:
		return e.custom(ev, id)
	}
	if err := e.out(id, ev); err != nil {
		return err
	}
	if ev.Type == runevent.ToolCallStart {
		if e.silent {
			if !slices.ContainsFunc(e.pendingProg, func(pc progCall) bool { return pc.call == ev.ToolCallID }) {
				e.pendingProg = append(e.pendingProg, progCall{name: ev.ToolName, call: ev.ToolCallID})
			}
		} else if tracksProgress(ev.ToolName) {
			if err := e.flushBuf(); err != nil {
				return err
			}
			e.prog.open(ev.ToolName, ev.ToolCallID)
		}
	}
	return nil
}

func (e *encoder) custom(ev runevent.Event, id string) error {
	ev, err := e.signCustom(ev)
	if err != nil {
		return err
	}
	switch ev.Name {
	case toolProgressName, toolOutputName:
		return nil
	case runevent.RoundResetName:
		var reset struct {
			MessageID string `json:"message_id"`
			Preserved bool   `json:"preserved"`
		}
		if err := json.Unmarshal(ev.Value, &reset); err != nil {
			return fmt.Errorf("%w: round reset: %w", errUndecodable, err)
		}
		if reset.Preserved {
			if err := e.flushBuf(); err != nil {
				return err
			}
			e.pendingProg = nil
			e.prog.reset()
			if err := e.closeOpen(); err != nil {
				return err
			}
			err := e.customOut(id, RoundDiscardName, reset)
			e.reset()
			return err
		}
		if e.msg == "" && !e.busy() {
			return nil
		}
		return e.discard(id)
	case runevent.RoundRemnantName:
		return e.roundRemnant(ev.Value, id)
	case runevent.InboxDeliveredName:
		var v runevent.InboxEntry
		if err := json.Unmarshal(ev.Value, &v); err != nil {
			return fmt.Errorf("%w: %s: %w", errUndecodable, ev.Name, err)
		}
		return e.customOut(id, ev.Name, e.signInboxEntry(v))
	case runevent.InboxWithdrawnName:
		var vs []runevent.InboxEntry
		if err := json.Unmarshal(ev.Value, &vs); err != nil {
			return fmt.Errorf("%w: %s: %w", errUndecodable, ev.Name, err)
		}
		out := make([]runevent.InboxEntry, len(vs))
		for i, v := range vs {
			out[i] = e.signInboxEntry(v)
		}
		return e.customOut(id, ev.Name, out)
	case runevent.MessageUsageName:
		var v runevent.MessageUsage
		if err := json.Unmarshal(ev.Value, &v); err != nil {
			return fmt.Errorf("%w: %s: %w", errUndecodable, ev.Name, err)
		}
		return e.customOut(id, ev.Name, v)
	case runevent.AskUserQuestionName:
		var v runevent.AskUserQuestion
		if err := json.Unmarshal(ev.Value, &v); err != nil {
			return fmt.Errorf("%w: %s: %w", errUndecodable, ev.Name, err)
		}
		e.settleAsk(v.ToolCallID)
		if v.Status == runevent.QuestionPending {
			e.asked = append(e.asked, v)
		}
	}
	return e.out(id, ev)
}

func (e *encoder) open(msgID string) {
	if e.msg == "" {
		e.msg = msgID
	}
}

func (e *encoder) settle() {
	if !e.text && e.reasoning == "" && len(e.calls) == 0 {
		e.msg, e.called = "", false
	}
}

func (e *encoder) busy() bool {
	return e.text || e.reasoning != "" || len(e.calls) > 0
}

func (e *encoder) settleAsk(call string) {
	e.asked = slices.DeleteFunc(e.asked, func(q runevent.AskUserQuestion) bool { return q.ToolCallID == call })
}

func (e *encoder) restart(id string, round int) error {
	if err := e.flushBuf(); err != nil {
		return err
	}
	// A later round proves the previous one committed, even if its END
	// did not reach the log. Profile 2 keeps its frozen replay.
	if e.p3 && round > e.round {
		e.prog.reset()
		if err := e.closeOpen(); err != nil {
			return err
		}
	} else if e.msg != "" || e.busy() {
		discardID := id
		if len(e.asked) > 0 {
			discardID = ""
		}
		if err := e.discard(discardID); err != nil {
			return err
		}
	}
	e.reset()
	for i, q := range e.asked {
		q.ExpiresInMS, q.TimeoutMS = nil, 0
		evID := ""
		if i == len(e.asked)-1 {
			evID = id
		}
		if err := e.customOut(evID, runevent.AskUserQuestionName, q); err != nil {
			return err
		}
	}
	return nil
}

func (e *encoder) discard(id string) error {
	if err := e.flushBuf(); err != nil {
		return err
	}
	e.pendingProg = nil
	e.prog.reset()
	if err := e.closeOpen(); err != nil {
		return err
	}
	err := e.customOut(id, RoundDiscardName, map[string]string{"message_id": e.msg})
	e.reset()
	return err
}

func (e *encoder) reset() {
	e.msg, e.reasoning, e.text, e.calls, e.called = "", "", false, nil, false
	e.pendingProg = nil
	e.prog.reset()
}

func (e *encoder) flushProg() error {
	if len(e.pendingProg) == 0 {
		return nil
	}
	pending := e.pendingProg
	e.pendingProg = nil
	var tracked []progCall
	for _, pc := range pending {
		if tracksProgress(pc.name) {
			tracked = append(tracked, pc)
		}
	}
	if len(tracked) == 0 {
		return nil
	}
	if e.p3 && !e.restated {
		if err := e.restate(); err != nil {
			return err
		}
	}
	if err := e.flushBuf(); err != nil {
		return err
	}
	for _, pc := range tracked {
		e.prog.open(pc.name, pc.call)
	}
	return nil
}

func (e *encoder) flush(goesOn bool) error {
	h := e.held
	if h == nil {
		return nil
	}
	e.held = nil
	if !goesOn && h.ev.Type == runevent.TextMessageEnd {
		h.id = ""
	}
	return e.out(h.id, h.ev)
}

// afterResult takes the data chunk after a held TOOL_CALL_RESULT. When it
// is that call's tool_result_metadata, the two go out as one frame under
// the metadata's id; anything else lets the result out first, under its
// own id, and goes its usual way. The held result is matched with the next
// chunk only: a new gen or round comes as a control chunk, which lets the
// result out before it.
func (e *encoder) afterResult(payload []byte, id string) error {
	var ev runevent.Event
	err := json.Unmarshal(payload, &ev)
	if err == nil && metadataOf(e.held.ev, ev) {
		if f, ok := e.merged(ev); ok {
			r := e.held.ev
			e.held = nil
			return e.outAs(id, r, f)
		}
	}
	if ferr := e.flush(true); ferr != nil {
		return ferr
	}
	if err != nil {
		return fmt.Errorf("%w: payload: %w", errUndecodable, err)
	}
	return e.event(ev, id)
}

// merged is the frame of the held result with m, its call's metadata, its
// images signed. ok is false when m's value makes none; m then goes its
// usual way, which reports a value that does not sign.
func (e *encoder) merged(m runevent.Event) (f agui.ToolCallResult, ok bool) {
	signed, err := e.signCustom(m)
	if err != nil {
		return f, false
	}
	f, err = result3(e.held.ev, signed.Value)
	return f, err == nil
}

// metadataOf reports whether m is the tool_result_metadata of result r's
// call.
func metadataOf(r, m runevent.Event) bool {
	if m.Type != runevent.Custom || m.Name != runevent.ToolResultMetadataName {
		return false
	}
	var v struct {
		ToolCallID string `json:"tool_call_id"`
	}
	return json.Unmarshal(m.Value, &v) == nil && v.ToolCallID == r.ToolCallID
}

// closeAll closes what is open before the stream ends. Profile 3 closes
// everything its stream opened (see opens); profile 2 closes, in its fixed
// order, what the encoder follows.
func (e *encoder) closeAll() error {
	if e.p3 {
		e.reset()
		return e.closeOpen()
	}
	var evs []runevent.Event
	if e.reasoning != "" {
		evs = append(evs, runevent.NewReasoningMessageEnd(e.reasoning), runevent.NewReasoningEnd(e.msg))
	}
	calls := slices.Clone(e.calls)
	slices.Sort(calls)
	for _, c := range calls {
		evs = append(evs, runevent.NewToolCallEnd(c))
	}
	if e.text {
		evs = append(evs, runevent.NewTextMessageEnd(e.msg))
	}
	e.reset()
	for _, ev := range evs {
		if err := e.out("", ev); err != nil {
			return err
		}
	}
	return nil
}

func (e *encoder) undecodable(out *writer, err error) error {
	e.silent = false
	if ferr := e.flushBuf(); ferr != nil {
		return ferr
	}
	e.prog.stop()
	if cerr := e.closeAll(); cerr != nil {
		return cerr
	}
	if ferr := e.flushBuf(); ferr != nil {
		return ferr
	}
	return out.event("", runevent.NewRunError(runevent.FailureInternal, ldomain.FailureText(runevent.FailureInternal, "", err.Error())))
}

func (e *encoder) appendFrame3(id string, ev any) error {
	f, err := appendEvent3(nil, id, ev)
	if err != nil {
		return err
	}
	if len(f) >= maxCoalesceBytes {
		if err := e.flushBuf(); err != nil {
			return err
		}
		return e.frame(f)
	}
	if len(e.buf) > 0 && len(e.buf)+len(f) > maxCoalesceBytes {
		if err := e.flushBuf(); err != nil {
			return err
		}
	}
	if e.buf == nil {
		e.buf = make([]byte, 0, maxCoalesceBytes)
	}
	e.buf = append(e.buf, f...)
	return nil
}

func (e *encoder) flushBuf() error {
	if len(e.buf) == 0 {
		return nil
	}
	err := e.frame(e.buf)
	e.buf = e.buf[:0]
	return err
}

func (e *encoder) restate() error {
	if !e.p3 || e.restated {
		return nil
	}
	e.restated = true
	for _, s := range e.opened {
		if err := e.write("", s); err != nil {
			return err
		}
	}
	return nil
}

func (e *encoder) customOut(id, name string, v any) error {
	ev, err := runevent.NewCustom(name, v)
	if err != nil {
		return err
	}
	return e.out(id, ev)
}

// out writes ev as its own frame (see outAs).
func (e *encoder) out(id string, ev runevent.Event) error {
	return e.outAs(id, ev, ev)
}

// outAs is the encoder's one exit: it writes frame f unless the stream
// still replays silently, and keeps ev, the stored event f shows, for what
// is open. f is ev itself but for a merged result, which shows the held
// result. A profile 3 stream restates what is open before its first shown
// event.
func (e *encoder) outAs(id string, ev runevent.Event, f any) error {
	if e.p3 && !e.silent && !e.restated {
		if err := e.restate(); err != nil {
			return err
		}
	}
	if e.p3 {
		e.opened.observe(ev)
	}
	if e.silent {
		return nil
	}
	return e.write(id, f)
}

// closeOpen closes, in a profile 3 stream, what is still open.
func (e *encoder) closeOpen() error {
	if !e.p3 {
		return nil
	}
	for _, end := range e.opened.ends() {
		if err := e.out("", end); err != nil {
			return err
		}
	}
	return nil
}
