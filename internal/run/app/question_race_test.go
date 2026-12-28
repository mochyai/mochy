package app_test

import (
	"errors"
	"fmt"
	inboxapp "github.com/mochyai/mochy/internal/inbox/app"
	"sync"
	"testing"
	"time"

	execdomain "github.com/mochyai/mochy/internal/execution/domain"
	inboxdomain "github.com/mochyai/mochy/internal/inbox/domain"
	runapp "github.com/mochyai/mochy/internal/run/app"
	"github.com/mochyai/mochy/internal/testkit/logicalclock"
)

// Ports TestQuestionRegistry_AnswerTimeoutRaceHasOneWinner and
// TestQuestionRegistry_RacingOutcomesSettleOnce: at the deadline an answer,
// the timeout job and a send-now race. The question concludes once with the
// winner's outcome, its execution ends once, the run is woken once, and an
// answer that lost is refused.
func TestQuestionOutcomesRaceSettleOnce(t *testing.T) {
	t.Parallel()
	// The fixture's round uses fixed node ids, so each round has its own
	// database.
	for i := range 10 {
		both(t, func(t *testing.T, d fx) {
			clock := logicalclock.New(time.Date(2026, 11, 7, 12, 0, 0, 0, time.UTC))
			d.Stores.Clock, d.Away = clock, inboxdomain.AwayPolicy{AwayTimeout: time.Minute}
			job := questions(d)
			w, _, q := askedQuestionOn(t, d, "1")
			gen := attemptItem(t, d, w.Ref.Run).WaitGen
			clock.AdvanceTo(q.AskedAt().Add(time.Minute))
			var answerErr, timeoutErr, sendErr error
			var wg sync.WaitGroup
			wg.Go(func() { _, answerErr = job.Answer(ctx, p1, q.ID(), pickDB("Postgres")) })
			wg.Go(func() { timeoutErr = job.TimeOut(ctx, q.ID()) })
			wg.Go(func() {
				sendErr = runapp.Release(d.Stores, ctx, sendNowPlan(t, d, w.Ref.Run, w.Branch, fmt.Sprintf("k%d", i), "instead"))
			})
			wg.Wait()
			if timeoutErr != nil || sendErr != nil {
				t.Fatalf("round %d: timeout %v, send-now %v", i, timeoutErr, sendErr)
			}
			o := concluded(t, d, q)
			switch {
			case o.Kind == inboxdomain.OutcomeAnswered && answerErr == nil:
			case o.Kind != inboxdomain.OutcomeAnswered && errors.Is(answerErr, inboxapp.ErrAlreadySettled):
			default:
				t.Fatalf("round %d: outcome %+v, answer %v", i, o, answerErr)
			}
			if o.Kind != inboxdomain.OutcomeAnswered && o.Kind != inboxdomain.OutcomeTimedOut && o.Kind != inboxdomain.OutcomeSuperseded {
				t.Fatalf("round %d: outcome %+v", i, o)
			}
			if e := execution(t, d, inboxapp.QuestionExec(q.ID())); !e.IsEnded() || e.Outcome().Status == execdomain.Status("") {
				t.Fatalf("round %d: question execution %s %+v", i, e.State(), e.Outcome())
			}
			if got := attemptItem(t, d, w.Ref.Run).WaitGen; got != gen+1 {
				t.Fatalf("round %d: WaitGen %d -> %d, want the run woken once", i, gen, got)
			}
			if again := concluded(t, d, q); again.Kind != o.Kind {
				t.Fatalf("round %d: outcome moved %+v -> %+v", i, o, again)
			}
		})
	}
}
