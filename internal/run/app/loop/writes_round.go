package loop

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"

	actapp "github.com/mochyai/mochy/internal/activity/app"
	actdomain "github.com/mochyai/mochy/internal/activity/domain"
	convapp "github.com/mochyai/mochy/internal/conversation/app"
	execdomain "github.com/mochyai/mochy/internal/execution/domain"
	inboxapp "github.com/mochyai/mochy/internal/inbox/app"
	inboxdomain "github.com/mochyai/mochy/internal/inbox/domain"
	"github.com/mochyai/mochy/internal/kernel"
	modelapp "github.com/mochyai/mochy/internal/model/app"
	"github.com/mochyai/mochy/internal/msg/wire"
	domain "github.com/mochyai/mochy/internal/run/domain/loop"
	"github.com/mochyai/mochy/internal/runevent"
	"github.com/mochyai/mochy/internal/store"
)

// commit runs fn in one CutTx Fenced by w's lease; a moved history head is
// not retried. Its first statement after the fence check locks the tree's
// root; with stop it also reads whether the run's root execution is
// stopping (roundTx.stopping).
func (c *Writes) commit(ctx context.Context, w Write, stop bool, fn func(ctx context.Context, r *roundTx) error, opts ...store.TxOption) error {
	err := c.s.CutTx(ctx, w.Ref.Lease, func(ctx context.Context, tx store.Tx, l *actapp.Listing) error {
		r := &roundTx{c: c, tx: tx, l: l, w: w}
		if err := r.lockRoot(ctx, stop); err != nil {
			return err
		}
		return fn(ctx, r)
	}, opts...)
	return fenced(err)
}

// lockRoot locks the lineage root of the run's root execution and, with
// stop, reads whether that execution is stopping: the one cancel
// mark, read under the lock every stop takes first, so no stop commits
// between the read and this Tx's commit. A top-level run's execution is
// its lineage root, so one locking read does both.
func (r *roundTx) lockRoot(ctx context.Context, stop bool) error {
	exec, u := r.c.s.Exec, r.c.s.Exec.Unit(r.tx)
	top := r.w.Exec == kernel.ExecOf(r.w.RootRun)
	if !stop || !top {
		if err := exec.LockRoots(ctx, u, r.w.Exec); err != nil || !stop {
			return err
		}
	}
	read := exec.GetIn
	if top {
		read = exec.LockIn
	}
	e, err := read(ctx, u, r.w.Exec)
	if err != nil {
		return err
	}
	r.stopping, r.exec = e.State() == execdomain.StateStopping, e
	return nil
}

// taskChanged moves the task view of the parent of a sub-agent run in the
// background: each of its rounds changes the rounds the view shows, which
// its readers read again on the parent tree's version (old TouchTaskView).
// It needs the execution lockRoot read.
func (r *roundTx) taskChanged(ctx context.Context) error {
	e := r.exec
	if e.Delivery() != execdomain.Background || e.Parent() == "" {
		return nil
	}
	parent, err := r.c.s.Exec.GetIn(ctx, r.c.s.Exec.Unit(r.tx), e.Parent())
	if err != nil {
		return err
	}
	r.l.Add(actdomain.TaskChanged{Branch: parent.Placement().Branch})
	return nil
}

// appendEntries appends entries after w.Expected under w's lease and returns
// the committed entries (as sanitized and persisted) and the head; a moved
// head is ErrSeqConflict.
func (c *Writes) appendEntries(ctx context.Context, l *actapp.Listing, w Write, entries []wire.Entry) ([]wire.Committed, kernel.Seq, error) {
	if len(entries) == 0 {
		return nil, w.Expected, nil
	}
	lease := w.Ref.Lease
	committed, head, err := c.s.AppendEntries(ctx, l, w.Branch, w.Expected, &lease, entries)
	if errors.Is(err, wire.ErrSeqConflict) {
		return nil, 0, fmt.Errorf("%w: %w", ErrSeqConflict, err)
	}
	if err != nil {
		return nil, 0, err
	}
	return committed, head, nil
}

// appendNodes appends nodes after w.Expected under w's lease and returns
// the committed entries (as sanitized and persisted) and the head; a moved
// head is ErrSeqConflict.
func (c *Writes) appendNodes(ctx context.Context, l *actapp.Listing, w Write, nodes []wire.Node) ([]wire.Committed, kernel.Seq, error) {
	return c.appendEntries(ctx, l, w, NodeEntries(nodes))
}

func refsOf(committed []wire.Committed) []wire.NodeRef {
	refs := make([]wire.NodeRef, len(committed))
	for i, cm := range committed {
		refs[i] = cm.Ref
	}
	return refs
}

func nosOf(committed []wire.Committed) []int64 {
	nos := make([]int64, len(committed))
	for i, cm := range committed {
		nos[i] = cm.No
	}
	return nos
}

func pathEntriesOf(committed []wire.Committed) []wire.PathEntry {
	entries := make([]wire.PathEntry, len(committed))
	for i, cm := range committed {
		entries[i] = wire.PathEntry{Ref: cm.Ref, No: cm.No, Entry: cm.Entry}
	}
	return entries
}

// ClaimInputs claims the items p planned at a round boundary, appends one
// user node per item then contrib, and flushes the stream up to the
// claim. The run's own message is not among them: admission wrote it
// into history. Any difference
// between the claimable batch and p, an item withdrawn or already claimed,
// is ErrInputsChanged.
func (c *Writes) ClaimInputs(ctx context.Context, w Write, p domain.ClaimPlan, contrib []wire.Node, monitorAge map[string]int) (Claimed, error) {
	return c.CommitBoundary(ctx, w, p, NodeEntries(contrib), nil, monitorAge)
}

// CommitBoundary claims the items p planned at a round boundary (or asserts
// that the claimable batch is empty when p.Items is empty), persists any new
// CAS tool snapshots, appends delivered user nodes followed by extra entries
// (ContextEpoch/ContextDelta, FileNotice, TodoReminder), and flushes the stream
// in one fenced CutTx. Any change to the claimable inbox batch returns
// ErrInputsChanged.
func (c *Writes) CommitBoundary(ctx context.Context, w Write, p domain.ClaimPlan, extra []wire.Entry, snaps []wire.ToolSnapshot, monitorAge map[string]int) (Claimed, error) {
	var out Claimed
	err := c.commit(ctx, w, false, func(ctx context.Context, r *roundTx) error {
		items, err := inboxapp.ClaimIn(ctx, c.s.inbox(r.l), w.Branch, w.Ref.Run, inboxdomain.RoundBoundary)
		if errors.Is(err, store.ErrVersionConflict) {
			return fmt.Errorf("%w: %w", ErrInputsChanged, err)
		}
		if err != nil {
			return err
		}
		if !sameItems(items, p.Items) {
			return fmt.Errorf("%w: branch %s", ErrInputsChanged, w.Branch)
		}
		nodes, err := DeliveredNodes(w.Ref.Run, w.Model, items, monitorAge)
		if err != nil {
			return err
		}
		at := c.s.Clock.Now().UnixMilli()
		for i := range nodes {
			nodes[i].Timing.Body = wire.ContentSpan{Start: at, End: at}
		}
		// After the tool results the stream already holds, and cut with
		// them in this Tx.
		markContinuesRun(nodes)
		if err := r.emitDelivered(items, nodes, at); err != nil {
			return err
		}
		if err := r.cut(ctx); err != nil {
			return err
		}
		if len(snaps) > 0 {
			if err := convapp.PutSnapshots(ctx, c.s.conv(r.l), snaps, c.s.Clock.Now()); err != nil {
				return err
			}
		}
		entries := make([]wire.Entry, 0, len(nodes)+len(extra))
		entries = append(entries, NodeEntries(nodes)...)
		for _, e := range extra {
			if n, ok := e.(wire.Node); ok {
				markContinuesRunNode(&n)
				e = n
			}
			entries = append(entries, e)
		}
		var stripped bool
		if w.EpochAnchor != nil && len(w.EpochAnchor.Contributors) > 0 {
			for i, e := range entries {
				ep, ok := wire.ContextEpochOf(e)
				if !ok || (!ep.Env.MemoryEnabled && len(ep.MemoryFragments) == 0) {
					continue
				}
				epochRef := wire.NodeRef{Branch: w.Branch, Seq: w.Expected + kernel.Seq(i+1)}
				valid := true
				for _, ec := range w.EpochAnchor.Contributors {
					okAnchor, aerr := ec.AnchorEpochTx(ctx, r.tx, EpochAnchorReq{
						Owner:              w.Owner,
						EpochRef:           epochRef,
						ExpectedResetEpoch: w.EpochAnchor.ExpectedResetEpoch,
					})
					if aerr != nil {
						return aerr
					}
					if !okAnchor {
						valid = false
						break
					}
				}
				if !valid {
					ep.MemoryFragments = nil
					ep.Env.MemoryEnabled = false
					ep.Env.MemorySections = nil
					ep.Env.MemoryReadOnly = false
					entries[i] = wire.ContextEpochEntry{ContextEpoch: ep}
					stripped = true
				}
				break
			}
		}
		appended, head, err := c.appendEntries(ctx, r.l, w, entries)
		if err != nil {
			return err
		}
		committed := Claimed{Head: head, Entries: pathEntriesOf(appended), MemoryStripped: stripped}
		r.tx.OnCommit(func() { out = committed })
		return nil
	})
	if err != nil {
		return Claimed{}, err
	}
	return out, nil
}

func sameItems(got []inboxdomain.Item, want []domain.InputItem) bool {
	return slices.EqualFunc(got, want, func(g inboxdomain.Item, w domain.InputItem) bool {
		return string(g.ID()) == w.ID
	})
}

// emitDelivered writes one inbox_delivered per claimed item to the root
// attempt's stream, carrying the same continuation flag recorded on the
// corresponding delivered node.
func (r *roundTx) emitDelivered(items []inboxdomain.Item, nodes []wire.Node, at int64) error {
	for i, it := range items {
		entry := inboxapp.StreamEntryContinues(it, nodes[i].ContinuesRun)
		entry.ContentAt = at
		b, err := inboxapp.StreamEvent(runevent.InboxDeliveredName, entry)
		if err != nil {
			return err
		}
		if err := r.emit(b); err != nil {
			return err
		}
	}
	return nil
}

// PendingStop returns any deferred channel stop recorded for run on branch.
func (c *Writes) PendingStop(ctx context.Context, owner kernel.OwnerID, branch kernel.BranchID, run kernel.RunID) (*modelapp.CallError, error) {
	if c.s.Models == nil {
		return nil, nil
	}
	return c.s.Models.PendingStop(ctx, owner, branch, run)
}

// CommitRound flushes the round's chunks and appends its assistant node(s)
// (plus optional NextRoute) in one fenced CutTx; it returns the new head.
// When the root execution is stopping:
//   - if FallbackIncomplete is set (salvage commit), CommitRound writes only
//     FallbackEvents + FallbackIncomplete (skipping PreNodes and NextRoute) and
//     returns CommitResult{Head, Fallback: true} with execdomain.ErrStopped;
//   - otherwise (ordinary round), the round still commits and returns with
//     execdomain.ErrStopped, so none of its calls is dispatched.
func (c *Writes) CommitRound(ctx context.Context, w Write, r RoundWrite) (CommitResult, error) {
	if r.NextRoute != nil && c.s.Models == nil {
		return CommitResult{}, errors.New("loop: commit round has route state without model router")
	}
	var out CommitResult
	var stop bool
	err := c.commit(ctx, w, true, func(ctx context.Context, t *roundTx) error {
		if t.stopping && r.FallbackIncomplete != nil {
			for _, b := range r.FallbackEvents {
				if err := t.emit(b); err != nil {
					return err
				}
			}
			if err := t.cut(ctx); err != nil {
				return err
			}
			committed, h, err := c.appendNodes(ctx, t.l, w, []wire.Node{*r.FallbackIncomplete})
			if err != nil {
				return err
			}
			if err := t.taskChanged(ctx); err != nil {
				return err
			}
			res := CommitResult{Head: h, Fallback: true, Refs: refsOf(committed), Nos: nosOf(committed)}
			t.tx.OnCommit(func() {
				out = res
				stop = true
			})
			return nil
		}
		if len(r.HeldEvents) > 0 {
			for _, b := range r.HeldEvents {
				if err := t.emit(b); err != nil {
					return err
				}
			}
		} else if err := t.emitRoundMedia(r.Node); err != nil {
			return err
		} else if r.Node.Superseded {
			b, err := json.Marshal(runevent.PreservedRound(r.Round, string(r.Node.ID)))
			if err != nil {
				return err
			}
			if err := t.emit(b); err != nil {
				return err
			}
		}
		if err := t.cut(ctx); err != nil {
			return err
		}
		nodes := append(slices.Clone(r.PreNodes), r.Node)
		committed, h, err := c.appendNodes(ctx, t.l, w, nodes)
		if err != nil {
			return err
		}
		if r.NextRoute != nil {
			if err := c.s.Models.SaveRouteIn(ctx, t.tx, w.Owner, w.Branch, *r.NextRoute); err != nil {
				return err
			}
		}
		if err := t.taskChanged(ctx); err != nil {
			return err
		}
		stopping := t.stopping
		res := CommitResult{Head: h, Refs: refsOf(committed), Nos: nosOf(committed)}
		t.tx.OnCommit(func() {
			out = res
			stop = stopping
		})
		return nil
	})
	if err == nil && stop {
		err = fmt.Errorf("%w: run %s", execdomain.ErrStopped, w.Ref.Run)
	}
	return out, err
}

// emitRoundMedia stages the media events of the committed assistant node n
// (roundMediaEvents) as held frames of the CommitRound Tx. Held events of a
// salvaged round carry their own.
func (r *roundTx) emitRoundMedia(n wire.Node) error {
	evs, err := roundMediaEvents(n)
	if err != nil {
		return err
	}
	for _, ev := range evs {
		b, err := json.Marshal(ev)
		if err != nil {
			return err
		}
		if err := r.emit(b); err != nil {
			return err
		}
	}
	return nil
}

// FlushStream makes the stream durable up to w.StreamUpTo and writes no
// fact; Expected is not checked.
func (c *Writes) FlushStream(ctx context.Context, w Write) error {
	return c.commit(ctx, w, false, func(ctx context.Context, t *roundTx) error { return t.cut(ctx) })
}
