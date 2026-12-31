package app

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io/fs"
	"slices"
	"strings"
	"time"

	agentapp "github.com/mochyai/mochy/internal/agent/app"
	agentdomain "github.com/mochyai/mochy/internal/agent/domain"
	convdomain "github.com/mochyai/mochy/internal/conversation/domain"
	execapp "github.com/mochyai/mochy/internal/execution/app"
	execdomain "github.com/mochyai/mochy/internal/execution/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/memory/domain"
	"github.com/mochyai/mochy/internal/msg"
	"github.com/mochyai/mochy/internal/msg/wire"
	runapp "github.com/mochyai/mochy/internal/run/app"
	rundomain "github.com/mochyai/mochy/internal/run/domain"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/tool"
	toolsapp "github.com/mochyai/mochy/internal/tools/app"
	workapp "github.com/mochyai/mochy/internal/work/app"
	workdomain "github.com/mochyai/mochy/internal/work/domain"
)

var (
	succeededOutcome = workdomain.Outcome{Kind: workdomain.OutcomeSucceeded}
	invalidOutcome   = workdomain.Outcome{Kind: workdomain.OutcomeFailed, Class: "invalid"}
)

// failed logs err and fails the work attempt with it, retryably unless the
// store rejected it.
func (s *Service) failed(ctx context.Context, err error) workdomain.Outcome {
	s.d.Log.WarnContext(ctx, "memory: work attempt failed", "err", err)
	return workapp.Fail(err, nil)
}

var errSlotContended = errors.New("memory: maintenance slot or target changed before commit")

// Maintain is the single-owner background maintenance work handler
// (KindMaintain). memory_state.active_run_id enforces real concurrency = 1.
func (s *Service) Maintain(ctx context.Context, in workapp.AttemptInput) workdomain.Outcome {
	t, err := ParseTask(in.Payload)
	if err != nil {
		return invalidOutcome
	}
	if err := s.EnsureScopeRoot(ctx, t.Owner); err != nil {
		return s.failed(ctx, err)
	}
	var (
		enabled    bool
		chosen     string
		st         domain.MemoryState
		anchoredGS domain.GardenState
	)
	if err := s.tx.do(ctx, func(r Repos) error {
		enabled, chosen, st = false, "", domain.MemoryState{}
		set, _, err := r.Settings.Get(ctx, t.Owner)
		if err != nil {
			return err
		}
		enabled, chosen = set.Enabled(), set.Model()
		st, _, err = r.V2.GetState(t.Owner, t.ScopeID)
		return err
	}); err != nil {
		return s.failed(ctx, err)
	}
	if s.d.BindRead != nil {
		if err := s.d.DB.Read(ctx, func(_ context.Context, sn store.Snapshot) error {
			var gerr error
			anchoredGS, gerr = s.d.BindRead(sn).GetGardenState(t.Owner, t.ScopeID, st.ResetEpoch)
			return gerr
		}); err != nil {
			return s.failed(ctx, err)
		}
	}
	if !enabled {
		if s.isDrainFrozen() && len(st.PendingPublish) > 0 {
			if err := s.clearPendingForDrainFreeze(ctx, t.Owner, t.ScopeID, st.ResetEpoch, st.PendingPublish, "memory disabled during drain-freeze"); err != nil && !errors.Is(err, domain.ErrEpochMismatch) {
				return s.failed(ctx, err)
			}
		}
		return succeededOutcome
	}
	if err := s.d.Tree.EnsureRoot(ctx, t.Owner); err != nil {
		return s.failed(ctx, err)
	}
	if _, err := s.ResumeActiveSweep(ctx, t.Owner); err != nil {
		return s.failed(ctx, err)
	}
	now := s.d.Clock.Now()
	if st.ActiveRunID != "" {
		alive, err := s.runAlive(ctx, st)
		if err != nil {
			return s.failed(ctx, err)
		}
		if alive {
			return succeededOutcome
		}
		// The holder ended without its RunEnded reaching memory: free the slot,
		// clear any matching gardener active_run_id, enqueue a summary refresh
		// in the same Tx, and keep its cursor intact.
		staleRun := st.ActiveRunID
		var (
			nextSt   domain.MemoryState
			nextGS   domain.GardenState
			released bool
		)
		if err := s.d.DB.InTx(ctx, func(ctx context.Context, tx store.Tx) error {
			nextSt, nextGS, released = domain.MemoryState{}, domain.GardenState{}, false
			r := s.d.Bind(tx)
			if err := r.V2.LockScope(t.Owner, t.ScopeID); err != nil {
				return err
			}
			var err error
			curSt, _, err := r.V2.GetState(t.Owner, t.ScopeID)
			if err != nil {
				return err
			}
			released, err = r.V2.ReleaseActiveRun(t.Owner, t.ScopeID, staleRun, now)
			if err != nil || !released {
				return err
			}
			// Record bounded exponential failure backoff when a librarian run
			// disappears without RunEnded reaching memory so repeated crashes
			// cannot spin in a zero-delay retry loop.
			if _, err := r.V2.RecordRunFailure(t.Owner, t.ScopeID, now.Add(domain.ComputeBackoff(curSt.FailCount+1)), now); err != nil {
				return err
			}
			nextGS, err = r.V2.GetGardenState(t.Owner, t.ScopeID, curSt.ResetEpoch)
			if err != nil {
				return err
			}
			if nextGS.ActiveRunID == staleRun {
				nextGS.ActiveRunID = ""
				if err := r.V2.SaveGardenState(t.Owner, t.ScopeID, curSt.ResetEpoch, nextGS, now.UTC()); err != nil {
					return err
				}
			}
			nextSt, _, err = r.V2.GetState(t.Owner, t.ScopeID)
			if err != nil {
				return err
			}
			return s.scheduleRefreshTx(ctx, tx, t.Owner, t.ScopeID, nextSt.ResetEpoch, now)
		}); err != nil {
			return s.failed(ctx, err)
		}
		if released {
			st = nextSt
			anchoredGS = nextGS
		}
	}
	// Respect failure backoff, probing at least once per ProbePeriod.
	if st.BackoffUntil != nil && now.Before(*st.BackoffUntil) {
		return s.retryAt(ctx, t, st.ResetEpoch, earlier(*st.BackoffUntil, now.Add(domain.ProbePeriod)))
	}
	// The owner's foreground conversation goes first.
	busy, err := s.foregroundBusy(ctx, t.Owner)
	if err != nil {
		return s.failed(ctx, err)
	}
	if busy {
		return s.retryAt(ctx, t, st.ResetEpoch, now.Add(domain.ForegroundYield))
	}

	if err := s.settleGlobalDir(ctx, t.Owner, t.ScopeID, st.ResetEpoch); errors.Is(err, domain.ErrEpochMismatch) {
		return succeededOutcome
	} else if err != nil {
		return s.failed(ctx, err)
	}
	if err := s.ensureLegacyMigrated(ctx, t.Owner, t.ScopeID, st.ResetEpoch); errors.Is(err, domain.ErrEpochMismatch) {
		return succeededOutcome
	} else if err != nil {
		return s.failed(ctx, err)
	}
	if err := s.runPendingBackfill(ctx, t.Owner, t.ScopeID, st.ResetEpoch, now); errors.Is(err, domain.ErrEpochMismatch) {
		return succeededOutcome
	} else if err != nil {
		return s.failed(ctx, err)
	}
	listed, err := s.d.Tree.List(ctx, t.Owner)
	if err != nil {
		return s.failed(ctx, err)
	}
	explicitDiffs, handed, candidates, err := s.absorbManualEditsWithListed(ctx, t.Owner, t.ScopeID, st.ResetEpoch, listed)
	if errors.Is(err, domain.ErrEpochMismatch) {
		return succeededOutcome
	}
	if err != nil {
		return s.failed(ctx, err)
	}

	fixedModel, err := s.fixedMaintenanceModel(ctx, t.Owner, chosen)
	if err != nil {
		return s.failed(ctx, err)
	}
	var (
		fallbackLoaded bool
		fallbackModel  string
	)
	loadFallback := func() (string, error) {
		if fallbackLoaded {
			return fallbackModel, nil
		}
		var ferr error
		fallbackModel, ferr = s.defaultAgentModel(ctx, t.Owner)
		if ferr != nil {
			return "", ferr
		}
		fallbackLoaded = true
		return fallbackModel, nil
	}
	waiting := false
	frozen := s.isDrainFrozen()
	// Priority 1 (explicit manual summary edits) always precedes Gardener so
	// unhanded user edits are absorbed first. When no manual edits are pending,
	// Priority 2 gives a due Gardener pass anti-starvation priority over
	// incremental cursors. Under drain-freeze, only pending_publish recovery
	// dispatches; new ordinary garden and cursor runs are skipped.
	if !frozen && len(explicitDiffs) == 0 && s.d.Admission != nil {
		gardenPlan, err := s.planGardenPass(ctx, t.Owner, t.ScopeID, st.ResetEpoch, anchoredGS, listed, now)
		if errors.Is(err, domain.ErrEpochMismatch) {
			return succeededOutcome
		}
		if err != nil {
			return s.failed(ctx, err)
		}
		if gardenPlan.due {
			m, err := s.resolveModelForManualEdit(ctx, t.Owner, fixedModel, loadFallback)
			if err != nil {
				return s.failed(ctx, err)
			}
			if m == "" {
				waiting = true
			} else {
				prompt := domain.BuildGardenUserPrompt(gardenPlan.obs)
				if err := s.dispatchGarden(ctx, in.Lease, t.Owner, t.ScopeID, st.ResetEpoch, m, prompt); err != nil {
					if errors.Is(err, domain.ErrEpochMismatch) {
						return succeededOutcome
					}
					return s.failed(ctx, err)
				}
				return succeededOutcome
			}
		}
	}

	oldestFirst := domain.PickBatchOrder(s.batchSeq.Add(1))
	var due []domain.Cursor
	if !frozen {
		if err := s.tx.do(ctx, func(r Repos) (err error) {
			due, err = r.V2.ListDueCursors(t.Owner, t.ScopeID, now, oldestFirst, 8)
			return err
		}); err != nil {
			return s.failed(ctx, err)
		}
	}
	var (
		plan  *pullPlan
		model string
	)
	treeCache := map[kernel.TreeID]convdomain.TreeMap{}
	for _, c := range due {
		eligible := true
		accessible := true
		if s.d.BindRead != nil || s.d.Sessions != nil {
			if err := s.d.DB.Read(ctx, func(rCtx context.Context, sn store.Snapshot) error {
				if s.d.BindRead != nil {
					var berr error
					eligible, berr = s.branchEligibleRead(rCtx, sn, s.d.BindRead(sn), t.Owner, c.BranchID, treeCache)
					if berr != nil || !eligible {
						return berr
					}
				}
				if s.d.Sessions != nil {
					canRead, aerr := s.d.Sessions.NewBranchAccessIn(sn, "")
					if aerr != nil {
						return aerr
					}
					accessible, aerr = canRead(c.BranchID)
					return aerr
				}
				return nil
			}); err != nil {
				return s.failed(ctx, err)
			}
		}
		if !eligible {
			if err := s.tx.do(ctx, func(r Repos) error {
				_, err := r.V2.MarkCursorClosed(t.Owner, t.ScopeID, c.BranchID)
				return err
			}); err != nil {
				return s.failed(ctx, err)
			}
			continue
		}
		if !accessible {
			// Isolated branch is unreadable by personal-boundary maintenance:
			// leave it open without advancing BranchUpToSeq, clearing due_at
			// so it neither dispatches a doomed run nor starves other branches.
			if err := s.d.DB.InTx(ctx, func(ctx context.Context, tx store.Tx) error {
				r := s.d.Bind(tx)
				if err := r.V2.LockScope(t.Owner, t.ScopeID); err != nil {
					return err
				}
				_, err := r.V2.AdvanceCursor(t.Owner, t.ScopeID, c.BranchID, c.BranchUpToSeq, nil, st.ResetEpoch)
				return err
			}); err != nil && !errors.Is(err, domain.ErrEpochMismatch) {
				return s.failed(ctx, err)
			}
			continue
		}
		p, alive, err := s.planPullRange(ctx, t.Owner, c)
		if err != nil {
			return s.failed(ctx, err)
		}
		if !alive {
			if err := s.tx.do(ctx, func(r Repos) error {
				_, err := r.V2.MarkCursorClosed(t.Owner, t.ScopeID, c.BranchID)
				return err
			}); err != nil {
				return s.failed(ctx, err)
			}
			continue
		}
		if p.ToSeq <= c.BranchUpToSeq || !p.HasItems {
			// Nothing new past the cursor or nothing in it to read: settle it
			// without extraction. Inside the commit transaction, re-check the
			// live branch head via lock-free ReadView so a concurrent message
			// appended after the read snapshot keeps the branch due without
			// inverting the conv_branches -> memory_state lock order on
			// PostgreSQL.
			settleTo := p.ToSeq
			if err := s.d.DB.InTx(ctx, func(ctx context.Context, tx store.Tx) error {
				r := s.d.Bind(tx)
				if err := r.V2.LockScope(t.Owner, t.ScopeID); err != nil {
					return err
				}
				var nextDue *time.Time
				if settleTo > c.BranchUpToSeq && settleTo < p.Head {
					nextDue = &now
				} else if s.d.Conv != nil {
					v, err := s.d.Conv.Bind(tx, nil).Branches().ReadView(ctx, c.BranchID)
					if err != nil && !isGone(err) {
						return err
					}
					if err == nil && v.Head > max(settleTo, c.BranchUpToSeq) {
						nextDue = &now
					}
				}
				_, err := r.V2.AdvanceCursor(t.Owner, t.ScopeID, c.BranchID, settleTo, nextDue, st.ResetEpoch)
				return err
			}); err != nil && !errors.Is(err, domain.ErrEpochMismatch) {
				return s.failed(ctx, err)
			}
			continue
		}
		m, err := s.resolveModelForBranch(ctx, t.Owner, fixedModel, p.LastModel, loadFallback)
		if err != nil {
			return s.failed(ctx, err)
		}
		if m == "" {
			// No text model available for this branch yet: keep it due.
			waiting = true
			continue
		}
		plan = &p
		model = m
		break
	}
	if frozen && len(candidates) == 0 {
		// Under drain-freeze without any pending_publish conflict remaining,
		// do not dispatch ordinary manual-edit or cursor maintenance runs.
		return succeededOutcome
	}
	if plan == nil && len(explicitDiffs) > 0 {
		m, err := s.resolveModelForManualEdit(ctx, t.Owner, fixedModel, loadFallback)
		if err != nil {
			return s.failed(ctx, err)
		}
		if m == "" {
			if frozen && len(candidates) > 0 {
				if cerr := s.clearPendingForDrainFreeze(ctx, t.Owner, t.ScopeID, st.ResetEpoch, pendingMapOf(candidates), "no text model available during drain-freeze"); cerr != nil && !errors.Is(cerr, domain.ErrEpochMismatch) {
					return s.failed(ctx, cerr)
				}
				return succeededOutcome
			}
			waiting = true
		} else {
			model = m
		}
	}
	if (plan == nil && len(explicitDiffs) == 0) || model == "" {
		return s.rescheduleRest(ctx, t, st.ResetEpoch, waiting)
	}
	prompt := buildMaintenancePrompt(plan, explicitDiffs)
	if err := s.dispatchLibrarian(ctx, in.Lease, t.Owner, t.ScopeID, st.ResetEpoch, model, plan, handed, candidates, prompt); err != nil {
		if errors.Is(err, domain.ErrEpochMismatch) {
			return succeededOutcome
		}
		if frozen && len(candidates) > 0 {
			if cerr := s.clearPendingForDrainFreeze(ctx, t.Owner, t.ScopeID, st.ResetEpoch, pendingMapOf(candidates), "recovery dispatch failed during drain-freeze"); cerr != nil && !errors.Is(cerr, domain.ErrEpochMismatch) {
				return s.failed(ctx, cerr)
			}
			return succeededOutcome
		}
		return s.failed(ctx, err)
	}
	return succeededOutcome
}

// retryAt sets the owner's maintain item to at under LockScope and reset_epoch
// fencing so a concurrent Reset or Wake cannot be overwritten.
func (s *Service) retryAt(ctx context.Context, t Task, epoch int64, at time.Time) workdomain.Outcome {
	if err := s.inEpoch(ctx, t.Owner, t.ScopeID, epoch, func(ctx context.Context, tx store.Tx, _ Repos, _ domain.MemoryState) error {
		return s.scheduleMaintainTx(ctx, tx, t.Owner, t.ScopeID, epoch, at)
	}); err != nil {
		return s.failed(ctx, err)
	}
	return succeededOutcome
}

// rescheduleRest sets the maintain item to the next due cursor or gardener
// pass, if any; while a due pass waits for a model, no sooner than a probe
// period from now. Holds LockScope and checks ResetEpoch so a concurrent
// foreground schedule cannot be pushed later under PostgreSQL READ COMMITTED.
func (s *Service) rescheduleRest(ctx context.Context, t Task, epoch int64, waiting bool) workdomain.Outcome {
	if err := s.d.DB.InTx(ctx, func(ctx context.Context, tx store.Tx) error {
		v2 := s.d.Bind(tx).V2
		if err := v2.LockScope(t.Owner, t.ScopeID); err != nil {
			return err
		}
		st, _, err := v2.GetState(t.Owner, t.ScopeID)
		if err != nil || st.ResetEpoch != epoch {
			return err
		}
		next, err := nextMaintainDueIn(v2, t.Owner, t.ScopeID, epoch)
		if err != nil || next == nil {
			return err
		}
		now := s.d.Clock.Now()
		at := *next
		if waiting {
			// Retried after a probe period, not in a hot loop.
			at = later(at, now.Add(domain.ProbePeriod))
		}
		if st.BackoffUntil != nil && st.BackoffUntil.After(now) {
			at = later(at, *st.BackoffUntil)
		}
		return s.scheduleMaintainTx(ctx, tx, t.Owner, t.ScopeID, epoch, at)
	}); err != nil {
		return s.failed(ctx, err)
	}
	return succeededOutcome
}

// fixedMaintenanceModel returns the explicit model chosen by the owner or
// configured as the deployment memory default, if text-capable.
func (s *Service) fixedMaintenanceModel(ctx context.Context, o kernel.OwnerID, owners string) (string, error) {
	if owners != "" {
		ok, err := s.isTextToolModel(ctx, o, owners)
		if err != nil || ok {
			return owners, err
		}
	}
	return s.DefaultModel(ctx, o)
}

// resolveModelForBranch resolves the model for a branch maintenance pass:
// fixed model (owner choice / deployment memory default) -> branch's own
// LastModel -> deployment default agent model.
func (s *Service) resolveModelForBranch(ctx context.Context, o kernel.OwnerID, fixedModel, branchLastModel string, loadFallback func() (string, error)) (string, error) {
	if fixedModel != "" {
		return fixedModel, nil
	}
	if branchLastModel != "" {
		ok, err := s.isTextToolModel(ctx, o, branchLastModel)
		if err != nil {
			return "", err
		}
		if ok {
			return branchLastModel, nil
		}
	}
	return loadFallback()
}

// resolveModelForManualEdit resolves the model for a manual-edit-only pass
// (no branch attached): fixed model -> latest active visible branch's text
// model -> deployment default agent model.
func (s *Service) resolveModelForManualEdit(ctx context.Context, o kernel.OwnerID, fixedModel string, loadFallback func() (string, error)) (string, error) {
	if fixedModel != "" {
		return fixedModel, nil
	}
	if s.d.Sessions != nil {
		models, err := s.d.Sessions.RecentVisibleModels(ctx, o, 16)
		if err != nil {
			return "", err
		}
		for _, m := range models {
			ok, err := s.isTextToolModel(ctx, o, m)
			if err != nil {
				return "", err
			}
			if ok {
				return m, nil
			}
		}
	}
	return loadFallback()
}

// runAlive reports whether st.ActiveRunID has not ended. Any store error other
// than ErrRunNotFound is returned so a passing outage never frees a live run's
// slot.
func (s *Service) runAlive(ctx context.Context, st domain.MemoryState) (bool, error) {
	if s.d.Runs == nil {
		return false, nil
	}
	rec, err := s.d.Runs.Get(ctx, st.ActiveRunID)
	if err == nil {
		return !rec.Ended(), nil
	}
	if errors.Is(err, rundomain.ErrRunNotFound) {
		return false, nil
	}
	return false, err
}

// foregroundBusy reports whether one of the owner's own runs is going.
func (s *Service) foregroundBusy(ctx context.Context, o kernel.OwnerID) (bool, error) {
	if s.d.Runs == nil {
		return false, nil
	}
	rs, err := s.d.Runs.ListActive(ctx, o)
	if err != nil {
		return false, err
	}
	return slices.ContainsFunc(rs, func(r rundomain.Record) bool {
		return !runapp.RecordProps(ctx, s.d.Log, r).Hidden
	}), nil
}

func earlier(a, b time.Time) time.Time {
	if b.Before(a) {
		return b
	}
	return a
}

func later(a, b time.Time) time.Time {
	if b.After(a) {
		return b
	}
	return a
}

// isGone reports a source branch or tree that no longer exists for reading.
func isGone(err error) bool {
	return errors.Is(err, convdomain.ErrBranchDeleted) || errors.Is(err, convdomain.ErrBranchNotFound) ||
		errors.Is(err, convdomain.ErrTreeNotFound)
}

type pullPlan struct {
	branch kernel.BranchID
	runapp.RangeProbe
}

// planPullRange inspects the next unprocessed physical sequence window of c
// (at most domain.MaxMaintainSeqSpan entries) via run/app.SessionReads.ProbeRange
// without serializing conversation transcripts into the maintenance prompt.
func (s *Service) planPullRange(ctx context.Context, o kernel.OwnerID, c domain.Cursor) (pullPlan, bool, error) {
	if s.d.Sessions == nil {
		return pullPlan{}, false, errors.New("memory: SessionReads dependency is required for pull-mode maintenance")
	}
	from := max(c.BranchUpToSeq+1, 2)
	capTo := from + domain.MaxMaintainSeqSpan - 1
	probe, err := s.d.Sessions.ProbeRange(ctx, o, c.BranchID, from, capTo)
	if isGone(err) {
		return pullPlan{}, false, nil
	}
	if err != nil {
		return pullPlan{}, false, err
	}
	return pullPlan{branch: c.BranchID, RangeProbe: probe}, true, nil
}

func buildMaintenancePrompt(p *pullPlan, explicitDiffs []string) string {
	var b strings.Builder
	b.WriteString("Perform incremental memory maintenance.\n\n")
	if len(explicitDiffs) > 0 {
		b.WriteString("## Explicit Manual Summary Edits\n")
		for _, d := range explicitDiffs {
			b.WriteString(d)
			b.WriteString("\n\n")
		}
	}
	if p == nil {
		b.WriteString("No new conversation range in this pass.\n")
		return b.String()
	}
	fmt.Fprintf(&b, "## New Conversation Range\nsource: {tree_id: %s, session_id: %s, from_seq: %d, to_seq: %d}\n\n"+
		"Pull with ReadSession(session_id: %q, from_seq: %d, to_seq: %d, includeContext: true).\n",
		p.Tree, p.branch, p.FromSeq, p.ToSeq, p.branch, p.FromSeq, p.ToSeq)
	return b.String()
}

type hiddenDispatchSpec struct {
	keyPrefix      string
	presetID       string
	instr          string
	tools          []string
	prompt         string
	target         domain.ActiveTarget
	handed         map[string]domain.HandedEdit
	checkBarrier   func(context.Context, EpochReader) error
	checkTx        func(Repos, domain.MemoryState, time.Time) error
	afterAcquireTx func(Repos, kernel.RunID, time.Time) error
}

// dispatchLibrarian prepares the hidden incremental librarian run and commits
// admission + slot acquisition atomically inside one fenced transaction.
func (s *Service) dispatchLibrarian(ctx context.Context, lease kernel.LeaseRef, o kernel.OwnerID, scopeID string, epoch int64, model string, p *pullPlan, handed map[string]domain.HandedEdit, candidates map[string]handedCandidate, prompt string) error {
	var target domain.ActiveTarget
	if p != nil {
		target = domain.ActiveTarget{Branch: p.branch, ToSeq: p.ToSeq}
	}
	return s.dispatchHiddenRun(ctx, lease, o, scopeID, epoch, model, hiddenDispatchSpec{
		keyPrefix: "memory-maintain",
		presetID:  rundomain.MaintenancePresetID,
		instr:     domain.LibrarianSystemPrompt(s.displayRootForPrompt()),
		tools:     []string{toolsapp.GroupFS, tool.GroupSessions},
		prompt:    prompt,
		target:    target,
		handed:    handed,
		checkBarrier: func(bCtx context.Context, rd EpochReader) error {
			for rel, c := range candidates {
				res, err := rd.ReadMeta(bCtx, o, rel)
				exists := err == nil
				if err != nil && !errors.Is(err, fs.ErrNotExist) {
					return err
				}
				if exists != c.exists || res.Token != c.curTok || res.NodeID != c.curNodeID {
					return errSlotContended
				}
			}
			return nil
		},
		checkTx: func(r Repos, st domain.MemoryState, _ time.Time) error {
			if p != nil {
				cur, ok, err := r.V2.GetCursor(o, scopeID, p.branch)
				if err != nil {
					return err
				}
				if !ok || cur.Closed || cur.BranchUpToSeq >= p.ToSeq {
					return errSlotContended
				}
			}
			for rel, h := range handed {
				if st.LastTokens[rel] != h.BaseToken {
					return errSlotContended
				}
			}
			for rel, c := range candidates {
				if cur, ok := st.PendingPublish[rel]; !ok || cur != c.pending {
					return errSlotContended
				}
			}
			return nil
		},
		afterAcquireTx: func(r Repos, _ kernel.RunID, _ time.Time) error {
			for rel, c := range candidates {
				meta, found, err := r.V2.GetSummaryPublishMeta(o, scopeID, rel)
				if err != nil {
					return err
				}
				if !found {
					meta = domain.SummaryPublishMeta{
						Owner:       o,
						ScopeID:     scopeID,
						RelPath:     rel,
						ResetEpoch:  c.pending.ResetEpoch,
						TargetToken: c.pending.TargetToken,
					}
				}
				meta.CandidateTargetText = c.pending.TargetText
				if err := r.V2.UpsertSummaryPublishMeta(meta); err != nil {
					return err
				}
			}
			return nil
		},
	})
}

// dispatchGarden prepares a hidden global gardener run (fs tools only, using
// MaintenancePresetID for N-1 rolling-deploy compatibility) and re-verifies
// GardenState due-ness atomically under LockScope before admitting and recording
// gs.ActiveRunID.
func (s *Service) dispatchGarden(ctx context.Context, lease kernel.LeaseRef, o kernel.OwnerID, scopeID string, epoch int64, model, prompt string) error {
	return s.dispatchHiddenRun(ctx, lease, o, scopeID, epoch, model, hiddenDispatchSpec{
		keyPrefix: "memory-garden",
		presetID:  rundomain.MaintenancePresetID,
		instr:     domain.GardenerSystemPrompt(s.displayRootForPrompt()),
		tools:     []string{toolsapp.GroupFS},
		prompt:    prompt,
		checkTx: func(r Repos, _ domain.MemoryState, now time.Time) error {
			gs, err := r.V2.GetGardenState(o, scopeID, epoch)
			if err != nil {
				return err
			}
			if gs.NextDueAt != nil && !gs.NextDueAt.After(now) {
				return nil
			}
			return errSlotContended
		},
		afterAcquireTx: func(r Repos, runID kernel.RunID, now time.Time) error {
			gs, err := r.V2.GetGardenState(o, scopeID, epoch)
			if err != nil {
				return err
			}
			gs.ActiveRunID = runID
			return r.V2.SaveGardenState(o, scopeID, epoch, gs, now.UTC())
		},
	})
}

// dispatchHiddenRun prepares the hidden maintenance run outside the write
// transaction and then atomically locks memory_state, re-verifies epoch, reset
// state, slot, and spec.checkTx, admits the hidden run via Admission.AdmitIn,
// and acquires the slot in a single transaction. If TryAcquireActiveRun returns
// acquired=false, returning errSlotContended rolls back the entire transaction
// (leaving zero orphan tree or run).
func (s *Service) dispatchHiddenRun(ctx context.Context, lease kernel.LeaseRef, o kernel.OwnerID, scopeID string, epoch int64, model string, spec hiddenDispatchSpec) error {
	if s.d.Admission == nil {
		return nil
	}
	now := s.d.Clock.Now()
	key := rundomain.AdmitKey(fmt.Sprintf("%s-%s-%d-%d", spec.keyPrefix, scopeID, epoch, now.UnixNano()))
	modelID, err := s.resolveModelID(ctx, o, model)
	if err != nil {
		return err
	}
	rc := agentdomain.RunConfig{
		Source:       agentdomain.PresetRef{Kind: agentdomain.RefBuiltin, ID: agentdomain.PresetID(spec.presetID)},
		Model:        agentdomain.CatalogModelID(modelID),
		Mode:         agentdomain.ModeAgent,
		Instructions: spec.instr,
		ToolGroups:   spec.tools,
		Hidden:       true,
	}
	body, err := agentapp.EncodeRunConfig(rc, nil)
	if err != nil {
		return err
	}
	sum := sha256.Sum256(body)
	userMsg, err := msg.UserInput(wire.Parts{wire.Text{Text: spec.prompt}})
	if err != nil {
		return err
	}
	principal := kernel.Principal{Owner: o}
	plan, err := s.d.Admission.PlanHidden(ctx, principal, runapp.AdmitHiddenInput{
		Key:     key,
		Kind:    rundomain.KindMemoryMaintenance,
		Message: userMsg,
		Config:  rundomain.ConfigSnapshot{Body: body, Hash: sum[:], Mode: rc.Mode},
	})
	if err != nil {
		return err
	}
	var txOpts []store.TxOption
	if lease.Key != "" {
		txOpts = append(txOpts, store.Fenced(lease))
	}
	err = s.d.Tree.WithDispatchBarrier(ctx, func(bCtx context.Context, rd EpochReader) error {
		if spec.checkBarrier != nil {
			if err := spec.checkBarrier(bCtx, rd); err != nil {
				return err
			}
		}
		return s.d.DB.InTx(bCtx, func(ctx context.Context, tx store.Tx) error {
			if lease.Key != "" {
				if err := s.d.DB.Leases().Check(tx, lease); err != nil {
					return err
				}
			}
			r := s.d.Bind(tx)
			if err := r.V2.LockScope(o, scopeID); err != nil {
				return err
			}
			st, _, err := r.V2.GetState(o, scopeID)
			if err != nil {
				return err
			}
			if st.ResetEpoch != epoch {
				return domain.ErrEpochMismatch
			}
			if busy, err := s.resetBusy(ctx, tx, o); err != nil {
				return err
			} else if busy {
				return ErrBusy
			}
			if st.ActiveRunID != "" {
				return errSlotContended
			}
			if spec.checkTx != nil {
				if err := spec.checkTx(r, st, now); err != nil {
					return err
				}
			}
			out, err := s.d.Admission.AdmitIn(ctx, tx, principal, plan)
			if err != nil {
				return err
			}
			acquired, err := r.V2.TryAcquireActiveRun(o, scopeID, out.Run, spec.target, spec.handed, epoch)
			if err != nil {
				return err
			}
			if !acquired {
				return errSlotContended
			}
			if spec.afterAcquireTx != nil {
				if err := spec.afterAcquireTx(r, out.Run, now); err != nil {
					return err
				}
			}
			return nil
		}, txOpts...)
	})
	if errors.Is(err, errSlotContended) {
		return nil
	}
	return err
}

// cancelRun stops the librarian run, logging a failure: the run's writes are
// fenced anyway, so a failed stop costs tokens, not correctness.
func (s *Service) cancelRun(ctx context.Context, o kernel.OwnerID, run kernel.RunID) {
	if s.d.Exec == nil || run == "" {
		return
	}
	if _, err := s.d.Exec.Cancel(ctx, execapp.CancelCmd{Owner: o, ID: kernel.ExecID(run), Reason: execdomain.UserStop}); err != nil {
		s.d.Log.WarnContext(ctx, "memory: cancel librarian run", "owner", o, "run", run, "err", err)
	}
}
