package sql_test

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/agent/app"
	agentsql "github.com/mochyai/mochy/internal/agent/data/sql"
	"github.com/mochyai/mochy/internal/agent/domain"
	"github.com/mochyai/mochy/internal/kernel"
	modelapp "github.com/mochyai/mochy/internal/model/app"
	modeldomain "github.com/mochyai/mochy/internal/model/domain"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/storetest/matrix"
	"github.com/mochyai/mochy/internal/testkit/logicalclock"
)

type countingDB struct {
	store.DB
	txCount   atomic.Int64
	readCount atomic.Int64
}

func (c *countingDB) InTx(ctx context.Context, fn func(context.Context, store.Tx) error, opts ...store.TxOption) error {
	c.txCount.Add(1)
	return c.DB.InTx(ctx, fn, opts...)
}

func (c *countingDB) Read(ctx context.Context, fn func(context.Context, store.Snapshot) error) error {
	c.readCount.Add(1)
	return c.DB.Read(ctx, fn)
}

type testModelCatalog struct{}

func (testModelCatalog) Capabilities(context.Context, kernel.OwnerID, modeldomain.ModelID) (modelapp.Capabilities, error) {
	c := modelapp.Capabilities{Key: "m1", Name: "Model 1", ContextWindow: 4096}
	c.Thinking.Levels = []kernel.ThinkingLevel{kernel.ThinkingOff}
	return c, nil
}

type testToolGroups struct{}

func (testToolGroups) KnownGroups([]string) error { return nil }

func TestAgentPureReadsUseSnapshotNotInTx(t *testing.T) {
	t.Parallel()
	matrix.Run(t, []store.Migrations{agentsql.Migrations()}, func(t *testing.T, rawDB store.DB) {
		ctx := t.Context()
		clk := logicalclock.New(time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC))
		cdb := &countingDB{DB: rawDB}
		st := agentsql.New(cdb, clk)

		owner := kernel.OwnerID("alice")
		tree := kernel.TreeID("t-snap")
		branch := kernel.BranchID("b-snap")

		// Seed a draft and a branch selection using write transactions.
		draftSpec := domain.Spec{Name: "Draft", Mode: domain.ModeAgent, Model: "m1"}
		dr, _, err := domain.StartDraft(owner, tree, domain.PresetRef{Kind: domain.RefBuiltin, ID: "builtin:agent"}, draftSpec)
		if err != nil {
			t.Fatal(err)
		}
		if err := rawDB.InTx(ctx, func(_ context.Context, tx store.Tx) error {
			return st.Bind(tx).Drafts.Save(dr, 0)
		}); err != nil {
			t.Fatal(err)
		}

		resolve := app.NewResolveRunConfig(st, cdb, st.Bind, testModelCatalog{}, testToolGroups{}, nil, nil, app.WithReadBinder(st.BindRead))
		selections := app.NewBranchSelectionService(resolve, cdb, st.Bind, clk)
		if _, err := selections.Put(ctx, owner, branch, app.RunSelection{UseDraft: tree}, 0); err != nil {
			t.Fatal(err)
		}

		// Reset counters before exercising all three pure-read paths.
		cdb.txCount.Store(0)
		cdb.readCount.Store(0)

		// 1. GetDraft with ReadBinder.
		getDraft := app.NewGetDraft(cdb, st.Bind, st.BindRead)
		gotDraft, err := getDraft.Do(ctx, kernel.Principal{Owner: owner}, tree)
		if err != nil || gotDraft == nil || gotDraft.Spec().Name != "Draft" {
			t.Fatalf("GetDraft = (%+v, %v)", gotDraft, err)
		}

		// 2. BranchSelectionService.Get (auto-inherits ReadBinder from resolve).
		gotSel, err := selections.Get(ctx, owner, branch)
		if err != nil || gotSel == nil || gotSel.Selection.UseDraft != tree {
			t.Fatalf("BranchSelectionService.Get = (%+v, %v)", gotSel, err)
		}

		// 3. ResolveRunConfig.Do with UseDraft (uses WithReadBinder).
		if _, err := resolve.Do(ctx, owner, domain.AgentChoice{UseDraft: tree}, domain.RunOverrides{}); err != nil {
			t.Fatalf("ResolveRunConfig.Do = %v", err)
		}

		if got := cdb.txCount.Load(); got != 0 {
			t.Fatalf("pure reads opened %d write InTx transactions, want 0", got)
		}
		if got := cdb.readCount.Load(); got < 3 {
			t.Fatalf("pure reads executed %d db.Read snapshots, want >= 3", got)
		}
	})
}
