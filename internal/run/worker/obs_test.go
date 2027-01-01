package worker_test

import (
	"context"
	"testing"

	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/obs"
	"github.com/mochyai/mochy/internal/run/app"
	"github.com/mochyai/mochy/internal/run/worker"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/toolrt"
	toolsapp "github.com/mochyai/mochy/internal/tools/app"
	workdomain "github.com/mochyai/mochy/internal/work/domain"
)

type corrRecorder struct {
	got obs.Correlation
}

func (r *corrRecorder) RunAttempt(ctx context.Context, _ app.Attempt) (app.AttemptResult, error) {
	r.got = obs.CorrelationOf(ctx)
	return app.AttemptResult{Kind: app.ResultDone}, nil
}

func (r *corrRecorder) FailAbandonedRunIn(context.Context, app.EndScope, app.GiveUp) error {
	return nil
}

type awaitCorrRecorder struct {
	got obs.Correlation
}

func (r *awaitCorrRecorder) Run(ctx context.Context, _ toolsapp.AwaitPayload, _ kernel.LeaseRef, _ <-chan struct{}) error {
	r.got = obs.CorrelationOf(ctx)
	return nil
}

func (r *awaitCorrRecorder) GivenUpIn(context.Context, store.Tx, workdomain.ItemID) error {
	return nil
}

func TestAttemptHandlerPropagatesRunCorrelation(t *testing.T) {
	payload, err := app.EncodeAttempt(app.AttemptPayload{Run: "run-42", Exec: "exec-1", Branch: "br-1"})
	if err != nil {
		t.Fatalf("EncodeAttempt: %v", err)
	}
	rec := &corrRecorder{}
	ctx := obs.WithWorkItem(t.Context(), "item-9")
	if _, err := worker.AttemptHandler(rec)(ctx, worker.Claim{Payload: payload, Lease: lease}); err != nil {
		t.Fatalf("AttemptHandler: %v", err)
	}
	if rec.got.RunID != "run-42" {
		t.Fatalf("RunID = %q, want %q", rec.got.RunID, "run-42")
	}
	if rec.got.WorkItem != "item-9" {
		t.Fatalf("WorkItem = %q, want %q", rec.got.WorkItem, "item-9")
	}
}

func TestAwaitHandlerPropagatesOwnerTreeRunCorrelation(t *testing.T) {
	payload, err := toolsapp.EncodeAwait(toolsapp.AwaitPayload{
		Scope: toolrt.AwaitScope{Owner: "owner-1", Run: "run-42", Exec: "exec-9"},
		Tree:  "tree-7",
	})
	if err != nil {
		t.Fatalf("EncodeAwait: %v", err)
	}
	rec := &awaitCorrRecorder{}
	if err := worker.AwaitHandler(rec)(t.Context(), payload, lease, nil); err != nil {
		t.Fatalf("AwaitHandler: %v", err)
	}
	if rec.got.OwnerID != "owner-1" || rec.got.TreeID != "tree-7" || rec.got.RunID != "run-42" {
		t.Fatalf("Correlation = %+v, want owner-1/tree-7/run-42", rec.got)
	}
}
