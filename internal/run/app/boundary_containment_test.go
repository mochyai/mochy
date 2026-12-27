//go:build darwin || linux

package app_test

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	actapp "github.com/mochyai/mochy/internal/activity/app"
	activitydata "github.com/mochyai/mochy/internal/activity/data"
	agentapp "github.com/mochyai/mochy/internal/agent/app"
	agentdomain "github.com/mochyai/mochy/internal/agent/domain"
	envapp "github.com/mochyai/mochy/internal/environment/app"
	envdata "github.com/mochyai/mochy/internal/environment/data"
	envdomain "github.com/mochyai/mochy/internal/environment/domain"
	execfake "github.com/mochyai/mochy/internal/execenv/fake"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/msg"
	runapp "github.com/mochyai/mochy/internal/run/app"
	loop "github.com/mochyai/mochy/internal/run/app/loop"
	"github.com/mochyai/mochy/internal/run/domain"
	ldomain "github.com/mochyai/mochy/internal/run/domain/loop"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/tool"
	toolsdomain "github.com/mochyai/mochy/internal/tools/domain"
	workapp "github.com/mochyai/mochy/internal/work/app"
	workdomain "github.com/mochyai/mochy/internal/work/domain"
)

type fixedConfigResolver struct {
	snap domain.ConfigSnapshot
}

func (f fixedConfigResolver) Resolve(context.Context, kernel.OwnerID, kernel.BranchID, *runapp.AgentSelection) (domain.ConfigSnapshot, error) {
	return f.snap, nil
}

func (f fixedConfigResolver) ResolveWithLast(context.Context, kernel.OwnerID, kernel.BranchID, *domain.Record) (domain.ConfigSnapshot, error) {
	return f.snap, nil
}

func isolatedConfigSnapshot(t *testing.T) domain.ConfigSnapshot {
	t.Helper()
	b, err := agentapp.EncodeRunConfig(agentdomain.RunConfig{
		Model: "m1", Mode: agentdomain.ModeAgent, EnvPolicy: agentdomain.EnvPolicyIsolated,
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	return domain.ConfigSnapshot{Body: b, Mode: agentdomain.ModeAgent, FgWindow: time.Minute}
}

func TestBoundaryInitMismatchDelegateAndCrossSessionContainment(t *testing.T) {
	t.Parallel()
	oneRig(t, func(t *testing.T, r *rig) {
		ctx := t.Context()
		alice := kernel.Principal{Owner: "u1"}

		// 1. Create personal tree, isolated tree B1, and isolated tree B2.
		adm := r.admission()
		pers, err := adm.AdmitRun(ctx, alice, runapp.AdmitRunInput{
			Target:  domain.NewTree(),
			Key:     "k-pers",
			Message: &msg.Message{Role: "user", Content: "personal hello"},
		})
		if err != nil {
			t.Fatalf("admit personal: %v", err)
		}
		iso1, err := adm.AdmitRun(ctx, alice, runapp.AdmitRunInput{
			Target:    domain.NewTree(),
			Key:       "k-iso1",
			Message:   &msg.Message{Role: "user", Content: "iso1 hello"},
			EnvPolicy: agentdomain.EnvPolicyIsolated,
		})
		if err != nil {
			t.Fatalf("admit iso1: %v", err)
		}
		iso2, err := adm.AdmitRun(ctx, alice, runapp.AdmitRunInput{
			Target:    domain.NewTree(),
			Key:       "k-iso2",
			Message:   &msg.Message{Role: "user", Content: "iso2 hello"},
			EnvPolicy: agentdomain.EnvPolicyIsolated,
		})
		if err != nil {
			t.Fatalf("admit iso2: %v", err)
		}

		envRepo := envdata.New(r.fx.DB).Branches
		ePers, _, err := envRepo.Get(ctx, pers.Branch)
		if err != nil || ePers.IsIsolated() {
			t.Fatalf("personal branch boundary = %+v, err=%v", ePers.Boundary(), err)
		}
		eIso1, _, err := envRepo.Get(ctx, iso1.Branch)
		if err != nil || !eIso1.IsIsolated() || eIso1.Boundary().ID == "" {
			t.Fatalf("iso1 branch boundary = %+v, err=%v", eIso1.Boundary(), err)
		}
		eIso2, _, err := envRepo.Get(ctx, iso2.Branch)
		if err != nil || !eIso2.IsIsolated() || eIso2.Boundary().ID == "" || eIso2.Boundary().Equal(eIso1.Boundary()) {
			t.Fatalf("iso2 branch boundary = %+v (iso1=%+v), err=%v", eIso2.Boundary(), eIso1.Boundary(), err)
		}

		// 2. Selecting an isolated preset on an existing personal tree is rejected with ErrEnvPolicyMismatch.
		isoAdm := runapp.NewAdmission(r.fx.Runs, r.fx.Stores.Conversation, fixedConfigResolver{snap: isolatedConfigSnapshot(t)}, r.fx.Stores, nil, nil)
		// End personal run first so Send attempts a fresh run on pers.Branch.
		r.drive = drivesDone
		if res := r.attempt(t, runapp.Attempt{Run: pers.Run, Lease: r.lease(t, pers.Run)}); res.Kind != runapp.ResultDone {
			t.Fatalf("end pers = %+v", res)
		}
		if _, err := isoAdm.Send(ctx, alice, runapp.SendInput{
			Branch:  pers.Branch,
			Key:     "k-pers-mismatch",
			Message: &msg.Message{Role: "user", Content: "try isolated preset"},
		}); !errors.Is(err, runapp.ErrEnvPolicyMismatch) {
			t.Fatalf("isolated preset on personal branch = %v, want ErrEnvPolicyMismatch", err)
		}
		// 2b. Queued turns (Queue=true AND busy QueueIfBusy) MUST also reject EnvPolicy mismatch
		// and isolated machine mounts BEFORE enqueuing onto the inbox!
		if _, err := adm.Send(ctx, alice, runapp.SendInput{
			Branch:    pers.Branch,
			Key:       "k-pers-queued-iso",
			Message:   &msg.Message{Role: "user", Content: "queued isolated policy on personal"},
			Queue:     true,
			EnvPolicy: agentdomain.EnvPolicyIsolated,
		}); !errors.Is(err, runapp.ErrEnvPolicyMismatch) {
			t.Fatalf("queued EnvPolicy=isolated on personal branch = %v, want ErrEnvPolicyMismatch", err)
		}
		if _, err := isoAdm.Send(ctx, alice, runapp.SendInput{
			Branch:  pers.Branch,
			Key:     "k-pers-queued-preset",
			Message: &msg.Message{Role: "user", Content: "queued isolated preset on personal"},
			Queue:   true,
		}); !errors.Is(err, runapp.ErrEnvPolicyMismatch) {
			t.Fatalf("queued isolated preset on personal branch = %v, want ErrEnvPolicyMismatch", err)
		}
		if r.pendingTurns(t, pers.Branch) != 0 {
			t.Fatalf("rejected queued turns leaked onto personal branch inbox")
		}
		// iso1 is still active: queued/QueueIfBusy admission with Mount != nil must fail before queuing!
		busyMountPlan := queueOnly(iso1.Branch, iso1.Tree, "k-iso1-busy-mount", "hash-iso-m", "try mount while busy")
		busyMountPlan.Config = r.config
		busyMountPlan.Mount = &envapp.SendMount{Info: envdomain.MachineInfo{Machine: "m-local", Owner: alice.Owner}}
		if _, err := r.Stores.Admit(ctx, busyMountPlan); !errors.Is(err, envdomain.ErrIsolatedBoundaryRefused) {
			t.Fatalf("queued isolated Admit with Mount = %v, want ErrIsolatedBoundaryRefused", err)
		}
		if r.pendingTurns(t, iso1.Branch) != 0 {
			t.Fatalf("rejected mount turn leaked onto iso1 inbox")
		}

		// 3. Delegated child from isolated B1 (even in a brand-new tree!) inherits IsolatedBoundary(B1).
		lease1 := r.lease(t, iso1.Run)
		park := delegationPark(t, iso1.Run, "c-iso-child")
		r.drive = func(loop.DriveInput) (loop.DriveResult, error) { return park, nil }
		if res := r.attempt(t, runapp.Attempt{Run: iso1.Run, Lease: lease1}); res.Kind != runapp.ResultWait {
			t.Fatalf("iso1 park = %+v", res)
		}
		childExec := park.Outcome.Delegations[0].Exec
		child := r.run(t, kernel.RunOf(childExec))
		if child.Tree == iso1.Tree {
			t.Fatalf("expected delegated child in new tree, got same tree %s", child.Tree)
		}
		eChild, _, err := envRepo.Get(ctx, child.Branch)
		if err != nil || !eChild.Boundary().Equal(eIso1.Boundary()) {
			t.Fatalf("delegated child boundary = %+v, want %+v (err=%v)", eChild.Boundary(), eIso1.Boundary(), err)
		}

		// 4. ReadSession & ListSessions enforce exact Boundary.Equal (B1 sees child in B1, NOT pers or B2!).
		reads := runapp.SessionReads{
			DB:           r.fx.DB,
			Activity:     actapp.NewGetSessions(activitydata.New(r.fx.DB).SessionEntries),
			Exec:         r.fx.Exec,
			Inbox:        r.fx.Stores.Inbox,
			Conversation: r.fx.Stores.Conversation,
			EnvBranches:  envRepo,
		}
		if _, err := reads.Read(ctx, alice.Owner, runapp.ReadSessionOptions{Caller: iso1.Branch, Session: pers.Branch}); !errors.Is(err, envdomain.ErrIsolatedBoundaryRefused) {
			t.Fatalf("ReadSession(iso1 -> pers) = %v, want ErrIsolatedBoundaryRefused", err)
		}
		if _, err := reads.Read(ctx, alice.Owner, runapp.ReadSessionOptions{Caller: iso1.Branch, Session: iso2.Branch}); !errors.Is(err, envdomain.ErrIsolatedBoundaryRefused) {
			t.Fatalf("ReadSession(iso1 -> iso2) = %v, want ErrIsolatedBoundaryRefused", err)
		}
		if _, err := reads.Read(ctx, alice.Owner, runapp.ReadSessionOptions{Caller: iso1.Branch, Session: child.Branch}); err != nil {
			t.Fatalf("ReadSession(iso1 -> same-boundary child) = %v, want nil", err)
		}
		listed, err := reads.List(ctx, alice.Owner, runapp.ListSessionOptions{Caller: iso1.Branch, Mode: "recent"})
		if err != nil {
			t.Fatalf("ListSessions(iso1) = %v", err)
		}
		summaries, _ := listed["sessions"].([]runapp.SessionSummary)
		for _, s := range summaries {
			if s.ID == pers.Branch || s.ID == iso2.Branch {
				t.Fatalf("ListSessions(iso1) leaked cross-boundary session %s", s.ID)
			}
		}
		// 4b. History mode pagination with Limit=1 filters by boundary BEFORE capping and
		// never leaks cross-boundary branch IDs into next_cursor.
		limitOne := 1
		histPage, err := reads.List(ctx, alice.Owner, runapp.ListSessionOptions{Caller: iso1.Branch, Mode: "history", Limit: &limitOne})
		if err != nil {
			t.Fatalf("ListSessions(iso1, history) = %v", err)
		}
		histSummaries, _ := histPage["sessions"].([]runapp.SessionSummary)
		if len(histSummaries) != 1 {
			t.Fatalf("history page len = %d, want 1 (%+v)", len(histSummaries), histSummaries)
		}
		for _, s := range histSummaries {
			if s.ID == pers.Branch || s.ID == iso2.Branch {
				t.Fatalf("history ListSessions(iso1) leaked cross-boundary session %s", s.ID)
			}
		}
		if nc, _ := histPage["next_cursor"].(string); nc != "" {
			if nc == string(pers.Branch) || nc == string(iso2.Branch) {
				t.Fatalf("history next_cursor leaked cross-boundary branch: %q", nc)
			}
		}

		// 5. SendMessage from iso1 -> iso2 and Agent(session_id) from iso1 -> pers are refused!
		msgIntent, _ := json.Marshal(runapp.MessageIntent{To: iso2.Branch, Message: "hi cross-boundary"})
		followIntent, _ := runapp.EncodeIntent(runapp.DelegationIntent{Session: pers.Branch, Task: "follow up personal"})
		crossPark := loop.DriveResult{
			Kind: loop.Parked,
			Outcome: ldomain.AttemptOutcome{
				Delegations: []tool.Deferred{
					{Kind: tool.DeferSessionMessage, Pos: tool.Pos{Path: "c-msg", Index: 0}, Exec: kernel.DeriveExecID(string(iso1.Run), kernel.Pos{Round: 2, Index: 0}), Intent: msgIntent},
					{Kind: tool.DeferDelegation, Pos: tool.Pos{Path: "c-fol", Index: 1}, Exec: kernel.DeriveExecID(string(iso1.Run), kernel.Pos{Round: 2, Index: 1}), Intent: followIntent},
				},
			},
		}
		r.drive = func(loop.DriveInput) (loop.DriveResult, error) { return crossPark, nil }
		if res := r.attempt(t, runapp.Attempt{Run: iso1.Run, Lease: lease1}); res.Kind != runapp.ResultWait {
			t.Fatalf("crossPark attempt = %+v", res)
		}
		for _, d := range crossPark.Outcome.Delegations {
			res, err := r.fx.Exec.ReadResult(ctx, d.Exec)
			if err != nil {
				t.Fatalf("ReadResult(%s) = %v", d.Exec, err)
			}
			if len(res.Result.Inline) == 0 {
				t.Fatalf("expected refusal inline result for cross-boundary call %s", d.Exec)
			}
		}
		if r.pendingTurns(t, iso2.Branch) != 0 {
			t.Fatalf("SendMessage leaked a queued turn onto iso2")
		}
	})
}

func TestBgExecHoldAcquireAndReleaseAtomic(t *testing.T) {
	t.Parallel()
	one(t, func(t *testing.T, d fx) {
		ctx := t.Context()
		worldsRepo := envdata.NewWorldsRepo(d.DB)
		psRepo := envdata.NewProviderStateRepo(d.DB)
		prevRepo := envdata.NewPreviewsRepo(d.DB)
		sb := execfake.NewBackend(t.TempDir()).New()
		lc := envapp.NewLifecycle(envapp.LifecycleConfig{
			Plan:          envapp.SandboxPlan{Provider: execfake.ProviderID},
			DB:            d.DB,
			Worlds:        worldsRepo,
			ProviderState: psRepo,
			Previews:      prevRepo,
			Driver:        sb.Driver(),
			Clock:         d.Clock,
		})
		d.Stores.WorldHolds = lc.Bind

		// Seed a live sandbox world.
		now := d.Clock.Now()
		w, _, err := worldsRepo.CreateOrGet(ctx, envdomain.World{
			ID: "w-bg-1", Owner: "u1", Provider: execfake.ProviderID,
			WorldKey: "primary/u1", Trust: envdomain.TrustPersonal, Persistent: true, IsDefault: true,
			VolumeName: "mochy-home-w-bg-1", LastActiveAt: now, CreatedAt: now, UpdatedAt: now,
		})
		if err != nil {
			t.Fatal(err)
		}

		// Park a background exec_command targeting w-bg-1 -> bg_exec hold MUST be acquired atomically.
		wt, _ := claimed(t, d, "1", time.Minute)
		rs := adopted(t, d, &wt, 1)
		bgExec := rs[0].Exec
		handle := toolsdomain.EncodeHandle(toolsdomain.AwaitHandle{
			Tool:      "exec_command",
			Provider:  execfake.ProviderID,
			RefHandle: "h1",
			StartKey:  "sk1",
			Branch:    wt.Branch,
			WorldID:   w.ID,
		})
		rs[0].Effect = loop.EffectBackground
		rs[0].Node = result(wt, rs[0], "running in background", false)
		rs[0].Deferred = &tool.Deferred{Kind: tool.DeferBackground, Exec: bgExec, Pos: rs[0].Key.Pos(), Handle: handle}
		if _, err := loop.NewWrites(d.Loop()).RecordResults(ctx, wt, rs); err != nil {
			t.Fatalf("RecordResults(background): %v", err)
		}
		holds, err := worldsRepo.ListHolds(ctx, w.ID)
		if err != nil || len(holds) != 1 || holds[0].Kind != envdomain.HoldBgExec || holds[0].Holder != "" || !holds[0].PreventsSleep {
			t.Fatalf("holds after background handoff = %+v (err=%v), want 1 durable bg_exec hold", holds, err)
		}

		// Simulate GiveUp terminal hook releasing the bg_exec hold atomically in tx.
		it, _, err := d.Work.Get(ctx, workapp.RefKey("tools.await", workdomain.DedupeKey(bgExec)))
		if err != nil {
			t.Fatal(err)
		}
		awaits := runapp.NewAwaits(nil, d.Stores)
		if err := d.DB.InTx(ctx, func(ctx context.Context, tx store.Tx) error {
			return awaits.GivenUpIn(ctx, tx, it.ID())
		}); err != nil {
			t.Fatalf("GivenUpIn: %v", err)
		}
		holdsAfter, err := worldsRepo.ListHolds(ctx, w.ID)
		if len(holdsAfter) != 0 || err != nil {
			t.Fatalf("holds after GivenUpIn = %+v (err=%v), want empty", holdsAfter, err)
		}
	})
}

type countingBranchEnvRepo struct {
	envapp.BranchEnvRepo
	gets int
}

func (c *countingBranchEnvRepo) Get(ctx context.Context, b kernel.BranchID) (*envdomain.BranchEnv, int64, error) {
	c.gets++
	return c.BranchEnvRepo.Get(ctx, b)
}

// TestAttemptSpecIsolatedFrozenAcrossAllPaths verifies that startRun freezes
// EnvPolicyIsolated into the run's config snapshot for every isolated admission
// path (session-level env_policy with default preset, follow-up Send, Fork,
// delegated child, and queued-root WakeOnFacts) while personal runs stay
// non-isolated and driveIn performs zero standalone EnvBranches reads.
func TestAttemptSpecIsolatedFrozenAcrossAllPaths(t *testing.T) {
	t.Parallel()
	oneRig(t, func(t *testing.T, r *rig) {
		ctx := t.Context()
		alice := kernel.Principal{Owner: "u1"}
		spy := &countingBranchEnvRepo{BranchEnvRepo: r.Stores.EnvBranches}
		r.Stores.EnvBranches = spy

		driveIsolated := func(t *testing.T, runID kernel.RunID, res loop.DriveResult) bool {
			t.Helper()
			spy.gets = 0
			var gotIsolated bool
			r.drive = func(in loop.DriveInput) (loop.DriveResult, error) {
				gotIsolated = in.Spec.Isolated
				return res, nil
			}
			out := r.attempt(t, runapp.Attempt{Run: runID, Lease: r.lease(t, runID)})
			if out.Kind == runapp.ResultLost || out.Kind == runapp.ResultRetry {
				t.Fatalf("attempt %s = %+v", runID, out)
			}
			return gotIsolated
		}

		adm := r.admission()

		// 1. Personal root run -> Isolated=false, 0 EnvBranches.Get in driveIn.
		pers, err := adm.AdmitRun(ctx, alice, runapp.AdmitRunInput{
			Target:  domain.NewTree(),
			Key:     "k-iso-freeze-pers",
			Message: &msg.Message{Role: "user", Content: "personal"},
		})
		if err != nil {
			t.Fatalf("admit personal: %v", err)
		}
		if got := driveIsolated(t, pers.Run, loop.DriveResult{Kind: loop.Ended, Outcome: ldomain.AttemptOutcome{Kind: ldomain.OutcomeDone}}); got {
			t.Fatalf("personal run AttemptSpec.Isolated = true, want false")
		}
		if spy.gets != 0 {
			t.Fatalf("personal driveIn EnvBranches.Get count = %d, want 0", spy.gets)
		}

		// 2. Session-level isolated root with default (personal) preset -> Isolated=true, 0 EnvBranches.Get.
		isoRoot, err := adm.AdmitRun(ctx, alice, runapp.AdmitRunInput{
			Target:    domain.NewTree(),
			Key:       "k-iso-freeze-root",
			Message:   &msg.Message{Role: "user", Content: "isolated root"},
			EnvPolicy: agentdomain.EnvPolicyIsolated,
		})
		if err != nil {
			t.Fatalf("admit isoRoot: %v", err)
		}
		if got := driveIsolated(t, isoRoot.Run, loop.DriveResult{Kind: loop.Ended, Outcome: ldomain.AttemptOutcome{Kind: ldomain.OutcomeDone}}); !got {
			t.Fatalf("isolated root AttemptSpec.Isolated = false, want true")
		}
		if spy.gets != 0 {
			t.Fatalf("isolated root driveIn EnvBranches.Get count = %d, want 0", spy.gets)
		}

		// 3. Follow-up Send on isolated branch with default (personal) preset -> Isolated=true, 0 EnvBranches.Get.
		follow, err := adm.Send(ctx, alice, runapp.SendInput{
			Branch:  isoRoot.Branch,
			Key:     "k-iso-freeze-send",
			Message: &msg.Message{Role: "user", Content: "follow-up with default preset"},
		})
		if err != nil {
			t.Fatalf("follow-up Send: %v", err)
		}
		if got := driveIsolated(t, follow.Run, loop.DriveResult{Kind: loop.Ended, Outcome: ldomain.AttemptOutcome{Kind: ldomain.OutcomeDone}}); !got {
			t.Fatalf("follow-up Send AttemptSpec.Isolated = false, want true")
		}
		if spy.gets != 0 {
			t.Fatalf("follow-up driveIn EnvBranches.Get count = %d, want 0", spy.gets)
		}

		// 4. Fork of isolated branch with default (personal) preset -> Isolated=true, 0 EnvBranches.Get.
		forked, err := adm.AdmitRun(ctx, alice, runapp.AdmitRunInput{
			Target:  domain.Fork(isoRoot.Tree, lastNode(t, r, isoRoot.Branch)),
			Key:     "k-iso-freeze-fork",
			Message: &msg.Message{Role: "user", Content: "forked with default preset"},
		})
		if err != nil {
			t.Fatalf("fork isolated: %v", err)
		}
		// Park the forked run with a delegation to also test delegated child freezing!
		park := delegationPark(t, forked.Run, "c-freeze-child")
		if got := driveIsolated(t, forked.Run, park); !got {
			t.Fatalf("forked isolated AttemptSpec.Isolated = false, want true")
		}

		// 5. Delegated child from isolated branch (new tree) -> Isolated=true, 0 EnvBranches.Get.
		childRun := kernel.RunOf(park.Outcome.Delegations[0].Exec)
		if got := driveIsolated(t, childRun, loop.DriveResult{Kind: loop.Ended, Outcome: ldomain.AttemptOutcome{Kind: ldomain.OutcomeDone}}); !got {
			t.Fatalf("delegated child AttemptSpec.Isolated = false, want true")
		}
		if spy.gets != 0 {
			t.Fatalf("delegated child driveIn EnvBranches.Get count = %d, want 0", spy.gets)
		}

		// 6. Queued turn on new isolated tree woken by WakeOnFacts -> Isolated=true, 0 EnvBranches.Get.
		queuedIso, err := adm.AdmitRun(ctx, alice, runapp.AdmitRunInput{
			Target:    domain.NewTree(),
			Key:       "k-iso-freeze-queued",
			Message:   &msg.Message{Role: "user", Content: "queued isolated"},
			Queue:     true,
			EnvPolicy: agentdomain.EnvPolicyIsolated,
		})
		if err != nil {
			t.Fatalf("queued isolated root: %v", err)
		}
		if err := r.wakes().WakeOnFacts(ctx, runapp.WakeJob{Kind: runapp.WakeBranch, Owner: alice.Owner, Branch: queuedIso.Branch}, "w-iso-freeze"); err != nil {
			t.Fatalf("WakeOnFacts: %v", err)
		}
		woken, err := r.Runs.Active(ctx, queuedIso.Branch)
		if err != nil || woken == nil {
			t.Fatalf("active woken run = %v, err=%v", woken, err)
		}
		if got := driveIsolated(t, woken.ID, loop.DriveResult{Kind: loop.Ended, Outcome: ldomain.AttemptOutcome{Kind: ldomain.OutcomeDone}}); !got {
			t.Fatalf("woken isolated run AttemptSpec.Isolated = false, want true")
		}
		if spy.gets != 0 {
			t.Fatalf("woken isolated driveIn EnvBranches.Get count = %d, want 0", spy.gets)
		}
	})
}
