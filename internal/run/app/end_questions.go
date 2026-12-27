package app

import (
	"context"
	"encoding/json"
	actapp "github.com/mochyai/mochy/internal/activity/app"

	execdomain "github.com/mochyai/mochy/internal/execution/domain"
	inboxapp "github.com/mochyai/mochy/internal/inbox/app"
	inboxdomain "github.com/mochyai/mochy/internal/inbox/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/msg/wire"
	loop "github.com/mochyai/mochy/internal/run/app/loop"
	ldomain "github.com/mochyai/mochy/internal/run/domain/loop"
	"github.com/mochyai/mochy/internal/runevent"
)

// settleQuestions concludes the ending run's pending questions as
// abandoned, saying whether the user's stop ended it, and gives
// each structured question's call still open on the branch its own result
// node with that text and the card, before closeBranch closes the rest
// (port of TestEndedTaskSettlesItsQuestionTruthfully); that node claims
// the question's result, so it is delivered once. An approval that asked
// its own card gets one too, as the old cancelQuestions gave a gate: the
// text a call cut off gets (TextAborted) and the card with its prompt,
// cancelled; one that shares another's card has none to end. The rest of
// the run's tree ends in EndTree. It returns the stream events of those
// results: the ask_user_question status, the TOOL_CALL_RESULT, then its
// tool_result_metadata.
func (s Stores) settleQuestions(ctx context.Context, l *actapp.Listing, p RunEndPlan, userStop bool) ([][]byte, error) {
	r := p.Run
	reason := inboxapp.ReasonRunEnded
	if userStop {
		reason = inboxapp.ReasonUserStop
	}
	pending, err := s.Questions().PendingOfRun(ctx, l, r.ID)
	if err != nil || len(pending) == 0 {
		return nil, err
	}
	o := inboxdomain.Abandoned(reason)
	var settled []inboxdomain.Question
	for _, a := range pending {
		done, err := inboxapp.ConcludeIn(ctx, s.Exec, l, a.Question.ID(), a.Question.RootBranch(), o)
		if err != nil {
			return nil, err
		}
		if done {
			settled = append(settled, a.Question)
		}
	}
	if len(settled) == 0 {
		return nil, nil
	}
	v, err := s.conv(l).Branches().WriteView(ctx, r.Branch)
	if err != nil {
		return nil, err
	}
	open := map[string]wire.OpenCall{}
	for _, c := range v.OpenCalls {
		if c.Run == r.ID {
			open[c.CallID] = c
		}
	}
	var nodes []wire.Node
	var events [][]byte
	for _, q := range settled {
		c, ok := open[q.WireCall()]
		question := q.Kind() == inboxdomain.KindQuestion
		if !question && q.Shares() != "" || q.WireCall() == "" || !ok {
			continue
		}
		delete(open, c.CallID)
		if err := s.Exec.ClaimDeliveryIn(ctx, s.Exec.Unit(l.Tx()), inboxapp.QuestionExec(q.ID()), execdomain.ToParent); err != nil {
			return nil, err
		}
		state := runevent.AskUserQuestion{QuestionID: string(q.ID()), ToolCallID: c.CallID, Status: inboxapp.QuestionStatus(o)}
		text, isErr := inboxapp.Text(q, o)
		card := inboxapp.Card(o)
		if !question {
			text, isErr = ldomain.TextAborted, false
			card, state.Prompt = inboxapp.ApprovalSettledCard(q, o), inboxapp.ApprovalCard(q)
		}
		n := loop.ResultNode(kernel.NodeID("end-"+string(q.ID())), r.ID, c.CallID, c.Name, text, isErr)
		n.Display = inboxapp.WithCard(nil, card)
		nodes = append(nodes, n)
		status, err := json.Marshal(runevent.Event{Type: runevent.Custom, Name: runevent.AskUserQuestionName, Value: mustJSON(state)})
		if err != nil {
			return nil, err
		}
		result, err := json.Marshal(runevent.NewToolCallResult(string(n.ID), c.CallID, text))
		if err != nil {
			return nil, err
		}
		meta, err := inboxapp.StreamEvent(runevent.ToolResultMetadataName, runevent.ToolResultMetadata{ToolCallID: c.CallID,
			AskUserQuestion: card})
		if err != nil {
			return nil, err
		}
		events = append(events, status, result, meta)
	}
	if len(nodes) == 0 {
		return nil, nil
	}
	lease := p.Lease
	if _, _, err := s.Loop().AppendEntries(ctx, l, r.Branch, v.Head, &lease, loop.NodeEntries(nodes)); err != nil {
		return nil, err
	}
	return events, nil
}

// mustJSON encodes a value of a fixed, always-encodable shape.
func mustJSON(v any) json.RawMessage {
	b, _ := json.Marshal(v) // callers pass fixed always-encodable shapes
	return b
}
