package app_test

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	inboxapp "github.com/mochyai/mochy/internal/inbox/app"
	inboxdomain "github.com/mochyai/mochy/internal/inbox/domain"
	"github.com/mochyai/mochy/internal/kernel"
	loopapp "github.com/mochyai/mochy/internal/run/app/loop"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/query"
	"github.com/mochyai/mochy/internal/testkit/logicalclock"
	workapp "github.com/mochyai/mochy/internal/work/app"
	workdomain "github.com/mochyai/mochy/internal/work/domain"
)

// asked is a run claimed on d that asked for approval to mount m1 (parked)
// with its question.
func askedApproval(t *testing.T, d fx) (loopapp.Write, inboxdomain.Question) {
	t.Helper()
	w, _, r := parked(t, d)
	q, ok := question(t, d, w, r)
	if !ok {
		t.Fatal("no question")
	}
	return w, q
}

func approve(scope inboxdomain.Scope) inboxdomain.Answer {
	v := inboxdomain.Approve(scope)
	return inboxdomain.Answer{Verdict: &v}
}

// timeoutDue is when q's timeout item is due.
func timeoutDue(t *testing.T, d fx, q inboxdomain.Question) time.Time {
	t.Helper()
	it, _, err := d.Work.Get(ctx, workapp.RefKey(inboxapp.KindQuestionTimeout, workdomain.DedupeKey(q.ID())))
	if err != nil {
		t.Fatal(err)
	}
	return it.Snapshot().Due
}

// A second answer, the same or another, is ErrAlreadySettled and changes
// nothing; someone else's question and a missing one are not found, and an
// answer that does not fit is refused without ending the question.
func TestAnswerTwiceReturnsSettled(t *testing.T) {
	t.Parallel()
	one(t, func(t *testing.T, d fx) {
		_, _, q := askedQuestion(t, d)
		u := questions(d)
		if _, err := u.Answer(ctx, p1, q.ID(), pickDB("Nope")); !errors.Is(err, inboxdomain.ErrInvalidAnswer) {
			t.Fatalf("invalid answer: %v", err)
		}
		if o := concluded(t, d, q); !o.Pending() {
			t.Fatalf("an invalid answer concluded the question: %+v", o)
		}
		for name, c := range map[string]struct {
			p  kernel.Principal
			id inboxdomain.QuestionID
		}{"someone else": {kernel.Principal{Owner: "o2"}, q.ID()}, "missing": {p1, "q_none"}} {
			if _, err := u.Answer(ctx, c.p, c.id, pickDB("Postgres")); !errors.Is(err, inboxapp.ErrNotFound) {
				t.Fatalf("%s: %v, want ErrNotFound", name, err)
			}
		}
		first, err := u.Answer(ctx, p1, q.ID(), pickDB("MySQL"))
		if err != nil || first.Kind != inboxdomain.OutcomeAnswered {
			t.Fatalf("answer = %+v, %v", first, err)
		}
		v := execution(t, d, inboxapp.QuestionExec(q.ID())).Snapshot()
		for _, again := range []string{"MySQL", "Postgres"} {
			if _, err := u.Answer(ctx, p1, q.ID(), pickDB(again)); !errors.Is(err, inboxapp.ErrAlreadySettled) {
				t.Fatalf("answer %s again: %v, want ErrAlreadySettled", again, err)
			}
		}
		if after := execution(t, d, inboxapp.QuestionExec(q.ID())).Snapshot(); string(after.Result.Inline) != string(v.Result.Inline) {
			t.Fatalf("a second answer rewrote the result: %s", after.Result.Inline)
		}
		if err := u.ReportPresence(ctx, p1, q.ID(), inboxdomain.ClientReport{Client: "tab", Watching: true}); !errors.Is(err, inboxapp.ErrAlreadySettled) {
			t.Fatalf("presence on a settled question: %v", err)
		}
	})
}

// Granting an approval ends its question, wakes the run and queues no work
// of its own: the old system mounted only inside the Environment call,
// once the run resumed, so a run stopped right after the approval mounted
// nothing. The approval stays readable as granted for that call.
func TestApprovalAnswerOnlyWakesTheRun(t *testing.T) {
	t.Parallel()
	one(t, func(t *testing.T, d fx) {
		w, q := askedApproval(t, d)
		gen := attemptItem(t, d, w.Ref.Run).WaitGen
		before := workKinds(t, d)
		if _, err := questions(d).Answer(ctx, p1, q.ID(), approve(inboxdomain.ScopeOnce)); err != nil {
			t.Fatal(err)
		}
		if o := concluded(t, d, q); inboxdomain.DecisionOf(q.Kind(), o) != inboxdomain.DecisionApproved {
			t.Fatalf("outcome %+v", o)
		}
		if attemptItem(t, d, w.Ref.Run).WaitGen != gen+1 {
			t.Fatal("the answer did not wake the run")
		}
		if got := workKinds(t, d); !slices.Equal(got, before) {
			t.Fatalf("work kinds %v after the answer, want %v", got, before)
		}
		ref, st, err := questions(d).LatestApproval(ctx, owner, w.Branch, "m1")
		if err != nil || ref != q.Ref() || st != (inboxdomain.ApprovalState{Status: inboxdomain.ApprovalApproved, Scope: inboxdomain.ScopeOnce}) {
			t.Fatalf("latest approval %+v %+v, %v", ref, st, err)
		}
	})
}

// workKinds are the distinct kinds of d's work items, sorted.
func workKinds(t *testing.T, d fx) []string {
	t.Helper()
	var out []string
	err := d.DB.InTx(ctx, func(_ context.Context, tx store.Tx) error {
		out = nil
		rows, err := query.Of(tx).Query(`SELECT DISTINCT kind FROM work_items ORDER BY kind`)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var k string
			if err := rows.Scan(&k); err != nil {
				return err
			}
			out = append(out, k)
		}
		return rows.Err()
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// Port of TestApprovalTimesOutAsDenial: a due approval ends timed out and
// an answer is too late.
func TestApprovalTimesOutAsDenial(t *testing.T) {
	t.Parallel()
	one(t, func(t *testing.T, d fx) {
		_, q := askedApproval(t, d)
		pres := inboxdomain.NewPresence(q.PresenceKey())
		d.Stores.Clock = logicalclock.New(q.Deadline(pres))
		if err := questions(d).TimeOut(ctx, q.ID()); err != nil {
			t.Fatal(err)
		}
		if o := concluded(t, d, q); inboxdomain.DecisionOf(q.Kind(), o) != inboxdomain.DecisionTimedOut {
			t.Fatalf("outcome %+v", o)
		}
		if _, err := questions(d).Answer(ctx, p1, q.ID(), approve(inboxdomain.ScopeOnce)); !errors.Is(err, inboxapp.ErrAlreadySettled) {
			t.Fatalf("answer after the timeout: %v", err)
		}
	})
}
