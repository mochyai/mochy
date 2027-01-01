package app

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/mochyai/mochy/internal/environment/domain"
	"github.com/mochyai/mochy/internal/execenv"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/store"
)

// CreateWorldReq is a user request to create an explicit sandbox environment.
type CreateWorldReq struct {
	Name                        string
	Trust                       domain.Trust
	Persistent                  bool
	ConfirmAdditionalPersistent bool
	Profile                     domain.Profile
	CapabilityTier              domain.CapabilityTier
	Image                       string
	StartupCmd                  string
}

// CreateUserWorld creates an isolated (low-friction) or additional persistent
// personal world (requiring ConfirmAdditionalPersistent when the owner already
// has a live persistent personal world).
func (l *Lifecycle) CreateUserWorld(ctx context.Context, p kernel.Principal, req CreateWorldReq) (UserWorldView, error) {
	if err := l.plan.require(ctx, p.Owner); err != nil {
		return UserWorldView{}, err
	}
	if l.provider == nil {
		return UserWorldView{}, ErrNoSandbox
	}
	trust := req.Trust
	if trust == "" {
		if req.Persistent {
			trust = domain.TrustPersonal
		} else {
			trust = domain.TrustIsolated
		}
	}
	if !trust.Valid() {
		return UserWorldView{}, domain.ErrInvalidBoundary
	}
	profile := req.Profile
	if profile == "" {
		profile = domain.ProfileDefault
	}
	tier := req.CapabilityTier
	if tier == "" {
		tier = domain.TierStandard
	}
	if !l.profileAllowed(profile) || !l.tierAllowed(tier) {
		return UserWorldView{}, ErrPolicyDenied
	}

	var (
		boundary domain.Boundary
		primary  bool
		key      string
		name     = strings.TrimSpace(req.Name)
	)
	if trust == domain.TrustIsolated {
		if req.Persistent {
			return UserWorldView{}, fmt.Errorf("%w: isolated worlds cannot be persistent", domain.ErrInvalidWorld)
		}
		bid := randomHex(16)
		boundary = domain.IsolatedBoundary(bid)
		key = IsolatedWorldKey(bid) + "/" + randomHex(8)
		if name == "" {
			name = "临时沙箱"
		}
	} else {
		boundary = domain.PersonalBoundary()
		existing, err := l.worlds.ListByOwner(ctx, p.Owner, false)
		if err != nil {
			return UserWorldView{}, err
		}
		hasPersistent := false
		hasPrimary := false
		var existingNames []string
		for _, w := range existing {
			if w.Trust == domain.TrustPersonal && w.Persistent {
				hasPersistent = true
				existingNames = append(existingNames, w.DisplayName())
				if w.IsDefault {
					hasPrimary = true
				}
			}
		}
		if req.Persistent && hasPersistent && !req.ConfirmAdditionalPersistent {
			return UserWorldView{}, ErrAdditionalPersistentConfirm
		}
		if req.Persistent && !hasPrimary {
			primary = true
			key = PrimaryWorldKey(p.Owner)
		} else {
			key = "personal/" + string(p.Owner) + "/" + randomHex(8)
		}
		if req.Persistent && name == "" {
			name = domain.NextWorkspaceName(existingNames)
		}
	}

	opened, err := l.AcquireAndOpen(ctx, AcquireReq{
		Owner:      p.Owner,
		WorldKey:   key,
		Name:       name,
		Primary:    primary,
		Boundary:   boundary,
		Persistent: req.Persistent,
		Profile:    profile,
		Tier:       tier,
		Image:      req.Image,
		StartupCmd: req.StartupCmd,
	})
	if err != nil {
		return UserWorldView{}, err
	}
	defer opened.Release()
	return l.viewForWorld(ctx, opened.Row)
}

// RenameWorld updates a sandbox world's user-visible display name.
func (l *Lifecycle) RenameWorld(ctx context.Context, p kernel.Principal, idOrHandle, name string) (UserWorldView, error) {
	trimmed := strings.TrimSpace(name)
	if trimmed == "" || utf8.RuneCountInString(trimmed) > 100 {
		return UserWorldView{}, fmt.Errorf("%w: invalid name", domain.ErrInvalidWorld)
	}
	w, err := l.resolveOwnedWorld(ctx, p, idOrHandle)
	if err != nil {
		return UserWorldView{}, err
	}
	now := l.clock.Now()
	if err := l.worlds.Rename(ctx, w.ID, trimmed, now); err != nil {
		return UserWorldView{}, err
	}
	w.Name = trimmed
	w.UpdatedAt = now
	return l.viewForWorld(ctx, w)
}

// UpgradeSpecReq changes profile, capability tier, image, or startup command of
// a volume-backed world. ExcludeHoldKey lets an agent's active run upgrade its
// own focused world without deadlocking against its own run hold.
type UpgradeSpecReq struct {
	WorldID        string
	Profile        domain.Profile
	CapabilityTier domain.CapabilityTier
	Image          string
	StartupCmd     *string
	ExcludeHoldKey string
}

// UpgradeSpec upgrades a world's spec while preserving world_id, volume_name,
// machine_id, and mac_address. Legacy containers without a volume and
// persistent worlds whose spec change would require destructive container
// destruction without a named volume are refused with ErrLegacyNoVolumeUpgrade.
func (l *Lifecycle) UpgradeSpec(ctx context.Context, p kernel.Principal, req UpgradeSpecReq) (domain.World, error) {
	w, err := l.resolveOwnedWorld(ctx, p, req.WorldID)
	if err != nil {
		return domain.World{}, err
	}
	if !w.CanUpgradeSpec() {
		return domain.World{}, domain.ErrLegacyNoVolumeUpgrade
	}
	if req.Profile != "" && !l.profileAllowed(req.Profile) {
		return domain.World{}, ErrPolicyDenied
	}
	if req.CapabilityTier != "" && !l.tierAllowed(req.CapabilityTier) {
		return domain.World{}, ErrPolicyDenied
	}
	recreate := w.VolumeName != "" || (req.Image != "" && req.Image != w.Image)
	if w.Persistent && w.VolumeName == "" && recreate {
		return domain.World{}, domain.ErrLegacyNoVolumeUpgrade
	}

	holder := l.holderID()
	now := l.clock.Now()
	res, err := l.worlds.TryStartUpgradeFence(ctx, w.ID, holder, req.ExcludeHoldKey, now)
	if err != nil {
		return domain.World{}, err
	}
	if !res.Started {
		if len(res.BlockingHolds) > 0 {
			return domain.World{}, &ErrWorldBusyDetails{ActiveHolds: res.BlockingHolds}
		}
		return domain.World{}, domain.ErrWorldBusy
	}
	w = res.World
	wasStopped := res.AlreadyStopped

	opCtx, cancel := l.detachedTimeout(ctx, l.stopGrace+30*time.Second)
	defer cancel()

	if ref := (execenv.Ref{Provider: l.plan.Provider, Handle: w.Handle}); ref.Handle != "" {
		if !wasStopped && l.suspender != nil {
			if err := l.suspender.Stop(opCtx, ref, l.stopGrace); err != nil && !errors.Is(err, execenv.ErrNotFound) {
				l.abortStopBestEffort(ctx, w.ID, holder)
				return domain.World{}, err
			}
		}
		if recreate {
			if err := l.provider.Destroy(opCtx, ref); err != nil && !errors.Is(err, execenv.ErrNotFound) {
				l.abortStopBestEffort(ctx, w.ID, holder)
				return domain.World{}, err
			}
		}
	}

	startup := w.StartupCmd
	if req.StartupCmd != nil {
		startup = *req.StartupCmd
	}
	freshName := opaqueContainerName()
	now = l.clock.Now()
	if err := l.inTxPublishWorld(opCtx, w.ID, func(tx store.Tx) error {
		if err := l.worlds.UpdateSpecIn(tx, w.ID, req.Profile, req.CapabilityTier, req.Image, startup, now); err != nil {
			return err
		}
		if recreate {
			if err := l.worlds.UpdateHandleIn(tx, w.ID, "", freshName, w.DaemonID, now); err != nil {
				return err
			}
		}
		if wasStopped {
			return l.worlds.MarkStoppedIn(tx, w.ID, holder, now)
		}
		return nil
	}); err != nil {
		l.abortStopBestEffort(ctx, w.ID, holder)
		return domain.World{}, err
	}

	updated, err := l.worlds.Get(opCtx, w.ID)
	if err != nil {
		if !wasStopped {
			l.abortStopBestEffort(ctx, w.ID, holder)
		}
		return domain.World{}, err
	}
	if !wasStopped {
		ref, err := l.provider.Ensure(opCtx, execenv.WorldKey(updated.WorldKey), specFromWorld(updated))
		if err != nil {
			l.abortStopBestEffort(ctx, updated.ID, holder)
			return domain.World{}, err
		}
		doneAt := l.clock.Now()
		if err := l.inTxPublishWorld(opCtx, updated.ID, func(tx store.Tx) error {
			if err := l.worlds.UpdateHandleIn(tx, updated.ID, ref.Handle, updated.ContainerName, updated.DaemonID, doneAt); err != nil {
				return err
			}
			return l.worlds.AbortStopIn(tx, updated.ID, holder, doneAt)
		}); err != nil {
			l.abortStopBestEffort(ctx, updated.ID, holder)
			return domain.World{}, err
		}
		updated.Handle = ref.Handle
		updated.StoppedAt = time.Time{}
		updated.StoppingBy = ""
		updated.StoppingAt = time.Time{}
	}
	return updated, nil
}

// Sleep stops a running world owned by p. When forceManual is true, idle cutoff
// is bypassed, while active prevents_sleep holds still return *ErrWorldBusyDetails.
func (l *Lifecycle) Sleep(ctx context.Context, p kernel.Principal, idOrHandle string, forceManual bool) (domain.World, error) {
	w, err := l.resolveOwnedWorld(ctx, p, idOrHandle)
	if err != nil {
		return domain.World{}, err
	}
	return l.stopWorld(ctx, w.ID, l.clock.Now(), forceManual)
}

func (l *Lifecycle) stopWorld(ctx context.Context, worldID string, cutoff time.Time, forceManual bool) (out domain.World, err error) {
	holder := l.holderID()
	now := l.clock.Now()

	heldCtx := ctx
	done := func() {}
	if l.db != nil && l.db.Process() != nil {
		heldCtx, done = l.db.Process().Hold(ctx, "env:stop:"+worldID)
	}
	defer done()

	res, err := l.worlds.TryStartStop(heldCtx, worldID, holder, cutoff, forceManual, now)
	if err != nil {
		return domain.World{}, err
	}
	if res.AlreadyStopped {
		return res.World, nil
	}
	if !res.Started {
		if len(res.BlockingHolds) > 0 {
			return res.World, &ErrWorldBusyDetails{ActiveHolds: res.BlockingHolds}
		}
		if res.Busy {
			return res.World, domain.ErrWorldBusy
		}
		return res.World, nil
	}
	defer func() { l.observeOp("sleep", now, err) }()

	stopCtx, cancel := l.detachedTimeout(ctx, l.stopGrace+15*time.Second)
	defer cancel()

	ref := execenv.Ref{Provider: l.plan.Provider, Handle: res.World.Handle}
	if ref.Handle != "" && l.suspender != nil {
		if err := l.suspender.Stop(stopCtx, ref, l.stopGrace); err != nil && !errors.Is(err, execenv.ErrNotFound) {
			l.abortStopBestEffort(ctx, worldID, holder)
			return domain.World{}, err
		}
	}
	if ref.Handle != "" && l.inv != nil {
		desc, err := l.inv.Describe(stopCtx, ref)
		if err != nil && !errors.Is(err, execenv.ErrNotFound) {
			l.abortStopBestEffort(ctx, worldID, holder)
			return domain.World{}, err
		}
		if err == nil && desc.State == "running" {
			l.abortStopBestEffort(ctx, worldID, holder)
			return domain.World{}, domain.ErrWorldBusy
		}
	}

	stopAt := l.clock.Now()
	if err := l.inTxPublishWorld(context.WithoutCancel(ctx), worldID, func(tx store.Tx) error {
		return l.worlds.MarkStoppedIn(tx, worldID, holder, stopAt)
	}); err != nil {
		l.abortStopBestEffort(ctx, worldID, holder)
		return domain.World{}, err
	}
	return l.worlds.Get(context.WithoutCancel(ctx), worldID)
}

func (l *Lifecycle) abortStopBestEffort(ctx context.Context, worldID, holder string) {
	cleanCtx, cancel := l.detachedTimeout(ctx, 10*time.Second)
	defer cancel()
	if err := l.inTxPublishWorld(cleanCtx, worldID, func(tx store.Tx) error {
		return l.worlds.AbortStopIn(tx, worldID, holder, l.clock.Now())
	}); err != nil {
		l.log.WarnContext(cleanCtx, "environment: abort stop fence failed", "world_id", worldID, "err", err)
	}
}

func (l *Lifecycle) abortReclaimBestEffort(ctx context.Context, worldID, holder string) {
	cleanCtx, cancel := l.detachedTimeout(ctx, 10*time.Second)
	defer cancel()
	if err := l.inTxPublishWorld(cleanCtx, worldID, func(tx store.Tx) error {
		return l.worlds.AbortReclaimIn(tx, worldID, holder, l.clock.Now())
	}); err != nil {
		l.log.WarnContext(cleanCtx, "environment: abort reclaim fence failed", "world_id", worldID, "err", err)
	}
}

// Wake starts a stopped world owned by p through AcquireAndOpen, taking a short
// io hold so concurrent sweeps cannot re-stop it mid-wake and clearing stopped_at.
func (l *Lifecycle) Wake(ctx context.Context, p kernel.Principal, idOrHandle string) (UserWorldView, error) {
	w, err := l.resolveOwnedWorld(ctx, p, idOrHandle)
	if err != nil {
		return UserWorldView{}, err
	}
	wakeHold := domain.Hold{
		WorldID:       w.ID,
		HoldKey:       "io:wake:" + randomHex(8),
		Kind:          domain.HoldIO,
		PreventsSleep: true,
		AttemptID:     randomHex(8),
	}
	opened, err := l.AcquireAndOpen(ctx, AcquireReq{
		Owner:    p.Owner,
		WorldID:  w.ID,
		Boundary: w.Boundary(),
		Hold:     &wakeHold,
	})
	if err != nil {
		return UserWorldView{}, err
	}
	defer opened.Release()
	return l.viewForWorld(ctx, opened.Row)
}

// Delete permanently removes a world owned by p through the unified
// reclaimWorld fence flow. Primary and persistent worlds require confirm == true.
func (l *Lifecycle) Delete(ctx context.Context, p kernel.Principal, idOrHandle string, confirm bool) error {
	w, err := l.resolveOwnedWorld(ctx, p, idOrHandle)
	if err != nil {
		return err
	}
	// A world that was never provisioned holds no data to lose, so deleting
	// it needs no confirmation.
	if (w.IsPrimary() || w.Persistent) && w.Handle != "" && !confirm {
		return ErrDeleteConfirmRequired
	}
	return l.reclaimWorld(ctx, w.ID, l.clock.Now(), true)
}

// reclaimWorld is the single unified reclamation flow used by both manual
// Delete and periodic SweepStep: acquires the reclaiming_by fence (rejecting
// any active hold of any kind), destroys the container/VM under a bounded
// non-request-cancellable context, and marks the world reclaimed while revoking
// its previews. Any error aborts and clears reclaiming_by.
func (l *Lifecycle) reclaimWorld(ctx context.Context, worldID string, cutoff time.Time, forceManual bool) error {
	return l.reclaimWorldInternal(ctx, worldID, cutoff, forceManual, true)
}

func (l *Lifecycle) reclaimWorldInternal(ctx context.Context, worldID string, cutoff time.Time, forceManual, observe bool) (retErr error) {
	holder := l.holderID()
	now := l.clock.Now()
	var (
		res StartReclaimResult
		err error
	)
	if forceManual {
		res, err = l.worlds.TryStartReclaimForDelete(ctx, worldID, holder, now)
	} else {
		res, err = l.worlds.TryStartReclaim(ctx, worldID, holder, cutoff, now)
	}
	if err != nil {
		return err
	}
	if !res.Started {
		if forceManual {
			if len(res.BlockingHolds) > 0 {
				return &ErrWorldBusyDetails{ActiveHolds: res.BlockingHolds}
			}
			if res.HasHolds || res.Busy {
				return domain.ErrWorldBusy
			}
		}
		return nil
	}
	if observe {
		defer func() { l.observeOp("reclaim", now, retErr) }()
	}

	opCtx, cancel := l.detachedTimeout(ctx, l.stopGrace+30*time.Second)
	defer cancel()
	if res.World.Handle != "" {
		ref := execenv.Ref{Provider: l.plan.Provider, Handle: res.World.Handle}
		if err := l.provider.Destroy(opCtx, ref); err != nil && !errors.Is(err, execenv.ErrNotFound) {
			l.abortReclaimBestEffort(ctx, worldID, holder)
			return err
		}
	}
	if res.World.VolumeName != "" && l.volCleaner != nil {
		if err := l.volCleaner.DeleteVolume(opCtx, res.World.VolumeName); err != nil {
			l.abortReclaimBestEffort(ctx, worldID, holder)
			return err
		}
	}
	doneAt := l.clock.Now()
	if err := l.inTxPublishWorld(opCtx, worldID, func(tx store.Tx) error {
		if l.previews != nil {
			if _, err := l.previews.RevokeByWorldIn(tx, worldID, doneAt); err != nil {
				return err
			}
		}
		return l.worlds.MarkReclaimedIn(tx, worldID, holder, doneAt)
	}); err != nil {
		l.abortReclaimBestEffort(ctx, worldID, holder)
		return err
	}
	return nil
}

// UserWorldView combines a persisted domain.World with live runtime state and
// active holds for the user environments API.
type UserWorldView struct {
	NanoCPUs            int64
	MemoryBytes         int64
	World               domain.World
	State               string
	Status              string
	WorkDir             string
	SourceTitle         string
	ActiveHolds         []domain.HoldKind
	CanUpgradeSpec      bool
	ReclaimAt           time.Time
	IdleTimeoutSec      int64
	IdleSleepAt         time.Time
	StoppedRetentionSec int64
	AutoDestroyAt       time.Time
	NeverAutoDestroy    bool
}

func (l *Lifecycle) listOwnedWorlds(ctx context.Context, owner kernel.OwnerID) ([]domain.World, error) {
	if _, err := l.AdoptLegacyForOwner(ctx, owner); err != nil {
		l.log.WarnContext(ctx, "environment: adopt legacy containers skipped", "owner", owner, "err", err)
	}
	return l.worlds.ListByOwner(ctx, owner, false)
}

// ListUserWorlds returns p's live persisted worlds enriched with runtime state,
// adopting any pre-existing labeled containers owned by p first.
func (l *Lifecycle) ListUserWorlds(ctx context.Context, p kernel.Principal) ([]UserWorldView, error) {
	if l.plan.Runs() {
		if allowed, err := l.plan.Allows(ctx, p.Owner); err != nil || !allowed {
			return []UserWorldView{}, err
		}
	}
	rows, err := l.listOwnedWorlds(ctx, p.Owner)
	if err != nil {
		return nil, err
	}
	out := make([]UserWorldView, 0, len(rows))
	for _, w := range rows {
		v, err := l.viewForWorld(ctx, w)
		if err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, nil
}

// GetUserWorld resolves a world owned by p by world ID or container handle prefix.
func (l *Lifecycle) GetUserWorld(ctx context.Context, p kernel.Principal, idOrHandle string) (UserWorldView, error) {
	w, err := l.resolveOwnedWorld(ctx, p, idOrHandle)
	if err != nil {
		return UserWorldView{}, err
	}
	return l.viewForWorld(ctx, w)
}

func (l *Lifecycle) viewForWorld(ctx context.Context, w domain.World) (UserWorldView, error) {
	v := UserWorldView{
		World:          w,
		State:          "stopped",
		Status:         "stopped",
		WorkDir:        w.HomeDir,
		CanUpgradeSpec: w.CanUpgradeSpec(),
	}
	if !w.Stopped() && w.Handle != "" {
		v.State, v.Status = "running", "running"
	}
	if w.Handle != "" && l.inv != nil {
		if d, err := l.inv.Describe(ctx, execenv.Ref{Provider: l.plan.Provider, Handle: w.Handle}); err == nil {
			v.State, v.Status = d.State, d.Status
			v.NanoCPUs, v.MemoryBytes = d.NanoCPUs, d.MemoryBytes
			if d.WorkDir != "" {
				v.WorkDir = d.WorkDir
			}
			if v.World.Image == "" {
				v.World.Image = d.Image
			}
			if v.World.NetworkMode == "" {
				v.World.NetworkMode = d.Network
			}
		}
	}
	holds, err := l.worlds.ListHolds(ctx, w.ID)
	if err != nil {
		return UserWorldView{}, err
	}
	hasSleepHold := false
	for _, h := range holds {
		v.ActiveHolds = append(v.ActiveHolds, h.Kind)
		if h.PreventsSleep {
			hasSleepHold = true
		}
	}
	idleDur := l.IdleSleepAfter(w)
	v.IdleTimeoutSec = int64(idleDur.Seconds())
	if v.State == "running" && !hasSleepHold && !w.LastActiveAt.IsZero() {
		v.IdleSleepAt = w.LastActiveAt.Add(idleDur)
	}
	v.NeverAutoDestroy = !w.CanAutoReclaim()
	if w.CanAutoReclaim() {
		v.StoppedRetentionSec = int64(l.isoReclaimAfter.Seconds())
		if w.Stopped() {
			v.ReclaimAt = w.StoppedAt.Add(l.isoReclaimAfter)
			v.AutoDestroyAt = v.ReclaimAt
		}
	}
	if w.SourceBranchID != "" && l.branchAccess != nil {
		title, err := l.branchAccess.BranchTitle(ctx, w.Owner, w.SourceBranchID)
		if err != nil {
			l.log.WarnContext(ctx, "environment: resolve source branch title failed",
				"world_id", w.ID, "branch_id", w.SourceBranchID, "err", err)
		} else {
			v.SourceTitle = title
		}
	}
	return v, nil
}

// resolveOwnedWorld looks up a world by exact world ID, handle, or short handle
// prefix, enforcing owner authorization.
func (l *Lifecycle) resolveOwnedWorld(ctx context.Context, p kernel.Principal, idOrHandle string) (domain.World, error) {
	if err := l.plan.require(ctx, p.Owner); err != nil {
		return domain.World{}, err
	}
	idOrHandle = normalizeID(idOrHandle)
	if idOrHandle == "" || strings.ContainsAny(idOrHandle, "/\\") {
		return domain.World{}, fmt.Errorf("%w: %s", ErrUnknownEnvironment, idOrHandle)
	}
	if w, err := l.worlds.Get(ctx, idOrHandle); err == nil {
		if w.Reclaimed() {
			return domain.World{}, fmt.Errorf("%w: %s", ErrUnknownEnvironment, idOrHandle)
		}
		if err := domain.CheckSandboxWorld(domain.SandboxScope{Auth: l.plan.Auth, Owner: p.Owner}, w, ""); err != nil {
			return domain.World{}, &ErrSandboxDenied{Reason: err}
		}
		return w, nil
	} else if !errors.Is(err, store.ErrNotFound) {
		return domain.World{}, err
	}

	rows, err := l.worlds.ListByOwner(ctx, p.Owner, false)
	if err != nil {
		return domain.World{}, err
	}
	var matched *domain.World
	for i := range rows {
		h := rows[i].Handle
		if h != "" && (h == idOrHandle || strings.HasPrefix(h, idOrHandle)) {
			if matched != nil {
				return domain.World{}, fmt.Errorf("%w: ambiguous environment id %s", ErrUnknownEnvironment, idOrHandle)
			}
			matched = &rows[i]
		}
	}
	if matched != nil {
		return *matched, nil
	}

	if l.inv != nil {
		desc, err := l.inv.Describe(ctx, execenv.Ref{Provider: l.plan.Provider, Handle: idOrHandle})
		if err == nil {
			if err := domain.CheckSandbox(domain.SandboxScope{Auth: l.plan.Auth, Owner: p.Owner}, desc.Owner, kernel.TreeID(desc.Label)); err != nil {
				if errors.Is(err, domain.ErrSandboxNoOwner) {
					return domain.World{}, fmt.Errorf("%w: %s", ErrUnknownEnvironment, idOrHandle)
				}
				return domain.World{}, &ErrSandboxDenied{Reason: err}
			}
			return l.AdoptDescription(ctx, desc)
		}
	}
	return domain.World{}, fmt.Errorf("%w: %s", ErrUnknownEnvironment, idOrHandle)
}
