package app_test

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	execdomain "github.com/mochyai/mochy/internal/execution/domain"
	inboxapp "github.com/mochyai/mochy/internal/inbox/app"
	rundomain "github.com/mochyai/mochy/internal/run/domain"
	"github.com/mochyai/mochy/internal/store/storetest"
)

// A question's answer, its run's end and its branch's delete land one
// after another, in each of the six orders. Whichever order, the question
// is settled once, the run ends once with one seal, and the deleted branch
// is sent no notice.
func TestAnswerRunEndDeleteInEveryOrder(t *testing.T) {
	t.Parallel()
	orders := [][3]string{{"answer", "end", "delete"}, {"answer", "delete", "end"}, {"end", "answer", "delete"},
		{"end", "delete", "answer"}, {"delete", "answer", "end"}, {"delete", "end", "answer"}}
	for _, order := range orders {
		t.Run(fmt.Sprint(order), func(t *testing.T) {
			t.Parallel()
			rigs(t, func(t *testing.T, r *rig) {
				w, _, q := askedQuestionOn(t, r.fx, "ordered")
				plan := endPlan(t, r.fx, w.Ref.Run, w.Ref.Lease, rundomain.Stopped())
				for _, step := range order {
					var err error
					switch step {
					case "answer":
						_, err = questions(r.fx).Answer(t.Context(), p1, q.ID(), pickDB("Postgres"))
						if err != nil && !errors.Is(err, inboxapp.ErrAlreadySettled) && !errors.Is(err, inboxapp.ErrNotFound) {
							t.Fatalf("answer: %v", err)
						}
						continue
					case "end":
						err = r.EndRun(t.Context(), plan)
					case "delete":
						_, err = deleteBranch(r.fx).Do(t.Context(), owner, w.Branch)
					}
					if err != nil {
						t.Fatalf("%s: %v", step, err)
					}
				}
				if e := execution(t, r.fx, inboxapp.QuestionExec(q.ID())); !e.IsEnded() {
					t.Fatalf("question %s", e.State())
				}
				if !r.run(t, w.Ref.Run).Ended() || count(chunks(t, r.fx, w), execdomain.ChunkSeal) != 1 {
					t.Fatal("run did not end exactly once")
				}
				if ns := notices(t, r.fx, w.Branch); len(ns) != 0 {
					t.Fatalf("deleted branch received %d notices", len(ns))
				}
			})
		})
	}
}

// The same three commit at once on three pools, 200 rounds over.
func TestAnswerRunEndDeleteRace(t *testing.T) {
	t.Parallel()
	var redos storetest.Redos
	procs := pgProcesses(t, 3, &redos)
	r := procs[0]
	for i := range 200 {
		w, _, q := askedQuestionOn(t, r.fx, fmt.Sprintf("ard%d", i))
		plan := endPlan(t, r.fx, w.Ref.Run, w.Ref.Lease, rundomain.Stopped())
		var answerErr, endErr, deleteErr error
		var wg sync.WaitGroup
		wg.Go(func() { _, answerErr = questions(procs[1].fx).Answer(t.Context(), p1, q.ID(), pickDB("Postgres")) })
		wg.Go(func() { endErr = r.EndRun(t.Context(), plan) })
		wg.Go(func() { _, deleteErr = deleteBranch(procs[2].fx).Do(t.Context(), owner, w.Branch) })
		wg.Wait()
		if endErr != nil || deleteErr != nil {
			t.Fatalf("round %d: end %v, delete %v", i, endErr, deleteErr)
		}
		if answerErr != nil && !errors.Is(answerErr, inboxapp.ErrAlreadySettled) && !errors.Is(answerErr, inboxapp.ErrNotFound) {
			t.Fatalf("round %d: answer %v", i, answerErr)
		}
		if e := execution(t, r.fx, inboxapp.QuestionExec(q.ID())); !e.IsEnded() {
			t.Fatalf("round %d: question %s", i, e.State())
		}
		if !r.run(t, w.Ref.Run).Ended() || count(chunks(t, r.fx, w), execdomain.ChunkSeal) != 1 {
			t.Fatalf("round %d: run did not end exactly once", i)
		}
		if ns := notices(t, r.fx, w.Branch); len(ns) != 0 {
			t.Fatalf("round %d: deleted branch received %d notices", i, len(ns))
		}
	}
	if redos.Counts().Deadlock != 0 {
		t.Fatalf("deadlocks %+v", redos.Counts())
	}
}
