package app

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	actapp "github.com/mochyai/mochy/internal/activity/app"
	actdomain "github.com/mochyai/mochy/internal/activity/domain"
	convapp "github.com/mochyai/mochy/internal/conversation/app"
	envdomain "github.com/mochyai/mochy/internal/environment/domain"
	execapp "github.com/mochyai/mochy/internal/execution/app"
	execdomain "github.com/mochyai/mochy/internal/execution/domain"
	inboxapp "github.com/mochyai/mochy/internal/inbox/app"
	inboxdomain "github.com/mochyai/mochy/internal/inbox/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/msg/wire"
	"github.com/mochyai/mochy/internal/store"
	toolsapp "github.com/mochyai/mochy/internal/tools/app"
	toolsdomain "github.com/mochyai/mochy/internal/tools/domain"
	workdomain "github.com/mochyai/mochy/internal/work/domain"
)

// Awaits is the tools.await job: tools continues the background call, run
// commits how it ended and delivers it to the branch the call ran on.
type Awaits struct {
	bg     *toolsapp.AwaitBackground
	stores Stores
}

// NewAwaits continues background calls with bg and commits them on s.
func NewAwaits(bg *toolsapp.AwaitBackground, s Stores) *Awaits { return &Awaits{bg: bg, stores: s} }

// commitGrace bounds the commit of a final result.
const commitGrace = 10 * time.Second

// Run continues the call of p under lease and commits its end. On nil the
// end, the notice and the delivery claim are committed in one Tx; the
// lease is released by work.End, never here. A redo after a crash between
// the commit and End gives the same result and the commit writes nothing
// twice. The commit is detached from ctx: a user stop has cancelled ctx by
// the time the killed call's result arrives, and the lease still fences
// the commit. A yield (toolsapp.ErrYielded) commits nothing.
func (a *Awaits) Run(ctx context.Context, p toolsapp.AwaitPayload, lease kernel.LeaseRef, yield <-chan struct{}) error {
	hints := 0
	hint := func(tail string) {
		hints++
		if err := a.stores.awaitingInput(ctx, lease, p.Scope.Exec, hints, tail); err != nil {
			slog.WarnContext(ctx, "notify background input prompt", "exec", p.Scope.Exec, "error", err)
		}
	}
	c, ok, err := a.bg.Await(ctx, p, lease, yield, hint)
	if err != nil || !ok {
		return err
	}
	cctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), commitGrace)
	defer cancel()
	if err := a.stores.completeAwait(cctx, lease, p.Scope.Exec, p.Deferred.Handle, c); err != nil {
		return err
	}
	if c.Release != nil {
		c.Release(cctx) // the end is durable: no attempt awaits the process again
	}
	return nil
}

// completeAwait commits exec's end with c and delivers it, in one Tx
// fenced by lease when it opens: a lost lease writes nothing. It cuts the
// call's stream, so it runs as a CutTx: a cut that lost the stream CAS to
// this process's own flush reruns once that flush settled. An execution
// already ended (a redo after a crash before work.End) writes nothing. It
// never ends the tools.await item nor releases its lease: work.End does.
func (s Stores) completeAwait(ctx context.Context, lease kernel.LeaseRef, exec kernel.ExecID, handle []byte, c toolsapp.Completion) error {
	return s.Loop().CutTx(ctx, lease, func(ctx context.Context, tx store.Tx, l *actapp.Listing) error {
		es := s.Exec.Unit(tx)
		// The tree's root first, as every stop takes it: a stop that killed
		// the call here before its record is written holds it, so this end
		// reads that record. The row lock keeps a task stop's KeepNotice
		// from changing the stop between this read and the end.
		if err := s.Exec.LockRoots(ctx, es, exec); err != nil {
			return err
		}
		e, err := s.Exec.LockIn(ctx, es, exec)
		if err != nil {
			return err
		}
		if err := s.releaseBgExecHoldIn(tx, exec, handle); err != nil {
			return err
		}
		if e.IsEnded() {
			return nil
		}
		o := awaitOutcome(e, c.Outcome)
		if err := s.Exec.EndTree(ctx, es, exec, lease, o, execdomain.ResultRef{Inline: []byte(c.Text)}); err != nil {
			return err
		}
		return s.deliverBackground(ctx, l, e, e.Placement().Branch, o, c.Files, func() (string, error) { return toolsapp.OrNoOutput(c.Text), nil })
	})
}

// awaitingInput tells exec's branch that its command, still running, may
// be waiting for input: a TaskNotice keyed by this attempt and hint, so
// each hint wakes the conversation once, in a Tx fenced by lease. A
// command that ended meanwhile gets none. A lost write only costs the
// hint; the completion notice still follows.
func (s Stores) awaitingInput(ctx context.Context, lease kernel.LeaseRef, exec kernel.ExecID, n int, tail string) error {
	return s.inTx(ctx, func(ctx context.Context, tx store.Tx, l *actapp.Listing) error {
		e, err := s.Exec.LockIn(ctx, s.Exec.Unit(tx), exec)
		if err != nil || e.IsEnded() {
			return err
		}
		gone, err := convapp.BranchGoneIn(ctx, s.conv(l), e.Placement().Branch)
		if err != nil || gone {
			return err
		}
		text, notice := toolsapp.AwaitingInputNotice(exec, tail)
		_, _, err = s.queueInput(ctx, l, inboxapp.NewItem{
			Owner: e.Placement().Owner, Branch: e.Placement().Branch, Kind: inboxdomain.TaskNotice, Mode: inboxdomain.Queued,
			Key:     inboxdomain.IdempotencyKey(fmt.Sprintf("%s:input:%d:%d", exec, lease.Gen, n)),
			Content: inboxdomain.Content{Text: text, Notice: notice}})
		return err
	}, store.Fenced(lease))
}

// GivenUpIn delivers, in tx, the background call whose tools.await item
// work gave up (its holder was lost each time, or it failed for good):
// execution's attempt-end hook ended it earlier in tx (work runs Abandon
// before the terminal hooks), and its notice reads what its end reads, so
// the model learns its result is gone in the words the execution keeps. A
// call its own completion delivered gets nothing.
func (a *Awaits) GivenUpIn(ctx context.Context, tx store.Tx, item workdomain.ItemID) error {
	s := a.stores
	e, _, err := s.Exec.Unit(tx).Executions().ByWorkItem(ctx, item)
	if errors.Is(err, execapp.ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	if s.WorldHolds != nil {
		st, serr := s.Exec.Unit(tx).Executions().Settlement(ctx, e.ID())
		if serr != nil && !errors.Is(serr, execapp.ErrNotFound) {
			return serr
		}
		if serr == nil && len(st.Handle) > 0 {
			if herr := s.releaseBgExecHoldIn(tx, e.ID(), st.Handle); herr != nil {
				return herr
			}
		}
	}
	if !e.IsEnded() || e.State() == execdomain.StateDelivered {
		return nil
	}
	return s.inListing(ctx, tx, func(l *actapp.Listing) error {
		return s.deliverBackground(ctx, l, e, e.Placement().Branch, e.Outcome(), nil, func() (string, error) {
			if t := string(e.Result().Inline); t != "" {
				return toolsapp.OrNoOutput(t), nil
			}
			return toolsapp.OrNoOutput(e.Outcome().Reason), nil
		})
	})
}

func (s Stores) releaseBgExecHoldIn(tx store.Tx, exec kernel.ExecID, handle []byte) error {
	if s.WorldHolds == nil || len(handle) == 0 {
		return nil
	}
	h, err := toolsdomain.DecodeHandle(handle)
	if err != nil || h.Local || h.Machine != "" {
		return nil
	}
	holds := s.WorldHolds(tx)
	worldID := h.WorldID
	if worldID == "" && h.WorldKey != "" {
		w, err := holds.ResolveWorldByKeyIn(h.WorldKey)
		if errors.Is(err, store.ErrNotFound) {
			return nil
		}
		if err != nil {
			return err
		}
		worldID = w.ID
	}
	if worldID == "" {
		return nil
	}
	_, err = holds.ReleaseHoldIn(worldID, "bg_exec:"+string(exec), string(exec))
	if errors.Is(err, store.ErrNotFound) || errors.Is(err, envdomain.ErrWorldReclaimed) {
		return nil
	}
	return err
}

// awaitOutcome is how a background call ended: a stop recorded before its
// result arrived wins over the result's end, and gives a stopped call's end
// its reason.
func awaitOutcome(e *execdomain.Execution, end execdomain.Outcome) execdomain.Outcome {
	if e.State() == execdomain.StateStopping {
		return execdomain.Outcome{Status: execdomain.Cancelled, Reason: string(e.CancelReason())}
	}
	return end
}

// deliverBackground hands on the result of e, a background execution that
// ended with o: a TaskNotice of text() on branch, keyed by e, then the
// ToInbox delivery claim; the tree's task list changed. On a deleted
// branch it writes no notice, since nothing there notifies anyone, and
// claims all the same; text is read only for a notice. Every background
// result goes through it, a call's and a delegated run's alike, in the Tx
// that ends it or, after Abandon ended it, in work's terminal hook.
func (s Stores) deliverBackground(ctx context.Context, l *actapp.Listing, e *execdomain.Execution,
	branch kernel.BranchID, o execdomain.Outcome, files []wire.File, text func() (string, error)) error {
	needWake, err := s.deliverBackgroundNoWake(ctx, l, e, branch, o, files, text)
	if err != nil {
		return err
	}
	if needWake {
		return s.wakeBranch(ctx, l.Tx(), e.Placement().Owner, branch)
	}
	return nil
}

// deliverBackgroundNoWake queues the background report and claims delivery
// without touching work_items, reporting whether branch needs a run.wake.
func (s Stores) deliverBackgroundNoWake(ctx context.Context, l *actapp.Listing, e *execdomain.Execution,
	branch kernel.BranchID, o execdomain.Outcome, files []wire.File, text func() (string, error)) (bool, error) {
	needWake, err := s.queueBackgroundReportNoWake(ctx, l, e, branch, o, toolsapp.CompletionNoticeKey(e.ID()), files, text)
	if err != nil {
		return false, err
	}
	if err := s.Exec.ClaimDeliveryIn(ctx, s.Exec.Unit(l.Tx()), e.ID(), execdomain.ToInbox); err != nil {
		return false, err
	}
	return needWake, nil
}

// queueBackgroundReportNoWake queues a background TaskNotice without touching
// work_items so callers touching multiple branches can acquire all
// conv_branches/inbox_items locks before enqueuing work_items wakes.
func (s Stores) queueBackgroundReportNoWake(ctx context.Context, l *actapp.Listing, e *execdomain.Execution,
	branch kernel.BranchID, o execdomain.Outcome, key inboxdomain.IdempotencyKey, files []wire.File, text func() (string, error)) (bool, error) {
	l.Add(actdomain.TaskChanged{Branch: branch})
	gone, err := convapp.BranchGoneIn(ctx, s.conv(l), branch)
	if err != nil {
		return false, err
	}
	if !gone && !e.ResultShown(o) {
		t, err := text()
		if err != nil {
			return false, err
		}
		notice := toolsapp.TaskNotice(e.ID(), o.Status)
		if ref := e.Result().Ref; ref != "" {
			notice.OutputRef = &inboxdomain.OutputRef{Path: ref}
		}
		var atts []inboxdomain.Attachment
		for _, f := range files {
			atts = append(atts, inboxdomain.Attachment{Key: f.Key, FileID: f.FileID, Name: f.Name, Mime: f.Mime, Size: f.Size, Internal: f.Internal})
		}
		_, inserted, err := s.queueInputNoWake(ctx, l, inboxapp.NewItem{
			Owner: e.Placement().Owner, Branch: branch, Kind: inboxdomain.TaskNotice,
			Mode: inboxdomain.Queued, Key: key,
			Content: inboxdomain.Content{Text: t, Attachments: atts, Notice: notice}})
		if err != nil {
			return false, err
		}
		return inserted, nil
	}
	return false, nil
}
