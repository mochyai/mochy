package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	actapp "github.com/mochyai/mochy/internal/activity/app"
	execapp "github.com/mochyai/mochy/internal/execution/app"
	execdomain "github.com/mochyai/mochy/internal/execution/domain"
	"github.com/mochyai/mochy/internal/inbox/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/tool"
	workapp "github.com/mochyai/mochy/internal/work/app"
	workdomain "github.com/mochyai/mochy/internal/work/domain"
)

// ErrInvalidIntent is a Deferred that does not carry an inbox question.
var ErrInvalidIntent = errors.New("inbox: invalid question intent")

// ApprovalDeferred encodes a mount approval of machine as a question
// Deferred, for the loop's ErrAwaitingApproval path; AskIn decodes it like
// ask_user_question's.
func ApprovalDeferred(exec kernel.ExecID, pos tool.Pos, machine string) (tool.Deferred, error) {
	in := domain.AskIntent{Kind: domain.KindApproval,
		Subject: &domain.ApprovalSubject{Kind: domain.MountMachine, Target: machine}}
	if err := ValidateIntent(in); err != nil {
		return tool.Deferred{}, err
	}
	return QuestionDeferred(exec, pos, in)
}

// QuestionDeferred encodes intent in as the Deferred of the call at pos.
func QuestionDeferred(exec kernel.ExecID, pos tool.Pos, in domain.AskIntent) (tool.Deferred, error) {
	b, err := json.Marshal(in)
	if err != nil {
		return tool.Deferred{}, err
	}
	return tool.Deferred{Kind: tool.DeferQuestion, Exec: exec, Pos: pos, Intent: b}, nil
}

// ValidateIntent runs the domain's Ask checks with a placeholder identity: the
// domain exports its prompt and subject rules only through Ask, and an
// intent must be rejected at the tool call, not later in the round commit.
func ValidateIntent(in domain.AskIntent) error {
	const probe = "intent"
	s := domain.AskSpec{Owner: probe, Branch: probe, RootBranch: probe, Run: probe, RootRun: probe,
		ToolCallID: probe, Intent: in}
	p := domain.NewPresence(domain.PresenceKey{Owner: probe, RootRun: probe})
	_, _, err := domain.Ask(domain.QuestionIDFor(probe, probe), s, p, time.Time{})
	return err
}

// AskRef is the identity of the call that asks, filled by run from the
// attempt; RootBranch and RootRun equal Branch and Run for a root run.
type AskRef struct {
	Owner      kernel.OwnerID
	Branch     kernel.BranchID
	RootBranch kernel.BranchID
	Run        kernel.RunID
	RootRun    kernel.RunID
	// Exec is the run's root execution, the parent of the question's.
	Exec       kernel.ExecID
	ToolCallID string
	// WireCall is the model's id of the call, the one the client sees.
	WireCall string
	Policy   domain.AwayPolicy
}

// AskIn asks the question d encodes in l's Tx, the round commit's. A first
// ask writes its row and starts its question execution, a foreground child
// of ref.Exec without a work item, with its KindQuestionTimeout item due at
// its deadline; a rerun of the same call, after a takeover, gets the
// stored question. It returns the question to show pending with the presence
// its countdown reads, and false when there is none to show: the question
// already concluded, it shares another's card, or it waits (see
// shareApproval).
func (q *Questions) AskIn(ctx context.Context, l *actapp.Listing, now time.Time, ref AskRef, d tool.Deferred) (Watched, bool, error) {
	if d.Kind != tool.DeferQuestion {
		return Watched{}, false, fmt.Errorf("%w: deferred kind %q", ErrInvalidIntent, d.Kind)
	}
	var in domain.AskIntent
	if err := json.Unmarshal(d.Intent, &in); err != nil {
		return Watched{}, false, fmt.Errorf("%w: %w", ErrInvalidIntent, err)
	}
	repos := q.repos(l)
	in, wait, err := q.shareApproval(ctx, l.Tx(), repos, ref, in)
	if err != nil || wait {
		return Watched{}, false, err
	}
	a, err := askRow(ctx, repos, now, domain.AskSpec{Owner: ref.Owner, Branch: ref.Branch, RootBranch: ref.RootBranch,
		Run: ref.Run, RootRun: ref.RootRun, ToolCallID: ref.ToolCallID, WireCall: ref.WireCall, Policy: ref.Policy,
		Intent: in})
	if err != nil || a.question.Shares() != "" {
		return Watched{}, false, err
	}
	w := Watched{Question: a.question, Presence: a.presence}
	if a.inserted {
		return w, true, q.startQuestion(ctx, l.Tx(), ref, w)
	}
	e, err := q.d.Exec.GetIn(ctx, q.d.Exec.Unit(l.Tx()), QuestionExec(w.Question.ID()))
	if err != nil || e.IsEnded() {
		return Watched{}, false, err
	}
	return w, true, nil
}

// shareApproval applies the one-at-a-time rule to a first ask of
// ref.ToolCallID's approval in. An approval of the run holds from its ask
// until its call's result is committed, which claims its question
// execution's delivery: answered but not yet applied, it still decides for
// the calls of its subject and still keeps the next subject's card back,
// whose prompt reads the mount that call makes. With one holding, in
// shares it when the subject is the same, and otherwise waits (no question
// is written). A call that already asked keeps what it asked.
func (q *Questions) shareApproval(ctx context.Context, tx store.Tx, repos Repos, ref AskRef,
	in domain.AskIntent) (domain.AskIntent, bool, error) {
	if in.Kind != domain.KindApproval || in.Subject == nil {
		return in, false, nil // askRow reports a bad intent
	}
	if _, _, err := repos.Questions.GetByCall(ctx, ref.Run, ref.ToolCallID); !errors.Is(err, ErrNotFound) {
		return in, false, err
	}
	asked, err := repos.Questions.ByRun(ctx, ref.Run)
	if err != nil {
		return in, false, err
	}
	u := q.d.Exec.Unit(tx)
	for _, v := range asked {
		held := v.Question
		if held.Kind() != domain.KindApproval || held.Shares() != "" {
			continue
		}
		e, err := q.d.Exec.GetIn(ctx, u, QuestionExec(held.ID()))
		if err != nil {
			return in, false, err
		}
		if e.State() == execdomain.StateDelivered {
			continue
		}
		if held.Subject() != in.Subject.Target {
			return in, true, nil
		}
		in.Shares, in.Approval = held.ToolCallID(), nil
		return in, false, nil
	}
	return in, false, nil
}

// startQuestion starts w's question execution and its timeout item, due at
// its deadline under w's presence.
func (q *Questions) startQuestion(ctx context.Context, tx store.Tx, ref AskRef, w Watched) error {
	id := w.Question.ID()
	_, _, err := q.d.Exec.StartIn(ctx, q.d.Exec.Unit(tx), execapp.StartCmd{ID: QuestionExec(id),
		Kind: execdomain.KindQuestion, Parent: ref.Exec, Delivery: execdomain.Foreground,
		Owner: ref.Owner, Branch: ref.Branch, RootRun: ref.RootRun})
	if err != nil {
		return err
	}
	_, _, err = q.d.Work.EnqueueTx(ctx, tx, workapp.EnqueueReq{Kind: KindQuestionTimeout,
		Key: workdomain.DedupeKey(id), Payload: []byte(id), Due: w.Question.Deadline(w.Presence)})
	if err != nil {
		return err
	}
	for _, fn := range q.d.OnOpened {
		if err := fn(ctx, tx, w.Question); err != nil {
			return err
		}
	}
	return nil
}
