package app_test

import (
	"errors"
	"maps"
	"strings"
	"testing"

	convdomain "github.com/mochyai/mochy/internal/conversation/domain"
	inboxapp "github.com/mochyai/mochy/internal/inbox/app"
	inboxdomain "github.com/mochyai/mochy/internal/inbox/domain"
	"github.com/mochyai/mochy/internal/kernel"
	runapp "github.com/mochyai/mochy/internal/run/app"
	"github.com/mochyai/mochy/internal/run/domain"
)

// The commands and queries that take a caller but are not admissions
// (TestAdmissionRefusesAnotherOwner has those): another owner's call on
// u1's live run, branch or question is refused with the same answer an
// unknown id gets, and no row changes. A stop is the exception by design:
// keys are scoped to their owner, so the other owner's stop of an unseen
// key only records that owner's own early stop.
func TestOwnerBoundaryAtCommands(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name string
		do   func(t *testing.T, r *rig, w liveWorld) error
		want error
		// stops is the early-stop rows the call records for the caller.
		stops int
	}{
		{"delete a branch", func(t *testing.T, r *rig, w liveWorld) error {
			_, err := deleteBranch(r.fx).Do(ctx, p2.Owner, w.branch)
			return err
		}, convdomain.ErrForbidden, 0},
		{"answer a question", func(t *testing.T, r *rig, w liveWorld) error {
			_, err := questions(r.fx).Answer(ctx, p2, w.question.ID(), pickDB("Postgres"))
			return err
		}, inboxapp.ErrNotFound, 0},
		{"stop a run by its key", func(t *testing.T, r *rig, w liveWorld) error {
			return runapp.NewStopByKey(r.Runs, inboxapp.NewWithdrawItem(r.Stores.InboxDeps()).Do, r.Exec).Do(ctx, p2, r.run(t, w.run).AdmitKey)
		}, nil, 1},
		{"take over a busy branch", func(t *testing.T, r *rig, w liveWorld) error {
			return r.sendNow().TakeOver(ctx, p2, w.branch)
		}, domain.ErrForbidden, 0},
		{"read a run", func(t *testing.T, r *rig, w liveWorld) error {
			_, err := runapp.NewQueries(r.Runs).GetRun(ctx, p2, w.run)
			return err
		}, domain.ErrRunNotFound, 0},
		{"list active runs", func(t *testing.T, r *rig, w liveWorld) error {
			vs, err := runapp.NewQueries(r.Runs).ListActiveRuns(ctx, p2, nil)
			if err == nil && len(vs) != 0 {
				err = errors.New("another owner's run is listed")
			}
			return err
		}, nil, 0},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			oneRig(t, func(t *testing.T, r *rig) {
				asked, _, q := askedQuestion(t, r.fx)
				w := liveWorld{branch: asked.Branch, run: asked.Ref.Run, question: q}
				before := tableRows(t, r.DB)
				if err := c.do(t, r, w); !errors.Is(err, c.want) || c.want == nil && err != nil {
					t.Fatalf("err = %v, want %v", err, c.want)
				}
				before["execution_early_stops"] += c.stops
				if after := tableRows(t, r.DB); !maps.Equal(after, before) {
					t.Fatalf("a foreign call changed rows: %+v -> %+v", before, after)
				}
				if r.run(t, w.run).Stopping() || !concluded(t, r.fx, q).Pending() {
					t.Fatal("a foreign call changed the run or its question")
				}
			})
		})
	}
}

// liveWorld is u1's one live run: asking a question, on its branch.
type liveWorld struct {
	branch   kernel.BranchID
	run      kernel.RunID
	question inboxdomain.Question
}

// A sub-agent follow-up names a session of the caller's own conversation:
// another owner's branch is refused as no sub-agent of this conversation,
// and nothing is written.
func TestDelegationRefusesAnotherOwnersSession(t *testing.T) {
	t.Parallel()
	oneRig(t, func(t *testing.T, r *rig) {
		parent := answered(t, r.fx, "1")
		child := r.idle(t, "2")
		before := tableRows(t, r.DB)
		in := runapp.DelegationIntent{Task: "again", Session: child.Branch}
		err := runapp.NewDelegations(r.Runs, r.Stores.Conversation).Check(ctx, p2.Owner, parent.Ref.Run, in)
		if err == nil || !strings.Contains(err.Error(), "is not a sub-agent started by this conversation") {
			t.Fatalf("err = %v", err)
		}
		if after := tableRows(t, r.DB); !maps.Equal(after, before) {
			t.Fatalf("a refused check changed rows: %+v -> %+v", before, after)
		}
	})
}
