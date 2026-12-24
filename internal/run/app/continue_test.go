package app_test

import (
	"bytes"
	"errors"
	"testing"
	"time"

	agentdomain "github.com/mochyai/mochy/internal/agent/domain"
	inboxdomain "github.com/mochyai/mochy/internal/inbox/domain"
	"github.com/mochyai/mochy/internal/kernel"
	modelsql "github.com/mochyai/mochy/internal/model/data/sql"
	"github.com/mochyai/mochy/internal/msg/wire"
	runapp "github.com/mochyai/mochy/internal/run/app"
	loopapp "github.com/mochyai/mochy/internal/run/app/loop"
	"github.com/mochyai/mochy/internal/run/domain"
	ldomain "github.com/mochyai/mochy/internal/run/domain/loop"
	"github.com/mochyai/mochy/internal/runevent"
)

// failedTurn is a run whose user turn reached the branch and which then
// failed, so the branch can continue.
func (r *rig) failedTurn(t *testing.T, id string) loopapp.Write {
	t.Helper()
	w := write(t, r.fx, id)
	open(t, r.fx, w)
	if _, err := writes(r.fx).ClaimInputs(ctx, w, ldomain.ClaimPlan{Items: pending(t, r.fx, w.Branch, inboxdomain.RoundBoundary)}, nil, nil); err != nil {
		t.Fatal(err)
	}
	if err := r.EndRun(ctx, endPlan(t, r.fx, w.Ref.Run, w.Ref.Lease, domain.Failed(runevent.FailureInternal))); err != nil {
		t.Fatal(err)
	}
	return w
}

// A continue with a selection resolves it; without one it reuses the
// config of the branch's last run, resolving nothing.
func TestContinueSelection(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name     string
		agent    *runapp.AgentSelection
		want     string
		resolved int
	}{
		{"selection resolves", &runapp.AgentSelection{Model: "m2"}, "fresh", 1},
		{"nil reuses the last run", nil, "cfg", 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			oneRig(t, func(t *testing.T, r *rig) {
				out := r.failedTurn(t, "1")
				r.config = domain.ConfigSnapshot{Body: snapshot("fresh"), Mode: agentdomain.ModeAgent, FgWindow: time.Minute}
				resolved := 0
				r.resolve = func() { resolved++ }
				next, err := r.admission().ContinueWith(ctx, p1, runapp.ContinueInput{Branch: out.Branch, Key: "c1", Agent: tt.agent})
				if err != nil {
					t.Fatal(err)
				}
				got := r.run(t, next.Run)
				if got.Kind != domain.KindContinue || !bytes.Equal(got.Config.Body, snapshot(tt.want)) || resolved != tt.resolved {
					t.Fatalf("run kind %s config %q resolved %d, want %q resolved %d", got.Kind, got.Config.Body, resolved, tt.want, tt.resolved)
				}
			})
		})
	}
}

// A continue's route and run share one transaction. Rollback must leave
// neither an orphan switch nor a spent channel for a competing continue.
func TestContinueCommitsTheSwitchWithTheRun(t *testing.T) {
	t.Parallel()
	rigs(t, func(t *testing.T, r *rig) {
		w := r.failedTurn(t, "switch")
		routes := modelsql.NewRoutes(r.DB)
		fail := errors.New("admission rolled back")
		r.Stores.Tx = &failAfterBody{Transactor: r.DB, left: 1, err: fail}
		in := runapp.ContinueInput{Branch: w.Branch, Key: "aborted", SwitchChannel: true, Channel: "a"}
		if _, err := r.admission().ContinueWith(t.Context(), p1, in); !errors.Is(err, fail) {
			t.Fatalf("admit: %v", err)
		}
		if row, _, err := routes.Route(t.Context(), owner, w.Branch); err != nil || row != nil {
			t.Fatalf("route after rollback = %+v, %v", row, err)
		}
		in.Key, in.Channel = "winner", "b"
		if _, err := r.admission().ContinueWith(t.Context(), p1, in); err != nil {
			t.Fatal(err)
		}
		if row, _, err := routes.Route(t.Context(), owner, w.Branch); err != nil || row == nil || row.Admit != "winner" || !row.Switch || row.Target != "b" {
			t.Fatalf("route after admission = %+v, %v", row, err)
		}
	})
}

func TestRunViewStartedAtAndConfig(t *testing.T) {
	t.Parallel()
	oneRig(t, func(t *testing.T, r *rig) {
		out, _ := r.admitOn(t, "k1")
		v, err := runapp.NewQueries(r.Runs).GetRun(ctx, p1, out.Run)
		if err != nil {
			t.Fatal(err)
		}
		if !v.StartedAt.Equal(r.run(t, out.Run).AdmittedAt) || !bytes.Equal(v.Config.Body, snapshot("cfg")) {
			t.Fatalf("view StartedAt %v Config %q", v.StartedAt, v.Config.Body)
		}
	})
}

// Regenerate forks a new branch of the source's tree, appends no message,
// is stoppable by its key and reuses the source's config when no agent is
// chosen.
func TestRegenerateForksWithoutMessage(t *testing.T) {
	t.Parallel()
	oneRig(t, func(t *testing.T, r *rig) {
		src := r.idle(t, "1")
		a := r.admission()
		out, err := a.Regenerate(ctx, p1, runapp.RegenerateInput{Branch: src.Branch, Key: "g1"})
		if err != nil {
			t.Fatal(err)
		}
		if out.Branch == src.Branch || out.Branch == "" || out.Tree != src.Tree || out.Run == "" || out.Queued {
			t.Fatalf("out = %+v, want a run on a new branch of %s", out, src.Tree)
		}
		if s := r.run(t, out.Run); s.Kind != domain.KindRegenerate || r.pendingTurns(t, out.Branch) != 0 {
			t.Fatalf("run kind %s, %d pending turns", s.Kind, r.pendingTurns(t, out.Branch))
		}
		if out.Exec != domain.UserRootExec(p1.Owner, "g1") {
			t.Fatalf("regenerate is not stoppable by its key: exec %s", out.Exec)
		}
		if got := r.resolved[len(r.resolved)-1]; got.branch != src.Branch || got.sel != nil {
			t.Fatalf("Resolve(%s, %v), want the source branch with no selection", got.branch, got.sel)
		}
		again, err := a.Regenerate(ctx, p1, runapp.RegenerateInput{Branch: src.Branch, Key: "g1"})
		if err != nil || !again.Replayed || again.Run != out.Run || again.Branch != out.Branch {
			t.Fatalf("retry = %+v, %v, want the first run replayed", again, err)
		}
	})
}

func TestRegenerateRefused(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name string
		in   func(src, gone kernel.BranchID) runapp.RegenerateInput
		want error
	}{
		{"no branch", func(_, _ kernel.BranchID) runapp.RegenerateInput { return runapp.RegenerateInput{Key: "g"} },
			domain.ErrRegenerateNeedsBranch},
		{"tree of another branch", func(src, _ kernel.BranchID) runapp.RegenerateInput {
			return runapp.RegenerateInput{Branch: src, Tree: "t2", Key: "g"}
		}, domain.ErrForbidden},
		{"deleted branch", func(_, gone kernel.BranchID) runapp.RegenerateInput {
			return runapp.RegenerateInput{Branch: gone, Key: "g"}
		}, wire.ErrBranchDeleted},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			oneRig(t, func(t *testing.T, r *rig) {
				src := r.idle(t, "1")
				gone := r.idle(t, "2").Branch
				r.deleteBranch(t, gone)
				before := r.runCount(t)
				_, err := r.admission().Regenerate(ctx, p1, c.in(src.Branch, gone))
				if !errors.Is(err, c.want) {
					t.Fatalf("err = %v, want %v", err, c.want)
				}
				if r.runCount(t) != before {
					t.Fatalf("refused regenerate committed %d runs", r.runCount(t)-before)
				}
			})
		})
	}
	if domain.ErrNoUserMessage.Error() != "regenerate: no user message to continue from" ||
		domain.ErrRegenerateNeedsBranch.Error() != "regenerate requires an existing branch" {
		t.Fatal("regenerate errors lost the old text")
	}
}

// Fork by message number and from the root are AdmitRun targets; the
// number and the root mark are part of the request hash.
func TestForkTargetsByNoAndRoot(t *testing.T) {
	t.Parallel()
	oneRig(t, func(t *testing.T, r *rig) {
		src := r.idle(t, "1")
		a := r.admission()
		in := runapp.AdmitRunInput{Target: domain.ForkAtNo(src.Tree, firstNo(t, r.fx, src.Branch)), Key: "f", Message: text("edit")}
		out, err := a.AdmitRun(ctx, p1, in)
		if err != nil {
			t.Fatalf("fork at no = %+v, %v", out, err)
		}
		in.Target = domain.ForkFromRoot(src.Tree)
		if _, err := a.AdmitRun(ctx, p1, in); !errors.Is(err, domain.ErrIdempotencyConflict) {
			t.Fatalf("same key at the root = %v, want ErrIdempotencyConflict", err)
		}
		in.Key = "r"
		if out, err := a.AdmitRun(ctx, p1, in); err != nil {
			t.Fatalf("fork from root = %+v, %v", out, err)
		}
	})
}
