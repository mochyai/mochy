package app

import (
	"context"
	"errors"
	"fmt"

	execapp "github.com/mochyai/mochy/internal/execution/app"
	execdomain "github.com/mochyai/mochy/internal/execution/domain"
	"github.com/mochyai/mochy/internal/inbox/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/store"
)

// ErrAlreadySettled: the question has concluded (answered, timed out,
// superseded, or closed by its run's stop or end); it takes no answer
// and no presence report.
var ErrAlreadySettled = errors.New("inbox: question already settled")

// Asked is a question with how it concluded, read from its question
// execution: Outcome is zero while it is pending.
type Asked struct {
	Question domain.Question
	Outcome  domain.Outcome
	Version  int64
}

// Pending reports whether the question has not concluded.
func (a Asked) Pending() bool { return a.Outcome.Pending() }

// Watched is a pending question with the presence its away clock reads.
type Watched struct {
	Question domain.Question
	Presence domain.Presence
}

type execByIDs func(ctx context.Context, ids []kernel.ExecID) ([]*execdomain.Execution, error)

// askedOf reads how each of vs concluded, in one query of their question
// executions in tx; a sharing question concludes with the one it shares. A
// question whose execution is gone reads as abandoned by its run's end.
func askedOf(ctx context.Context, exec *execapp.Service, tx store.Tx, vs []VersionedQuestion) ([]Asked, error) {
	return askedWith(ctx, func(ctx context.Context, ids []kernel.ExecID) ([]*execdomain.Execution, error) {
		return exec.ByIDsIn(ctx, exec.Unit(tx), ids)
	}, vs)
}

func askedWith(ctx context.Context, byIDs execByIDs, vs []VersionedQuestion) ([]Asked, error) {
	if len(vs) == 0 {
		return nil, nil
	}
	ids := make([]kernel.ExecID, len(vs))
	for i, v := range vs {
		ids[i] = QuestionExec(v.Question.Concluder())
	}
	es, err := byIDs(ctx, ids)
	if err != nil {
		return nil, err
	}
	byID := make(map[kernel.ExecID]*execdomain.Execution, len(es))
	for _, e := range es {
		byID[e.ID()] = e
	}
	out := make([]Asked, len(vs))
	for i, v := range vs {
		e := byID[QuestionExec(v.Question.Concluder())]
		var result execdomain.ResultRef
		if e != nil {
			result = e.Result()
		}
		o, err := QuestionOutcome(e == nil || e.IsEnded(), result)
		if err != nil {
			return nil, err
		}
		out[i] = Asked{Question: v.Question, Outcome: o, Version: v.Version}
	}
	return out, nil
}

// pendingIn is those of vs that are still pending in tx and asked
// themselves: a sharing question has no card or execution to conclude of
// its own.
func pendingIn(ctx context.Context, exec *execapp.Service, tx store.Tx, vs []VersionedQuestion) ([]Asked, error) {
	return pendingWith(ctx, func(ctx context.Context, ids []kernel.ExecID) ([]*execdomain.Execution, error) {
		return exec.ByIDsIn(ctx, exec.Unit(tx), ids)
	}, vs)
}

func pendingWith(ctx context.Context, byIDs execByIDs, vs []VersionedQuestion) ([]Asked, error) {
	all, err := askedWith(ctx, byIDs, vs)
	var out []Asked
	for _, a := range all {
		if a.Pending() && a.Question.Shares() == "" {
			out = append(out, a)
		}
	}
	return out, err
}

// standing is v with how it concluded: ErrAlreadySettled once it did.
func standing(ctx context.Context, exec *execapp.Service, tx store.Tx, v VersionedQuestion) (Asked, error) {
	all, err := askedOf(ctx, exec, tx, []VersionedQuestion{v})
	if err != nil {
		return Asked{}, err
	}
	if !all[0].Pending() {
		return all[0], fmt.Errorf("%w: %s is %s", ErrAlreadySettled, v.Question.ID(), all[0].Outcome.Kind)
	}
	return all[0], nil
}

// owned is those of vs the caller owns.
func owned(vs []VersionedQuestion, p kernel.Principal) []VersionedQuestion {
	var out []VersionedQuestion
	for _, v := range vs {
		if domain.OwnedBy(v.Question.Owner(), p.Owner) {
			out = append(out, v)
		}
	}
	return out
}
