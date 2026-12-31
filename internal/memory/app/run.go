package app

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"slices"
	"strings"
	"time"

	agentdomain "github.com/mochyai/mochy/internal/agent/domain"
	convapp "github.com/mochyai/mochy/internal/conversation/app"
	convdomain "github.com/mochyai/mochy/internal/conversation/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/memory/domain"
	loopapp "github.com/mochyai/mochy/internal/run/app/loop"
	rundomain "github.com/mochyai/mochy/internal/run/domain"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/toolrt"
	workdomain "github.com/mochyai/mochy/internal/work/domain"
)

var _ loopapp.EpochContributor = (*Service)(nil)

func isMaintenanceSource(kind, id string) bool {
	return kind == string(agentdomain.RefBuiltin) && id == rundomain.MaintenancePresetID
}

// EpochEnabled reports whether foreground memory injection is active alongside
// the current reset epoch and whether a reset sweep is busy.
func (s *Service) EpochEnabled(ctx context.Context, sn store.Snapshot, req loopapp.EpochScopeReq) (loopapp.EpochScopeState, error) {
	if !s.cfg.UseMemories || isMaintenanceSource(req.SourceKind, req.SourceID) {
		return loopapp.EpochScopeState{}, nil
	}
	readWith := func(v2 V2ReadRepo) (loopapp.EpochScopeState, error) {
		ep, err := v2.GetResetEpoch(req.Owner, domain.DefaultScopeID)
		if err != nil {
			return loopapp.EpochScopeState{}, err
		}
		sw, err := v2.GetResetSweep(req.Owner, domain.DefaultScopeID, s.sweepRootDir())
		if err != nil {
			return loopapp.EpochScopeState{}, err
		}
		if sw.Active {
			return loopapp.EpochScopeState{Enabled: false, ExpectedResetEpoch: ep, ResetBusy: true}, nil
		}
		on, err := v2.SettingsEnabled(ctx, req.Owner)
		if err != nil {
			return loopapp.EpochScopeState{}, err
		}
		stale := false
		if ep > 0 && req.FoldedHasMemory && req.FoldedEpoch.Branch != "" && req.FoldedEpoch.Seq > 0 {
			anchorEp, found, aerr := v2.GetEpochAnchor(req.Owner, domain.DefaultScopeID, req.FoldedEpoch.Branch, req.FoldedEpoch.Seq)
			if aerr != nil {
				return loopapp.EpochScopeState{}, aerr
			}
			if !found || anchorEp != ep {
				stale = true
			}
		}
		if !on {
			return loopapp.EpochScopeState{Enabled: false, StaleFoldedEpoch: stale, ExpectedResetEpoch: ep}, nil
		}
		return loopapp.EpochScopeState{
			Enabled:            true,
			ReadOnly:           !slices.Contains(req.Tools, "Write") && !slices.Contains(req.Tools, "Edit"),
			StaleFoldedEpoch:   stale,
			ExpectedResetEpoch: ep,
		}, nil
	}
	if s.d.BindRead != nil {
		if sn != nil {
			return readWith(s.d.BindRead(sn))
		}
		if s.d.DB != nil {
			var out loopapp.EpochScopeState
			err := s.d.DB.Read(ctx, func(_ context.Context, sn store.Snapshot) error {
				var rerr error
				out, rerr = readWith(s.d.BindRead(sn))
				return rerr
			})
			return out, err
		}
	}
	var out loopapp.EpochScopeState
	err := s.tx.do(ctx, func(r Repos) error {
		var rerr error
		out, rerr = readWith(r.V2)
		return rerr
	})
	return out, err
}

// ContributeEpoch returns the L0 static memory fragment pinned into a newly
// opened ContextEpoch, bracketed by FileTree.ReadForEpoch so a concurrent Reset
// never stamps pre-reset summaries onto the new epoch.
func (s *Service) ContributeEpoch(ctx context.Context, req loopapp.EpochReq) ([]string, error) {
	if !s.cfg.UseMemories || isMaintenanceSource(req.SourceKind, req.SourceID) {
		return nil, nil
	}
	if err := s.EnsureScopeRoot(ctx, req.Owner); err != nil {
		return nil, err
	}
	if !req.GateVerified {
		st, err := s.EpochEnabled(ctx, nil, loopapp.EpochScopeReq{
			Owner:      req.Owner,
			SourceKind: req.SourceKind,
			SourceID:   req.SourceID,
			Tools:      req.Tools,
		})
		if err != nil || !st.Enabled || st.ResetBusy {
			return nil, err
		}
		req.ExpectedResetEpoch = st.ExpectedResetEpoch
	}
	if err := s.d.Tree.EnsureRoot(ctx, req.Owner); err != nil {
		s.d.Log.WarnContext(ctx, "memory: ensure root before epoch read; skipping memory injection", "owner", req.Owner, "err", err)
		return nil, nil
	}
	var recent domain.RecentSessions
	if slices.Contains(req.Tools, toolReadSessionName) {
		var rerr error
		recent, rerr = s.recentUncoveredSessions(ctx, req.Owner, req.Branch)
		if rerr != nil {
			s.d.Log.WarnContext(ctx, "memory: list recent uncovered sessions", "owner", req.Owner, "branch", req.Branch, "err", rerr)
		}
	}
	hasCloudSpace := s.d.Tree.Root().Space == toolrt.PathSpaceCloud
	var frag string
	err := s.d.Tree.ReadForEpoch(ctx, req.Owner, domain.DefaultScopeID, req.ExpectedResetEpoch, func(rCtx context.Context, rd EpochReader) error {
		var ferr error
		frag, ferr = s.buildEpochFragment(rCtx, rd, req.Owner, hasCloudSpace, !req.MemoryReadOnly, req.MemorySections, recent)
		return ferr
	})
	if err != nil {
		return nil, err
	}
	return []string{frag}, nil
}

// AnchorEpochTx runs inside CommitBoundary's CutTx immediately before
// appending a ContextEpochEntry carrying memory fragments. It locks
// memory_state, re-verifies enabled, !sweep.active, and reset_epoch ==
// req.ExpectedResetEpoch, and records the epoch anchor in the same Tx.
func (s *Service) AnchorEpochTx(ctx context.Context, tx store.Tx, req loopapp.EpochAnchorReq) (bool, error) {
	if !s.cfg.UseMemories {
		return false, nil
	}
	v2 := s.d.Bind(tx).V2
	if err := v2.LockScope(req.Owner, domain.DefaultScopeID); err != nil {
		return false, err
	}
	on, err := v2.SettingsEnabled(ctx, req.Owner)
	if err != nil || !on {
		return false, err
	}
	sw, err := v2.GetResetSweep(req.Owner, domain.DefaultScopeID, s.sweepRootDir())
	if err != nil {
		return false, err
	}
	ep, err := v2.GetResetEpoch(req.Owner, domain.DefaultScopeID)
	if err != nil {
		return false, err
	}
	if sw.Active || ep != req.ExpectedResetEpoch {
		return false, nil
	}
	if err := v2.PutEpochAnchor(req.Owner, domain.DefaultScopeID, req.EpochRef.Branch, req.EpochRef.Seq, req.ExpectedResetEpoch); err != nil {
		return false, err
	}
	return true, nil
}

func (s *Service) buildEpochFragment(ctx context.Context, rd EpochReader, o kernel.OwnerID, hasCloudSpace, canWrite bool, pinned []string, recent domain.RecentSessions) (string, error) {
	res, err := rd.ReadMeta(ctx, o, domain.GlobalSummaryRelPath)
	if errors.Is(err, fs.ErrNotExist) {
		res, err = rd.ReadMeta(ctx, o, domain.SummaryFile)
	}
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return "", err
	}
	globalSummary := strings.TrimSpace(string(res.Data))
	sections, listed := s.listAvailableSections(ctx, rd, o)
	guide, opens := domain.ForegroundAccessGuide(s.displayRootForPrompt(), hasCloudSpace, canWrite)
	return domain.AssembleEpochSummary(globalSummary, sections, pinned, guide, opens && listed, recent), nil
}

// listAvailableSections is Sections via rd, and false when they cannot be listed.
func (s *Service) listAvailableSections(ctx context.Context, rd EpochReader, o kernel.OwnerID) ([]domain.SectionInfo, bool) {
	out, err := s.sectionsFromReader(ctx, rd, o)
	if err != nil {
		s.d.Log.WarnContext(ctx, "memory: list sections", "owner", o, "err", err)
		return nil, false
	}
	return out, true
}

// Sections is every section of o's memory with a file under it, by name,
// with its summary when it has one.
func (s *Service) Sections(ctx context.Context, o kernel.OwnerID) ([]domain.SectionInfo, error) {
	return s.sectionsFromReader(ctx, s.d.Tree, o)
}

func (s *Service) sectionsFromReader(ctx context.Context, rd EpochReader, o kernel.OwnerID) ([]domain.SectionInfo, error) {
	listed, err := rd.List(ctx, o)
	if err != nil {
		return nil, err
	}
	seen := map[string]bool{}
	var out []domain.SectionInfo
	for p := range listed {
		if !strings.HasPrefix(p, domain.SectionsPrefix) {
			continue
		}
		sec := domain.SectionOfRelPath(p)
		if sec == "" || seen[sec] {
			continue
		}
		seen[sec] = true
		info := domain.SectionInfo{Name: sec}
		summaryPath := domain.SummaryRelPathOfSection(sec)
		if _, has := listed[summaryPath]; has {
			res, rerr := rd.ReadMeta(ctx, o, summaryPath)
			if rerr != nil && !errors.Is(rerr, fs.ErrNotExist) {
				return nil, fmt.Errorf("read summary of section %q: %w", sec, rerr)
			}
			info.Summary = strings.TrimSpace(string(res.Data))
			info.Description = domain.SectionDescription(info.Summary, "")
		}
		out = append(out, info)
	}
	slices.SortFunc(out, func(a, b domain.SectionInfo) int { return strings.Compare(a.Name, b.Name) })
	return out, nil
}

// holdsSlot reports whether run holds st's slot.
func holdsSlot(st domain.MemoryState, run kernel.RunID) bool {
	return run != "" && st.ActiveRunID == run
}

// legacyClosed is the previous release's disabled-session gate: a session it
// marked disabled stays out of automatic extraction.
func legacyClosed(th Thread) bool { return th.Mode == ModeDisabled }

// OnRunEnded reacts strictly inside tx (ZERO file I/O, ZERO nested transactions):
//   - Maintenance runs (trusted built-in preset source): verify reset_epoch,
//     commit cursor progress, clear active_run_id, reschedule next work, and
//     queue ephemeral maintenance branch cleanup.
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
	return s.onMaintenanceEndedLocked(ctx, tx, repos, st, e, domain.MaintenanceLedger{})
}

func (s *Service) onForegroundEnded(ctx context.Context, tx store.Tx, e rundomain.RunEnded) error {
	if e.Kind == rundomain.KindDelegated {
		return nil
	}
	const scope = domain.DefaultScopeID
	repos := s.d.Bind(tx)
	st, _, err := repos.Settings.Get(ctx, e.Owner)
	if err != nil {
		return err
	}
	now := s.d.Clock.Now()
	if !st.Enabled() {
		return nil
	}
	if err := repos.V2.LockScope(e.Owner, scope); err != nil {
		return err
	}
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
		gs, err := repos.V2.GetGardenState(e.Owner, scope, prevState.ResetEpoch)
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

// onMaintenanceEnded settles the librarian run e inside its RunEnded Tx. Only
// the run still holding the slot under the current reset_epoch commits: a
// reset clears the slot, so an overtaken run moves no cursor. The hidden
// branch's committed tool ledger is read before LockScope to preserve lock
// ordering and verify actual completion before advancing cursors or adopting
// manual edits.
func (s *Service) onMaintenanceEnded(ctx context.Context, tx store.Tx, e rundomain.RunEnded) error {
	const scope = domain.DefaultScopeID
	var ledger domain.MaintenanceLedger
	if e.Succeeded {
		var err error
		ledger, err = s.readMaintenanceLedgerTx(ctx, tx, e.Owner, e.Branch)
		if err != nil {
			return err
		}
	}
	repos := s.d.Bind(tx)
	if err := repos.V2.LockScope(e.Owner, scope); err != nil {
		return err
	}
	st, _, err := repos.V2.GetState(e.Owner, scope)
	if err != nil {
		return err
	}
	return s.onMaintenanceEndedLocked(ctx, tx, repos, st, e, ledger)
}

func (s *Service) onMaintenanceEndedLocked(ctx context.Context, tx store.Tx, repos Repos, st domain.MemoryState, e rundomain.RunEnded, ledger domain.MaintenanceLedger) error {
	const scope = domain.DefaultScopeID
	now := s.d.Clock.Now()
	holder := holdsSlot(st, e.Run)
	var (
		gs       domain.GardenState
		isGarden bool
	)
	if holder {
		var err error
		gs, err = repos.V2.GetGardenState(e.Owner, scope, st.ResetEpoch)
		if err != nil {
			return err
		}
		isGarden = gs.ActiveRunID != "" && gs.ActiveRunID == e.Run
		if e.Succeeded {
			var targetFromSeq kernel.Seq
			if !isGarden && st.Active.Branch != "" && st.Active.ToSeq > 0 {
				cur, _, cerr := repos.V2.GetCursor(e.Owner, scope, st.Active.Branch)
				if cerr != nil {
					return cerr
				}
				targetFromSeq = max(cur.BranchUpToSeq+1, 2)
			}
			if ok, reason := s.verifyMaintenanceLedger(st, e.Run, isGarden, targetFromSeq, st.Active.ToSeq, ledger); !ok {
				s.d.Log.WarnContext(ctx, "memory: maintenance run incomplete; withholding settlement",
					"owner", e.Owner, "run", e.Run, "garden", isGarden, "reason", reason)
				e.Succeeded = false
			}
		}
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
			if err := repos.V2.SaveGardenState(e.Owner, scope, st.ResetEpoch, gs, now.UTC()); err != nil {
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
			if err := repos.V2.SaveGardenState(e.Owner, scope, st.ResetEpoch, gs, now.UTC()); err != nil {
				return err
			}
		} else if s.isDrainFrozen() && len(st.PendingPublish) > 0 {
			if err := clearPendingInTx(ctx, repos, e.Owner, scope, st, gs, st.PendingPublish, "recovery run failed during drain-freeze", now.UTC(), s.d.Log); err != nil {
				return err
			}
			st.PendingPublish = nil
			st.HandedEdits = nil
			gs.ActiveRunID = ""
		}
	}
	if holder {
		if _, err := repos.V2.ReleaseActiveRun(e.Owner, scope, e.Run, now); err != nil {
			return err
		}
		if e.Succeeded && !isGarden {
			if err := adoptHandedEditsIn(repos.V2, e.Owner, scope, st); err != nil {
				return err
			}
		}
		if err := s.scheduleRefreshTx(ctx, tx, e.Owner, scope, st.ResetEpoch, now); err != nil {
			return err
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
			} else if hasPendingManualEdits(st, e.Run) {
				next = &backoffAt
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
		Succeeded: holder && e.Succeeded, RefreshScheduled: holder,
	}, now)
}

func hasPendingManualEdits(st domain.MemoryState, run kernel.RunID) bool {
	for _, h := range st.HandedEdits {
		if h.RunID == run {
			return true
		}
	}
	return false
}

// adoptHandedEditsIn advances the stored summary token and baseline for each
// manual edit handed to the succeeded holder run inside RunEnded's Tx (zero
// file I/O) and records an Adopted marker until KindRefresh publishes the
// replacement card-only render.
func adoptHandedEditsIn(v2 V2Repo, o kernel.OwnerID, scope string, st domain.MemoryState) error {
	if len(st.HandedEdits) == 0 {
		return nil
	}
	tokens := maps.Clone(st.LastTokens)
	if tokens == nil {
		tokens = map[string]string{}
	}
	summaries := maps.Clone(st.LastGeneratedSummaries)
	if summaries == nil {
		summaries = map[string]string{}
	}
	nextHanded := make(map[string]domain.HandedEdit, len(st.HandedEdits))
	nextPending := maps.Clone(st.PendingPublish)
	changed := false
	for _, p := range slices.Sorted(maps.Keys(st.HandedEdits)) {
		h := st.HandedEdits[p]
		if h.RunID == st.ActiveRunID {
			if h.LegacyIncomplete() {
				if adoptedTok := h.EffectiveAdoptedToken(); adoptedTok != "" && adoptedTok == tokens[p] {
					nextHanded[p] = domain.HandedEdit{
						BaseToken:     adoptedTok,
						ObservedToken: adoptedTok,
						Adopted:       true,
						AdoptedToken:  adoptedTok,
					}
				}
				continue
			}
			if tokens[p] == h.BaseToken {
				tokens[p] = h.ObservedToken
				summaries[p] = h.ObservedText
				nextHanded[p] = domain.HandedEdit{
					BaseToken:     h.ObservedToken,
					ObservedToken: h.ObservedToken,
					Adopted:       true,
					AdoptedToken:  h.ObservedToken,
				}
				if _, hasPend := nextPending[p]; hasPend {
					delete(nextPending, p)
					if err := v2.DeleteSummaryPublishMeta(o, scope, p); err != nil {
						return err
					}
				}
				changed = true
			}
			continue
		}
		if h.RunID == "" && h.EffectiveAdoptedToken() != "" {
			nextHanded[p] = h
		}
	}
	if !changed {
		return nil
	}
	return v2.SaveSummaryState(o, scope, st.ResetEpoch, domain.SummaryStatePatch{
		Tokens:    tokens,
		Summaries: summaries,
		Pending:   nextPending,
		Handed:    nextHanded,
	})
}

// commitIncrement advances the slot's source cursor to its target, due again
// at once when the branch has more past it. A summary-only pass has no source.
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
// its parent's coverage up to the fork point, a branch whose physical parent
// chain or message path the previous release marked disabled anywhere starts
// closed, and a sub-agent's branch, or any branch with generate_memories off,
// is never due.
func (s *Service) ensureCursorIn(ctx context.Context, tx store.Tx, repos Repos, o kernel.OwnerID, scope string, b kernel.BranchID) error {
	return s.ensureCursorInWithCache(ctx, tx, repos, o, scope, b, nil)
}

func (s *Service) ensureCursorInWithCache(ctx context.Context, tx store.Tx, repos Repos, o kernel.OwnerID, scope string, b kernel.BranchID, treeCache map[kernel.TreeID]convdomain.TreeMap) error {
	cur, found, err := repos.V2.GetCursor(o, scope, b)
	if err != nil {
		return err
	}
	if found && cur.Closed {
		return nil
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
	if !found {
		if _, err := repos.V2.InitForkCursor(o, scope, b, anc.parent, anc.forkAt); err != nil {
			return err
		}
		if anc.delegate || !s.cfg.GenerateMemories {
			if _, err := repos.V2.MarkCursorClosed(o, scope, b); err != nil {
				return err
			}
			return nil
		}
	}
	if anc.delegate {
		_, err = repos.V2.MarkCursorClosed(o, scope, b)
		return err
	}
	for _, brID := range anc.ancestors {
		th, ok, err := repos.Threads.Get(o, brID)
		if err != nil {
			return err
		}
		if ok && legacyClosed(th) {
			_, err = repos.V2.MarkCursorClosed(o, scope, b)
			return err
		}
	}
	return nil
}
