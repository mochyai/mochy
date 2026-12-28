package loop

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/llm"
	modelapp "github.com/mochyai/mochy/internal/model/app"
	"github.com/mochyai/mochy/internal/msg"
	"github.com/mochyai/mochy/internal/msg/wire"
	domain "github.com/mochyai/mochy/internal/run/domain/loop"
	"github.com/mochyai/mochy/internal/runevent"
)

// causeText is err's text without the layers around a failure: a model
// failure's own prefix (model/app CallError, the host's bind failure) and
// eino's node and graph errors, whose text adds a node path. Each layer is
// judged by the outermost value only: errors.As would jump to a deeper
// layer of the same shape and skip the text between. A plain %w wrap is
// kept; errors.Is still selects a fixed text through it.
func causeText(err error) string {
	for {
		next := strippedLayer(err)
		if next == nil {
			return err.Error()
		}
		err = next
	}
}

// strippedLayer is what err wraps when err is a layer causeText removes,
// else nil.
func strippedLayer(err error) error {
	if _, ok := err.(ModelFailure); ok {
		return errors.Unwrap(err)
	}
	if s := err.Error(); strings.HasPrefix(s, "[NodeRunError] ") || strings.HasPrefix(s, "[GraphRunError] ") {
		return errors.Unwrap(err)
	}
	return nil
}

// commitSalvaged acquires mu and commits a salvaged prefix after an
// interrupted stream. Caller emits any returned Fallback outside mu.
func (a *attempt) commitSalvaged(ctx context.Context, sv *modelapp.Salvage, fullMsg *llm.Message) (*modelapp.Fallback, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	_, fb, err := a.commitSalvagedLocked(ctx, sv, fullMsg)
	return fb, err
}

// commitSalvagedLocked atomically commits [Remnant(M2)?, Keep(M1)] plus
// sv.NextRoute and its held stream events in one fenced CutTx. Caller holds mu.
func (a *attempt) commitSalvagedLocked(ctx context.Context, sv *modelapp.Salvage, fullMsg *llm.Message) (*llm.Message, *modelapp.Fallback, error) {
	if a.round == nil || sv == nil || sv.Split == nil || sv.Split.Keep == nil || len(sv.Split.Keep.ToolCalls) == 0 {
		return nil, nil, fmt.Errorf("%w: salvaged split is empty", errBadOutput)
	}
	keepRaw, remRaw := sv.Split.Keep, sv.Split.Remnant
	keepUsage := usageOf(keepRaw)
	if keepUsage == nil && fullMsg != nil {
		keepUsage = usageOf(fullMsg)
	}
	var remNodeID kernel.NodeID
	var remShape domain.RoundShape
	if remRaw != nil && !empty(remRaw) {
		remNodeID = a.d.newNode()
		remShape = shapeOf(remRaw)
		if fullMsg != nil {
			remShape.Stop = domain.StopLength
		} else {
			remShape.Stop = domain.StopFailed
		}
	}
	keepFacts, remFacts, err := a.round.SealSplit(shapeOf(keepRaw), remShape, sealUsage(keepUsage), remNodeID)
	if err != nil {
		return nil, nil, fmt.Errorf("%w: %w", errBadOutput, err)
	}
	thoughtMs := a.endThinking()

	keepOut := trim(keepRaw, keepFacts)
	oneBody(keepOut)
	if err := a.storeMedia(ctx, string(keepFacts.Node), keepOut); err != nil {
		return nil, nil, err
	}
	keepTiming := filterTiming(a.stream.timing, keepOut, keepFacts.Calls)
	keepNode, err := msg.ToWire(a.d.registry, msg.Node{
		ID: keepFacts.Node,
		Meta: msg.NodeMeta{
			Kind:        wire.RoleAssistant,
			Origin:      a.responderOrigin(keepOut),
			Usage:       keepUsage,
			ReasoningMs: a.stream.think.totalMs,
			Timing:      keepTiming,
		},
		Msg: keepOut,
	})
	if err != nil {
		return nil, nil, fmt.Errorf("commit salvaged keep: %w", err)
	}

	var preNodes []wire.Node
	var remNode wire.Node
	var remOut *llm.Message
	if remNodeID != "" {
		remOut = rekey(remRaw, remFacts)
		oneBody(remOut)
		if err := a.storeMedia(ctx, string(remFacts.Node), remOut); err != nil {
			return nil, nil, err
		}
		remTiming := filterTiming(a.stream.timing, remOut, remFacts.Calls)
		remNode, err = msg.ToWire(a.d.registry, msg.Node{
			ID: remFacts.Node,
			Meta: msg.NodeMeta{
				Kind:         wire.RoleAssistant,
				Origin:       a.responderOrigin(remOut),
				Incomplete:   true,
				Superseded:   true,
				FinishReason: finishOf(remRaw),
				Timing:       remTiming,
			},
			Msg: remOut,
		})
		if err != nil {
			return nil, nil, fmt.Errorf("commit salvaged remnant: %w", err)
		}
		preNodes = []wire.Node{remNode}
	}

	// Build fallback incomplete node + closing events in case a concurrent stop
	// marks the root execution stopping under lockRoot.
	fbRaw := fullMsg
	if fbRaw == nil {
		fbRaw = a.shown()
	}
	if fbRaw == nil {
		fbRaw = keepRaw
	}
	fbFacts := a.fallbackFacts(fbRaw, keepFacts.Node)
	fbOut := rekey(fbRaw, fbFacts)
	oneBody(fbOut)
	reuseStoredMedia(fbOut, keepRaw, keepOut, remRaw, remOut)
	if err := a.storeMedia(ctx, string(keepFacts.Node)+"/fallback", fbOut); err != nil {
		return nil, nil, err
	}
	fbNode, err := msg.ToWire(a.d.registry, msg.Node{
		ID: keepFacts.Node,
		Meta: msg.NodeMeta{
			Kind:         wire.RoleAssistant,
			Origin:       a.responderOrigin(fbOut),
			Incomplete:   true,
			Usage:        keepUsage,
			FinishReason: finishOf(fbRaw),
			ReasoningMs:  a.stream.think.totalMs,
			Timing:       a.stream.timing,
		},
		Msg: fbOut,
	})
	if err != nil {
		return nil, nil, fmt.Errorf("commit salvaged fallback: %w", err)
	}
	fbEvents, err := a.closingHeldEvents(fbNode, fbOut, thoughtMs)
	if err != nil {
		return nil, nil, err
	}

	var heldEvents [][]byte
	if remNodeID != "" {
		ev, err := a.roundRemnantEvent(keepNode, keepOut, remNode, remOut)
		if err != nil {
			return nil, nil, err
		}
		heldEvents = [][]byte{ev}
	} else {
		heldEvents, err = a.closingHeldEvents(keepNode, keepOut, thoughtMs)
		if err != nil {
			return nil, nil, err
		}
	}

	res, err := a.d.w.CommitRound(ctx, a.write(), RoundWrite{
		Round:              a.view.Committed + 1,
		Facts:              keepFacts,
		Node:               keepNode,
		PreNodes:           preNodes,
		HeldEvents:         heldEvents,
		FallbackIncomplete: &fbNode,
		FallbackEvents:     fbEvents,
		NextRoute:          sv.NextRoute,
	})
	if err != nil {
		err = fmt.Errorf("commit salvaged round: %w", err)
	}
	if !landed(err) {
		return nil, nil, err
	}
	a.head = res.Head
	a.stream = streamState{}
	want := len(preNodes) + 1
	if res.Fallback {
		want = 1
	}
	if len(res.Refs) != want || len(res.Nos) != want {
		return nil, nil, fmt.Errorf("loop: salvaged round committed %d nodes (%d nos), want %d", len(res.Refs), len(res.Nos), want)
	}
	if res.Fallback {
		if aerr := a.fold(res.Refs[0], res.Nos[0], fbNode, fbOut); aerr != nil {
			return nil, nil, aerr
		}
		return nil, nil, err
	}
	if remNodeID != "" {
		if aerr := a.apply(res.Refs[0], res.Nos[0], remNode, nil); aerr != nil {
			return nil, nil, aerr
		}
	}
	if aerr := a.fold(res.Refs[len(res.Refs)-1], res.Nos[len(res.Nos)-1], keepNode, keepOut); aerr != nil {
		return nil, nil, aerr
	}
	a.lastStop, a.lastFinish = domain.StopToolUse, ""
	if err == nil && sv.StopErr != nil {
		a.deferredFail = sv.StopErr
	}
	return keepOut, sv.Fallback, err
}

func (a *attempt) fallbackFacts(m *llm.Message, nodeID kernel.NodeID) domain.RoundFacts {
	sh := shapeOf(m)
	f := domain.RoundFacts{Node: nodeID, Stop: domain.StopCancelled, Finish: sh.Finish, Incomplete: true}
	for i, c := range sh.Calls {
		f.Calls = append(f.Calls, domain.CommittedCall{
			Key:    domain.CallKey{Node: nodeID, Ordinal: i},
			WireID: a.round.Announce(c.Index, c.WireID),
			Name:   c.Name,
		})
	}
	return f
}

func filterTiming(src wire.ContentTiming, m *llm.Message, calls []domain.CommittedCall) wire.ContentTiming {
	var out wire.ContentTiming
	if m.Content != "" || m.ReasoningContent != "" || len(m.AssistantGenMultiContent) > 0 {
		out.Body = src.Body
	}
	if len(calls) > 0 && len(src.Tools) > 0 {
		out.Tools = make(map[string]wire.ContentSpan, len(calls))
		for _, c := range calls {
			if sp, ok := src.Tools[c.WireID]; ok {
				out.Tools[c.WireID] = sp
			}
		}
		if len(out.Tools) == 0 {
			out.Tools = nil
		}
	}
	return out
}

func (a *attempt) closingHeldEvents(n wire.Node, m *llm.Message, thoughtMs int64) ([][]byte, error) {
	var out [][]byte
	appendEv := func(ev runevent.Event) error {
		b, err := json.Marshal(ev)
		if err != nil {
			return err
		}
		out = append(out, b)
		return nil
	}
	imgEvs, err := roundMediaEvents(n)
	if err != nil {
		return nil, err
	}
	for _, ev := range imgEvs {
		if err := appendEv(ev); err != nil {
			return nil, err
		}
	}
	if n.Usage != nil {
		ev, err := runevent.NewCustom(runevent.MessageUsageName, runevent.MessageUsage{
			MessageID: string(n.ID),
			Usage:     runevent.Usage(*n.Usage),
		})
		if err != nil {
			return nil, err
		}
		if err := appendEv(ev); err != nil {
			return nil, err
		}
	}
	if a.stream.reasoning {
		if err := appendEv(runevent.NewReasoningMessageEnd(a.reasoningID())); err != nil {
			return nil, err
		}
		if err := appendEv(runevent.NewReasoningEnd(string(n.ID))); err != nil {
			return nil, err
		}
	}
	for _, call := range a.stream.calls {
		if err := appendEv(runevent.NewToolCallEnd(call)); err != nil {
			return nil, err
		}
	}
	if a.stream.text {
		if err := appendEv(runevent.NewTextMessageEnd(string(n.ID))); err != nil {
			return nil, err
		}
	}
	if thoughtMs > 0 {
		ev, err := runevent.NewCustom(runevent.ReasoningDurationName, runevent.ReasoningDuration{
			MessageID: string(n.ID), DurationMS: thoughtMs,
		})
		if err != nil {
			return nil, err
		}
		if err := appendEv(ev); err != nil {
			return nil, err
		}
	}
	return out, nil
}

func (a *attempt) roundRemnantEvent(keepNode wire.Node, keepOut *llm.Message, remNode wire.Node, remOut *llm.Message) ([]byte, error) {
	rr := runevent.RoundRemnant{
		KeepID:           string(keepNode.ID),
		RemnantID:        string(remNode.ID),
		KeepText:         replyText(keepOut),
		KeepReasoning:    keepOut.ReasoningContent,
		KeepReasoningMs:  keepNode.ReasoningMs,
		RemnantText:      replyText(remOut),
		RemnantReasoning: remOut.ReasoningContent,
	}
	if keepNode.Usage != nil {
		u := runevent.Usage(*keepNode.Usage)
		rr.KeepUsage = &u
	}
	if keepNode.Timing.Body.Start != 0 {
		b := keepNode.Timing.Body
		rr.KeepBodyTiming = &runevent.RemnantBodySpan{Start: b.Start, End: b.End, Previous: b.Previous}
	}
	keepIDs := make(map[string]bool, len(keepOut.ToolCalls))
	for _, tc := range keepOut.ToolCalls {
		keepIDs[tc.ID] = true
		sp := a.stream.timing.Tools[tc.ID]
		rr.KeepCalls = append(rr.KeepCalls, runevent.RemnantCall{
			ID: tc.ID, Name: tc.Function.Name, Args: tc.Function.Arguments,
			ContentAt: sp.Start, PreviousContentAt: sp.Previous,
		})
	}
	rr.KeepImages = remnantImages(keepNode)
	for _, tc := range remOut.ToolCalls {
		sp := a.stream.timing.Tools[tc.ID]
		rr.RemnantCalls = append(rr.RemnantCalls, runevent.RemnantCall{
			ID: tc.ID, Name: tc.Function.Name, Args: tc.Function.Arguments,
			ContentAt: sp.Start, PreviousContentAt: sp.Previous,
		})
		rr.RemnantCallIDs = append(rr.RemnantCallIDs, tc.ID)
	}
	for _, liveID := range a.stream.calls {
		if !keepIDs[liveID] && !slices.Contains(rr.RemnantCallIDs, liveID) {
			rr.RemnantCallIDs = append(rr.RemnantCallIDs, liveID)
		}
	}
	rr.RemnantImages = remnantImages(remNode)
	ev, err := runevent.NewCustom(runevent.RoundRemnantName, rr)
	if err != nil {
		return nil, err
	}
	return json.Marshal(ev)
}

// remnantImages are the stored images of n for a RoundRemnant, each with
// its place among n's attachments.
func remnantImages(n wire.Node) []runevent.RemnantImage {
	var out []runevent.RemnantImage
	for _, s := range shownImages(n, nil) {
		out = append(out, runevent.RemnantImage{ShownImage: s})
	}
	return out
}
