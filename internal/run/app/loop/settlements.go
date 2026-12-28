package loop

import (
	"context"
	"encoding/json"
	"errors"
	"strings"

	execapp "github.com/mochyai/mochy/internal/execution/app"
	execdomain "github.com/mochyai/mochy/internal/execution/domain"
	inboxapp "github.com/mochyai/mochy/internal/inbox/app"
	inboxdomain "github.com/mochyai/mochy/internal/inbox/domain"
	"github.com/mochyai/mochy/internal/kernel"
	domain "github.com/mochyai/mochy/internal/run/domain/loop"
	"github.com/mochyai/mochy/internal/runevent"
	"github.com/mochyai/mochy/internal/tool"
)

// ExecResults is execution's service.
type ExecResults interface {
	ReadResult(ctx context.Context, id kernel.ExecID) (execapp.Settlement, error)
}

// Settlements are the persisted settlements of the run's calls: the
// questions inbox holds, concluded by their question executions' result
// slots, and delegation results from execution. ReadResult has an
// empty Kind while exec has no result.
type Settlements struct {
	Inbox *inboxapp.Service
	Exec  ExecResults
}

var settleKinds = map[inboxdomain.OutcomeKind]domain.SettleKind{
	inboxdomain.OutcomeAnswered:   domain.SettleAnswer,
	inboxdomain.OutcomeTimedOut:   domain.SettleTimeout,
	inboxdomain.OutcomeSuperseded: domain.SettleCancelled,
	inboxdomain.OutcomeAbandoned:  domain.SettleCancelled,
}

func (s Settlements) Answers(ctx context.Context, run kernel.RunID, calls []domain.CallKey) ([]domain.Settlement, error) {
	ids := make([]string, len(calls))
	keys := make(map[string]domain.CallKey, len(calls))
	for i, k := range calls {
		ids[i] = domain.CallID(k)
		keys[ids[i]] = k
	}
	qs, err := s.Inbox.CallQuestions(ctx, run, ids)
	if err != nil {
		return nil, err
	}
	out := make([]domain.Settlement, 0, len(qs))
	for _, q := range qs {
		st, err := s.Exec.ReadResult(ctx, inboxapp.QuestionExec(q.Concluder()))
		if err != nil {
			return nil, err
		}
		o, err := inboxapp.QuestionOutcome(st.Ended != nil, st.Result)
		if err != nil {
			return nil, err
		}
		out = append(out, settlementOf(keys[q.ToolCallID()], q, o))
	}
	return out, nil
}

// settlementOf is the settlement of call k by q, concluded with o (zero
// while pending). A sharing question's execution is the shared one's, which
// that call's result delivers.
func settlementOf(k domain.CallKey, q inboxdomain.Question, o inboxdomain.Outcome) domain.Settlement {
	st := domain.Settlement{Key: k, Kind: domain.SettleAsked, Intent: domain.IntentQuestion}
	if q.Kind() == inboxdomain.KindApproval {
		st.Intent = domain.IntentApproval
	}
	if o.Pending() {
		return st
	}
	st.Kind = settleKinds[o.Kind]
	if q.Shares() == "" {
		st.Child = inboxapp.QuestionExec(q.ID())
	}
	st.Payload, st.IsError = inboxapp.Text(q, o)
	st.Approved = inboxdomain.DecisionOf(q.Kind(), o) == inboxdomain.DecisionApproved
	// The card the user answered ends as they see it: its status streams
	// right before the result and the settled card sits on the result node.
	// An approval's card is its own prompt, so both carry it; an approval
	// sharing another call's card showed none, so it ends none.
	status := runevent.AskUserQuestion{QuestionID: string(q.ID()), ToolCallID: q.WireCall(), Status: inboxapp.QuestionStatus(o)}
	switch {
	case q.Kind() == inboxdomain.KindQuestion:
		st.Display = inboxapp.Display(nil, o)
	case q.Shares() == "":
		st.Display = inboxapp.ApprovalDisplay(nil, q, o)
		status.Prompt = inboxapp.ApprovalCard(q)
	default:
		return st
	}
	st.Status, _ = json.Marshal(status) // strings and a prompt that marshalled
	return st
}

// HasExec reports whether an execution row exists for exec.
func (s Settlements) HasExec(ctx context.Context, exec kernel.ExecID) (bool, error) {
	_, err := s.Exec.ReadResult(ctx, exec)
	if errors.Is(err, execapp.ErrNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return true, nil
}

// ReadResult settles a message from its persisted receipt and reports whether
// its execution row exists. A missing row (execapp.ErrNotFound) returns a zero
// settlement with exists=false. A child run moved to the background is
// SettleMoved whether or not it has ended since, its result going to the
// parent's branch as a notice; a foreground one that ended is its result.
func (s Settlements) ReadResult(ctx context.Context, exec kernel.ExecID, kind tool.DeferKind) (domain.Settlement, bool, error) {
	st, err := s.Exec.ReadResult(ctx, exec)
	switch {
	case errors.Is(err, execapp.ErrNotFound):
		return domain.Settlement{}, false, nil
	case err != nil:
		return domain.Settlement{}, false, err
	case kind == tool.DeferDelegation && st.Delivery == execdomain.Background:
		return domain.Settlement{Kind: domain.SettleMoved}, true, nil
	case st.Ended == nil:
		return domain.Settlement{}, true, nil
	}
	o := st.Ended.Outcome
	result := domain.Settlement{Kind: domain.SettleDelegation, Payload: string(st.Result.Inline), IsError: o.Status != execdomain.Completed}
	// A send or queued continuation ends at delivery, without a sub-agent card.
	if kind == tool.DeferSessionMessage || strings.HasPrefix(result.Payload, "status: queued\n") {
		return result, true, nil
	}
	header, _, _ := strings.Cut(result.Payload, "\n\n")
	result.Display, _ = json.Marshal(map[string]map[string]any{"subagent": {
		"status":                  domain.SubagentStatus(string(o.Status), o.FailureKind),
		"run_id":                  string(exec),
		"background_work_pending": strings.Contains("\n"+header+"\n", "\nbackground_work_pending: true\n"),
	}}) // string and bool fields only; always marshals
	return result, true, nil
}
