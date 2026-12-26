package loop

import (
	"context"
	"errors"
	"fmt"

	"github.com/cloudwego/eino/schema"

	execdomain "github.com/mochyai/mochy/internal/execution/domain"
	modelapp "github.com/mochyai/mochy/internal/model/app"
	modeldomain "github.com/mochyai/mochy/internal/model/domain"
	"github.com/mochyai/mochy/internal/msg"
	"github.com/mochyai/mochy/internal/msg/wire"
	domain "github.com/mochyai/mochy/internal/run/domain/loop"
	"github.com/mochyai/mochy/internal/runevent"
)

// errBadOutput: the model's response cannot be committed as a round.
var errBadOutput = errors.New("loop: model output not committable")

// imageDeliveryAttempts bounds in-memory retries of storeMedia and CommitRound
// after upstream already returned generated images, so transient storage blips
// recover without re-running the paid attempt.
const imageDeliveryAttempts = 3

// imageDeliveryError wraps a delivery failure after upstream already returned
// generated images; Drive settles it via failRound rather than returning an
// error to work to re-run the paid attempt.
type imageDeliveryError struct{ err error }

func (e *imageDeliveryError) Error() string { return e.err.Error() }
func (e *imageDeliveryError) Unwrap() error { return e.err }

func hasOutputImages(m *schema.Message) bool {
	if m == nil {
		return false
	}
	for _, p := range m.AssistantGenMultiContent {
		if p.Image != nil {
			return true
		}
	}
	return false
}

func shapeOf(m *schema.Message) domain.RoundShape {
	var s domain.RoundShape
	s.Stop = domain.StopEndTurn
	if rm := m.ResponseMeta; rm != nil {
		s.Finish = rm.FinishReason
		s.Stop = domain.FinishStop(rm.FinishReason)
	}
	// A named call is complete: its arguments, as sent, are the tool's to
	// judge, so arguments that do not parse are the tool's error result
	// and the run goes on (old persistRound committed calls as sent).
	for i, c := range m.ToolCalls {
		s.Calls = append(s.Calls, domain.CallShape{Index: indexOf(i, c), WireID: c.ID, Name: c.Function.Name, Complete: c.Function.Name != ""})
	}
	return s
}

// usageOf is the round's usage as model reported it (merged over the
// stream's frames), including generated image count; nil when the upstream
// reported neither token usage nor generated images.
func usageOf(m *schema.Message) *wire.TokenUsage {
	meta := modelapp.ImageReplyOf(m)
	if (m.ResponseMeta == nil || m.ResponseMeta.Usage == nil) && meta.GeneratedImages == 0 {
		return nil
	}
	var out wire.TokenUsage
	if m.ResponseMeta != nil && m.ResponseMeta.Usage != nil {
		u := m.ResponseMeta.Usage
		out = wire.TokenUsage{Input: int64(u.PromptTokens), CacheRead: int64(u.PromptTokenDetails.CachedTokens),
			CacheWrite: int64(u.PromptTokenDetails.CacheWriteTokens), Output: int64(u.CompletionTokens),
			Reasoning: int64(u.CompletionTokensDetails.ReasoningTokens), Total: int64(u.TotalTokens)}
	}
	out.GeneratedImages = meta.GeneratedImages
	return &out
}

// finishOf is the finish reason model reported, "" when it gave none.
func finishOf(m *schema.Message) string {
	if m.ResponseMeta == nil {
		return ""
	}
	return m.ResponseMeta.FinishReason
}

func sealUsage(u *wire.TokenUsage) domain.TokenUsage {
	if u == nil {
		return domain.TokenUsage{}
	}
	return domain.TokenUsage{Prompt: int(u.Input), Completion: int(u.Output)}
}

// rekey puts the calls under their normalised ids; each keeps the stream
// index the provider gave it. It returns a copy; m is eino's.
func rekey(m *schema.Message, f domain.RoundFacts) *schema.Message {
	c := *m
	c.ToolCalls = nil
	for i, tc := range m.ToolCalls {
		tc.ID = f.Calls[i].WireID
		c.ToolCalls = append(c.ToolCalls, tc)
	}
	c.ResponseMeta = nil
	return &c
}

// trim is rekey that also stores a named call with no arguments as {}, its
// canonical form: a stream may turn {} into "", and a protocol that omits
// an empty arguments field would then send a call with none.
func trim(m *schema.Message, f domain.RoundFacts) *schema.Message {
	c := rekey(m, f)
	for i := range c.ToolCalls {
		if fn := &c.ToolCalls[i].Function; fn.Name != "" && fn.Arguments == "" {
			fn.Arguments = "{}"
		}
	}
	return c
}

// empty reports a response with nothing in it, which is never committed
// (code:chat#84); a response with calls only is not empty.
func empty(m *schema.Message) bool {
	return m.Content == "" && m.ReasoningContent == "" && len(m.AssistantGenMultiContent) == 0 && len(m.ToolCalls) == 0
}

// roundCommitKind describes how commitRound concluded the round.
type roundCommitKind int

const (
	commitContinue roundCommitKind = iota
	commitCut
	commitSalvagedRebind
)

// roundCommit is the structured result of commitRound.
type roundCommit struct {
	out  *schema.Message
	fb   *modelapp.Fallback
	kind roundCommitKind
}

// commitRound is the round barrier: nothing of the round is dispatched,
// and the model never sees it again, until CommitRound has returned. An
// empty response ends the turn uncommitted; cut short by its finish reason
// it also ends the round with commitCut, and the boundary fails the run
// (code:chat persistRound judges the finish reason first). A length-truncated
// round with a salvaged complete tool prefix commits the split and signals
// commitSalvagedRebind so the caller releases and re-binds on NextRoute after
// executing Keep; any other round cut short commits incomplete and returns
// commitCut, so none of its calls is dispatched.
func (a *attempt) commitRound(ctx context.Context, m *schema.Message,
	takeSalvage func() *modelapp.Salvage, takeRouteClear func() *modeldomain.RouteState) (roundCommit, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if empty(m) {
		a.closeStream()
		a.round, a.partial, a.got, a.emptyTurn = nil, "", nil, true
		if stop := domain.FinishStop(finishOf(m)); stop == domain.StopLength || stop == domain.StopFiltered {
			a.lastStop, a.lastFinish = stop, finishOf(m)
			return roundCommit{out: m, kind: commitCut}, nil
		}
		return roundCommit{out: m, kind: commitContinue}, nil
	}
	if ctx.Err() != nil {
		return roundCommit{}, context.Cause(ctx)
	}
	if domain.FinishStop(finishOf(m)) == domain.StopLength && takeSalvage != nil {
		if sv := takeSalvage(); sv != nil {
			out, fb, err := a.commitSalvagedLocked(ctx, sv, m)
			if err != nil {
				return roundCommit{fb: fb}, err
			}
			return roundCommit{out: out, fb: fb, kind: commitSalvagedRebind}, nil
		}
	}
	usage := usageOf(m)
	f, err := a.round.Seal(shapeOf(m), sealUsage(usage))
	if err != nil {
		return roundCommit{}, fmt.Errorf("%w: %w", errBadOutput, err)
	}
	var nextRoute *modeldomain.RouteState
	if takeRouteClear != nil {
		nextRoute = takeRouteClear()
	}
	// A round that only thought ends its thought here; its time follows
	// the round's message_usage and closed streams.
	id, thought := f.Node, a.endThinking()
	out, err := a.commitMessageRoute(ctx, f, m, usage, nextRoute)
	if err != nil {
		return roundCommit{}, err
	}
	a.emitThinking(string(id), thought)
	a.lastStop, a.lastFinish = f.Stop, f.Finish
	if f.Incomplete {
		return roundCommit{out: out, kind: commitCut}, nil
	}
	return roundCommit{out: out, kind: commitContinue}, nil
}

// commitMessage commits m as the round's assistant node, its usage, finish
// reason and thinking time on the node; its images are stored first and
// shown as image_content. For paid image replies, storeMedia and CommitRound
// retry finitely in-memory and settle as imageDeliveryError on persistent
// failure so work never re-runs the paid upstream call. Caller holds mu.
func (a *attempt) commitMessage(ctx context.Context, f domain.RoundFacts, m *schema.Message, usage *wire.TokenUsage) (*schema.Message, error) {
	return a.commitMessageRoute(ctx, f, m, usage, nil)
}

func (a *attempt) commitMessageRoute(ctx context.Context, f domain.RoundFacts, m *schema.Message, usage *wire.TokenUsage,
	nextRoute *modeldomain.RouteState) (*schema.Message, error) {
	out := trim(m, f)
	paid := a.outputsImage() || hasOutputImages(m)
	if !paid {
		n, err := a.nodeOf(ctx, f, m, out, usage)
		if err != nil {
			return nil, err
		}
		return out, a.commit(ctx, f, n, out, nextRoute)
	}
	n, err := a.nodeOfWithRetry(ctx, f, m, out, usage)
	if err != nil {
		return nil, a.deliveryErr(ctx, err)
	}
	if err := a.commitWithRetry(ctx, f, n, out, nextRoute); err != nil {
		return nil, a.deliveryErr(ctx, err)
	}
	return out, nil
}

func (a *attempt) deliveryErr(ctx context.Context, err error) error {
	if err == nil || errors.Is(err, ErrFenced) || errors.Is(err, ErrBranchDeleted) ||
		errors.Is(err, execdomain.ErrStopped) || ctx.Err() != nil {
		return err
	}
	// Clear open round state so failRound does not re-run the same failing storeMedia.
	a.round, a.partial, a.got = nil, "", nil
	return &imageDeliveryError{err: err}
}

func (a *attempt) nodeOfWithRetry(ctx context.Context, f domain.RoundFacts, m, out *schema.Message, usage *wire.TokenUsage) (wire.Node, error) {
	oneBody(out)
	var err error
	for range imageDeliveryAttempts {
		if ctx.Err() != nil {
			return wire.Node{}, context.Cause(ctx)
		}
		if err = a.storeMedia(ctx, a.messageID(), out); err == nil {
			break
		}
	}
	if err != nil {
		return wire.Node{}, err
	}
	return a.finishNodeOf(f, m, out, usage)
}

func (a *attempt) commitWithRetry(ctx context.Context, f domain.RoundFacts, n wire.Node, shown *schema.Message,
	nextRoute *modeldomain.RouteState) error {
	var err error
	for range imageDeliveryAttempts {
		if ctx.Err() != nil {
			return context.Cause(ctx)
		}
		err = a.commit(ctx, f, n, shown, nextRoute)
		if err == nil || errors.Is(err, ErrFenced) || errors.Is(err, ErrBranchDeleted) || errors.Is(err, execdomain.ErrStopped) {
			return err
		}
	}
	return err
}

// archive commits an attempt the call replaces: what it showed is kept in
// history for the reader, with its calls as shown and never run. Its usage
// and thinking time are sent before the commit, which carries the reset
// that replaces the message on the stream. The caller opens the next round.
// Caller holds mu.
func (a *attempt) archive(ctx context.Context, f domain.RoundFacts, m *schema.Message) error {
	out := rekey(m, f)
	n, err := a.nodeOf(ctx, f, m, out, usageOf(m))
	if err != nil {
		return err
	}
	n.Superseded = true
	a.emitUsage(n)
	a.emitThinking(string(n.ID), n.ReasoningMs)
	at, no, err := a.land(ctx, f, n, nil)
	if !landed(err) {
		return err
	}
	if aerr := a.fold(at, no, n, out); aerr != nil {
		return aerr
	}
	return err
}

// nodeOf stores the images of out (m trimmed for history) and returns the
// round's assistant node: usage, finish reason, thinking time and display on
// the node. CommitRound shows its images as image_content. Caller holds mu.
func (a *attempt) nodeOf(ctx context.Context, f domain.RoundFacts, m, out *schema.Message, usage *wire.TokenUsage) (wire.Node, error) {
	oneBody(out)
	if err := a.storeMedia(ctx, a.messageID(), out); err != nil {
		return wire.Node{}, err
	}
	return a.finishNodeOf(f, m, out, usage)
}

func (a *attempt) finishNodeOf(f domain.RoundFacts, m, out *schema.Message, usage *wire.TokenUsage) (wire.Node, error) {
	a.recordImageTiming(out)
	a.endThinking()
	n, err := msg.ToWire(a.d.registry, msg.Node{ID: f.Node, Meta: msg.NodeMeta{Kind: wire.RoleAssistant,
		Origin: a.responderOrigin(out), Incomplete: f.Incomplete, Usage: usage, FinishReason: finishOf(m),
		ReasoningMs: a.stream.think.totalMs, Timing: a.stream.timing, Display: a.assistantDisplay(m)}, Msg: out})
	if err != nil {
		return wire.Node{}, fmt.Errorf("commit round: %w", err)
	}
	return n, nil
}

// recordImageTiming records substantive content timing for stored assistant
// images before CommitRound stages their image_content events atomically.
// Caller holds mu.
func (a *attempt) recordImageTiming(m *schema.Message) {
	hasStored := false
	for _, p := range m.AssistantGenMultiContent {
		if _, ok := msg.OutputBlobKey(p); ok && p.Image != nil {
			hasStored = true
			break
		}
	}
	if !hasStored {
		return
	}
	now := a.d.clock.Now().UnixMilli()
	prev := a.lastContentAt
	a.lastContentAt = now
	if a.stream.timing.Body.Start == 0 {
		a.stream.timing.Body.Start = now
		a.stream.timing.Body.Previous = prev
	}
	a.stream.timing.Body.End = now
}

// responderOrigin is the Origin of assistant node m of this attempt: the
// run, who answered (code:conversation#17) and the upstream model that
// served it (code:chat#96).
func (a *attempt) responderOrigin(m *schema.Message) wire.Origin {
	o := a.origin()
	o.Upstream = modelapp.ServedUpstream(m)
	return o
}

// origin is the Origin of this attempt's answers before a model served one.
func (a *attempt) origin() wire.Origin {
	c := a.spec.Config
	return wire.Origin{Run: a.spec.Run, Agent: c.Agent, Mode: c.Mode, Model: c.Model}
}

// commitPartial commits what the open round showed before a stop or a
// failed stream as an incomplete node under the live id: text, reasoning
// and every call it started (code:chat#85). Nothing shown, nothing
// committed. Caller holds mu.
func (a *attempt) commitPartial(ctx context.Context, stop domain.StopReason) error {
	if a.round == nil {
		return nil
	}
	m := a.shown()
	if m == nil || empty(m) {
		a.round = nil
		return nil
	}
	_, err := a.commitMessage(ctx, a.round.SealPartial(shapeOf(m), stop), m, nil)
	return err
}

// shown is what the open round showed, as one message.
func (a *attempt) shown() *schema.Message {
	if len(a.got) == 0 {
		return nil
	}
	m, err := schema.ConcatMessages(a.got)
	if err != nil {
		a.d.log.Warn("shown chunks do not concat; keeping the shown text only", "run", a.spec.Run, "err", err)
		return schema.AssistantMessage(a.partial, nil)
	}
	return m
}

// commit writes round node n, the reply shown, and folds it in. Caller
// holds mu. A round that committed under a recorded stop is folded in
// before execdomain.ErrStopped is returned.
func (a *attempt) commit(ctx context.Context, f domain.RoundFacts, n wire.Node, shown *schema.Message, nextRoute *modeldomain.RouteState) error {
	at, no, err := a.land(ctx, f, n, nextRoute)
	if !landed(err) {
		return err
	}
	a.emitUsage(n)
	a.closeStream()
	if aerr := a.fold(at, no, n, shown); aerr != nil {
		return aerr
	}
	return err
}

// land writes round node n, takes the new head and returns where n was
// committed. A round that committed under a recorded stop has landed; its
// error is execdomain.ErrStopped.
func (a *attempt) land(ctx context.Context, f domain.RoundFacts, n wire.Node, nextRoute *modeldomain.RouteState) (wire.NodeRef, int64, error) {
	res, err := a.d.w.CommitRound(ctx, a.write(), RoundWrite{Round: a.view.Committed + 1, Facts: f, Node: n, NextRoute: nextRoute})
	if err != nil {
		err = fmt.Errorf("commit round: %w", err)
	}
	if !landed(err) {
		return wire.NodeRef{}, 0, err
	}
	a.head = res.Head
	if len(res.Refs) != 1 || len(res.Nos) != 1 {
		return wire.NodeRef{}, 0, fmt.Errorf("loop: round committed %d nodes (%d nos), want 1", len(res.Refs), len(res.Nos))
	}
	return res.Refs[0], res.Nos[0], err
}

// landed reports whether the round was written: it was, unless err is a
// failure other than the stop it committed under.
func landed(err error) bool { return err == nil || errors.Is(err, execdomain.ErrStopped) }

// fold ends the open round and folds its node, committed at ref, into the
// attempt.
func (a *attempt) fold(ref wire.NodeRef, no int64, n wire.Node, shown *schema.Message) error {
	a.round, a.partial, a.got = nil, "", nil
	return a.apply(ref, no, n, shown)
}

// emitUsage sends the committed round's usage as message_usage, before the
// stream closes the round's messages. Caller holds mu.
func (a *attempt) emitUsage(n wire.Node) {
	if n.Usage == nil {
		return
	}
	ev, err := runevent.NewCustom(runevent.MessageUsageName, runevent.MessageUsage{MessageID: string(n.ID),
		Usage: runevent.Usage(*n.Usage)})
	if err != nil {
		a.d.log.Warn("message_usage not encodable; not sent", "run", a.spec.Run, "err", err)
		return
	}
	a.emit(ev)
}
