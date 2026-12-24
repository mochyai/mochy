package app

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/inbox/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/tool"
)

var (
	ctx   = context.Background()
	t0    = time.Date(2026, 10, 30, 12, 0, 0, 0, time.UTC)
	alice = kernel.Principal{Owner: "alice"}
	bob   = kernel.Principal{Owner: "bob"}
)

func spec(run kernel.RunID, call string) domain.AskSpec {
	return domain.AskSpec{Owner: "alice", Branch: "b1", RootBranch: "b1", Run: run, RootRun: "r1",
		ToolCallID: call, Policy: domain.AwayPolicy{AwayTimeout: time.Minute},
		Intent: domain.AskIntent{Kind: domain.KindQuestion, Prompts: []domain.Prompt{
			{Text: "pick", Options: []domain.Option{{Label: "a"}, {Label: "b"}}}}}}
}

func ask(t *testing.T, db *fakeDB, s domain.AskSpec) domain.Question {
	t.Helper()
	var a askedRow
	err := db.Do(ctx, func(r Repos) (err error) { a, err = askRow(ctx, r, t0, s); return err })
	if err != nil {
		t.Fatal(err)
	}
	return a.question
}

func TestAskRowIdempotent(t *testing.T) {
	t.Parallel()
	db := newFakeDB()
	var first askedRow
	db.Do(ctx, func(r Repos) (err error) { first, err = askRow(ctx, r, t0, spec("r1", "c1")); return err })
	q := first.question
	if !first.inserted || !q.Deadline(first.presence).Equal(t0.Add(time.Minute)) || len(db.facts) != 1 {
		t.Fatalf("first ask: %+v facts %v", first, db.facts)
	}
	if _, ok := db.facts[0].(QuestionAskedV1); !ok {
		t.Fatalf("fact = %T", db.facts[0])
	}
	var again askedRow
	db.Do(ctx, func(r Repos) (err error) {
		again, err = askRow(ctx, r, t0.Add(time.Hour), spec("r1", "c1"))
		return err
	})
	if again.inserted || again.question.ID() != q.ID() || !again.question.AwayFrom().Equal(q.AwayFrom()) || len(db.facts) != 1 {
		t.Errorf("rerun ask: %+v away from %s facts %d", again, again.question.AwayFrom(), len(db.facts))
	}
}

// A Deferred that is not a question's, or whose intent does not decode, is
// refused before anything is read or written.
func TestAskInRefusesABadIntent(t *testing.T) {
	t.Parallel()
	question, err := QuestionDeferred("x1", tool.Pos{}, spec("r1", "c1").Intent)
	if err != nil {
		t.Fatal(err)
	}
	q := NewQuestions(QuestionDeps{})
	for _, d := range []tool.Deferred{
		{Kind: tool.DeferDelegation, Intent: question.Intent},
		{Kind: tool.DeferQuestion, Intent: []byte("{")},
	} {
		if _, _, err := q.AskIn(ctx, nil, t0, AskRef{}, d); !errors.Is(err, ErrInvalidIntent) {
			t.Fatalf("AskIn(%+v) err = %v, want ErrInvalidIntent", d, err)
		}
	}
}

// A presence report is the caller's own question's; it moves the lease,
// marks engaged, and an older report changes nothing.
func TestReportIn(t *testing.T) {
	t.Parallel()
	db := newFakeDB()
	q := ask(t, db, spec("r1", "c1"))
	report := func(seq int64, watching, engaged bool, at time.Time) (domain.Presence, bool) {
		var p domain.Presence
		var changed bool
		err := db.Do(ctx, func(r Repos) error {
			v, err := QuestionOf(ctx, r, alice, q.ID())
			if err != nil {
				return err
			}
			p, changed, err = ReportIn(ctx, r, v, domain.ClientReport{Client: "tab", Watching: watching, Engaged: engaged, Seq: seq}, at)
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
		return p, changed
	}
	p, changed := report(1, true, false, t0.Add(20*time.Second))
	if !changed || !q.Deadline(p).Equal(t0.Add(50*time.Second+time.Minute)) {
		t.Fatalf("watching: changed %v deadline %s", changed, q.Deadline(p))
	}
	if _, changed := report(2, true, true, t0.Add(20*time.Second)); !changed || !db.question(q.ID()).Engaged() {
		t.Fatal("engage not stored")
	}
	if _, changed := report(1, true, false, t0.Add(30*time.Second)); changed {
		t.Fatal("an older report applied")
	}
	err := db.Do(ctx, func(r Repos) error { _, err := QuestionOf(ctx, r, bob, q.ID()); return err })
	if !errors.Is(err, ErrNotFound) {
		t.Fatalf("someone else's question: %v", err)
	}
}
