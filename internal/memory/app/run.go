package app

import (
	"context"
	"slices"
	"time"

	agentdomain "github.com/mochyai/mochy/internal/agent/domain"
	convapp "github.com/mochyai/mochy/internal/conversation/app"
	convdomain "github.com/mochyai/mochy/internal/conversation/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/memory/domain"
	loopapp "github.com/mochyai/mochy/internal/run/app/loop"
	rundomain "github.com/mochyai/mochy/internal/run/domain"
	"github.com/mochyai/mochy/internal/store"
	workdomain "github.com/mochyai/mochy/internal/work/domain"
)

var _ loopapp.EpochContributor = (*Service)(nil)

func isMaintenanceSource(kind, id string) bool {
	return kind == string(agentdomain.RefBuiltin) && id == rundomain.MaintenancePresetID
}

// EpochEnabled reports whether foreground memory injection is currently active
// for req.Owner and req's run source, and whether this run has read-only access
// (lacking MemoryWrite and MemoryDelete in its selected tools). When sn is
// non-nil it reads inside the caller's shared read snapshot so steady-state
// rounds open zero extra transactions.
func (s *Service) EpochEnabled(ctx context.Context, sn store.Snapshot, req loopapp.EpochScopeReq) (loopapp.EpochScopeState, error) {
	if !s.cfg.UseMemories || isMaintenanceSource(req.SourceKind, req.SourceID) {
		return loopapp.EpochScopeState{}, nil
	}
	var (
		on  bool
		err error
	)
	switch {
	case s.d.BindRead != nil && sn != nil:
		on, err = s.d.BindRead(sn).SettingsEnabled(ctx, req.Owner)
	case s.d.BindRead != nil && s.d.DB != nil:
		err = s.d.DB.Read(ctx, func(ctx context.Context, sn store.Snapshot) error {
			var rerr error
			on, rerr = s.d.BindRead(sn).SettingsEnabled(ctx, req.Owner)
			return rerr
		})
	case s.d.DB != nil && s.d.Bind != nil:
		err = s.tx.do(ctx, func(r Repos) error {
			on = false
			st, _, gerr := r.Settings.Get(ctx, req.Owner)
			if gerr != nil {
				return gerr
			}
			on = st.Enabled()
			return nil
		})
	}
	if err != nil || !on {
		return loopapp.EpochScopeState{}, err
	}
	canWrite := slices.Contains(req.Tools, ToolMemoryWrite) || slices.Contains(req.Tools, ToolMemoryDelete)
	return loopapp.EpochScopeState{Enabled: true, ReadOnly: !canWrite}, nil
}

// ContributeEpoch returns the L0 static memory fragment pinned into a newly
// opened ContextEpoch: derived global summary + summaries of pinned sections +
// Available Sections under Token-first budgets plus unified Memory* tool access
// guidance. Maintenance runs skip foreground memory injection.
func (s *Service) ContributeEpoch(ctx context.Context, req loopapp.EpochReq) ([]string, error) {
	if !s.cfg.UseMemories || isMaintenanceSource(req.SourceKind, req.SourceID) {
		return nil, nil
	}
	if !req.GateVerified {
		st, err := s.EpochEnabled(ctx, nil, loopapp.EpochScopeReq{
			Owner:      req.Owner,
			SourceKind: req.SourceKind,
			SourceID:   req.SourceID,
			Tools:      req.Tools,
		})
		if err != nil || !st.Enabled {
			return nil, err
		}
		req.MemoryReadOnly = st.ReadOnly
	}
	var recent domain.RecentSessions
	if slices.Contains(req.Tools, toolReadSessionName) {
		var rerr error
		recent, rerr = s.recentUncoveredSessions(ctx, req.Owner, req.Branch)
		if rerr != nil {
			s.d.Log.WarnContext(ctx, "memory: list recent uncovered sessions", "owner", req.Owner, "branch", req.Branch, "err", rerr)
		}
	}
	var snap DerivedSnapshot
	if s.d.Cards != nil {
		var err error
		snap, err = s.d.Cards.DeriveSnapshot(ctx, req.Owner, domain.DefaultScopeID)
		if err != nil {
			return nil, err
		}
	}
	guide, opens := domain.ForegroundAccessGuide(!req.MemoryReadOnly)
	frag := domain.AssembleEpochSummary(snap.GlobalSummary, snap.Sections, req.MemorySections, guide, opens, recent)
	return []string{frag}, nil
}

// holdsSlot reports whether run holds st's active maintenance slot.
func holdsSlot(st domain.MemoryState, run kernel.RunID) bool {
	return run != "" && st.ActiveRunID == run
}

// OnRunEnded reacts strictly inside tx (ZERO file I/O, ZERO nested transactions):
//   - Maintenance runs (trusted built-in preset source): verify reset_epoch,
//     commit cursor progress, reconcile GardenState inline from DB cards, clear
//     active_run_id, reschedule next work, and queue ephemeral maintenance branch
//     cleanup.
//   - Unreadable config snapshots: release the maintenance slot and clean up if
//     e.Run matches active_run_id; otherwise skip foreground learning.
//   - Other hidden runs and manual compactions: no-op.
//   - Foreground runs: update memory_cursors (fixed-window due_at), wake
//     backoff on Succeeded, and schedule KindMaintain.
func (s *Service) OnRunEnded(ctx context.Context, tx store.Tx, e rundomain.RunEnded) error {
	if e.ConfigUnreadable {
		return s.onUnreadableRunEnded(ctx, tx, e)
	}
	if isMaintenanceSource(string(e.Source.Kind), string(e.Source.ID)) {
		return s.onMaintenanceEnded(ctx, tx, e)
	}
	if e.Hidden || e.Kind == rundomain.KindCompact {
		return nil
	}
	return s.onForegroundEnded(ctx, tx, e)
}

func (s *Service) onUnreadableRunEnded(ctx context.Context, tx store.Tx, e rundomain.RunEnded) error {
	const scope = domain.DefaultScopeID
	repos := s.d.Bind(tx)
	if err := repos.V2.LockScope(e.Owner, scope); err != nil {
		return err
	}
	st, _, err := repos.V2.GetState(e.Owner, scope)
	if err != nil {
		return err
	}
	if !holdsSlot(st, e.Run) {
		return nil
	}
	e.Succeeded = false
	return s.onMaintenanceEndedLocked(ctx, tx, repos, st, e)
}

func (s *Service) onForegroundEnded(ctx context.Context, tx store.Tx, e rundomain.RunEnded) error {
	if e.Kind == rundomain.KindDelegated {
		return nil
	}
	const scope = domain.DefaultScopeID
	repos := s.d.Bind(tx)
	on, err := repos.V2.SettingsEnabled(ctx, e.Owner)
	if err != nil || !on {
		return err
	}
	if err := repos.V2.LockScope(e.Owner, scope); err != nil {
		return err
	}
	// Re-check SettingsEnabled inside LockScope to serialize cleanly with
	// concurrent SetSettings(enabled=false).
	on, err = repos.V2.SettingsEnabled(ctx, e.Owner)
	if err != nil || !on {
		return err
	}
	now := s.d.Clock.Now()
	prevState, found, err := repos.V2.GetState(e.Owner, scope)
	if err != nil {
		return err
	}
	firstEnable := !found || prevState.EnabledAt == nil
	if firstEnable {
		if _, err := repos.V2.EnsureEnabledAt(e.Owner, scope, now); err != nil {
			return err
		}
	}
	if err := s.ensureCursorIn(ctx, tx, repos, e.Owner, scope, e.Branch); err != nil {
		return err
	}
	// Wake backoff immediately when any foreground run completes successfully.
	wokeBackoff := e.Succeeded && (prevState.FailCount > 0 || prevState.BackoffUntil != nil)
	if wokeBackoff {
		if err := repos.V2.RecordRunSuccess(e.Owner, scope, now); err != nil {
			return err
		}
	}
	// On first enable, persist a durable backfill flag and schedule Maintain
	// immediately; otherwise schedule this branch with fixed-window debounce.
	dueAt := now.Add(domain.IdleDelay)
	if firstEnable {
		if _, err := repos.V2.MarkMigrated(e.Owner, scope, pendingBackfillKey, now); err != nil {
			return err
		}
	}
	minDue, err := repos.V2.ScheduleBranchDue(e.Owner, scope, e.Branch, dueAt)
	if err != nil {
		return err
	}
	if firstEnable {
		return s.enqueueMaintainTx(ctx, tx, e.Owner, scope, prevState.ResetEpoch, now)
	}
	if wokeBackoff {
		gs, err := repos.V2.GetGardenState(e.Owner, scope)
		if err != nil {
			return err
		}
		wakeDue := earlierPtr(minDue, gs.NextDueAt)
		if wakeDue == nil {
			return nil
		}
		return s.scheduleMaintainTx(ctx, tx, e.Owner, scope, prevState.ResetEpoch, *wakeDue)
	}
	if minDue == nil {
		return nil
	}
	if !e.Succeeded && prevState.BackoffUntil != nil && prevState.BackoffUntil.After(now) {
		return s.enqueueMaintainTx(ctx, tx, e.Owner, scope, prevState.ResetEpoch, later(*minDue, *prevState.BackoffUntil))
	}
	if !minDue.After(now) {
		live, err := s.hasLiveWorkAt(ctx, tx, KindMaintain, maintainKey(e.Owner, scope))
		if err != nil || live {
			return err
		}
	}
	return s.enqueueMaintainTx(ctx, tx, e.Owner, scope, prevState.ResetEpoch, *minDue)
}

// onMaintenanceEnded settles the librarian or gardener run e inside its
// RunEnded Tx. Only the run still holding the slot under the current
// reset_epoch commits: a reset clears the slot, so an overtaken run moves no
// cursor.
func (s *Service) onMaintenanceEnded(ctx context.Context, tx store.Tx, e rundomain.RunEnded) error {
	const scope = domain.DefaultScopeID
	repos := s.d.Bind(tx)
	if err := repos.V2.LockScope(e.Owner, scope); err != nil {
		return err
	}
	st, _, err := repos.V2.GetState(e.Owner, scope)
	if err != nil {
		return err
	}
	return s.onMaintenanceEndedLocked(ctx, tx, repos, st, e)
}

func (s *Service) onMaintenanceEndedLocked(ctx context.Context, tx store.Tx, repos Repos, st domain.MemoryState, e rundomain.RunEnded) error {
	const scope = domain.DefaultScopeID
	now := s.d.Clock.Now()
	holder := holdsSlot(st, e.Run)
	var (
		gs       domain.GardenState
		isGarden bool
	)
	if holder {
		var err error
		gs, err = repos.V2.GetGardenState(e.Owner, scope)
		if err != nil {
			return err
		}
		isGarden = gs.ActiveRunID != "" && gs.ActiveRunID == e.Run
	}
	switch {
	case holder && e.Succeeded:
		if isGarden {
			tNow := now.UTC()
			gs.ActiveRunID = ""
			gs.BaselineRunID = e.Run
			gs.LastRunAt = &tNow
			gs.NextDueAt = nil
			gs.Failed = false
			if err := repos.V2.SaveGardenState(e.Owner, scope, gs); err != nil {
				return err
			}
		} else {
			if err := s.commitIncrement(ctx, tx, repos.V2, e, st); err != nil {
				return err
			}
		}
		if err := repos.V2.RecordRunSuccess(e.Owner, scope, now); err != nil {
			return err
		}
	case holder:
		if _, err := repos.V2.RecordRunFailure(e.Owner, scope, now.Add(domain.ComputeBackoff(st.FailCount+1)), now); err != nil {
			return err
		}
		if isGarden {
			retryGarden := now.UTC().Add(domain.GardenUrgentCooldown)
			gs.ActiveRunID = ""
			gs.Failed = true
			gs.NextDueAt = &retryGarden
			if err := repos.V2.SaveGardenState(e.Owner, scope, gs); err != nil {
				return err
			}
		}
	}
	if holder {
		if _, err := repos.V2.ReleaseActiveRun(e.Owner, scope, e.Run, now); err != nil {
			return err
		}
		// Reconcile GardenState inline from the authoritative DB cards inside
		// the same LockScope Tx (stamping post-gardener LastDigest & clearing
		// BaselineRunID immediately after Gardener, or scheduling urgent
		// Garden after oversized/overflow Librarian writes).
		if e.Succeeded {
			reconciledGS, _, err := reconcileGardenIn(ctx, tx, repos.V2, nil, e.Owner, scope, st.ResetEpoch, now, false)
			if err != nil {
				return err
			}
			gs = reconciledGS
		}
		minDue, err := repos.V2.MinDueAt(e.Owner, scope)
		if err != nil {
			return err
		}
		next := earlierPtr(minDue, gs.NextDueAt)
		if !e.Succeeded {
			backoffAt := now.Add(domain.ComputeBackoff(st.FailCount + 1))
			if next != nil {
				t := later(*next, backoffAt)
				next = &t
			}
		}
		if next != nil {
			if err := s.scheduleMaintainTx(ctx, tx, e.Owner, scope, st.ResetEpoch, *next); err != nil {
				return err
			}
		}
	}
	return s.enqueue(ctx, tx, KindCleanup, workdomain.DedupeKey(e.Run), Task{
		Owner: e.Owner, ScopeID: scope, Epoch: st.ResetEpoch, Branch: e.Branch, Run: e.Run,
		Succeeded: holder && e.Succeeded,
	}, now)
}

// commitIncrement advances the slot's source cursor to its target, due again
// at once when the branch has more past it.
func (s *Service) commitIncrement(ctx context.Context, tx store.Tx, v2 V2Repo, e rundomain.RunEnded, st domain.MemoryState) error {
	target := st.Active
	if target.Branch == "" || target.ToSeq <= 0 {
		return nil
	}
	var next *time.Time
	if s.d.Conv != nil {
		v, err := s.d.Conv.Bind(tx, nil).Branches().ReadView(ctx, target.Branch)
		if err != nil && !isGone(err) {
			return err
		}
		if err == nil && v.Head > target.ToSeq {
			now := s.d.Clock.Now()
			next = &now
		}
	}
	_, err := v2.AdvanceCursor(e.Owner, st.ScopeID, target.Branch, target.ToSeq, next, st.ResetEpoch)
	return err
}

// ensureCursorIn starts b's cursor inside tx when it has none: a fork inherits
// its parent's coverage and closed gate up to the fork point, any physical or
// message-path ancestor with a closed cursor closes b, and a sub-agent's branch
// (or any branch with generate_memories off) is never due.
func (s *Service) ensureCursorIn(ctx context.Context, tx store.Tx, repos Repos, o kernel.OwnerID, scope string, b kernel.BranchID) error {
	return s.ensureCursorInWithCache(ctx, tx, repos, o, scope, b, nil)
}

func (s *Service) ensureCursorInWithCache(ctx context.Context, tx store.Tx, repos Repos, o kernel.OwnerID, scope string, b kernel.BranchID, treeCache map[kernel.TreeID]convdomain.TreeMap) error {
	if _, found, err := repos.V2.GetCursor(o, scope, b); err != nil || found {
		return err
	}
	var br convapp.BranchRepo
	if s.d.Conv != nil {
		br = s.d.Conv.Bind(tx, nil).Branches()
	}
	anc, err := collectBranchAncestry(ctx, br, b, treeCache)
	if err != nil {
		return err
	}
	if anc.gone {
		return nil
	}
	if _, err := repos.V2.InitForkCursor(o, scope, b, anc.parent, anc.forkAt); err != nil {
		return err
	}
	if anc.delegate || !s.cfg.GenerateMemories {
		if _, err := repos.V2.MarkCursorClosed(o, scope, b); err != nil {
			return err
		}
		return nil
	}
	cursors, err := repos.V2.GetCursors(o, scope, anc.ancestors)
	if err != nil {
		return err
	}
	for _, cur := range cursors {
		if cur.Closed {
			_, err = repos.V2.MarkCursorClosed(o, scope, b)
			return err
		}
	}
	return nil
}
