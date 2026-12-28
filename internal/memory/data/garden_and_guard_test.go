package data_test

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	agentapp "github.com/mochyai/mochy/internal/agent/app"
	agentdomain "github.com/mochyai/mochy/internal/agent/domain"
	machinedomain "github.com/mochyai/mochy/internal/machine/domain"
	"github.com/mochyai/mochy/internal/memory/app"
	memorydata "github.com/mochyai/mochy/internal/memory/data"
	"github.com/mochyai/mochy/internal/memory/domain"
	"github.com/mochyai/mochy/internal/msg/wire"
	runapp "github.com/mochyai/mochy/internal/run/app"
	loopapp "github.com/mochyai/mochy/internal/run/app/loop"
	rundomain "github.com/mochyai/mochy/internal/run/domain"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/storetest/matrix"
	"github.com/mochyai/mochy/internal/tool"
	"github.com/mochyai/mochy/internal/toolrt"
	toolsapp "github.com/mochyai/mochy/internal/tools/app"
	workapp "github.com/mochyai/mochy/internal/work/app"
	workdomain "github.com/mochyai/mochy/internal/work/domain"
)

func gardenStateOf(f *fx) domain.GardenState {
	f.t.Helper()
	var gs domain.GardenState
	f.inTx(func(_ context.Context, _ store.Tx, r app.Repos) error {
		ep, err := r.V2.GetResetEpoch(f.owner, domain.DefaultScopeID)
		if err != nil {
			return err
		}
		gs, err = r.V2.GetGardenState(f.owner, domain.DefaultScopeID, ep)
		return err
	})
	return gs
}

func runMaintainNow(l *libFx) (admittedLibReq, bool) {
	l.t.Helper()
	payload, err := json.Marshal(app.Task{Owner: l.owner, ScopeID: domain.DefaultScopeID, Epoch: l.state().ResetEpoch})
	must(l.t, "encode maintain", err)
	out := l.svc.Maintain(l.ctx(), workapp.AttemptInput{Payload: payload})
	if out.Kind != workdomain.OutcomeSucceeded {
		l.t.Fatalf("Maintain outcome = %+v, want succeeded", out)
	}
	st := l.state()
	if st.ActiveRunID == "" {
		return admittedLibReq{}, false
	}
	rec, err := l.runs.Get(l.ctx(), st.ActiveRunID)
	must(l.t, "get admitted run", err)
	rc, err := agentapp.DecodeRunConfig(rec.Config.Body)
	must(l.t, "decode run config", err)
	return admittedLibReq{run: rec, cfg: rc, prompt: l.readLibrarianPrompt(rec.Branch)}, true
}

func finishBackgroundRun(l *libFx, req admittedLibReq, succeeded bool) {
	l.t.Helper()
	must(l.t, "finish background run", fenceEnd(l.fx, rundomain.RunEnded{
		Run:       req.run.ID,
		Owner:     l.owner,
		Branch:    req.run.Branch,
		Kind:      rundomain.KindMemoryMaintenance,
		Hidden:    true,
		Source:    req.cfg.Source,
		Succeeded: succeeded,
	}))
}

func makeOversizedCard(id string, targetBytes int) []byte {
	header := fmt.Sprintf("---\nid: %s\ntitle: Oversized %s\nsummary: Too large card.\norigin: explicit\n---\n", id, id)
	pad := max(targetBytes-len(header), 1)
	return append([]byte(header), []byte(strings.Repeat("x", pad))...)
}

func TestBackgroundCardWriteGuard(t *testing.T) {
	t.Parallel()
	matrix.Run(t, libAllMigs, func(t *testing.T, db store.DB) {
		l := newLibFx(t, db)
		validCard, err := domain.FormatCard(domain.Card{
			ID: "c-valid", Title: "Valid Card", Summary: "Concise valid summary.",
			Origin: domain.OriginBackground, UpdatedAt: l.clock.Now(), Body: "clean body",
		})
		must(t, "format valid card", err)
		malformedCard := []byte("no frontmatter at all\n")
		card175 := makeOversizedCard("c-big", 17920) // 17.5 KiB
		card168 := makeOversizedCard("c-big", 17200) // 16.8 KiB (smaller, still > 16 KiB)
		card180 := makeOversizedCard("c-big", 18432) // 18.0 KiB (larger than 17.5 KiB)

		checkBgPolicy := func(label string, pol *toolrt.PathPolicy, space toolrt.PathSpace, worldKey, cardTarget, nonCardTarget string) {
			t.Helper()
			if pol.ValidateWrite == nil {
				t.Fatalf("%s: ValidateWrite is nil", label)
			}
			// Non-card paths pass without validation.
			if warn, err := pol.CheckWriteContent(l.ctx(), toolrt.WriteValidation{
				Space: space, WorldKey: worldKey, Target: nonCardTarget, NewData: malformedCard,
			}); err != nil || warn != "" {
				t.Fatalf("%s non-card: got (%q, %v), want empty/nil", label, warn, err)
			}
			// Creating valid card passes cleanly.
			if warn, err := pol.CheckWriteContent(l.ctx(), toolrt.WriteValidation{
				Space: space, WorldKey: worldKey, Target: cardTarget, NewData: validCard,
			}); err != nil || warn != "" {
				t.Fatalf("%s create valid: got (%q, %v), want empty/nil", label, warn, err)
			}
			// Creating >16 KiB or malformed card is rejected.
			if _, err := pol.CheckWriteContent(l.ctx(), toolrt.WriteValidation{
				Space: space, WorldKey: worldKey, Target: cardTarget, NewData: card175,
			}); err == nil {
				t.Fatalf("%s create >16 KiB card: expected error, got nil", label)
			}
			if _, err := pol.CheckWriteContent(l.ctx(), toolrt.WriteValidation{
				Space: space, WorldKey: worldKey, Target: cardTarget, NewData: malformedCard,
			}); err == nil {
				t.Fatalf("%s create malformed card: expected error, got nil", label)
			}
			// Turning a valid card invalid is rejected.
			if _, err := pol.CheckWriteContent(l.ctx(), toolrt.WriteValidation{
				Space: space, WorldKey: worldKey, Target: cardTarget,
				OldExists: true, OldSize: int64(len(validCard)), OldData: validCard, NewData: malformedCard,
			}); err == nil {
				t.Fatalf("%s valid -> invalid: expected error, got nil", label)
			}
			// Growing an existing 17.5 KiB invalid card to 18 KiB is rejected.
			if _, err := pol.CheckWriteContent(l.ctx(), toolrt.WriteValidation{
				Space: space, WorldKey: worldKey, Target: cardTarget,
				OldExists: true, OldSize: int64(len(card175)), OldData: nil, NewData: card180,
			}); err == nil {
				t.Fatalf("%s 17.5KB -> 18KB: expected error, got nil", label)
			}
			// Shrinking an existing 17.5 KiB invalid card to 16.8 KiB is allowed with a warning.
			warn, err := pol.CheckWriteContent(l.ctx(), toolrt.WriteValidation{
				Space: space, WorldKey: worldKey, Target: cardTarget,
				OldExists: true, OldSize: int64(len(card175)), OldData: nil, NewData: card168,
			})
			if err != nil || !strings.Contains(warn, "Warning:") || !strings.Contains(warn, "excluded from summary.md") {
				t.Fatalf("%s 17.5KB -> 16.8KB: got (%q, %v), want warning and nil err", label, warn, err)
			}
			// Shrinking an existing 17.5 KiB invalid card to <=16 KiB valid card passes cleanly.
			if warn, err := pol.CheckWriteContent(l.ctx(), toolrt.WriteValidation{
				Space: space, WorldKey: worldKey, Target: cardTarget,
				OldExists: true, OldSize: int64(len(card175)), OldData: nil, NewData: validCard,
			}); err != nil || warn != "" {
				t.Fatalf("%s 17.5KB -> valid: got (%q, %v), want empty/nil", label, warn, err)
			}
		}

		// 1. Cloud: background maintenance policy enforces the write guard.
		cloudCard := domain.CloudRoot + "/" + domain.GlobalCardsPrefix + "big.md"
		cloudOther := "notes/other.md"
		bgCloudPol, err := resolvePolicy(l.ctx(), l.svc, loopapp.RunScopeReq{
			Owner: l.owner, Run: "r-bg", Hidden: true,
			SourceKind: string(agentdomain.RefBuiltin), SourceID: rundomain.MaintenancePresetID,
		})
		must(t, "ResolvePathPolicy cloud bg", err)
		checkBgPolicy("cloud/maint", bgCloudPol, toolrt.PathSpaceCloud, "", cloudCard, cloudOther)

		// 2. Desktop/Local (LocalInstall != ""): background LocalWorld uses
		// RootWorld whose WorldKey is "" — ValidateWrite MUST enforce on both
		// WorldKey == "" and matching LocalInstall keys, while ignoring remote
		// machine keys. Foreground Commit still rejects WorldKey == "" / remote.
		localRoot := filepath.Join(t.TempDir(), "memories")
		localCloud := newTestLocalTree(t, db, localRoot)
		const install = machinedomain.InstallID("inst-guard")
		localSvc := app.New(l.cfg, func() app.Deps {
			d := l.deps()
			d.Tree = localCloud
			d.LocalInstall = install
			return d
		}())
		localKey := machinedomain.WorldKeyPrefix(l.owner, machinedomain.LocalMachineID(l.owner, install)) + "w/1"
		remoteKey := machinedomain.WorldKeyPrefix(l.owner, "remote-box") + "w/1"
		localCard := filepath.Join(localRoot, "sections", "work", "cards", "big.md")
		localOther := filepath.Join(localRoot, "sections", "work", "notes.txt")
		bgLocalPol, err := resolvePolicy(l.ctx(), localSvc, loopapp.RunScopeReq{
			Owner: l.owner, Run: "r-bg-local", Hidden: true,
			SourceKind: string(agentdomain.RefBuiltin), SourceID: rundomain.MaintenancePresetID,
		})
		must(t, "ResolvePathPolicy local bg", err)
		checkBgPolicy("desktop/rootworld-empty-key", bgLocalPol, toolrt.PathSpaceWorld, "", localCard, localOther)
		checkBgPolicy("desktop/local-install-key", bgLocalPol, toolrt.PathSpaceWorld, localKey, localCard, localOther)
		if warn, err := bgLocalPol.CheckWriteContent(l.ctx(), toolrt.WriteValidation{
			Space: toolrt.PathSpaceWorld, WorldKey: remoteKey, Target: localCard, NewData: card175,
		}); err != nil || warn != "" {
			t.Fatalf("remote world bg: got (%q, %v), want empty/nil", warn, err)
		}
		fgLocalPol, err := resolvePolicy(l.ctx(), localSvc, loopapp.RunScopeReq{Owner: l.owner, Run: "r-fg-local"})
		must(t, "ResolvePathPolicy local fg", err)
		if fgLocalPol.ValidateWrite == nil {
			t.Fatal("desktop foreground ValidateWrite must be non-nil")
		}
		for _, nonLocalKey := range []string{"", remoteKey} {
			fgLocalPol.NotifyWrite(l.ctx(), toolrt.WriteCommit{
				Space: toolrt.PathSpaceWorld, WorldKey: nonLocalKey, Target: localCard,
			})
		}
		if len(l.live(app.KindRefresh)) != 0 {
			t.Fatalf("desktop foreground empty/remote world key unexpectedly enqueued refresh: %d", len(l.live(app.KindRefresh)))
		}

		// 3. Foreground policy validates card writes uniformly, and
		// KindRefresh schedules 1h urgent Garden for oversized existing cards.
		fgPol, err := resolvePolicy(l.ctx(), l.svc, loopapp.RunScopeReq{Owner: l.owner, Run: "r-fg"})
		must(t, "ResolvePathPolicy fg", err)
		if fgPol.ValidateWrite == nil {
			t.Fatalf("foreground ValidateWrite must be non-nil")
		}
		if _, err := fgPol.CheckWriteContent(l.ctx(), toolrt.WriteValidation{
			Space: toolrt.PathSpaceCloud, Target: cloudCard, NewData: card175,
		}); err == nil {
			t.Fatalf("foreground >16 KiB new card write unexpectedly allowed")
		}
		tSeed := l.clock.Now()
		l.inTx(func(_ context.Context, _ store.Tx, r app.Repos) error {
			return r.V2.SaveGardenState(l.owner, domain.DefaultScopeID, 0, domain.GardenState{
				LastRunAt:  &tSeed,
				LastDigest: "prev-digest",
			}, tSeed)
		})
		l.putFile(domain.GlobalCardsPrefix+"big.md", card175)
		gate := app.NewNamespaceGate(memorydata.Binder(db), memorydata.ReadBinder(db), l.queue, l.clock)
		l.inTx(func(ctx context.Context, tx store.Tx, _ app.Repos) error {
			return gate.AfterMutateInTx(ctx, tx, l.owner, true)
		})
		if out, ran := l.run(app.KindRefresh); !ran || out.Kind != workdomain.OutcomeSucceeded {
			t.Fatalf("KindRefresh after foreground oversized write = (%+v, ran=%v)", out, ran)
		}
		gs := gardenStateOf(l.fx)
		wantUrgent := tSeed.Add(domain.GardenUrgentCooldown)
		if gs.NextDueAt == nil || !gs.NextDueAt.Equal(wantUrgent) {
			t.Fatalf("GardenState.NextDueAt = %v, want %v (1h urgent cooldown)", gs.NextDueAt, wantUrgent)
		}
		if len(l.live(app.KindMaintain)) != 1 {
			t.Fatalf("expected KindMaintain enqueued for urgent Garden, got %d", len(l.live(app.KindMaintain)))
		}
	})
}

func TestGardenerPriorityAndAntiStarvation(t *testing.T) {
	t.Parallel()
	matrix.Run(t, libAllMigs, func(t *testing.T, db store.DB) {
		l := newLibFx(t, db)
		br, _ := l.seedBranch("inc", []wire.Entry{
			uNode("Remember that our deploy pipeline uses blue-green rollouts."),
			aNode("Noted, blue-green rollouts."),
		})
		l.inTx(func(_ context.Context, _ store.Tx, r app.Repos) error {
			_, err := r.V2.ScheduleBranchDue(l.owner, domain.DefaultScopeID, br, l.clock.Now())
			return err
		})
		// Seed 21 cards in global/cards/ to exceed SectionCardSoftCap (20), making Gardener due immediately.
		for i := range domain.SectionCardSoftCap + 1 {
			l.putCard(fmt.Sprintf("%scard-%02d.md", domain.GlobalCardsPrefix, i), domain.Card{
				ID: fmt.Sprintf("c-%02d", i), Title: fmt.Sprintf("Card %02d", i),
				Summary: "Seed card.", Origin: domain.OriginBackground, UpdatedAt: l.clock.Now(), Body: "body",
			})
		}

		// Priority 2 beats Priority 3: Gardener runs BEFORE the due incremental cursor,
		// using MaintenancePresetID for N-1 rolling-deploy compatibility + fs tools only.
		gReq, ok := runMaintainNow(l)
		if !ok {
			t.Fatal("expected Gardener run to be dispatched")
		}
		if gReq.cfg.Source.Kind != agentdomain.RefBuiltin || gReq.cfg.Source.ID != rundomain.MaintenancePresetID {
			t.Fatalf("dispatched source = %+v, want builtin %q", gReq.cfg.Source, rundomain.MaintenancePresetID)
		}
		if !slices.Equal(gReq.cfg.ToolGroups, []string{toolsapp.GroupFS}) {
			t.Fatalf("Gardener ToolGroups = %v, want [%s]", gReq.cfg.ToolGroups, toolsapp.GroupFS)
		}
		if gs := gardenStateOf(l.fx); gs.ActiveRunID != gReq.run.ID {
			t.Fatalf("GardenState.ActiveRunID = %q, want %q", gs.ActiveRunID, gReq.run.ID)
		}
		if !strings.Contains(gReq.prompt, "## Health Warnings") || !strings.Contains(gReq.prompt, "## Directory Inventory") {
			t.Fatalf("Gardener prompt missing warnings/inventory:\n%s", gReq.prompt)
		}
		if !strings.Contains(gReq.prompt, "OVER SECTION BUDGET") {
			t.Fatalf("Gardener prompt missing section budget warning:\n%s", gReq.prompt)
		}
		if st := l.state(); st.Active.Branch != "" {
			t.Fatalf("Gardener acquired non-empty active branch target: %+v", st.Active)
		}
		curBefore, ok := fenceCursor(l.fx, br)
		if !ok || curBefore.BranchUpToSeq != 0 || curBefore.DueAt == nil {
			t.Fatalf("branch cursor altered before Gardener end: %+v ok=%v", curBefore, ok)
		}

		// Finish Gardener -> cursor untouched, slot freed, BaselineRunID set, Refresh + Maintain scheduled.
		finishBackgroundRun(l, gReq, true)
		if st := l.state(); st.ActiveRunID != "" {
			t.Fatalf("slot not freed after Gardener end: %+v", st)
		}
		curAfter, ok := fenceCursor(l.fx, br)
		if !ok || curAfter.BranchUpToSeq != 0 || curAfter.DueAt == nil {
			t.Fatalf("Gardener touched branch cursor: %+v ok=%v", curAfter, ok)
		}
		if gs := gardenStateOf(l.fx); gs.LastRunAt == nil || gs.ActiveRunID != "" || gs.BaselineRunID != gReq.run.ID || gs.NextDueAt != nil || gs.Failed {
			t.Fatalf("unexpected GardenState after Gardener success: %+v", gs)
		}
		if len(l.live(app.KindRefresh)) != 1 || len(l.live(app.KindMaintain)) != 1 {
			t.Fatalf("expected Refresh=1 and Maintain=1 after Gardener end, got refresh=%d maintain=%d",
				len(l.live(app.KindRefresh)), len(l.live(app.KindMaintain)))
		}

		// Next Maintain immediately dispatches the incremental branch cursor!
		l.advance(time.Second)
		incReq, ok := runMaintainNow(l)
		if !ok {
			t.Fatal("expected incremental Librarian run to be dispatched after Gardener")
		}
		if !slices.Contains(incReq.cfg.ToolGroups, tool.GroupSessions) {
			t.Fatalf("incremental Librarian ToolGroups = %v, want sessions included", incReq.cfg.ToolGroups)
		}
		if st := l.state(); st.Active.Branch != br {
			t.Fatalf("incremental run active branch = %q, want %q", st.Active.Branch, br)
		}
		finishBackgroundRun(l, incReq, true)

		// Priority 1 (explicit manual summary edit) beats Priority 2 (urgent Gardener):
		l.advance(domain.GardenUrgentCooldown + time.Minute)
		l.putFile(domain.GlobalCardsPrefix+"oversized.md", makeOversizedCard("c-over", 17920))
		l.putFile(domain.GlobalSummaryRelPath, []byte("## Active Cards\n- user hand edit: always prefer Go 1.24\n"))
		manualReq, ok := runMaintainNow(l)
		if !ok {
			t.Fatal("expected manual-edit Librarian run to be dispatched before Gardener")
		}
		if !strings.Contains(manualReq.prompt, "Explicit Manual Summary Edits") {
			t.Fatalf("manual-edit pass prompt missing explicit diff:\n%s", manualReq.prompt)
		}
	})
}

func TestGardenerFailureAntiStarvationAndWake(t *testing.T) {
	t.Parallel()
	matrix.Run(t, libAllMigs, func(t *testing.T, db store.DB) {
		l := newLibFx(t, db)
		br, _ := l.seedBranch("starve", []wire.Entry{
			uNode("Remember my timezone is America/Los_Angeles."),
			aNode("Got it, America/Los_Angeles."),
		})
		l.inTx(func(_ context.Context, _ store.Tx, r app.Repos) error {
			_, err := r.V2.ScheduleBranchDue(l.owner, domain.DefaultScopeID, br, l.clock.Now())
			return err
		})
		// Oversized invalid card triggers immediate Gardener.
		l.putFile(domain.GlobalCardsPrefix+"corrupt.md", makeOversizedCard("c-corrupt", 17920))

		// 1. Gardener runs first and fails -> 1h failure cooldown, shared 1m backoff.
		gReq, ok := runMaintainNow(l)
		if !ok || !slices.Equal(gReq.cfg.ToolGroups, []string{toolsapp.GroupFS}) {
			t.Fatalf("expected initial Gardener dispatch, got ok=%v tools=%v", ok, gReq.cfg.ToolGroups)
		}
		if strings.Contains(gReq.prompt, "~0 tok") {
			t.Fatalf("invalid card inventory reported ~0 tok:\n%s", gReq.prompt)
		}
		failAt := l.clock.Now()
		finishBackgroundRun(l, gReq, false)
		gsFail := gardenStateOf(l.fx)
		if !gsFail.Failed || gsFail.ActiveRunID != "" || gsFail.NextDueAt == nil || !gsFail.NextDueAt.Equal(failAt.Add(domain.GardenUrgentCooldown)) {
			t.Fatalf("GardenState after failure = %+v, want Failed=true NextDueAt=%v", gsFail, failAt.Add(domain.GardenUrgentCooldown))
		}

		// 2. Advance past 1m shared backoff (still inside 1h Gardener failure cooldown):
		// incremental cursor MUST run instead of being starved by failing Gardener.
		l.advance(2 * time.Minute)
		incReq, ok := runMaintainNow(l)
		if !ok {
			t.Fatal("expected incremental cursor to run after Gardener failure backoff")
		}
		if st := l.state(); st.Active.Branch != br {
			t.Fatalf("expected incremental branch %q, got active=%+v (Gardener starved cursor)", br, st.Active)
		}
		finishBackgroundRun(l, incReq, true)
		// Drain post-run Refresh and verify it preserves gs.Failed cooldown.
		if out, ran := l.run(app.KindRefresh); !ran || out.Kind != workdomain.OutcomeSucceeded {
			t.Fatalf("post-inc KindRefresh = (%+v, ran=%v)", out, ran)
		}
		if gs := gardenStateOf(l.fx); !gs.Failed || gs.NextDueAt == nil || !gs.NextDueAt.Equal(failAt.Add(domain.GardenUrgentCooldown)) {
			t.Fatalf("Refresh clobbered Gardener failure cooldown: %+v", gs)
		}

		// 3. Service.Wake() clears gs.Failed and pulls Gardener immediately to now.
		l.advance(time.Minute)
		wakeNow := l.clock.Now()
		must(t, "Wake", l.svc.Wake(l.ctx(), l.owner))
		gsWake := gardenStateOf(l.fx)
		if gsWake.Failed || gsWake.NextDueAt == nil || !gsWake.NextDueAt.Equal(wakeNow) {
			t.Fatalf("Wake did not pull failed Gardener to now: %+v, want %v", gsWake, wakeNow)
		}
		gRetry, ok := runMaintainNow(l)
		if !ok || !slices.Equal(gRetry.cfg.ToolGroups, []string{toolsapp.GroupFS}) {
			t.Fatalf("expected Gardener retry immediately after Wake, got ok=%v tools=%v", ok, gRetry.cfg.ToolGroups)
		}
		finishBackgroundRun(l, gRetry, true)

		// 4. onForegroundEnded(wokeBackoff) wakes a due Gardener even when minDue == nil.
		// Simulate owner in failure backoff with a due Gardener and a closed branch (minDue == nil).
		closedBr, _ := l.seedBranch("closed-wake", []wire.Entry{uNode("hi"), aNode("hello")})
		l.advance(2 * time.Hour)
		dueNow := l.clock.Now()
		l.inTx(func(_ context.Context, _ store.Tx, r app.Repos) error {
			if _, err := r.V2.InitForkCursor(l.owner, domain.DefaultScopeID, closedBr, "", 0); err != nil {
				return err
			}
			if _, err := r.V2.MarkCursorClosed(l.owner, domain.DefaultScopeID, closedBr); err != nil {
				return err
			}
			if _, err := r.V2.RecordRunFailure(l.owner, domain.DefaultScopeID, dueNow.Add(15*time.Minute), dueNow); err != nil {
				return err
			}
			return r.V2.SaveGardenState(l.owner, domain.DefaultScopeID, 0, domain.GardenState{
				LastRunAt:  &failAt,
				LastDigest: "stale",
				NextDueAt:  &dueNow,
			}, dueNow)
		})
		// Drain any existing KindMaintain item so we observe the fresh wake schedule.
		for _, ran := l.run(app.KindMaintain); ran; _, ran = l.run(app.KindMaintain) {
		}
		fenceForeground(l.fx, closedBr)
		if got := l.live(app.KindMaintain); len(got) != 1 {
			t.Fatalf("onForegroundEnded(wokeBackoff) with minDue==nil did not schedule due Gardener: live=%d", len(got))
		}
	})
}

func TestGardenerCadenceZeroChangeSkipAndStaleProtection(t *testing.T) {
	t.Parallel()
	matrix.Run(t, libAllMigs, func(t *testing.T, db store.DB) {
		l := newLibFx(t, db)
		t0 := l.clock.Now()

		// 1. Healthy initial card -> Refresh seeds LastRunAt=t0, NextDueAt=t0+24h (not immediate).
		l.putCard(domain.GlobalCardsPrefix+"alpha.md", domain.Card{
			ID: "c-alpha", Title: "Alpha", Summary: "Initial healthy card.",
			Origin: domain.OriginBackground, UpdatedAt: t0, Body: "alpha body",
		})
		refreshAll(l.fx)
		gs0 := gardenStateOf(l.fx)
		if gs0.LastRunAt == nil || !gs0.LastRunAt.Equal(t0) || gs0.LastDigest != "" {
			t.Fatalf("seeded GardenState = %+v, want LastRunAt=%v LastDigest=\"\"", gs0, t0)
		}
		if gs0.NextDueAt == nil || !gs0.NextDueAt.Equal(t0.Add(domain.GardenInterval)) {
			t.Fatalf("seeded NextDueAt = %v, want %v", gs0.NextDueAt, t0.Add(domain.GardenInterval))
		}
		if _, dispatched := runMaintainNow(l); dispatched {
			t.Fatal("unexpected immediate Gardener dispatch for healthy initial card")
		}

		// 2. Advance +24h -> initial Gardener pass dispatches; after Succeed + Refresh, LastDigest is stamped and NextDueAt is nil.
		l.advance(domain.GardenInterval)
		t1 := l.clock.Now()
		gReq, ok := runMaintainNow(l)
		if !ok || !slices.Equal(gReq.cfg.ToolGroups, []string{toolsapp.GroupFS}) {
			t.Fatalf("expected initial Gardener at +24h, got ok=%v tools=%v", ok, gReq.cfg.ToolGroups)
		}
		finishBackgroundRun(l, gReq, true)
		if out, ran := l.run(app.KindRefresh); !ran || out.Kind != workdomain.OutcomeSucceeded {
			t.Fatalf("post-Gardener KindRefresh = (%+v, ran=%v)", out, ran)
		}
		gs1 := gardenStateOf(l.fx)
		if gs1.LastRunAt == nil || !gs1.LastRunAt.Equal(t1) || gs1.LastDigest == "" || gs1.BaselineRunID != "" || gs1.NextDueAt != nil {
			t.Fatalf("post-Refresh GardenState = %+v, want LastRunAt=%v non-empty LastDigest BaselineRunID=\"\" NextDueAt=nil", gs1, t1)
		}

		// 3. Advance +24h with ZERO card changes -> 0 Gardener runs dispatched.
		l.advance(domain.GardenInterval)
		if _, dispatched := runMaintainNow(l); dispatched {
			t.Fatal("Gardener unexpectedly dispatched when directory had zero changes")
		}
		if gs := gardenStateOf(l.fx); gs.NextDueAt != nil {
			t.Fatalf("zero-change NextDueAt = %v, want nil", gs.NextDueAt)
		}

		// 4. External edit without Refresh (NextDueAt==nil, digest != LastDigest):
		// Maintain detects the digest mismatch and dispatches Gardener (no missed edit).
		l.putCard(domain.GlobalCardsPrefix+"external.md", domain.Card{
			ID: "c-ext", Title: "External Edit", Summary: "Written directly on disk.",
			Origin: domain.OriginExplicit, UpdatedAt: l.clock.Now(), Body: "external body",
		})
		gExt, ok := runMaintainNow(l)
		if !ok || !slices.Equal(gExt.cfg.ToolGroups, []string{toolsapp.GroupFS}) {
			t.Fatalf("Maintain missed external edit when NextDueAt==nil: ok=%v tools=%v", ok, gExt.cfg.ToolGroups)
		}
		t2 := l.clock.Now()
		finishBackgroundRun(l, gExt, true)
		if out, ran := l.run(app.KindRefresh); !ran || out.Kind != workdomain.OutcomeSucceeded {
			t.Fatalf("Refresh after external Gardener = (%+v, ran=%v)", out, ran)
		}

		// 5. Add an invalid >16 KiB card -> Refresh schedules urgent Garden at LastRunAt + 1h.
		l.putFile(domain.GlobalCardsPrefix+"bad.md", makeOversizedCard("c-bad", 17920))
		refreshAll(l.fx)
		gs3 := gardenStateOf(l.fx)
		wantUrgent := t2.Add(domain.GardenUrgentCooldown)
		if gs3.NextDueAt == nil || !gs3.NextDueAt.Equal(wantUrgent) {
			t.Fatalf("after invalid card NextDueAt = %v, want %v", gs3.NextDueAt, wantUrgent)
		}

		// 6. Reset clears GardenState cleanly.
		must(t, "Reset", l.svc.Reset(l.ctx(), l.owner))
		gsReset := gardenStateOf(l.fx)
		if gsReset.LastRunAt != nil || gsReset.LastDigest != "" || gsReset.NextDueAt != nil || gsReset.ActiveRunID != "" || gsReset.BaselineRunID != "" || gsReset.Failed {
			t.Fatalf("Reset did not clear GardenState: %+v", gsReset)
		}
	})
}

func TestStaleRefreshDoesNotOverwriteNewerGardenState(t *testing.T) {
	t.Parallel()
	runMatrix(t, func(t *testing.T, db store.DB) {
		fc := &fenceCloud{}
		f := newFxWith(t, db, func(d app.Deps) app.Deps {
			fc.FileTree, d.Tree = d.Tree, fc
			d.Admission = new(runapp.Admission)
			return d
		})
		f.enable(true)
		t0 := f.clock.Now()
		f.putCard(domain.GlobalCardsPrefix+"a.md", domain.Card{
			ID: "c-a", Title: "A", Summary: "Healthy A.",
			Origin: domain.OriginBackground, UpdatedAt: t0, Body: "body",
		})
		refreshAll(f)

		// Case 1: Concurrent urgent NextDueAt lands after Refresh anchors GardenState
		// (during Cloud.List) — stale Refresh must NOT overwrite urgent NextDueAt.
		urgentDue := t0.Add(domain.GardenUrgentCooldown)
		injected := false
		fc.onList = func() {
			if injected {
				return
			}
			injected = true
			f.inTx(func(_ context.Context, _ store.Tx, r app.Repos) error {
				return r.V2.SaveGardenState(f.owner, domain.DefaultScopeID, 0, domain.GardenState{
					LastRunAt:  &t0,
					LastDigest: "older-digest",
					NextDueAt:  &urgentDue,
				}, t0)
			})
		}
		refreshAll(f)
		fc.onList = nil
		if gs := gardenStateOf(f); gs.NextDueAt == nil || !gs.NextDueAt.Equal(urgentDue) {
			t.Fatalf("stale Refresh overwrote urgent NextDueAt: got %+v, want %v", gs, urgentDue)
		}

		// Case 2: Gardener finishes mid-Refresh (setting BaselineRunID != "") —
		// stale Refresh must NOT stamp pre-Gardener digest and MUST enqueue a
		// follow-up KindRefresh so a fresh scan stamps LastDigest cleanly.
		f.inTx(func(_ context.Context, _ store.Tx, r app.Repos) error {
			return r.V2.SaveGardenState(f.owner, domain.DefaultScopeID, 0, domain.GardenState{
				LastRunAt:   &t0,
				LastDigest:  "pre-garden",
				ActiveRunID: "r-garden-1",
			}, t0)
		})
		t1 := t0.Add(time.Hour)
		f.clock.AdvanceTo(t1)
		injected = false
		fc.onList = func() {
			if injected {
				return
			}
			injected = true
			f.inTx(func(_ context.Context, _ store.Tx, r app.Repos) error {
				return r.V2.SaveGardenState(f.owner, domain.DefaultScopeID, 0, domain.GardenState{
					LastRunAt:     &t1,
					LastDigest:    "pre-garden",
					BaselineRunID: "r-garden-1",
				}, t1)
			})
		}
		refreshAll(f)
		fc.onList = nil
		gsAfterStale := gardenStateOf(f)
		if gsAfterStale.BaselineRunID != "r-garden-1" || gsAfterStale.LastDigest != "pre-garden" {
			t.Fatalf("stale pre-Gardener Refresh stamped baseline: %+v", gsAfterStale)
		}
		if len(f.live(app.KindRefresh)) != 1 {
			t.Fatalf("stale pre-Gardener Refresh did not schedule follow-up KindRefresh: live=%d", len(f.live(app.KindRefresh)))
		}
		// Running the follow-up Refresh stamps the fresh digest and clears BaselineRunID.
		if out, ran := f.run(app.KindRefresh); !ran || out.Kind != workdomain.OutcomeSucceeded {
			t.Fatalf("follow-up KindRefresh = (%+v, ran=%v)", out, ran)
		}
		gsSettled := gardenStateOf(f)
		if gsSettled.BaselineRunID != "" || gsSettled.LastDigest == "pre-garden" || gsSettled.LastDigest == "" {
			t.Fatalf("follow-up Refresh did not stamp fresh baseline: %+v", gsSettled)
		}
	})
}

func TestAvailableSectionsRichDescriptions(t *testing.T) {
	t.Parallel()
	runMatrix(t, func(t *testing.T, db store.DB) {
		f := newFx(t, db)
		f.enable(true)
		base := f.clock.Now()

		// Seed 4 ranked cards in sections/work/cards/ (newest first in summary.md).
		f.putCard("sections/work/cards/lead.md", domain.Card{
			ID: "c-1", Title: "Deploy Pipeline", Summary: "Blue-green rollouts on prod.",
			Origin: domain.OriginExplicit, UpdatedAt: base.Add(4 * time.Minute), Body: "lead",
		})
		f.putCard("sections/work/cards/second.md", domain.Card{
			ID: "c-2", Title: "DB Backups", Summary: "Nightly snapshots.",
			Origin: domain.OriginBackground, UpdatedAt: base.Add(3 * time.Minute), Body: "second",
		})
		f.putCard("sections/work/cards/third.md", domain.Card{
			ID: "c-3", Title: "Oncall Runbook", Summary: "Escalation steps.",
			Origin: domain.OriginBackground, UpdatedAt: base.Add(2 * time.Minute), Body: "third",
		})
		f.putCard("sections/work/cards/fourth.md", domain.Card{
			ID: "c-4", Title: "Release Checklist", Summary: "Tagging steps.",
			Origin: domain.OriginBackground, UpdatedAt: base.Add(1 * time.Minute), Body: "fourth",
		})
		// Free-form section summary and free-form link bullet list without ## Active Cards.
		f.putFile("sections/notes/summary.md", []byte("# Personal Notes\n- Keep concise.\n"))
		f.putFile("sections/links/summary.md", []byte("- [First Link](a.md) — First summary\n- [Second Link](b.md) — Second summary\n"))

		refreshAll(f)

		frags, err := f.svc.ContributeEpoch(f.ctx(), loopapp.EpochReq{Owner: f.owner})
		must(t, "ContributeEpoch", err)
		if len(frags) != 1 {
			t.Fatalf("fragments = %q", frags)
		}
		wantWork := "- `sections/work/summary.md` — Deploy Pipeline — Blue-green rollouts on prod. · DB Backups; Oncall Runbook; Release Checklist"
		if !strings.Contains(frags[0], wantWork) {
			t.Fatalf("Available Sections missing rich multi-card description:\nwant substring: %s\ngot:\n%s", wantWork, frags[0])
		}
		if !strings.Contains(frags[0], "- `sections/notes/summary.md` — Personal Notes") {
			t.Fatalf("Available Sections broke free-form section description:\n%s", frags[0])
		}
		if !strings.Contains(frags[0], "- `sections/links/summary.md` — First Link — First summary\n") {
			t.Fatalf("Available Sections treated free-form link list without Active Cards heading as multi-card:\n%s", frags[0])
		}
	})
}
