package loop_test

import (
	"errors"
	"testing"

	"github.com/mochyai/mochy/internal/inbox/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/msg/wire"
	rundomain "github.com/mochyai/mochy/internal/run/domain"
	loopdomain "github.com/mochyai/mochy/internal/run/domain/loop"
)

// answered admits run id on a new tree, claims its message "hi <id>" as
// the user node and commits assistant node a<id>; it returns the write at
// the new head.
// regen is the plan Admission builds for a regeneration of src.
// render is the model's view of a branch: role:text per message.
// Port of TestRebuildRegenerateWithoutAnchorKeepsInput: a regeneration
// with no anchor forks a persistent branch at the last visible user node,
// appends no user turn, and a resumed attempt (another process reading the
// committed state) builds the same input; the original branch is unchanged.
func TestRegenerateWithoutAnchorKeepsInput(t *testing.T) {
	t.Parallel()
	both(t, func(t *testing.T, d fx) {
		src := answered(t, d, "1")
		p := regen(t, "g", src, rundomain.Regenerate(src.Branch, "", 0))
		if c, err := d.Admit(ctx, p); err != nil || c.Queued {
			t.Fatalf("Commit = %+v, %v", c, err)
		}
		want := []string{"user:hi 1"}
		if got := branchRender(t, d, p.Branch); !equal(got, want) {
			t.Fatalf("regenerated input %v, want %v", got, want)
		}
		resumed := newFx(t, d.DB)
		if got := branchRender(t, resumed, p.Branch); !equal(got, want) {
			t.Fatalf("resumed input %v, want %v", got, want)
		}
		if n := queue(t, d, p.Branch); n != 0 {
			t.Fatalf("regeneration queued %d user turns", n)
		}
		if got := branchRender(t, d, src.Branch); !equal(got, []string{"user:hi 1", "assistant:ok a1"}) {
			t.Fatalf("original branch changed: %v", got)
		}
	})
}

// Port of TestContinueRegeneratesTruncatedRound for regenerate: a round
// cut short (an incomplete assistant with a call) is not part of the
// regenerated input, which ends at the user node.
func TestRegenerateDropsTruncatedRound(t *testing.T) {
	t.Parallel()
	both(t, func(t *testing.T, d fx) {
		w := write(t, d, "1")
		open(t, d, w)
		c := writes(d)
		got, err := c.ClaimInputs(ctx, w, loopdomain.ClaimPlan{Items: pending(t, d, w.Branch, domain.RoundBoundary)}, nil, nil)
		if err != nil {
			t.Fatal(err)
		}
		w.Expected = got.Head
		rw := assistant(w, "a1")
		rw.Node.Incomplete = true
		rw.Node.Parts = wire.Parts{wire.Text{Text: "let me che"}, wire.ToolCall{CallID: "c1", Name: "probe", Args: "{}"}}
		if _, err := c.CommitRound(ctx, w, rw); err != nil {
			t.Fatal(err)
		}
		p := regen(t, "g", w, rundomain.Regenerate(w.Branch, "", 0))
		if _, err := d.Admit(ctx, p); err != nil {
			t.Fatal(err)
		}
		if got := branchRender(t, d, p.Branch); !equal(got, []string{"user:hi 1"}) {
			t.Fatalf("regenerated input %v, want the truncated round dropped", got)
		}
	})
}

func TestRegeneratePlanRefused(t *testing.T) {
	t.Parallel()
	both(t, func(t *testing.T, d fx) {
		bare := plan(t, "1", rundomain.NewTree(), "t-1", "b-1")
		bare.Message = nil // a tree with no user node
		if _, err := d.Admit(ctx, bare); err != nil {
			t.Fatal(err)
		}
		p := plan(t, "g1", rundomain.Regenerate(bare.Branch, "", 0), bare.Tree, "b-g1")
		p.Message = nil
		if _, err := d.Admit(ctx, p); !errors.Is(err, rundomain.ErrNoUserMessage) {
			t.Fatalf("no user node: err = %v", err)
		}
		other := answered(t, d, "2")
		no := firstNo(t, d, other.Branch)
		cross := plan(t, "g2", rundomain.Regenerate(bare.Branch, "", no), bare.Tree, "b-g2")
		cross.Message = nil
		if _, err := d.Admit(ctx, cross); !errors.Is(err, rundomain.ErrForbidden) {
			t.Fatalf("anchor of another tree: err = %v, want ErrForbidden", err)
		}
		fork := plan(t, "f", rundomain.ForkAtNo(bare.Tree, no), bare.Tree, "b-f")
		if _, err := d.Admit(ctx, fork); !errors.Is(err, rundomain.ErrForbidden) {
			t.Fatalf("fork at a node of another tree: err = %v, want ErrForbidden", err)
		}
		for _, id := range []kernel.RunID{"r-g1", "r-g2", "r-f"} {
			if _, err := d.Runs.Get(ctx, id); !errors.Is(err, rundomain.ErrRunNotFound) {
				t.Fatalf("refused admission inserted run %s: %v", id, err)
			}
		}
	})
}

// firstNo is the message number of b's first visible node.
// Forks by message number and from the root; a root edit is a sibling of
// the first user node.
func TestForkByNoAndFromRoot(t *testing.T) {
	t.Parallel()
	both(t, func(t *testing.T, d fx) {
		src := answered(t, d, "1")
		h, err := d.Conversation.BranchRows(ctx, owner, src.Branch)
		if err != nil || len(h.Rows) != 2 || h.Rows[0].Node.Role != wire.RoleUser {
			t.Fatalf("rows %+v, %v", h.Rows, err)
		}
		retry := plan(t, "n", rundomain.ForkAtNo(src.Tree, h.Rows[0].No), src.Tree, "b-n")
		retry.Message = nil
		if _, err := d.Admit(ctx, retry); err != nil {
			t.Fatal(err)
		}
		if got := branchRender(t, d, retry.Branch); !equal(got, []string{"user:hi 1"}) {
			t.Fatalf("fork at user No: %v", got)
		}
		root := plan(t, "root", rundomain.ForkFromRoot(src.Tree), src.Tree, "b-root")
		if _, err := d.Admit(ctx, root); err != nil {
			t.Fatal(err)
		}
		if got := branchRender(t, d, root.Branch); !equal(got, []string{"user:hi root"}) {
			t.Fatalf("root edit holds %v, want its own message only", got)
		}
	})
}
