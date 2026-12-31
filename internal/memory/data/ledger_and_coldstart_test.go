package data_test

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	envdata "github.com/mochyai/mochy/internal/environment/data"
	envdomain "github.com/mochyai/mochy/internal/environment/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/memory/app"
	"github.com/mochyai/mochy/internal/memory/domain"
	modelapp "github.com/mochyai/mochy/internal/model/app"
	modelsql "github.com/mochyai/mochy/internal/model/data/sql"
	modeldomain "github.com/mochyai/mochy/internal/model/domain"
	"github.com/mochyai/mochy/internal/msg/wire"
	loopapp "github.com/mochyai/mochy/internal/run/app/loop"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/storetest/matrix"
	toolsdomain "github.com/mochyai/mochy/internal/tools/domain"
	workapp "github.com/mochyai/mochy/internal/work/app"
	workdomain "github.com/mochyai/mochy/internal/work/domain"
)

// Local memory root is never created while memory is off; once enabled,
// ContributeEpoch creates it on first foreground entry, and Maintain recreates
// it if deleted externally.
func TestLocalMemoryColdStartEnsureRoot(t *testing.T) {
	t.Parallel()
	runMatrix(t, func(t *testing.T, db store.DB) {
		rootDir := filepath.Join(t.TempDir(), "memories")
		local := newTestLocalTree(t, db, rootDir)
		f := newFxWith(t, db, func(d app.Deps) app.Deps {
			d.Tree = local
			return d
		})

		// Disabled: neither ContributeEpoch nor Maintain creates rootDir.
		f.enable(false)
		if _, err := f.svc.ContributeEpoch(f.ctx(), loopapp.EpochReq{Owner: f.owner, Tools: []string{"Read", "Write"}}); err != nil {
			t.Fatalf("ContributeEpoch while off: %v", err)
		}
		payload, err := json.Marshal(app.Task{Owner: f.owner, ScopeID: domain.DefaultScopeID, Epoch: 0})
		must(t, "marshal task", err)
		if out := f.svc.Maintain(f.ctx(), workapp.AttemptInput{Payload: payload}); out.Kind != workdomain.OutcomeSucceeded {
			t.Fatalf("Maintain while off = %+v", out)
		}
		if _, err := os.Stat(rootDir); !errors.Is(err, fs.ErrNotExist) {
			t.Fatalf("rootDir created while memory off: %v", err)
		}

		// Enabled: ContributeEpoch creates rootDir idempotently.
		f.enable(true)
		frags, err := f.svc.ContributeEpoch(f.ctx(), loopapp.EpochReq{Owner: f.owner, Tools: []string{"Read", "Write"}})
		if err != nil || len(frags) != 1 {
			t.Fatalf("ContributeEpoch while on = (%d frags, %v)", len(frags), err)
		}
		if st, err := os.Stat(rootDir); err != nil || !st.IsDir() {
			t.Fatalf("rootDir missing after ContributeEpoch: (%v, %v)", st, err)
		}

		// External deletion: Maintain recreates rootDir before dispatching.
		must(t, "remove rootDir", os.RemoveAll(rootDir))
		if out := f.svc.Maintain(f.ctx(), workapp.AttemptInput{Payload: payload}); out.Kind != workdomain.OutcomeSucceeded {
			t.Fatalf("Maintain after delete = %+v", out)
		}
		if st, err := os.Stat(rootDir); err != nil || !st.IsDir() {
			t.Fatalf("rootDir not recreated by Maintain: (%v, %v)", st, err)
		}
	})
}

// Maintenance settlement reads the hidden branch's committed tool ledger before
// advancing cursors or adopting manual edits, withholding settlement and backing
// off on incomplete ReadSession coverage, unread truncated diffs, or unrecovered
// file errors.
func TestMaintenanceLedgerSettlementAndBackoff(t *testing.T) {
	t.Parallel()
	matrix.Run(t, libAllMigs, func(t *testing.T, db store.DB) {
		l := newLibFx(t, db)
		br, head := l.seedBranch("ledger", []wire.Entry{
			uNode("I use Neovim for Go development."),
			aNode("Got it."),
			uNode("My projects live in ~/Projects."),
			aNode("Noted."),
		})

		// 1. Fake "No changes." without any ReadSession call -> cursor stays at 0 and backoff recorded.
		req1, ok := l.scheduleAndMaintain(br)
		if !ok {
			t.Fatal("pass 1 not dispatched")
		}
		l.appendToBranch(req1.run.Branch, 2, []wire.Entry{aNode("No changes.")})
		must(t, "end fake pass 1", fenceEnd(l.fx, maintEnded(l.owner, req1.run.Branch, req1.run.ID, "test-model", true)))
		if c, _ := fenceCursor(l.fx, br); c.BranchUpToSeq != 0 {
			t.Fatalf("fake pass 1 advanced cursor to %d, want 0", c.BranchUpToSeq)
		}
		if st := l.state(); st.ActiveRunID != "" || st.FailCount != 1 || st.BackoffUntil == nil {
			t.Fatalf("state after fake pass 1 = %+v, want cleared slot and fail_count=1", st)
		}

		// 2. Partial ReadSession coverage [2..3] when target is [2..head] -> still withheld.
		l.advance(domain.ComputeBackoff(1) + time.Second)
		req2, ok := l.scheduleAndMaintain(br)
		if !ok {
			t.Fatal("pass 2 not dispatched")
		}
		l.appendToBranch(req2.run.Branch, 2, append(readSessionLedgerNodes(br, 2, 3), aNode("Stopped early.")))
		must(t, "end partial pass 2", fenceEnd(l.fx, maintEnded(l.owner, req2.run.Branch, req2.run.ID, "test-model", true)))
		if c, _ := fenceCursor(l.fx, br); c.BranchUpToSeq != 0 {
			t.Fatalf("partial pass 2 advanced cursor to %d, want 0", c.BranchUpToSeq)
		}
		if st := l.state(); st.FailCount != 2 {
			t.Fatalf("FailCount after partial pass 2 = %d, want 2", st.FailCount)
		}

		// 3. Full ReadSession coverage + unrecovered Write failure -> withheld.
		l.advance(domain.ComputeBackoff(2) + time.Second)
		req3, ok := l.scheduleAndMaintain(br)
		if !ok {
			t.Fatal("pass 3 not dispatched")
		}
		writeFailNodes := []wire.Entry{
			wire.Node{ID: kernel.NodeID("n-" + uniq()), Role: wire.RoleAssistant, Parts: wire.Parts{
				wire.ToolCall{CallID: "c-wf", Name: toolsdomain.ToolWrite, Args: `{"file_path":"space:/.agents/memories/global/cards/a.md","content":"bad"}`},
			}},
			wire.Node{ID: kernel.NodeID("n-" + uniq()), Role: wire.RoleTool, Parts: wire.Parts{
				wire.ToolResult{CallID: "c-wf", Name: toolsdomain.ToolWrite, Status: wire.ToolError, Content: "invalid card frontmatter"},
			}},
		}
		l.appendToBranch(req3.run.Branch, 2, append(readSessionLedgerNodes(br, 2, head), append(writeFailNodes, aNode("Gave up."))...))
		must(t, "end write-fail pass 3", fenceEnd(l.fx, maintEnded(l.owner, req3.run.Branch, req3.run.ID, "test-model", true)))
		if c, _ := fenceCursor(l.fx, br); c.BranchUpToSeq != 0 {
			t.Fatalf("write-fail pass 3 advanced cursor to %d, want 0", c.BranchUpToSeq)
		}

		// 4. Full ReadSession coverage + benign child not-found probe + legitimate "No changes." -> advances cursor and clears backoff.
		l.advance(domain.ComputeBackoff(3) + time.Second)
		req4, ok := l.scheduleAndMaintain(br)
		if !ok {
			t.Fatal("pass 4 not dispatched")
		}
		benignMiss := []wire.Entry{
			wire.Node{ID: kernel.NodeID("n-" + uniq()), Role: wire.RoleAssistant, Parts: wire.Parts{
				wire.ToolCall{CallID: "c-miss", Name: toolsdomain.ToolRead, Args: `{"file_path":"space:/.agents/memories/global/cards/none.md"}`},
			}},
			wire.Node{ID: kernel.NodeID("n-" + uniq()), Role: wire.RoleTool, Parts: wire.Parts{
				wire.ToolResult{CallID: "c-miss", Name: toolsdomain.ToolRead, Status: wire.ToolError, Content: "File does not exist: space:/.agents/memories/global/cards/none.md"},
			}},
		}
		l.appendToBranch(req4.run.Branch, 2, append(readSessionLedgerNodes(br, 2, head), append(benignMiss, aNode("No changes."))...))
		must(t, "end valid pass 4", fenceEnd(l.fx, maintEnded(l.owner, req4.run.Branch, req4.run.ID, "test-model", true)))
		if c, _ := fenceCursor(l.fx, br); c.BranchUpToSeq != head {
			t.Fatalf("valid pass 4 cursor = %d, want %d", c.BranchUpToSeq, head)
		}
		if st := l.state(); st.FailCount != 0 || st.BackoffUntil != nil {
			t.Fatalf("valid pass 4 did not clear backoff: %+v", st)
		}
	})
}

// Isolated branches are skipped in personal-boundary Maintain (clearing due_at
// without closing or dispatching) and filtered out of personal foreground
// recent uncovered sessions while remaining visible inside the same boundary.
func TestIsolatedBranchSkippedInMaintainAndRecentSessions(t *testing.T) {
	t.Parallel()
	matrix.Run(t, libAllMigs, func(t *testing.T, db store.DB) {
		l := newLibFx(t, db)
		envStore := envdata.New(db)
		l.sessions.EnvBranches = envStore.Branches

		isoBr, _ := l.seedBranch("iso-src", []wire.Entry{uNode("Isolated secret."), aNode("Ack.")})
		isoSibling, _ := l.seedBranch("iso-sib", []wire.Entry{uNode("Sibling in same boundary."), aNode("Ack.")})
		persCur, _ := l.seedBranch("pers-cur", []wire.Entry{uNode("Current personal chat."), aNode("Ack.")})
		persDue, _ := l.seedBranch("pers-due", []wire.Entry{uNode("Personal chat to extract."), aNode("Ack.")})

		// Mark isoBr and isoSibling inside the same isolated boundary B1.
		for _, br := range []kernel.BranchID{isoBr, isoSibling} {
			be, err := envdomain.NewBranchEnvWithBoundary(br, l.owner, kernel.TreeID("t-"+string(br)), envdomain.IsolatedBoundary("B1"))
			must(t, "new isolated branch env", err)
			if _, err := envStore.Branches.Save(l.ctx(), be, 0); err != nil {
				t.Fatalf("save isolated env %s: %v", br, err)
			}
		}

		// Foreground ContributeEpoch on personal branch sees persDue, NOT isoBr.
		fragsPers, err := l.svc.ContributeEpoch(l.ctx(), loopapp.EpochReq{
			Owner:  l.owner,
			Branch: persCur,
			Tools:  []string{"Read", "ReadSession"},
		})
		must(t, "ContributeEpoch personal", err)
		if len(fragsPers) != 1 || !strings.Contains(fragsPers[0], string(persDue)) || strings.Contains(fragsPers[0], string(isoBr)) {
			t.Fatalf("personal recent sessions mismatch:\n%v", fragsPers)
		}

		// Foreground ContributeEpoch on isoSibling sees isoBr (same boundary B1), NOT persDue.
		fragsIso, err := l.svc.ContributeEpoch(l.ctx(), loopapp.EpochReq{
			Owner:  l.owner,
			Branch: isoSibling,
			Tools:  []string{"Read", "ReadSession"},
		})
		must(t, "ContributeEpoch isolated", err)
		if len(fragsIso) != 1 || !strings.Contains(fragsIso[0], string(isoBr)) || strings.Contains(fragsIso[0], string(persDue)) {
			t.Fatalf("isolated recent sessions mismatch:\n%v", fragsIso)
		}

		// Schedule only isoBr first via ScheduleBranchDue (without firstEnable
		// backfill): Maintain skips isoBr without closing or dispatching, clearing
		// due_at; then scheduling persDue alongside isoBr dispatches persDue.
		l.inTx(func(_ context.Context, _ store.Tx, r app.Repos) error {
			_, err := r.V2.ScheduleBranchDue(l.owner, domain.DefaultScopeID, isoBr, l.clock.Now())
			return err
		})
		payload, err := json.Marshal(app.Task{Owner: l.owner, ScopeID: domain.DefaultScopeID, Epoch: 0})
		must(t, "marshal maintain", err)
		if out := l.svc.Maintain(l.ctx(), workapp.AttemptInput{Payload: payload}); out.Kind != workdomain.OutcomeSucceeded {
			t.Fatalf("Maintain(isoBr) = %+v, want succeeded", out)
		}
		isoCur, found := fenceCursor(l.fx, isoBr)
		if !found || isoCur.Closed || isoCur.DueAt != nil || isoCur.BranchUpToSeq != 0 {
			t.Fatalf("isolated cursor = (%+v, found=%v), want open, due_at=nil, upTo=0", isoCur, found)
		}
		if st := l.state(); st.ActiveRunID != "" {
			t.Fatalf("unexpected dispatch for isolated branch: ActiveRunID=%q Active=%+v", st.ActiveRunID, st.Active)
		}

		// Now schedule isoBr (earlier) and persDue (later) together: Maintain
		// skips isoBr and dispatches persDue without starvation.
		l.inTx(func(_ context.Context, _ store.Tx, r app.Repos) error {
			if _, err := r.V2.ScheduleBranchDue(l.owner, domain.DefaultScopeID, isoBr, l.clock.Now()); err != nil {
				return err
			}
			_, err := r.V2.ScheduleBranchDue(l.owner, domain.DefaultScopeID, persDue, l.clock.Now().Add(time.Second))
			return err
		})
		l.advance(2 * time.Second)
		if out := l.svc.Maintain(l.ctx(), workapp.AttemptInput{Payload: payload}); out.Kind != workdomain.OutcomeSucceeded {
			t.Fatalf("Maintain(isoBr+persDue) = %+v, want succeeded", out)
		}
		if st := l.state(); st.Active.Branch != persDue {
			t.Fatalf("dispatched branch = %q, want personal branch %q", st.Active.Branch, persDue)
		}
		l.releaseSlot(l.state().ActiveRunID)

		// After a Reset (ResetEpoch > 0), a new post-reset isolated session skipped
		// by Maintain (DueAt=nil, untainted) remains visible in recent sessions to
		// siblings in the same isolated boundary.
		l.inTx(func(_ context.Context, _ store.Tx, r app.Repos) error {
			_, err := r.V2.ResetScope(l.owner, domain.DefaultScopeID)
			return err
		})
		ep := l.state().ResetEpoch
		isoAfterReset, _ := l.seedBranch("iso-post-reset", []wire.Entry{uNode("Post-reset isolated work."), aNode("Ack.")})
		bePost, err := envdomain.NewBranchEnvWithBoundary(isoAfterReset, l.owner, kernel.TreeID("t-"+string(isoAfterReset)), envdomain.IsolatedBoundary("B1"))
		must(t, "new post-reset isolated branch env", err)
		if _, err := envStore.Branches.Save(l.ctx(), bePost, 0); err != nil {
			t.Fatalf("save post-reset isolated env: %v", err)
		}
		l.inTx(func(_ context.Context, _ store.Tx, r app.Repos) error {
			_, err := r.V2.ScheduleBranchDue(l.owner, domain.DefaultScopeID, isoAfterReset, l.clock.Now())
			return err
		})
		payloadEp, err := json.Marshal(app.Task{Owner: l.owner, ScopeID: domain.DefaultScopeID, Epoch: ep})
		must(t, "marshal post-reset maintain", err)
		if out := l.svc.Maintain(l.ctx(), workapp.AttemptInput{Payload: payloadEp}); out.Kind != workdomain.OutcomeSucceeded {
			t.Fatalf("Maintain post-reset = %+v, want succeeded", out)
		}
		fragsIsoPost, err := l.svc.ContributeEpoch(l.ctx(), loopapp.EpochReq{
			Owner:  l.owner,
			Branch: isoSibling,
			Tools:  []string{"Read", "ReadSession"},
		})
		must(t, "ContributeEpoch isolated post-reset", err)
		if len(fragsIsoPost) != 1 || !strings.Contains(fragsIsoPost[0], string(isoAfterReset)) {
			t.Fatalf("post-reset isolated session vanished for same-boundary sibling:\n%v", fragsIsoPost)
		}
	})
}

// Memory maintenance model selection skips text-output models whose
// SupportsTools is false (e.g. built-in multimodal text+image presets).
func TestMemoryModelSelectionRequiresSupportsTools(t *testing.T) {
	t.Parallel()
	matrix.Run(t, libAllMigs, func(t *testing.T, db store.DB) {
		var noToolsModel modelapp.DefaultModel
		for _, m := range modelapp.NewCatalog(nil, nil, nil).Presets() {
			if m.Caps.OutputsText() && !m.Caps.ToolsSupported() {
				noToolsModel = m
				break
			}
		}
		if noToolsModel.ID == "" {
			t.Fatal("expected at least one text-output built-in preset with SupportsTools=false")
		}
		yesTools := true
		toolCapableModel := modelapp.DefaultModel{
			ID: "tool-capable", Name: "Tool Capable", ContextWindow: 64000,
			Caps: modeldomain.Capabilities{
				SupportsTools: &yesTools,
				Modalities:    modeldomain.Modalities{In: []modeldomain.Modality{modeldomain.ModalityText}, Out: []modeldomain.Modality{modeldomain.ModalityText}},
			},
		}

		// 1. Default agent model has SupportsTools=false:
		// Maintain rejects it and reschedules via ProbePeriod (live Maintain item created),
		// and DefaultModel rejects it when configured as ConsolidationModel.
		dep1 := modelapp.NewDeployment(noToolsModel.ID, []modelapp.DefaultModel{noToolsModel, toolCapableModel}, nil, nil)
		defaults1 := modelapp.NewDefaults(dep1.Defaults, modelsql.NewSettings(db))
		catalog1 := modelapp.NewCatalog(modelsql.NewCatalog(db), modelsql.NewChannels(db), modelsql.NewRoutes(db), modelapp.WithDefaults(defaults1))
		f1 := newFxWith(t, db, func(d app.Deps) app.Deps {
			d.Models = catalog1
			d.ModelDefaults = defaults1
			return d
		}, func(c *domain.Config) { c.ConsolidationModel = "" })
		f1.enable(true)
		f1.inTx(func(_ context.Context, _ store.Tx, r app.Repos) error {
			_, err := r.V2.ScheduleBranchDue(f1.owner, domain.DefaultScopeID, fenceBranch("m1"), f1.clock.Now().Add(time.Minute))
			return err
		})
		editPutCards(f1, domain.GlobalCardsPrefix, "alpha")
		editRefresh(f1, domain.GlobalSectionID)
		f1.putFile(domain.GlobalSummaryRelPath, []byte("manual note\n"))
		p1, err := json.Marshal(app.Task{Owner: f1.owner, ScopeID: domain.DefaultScopeID, Epoch: 0})
		must(t, "marshal maintain 1", err)
		if out := f1.svc.Maintain(f1.ctx(), workapp.AttemptInput{Payload: p1}); out.Kind != workdomain.OutcomeSucceeded {
			t.Fatalf("Maintain with SupportsTools=false default = %+v, want OutcomeSucceeded", out)
		}
		if len(f1.live(app.KindMaintain)) != 1 {
			t.Fatalf("Maintain with SupportsTools=false default did not defer/reschedule: live=%d", len(f1.live(app.KindMaintain)))
		}

		// Fixed ConsolidationModel with SupportsTools=false is rejected by DefaultModel,
		// while SupportsTools=true is accepted.
		fFixedBad := newFxWith(t, db, func(d app.Deps) app.Deps {
			d.Models = catalog1
			d.ModelDefaults = defaults1
			return d
		}, func(c *domain.Config) { c.ConsolidationModel = noToolsModel.ID })
		if got, err := fFixedBad.svc.DefaultModel(fFixedBad.ctx(), fFixedBad.owner); err != nil || got != "" {
			t.Fatalf("DefaultModel(%s) = (%q, %v), want empty", noToolsModel.ID, got, err)
		}
		fFixedGood := newFxWith(t, db, func(d app.Deps) app.Deps {
			d.Models = catalog1
			d.ModelDefaults = defaults1
			return d
		}, func(c *domain.Config) { c.ConsolidationModel = "tool-capable" })
		if got, err := fFixedGood.svc.DefaultModel(fFixedGood.ctx(), fFixedGood.owner); err != nil || got != "tool-capable" {
			t.Fatalf("DefaultModel(tool-capable) = (%q, %v), want tool-capable", got, err)
		}

		// 2. Default agent model has SupportsTools=true: Maintain accepts it and
		// proceeds to dispatch without scheduling a waiting probe item.
		dep2 := modelapp.NewDeployment("tool-capable", []modelapp.DefaultModel{noToolsModel, toolCapableModel}, nil, nil)
		defaults2 := modelapp.NewDefaults(dep2.Defaults, modelsql.NewSettings(db))
		catalog2 := modelapp.NewCatalog(modelsql.NewCatalog(db), modelsql.NewChannels(db), modelsql.NewRoutes(db), modelapp.WithDefaults(defaults2))
		f2 := newFxWith(t, db, func(d app.Deps) app.Deps {
			d.Models = catalog2
			d.ModelDefaults = defaults2
			return d
		}, func(c *domain.Config) { c.ConsolidationModel = "" })
		f2.enable(true)
		f2.inTx(func(_ context.Context, _ store.Tx, r app.Repos) error {
			_, err := r.V2.ScheduleBranchDue(f2.owner, domain.DefaultScopeID, fenceBranch("m2"), f2.clock.Now().Add(time.Minute))
			return err
		})
		editPutCards(f2, domain.GlobalCardsPrefix, "alpha")
		editRefresh(f2, domain.GlobalSectionID)
		f2.putFile(domain.GlobalSummaryRelPath, []byte("manual note\n"))
		p2, err := json.Marshal(app.Task{Owner: f2.owner, ScopeID: domain.DefaultScopeID, Epoch: 0})
		must(t, "marshal maintain 2", err)
		if out := f2.svc.Maintain(f2.ctx(), workapp.AttemptInput{Payload: p2}); out.Kind != workdomain.OutcomeSucceeded {
			t.Fatalf("Maintain with SupportsTools=true default = %+v, want OutcomeSucceeded", out)
		}
		if len(f2.live(app.KindMaintain)) != 0 {
			t.Fatalf("Maintain with SupportsTools=true default deferred unexpectedly: live=%d", len(f2.live(app.KindMaintain)))
		}
	})
}
