package app

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"time"

	actapp "github.com/mochyai/mochy/internal/activity/app"
	"github.com/mochyai/mochy/internal/environment/domain"
	"github.com/mochyai/mochy/internal/execenv"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/obs"
	"github.com/mochyai/mochy/internal/store"
)

const (
	defaultIdleSleep         = 30 * time.Minute
	defaultIsolatedIdleSleep = 15 * time.Minute
	defaultIsolatedReclaim   = 7 * 24 * time.Hour
	defaultStopGrace         = 15 * time.Second
	fenceWaitPoll            = 250 * time.Millisecond
	fenceWaitLimit           = 60 * time.Second
	readyMarkerPath          = "/tmp/.mochy-execenv/.ready"
)

var (
	// ErrAdditionalPersistentConfirm is returned when creating a second
	// persistent personal world without explicit user confirmation.
	ErrAdditionalPersistentConfirm = errors.New("environment: creating an additional persistent environment requires explicit confirmation")
	// ErrDeleteConfirmRequired is returned when deleting a primary or
	// persistent world without confirm=true.
	ErrDeleteConfirmRequired = errors.New("environment: deleting a persistent environment requires confirm=true")
	// ErrPolicyDenied is returned when a requested profile or capability tier
	// is disabled by deployment policy.
	ErrPolicyDenied = errors.New("environment: requested profile or capability tier is not allowed")
	// ErrIsolationUnavailable is returned when an isolated world is requested
	// while the sandbox provider's network isolation check has not passed.
	ErrIsolationUnavailable = errors.New("environment: sandbox network isolation is not verified")
)

// ErrWorldBusyDetails wraps domain.ErrWorldBusy with the active hold kinds
// blocking a manual sleep or spec upgrade.
type ErrWorldBusyDetails struct {
	ActiveHolds []domain.HoldKind
}

func (e *ErrWorldBusyDetails) Error() string { return domain.ErrWorldBusy.Error() }
func (e *ErrWorldBusyDetails) Unwrap() error { return domain.ErrWorldBusy }

// LifecycleConfig wires Lifecycle.
type LifecycleConfig struct {
	Plan                       SandboxPlan
	DB                         store.DB
	Worlds                     WorldsStore
	ProviderState              ProviderStateStore
	Previews                   PreviewsStore
	BranchAccess               *actapp.BranchAccess
	BackfillBranch             BackfillFocusFunc
	Driver                     execenv.Driver
	Clock                      kernel.Clock
	Log                        *slog.Logger
	Metrics                    *obs.Metrics
	DefaultImage               string
	AllowedProfiles            []domain.Profile
	AllowedTiers               []domain.CapabilityTier
	RequireFirewallForIsolated bool
	IdleSleepAfter             time.Duration
	IsolatedIdleSleepAfter     time.Duration
	IsolatedReclaimAfter       time.Duration
	StopGrace                  time.Duration
}

// Lifecycle is the single unified entry point for sandbox world creation,
// wake-on-access, hold tracking, fence recovery, spec upgrade, and sweeping.
type Lifecycle struct {
	plan           SandboxPlan
	db             store.DB
	worlds         WorldsStore
	providerState  ProviderStateStore
	previews       PreviewsStore
	branchAccess   *actapp.BranchAccess
	backfillBranch BackfillFocusFunc
	provider       execenv.Provisioner
	inv            execenv.Inventory
	suspender      execenv.Suspender
	volCleaner     execenv.VolumeCleaner
	daemonInfo     execenv.DaemonInfo
	clock          kernel.Clock
	log            *slog.Logger
	metrics        *obs.Metrics

	defaultImage    string
	allowedProfiles []domain.Profile
	allowedTiers    []domain.CapabilityTier
	requireFirewall bool
	idleSleep       time.Duration
	isoIdleSleep    time.Duration
	isoReclaimAfter time.Duration
	stopGrace       time.Duration
}

// NewLifecycle constructs a Lifecycle coordinator.
func NewLifecycle(cfg LifecycleConfig) *Lifecycle {
	l := &Lifecycle{
		plan:            cfg.Plan,
		db:              cfg.DB,
		worlds:          cfg.Worlds,
		providerState:   cfg.ProviderState,
		previews:        cfg.Previews,
		branchAccess:    cfg.BranchAccess,
		backfillBranch:  cfg.BackfillBranch,
		provider:        cfg.Driver.Provisioner,
		inv:             cfg.Driver.Inventory,
		suspender:       cfg.Driver.Suspender,
		volCleaner:      cfg.Driver.VolumeCleaner,
		daemonInfo:      cfg.Driver.DaemonInfo,
		clock:           cfg.Clock,
		log:             cfg.Log,
		metrics:         cfg.Metrics,
		defaultImage:    cfg.DefaultImage,
		allowedProfiles: slices.Clone(cfg.AllowedProfiles),
		allowedTiers:    slices.Clone(cfg.AllowedTiers),
		requireFirewall: cfg.RequireFirewallForIsolated,
		idleSleep:       cfg.IdleSleepAfter,
		isoIdleSleep:    cfg.IsolatedIdleSleepAfter,
		isoReclaimAfter: cfg.IsolatedReclaimAfter,
		stopGrace:       cfg.StopGrace,
	}
	if l.log == nil {
		l.log = slog.Default()
	}
	if len(l.allowedProfiles) == 0 {
		l.allowedProfiles = []domain.Profile{domain.ProfileDefault, domain.ProfileHeavy}
	}
	if len(l.allowedTiers) == 0 {
		l.allowedTiers = []domain.CapabilityTier{domain.TierStandard}
	}
	if l.idleSleep <= 0 {
		l.idleSleep = defaultIdleSleep
	}
	if l.isoIdleSleep <= 0 {
		l.isoIdleSleep = defaultIsolatedIdleSleep
	}
	if l.isoReclaimAfter <= 0 {
		l.isoReclaimAfter = defaultIsolatedReclaim
	}
	if l.stopGrace <= 0 {
		l.stopGrace = defaultStopGrace
	}
	if l.metrics != nil && l.plan.Provider != "" {
		for _, op := range []string{"create", "wake"} {
			l.metrics.InitSandboxOp(l.plan.Provider, op, "ok")
			l.metrics.InitSandboxOp(l.plan.Provider, op, "error")
		}
		l.metrics.InitSandboxOp(l.plan.Provider, "preflight", "error")
	}
	return l
}

// Provider returns the underlying sandbox provisioner.
func (l *Lifecycle) Provider() execenv.Provisioner { return l.provider }

// Plan returns the sandbox plan.
func (l *Lifecycle) Plan() SandboxPlan { return l.plan }

// IdleSleepAfter returns the configured idle hibernation window for w.
// Non-persistent (ephemeral) worlds use the shorter ephemeral sleep window;
// persistent workspaces use the longer persistent sleep window.
func (l *Lifecycle) IdleSleepAfter(w domain.World) time.Duration {
	if !w.Persistent {
		return l.isoIdleSleep
	}
	return l.idleSleep
}

// IsolatedReclaimAfter returns the configured isolated world reclaim window.
func (l *Lifecycle) IsolatedReclaimAfter() time.Duration { return l.isoReclaimAfter }

func (l *Lifecycle) holderID() string {
	if l.db != nil && l.db.Process() != nil {
		return l.db.Process().Holder()
	}
	return "local-process"
}

// EnsureDaemonBound verifies that the provider's backing daemon matches the
// single daemon ID bound in environment_provider_state (binding atomically on
// first connect).
func (l *Lifecycle) EnsureDaemonBound(ctx context.Context) (execenv.DaemonStatus, error) {
	if l.daemonInfo == nil {
		return execenv.DaemonStatus{}, nil
	}
	st, err := l.daemonInfo.DaemonStatus(ctx)
	if err != nil {
		return execenv.DaemonStatus{}, err
	}
	if st.ID != "" && l.providerState != nil && l.plan.Provider != "" {
		if _, err := l.providerState.BindOrCheck(ctx, l.plan.Provider, st.ID, l.clock.Now()); err != nil {
			return st, err
		}
	}
	return st, nil
}

// AcquireReq specifies how to locate or create, wake, and optionally hold a
// sandbox world through Lifecycle.AcquireAndOpen.
type AcquireReq struct {
	Owner          kernel.OwnerID
	WorldID        string
	WorldKey       string
	Name           string
	SourceTreeID   kernel.TreeID
	SourceBranchID kernel.BranchID
	Primary        bool
	Boundary       domain.Boundary
	Persistent     bool
	Profile        domain.Profile
	Tier           domain.CapabilityTier
	Image          string
	StartupCmd     string
	// NoWake refuses waking a stopped world, returning domain.ErrWorldSleeping.
	NoWake bool
	// Hold, when non-nil, is acquired atomically before Ensure/Open and
	// released by OpenedWorld.Release.
	Hold *domain.Hold
}

// OpenedWorld is the result of Lifecycle.AcquireAndOpen.
type OpenedWorld struct {
	World   execenv.World
	Row     domain.World
	Created bool
	// Release releases any hold acquired by AcquireAndOpen using
	// context.WithoutCancel; safe to call multiple times or when no hold was taken.
	Release func()
}

// AcquireAndOpen is the single unified entry point for all sandbox Ensure/Open
// operations. It builds execenv.Spec strictly from the persisted
// environment_worlds row, coordinates fences deterministically, and acquires
// any requested hold before opening the container.
func (l *Lifecycle) AcquireAndOpen(ctx context.Context, req AcquireReq) (out OpenedWorld, err error) {
	if l.provider == nil {
		if req.Boundary.IsIsolated() {
			return OpenedWorld{}, domain.ErrIsolationRequiresSandbox
		}
		return OpenedWorld{}, ErrNoSandbox
	}
	start := l.clock.Now()
	op := ""
	defer func() {
		if op == "" || errors.Is(err, domain.ErrWorldBusy) || errors.Is(err, domain.ErrWorldReclaimed) {
			return
		}
		l.observeOp(op, start, err)
	}()

	// Verify daemon identity and isolation policy.
	daemonSt, err := l.EnsureDaemonBound(ctx)
	if err != nil {
		l.observeOp("preflight", start, err)
		return OpenedWorld{}, err
	}
	if req.Boundary.IsIsolated() && l.requireFirewall && l.daemonInfo != nil && !daemonSt.IsolationVerified {
		err = fmt.Errorf("%w: %s", ErrIsolationUnavailable, daemonSt.IsolationError)
		l.observeOp("preflight", start, err)
		return OpenedWorld{}, err
	}

	row, created, err := l.resolveOrCreateRow(ctx, req, daemonSt)
	if err != nil {
		return OpenedWorld{}, err
	}
	if row.Trust == domain.TrustIsolated && l.requireFirewall && l.daemonInfo != nil && !daemonSt.IsolationVerified {
		err = fmt.Errorf("%w: %s", ErrIsolationUnavailable, daemonSt.IsolationError)
		l.observeOp("preflight", start, err)
		return OpenedWorld{}, err
	}
	if row.Reclaimed() {
		return OpenedWorld{}, domain.ErrWorldReclaimed
	}

	// Wait for or recover any active fence before proceeding.
	row, err = l.settleFence(ctx, row, created)
	if err != nil {
		return OpenedWorld{}, err
	}
	if row.Reclaimed() {
		return OpenedWorld{}, domain.ErrWorldReclaimed
	}

	if req.NoWake && row.Stopped() {
		return OpenedWorld{}, domain.ErrWorldSleeping
	}

	holder := l.holderID()
	switch {
	case created || row.CreatingBy == holder:
		op = "create"
	case row.Stopped():
		op = "wake"
	}

	// If we are the creator (creating_by == holder), ensure container and clear creating fence first.
	if row.CreatingBy == holder {
		creating := row
		row, err = l.finishCreation(ctx, creating, holder, daemonSt.ID)
		if err != nil {
			// Record creation latency before best-effort cleanup so discard does not inflate it.
			if op != "" {
				l.observeOp(op, start, err)
				op = ""
			}
			if created {
				l.discardUnprovisioned(ctx, creating)
			}
			return OpenedWorld{}, err
		}
	}

	// Acquire optional hold (exclusive lock up front; stopped_at is cleared after Ensure succeeds).
	release := func() {}
	if req.Hold != nil {
		hold := *req.Hold
		hold.WorldID = row.ID
		if hold.Holder == "" && !hold.Kind.IsDurable() {
			hold.Holder = holder
		}
		updated, err := l.acquireHoldSettlingFence(ctx, row.ID, hold)
		if err != nil {
			return OpenedWorld{}, err
		}
		row = updated
		release = func() {
			if _, rerr := l.ReleaseHold(ctx, row.ID, hold.HoldKey, hold.AttemptID); rerr != nil {
				l.log.WarnContext(context.WithoutCancel(ctx), "environment: release hold failed",
					"world_id", row.ID, "hold_key", hold.HoldKey, "err", rerr)
			}
		}
	} else {
		if err := l.worlds.TouchActive(ctx, row.ID, l.clock.Now()); err != nil && !errors.Is(err, store.ErrNotFound) {
			return OpenedWorld{}, err
		}
	}

	// Build execenv.Spec strictly from the persisted environment_worlds row.
	ref, err := l.provider.Ensure(ctx, execenv.WorldKey(row.WorldKey), specFromWorld(row))
	if err != nil {
		release()
		return OpenedWorld{}, err
	}
	// Always persist handle & clear stopped_at = NULL after Ensure succeeds so
	// both held and no-hold wake paths converge cleanly.
	now := l.clock.Now()
	if err := l.worlds.UpdateHandle(ctx, row.ID, ref.Handle, row.ContainerName, daemonSt.ID, now); err != nil {
		release()
		return OpenedWorld{}, err
	}
	row.Handle = ref.Handle
	if daemonSt.ID != "" {
		row.DaemonID = daemonSt.ID
	}
	row.StoppedAt = time.Time{}

	w, err := l.provider.Open(ctx, ref)
	if err != nil {
		release()
		return OpenedWorld{}, err
	}
	return OpenedWorld{World: w, Row: row, Created: created, Release: release}, nil
}

func (l *Lifecycle) observeOp(op string, start time.Time, err error) {
	if l.metrics == nil || l.plan.Provider == "" || start.IsZero() {
		return
	}
	outcome := "ok"
	if err != nil {
		if errors.Is(err, context.Canceled) {
			outcome = "canceled"
		} else {
			outcome = "error"
		}
	}
	l.metrics.ObserveSandboxOp(l.plan.Provider, op, outcome, l.clock.Now().Sub(start))
}

func (l *Lifecycle) resolveOrCreateRow(ctx context.Context, req AcquireReq, daemonSt execenv.DaemonStatus) (domain.World, bool, error) {
	if req.WorldID != "" {
		w, err := l.worlds.Get(ctx, req.WorldID)
		if err != nil {
			return domain.World{}, false, err
		}
		return w, false, nil
	}
	now := l.clock.Now()
	holder := l.holderID()

	if req.Primary {
		key := req.WorldKey
		if key == "" {
			key = PrimaryWorldKey(req.Owner)
		}
		w := l.newWorldRecord(req, key, daemonSt, holder, now)
		w.Trust = domain.TrustPersonal
		w.BoundaryID = ""
		w.Persistent = true
		w.IsDefault = true
		return l.worlds.EnsureDefaultPrimary(ctx, w)
	}

	key := req.WorldKey
	if key == "" {
		if req.Boundary.IsIsolated() {
			key = IsolatedWorldKey(req.Boundary.ID) + "/" + randomHex(8)
		} else {
			key = "env/" + randomHex(12)
		}
	}
	if existing, err := l.worlds.GetByKey(ctx, l.plan.Provider, key); err == nil {
		return existing, false, nil
	} else if !errors.Is(err, store.ErrNotFound) {
		return domain.World{}, false, err
	}
	if !req.Boundary.IsIsolated() {
		adopted, ok, err := l.adoptByKey(ctx, req.Owner, key)
		if err != nil {
			return domain.World{}, false, err
		}
		if ok {
			return adopted, false, nil
		}
	}
	w := l.newWorldRecord(req, key, daemonSt, holder, now)
	return l.worlds.CreateOrGet(ctx, w)
}

func (l *Lifecycle) newWorldRecord(req AcquireReq, key string, daemonSt execenv.DaemonStatus, holder string, now time.Time) domain.World {
	id := "w_" + randomHex(12)
	trust := req.Boundary.EffectiveTrust()
	profile := req.Profile
	if profile == "" {
		profile = domain.ProfileDefault
	}
	tier := req.Tier
	if tier == "" {
		tier = domain.TierStandard
	}
	img := req.Image
	if img == "" {
		img = l.defaultImage
	}
	volName := ""
	if l.daemonInfo == nil || daemonSt.UsesNamedVolumes {
		volName = "mochy-home-" + id
	}
	name := strings.TrimSpace(req.Name)
	if name == "" && req.Primary {
		name = domain.DefaultWorkspaceName
	}
	return domain.World{
		ID:             id,
		Owner:          req.Owner,
		Provider:       l.plan.Provider,
		DaemonID:       daemonSt.ID,
		WorldKey:       key,
		ContainerName:  opaqueContainerName(),
		Name:           name,
		SourceTreeID:   req.SourceTreeID,
		SourceBranchID: req.SourceBranchID,
		Trust:          trust,
		BoundaryID:     req.Boundary.ID,
		Persistent:     req.Persistent,
		IsDefault:      req.Primary,
		CapabilityTier: tier,
		Profile:        profile,
		Image:          img,
		StartupCmd:     req.StartupCmd,
		MachineID:      randomHex(16),
		MacAddress:     randomLocalMAC(),
		VolumeName:     volName,
		CreatingBy:     holder,
		CreatingAt:     now,
		LastActiveAt:   now,
		CreatedAt:      now,
		UpdatedAt:      now,
	}
}

func (l *Lifecycle) detachedTimeout(ctx context.Context, d time.Duration) (context.Context, context.CancelFunc) {
	cctx, cancel := context.WithCancelCause(context.WithoutCancel(ctx))
	timer := l.clock.NewTimer(d)
	done := make(chan struct{})
	var once sync.Once
	go func() {
		defer timer.Stop()
		select {
		case <-timer.C():
			cancel(context.DeadlineExceeded)
		case <-done:
		}
	}()
	return cctx, func() {
		once.Do(func() { close(done) })
		cancel(context.Canceled)
	}
}

// discardUnprovisioned reclaims a row this call inserted whose first
// provisioning failed, so a world that never existed (a missing image, a
// refused spec) does not stay listed as a stopped workspace the owner has to
// delete by hand. Best effort: a row left behind is still deletable, and the
// failure of the provisioning is what the caller reports.
func (l *Lifecycle) discardUnprovisioned(ctx context.Context, row domain.World) {
	cctx, cancel := l.detachedTimeout(ctx, l.stopGrace+10*time.Second)
	defer cancel()
	if err := l.reclaimWorldInternal(cctx, row.ID, l.clock.Now(), true, false); err != nil {
		l.log.WarnContext(cctx, "environment: discard world after failed first provisioning failed",
			"world_id", row.ID, "err", err)
	}
}

func (l *Lifecycle) finishCreation(ctx context.Context, row domain.World, holder, daemonID string) (domain.World, error) {
	ref, err := l.provider.Ensure(ctx, execenv.WorldKey(row.WorldKey), specFromWorld(row))
	if err != nil {
		// Always release creating_by fence on failure so transient provider
		// errors never lock out the world until process exit.
		cleanCtx, cancel := l.detachedTimeout(ctx, l.stopGrace+10*time.Second)
		defer cancel()
		if clearErr := l.inTxPublishWorld(cleanCtx, row.ID, func(tx store.Tx) error {
			return l.worlds.ClearCreatingIn(tx, row.ID, holder, "", row.ContainerName, daemonID, l.clock.Now())
		}); clearErr != nil {
			l.log.WarnContext(cleanCtx, "environment: clear creating fence after ensure error failed",
				"world_id", row.ID, "err", clearErr)
		}
		return domain.World{}, err
	}
	now := l.clock.Now()
	if err := l.inTxPublishWorld(context.WithoutCancel(ctx), row.ID, func(tx store.Tx) error {
		return l.worlds.ClearCreatingIn(tx, row.ID, holder, ref.Handle, row.ContainerName, daemonID, now)
	}); err != nil {
		return domain.World{}, err
	}
	return l.worlds.Get(ctx, row.ID)
}

func (l *Lifecycle) acquireHoldSettlingFence(ctx context.Context, worldID string, hold domain.Hold) (domain.World, error) {
	for range 8 {
		w, err := l.worlds.AcquireHold(ctx, worldID, hold, l.clock.Now())
		if err == nil {
			return w, nil
		}
		if !errors.Is(err, domain.ErrWorldBusy) {
			return domain.World{}, err
		}
		// AcquireHold returns a zero World when its transaction rolled back on
		// ErrWorldBusy; re-read the persisted row so active fences are visible.
		if w.ID == "" {
			cur, getErr := l.worlds.Get(ctx, worldID)
			if getErr != nil {
				return domain.World{}, getErr
			}
			w = cur
		}
		if w.Reclaimed() {
			return domain.World{}, domain.ErrWorldReclaimed
		}
		if !w.Fenced() {
			// Contested hold_key: if owned by a dead process holder, replace it atomically.
			live, liveErr := l.liveHolders(ctx)
			if liveErr == nil {
				if replaced, rErr := l.worlds.AcquireHoldReplacingDead(ctx, worldID, hold, live, l.clock.Now()); rErr == nil {
					return replaced, nil
				}
			}
			return domain.World{}, err
		}
		if _, err := l.settleFence(ctx, w, false); err != nil {
			return domain.World{}, err
		}
	}
	return domain.World{}, domain.ErrWorldBusy
}

// PrimaryWorldKey returns the canonical WorldKey of owner's primary world.
func PrimaryWorldKey(owner kernel.OwnerID) string { return "primary/" + string(owner) }

// IsolatedWorldKey returns the canonical WorldKey prefix for an isolated boundary.
func IsolatedWorldKey(boundaryID string) string { return "isolated/" + boundaryID }

// IsolatedBranchWorldKey returns a deterministic per-branch WorldKey inside an
// isolated boundary so child delegates inheriting the parent's boundary ID
// still receive their own fresh sandbox world.
func IsolatedBranchWorldKey(boundaryID string, b kernel.BranchID) string {
	return "isolated/" + boundaryID + "/" + string(b)
}

func specFromWorld(w domain.World) execenv.Spec {
	return execenv.Spec{
		Owner:          w.Owner,
		Label:          execenv.Label(w.BoundaryID),
		Image:          w.Image,
		ContainerName:  w.ContainerName,
		Profile:        string(w.Profile),
		CapabilityTier: string(w.CapabilityTier),
		Persistent:     w.Persistent,
		VolumeName:     w.VolumeName,
		HomeDir:        w.HomeDir,
		MachineID:      w.MachineID,
		MacAddress:     w.MacAddress,
		NetworkMode:    w.NetworkMode,
		StartupCmd:     w.StartupCmd,
	}
}

func opaqueContainerName() string { return "mochy-" + randomHex(12) }

func randomHex(nBytes int) string {
	b := make([]byte, nBytes)
	if _, err := rand.Read(b); err != nil {
		panic(err) // crypto/rand read failure is unrecoverable
	}
	return hex.EncodeToString(b)
}

func randomLocalMAC() string {
	var b [6]byte
	if _, err := rand.Read(b[:]); err != nil {
		panic(err) // crypto/rand read failure is unrecoverable
	}
	// Locally administered unicast MAC (bit 1 set, bit 0 clear).
	b[0] = (b[0] | 0x02) & 0xfe
	return fmt.Sprintf("%02x:%02x:%02x:%02x:%02x:%02x", b[0], b[1], b[2], b[3], b[4], b[5])
}

func (l *Lifecycle) inTxPublishWorld(ctx context.Context, worldID string, fn func(tx store.Tx) error) error {
	if l.db == nil {
		return errors.New("environment: lifecycle db is nil")
	}
	return l.db.InTx(ctx, func(_ context.Context, tx store.Tx) error {
		if err := fn(tx); err != nil {
			return err
		}
		if hints := l.db.Hints(); hints != nil {
			if err := hints.Publish(tx, WorldHintTopic(worldID), []byte(worldID)); err != nil {
				return err
			}
		}
		return nil
	})
}

func (l *Lifecycle) liveHolders(ctx context.Context) ([]string, error) {
	if l.db == nil || l.db.Process() == nil {
		return []string{l.holderID()}, nil
	}
	var holders []string
	err := l.db.Read(ctx, func(_ context.Context, s store.Snapshot) error {
		hs, _, err := l.db.Process().Live(s)
		if err != nil {
			return err
		}
		holders = hs
		return nil
	})
	return holders, err
}

func (l *Lifecycle) isHolderLive(ctx context.Context, holder string) (bool, error) {
	if holder == "" {
		return false, nil
	}
	if holder == l.holderID() {
		return true, nil
	}
	holders, err := l.liveHolders(ctx)
	if err != nil {
		return false, err
	}
	return slices.Contains(holders, holder), nil
}

func (l *Lifecycle) profileAllowed(p domain.Profile) bool {
	return slices.Contains(l.allowedProfiles, p)
}

func (l *Lifecycle) tierAllowed(t domain.CapabilityTier) bool {
	return slices.Contains(l.allowedTiers, t)
}

func normalizeID(s string) string { return strings.TrimSpace(s) }
