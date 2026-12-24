package app_test

import (
	"bytes"
	"testing"
	"time"

	agentdomain "github.com/mochyai/mochy/internal/agent/domain"
	runapp "github.com/mochyai/mochy/internal/run/app"
	"github.com/mochyai/mochy/internal/run/domain"
	ldomain "github.com/mochyai/mochy/internal/run/domain/loop"
)

// Ports TestInboxRunConfigIsPerBranch: a wake with nothing but a notice
// repeats its own branch's last run; a sibling's newer run does not leak
// into it.
func TestWakeConfigIsPerBranch(t *testing.T) {
	t.Parallel()
	oneRig(t, func(t *testing.T, r *rig) {
		src := r.idle(t, "1")
		own := r.run(t, src.Ref.Run).Config
		r.config = domain.ConfigSnapshot{Body: snapshot("sibling"), Mode: agentdomain.ModeChat, FgWindow: time.Second}
		sib, err := r.admission().Regenerate(ctx, p1, runapp.RegenerateInput{Branch: src.Branch, Key: "g1",
			Agent: &runapp.AgentSelection{Model: "m2"}})
		if err != nil || sib.Branch == src.Branch {
			t.Fatalf("sibling %+v, %v", sib, err)
		}
		if got := r.run(t, sib.Run).Config; !bytes.Equal(got.Body, snapshot("sibling")) {
			t.Fatalf("sibling config %q", got.Body)
		}
		r.notice(t, src.Branch, "x1")
		lease := r.lease(t, sib.Run)
		sw := runWrite(t, r.fx, sib.Run, lease)
		open(t, r.fx, sw)
		if _, err := writes(r.fx).ClaimInputs(t.Context(), sw, ldomain.ClaimPlan{}, nil, nil); err != nil {
			t.Fatal(err)
		}
		if claimed, err := r.Stores.Inbox.Claimed(t.Context(), sib.Run); err != nil || len(claimed) != 0 {
			t.Fatalf("sibling claimed %d: %v", len(claimed), err)
		}
		if pending, err := r.Inbox.Queue(t.Context(), owner, src.Branch); err != nil || len(pending) != 1 {
			t.Fatalf("source pending %d: %v", len(pending), err)
		}

		if err := r.wakes().WakeOnFacts(ctx, runapp.WakeJob{Kind: runapp.WakeBranch, Owner: owner, Branch: src.Branch}, "item1"); err != nil {
			t.Fatal(err)
		}
		last, err := r.Runs.Last(ctx, src.Branch)
		if err != nil || last.ID == src.Ref.Run || last.Kind != domain.KindWake {
			t.Fatalf("last run on the source %+v, %v; want the wake", last, err)
		}
		if claimed, err := r.Stores.Inbox.Claimed(t.Context(), last.ID); err != nil || len(claimed) != 1 {
			t.Fatalf("source wake claimed %d: %v", len(claimed), err)
		}
		if active, err := r.Runs.Active(t.Context(), sib.Branch); err != nil || active == nil || active.ID != sib.Run {
			t.Fatalf("sibling active %+v: %v", active, err)
		}
		if !bytes.Equal(last.Config.Body, own.Body) || last.Config.Mode != own.Mode {
			t.Fatalf("wake config %q %s, want the branch's own %q %s", last.Config.Body, last.Config.Mode, own.Body, own.Mode)
		}
	})
}
