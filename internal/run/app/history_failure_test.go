package app_test

import (
	"context"
	"fmt"
	"testing"
	"time"

	convapp "github.com/mochyai/mochy/internal/conversation/app"
	execdomain "github.com/mochyai/mochy/internal/execution/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/msg/wire"
	runapp "github.com/mochyai/mochy/internal/run/app"
	loop "github.com/mochyai/mochy/internal/run/app/loop"
	rundomain "github.com/mochyai/mochy/internal/run/domain"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/storetest/matrix"
	"github.com/mochyai/mochy/internal/tool"
	workdomain "github.com/mochyai/mochy/internal/work/domain"
)

type brokenHistory struct{ reads int }

func (h *brokenHistory) ReadMessages(context.Context, kernel.BranchID) (convapp.History, error) {
	h.reads++
	return convapp.History{}, fmt.Errorf("history unavailable: %w", store.ErrRetryable)
}

type noTools struct{}

func (noTools) Select(kernel.OwnerID, tool.Selection) ([]wire.ToolSnapshot, map[string]tool.Traits) {
	return nil, nil
}
func (noTools) Snapshot(string) (wire.ToolSnapshot, bool) { return wire.ToolSnapshot{}, false }
func (noTools) Traits(string) (tool.Traits, bool)         { return tool.Traits{}, false }
func (noTools) AbortDetached(kernel.ExecID)               {}

func TestHistoryReadKeepsFailing(t *testing.T) {
	t.Parallel()
	matrix.Run(t, migrations, func(t *testing.T, db store.DB) {
		d := newDepsWired(t, db)
		r := newRig(t, d)
		out, err := r.admission().AdmitRun(t.Context(), p1, runapp.AdmitRunInput{Target: rundomain.NewTree(), Key: "history", Message: text("hi")})
		if err != nil {
			t.Fatal(err)
		}
		history := new(brokenHistory)
		driver := loop.NewDriver(loop.Ports{History: history, Tools: noTools{}}, d.Loop(), nil, loop.Options{Clock: d.Clock})
		deps := r.attemptDeps()
		deps.Drive = driver.Drive
		attempts := runapp.NewAttempts(deps)
		handler := attemptHandler(t, d, attempts)
		spec, _ := kinds(runapp.KindAttempt)
		now := time.Now()
		for n := 0; ; n++ {
			if n > spec.MaxAttempts {
				t.Fatal("attempts exceeded retry budget")
			}
			in := claimAt(t, d, out.Run, now)
			outcome := handler.Handle(t.Context(), in)
			if outcome.Kind != workdomain.OutcomeFailed || !outcome.Retryable {
				t.Fatalf("outcome %+v", outcome)
			}
			state, err := d.Work.End(t.Context(), in.No, in.Lease, outcome, now, spec)
			if err != nil {
				t.Fatal(err)
			}
			if state == workdomain.Dead {
				break
			}
			now = now.Add(time.Hour)
		}
		if history.reads != spec.MaxAttempts+1 {
			t.Fatalf("history reads %d, want %d", history.reads, spec.MaxAttempts+1)
		}
		run := r.run(t, out.Run)
		if !run.Ended() || run.Outcome.Status != execdomain.Failed {
			t.Fatalf("run %+v", run)
		}
		if next := r.send(t, out.Branch, "next"); next.Queued {
			t.Fatal("failed history read retained writer slot")
		}
	})
}
