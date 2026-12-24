package data_test

import (
	"context"
	"reflect"
	"testing"
	"time"

	environmentdata "github.com/mochyai/mochy/internal/environment/data"
	"github.com/mochyai/mochy/internal/environment/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/storetest/matrix"
)

func TestWorldsAndPreviewsRepos(t *testing.T) {
	t.Parallel()
	matrix.Run(t, []store.Migrations{environmentdata.Migrations()}, func(t *testing.T, db store.DB) {
		for _, c := range []struct {
			name string
			fn   func(*testing.T, store.DB)
		}{
			{"ProviderStateBindOrCheck", testProviderStateBindOrCheck},
			{"WorldRoundTripAndMicrosecondTimestamps", testWorldRoundTripAndMicros},
			{"EnsureDefaultPrimaryAndReclaimReuse", testEnsureDefaultPrimary},
			{"UpdateSpecGuardsLegacyNoVolume", testUpdateSpecGuardsLegacy},
			{"HoldsAcquireReleaseAndAttemptGuard", testHoldsAcquireRelease},
			{"StopAndReclaimFencesAndClockHold", testStopAndReclaimFences},
			{"PruneDeadHoldsPreservesDurable", testPruneDeadHoldsPreservesDurable},
			{"PreviewsAndAtomicTickets", testPreviewsAndTickets},
		} {
			t.Run(c.name, func(t *testing.T) { c.fn(t, db) })
		}
	})
}

func makePrimaryWorld(id string, o kernel.OwnerID, at time.Time) domain.World {
	return domain.World{
		ID:             id,
		Owner:          o,
		Provider:       "docker",
		DaemonID:       "daemon-1",
		WorldKey:       "primary/" + string(o),
		ContainerName:  "mochy-0123456789abcdef01234567",
		Handle:         "ctr-" + id,
		Trust:          domain.TrustPersonal,
		Persistent:     true,
		IsDefault:      true,
		CapabilityTier: domain.TierStandard,
		Profile:        domain.ProfileDefault,
		NetworkMode:    "mochy-sandbox",
		Image:          "debian:bookworm-slim",
		HomeDir:        "/root",
		StartupCmd:     "true",
		MachineID:      "0123456789abcdef0123456789abcdef",
		MacAddress:     "02:42:ac:11:00:02",
		VolumeName:     "mochy-home-" + id,
		LastActiveAt:   at,
		CreatedAt:      at,
		UpdatedAt:      at,
	}
}

func makeIsolatedWorld(id string, o kernel.OwnerID, boundaryID string, at time.Time) domain.World {
	return domain.World{
		ID:             id,
		Owner:          o,
		Provider:       "docker",
		DaemonID:       "daemon-1",
		WorldKey:       "isolated/" + boundaryID,
		ContainerName:  "mochy-fedcba9876543210fedcba98",
		Handle:         "ctr-" + id,
		Trust:          domain.TrustIsolated,
		BoundaryID:     boundaryID,
		Persistent:     false,
		IsDefault:      false,
		CapabilityTier: domain.TierStandard,
		Profile:        domain.ProfileDefault,
		NetworkMode:    "mochy-sandbox",
		Image:          "debian:bookworm-slim",
		HomeDir:        "/root",
		VolumeName:     "mochy-home-" + id,
		LastActiveAt:   at,
		CreatedAt:      at,
		UpdatedAt:      at,
	}
}

func testProviderStateBindOrCheck(t *testing.T, db store.DB) {
	ctx := context.Background()
	repo := environmentdata.NewProviderStateRepo(db)

	_, err := repo.Get(ctx, "docker")
	wantErr(t, "get missing", err, store.ErrNotFound)

	got, err := repo.BindOrCheck(ctx, "docker", "daemon-aaa", t0)
	must(t, "first bind", err)
	if got != "daemon-aaa" {
		t.Fatalf("bound = %q, want daemon-aaa", got)
	}
	got, err = repo.BindOrCheck(ctx, "docker", "daemon-aaa", t0.Add(time.Minute))
	must(t, "idempotent check", err)
	if got != "daemon-aaa" {
		t.Fatalf("second check = %q", got)
	}
	_, err = repo.BindOrCheck(ctx, "docker", "daemon-bbb", t0.Add(2*time.Minute))
	wantErr(t, "mismatch", err, domain.ErrProviderDaemonMismatch)

	stored, err := repo.Get(ctx, "docker")
	must(t, "get", err)
	if stored != "daemon-aaa" {
		t.Fatalf("stored = %q, want daemon-aaa", stored)
	}
}

func testWorldRoundTripAndMicros(t *testing.T, db store.DB) {
	ctx := context.Background()
	repo := environmentdata.NewWorldsRepo(db)

	// Sub-second microsecond precision must round-trip identically on PG and SQLite.
	at := time.Date(2026, 12, 6, 10, 20, 30, 654321000, time.UTC)
	w := makePrimaryWorld("w-rt", "owner-rt", at)
	w.CreatingBy = "proc-1"
	w.CreatingAt = at.Add(111 * time.Microsecond)

	got, created, err := repo.CreateOrGet(ctx, w)
	must(t, "create", err)
	if !created {
		t.Fatal("expected created=true")
	}
	if !reflect.DeepEqual(got, w) {
		t.Fatalf("round-trip mismatch:\n got: %+v\nwant: %+v", got, w)
	}

	// Duplicate key returns existing row idempotently.
	dup := w
	dup.ID = "w-rt-dup"
	got2, created2, err := repo.CreateOrGet(ctx, dup)
	must(t, "dup create", err)
	if created2 || got2.ID != w.ID {
		t.Fatalf("dup = created=%v id=%q, want false / %q", created2, got2.ID, w.ID)
	}

	// ClearCreating checks holder, updates handle/name/daemon and clears fence.
	err = repo.ClearCreating(ctx, w.ID, "wrong-proc", "h-new", "", "", at.Add(time.Second))
	wantErr(t, "wrong holder clear creating", err, domain.ErrWorldBusy)

	t1 := at.Add(2*time.Second + 333*time.Microsecond)
	must(t, "clear creating", repo.ClearCreating(ctx, w.ID, "proc-1", "h-new", "mochy-newname", "daemon-2", t1))
	after, err := repo.GetByKey(ctx, "docker", w.WorldKey)
	must(t, "get by key", err)
	if after.CreatingBy != "" || !after.CreatingAt.IsZero() || after.Handle != "h-new" ||
		after.ContainerName != "mochy-newname" || after.DaemonID != "daemon-2" || !after.LastActiveAt.Equal(t1) {
		t.Fatalf("after ClearCreating = %+v", after)
	}

	// UpdateHandle + TouchActive monotonic.
	t2 := t1.Add(5 * time.Second)
	must(t, "update handle", repo.UpdateHandle(ctx, w.ID, "h-3", "", "", t2))
	must(t, "touch older ignored", repo.TouchActive(ctx, w.ID, at))
	must(t, "touch newer", repo.TouchActive(ctx, w.ID, t2))
	after, err = repo.Get(ctx, w.ID)
	must(t, "get after touch", err)
	if after.Handle != "h-3" || !after.LastActiveAt.Equal(t2) {
		t.Fatalf("after touch = handle=%q lastActive=%v", after.Handle, after.LastActiveAt)
	}
}

func testEnsureDefaultPrimary(t *testing.T, db store.DB) {
	ctx := context.Background()
	repo := environmentdata.NewWorldsRepo(db)
	o := kernel.OwnerID("owner-prim")

	w1 := makePrimaryWorld("w-prim-1", o, t0)
	got1, created1, err := repo.EnsureDefaultPrimary(ctx, w1)
	must(t, "first primary", err)
	if !created1 || got1.ID != "w-prim-1" {
		t.Fatalf("first = created=%v id=%q", created1, got1.ID)
	}

	// Second attempt with a different ID and key still converges to the single primary.
	w2 := makePrimaryWorld("w-prim-2", o, t0.Add(time.Minute))
	w2.WorldKey = "primary-alt/" + string(o)
	got2, created2, err := repo.EnsureDefaultPrimary(ctx, w2)
	must(t, "second primary", err)
	if created2 || got2.ID != "w-prim-1" {
		t.Fatalf("second = created=%v id=%q, want false / w-prim-1", created2, got2.ID)
	}

	// Reclaiming the first primary allows a fresh primary to be created.
	must(t, "reclaim first", repo.MarkReclaimed(ctx, "w-prim-1", "", t0.Add(2*time.Minute)))
	w3 := makePrimaryWorld("w-prim-3", o, t0.Add(3*time.Minute))
	got3, created3, err := repo.EnsureDefaultPrimary(ctx, w3)
	must(t, "primary after reclaim", err)
	if !created3 || got3.ID != "w-prim-3" {
		t.Fatalf("after reclaim = created=%v id=%q", created3, got3.ID)
	}

	live, err := repo.ListByOwner(ctx, o, false)
	must(t, "list live", err)
	all, err := repo.ListByOwner(ctx, o, true)
	must(t, "list all", err)
	if len(live) != 1 || live[0].ID != "w-prim-3" || len(all) != 2 {
		t.Fatalf("list live=%d all=%d", len(live), len(all))
	}
}

func testUpdateSpecGuardsLegacy(t *testing.T, db store.DB) {
	ctx := context.Background()
	repo := environmentdata.NewWorldsRepo(db)

	vol := makePrimaryWorld("w-vol", "owner-spec", t0)
	_, _, err := repo.CreateOrGet(ctx, vol)
	must(t, "create vol", err)

	legacy := makePrimaryWorld("w-leg", "owner-spec-2", t0)
	legacy.IsDefault = false
	legacy.WorldKey = "legacy/1"
	legacy.VolumeName = ""
	legacy.LegacyNoVolume = true
	_, _, err = repo.CreateOrGet(ctx, legacy)
	must(t, "create legacy", err)

	must(t, "upgrade vol", repo.UpdateSpec(ctx, vol.ID, domain.ProfileHeavy, domain.TierElevated, "debian:bookworm", "echo hi", t0.Add(time.Minute)))
	got, err := repo.Get(ctx, vol.ID)
	must(t, "get vol", err)
	if got.Profile != domain.ProfileHeavy || got.CapabilityTier != domain.TierElevated || got.Image != "debian:bookworm" || got.StartupCmd != "echo hi" {
		t.Fatalf("upgraded = %+v", got)
	}

	err = repo.UpdateSpec(ctx, legacy.ID, domain.ProfileHeavy, domain.TierStandard, "", "", t0.Add(time.Minute))
	wantErr(t, "upgrade legacy", err, domain.ErrLegacyNoVolumeUpgrade)
}

func testHoldsAcquireRelease(t *testing.T, db store.DB) {
	ctx := context.Background()
	repo := environmentdata.NewWorldsRepo(db)

	w := makePrimaryWorld("w-hold", "owner-hold", t0)
	w.StoppedAt = t0.Add(time.Minute)
	_, _, err := repo.CreateOrGet(ctx, w)
	must(t, "create", err)

	t1 := t0.Add(2 * time.Minute)
	h1 := domain.Hold{
		WorldID: w.ID, HoldKey: "run:r1", Kind: domain.HoldRun,
		PreventsSleep: true, Holder: "proc-a", AttemptID: "att-1",
	}
	gotW, err := repo.AcquireHold(ctx, w.ID, h1, t1)
	must(t, "acquire hold", err)
	if gotW.StoppedAt.IsZero() || !gotW.LastActiveAt.Equal(t1) {
		t.Fatalf("acquire should preserve stopped_at until Ensure succeeds and bump last_active_at: %+v", gotW)
	}
	must(t, "update handle clears stopped_at", repo.UpdateHandle(ctx, w.ID, "h-awake", w.ContainerName, w.DaemonID, t1))
	wokenW, err := repo.Get(ctx, w.ID)
	must(t, "get woken", err)
	if !wokenW.StoppedAt.IsZero() {
		t.Fatalf("UpdateHandle should clear stopped_at: %+v", wokenW)
	}

	// Idempotent retry by same attempt succeeds.
	_, err = repo.AcquireHold(ctx, w.ID, h1, t1.Add(time.Second))
	must(t, "same attempt retry", err)

	// Stale/different attempt cannot overwrite live hold on same hold_key.
	hStale := h1
	hStale.AttemptID = "att-old"
	hStale.Holder = "proc-b"
	_, err = repo.AcquireHold(ctx, w.ID, hStale, t1.Add(2*time.Second))
	wantErr(t, "stale attempt overwrite", err, domain.ErrWorldBusy)

	// Wrong attempt_id release leaves hold intact.
	released, err := repo.ReleaseHold(ctx, w.ID, h1.HoldKey, "att-old", t1.Add(3*time.Second))
	must(t, "wrong attempt release", err)
	if released {
		t.Fatal("wrong attempt_id released hold")
	}

	// Matching attempt_id release removes hold and advances last_active_at.
	tRel := t1.Add(4 * time.Second)
	released, err = repo.ReleaseHold(ctx, w.ID, h1.HoldKey, "att-1", tRel)
	must(t, "matching release", err)
	if !released {
		t.Fatal("matching attempt_id did not release hold")
	}
	holds, err := repo.ListHolds(ctx, w.ID)
	must(t, "list holds", err)
	if len(holds) != 0 {
		t.Fatalf("holds after release = %+v", holds)
	}

	// AcquireHoldReplacingDeadIn takes over dead process-bound hold, never durable hold.
	dur := domain.Hold{
		WorldID: w.ID, HoldKey: "mon:m1", Kind: domain.HoldMonitorStream,
		PreventsSleep: true, Holder: "", AttemptID: "att-dur",
	}
	_, err = repo.AcquireHold(ctx, w.ID, dur, tRel.Add(time.Second))
	must(t, "acquire durable", err)
	err = db.InTx(ctx, func(_ context.Context, tx store.Tx) error {
		durOther := dur
		durOther.AttemptID = "att-other"
		_, err := repo.AcquireHoldReplacingDeadIn(tx, w.ID, durOther, []string{"proc-live"}, tRel.Add(2*time.Second))
		return err
	})
	wantErr(t, "cannot replace durable hold", err, domain.ErrWorldBusy)

	procDead := domain.Hold{
		WorldID: w.ID, HoldKey: "term:t1", Kind: domain.HoldTerminal,
		PreventsSleep: true, Holder: "proc-dead", AttemptID: "att-dead",
	}
	_, err = repo.AcquireHold(ctx, w.ID, procDead, tRel.Add(3*time.Second))
	must(t, "acquire proc-dead", err)
	must(t, "take over dead holder", db.InTx(ctx, func(_ context.Context, tx store.Tx) error {
		take := procDead
		take.Holder = "proc-live"
		take.AttemptID = "att-new"
		_, err := repo.AcquireHoldReplacingDeadIn(tx, w.ID, take, []string{"proc-live"}, tRel.Add(4*time.Second))
		return err
	}))
	_, err = repo.ReleaseHold(ctx, w.ID, procDead.HoldKey, "att-new", tRel.Add(5*time.Second))
	must(t, "cleanup proc hold", err)
}

func testStopAndReclaimFences(t *testing.T, db store.DB) {
	ctx := context.Background()
	repo := environmentdata.NewWorldsRepo(db)

	iso := makeIsolatedWorld("w-iso-stop", "owner-sweep", "bound-sweep", t0)
	_, _, err := repo.CreateOrGet(ctx, iso)
	must(t, "create iso", err)

	// ListActiveForSweep finds idle worlds strictly before cutoff.
	sweep, err := repo.ListActiveForSweep(ctx, t0.Add(time.Minute), 10)
	must(t, "list sweep", err)
	if len(sweep) == 0 {
		t.Fatal("expected iso in sweep candidates")
	}

	// Hold run blocks idle & manual sleep.
	runHold := domain.Hold{
		WorldID: iso.ID, HoldKey: "run:r1", Kind: domain.HoldRun,
		PreventsSleep: true, Holder: "proc-1", AttemptID: "a1",
	}
	_, err = repo.AcquireHold(ctx, iso.ID, runHold, t0.Add(10*time.Second))
	must(t, "acquire run", err)

	res, err := repo.TryStartStop(ctx, iso.ID, "proc-sweep", t0.Add(time.Hour), true, t0.Add(time.Hour))
	must(t, "try stop with run hold", err)
	if res.Started || !res.Busy || len(res.BlockingHolds) != 1 || res.BlockingHolds[0] != domain.HoldRun {
		t.Fatalf("stop with run hold = %+v", res)
	}

	// Self-run exclusion allows PATCH /spec stop when only excluded hold exists.
	resExcl, err := repo.TryStartStopExcluding(ctx, iso.ID, "proc-upgrade", "run:r1", t0.Add(time.Hour), true, t0.Add(time.Hour))
	must(t, "try stop excluding self run", err)
	if !resExcl.Started || resExcl.World.StoppingBy != "proc-upgrade" {
		t.Fatalf("stop excluding self run = %+v", resExcl)
	}
	must(t, "abort stop", repo.AbortStop(ctx, iso.ID, "proc-upgrade", t0.Add(time.Hour+time.Second)))

	// Release run hold, add monitor_clock hold (prevents_sleep=false, prevents reclaim=true!).
	_, err = repo.ReleaseHold(ctx, iso.ID, "run:r1", "a1", t0.Add(20*time.Second))
	must(t, "release run", err)
	clockHold := domain.Hold{
		WorldID: iso.ID, HoldKey: "mon:clock1", Kind: domain.HoldMonitorClock,
		PreventsSleep: false, Holder: "", AttemptID: "m1",
	}
	_, err = repo.AcquireHold(ctx, iso.ID, clockHold, t0.Add(30*time.Second))
	must(t, "acquire clock", err)

	// Idle sleep succeeds despite monitor_clock!
	resStop, err := repo.TryStartStop(ctx, iso.ID, "proc-sweep", t0.Add(time.Hour), false, t0.Add(time.Hour))
	must(t, "try stop with monitor_clock", err)
	if !resStop.Started || resStop.World.StoppingBy != "proc-sweep" {
		t.Fatalf("stop with monitor_clock = %+v", resStop)
	}

	// AcquireHold fails with ErrWorldBusy while stopping_by is set.
	_, err = repo.AcquireHold(ctx, iso.ID, runHold, t0.Add(time.Hour+time.Second))
	wantErr(t, "acquire while stopping", err, domain.ErrWorldBusy)

	fenced, err := repo.ListFenced(ctx, 10)
	must(t, "list fenced", err)
	if len(fenced) == 0 || fenced[0].ID != iso.ID {
		t.Fatalf("fenced = %+v", fenced)
	}

	tStop := t0.Add(time.Hour + 2*time.Second)
	must(t, "mark stopped", repo.MarkStopped(ctx, iso.ID, "proc-sweep", tStop))

	// ListReclaimCandidates finds stopped isolated world after cutoff.
	tReclaim := tStop.Add(24 * time.Hour)
	cands, err := repo.ListReclaimCandidates(ctx, tReclaim, 10)
	must(t, "list reclaim", err)
	if len(cands) == 0 || cands[0].ID != iso.ID {
		t.Fatalf("reclaim candidates = %+v", cands)
	}

	// TryStartReclaim is BLOCKED by monitor_clock hold!
	rRes, err := repo.TryStartReclaim(ctx, iso.ID, "proc-sweep", tReclaim, tReclaim)
	must(t, "reclaim blocked by monitor_clock", err)
	if rRes.Started || !rRes.HasHolds {
		t.Fatalf("reclaim with clock hold = %+v, want Started=false HasHolds=true", rRes)
	}

	// Once monitor_clock hold is released, reclaim starts and completes.
	_, err = repo.ReleaseHold(ctx, iso.ID, "mon:clock1", "m1", tReclaim)
	must(t, "release clock", err)
	rRes, err = repo.TryStartReclaim(ctx, iso.ID, "proc-sweep", tReclaim, tReclaim.Add(time.Second))
	must(t, "start reclaim", err)
	if !rRes.Started || rRes.World.ReclaimingBy != "proc-sweep" {
		t.Fatalf("start reclaim = %+v", rRes)
	}
	must(t, "mark reclaimed", repo.MarkReclaimed(ctx, iso.ID, "proc-sweep", tReclaim.Add(2*time.Second)))

	got, err := repo.Get(ctx, iso.ID)
	must(t, "get reclaimed", err)
	if !got.Reclaimed() || got.ReclaimingBy != "" {
		t.Fatalf("reclaimed world = %+v", got)
	}
}

func testPruneDeadHoldsPreservesDurable(t *testing.T, db store.DB) {
	ctx := context.Background()
	repo := environmentdata.NewWorldsRepo(db)

	w := makePrimaryWorld("w-prune", "owner-prune", t0)
	_, _, err := repo.CreateOrGet(ctx, w)
	must(t, "create", err)

	for _, h := range []domain.Hold{
		{WorldID: w.ID, HoldKey: "bg:1", Kind: domain.HoldBgExec, PreventsSleep: true, Holder: "", AttemptID: "a1"},
		{WorldID: w.ID, HoldKey: "mon:s1", Kind: domain.HoldMonitorStream, PreventsSleep: true, Holder: "", AttemptID: "a2"},
		{WorldID: w.ID, HoldKey: "mon:c1", Kind: domain.HoldMonitorClock, PreventsSleep: false, Holder: "", AttemptID: "a3"},
		{WorldID: w.ID, HoldKey: "run:live", Kind: domain.HoldRun, PreventsSleep: true, Holder: "proc-prune-live", AttemptID: "a4"},
		{WorldID: w.ID, HoldKey: "term:dead", Kind: domain.HoldTerminal, PreventsSleep: true, Holder: "proc-prune-dead", AttemptID: "a5"},
	} {
		_, err := repo.AcquireHold(ctx, w.ID, h, t0)
		must(t, "acquire "+h.HoldKey, err)
	}

	deleted, err := repo.PruneDeadHolds(ctx, []string{"proc-prune-live"})
	must(t, "prune with live", err)
	if deleted != 1 {
		t.Fatalf("deleted = %d, want 1", deleted)
	}
	holds, err := repo.ListHolds(ctx, w.ID)
	must(t, "list after first prune", err)
	if len(holds) != 4 {
		t.Fatalf("remaining holds = %+v, want 4", holds)
	}

	// Even with empty liveHolders, ALL durable (holder == '') holds MUST survive.
	deleted, err = repo.PruneDeadHolds(ctx, nil)
	must(t, "prune with empty live", err)
	if deleted != 1 {
		t.Fatalf("deleted with empty live = %d, want 1", deleted)
	}
	holds, err = repo.ListHolds(ctx, w.ID)
	must(t, "list after empty prune", err)
	if len(holds) != 3 {
		t.Fatalf("durable holds remaining = %+v, want 3", holds)
	}
	for _, h := range holds {
		if !h.Durable() {
			t.Fatalf("non-durable hold survived: %+v", h)
		}
	}
}

func testPreviewsAndTickets(t *testing.T, db store.DB) {
	ctx := context.Background()
	repo := environmentdata.NewPreviewsRepo(db)

	at := time.Date(2026, 12, 6, 12, 0, 0, 456789000, time.UTC)
	sb := domain.PreviewGrant{
		ID: "prev-sb", TargetKind: domain.TargetSandbox, WorldID: "w-prev",
		Owner: "owner-p", Port: 3000, InitialPath: "/app?x=1", Title: "Vite",
		ExpiresAt: at.Add(time.Hour), CreatedAt: at,
	}
	lh := domain.PreviewGrant{
		ID: "prev-lh", TargetKind: domain.TargetLocalHost, MachineID: "m-local",
		Owner: "owner-p", Port: 5173, InitialPath: "/", Title: "Local",
		ExpiresAt: at.Add(time.Hour), CreatedAt: at.Add(time.Second),
	}
	must(t, "create sb", repo.Create(ctx, sb))
	must(t, "create lh", repo.Create(ctx, lh))

	got, err := repo.Get(ctx, "prev-sb")
	must(t, "get sb", err)
	if !reflect.DeepEqual(got, sb) {
		t.Fatalf("preview mismatch:\n got: %+v\nwant: %+v", got, sb)
	}
	byWorld, err := repo.ListByWorld(ctx, "w-prev", at, false)
	must(t, "list by world", err)
	if len(byWorld) != 1 || byWorld[0].ID != "prev-sb" {
		t.Fatalf("byWorld = %+v", byWorld)
	}
	byOwner, err := repo.ListByOwner(ctx, "owner-p", at, false)
	must(t, "list by owner", err)
	if len(byOwner) != 2 {
		t.Fatalf("byOwner = %d, want 2", len(byOwner))
	}

	// Ticket creation and atomic single-use consumption.
	tk := domain.PreviewTicket{
		Nonce: "nonce-1", PreviewID: "prev-sb", Owner: "owner-p",
		SessionID: "sess-1", SessionExpiresAt: at.Add(24 * time.Hour),
		ExpiresAt: at.Add(time.Minute),
	}
	must(t, "create ticket", repo.CreateTicket(ctx, tk))

	// Wrong previewID fails without consuming.
	_, err = repo.ConsumeTicket(ctx, "nonce-1", "prev-lh", at.Add(5*time.Second))
	wantErr(t, "wrong preview", err, domain.ErrTicketInvalid)

	// Expired check fails.
	_, err = repo.ConsumeTicket(ctx, "nonce-1", "prev-sb", at.Add(time.Minute))
	wantErr(t, "at expiry", err, domain.ErrTicketInvalid)

	// Valid consumption succeeds once and records used_at.
	tUse := at.Add(10*time.Second + 111*time.Microsecond)
	consumed, err := repo.ConsumeTicket(ctx, "nonce-1", "prev-sb", tUse)
	must(t, "consume once", err)
	if consumed.SessionID != "sess-1" || !consumed.UsedAt.Equal(tUse) || !consumed.SessionExpiresAt.Equal(tk.SessionExpiresAt) {
		t.Fatalf("consumed = %+v", consumed)
	}

	// Second consumption fails atomically.
	_, err = repo.ConsumeTicket(ctx, "nonce-1", "prev-sb", tUse.Add(time.Second))
	wantErr(t, "consume twice", err, domain.ErrTicketInvalid)

	// Revoke enforces owner check and removes from active list.
	revoked, err := repo.Revoke(ctx, "prev-sb", "other-owner", at.Add(time.Minute))
	must(t, "wrong owner revoke", err)
	if revoked {
		t.Fatal("other owner revoked preview")
	}
	revoked, err = repo.Revoke(ctx, "prev-sb", "owner-p", at.Add(time.Minute))
	must(t, "revoke", err)
	if !revoked {
		t.Fatal("owner revoke returned false")
	}
	active, err := repo.ListByWorld(ctx, "w-prev", at.Add(2*time.Minute), false)
	must(t, "list after revoke", err)
	if len(active) != 0 {
		t.Fatalf("active after revoke = %+v", active)
	}

	// PurgeExpired deletes old tickets and revoked/expired previews.
	purged, err := repo.PurgeExpired(ctx, at.Add(2*time.Minute), 100)
	must(t, "purge", err)
	if purged != 2 {
		t.Fatalf("purged = %d, want 2 (1 ticket + 1 revoked preview)", purged)
	}
	_, err = repo.Get(ctx, "prev-lh")
	must(t, "active preview kept", err)
}

// Simultaneous requests must return the same active grant, even when the
// first lookup has no row to lock.
func TestConcurrentPreviewOpen(t *testing.T) {
	t.Parallel()
	matrix.Run(t, []store.Migrations{environmentdata.Migrations()}, func(t *testing.T, db store.DB) {
		repo := environmentdata.NewPreviewsRepo(db)
		ctx := t.Context()
		now := time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)
		base := domain.PreviewGrant{TargetKind: domain.TargetLocalHost, MachineID: "test-machine", Owner: "owner", Port: 3000, InitialPath: "/", CreatedAt: now, ExpiresAt: now.Add(time.Hour)}
		type result struct {
			grant domain.PreviewGrant
			err   error
		}
		results := make(chan result, 2)
		start := make(chan struct{})
		for _, id := range []string{"pv-first", "pv-second"} {
			go func() {
				<-start
				grant := base
				grant.ID = id
				got, err := repo.Open(ctx, grant)
				results <- result{got, err}
			}()
		}
		close(start)
		a, b := <-results, <-results
		if a.err != nil || b.err != nil || a.grant.ID == "" || a.grant.ID != b.grant.ID {
			t.Fatalf("concurrent open: %v %v, %v %v", a.grant, a.err, b.grant, b.err)
		}
		base.ID = "pv-expired-replacement"
		base.CreatedAt = base.ExpiresAt
		base.ExpiresAt = base.CreatedAt.Add(time.Hour)
		if got, err := repo.Open(ctx, base); err != nil || got.ID != base.ID {
			t.Fatalf("reused expired grant: %+v, %v", got, err)
		}
	})
}
