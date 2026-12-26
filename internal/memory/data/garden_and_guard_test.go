package data_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	agentapp "github.com/mochyai/mochy/internal/agent/app"
	agentdomain "github.com/mochyai/mochy/internal/agent/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/memory/app"
	memorydata "github.com/mochyai/mochy/internal/memory/data"
	"github.com/mochyai/mochy/internal/memory/domain"
	"github.com/mochyai/mochy/internal/msg/wire"
	loopapp "github.com/mochyai/mochy/internal/run/app/loop"
	rundomain "github.com/mochyai/mochy/internal/run/domain"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/storetest/matrix"
	"github.com/mochyai/mochy/internal/tool"
	workapp "github.com/mochyai/mochy/internal/work/app"
	workdomain "github.com/mochyai/mochy/internal/work/domain"
)

func gardenStateOf(f *fx) domain.GardenState {
	f.t.Helper()
	var gs domain.GardenState
	f.inTx(func(_ context.Context, _ store.Tx, r app.Repos) error {
		var err error
		gs, err = r.V2.GetGardenState(f.owner, domain.DefaultScopeID)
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

func makeCardWithSize(id string, targetBytes int) string {
	header := fmt.Sprintf("---\nid: %s\ntitle: Card %s\nsummary: Sized card.\norigin: explicit\n---\n", id, id)
	pad := max(targetBytes-len(header), 1)
	return header + strings.Repeat("x", pad) + "\n"
}

func TestCardWriteValidationAndForegroundSoftBudgetGarden(t *testing.T) {
	t.Parallel()
	matrix.Run(t, libAllMigs, func(t *testing.T, db store.DB) {
		l := newLibFx(t, db)
		validCard, err := domain.FormatCard(domain.Card{
			ID: "c-valid", Title: "Valid Card", Summary: "Concise valid summary.",
			Origin: domain.OriginBackground, UpdatedAt: l.clock.Now(), Body: "clean body",
		})
		must(t, "format valid card", err)

		// Malformed or >16 KiB card is rejected by CardService.Write.
		if _, err := l.cards.Write(l.ctx(), app.WriteCardReq{
			Owner: l.owner, RelPath: domain.GlobalCardsPrefix + "bad.md", Content: "no frontmatter\n",
		}); !errors.Is(err, domain.ErrInvalidCard) {
			t.Fatalf("malformed write = %v, want ErrInvalidCard", err)
		}
		if _, err := l.cards.Write(l.ctx(), app.WriteCardReq{
			Owner: l.owner, RelPath: domain.GlobalCardsPrefix + "huge.md", Content: makeCardWithSize("c-huge", domain.MaxCardBytes+512),
		}); !errors.Is(err, domain.ErrInvalidCard) {
			t.Fatalf(">16KiB write = %v, want ErrInvalidCard", err)
		}

		// Valid write succeeds without warning.
		res, err := l.cards.Write(l.ctx(), app.WriteCardReq{
			Owner: l.owner, RelPath: domain.GlobalCardsPrefix + "ok.md", Content: string(validCard),
		})
		must(t, "write valid card", err)
		if res.Warning != "" {
			t.Fatalf("unexpected warning on small card: %q", res.Warning)
		}

		// Foreground write exceeding CardWarnBytes (6 KiB) succeeds with warning
		// and inline-reconciles GardenState to schedule routine Gardener (+24h) + KindMaintain.
		tSeed := l.clock.Now()
		l.inTx(func(_ context.Context, _ store.Tx, r app.Repos) error {
			return r.V2.SaveGardenState(l.owner, domain.DefaultScopeID, domain.GardenState{
				LastRunAt:  &tSeed,
				LastDigest: "prev-digest",
			})
		})
		warnRes, err := l.cards.Write(l.ctx(), app.WriteCardReq{
			Owner: l.owner, RelPath: domain.GlobalCardsPrefix + "warn.md", Content: makeCardWithSize("c-warn", domain.CardWarnBytes+1024),
		})
		must(t, "write warn card", err)
		if warnRes.Warning == "" {
			t.Fatal("expected soft-budget warning for >6 KiB card")
		}
		gs := gardenStateOf(l.fx)
		wantRoutine := tSeed.Add(domain.GardenInterval)
		if gs.NextDueAt == nil || !gs.NextDueAt.Equal(wantRoutine) {
			t.Fatalf("GardenState.NextDueAt = %v, want %v (24h routine interval)", gs.NextDueAt, wantRoutine)
		}
		if len(l.live(app.KindMaintain)) != 1 {
			t.Fatalf("expected KindMaintain enqueued for Garden, got %d", len(l.live(app.KindMaintain)))
		}

		// Exceeding SectionCardSoftCap (20) on a fresh scope (LastRunAt == nil)
		// pulls GardenState immediately due now.
		l.inTx(func(_ context.Context, _ store.Tx, r app.Repos) error {
			return r.V2.SaveGardenState(l.owner, domain.DefaultScopeID, domain.GardenState{})
		})
		for i := range domain.SectionCardSoftCap {
			_, err := l.cards.Write(l.ctx(), app.WriteCardReq{
				Owner:   l.owner,
				RelPath: fmt.Sprintf("%scap-%02d.md", domain.GlobalCardsPrefix, i),
				Content: makeCardWithSize(fmt.Sprintf("c-cap-%02d", i), 256),
			})
			must(t, "write cap card", err)
		}
		gsNow := gardenStateOf(l.fx)
		if gsNow.NextDueAt == nil || !gsNow.NextDueAt.Equal(l.clock.Now().UTC()) {
			t.Fatalf("GardenState.NextDueAt after section overflow = %v, want %v (immediate)", gsNow.NextDueAt, l.clock.Now().UTC())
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

		// Gardener runs BEFORE the due incremental cursor, using
		// MaintenancePresetID + tool.GroupMemory only.
		gReq, ok := runMaintainNow(l)
		if !ok {
			t.Fatal("expected Gardener run to be dispatched")
		}
		if gReq.cfg.Source.Kind != agentdomain.RefBuiltin || gReq.cfg.Source.ID != rundomain.MaintenancePresetID {
			t.Fatalf("dispatched source = %+v, want builtin %q", gReq.cfg.Source, rundomain.MaintenancePresetID)
		}
		if !slices.Equal(gReq.cfg.ToolGroups, []string{tool.GroupMemory}) {
			t.Fatalf("Gardener ToolGroups = %v, want [%s]", gReq.cfg.ToolGroups, tool.GroupMemory)
		}
		if gs := gardenStateOf(l.fx); gs.ActiveRunID != gReq.run.ID {
			t.Fatalf("GardenState.ActiveRunID = %q, want %q", gs.ActiveRunID, gReq.run.ID)
		}
		if !strings.Contains(gReq.prompt, "## Health Warnings") || !strings.Contains(gReq.prompt, "OVER SECTION BUDGET") {
			t.Fatalf("Gardener prompt missing warnings:\n%s", gReq.prompt)
		}
		if st := l.state(); st.Active.Branch != "" {
			t.Fatalf("Gardener acquired non-empty active branch target: %+v", st.Active)
		}

		// Finish Gardener -> cursor untouched, slot freed, LastDigest stamped &
		// BaselineRunID cleared inline in the same Tx, Maintain scheduled for cursor.
		finishBackgroundRun(l, gReq, true)
		if st := l.state(); st.ActiveRunID != "" {
			t.Fatalf("slot not freed after Gardener end: %+v", st)
		}
		curAfter, ok := fenceCursor(l.fx, br)
		if !ok || curAfter.BranchUpToSeq != 0 || curAfter.DueAt == nil {
			t.Fatalf("Gardener touched branch cursor: %+v ok=%v", curAfter, ok)
		}
		if gs := gardenStateOf(l.fx); gs.LastRunAt == nil || gs.ActiveRunID != "" || gs.BaselineRunID != "" || gs.LastDigest == "" || gs.Failed {
			t.Fatalf("unexpected GardenState after Gardener success: %+v", gs)
		}
		if len(l.live(app.KindMaintain)) != 1 {
			t.Fatalf("expected Maintain=1 after Gardener end, got %d", len(l.live(app.KindMaintain)))
		}

		// Next Maintain immediately dispatches the incremental branch cursor!
		l.advance(time.Second)
		incReq, ok := runMaintainNow(l)
		if !ok {
			t.Fatal("expected incremental Librarian run to be dispatched after Gardener")
		}
		if !slices.Equal(incReq.cfg.ToolGroups, []string{tool.GroupMemory, tool.GroupSessions}) {
			t.Fatalf("incremental Librarian ToolGroups = %v, want [memory sessions]", incReq.cfg.ToolGroups)
		}
		if st := l.state(); st.Active.Branch != br {
			t.Fatalf("incremental run active branch = %q, want %q", st.Active.Branch, br)
		}
		finishBackgroundRun(l, incReq, true)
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
		// Seed 21 cards to trigger immediate Gardener.
		for i := range domain.SectionCardSoftCap + 1 {
			l.putCard(fmt.Sprintf("%scard-%02d.md", domain.GlobalCardsPrefix, i), domain.Card{
				ID: fmt.Sprintf("c-st-%02d", i), Title: fmt.Sprintf("Card %02d", i),
				Summary: "Seed card.", Origin: domain.OriginBackground, UpdatedAt: l.clock.Now(), Body: "body",
			})
		}

		// 1. Gardener runs first and fails -> 1h failure cooldown, shared 1m backoff.
		gReq, ok := runMaintainNow(l)
		if !ok || !slices.Equal(gReq.cfg.ToolGroups, []string{tool.GroupMemory}) {
			t.Fatalf("expected initial Gardener dispatch, got ok=%v tools=%v", ok, gReq.cfg.ToolGroups)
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
		if gs := gardenStateOf(l.fx); !gs.Failed || gs.NextDueAt == nil || !gs.NextDueAt.Equal(failAt.Add(domain.GardenUrgentCooldown)) {
			t.Fatalf("incremental run clobbered Gardener failure cooldown: %+v", gs)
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
		if !ok || !slices.Equal(gRetry.cfg.ToolGroups, []string{tool.GroupMemory}) {
			t.Fatalf("expected Gardener retry immediately after Wake, got ok=%v tools=%v", ok, gRetry.cfg.ToolGroups)
		}
		finishBackgroundRun(l, gRetry, true)

		// 4. onForegroundEnded(wokeBackoff) wakes a due Gardener even when minDue == nil.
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
			return r.V2.SaveGardenState(l.owner, domain.DefaultScopeID, domain.GardenState{
				LastRunAt:  &failAt,
				LastDigest: "stale",
				NextDueAt:  &dueNow,
			})
		})
		for _, ran := l.run(app.KindMaintain); ran; _, ran = l.run(app.KindMaintain) {
		}
		fenceForeground(l.fx, closedBr)
		if got := l.live(app.KindMaintain); len(got) != 1 {
			t.Fatalf("onForegroundEnded(wokeBackoff) with minDue==nil did not schedule due Gardener: live=%d", len(got))
		}
	})
}

func TestGardenerCadenceZeroChangeSkipAndReset(t *testing.T) {
	t.Parallel()
	matrix.Run(t, libAllMigs, func(t *testing.T, db store.DB) {
		l := newLibFx(t, db)
		t0 := l.clock.Now()

		// 1. Healthy initial card -> Maintain reconciles GardenState: LastRunAt=t0, NextDueAt=t0+24h.
		l.putCard(domain.GlobalCardsPrefix+"alpha.md", domain.Card{
			ID: "c-alpha", Title: "Alpha", Summary: "Initial healthy card.",
			Origin: domain.OriginBackground, UpdatedAt: t0, Body: "alpha body",
		})
		if _, dispatched := runMaintainNow(l); dispatched {
			t.Fatal("unexpected immediate Gardener dispatch for healthy initial card")
		}
		gs0 := gardenStateOf(l.fx)
		if gs0.LastRunAt == nil || !gs0.LastRunAt.Equal(t0) || gs0.LastDigest != "" {
			t.Fatalf("seeded GardenState = %+v, want LastRunAt=%v LastDigest=\"\"", gs0, t0)
		}
		if gs0.NextDueAt == nil || !gs0.NextDueAt.Equal(t0.Add(domain.GardenInterval)) {
			t.Fatalf("seeded NextDueAt = %v, want %v", gs0.NextDueAt, t0.Add(domain.GardenInterval))
		}

		// 2. Advance +24h -> initial Gardener pass dispatches; on Succeed, LastDigest is stamped inline and NextDueAt is nil.
		l.advance(domain.GardenInterval)
		t1 := l.clock.Now()
		gReq, ok := runMaintainNow(l)
		if !ok || !slices.Equal(gReq.cfg.ToolGroups, []string{tool.GroupMemory}) {
			t.Fatalf("expected initial Gardener at +24h, got ok=%v tools=%v", ok, gReq.cfg.ToolGroups)
		}
		finishBackgroundRun(l, gReq, true)
		gs1 := gardenStateOf(l.fx)
		if gs1.LastRunAt == nil || !gs1.LastRunAt.Equal(t1) || gs1.LastDigest == "" || gs1.BaselineRunID != "" || gs1.NextDueAt != nil {
			t.Fatalf("post-Gardener GardenState = %+v, want LastRunAt=%v non-empty LastDigest BaselineRunID=\"\" NextDueAt=nil", gs1, t1)
		}

		// 3. Advance +24h with ZERO card changes -> 0 Gardener runs dispatched.
		l.advance(domain.GardenInterval)
		if _, dispatched := runMaintainNow(l); dispatched {
			t.Fatal("Gardener unexpectedly dispatched when cards had zero changes")
		}
		if gs := gardenStateOf(l.fx); gs.NextDueAt != nil {
			t.Fatalf("zero-change NextDueAt = %v, want nil", gs.NextDueAt)
		}

		// 4. Card added -> Maintain detects digest mismatch and dispatches Gardener.
		l.putCard(domain.GlobalCardsPrefix+"external.md", domain.Card{
			ID: "c-ext", Title: "External Edit", Summary: "New card.",
			Origin: domain.OriginExplicit, UpdatedAt: l.clock.Now(), Body: "external body",
		})
		gExt, ok := runMaintainNow(l)
		if !ok || !slices.Equal(gExt.cfg.ToolGroups, []string{tool.GroupMemory}) {
			t.Fatalf("Maintain missed card change when NextDueAt==nil: ok=%v tools=%v", ok, gExt.cfg.ToolGroups)
		}
		finishBackgroundRun(l, gExt, true)

		// 5. Reset clears GardenState cleanly.
		must(t, "Reset", l.svc.Reset(l.ctx(), l.owner))
		gsReset := gardenStateOf(l.fx)
		if gsReset.LastRunAt != nil || gsReset.LastDigest != "" || gsReset.NextDueAt != nil || gsReset.ActiveRunID != "" || gsReset.BaselineRunID != "" || gsReset.Failed {
			t.Fatalf("Reset did not clear GardenState: %+v", gsReset)
		}
	})
}

func TestAvailableSectionsRichDescriptions(t *testing.T) {
	t.Parallel()
	runMatrix(t, func(t *testing.T, db store.DB) {
		f := newFx(t, db)
		f.enable(true)
		base := f.clock.Now()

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

		frags, err := f.svc.ContributeEpoch(f.ctx(), loopapp.EpochReq{
			Owner: f.owner,
			Tools: []string{app.ToolMemoryWrite},
		})
		must(t, "ContributeEpoch", err)
		if len(frags) != 1 {
			t.Fatalf("fragments = %q", frags)
		}
		wantWork := "- `sections/work/summary.md` — Deploy Pipeline — Blue-green rollouts on prod. · DB Backups; Oncall Runbook; Release Checklist"
		if !strings.Contains(frags[0], wantWork) {
			t.Fatalf("Available Sections missing rich multi-card description:\nwant substring: %s\ngot:\n%s", wantWork, frags[0])
		}
	})
}

// If cards_rev advances between planGardenPass and dispatchGarden's LockScope
// transaction, dispatchGarden refuses the stale observations (errSlotContended)
// and admits zero Gardener runs.
func TestGardenDispatchFencesOnCardsRevChange(t *testing.T) {
	t.Parallel()
	matrix.Run(t, libAllMigs, func(t *testing.T, db store.DB) {
		var lockCalls int
		baseBind := memorydata.Binder(db)
		l := newLibFxWith(t, db, func(d app.Deps) app.Deps {
			d.Bind = func(tx store.Tx) app.Repos {
				r := baseBind(tx)
				return app.Repos{
					Settings: r.Settings,
					V2: &cardsRevBumpRepo{
						V2Repo: r.V2,
						onLock: func(v2 app.V2Repo, o kernel.OwnerID, sc string) error {
							lockCalls++
							// 1st LockScope is planGardenPass; 2nd is dispatchGarden.
							if lockCalls == 2 {
								_, _, err := v2.BumpRevisions(o, sc)
								return err
							}
							return nil
						},
					},
				}
			}
			return d
		})
		// Seed 21 cards so Gardener is immediately due.
		for i := range domain.SectionCardSoftCap + 1 {
			l.putCard(fmt.Sprintf("%scard-%02d.md", domain.GlobalCardsPrefix, i), domain.Card{
				ID: fmt.Sprintf("c-rev-%02d", i), Title: fmt.Sprintf("Card %02d", i),
				Summary: "Seed card.", Origin: domain.OriginBackground, UpdatedAt: l.clock.Now(), Body: "body",
			})
		}
		// Ensure initial seed is already complete before resetting lockCalls so
		// 1st LockScope inside Maintain is planGardenPass and 2nd is dispatchGarden.
		must(t, "EnsureSeeded", l.cards.EnsureSeeded(l.ctx(), l.owner, domain.DefaultScopeID))
		lockCalls = 0
		if _, dispatched := runMaintainNow(l); dispatched {
			t.Fatal("Gardener dispatched despite cards_rev advancing between planGardenPass and dispatchGarden")
		}
		if st := l.state(); st.ActiveRunID != "" {
			t.Fatalf("stale Gardener acquired active slot: %+v", st)
		}
		if lockCalls < 2 {
			t.Fatalf("expected >= 2 LockScope calls (planGardenPass + dispatchGarden), got %d", lockCalls)
		}
	})
}

type cardsRevBumpRepo struct {
	app.V2Repo
	onLock func(app.V2Repo, kernel.OwnerID, string) error
}

func (r *cardsRevBumpRepo) LockScope(o kernel.OwnerID, sc string) error {
	if err := r.V2Repo.LockScope(o, sc); err != nil {
		return err
	}
	if r.onLock != nil {
		return r.onLock(r.V2Repo, o, sc)
	}
	return nil
}
