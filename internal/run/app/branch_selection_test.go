package app_test

import (
	"bytes"
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	agentapp "github.com/mochyai/mochy/internal/agent/app"
	"github.com/mochyai/mochy/internal/agent/data/skilldir"
	agentsql "github.com/mochyai/mochy/internal/agent/data/sql"
	agentdomain "github.com/mochyai/mochy/internal/agent/domain"
	executiondata "github.com/mochyai/mochy/internal/execution/data"
	inboxdomain "github.com/mochyai/mochy/internal/inbox/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/kernel/wallclock"
	modelapp "github.com/mochyai/mochy/internal/model/app"
	modeldomain "github.com/mochyai/mochy/internal/model/domain"
	runapp "github.com/mochyai/mochy/internal/run/app"
	rundomain "github.com/mochyai/mochy/internal/run/domain"
	loopdomain "github.com/mochyai/mochy/internal/run/domain/loop"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/storetest/matrix"
	"github.com/mochyai/mochy/internal/work/data"
)

type manualClock struct {
	wallclock.Clock
	t time.Time
}

func (c *manualClock) Now() time.Time { return c.t }

type multiModelCaps struct {
	caps map[modeldomain.ModelID]modelapp.Capabilities
}

func (m *multiModelCaps) Capabilities(_ context.Context, _ kernel.OwnerID, id modeldomain.ModelID) (modelapp.Capabilities, error) {
	c, ok := m.caps[id]
	if !ok {
		return modelapp.Capabilities{}, modelapp.ErrNotFound
	}
	return c, nil
}

func (m *multiModelCaps) Has(_ context.Context, _ kernel.OwnerID, _ string) (bool, error) {
	return true, nil
}

type selectionRig struct {
	fx
	agentStore *agentsql.Store
	selClock   *manualClock
	models     *multiModelCaps
	resolve    *agentapp.ResolveRunConfig
	selections *agentapp.BranchSelectionService
	configs    *runapp.Configs
	admission  *runapp.Admission
	wakes      *runapp.Wakes
}

func newSelectionRig(t *testing.T, db store.DB) *selectionRig {
	t.Helper()
	clk := wallclock.Clock{}
	ws := data.New(db, data.Options{Kinds: kinds})
	d := newFx(t, db, clk, ws, executionBatchOff())
	agentSt := agentsql.New(db, clk)
	d.Stores.Agent = agentSt.Bind

	mc := &multiModelCaps{caps: map[modeldomain.ModelID]modelapp.Capabilities{
		"m-text": {
			Key: "m-text", Name: "Text Model",
			In: []modeldomain.Modality{modeldomain.ModalityText}, Out: []modeldomain.Modality{modeldomain.ModalityText},
			ContextWindow: 128000, SupportsTools: true,
		},
		"m-text-2": {
			Key: "m-text-2", Name: "Text Model 2",
			In: []modeldomain.Modality{modeldomain.ModalityText}, Out: []modeldomain.Modality{modeldomain.ModalityText},
			ContextWindow: 128000, SupportsTools: true,
		},
		"m-image": {
			Key: "m-image", Name: "Pure Image Model",
			In: []modeldomain.Modality{modeldomain.ModalityText}, Out: []modeldomain.Modality{modeldomain.ModalityImage},
			Image: &modeldomain.ImageCapabilities{},
		},
	}}
	for id, c := range mc.caps {
		if id != "m-image" {
			c.Thinking.Levels = []kernel.ThinkingLevel{kernel.ThinkingOff, kernel.ThinkingHigh}
			c.Thinking.Default = kernel.ThinkingOff
			mc.caps[id] = c
		}
	}

	resolve := agentapp.NewResolveRunConfig(agentSt, db, agentSt.Bind, mc, groupsFake{}, skilldir.Open(""), noUserSkills{})
	selClock := &manualClock{t: time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)}
	sels := agentapp.NewBranchSelectionService(resolve, db, agentSt.Bind, selClock)
	cfgs := &runapp.Configs{
		Agents:     resolve,
		Selections: sels,
		Runs:       d.Runs,
		FgWindow:   time.Minute,
	}
	adm := runapp.NewAdmission(d.Runs, d.Stores.Conversation, cfgs, d.Stores, ownKeys{}, mc)
	wakes := runapp.NewWakes(adm, d.Stores.Inbox)
	return &selectionRig{
		fx:         d,
		agentStore: agentSt,
		selClock:   selClock,
		models:     mc,
		resolve:    resolve,
		selections: sels,
		configs:    cfgs,
		admission:  adm,
		wakes:      wakes,
	}
}

func (sr *selectionRig) createPreset(t *testing.T, id agentdomain.PresetID, spec agentdomain.Spec) agentdomain.Preset {
	t.Helper()
	p, _, err := agentdomain.NewPreset(owner, id, spec)
	if err != nil {
		t.Fatal(err)
	}
	out, err := sr.agentStore.Create(ctx, p)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func (sr *selectionRig) finishRun(t *testing.T, runID kernel.RunID, addAssistant bool) {
	t.Helper()
	in := claim(t, sr.fx, runID, time.Minute)
	w := runWrite(t, sr.fx, runID, in.Lease)
	open(t, sr.fx, w)
	if addAssistant {
		got, err := writes(sr.fx).ClaimInputs(ctx, w, loopdomain.ClaimPlan{Items: pending(t, sr.fx, w.Branch, inboxdomain.RoundBoundary)}, nil, nil)
		if err != nil {
			t.Fatalf("ClaimInputs: %v", err)
		}
		w.Expected = got.Head
		res, err := writes(sr.fx).CommitRound(ctx, w, assistant(w, "a-"+string(runID)))
		if err != nil {
			t.Fatalf("CommitRound: %v", err)
		}
		w.Expected = res.Head
	}
	if err := sr.EndRun(ctx, endPlan(t, sr.fx, runID, in.Lease, rundomain.Completed())); err != nil {
		t.Fatalf("EndRun: %v", err)
	}
}

func (sr *selectionRig) notice(t *testing.T, b kernel.BranchID, key string) {
	t.Helper()
	(&rig{fx: sr.fx}).notice(t, b, key)
}

func (sr *selectionRig) startTree(t *testing.T, key rundomain.AdmitKey, textMsg string, agent *runapp.AgentSelection) runapp.AdmitOutput {
	t.Helper()
	out, err := sr.admission.AdmitRun(ctx, p1, runapp.AdmitRunInput{
		Target:  rundomain.NewTree(),
		Key:     key,
		Message: text(textMsg),
		Agent:   agent,
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func (sr *selectionRig) decodeLast(t *testing.T, b kernel.BranchID) (rundomain.Record, agentdomain.RunConfig) {
	t.Helper()
	last, err := sr.Runs.Last(ctx, b)
	if err != nil || last == nil {
		t.Fatalf("Runs.Last(%s) = %+v, %v", b, last, err)
	}
	cfg, err := agentapp.DecodeRunConfig(last.Config.Body)
	if err != nil {
		t.Fatal(err)
	}
	return *last, cfg
}

func selectionMigrations() []store.Migrations {
	out := make([]store.Migrations, 0, len(migrations)+1)
	out = append(out, migrations...)
	out = append(out, agentsql.Migrations())
	return out
}

// TestBranchSelectionWakePriorityAndFallback verifies that background notice
// wakes strictly follow committed runs (re-resolving recorded selection against
// live presets, falling back to last.Config when a preset is deleted), honor
// queued user turns' own configs, and are never hijacked by uncommitted
// PutSelection branch draft writes.
func TestBranchSelectionWakePriorityAndFallback(t *testing.T) {
	t.Parallel()
	matrix.One(t, selectionMigrations(), func(t *testing.T, db store.DB) {
		sr := newSelectionRig(t, db)
		p := sr.createPreset(t, "p1", agentdomain.Spec{
			Name:         "Assistant",
			Mode:         agentdomain.ModeAgent,
			Model:        "m-text",
			Instructions: "v1 instructions",
			ToolGroups:   []string{"web"},
		})

		// Start a branch using preset p1.
		first := sr.startTree(t, "start-1", "hello", &runapp.AgentSelection{PresetID: "p1"})
		sr.finishRun(t, first.Run, true)
		b := first.Branch
		r1, cfg1 := sr.decodeLast(t, b)
		if cfg1.Instructions != "v1 instructions" || cfg1.ImageModel != "" {
			t.Fatalf("r1 cfg = %+v", cfg1)
		}

		// Idle PUT switches stored branch row to builtin:chat (uncommitted composer draft).
		// It must create no inbox item, admit no run, and NEVER hijack background wakes.
		sr.selClock.t = r1.AdmittedAt.Add(time.Second)
		saved, err := sr.configs.PutSelection(ctx, owner, b, agentapp.RunSelection{
			PresetID: agentdomain.BuiltinPrefix + "chat",
			Model:    "m-text-2",
		}, 0)
		if err != nil {
			t.Fatalf("PutSelection: %v", err)
		}
		if pending, err := sr.Stores.Inbox.Pending(ctx, b); err != nil || len(pending) != 0 {
			t.Fatalf("pending after idle PUT = %d, %v; want 0", len(pending), err)
		}
		if last, err := sr.Runs.Last(ctx, b); err != nil || last.ID != r1.ID {
			t.Fatalf("idle PUT admitted unexpected run %+v", last)
		}

		// Save live preset update (v2 instructions + image tool + image_model): notice wake
		// must ignore uncommitted Chat PUT and re-resolve r1's p1 against live preset.
		nextSpec := p.Spec()
		nextSpec.Instructions = "v2 live instructions"
		nextSpec.ToolGroups = []string{"web", "image"}
		nextSpec.ImageModel = "m-image"
		updated, _, err := p.Update(nextSpec)
		if err != nil {
			t.Fatal(err)
		}
		p, err = sr.agentStore.Save(ctx, p.Owner(), p.ID(), p.Version(), updated.Spec())
		if err != nil {
			t.Fatal(err)
		}

		sr.notice(t, b, "n-1")
		if err := sr.wakes.WakeOnFacts(ctx, runapp.WakeJob{Kind: runapp.WakeBranch, Owner: owner, Branch: b}, "w-1"); err != nil {
			t.Fatal(err)
		}
		r2, cfg2 := sr.decodeLast(t, b)
		if r2.Kind != rundomain.KindWake || cfg2.Mode != agentdomain.ModeAgent ||
			cfg2.Instructions != "v2 live instructions" || cfg2.ImageModel != "m-image" ||
			!slices.Equal(cfg2.ToolGroups, []string{"web", "image"}) {
			t.Fatalf("wake after uncommitted Chat PUT = %+v (kind=%s), want live p1 agent", cfg2, r2.Kind)
		}
		sr.finishRun(t, r2.ID, true)

		// Explicit user Send commits a new model override; subsequent wake re-resolves
		// send2's selection against live preset edits.
		send2, err := sr.admission.Send(ctx, p1, runapp.SendInput{
			Branch:  b,
			Key:     "send-2",
			Message: text("next"),
			Agent:   &runapp.AgentSelection{PresetID: "p1", Model: "m-text-2"},
		})
		if err != nil {
			t.Fatal(err)
		}
		sr.finishRun(t, send2.Run, true)

		nextSpec = p.Spec()
		nextSpec.Instructions = "v3 live instructions"
		updated, _, err = p.Update(nextSpec)
		if err != nil {
			t.Fatal(err)
		}
		p, err = sr.agentStore.Save(ctx, p.Owner(), p.ID(), p.Version(), updated.Spec())
		if err != nil {
			t.Fatal(err)
		}
		sr.notice(t, b, "n-2")
		if err := sr.wakes.WakeOnFacts(ctx, runapp.WakeJob{Kind: runapp.WakeBranch, Owner: owner, Branch: b}, "w-2"); err != nil {
			t.Fatal(err)
		}
		r3, cfg3 := sr.decodeLast(t, b)
		if cfg3.Model != "m-text-2" || cfg3.Instructions != "v3 live instructions" {
			t.Fatalf("wake after committed send2 = %+v, want model=m-text-2 and v3 instructions", cfg3)
		}
		sr.finishRun(t, r3.ID, true)

		// Queued Turn's own config wins even when a newer branch row exists.
		sr.selClock.t = r3.AdmittedAt.Add(time.Minute)
		if _, err := sr.configs.PutSelection(ctx, owner, b, agentapp.RunSelection{
			PresetID: "p1",
			Model:    "m-text-2",
		}, saved.Version); err != nil {
			t.Fatal(err)
		}
		if _, err := sr.admission.Send(ctx, p1, runapp.SendInput{
			Branch:  b,
			Key:     "q-turn",
			Message: text("queued user turn"),
			Queue:   true,
			Agent:   &runapp.AgentSelection{PresetID: "p1", Model: "m-text", Chat: true},
		}); err != nil {
			t.Fatal(err)
		}
		if err := sr.wakes.WakeOnFacts(ctx, runapp.WakeJob{Kind: runapp.WakeBranch, Owner: owner, Branch: b}, "w-3"); err != nil {
			t.Fatal(err)
		}
		r4, cfg4 := sr.decodeLast(t, b)
		if cfg4.Mode != agentdomain.ModeChat || cfg4.Model != "m-text" {
			t.Fatalf("queued turn config did not win: %+v", cfg4)
		}
		sr.finishRun(t, r4.ID, true)

		// Commit an Agent run on p1, then delete preset p1; notice wake must fall back to last.Config.
		sendAgent, err := sr.admission.Send(ctx, p1, runapp.SendInput{
			Branch:  b,
			Key:     "send-agent-before-del",
			Message: text("agent again"),
			Agent:   &runapp.AgentSelection{PresetID: "p1"},
		})
		if err != nil {
			t.Fatal(err)
		}
		sr.finishRun(t, sendAgent.Run, true)
		rBeforeDel, _ := sr.decodeLast(t, b)

		if err := sr.agentStore.Delete(ctx, owner, "p1", p.Version()); err != nil {
			t.Fatal(err)
		}
		sr.notice(t, b, "n-fallback")
		if err := sr.wakes.WakeOnFacts(ctx, runapp.WakeJob{Kind: runapp.WakeBranch, Owner: owner, Branch: b}, "w-4"); err != nil {
			t.Fatalf("deleted preset fallback wake failed: %v", err)
		}
		r5, _ := sr.decodeLast(t, b)
		if r5.ID == rBeforeDel.ID || !bytes.Equal(r5.Config.Body, rBeforeDel.Config.Body) {
			t.Fatalf("deleted preset fallback did not reuse last.Config: r5=%s rBeforeDel=%s", r5.ID, rBeforeDel.ID)
		}
	})
}

// TestWakePureImageGuardFollowsResolvedSelection verifies that notice wakes
// follow the branch's last committed run for pure-image blocking, and that an
// uncommitted PutSelection to a pure-image model does not block wakes.
func TestWakePureImageGuardFollowsResolvedSelection(t *testing.T) {
	t.Parallel()
	matrix.One(t, selectionMigrations(), func(t *testing.T, db store.DB) {
		sr := newSelectionRig(t, db)
		sr.createPreset(t, "p1", agentdomain.Spec{
			Name:  "Helper",
			Mode:  agentdomain.ModeAgent,
			Model: "m-text",
		})

		// Uncommitted PutSelection to pure-image on a committed text branch does NOT block notice wake.
		first := sr.startTree(t, "img-dir-1", "hello", &runapp.AgentSelection{PresetID: "p1"})
		sr.finishRun(t, first.Run, true)
		r1, _ := sr.decodeLast(t, first.Branch)
		sr.selClock.t = r1.AdmittedAt.Add(time.Second)
		if _, err := sr.configs.PutSelection(ctx, owner, first.Branch, agentapp.RunSelection{
			PresetID: agentdomain.BuiltinPrefix + "chat",
			Model:    "m-image",
		}, 0); err != nil {
			t.Fatal(err)
		}
		sr.notice(t, first.Branch, "n-uncommitted")
		if err := sr.wakes.WakeOnFacts(ctx, runapp.WakeJob{Kind: runapp.WakeBranch, Owner: owner, Branch: first.Branch}, "w-uncommitted"); err != nil {
			t.Fatal(err)
		}
		r1Wake, cfg1Wake := sr.decodeLast(t, first.Branch)
		if r1Wake.ID == r1.ID || cfg1Wake.Model != "m-text" {
			t.Fatalf("uncommitted pure-image PUT should not block text wake, got run %+v cfg %+v", r1Wake, cfg1Wake)
		}
		sr.finishRun(t, r1Wake.ID, true)

		// Committed pure-image run blocks notice wake; committed text run afterwards allows notice wake.
		second := sr.startTree(t, "img-dir-2", "draw a cat", &runapp.AgentSelection{PresetID: agentdomain.BuiltinPrefix + "chat", Model: "m-image"})
		sr.finishRun(t, second.Run, true)
		r2, _ := sr.decodeLast(t, second.Branch)
		sr.notice(t, second.Branch, "n-block")
		if err := sr.wakes.WakeOnFacts(ctx, runapp.WakeJob{Kind: runapp.WakeBranch, Owner: owner, Branch: second.Branch}, "w-block"); err != nil {
			t.Fatal(err)
		}
		if last, err := sr.Runs.Last(ctx, second.Branch); err != nil || last.ID != r2.ID {
			t.Fatalf("committed pure-image run should block notice wake, got new run %+v", last)
		}

		sendText, err := sr.admission.Send(ctx, p1, runapp.SendInput{
			Branch:  second.Branch,
			Key:     "img-to-text",
			Message: text("switch to text"),
			Agent:   &runapp.AgentSelection{PresetID: "p1", Model: "m-text"},
		})
		if err != nil {
			t.Fatal(err)
		}
		sr.finishRun(t, sendText.Run, true)
		sr.notice(t, second.Branch, "n-allow")
		if err := sr.wakes.WakeOnFacts(ctx, runapp.WakeJob{Kind: runapp.WakeBranch, Owner: owner, Branch: second.Branch}, "w-allow"); err != nil {
			t.Fatal(err)
		}
		r3, cfg3 := sr.decodeLast(t, second.Branch)
		if r3.ID == sendText.Run || r3.Kind != rundomain.KindWake || cfg3.Model != "m-text" {
			t.Fatalf("committed text run should allow notice wake, got run %+v cfg %+v", r3, cfg3)
		}
	})
}

// TestContinueCompactAndDeleteBranchWithSelection verifies that compact and
// continue with nil Agent re-resolve the last committed run against live
// presets (ignoring uncommitted PutSelection), and DeleteBranch purges
// agent_branch_selections atomically.
func TestContinueCompactAndDeleteBranchWithSelection(t *testing.T) {
	t.Parallel()
	matrix.One(t, selectionMigrations(), func(t *testing.T, db store.DB) {
		sr := newSelectionRig(t, db)
		p := sr.createPreset(t, "p1", agentdomain.Spec{
			Name:         "Helper",
			Mode:         agentdomain.ModeAgent,
			Model:        "m-text",
			Instructions: "base",
		})

		first := sr.startTree(t, "cc-1", "hi", &runapp.AgentSelection{PresetID: "p1", Model: "m-text"})
		sr.finishRun(t, first.Run, true)
		r1, _ := sr.decodeLast(t, first.Branch)

		// Uncommitted PutSelection sets m-text-2; live preset updates instructions.
		sr.selClock.t = r1.AdmittedAt.Add(time.Second)
		if _, err := sr.configs.PutSelection(ctx, owner, first.Branch, agentapp.RunSelection{
			PresetID: "p1",
			Model:    "m-text-2",
		}, 0); err != nil {
			t.Fatal(err)
		}
		nextSpec := p.Spec()
		nextSpec.Instructions = "updated"
		updated, _, err := p.Update(nextSpec)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := sr.agentStore.Save(ctx, p.Owner(), p.ID(), p.Version(), updated.Spec()); err != nil {
			t.Fatal(err)
		}

		// Compact with Agent == nil re-resolves from last committed run + live preset.
		comp, err := sr.admission.Compact(ctx, p1, runapp.CompactInput{
			Branch: first.Branch,
			Key:    "compact-1",
		})
		if err != nil {
			t.Fatalf("Compact: %v", err)
		}
		_, cfgComp := sr.decodeLast(t, first.Branch)
		if cfgComp.Model != "m-text" || cfgComp.Instructions != "updated" {
			t.Fatalf("Compact(nil Agent) cfg = %+v, want model=m-text instructions=updated", cfgComp)
		}
		sr.finishRun(t, comp.Run, false)

		// Failed Send with m-text-2, followed by Continue with Agent == nil re-resolves m-text-2 + live preset.
		sendFail, err := sr.admission.Send(ctx, p1, runapp.SendInput{
			Branch:  first.Branch,
			Key:     "send-fail",
			Message: text("try"),
			Agent:   &runapp.AgentSelection{PresetID: "p1", Model: "m-text-2"},
		})
		if err != nil {
			t.Fatal(err)
		}
		in := claim(t, sr.fx, sendFail.Run, time.Minute)
		if err := sr.EndRun(ctx, endPlan(t, sr.fx, sendFail.Run, in.Lease, rundomain.Failed("internal"))); err != nil {
			t.Fatal(err)
		}

		cont, err := sr.admission.ContinueWith(ctx, p1, runapp.ContinueInput{
			Branch: first.Branch,
			Key:    "cont-1",
		})
		if err != nil {
			t.Fatalf("Continue: %v", err)
		}
		_, cfgCont := sr.decodeLast(t, first.Branch)
		if cfgCont.Model != "m-text-2" || cfgCont.Instructions != "updated" {
			t.Fatalf("Continue(nil Agent) cfg = %+v, want model=m-text-2 instructions=updated", cfgCont)
		}
		sr.finishRun(t, cont.Run, true)

		// DeleteBranch purges stored branch selection atomically.
		if _, err := deleteBranch(sr.fx).Do(ctx, owner, first.Branch); err != nil {
			t.Fatal(err)
		}
		got, err := sr.selections.Get(ctx, owner, first.Branch)
		if err != nil || got != nil {
			t.Fatalf("branch selection after DeleteBranch = %+v, %v; want nil, nil", got, err)
		}
	})
}

// TestGetSelectionRestoresInactiveAgentFromCommittedHistory verifies that
// GetSelection reads strictly from committed execution_runs (ignoring
// uncommitted PutSelection rows), preserves InactiveAgent across Chat turns
// and Chat monitor wakes, and inherits root_branch's Agent on forked Chat
// branches.
func TestGetSelectionRestoresInactiveAgentFromCommittedHistory(t *testing.T) {
	t.Parallel()
	matrix.One(t, selectionMigrations(), func(t *testing.T, db store.DB) {
		sr := newSelectionRig(t, db)
		sr.createPreset(t, "p1", agentdomain.Spec{Name: "Helper", Mode: agentdomain.ModeAgent, Model: "m-text"})

		emptySkills := []string{}
		first := sr.startTree(t, "ver-1", "hi", &runapp.AgentSelection{
			PresetID: "p1", Model: "m-text", Skills: &emptySkills,
		})
		sr.finishRun(t, first.Run, true)

		view, err := sr.configs.GetSelection(ctx, owner, first.Branch)
		if err != nil {
			t.Fatal(err)
		}
		if view.From != runapp.SelectionFromRun || view.RunID != first.Run || view.Version != 0 ||
			view.Selection == nil || view.Selection.PresetID != "p1" ||
			view.Selection.Skills == nil || len(*view.Selection.Skills) != 0 || view.InactiveAgent != nil {
			t.Fatalf("initial GetSelection = %+v", view)
		}

		// Uncommitted PutSelection writes to legacy table (CAS still works) without changing GetSelection.
		if _, err := sr.configs.PutSelection(ctx, owner, first.Branch, agentapp.RunSelection{
			PresetID: agentdomain.BuiltinPrefix + "chat", Model: "m-text-2",
		}, 0); err != nil {
			t.Fatal(err)
		}
		if _, err := sr.configs.PutSelection(ctx, owner, first.Branch, agentapp.RunSelection{
			PresetID: "p1", Model: "m-text-2",
		}, 0); !errors.Is(err, agentdomain.ErrConflict) {
			t.Fatalf("PUT with 0 when row exists: err = %v, want ErrConflict", err)
		}
		if saved, err := sr.configs.PutSelection(ctx, owner, first.Branch, agentapp.RunSelection{
			PresetID: "p1", Model: "m-text-2",
		}, 1); err != nil || saved.Version != 2 {
			t.Fatalf("PUT with expected_version=1: saved=%+v err=%v", saved, err)
		}
		viewAfterPut, err := sr.configs.GetSelection(ctx, owner, first.Branch)
		if err != nil || viewAfterPut.From != runapp.SelectionFromRun || viewAfterPut.Version != 0 ||
			viewAfterPut.Selection == nil || viewAfterPut.Selection.PresetID != "p1" || viewAfterPut.Selection.Model != "m-text" {
			t.Fatalf("GetSelection after uncommitted PUT = %+v, %v", viewAfterPut, err)
		}

		// Commit a Chat turn, then a Monitor wake in Chat mode; GetSelection must still return InactiveAgent=p1.
		chatSend, err := sr.admission.Send(ctx, p1, runapp.SendInput{
			Branch:  first.Branch,
			Key:     "chat-1",
			Message: text("bare chat"),
			Agent:   &runapp.AgentSelection{PresetID: agentdomain.BuiltinPrefix + "chat", Model: "m-text-2"},
		})
		if err != nil {
			t.Fatal(err)
		}
		sr.finishRun(t, chatSend.Run, true)

		sr.notice(t, first.Branch, "n-chat-wake")
		if err := sr.wakes.WakeOnFacts(ctx, runapp.WakeJob{Kind: runapp.WakeBranch, Owner: owner, Branch: first.Branch}, "w-chat"); err != nil {
			t.Fatal(err)
		}
		wakeRun, _ := sr.decodeLast(t, first.Branch)
		sr.finishRun(t, wakeRun.ID, true)

		chatView, err := sr.configs.GetSelection(ctx, owner, first.Branch)
		if err != nil {
			t.Fatal(err)
		}
		if chatView.From != runapp.SelectionFromRun || chatView.RunID != wakeRun.ID ||
			chatView.Selection == nil || chatView.Selection.PresetID != agentdomain.BuiltinPrefix+"chat" || chatView.Selection.Model != "m-text-2" ||
			chatView.InactiveAgent == nil || chatView.InactiveAgent.PresetID != "p1" ||
			chatView.InactiveAgent.Skills == nil || len(*chatView.InactiveAgent.Skills) != 0 {
			t.Fatalf("GetSelection after Chat wake = %+v", chatView)
		}

		// Fork a new Chat branch from the tree: InactiveAgent falls back to root_branch's p1.
		forked, err := sr.admission.AdmitRun(ctx, p1, runapp.AdmitRunInput{
			Target:  rundomain.ForkFromRoot(first.Tree),
			Key:     "fork-chat",
			Message: text("forked chat"),
			Agent:   &runapp.AgentSelection{PresetID: agentdomain.BuiltinPrefix + "chat", Model: "m-text-2"},
		})
		if err != nil {
			t.Fatal(err)
		}
		sr.finishRun(t, forked.Run, true)
		forkView, err := sr.configs.GetSelection(ctx, owner, forked.Branch)
		if err != nil {
			t.Fatal(err)
		}
		if forkView.From != runapp.SelectionFromRun || forkView.InactiveAgent == nil || forkView.InactiveAgent.PresetID != "p1" {
			t.Fatalf("GetSelection on forked Chat branch = %+v, want InactiveAgent p1", forkView)
		}
	})
}

// TestLegacySnapshotWakeReusesLastConfig verifies legacy snapshot handling:
// un-modeled snapshots report from="legacy" and reuse last.Config verbatim;
// pre-selection modeled v1 snapshots reconstruct RunSelection for GetSelection
// while ResolveWithLast still reuses last.Config verbatim.
func TestLegacySnapshotWakeReusesLastConfig(t *testing.T) {
	t.Parallel()
	matrix.One(t, selectionMigrations(), func(t *testing.T, db store.DB) {
		sr := newSelectionRig(t, db)
		// answered uses snapshot("cfg") (legacy v1 snapshot with no selection or model).
		w := answered(t, sr.fx, "legacy")
		if err := sr.EndRun(ctx, endPlan(t, sr.fx, w.Ref.Run, w.Ref.Lease, rundomain.Completed())); err != nil {
			t.Fatal(err)
		}
		release(t, sr.fx, w.Ref.Lease)
		origRun, err := sr.Runs.Last(ctx, w.Branch)
		if err != nil || origRun == nil {
			t.Fatalf("Runs.Last(legacy) = %+v, %v", origRun, err)
		}
		view, err := sr.configs.GetSelection(ctx, owner, w.Branch)
		if err != nil || view.From != runapp.SelectionFromLegacy || view.Selection != nil || view.Version != 0 {
			t.Fatalf("GetSelection(legacy) = %+v, %v; want from=legacy version=0 nil selection", view, err)
		}
		sr.notice(t, w.Branch, "n-legacy")
		if err := sr.wakes.WakeOnFacts(ctx, runapp.WakeJob{Kind: runapp.WakeBranch, Owner: owner, Branch: w.Branch}, "w-legacy"); err != nil {
			t.Fatal(err)
		}
		wakeRun, _ := sr.decodeLast(t, w.Branch)
		if wakeRun.ID == w.Ref.Run || !bytes.Equal(wakeRun.Config.Body, origRun.Config.Body) {
			t.Fatalf("legacy wake did not reuse last.Config verbatim: got %q, want %q", wakeRun.Config.Body, origRun.Config.Body)
		}

		// A modeled pre-selection v1 snapshot reconstructs RunSelection for GetSelection
		// while ResolveWithLast still reuses last.Config verbatim (no live preset lookup).
		legacyPresetBody, err := agentapp.EncodeRunConfig(agentdomain.RunConfig{
			Source:       agentdomain.PresetRef{Kind: agentdomain.RefUser, ID: "p1", Version: 1},
			Model:        "m-text",
			Mode:         agentdomain.ModeAgent,
			Instructions: "frozen legacy",
		}, nil)
		if err != nil {
			t.Fatal(err)
		}
		p := plan(t, "legacy-modeled", rundomain.NewTree(), "t-legacy-modeled", "b-legacy-modeled")
		p.Run.Config = rundomain.ConfigSnapshot{Body: legacyPresetBody, Mode: agentdomain.ModeAgent, FgWindow: time.Minute}
		if _, err := sr.Stores.Admit(ctx, p); err != nil {
			t.Fatal(err)
		}
		sr.finishRun(t, p.Run.ID, true)
		mView, err := sr.configs.GetSelection(ctx, owner, p.Branch)
		if err != nil || mView.From != runapp.SelectionFromRun || mView.Selection == nil || mView.Selection.PresetID != "p1" {
			t.Fatalf("GetSelection(modeled legacy) = %+v, %v; want reconstructed p1", mView, err)
		}
		lastRec, err := sr.Runs.Last(ctx, p.Branch)
		if err != nil {
			t.Fatal(err)
		}
		resolved, err := sr.configs.ResolveWithLast(ctx, owner, p.Branch, lastRec)
		if err != nil || !bytes.Equal(resolved.Body, legacyPresetBody) {
			t.Fatalf("ResolveWithLast(modeled legacy) = %q, %v; want verbatim frozen bytes", resolved.Body, err)
		}
	})
}

func executionBatchOff() executiondata.BatchOptions { return executiondata.BatchOptions{} }
