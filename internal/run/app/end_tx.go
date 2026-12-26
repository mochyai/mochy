package app

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	actapp "github.com/mochyai/mochy/internal/activity/app"
	agentapp "github.com/mochyai/mochy/internal/agent/app"
	agentdomain "github.com/mochyai/mochy/internal/agent/domain"
	convapp "github.com/mochyai/mochy/internal/conversation/app"
	envdomain "github.com/mochyai/mochy/internal/environment/domain"

	execapp "github.com/mochyai/mochy/internal/execution/app"
	execdomain "github.com/mochyai/mochy/internal/execution/domain"
	inboxapp "github.com/mochyai/mochy/internal/inbox/app"
	inboxdomain "github.com/mochyai/mochy/internal/inbox/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/msg/wire"
	"github.com/mochyai/mochy/internal/run/domain"
	loopdomain "github.com/mochyai/mochy/internal/run/domain/loop"
	"github.com/mochyai/mochy/internal/runevent"
	"github.com/mochyai/mochy/internal/store"
	workdomain "github.com/mochyai/mochy/internal/work/domain"
)

// EndRun commits p in its own cut Tx, Fenced by the attempt's lease: a
// lost COMMIT acknowledgement is redone by the store rule instead of
// failing a finished run. It is the only writer of outcomes: when
// the outcome is not stopped and the root is stopping it returns
// ErrCanceled and writes nothing. The same Tx ends the attempt's work
// item and lets the WriterKey go (work's EndTx), as the old system ended
// a run and its Task in one commit: a turn sent once the list shows the
// run ended is admitted, never queued behind a key still held. The attempt
// then returns Recorded so RunAttempt skips a second work End.
func (s Stores) EndRun(ctx context.Context, p RunEndPlan) error {
	err := s.Loop().CutTx(ctx, p.Lease, func(ctx context.Context, tx store.Tx, l *actapp.Listing) error {
		if err := s.endIn(ctx, l, p); err != nil {
			return err
		}
		return s.Work.EndTx(ctx, tx, p.Lease, workdomain.Outcome{Kind: workdomain.OutcomeSucceeded})
	}, store.FencedRelease(p.Lease))
	if !errors.Is(err, store.ErrLeaseReleased) {
		return err
	}
	// A replayed EndRun after commit finds p.Lease already released at the
	// same Gen. Confirm the run ended and run EndTree so any live local
	// attempt whose OnCommit was missed still stops cleanly without repeating
	// side effects.
	return s.inTx(ctx, func(ctx context.Context, tx store.Tx, _ *actapp.Listing) error {
		es := s.Exec.Unit(tx)
		root, err := s.lockRun(ctx, es, p.Run)
		if err != nil {
			return err
		}
		if !root.IsEnded() {
			return store.ErrLeaseReleased
		}
		return s.Exec.EndTree(ctx, es, p.Run.Exec(), p.Lease, withText(p.Outcome, p.FinishReason), execdomain.ResultRef{})
	})
}

// EndRunIn commits p in the caller's tx, its list changes folded last. The
// cuts it takes settle with tx, however the caller's InTx ends or redoes
// it.
func (s Stores) EndRunIn(ctx context.Context, tx store.Tx, p RunEndPlan) error {
	return s.inListing(ctx, tx, func(l *actapp.Listing) error { return s.endIn(ctx, l, p) })
}

// endIn locks the tree's root first. An ended root is a replay, which
// still closes the root under the lease: that writes nothing on an ended
// execution but stops this process's attempt after commit, as the lost
// OnCommit would have. A stopping root refuses any outcome but stopped
// with ErrCanceled and writes nothing. A run stopped by the user
// withdraws its branch's pending turns: the root's stop record says who
// stopped it, and without one the reason the attempt was stopped with
// (StoppedBy) does.
func (s Stores) endIn(ctx context.Context, l *actapp.Listing, p RunEndPlan) error {
	tx := l.Tx()
	r := p.Run
	if err := p.Outcome.Validate(); err != nil {
		return fmt.Errorf("%w: run %s: %w", ErrRunNotEnded, r.ID, err)
	}
	o := withText(p.Outcome, p.FinishReason)
	es := s.Exec.Unit(tx)
	// A stop committed first is read here; one that comes later fails its
	// CAS on the ended row and finds it ended.
	root, err := s.lockRun(ctx, es, r)
	if err != nil {
		return err
	}
	if root.IsEnded() {
		return s.Exec.EndTree(ctx, es, r.Exec(), p.Lease, o, execdomain.ResultRef{})
	}
	stopped := o.Status == execdomain.Cancelled
	if !stopped && root.State() == execdomain.StateStopping {
		return ErrCanceled
	}
	if err := s.Leases.Check(tx, p.Lease); err != nil {
		return err
	}
	reason := stoppedBy(root, p)
	if stopped && o.Reason == "" {
		o.Reason = string(reason)
	}
	userStop := stopped && reason.IsUserStop()
	preSeal, err := s.settleQuestions(ctx, l, p, userStop)
	if err != nil {
		return err
	}
	last, err := s.closeBranch(ctx, l, p, o)
	if err != nil {
		return err
	}
	// Only the user's own stop withdraws the branch's queued turns, and
	// before the root's seal, which inbox_withdrawn precedes in the same
	// Tx; shutdown, cascade, delete and failure keep them
	// (code:execution#42).
	if userStop {
		withdrawn, err := s.withdraw(ctx, l, r.Branch)
		if err != nil {
			return err
		}
		preSeal = append(preSeal, withdrawn...)
	}
	// The root ends with its foreground subtree (EndTree): the tool
	// executions of the calls closeBranch settled end interrupted in the
	// same Tx. A delegated run's result slot holds what its delegating
	// call reads: its report, also its background notice.
	var result execdomain.ResultRef
	var report string
	origin, err := s.Exec.SubagentOriginIn(ctx, es, r.Branch)
	if err != nil {
		return err
	}
	deliveredTo := kernel.BranchID("")
	if origin != nil && root.Parent() == origin.Parent {
		deliveredTo = origin.ParentBranch
	} else if r.Lineage.Parent != nil {
		parent, err := s.Exec.GetIn(ctx, es, root.Parent())
		if err != nil {
			return err
		}
		deliveredTo = parent.Placement().Branch
	}
	// The report is written for the branch that reads it: the delegating
	// call's, else the origin's. A permanent subagentReport error (such as
	// an isolation boundary refusal or unreadable child branch) must never
	// roll back Exec.EndTree and wedge the branch writer slot.
	reader := deliveredTo
	if reader == "" && origin != nil {
		reader = origin.ParentBranch
	}
	readerBoundaryRefused := false
	if r.Lineage.Parent != nil || origin != nil {
		report, err = s.subagentReport(ctx, l, r, reader, o)
		if err != nil {
			if isTransientEndErr(ctx, err) {
				return err
			}
			slog.ErrorContext(ctx, "run: subagent report failed on run end; continuing to end execution",
				"run", r.ID, "branch", r.Branch, "reader", reader, "err", err)
			if errors.Is(err, envdomain.ErrIsolatedBoundaryRefused) {
				readerBoundaryRefused = true
				report = fallbackSubagentReport(r, o, envdomain.ErrIsolatedBoundaryRefused.Error())
			} else if errors.Is(err, errBoundaryUnverified) {
				readerBoundaryRefused = true
				report = fallbackSubagentReport(r, o, errBoundaryUnverified.Error())
			} else {
				report = fallbackSubagentReport(r, o, o.Reason)
			}
		}
		result = execdomain.ResultRef{Inline: []byte(report), Ref: string(last)}
	}
	if err := s.Exec.EndTree(ctx, es, r.Exec(), p.Lease, o, result, preSeal...); err != nil {
		return err
	}
	s.recordEnded(ctx, l, r, o, stopOf(p, o))
	// Acquire all cross-branch conv_branches/inbox_items locks and queue
	// inbox reports BEFORE writing any work_items wakes so the global
	// exec_executions -> conv_branches -> inbox_items -> work_items lock
	// order holds even on multi-target delegated runs.
	var (
		wakeParentExec *kernel.ExecID
		pendingWakes   []WakeJob
		seenWakes      map[string]struct{}
	)
	addWake := func(j WakeJob) {
		k := j.DedupeKey()
		if seenWakes == nil {
			seenWakes = make(map[string]struct{}, 3)
		}
		if _, dup := seenWakes[k]; dup {
			return
		}
		seenWakes[k] = struct{}{}
		pendingWakes = append(pendingWakes, j)
	}
	if r.Lineage.Parent != nil {
		if readerBoundaryRefused && root.Delivery() == execdomain.Background {
			// Refuse cross-boundary notice delivery while claiming delivery so
			// the background execution terminates cleanly without wedging.
			if err := s.Exec.ClaimDeliveryIn(ctx, es, root.ID(), execdomain.ToInbox); err != nil {
				return err
			}
		} else if root.Delivery() != execdomain.Background {
			pid := root.Parent()
			wakeParentExec = &pid
		} else {
			needWake, err := s.deliverBackgroundNoWake(ctx, l, root, deliveredTo, o, nil, func() (string, error) { return report, nil })
			if err != nil {
				return err
			}
			if needWake {
				addWake(WakeJob{Kind: WakeBranch, Owner: root.Placement().Owner, Branch: deliveredTo})
			}
		}
	}
	if origin != nil && deliveredTo != origin.ParentBranch {
		key := inboxdomain.IdempotencyKey(string(r.ID) + ":" + string(origin.ParentBranch))
		skipOriginNotice := reader == origin.ParentBranch && readerBoundaryRefused
		originReport := report
		if !skipOriginNotice && reader != origin.ParentBranch {
			originReport, err = s.subagentReport(ctx, l, r, origin.ParentBranch, o)
			if err != nil {
				if isTransientEndErr(ctx, err) {
					return err
				}
				slog.ErrorContext(ctx, "run: origin subagent report failed on run end; continuing to end execution",
					"run", r.ID, "branch", r.Branch, "origin_parent", origin.ParentBranch, "err", err)
				if errors.Is(err, envdomain.ErrIsolatedBoundaryRefused) || errors.Is(err, errBoundaryUnverified) {
					skipOriginNotice = true
				} else {
					originReport = fallbackSubagentReport(r, o, o.Reason)
				}
			}
		}
		if !skipOriginNotice {
			text := func() (string, error) { return originReport, nil }
			needWake, err := s.queueBackgroundReportNoWake(ctx, l, root, origin.ParentBranch, o, key, nil, text)
			if err != nil {
				return err
			}
			if needWake {
				addWake(WakeJob{Kind: WakeBranch, Owner: root.Placement().Owner, Branch: origin.ParentBranch})
			}
		}
	}
	if pending, err := s.hasPendingInbox(ctx, l, r); err != nil {
		return err
	} else if pending {
		addWake(WakeJob{Kind: WakeBranch, Owner: r.Owner, Branch: r.Branch})
	}
	if wakeParentExec != nil {
		if err := s.Exec.WakeIn(ctx, s.Exec.Unit(l.Tx()), *wakeParentExec); err != nil {
			return err
		}
	}
	for _, j := range pendingWakes {
		if err := s.enqueueWake(ctx, l.Tx(), j); err != nil {
			return err
		}
	}
	var (
		cfg              agentdomain.RunConfig
		configUnreadable bool
	)
	if len(r.Config.Body) > 0 {
		if c, err := agentapp.DecodeRunConfig(r.Config.Body); err != nil {
			slog.ErrorContext(ctx, "run: decode config snapshot on run end; continuing with conservative props",
				"run", r.ID, "kind", r.Kind, "err", err)
			configUnreadable = true
		} else {
			cfg = c
		}
	}
	props := domain.RunProps(r.Kind, cfg)
	ev := domain.RunEnded{
		Run:              r.ID,
		Owner:            r.Owner,
		Branch:           r.Branch,
		Kind:             r.Kind,
		Succeeded:        o.Status == execdomain.Completed,
		Hidden:           props.Hidden,
		Source:           props.Source,
		ConfigUnreadable: configUnreadable,
	}
	if err := s.ranEnded(ctx, tx, ev); err != nil {
		return err
	}
	if s.Metrics != nil {
		metrics := s.Metrics
		clk := s.Clock
		kind := string(r.Kind)
		outcome := runOutcomeLabel(o.Status)
		admittedAt := r.AdmittedAt
		tx.OnCommit(func() {
			var dur time.Duration
			if !admittedAt.IsZero() && clk != nil {
				dur = max(clk.Now().Sub(admittedAt), 0)
			}
			metrics.ObserveRunEnd(kind, outcome, dur)
		})
	}
	return nil
}

func runOutcomeLabel(s execdomain.Status) string {
	switch s {
	case execdomain.Completed:
		return "completed"
	case execdomain.Cancelled:
		return "cancelled"
	case execdomain.TimedOut:
		return "timed_out"
	default:
		return "failed"
	}
}

func isTransientEndErr(ctx context.Context, err error) bool {
	return ctx.Err() != nil ||
		errors.Is(err, store.ErrRetryable) ||
		errors.Is(err, store.ErrCommitUnknown) ||
		errors.Is(err, store.ErrTxAborted) ||
		errors.Is(err, store.ErrVersionConflict)
}

func fallbackSubagentReport(r domain.Record, o execdomain.Outcome, errText string) string {
	return loopdomain.SubagentResult{
		Status: loopdomain.SubagentStatus(string(o.Status), o.FailureKind),
		Run:    r.ID,
		Branch: r.Branch,
		Tree:   r.Tree,
		Error:  errText,
	}.String()
}

// ranEnded calls the registered "run ended" reactions in tx, in order.
func (s Stores) ranEnded(ctx context.Context, tx store.Tx, ev domain.RunEnded) error {
	for _, react := range s.RunEnded {
		if err := react(ctx, tx, ev); err != nil {
			return fmt.Errorf("run: run ended reaction for %s: %w", ev.Run, err)
		}
	}
	return nil
}

// withdraw withdraws b's pending turns and returns the inbox_withdrawn
// event of them, none when there were none.
func (s Stores) withdraw(ctx context.Context, l *actapp.Listing, b kernel.BranchID) ([][]byte, error) {
	items, err := inboxapp.WithdrawPendingTurnsIn(ctx, s.inbox(l), b)
	if err != nil || len(items) == 0 {
		return nil, err
	}
	entries := make([]runevent.InboxEntry, len(items))
	for i, it := range items {
		entries[i] = inboxapp.StreamEntry(it)
	}
	ev, err := inboxapp.StreamEvent(runevent.InboxWithdrawnName, entries)
	return [][]byte{ev}, err
}

// closeBranch settles the run's open calls in one tool node and appends
// the failure after the branch's last node, or writes nothing on a deleted
// branch. It returns that last node, the delegated run's final answer.
func (s Stores) closeBranch(ctx context.Context, l *actapp.Listing, p RunEndPlan, o execdomain.Outcome) (kernel.NodeID, error) {
	r := p.Run
	conv := s.conv(l)
	v, err := conv.Branches().WriteView(ctx, r.Branch)
	if err != nil {
		return "", err
	}
	// A deleted branch takes no more entries; its end is terminal all the
	// same.
	if v.Deleted {
		return v.Leaf, nil
	}
	status := wire.ToolInterrupted
	if o.Status == execdomain.Cancelled {
		status = wire.ToolCancelled
	}
	node := kernel.NodeID("end-" + string(r.ID))
	last := v.Leaf
	if len(v.OpenCalls) > 0 {
		last = node
	}
	// An exhausted budget ends the run failed but writes no failure entry.
	var failure *wire.Failure
	if o.Status == execdomain.Failed && !domain.IsBudgetExhausted(o) || o.Status == execdomain.TimedOut {
		failure = &wire.Failure{Run: r.ID, OnNode: last, Kind: o.FailureKind, Message: o.Reason,
			FinishReason: p.FinishReason, Stop: stopOf(p, o)}
	}
	_, _, err = convapp.CloseRunAt(ctx, conv, v, r.ID, p.Lease, status, failure, node)
	return last, err
}

// stoppedBy is why the run was stopped: the root's stop record, which
// decides whenever it was written, else the reason its attempt was stopped
// with, which is all a stop whose Tx was redone or failed leaves.
func stoppedBy(root *execdomain.Execution, p RunEndPlan) execdomain.CancelReason {
	if r := root.CancelReason(); r != "" {
		return r
	}
	return p.StoppedBy
}

// stopOf is how the run stopped on its channels, kept only on the failed
// end it came with: a stop that a cancellation overtook is none.
func stopOf(p RunEndPlan, o execdomain.Outcome) *wire.RunStop {
	if o.Status != execdomain.Failed {
		return nil
	}
	return p.Stop
}

// withText is o with the text every RUN_ERROR of the run shows: a failure
// (an exhausted budget included) brought by an attempt carries its own; a
// run ended outside one (given up on, or ended by its own rule) shows its
// kind's text.
func withText(o execdomain.Outcome, finishReason string) execdomain.Outcome {
	if o.Status != execdomain.Failed && o.Status != execdomain.TimedOut || o.Reason != "" {
		return o
	}
	o.Reason = loopdomain.FailureText(o.FailureKind, finishReason, "")
	return o
}

// lockRun locks r's tree root first, then r's root execution,
// which it returns. A top-level run is its own tree root: one statement.
func (s Stores) lockRun(ctx context.Context, es execapp.Unit, r domain.Record) (*execdomain.Execution, error) {
	if r.Lineage.Parent != nil {
		if err := s.Exec.LockRoots(ctx, es, r.Exec()); err != nil {
			return nil, err
		}
	}
	root, err := s.Exec.LockIn(ctx, es, r.Exec())
	return root, err
}
