package loop

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	actdomain "github.com/mochyai/mochy/internal/activity/domain"
	envdomain "github.com/mochyai/mochy/internal/environment/domain"
	execapp "github.com/mochyai/mochy/internal/execution/app"
	execdomain "github.com/mochyai/mochy/internal/execution/domain"
	inboxapp "github.com/mochyai/mochy/internal/inbox/app"
	inboxdomain "github.com/mochyai/mochy/internal/inbox/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/msg/wire"
	"github.com/mochyai/mochy/internal/obs"
	domain "github.com/mochyai/mochy/internal/run/domain/loop"
	"github.com/mochyai/mochy/internal/runevent"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/tool"
	"github.com/mochyai/mochy/internal/toolrt"
	toolsapp "github.com/mochyai/mochy/internal/tools/app"
	toolsdomain "github.com/mochyai/mochy/internal/tools/domain"
	workapp "github.com/mochyai/mochy/internal/work/app"
	workdomain "github.com/mochyai/mochy/internal/work/domain"
)

// ErrNoDeferred: a background or ask result without the Deferred it needs.
var ErrNoDeferred = errors.New("loop: result has no deferred")

// RecordResults asks the results' questions and shows them pending, then
// appends the result nodes after w.Expected and applies the other effects
// in order, all in one Tx. Each result streams its status, its events, its
// TOOL_CALL_RESULT and its metadata, in that order and next to each other,
// in the cut that commits it. A question is asked before the stream is cut so
// its pending event is written in this Tx (old chat order); asking is
// idempotent, and a replay at the old head is ErrSeqConflict
// before any other effect repeats. Once the run's stop is recorded it writes nothing and returns
// execdomain.ErrStopped unless every result is the stop's own close (code:
// execution#40): a result arriving after the stop is not committed.
func (c *Writes) RecordResults(ctx context.Context, w Write, rs []ResultWrite) (Recorded, error) {
	var out Recorded
	cancelled := allCancelled(rs)
	err := c.commit(ctx, w, !cancelled, func(ctx context.Context, t *roundTx) error {
		if !cancelled && t.stopping {
			return fmt.Errorf("%w: run %s refuses results", execdomain.ErrStopped, w.Ref.Run)
		}
		resolved := append([]ResultWrite(nil), rs...)
		for i := range resolved {
			wn := resolved[i].WithdrawNotice
			if wn == nil || wn.Item == "" {
				continue
			}
			withdrawn, err := inboxapp.WithdrawNoticeIn(ctx, c.s.inbox(t.l), t.w.Owner, t.w.Branch, inboxdomain.ItemID(wn.Item))
			if err != nil {
				return fmt.Errorf("withdraw notice %s: %w", wn.Item, err)
			}
			if !withdrawn && wn.Fallback != nil {
				resolved[i].Node = wn.Fallback
				resolved[i].End = execdomain.Outcome{}
				resolved[i].Events = nil
				resolved[i].Metadata = nil
			}
		}
		for _, r := range resolved {
			if r.Effect != EffectAsk {
				continue
			}
			if err := c.ask(ctx, t, r); err != nil {
				return fmt.Errorf("exec %s: %w", r.Exec, err)
			}
		}
		for _, r := range resolved {
			if r.Node == nil {
				continue
			}
			if len(r.Status) > 0 {
				b, err := json.Marshal(runevent.Event{Type: runevent.Custom, Name: runevent.AskUserQuestionName, Value: r.Status})
				if err != nil {
					return err
				}
				if err := t.emit(b); err != nil {
					return err
				}
			}
			for _, ev := range r.Events {
				b, err := json.Marshal(ev)
				if err != nil {
					return err
				}
				if err := t.emit(b); err != nil {
					return err
				}
			}
			b, err := resultEvent(*r.Node)
			if err != nil {
				return err
			}
			if len(b) == 0 {
				continue
			}
			if err := t.emit(b); err != nil {
				return err
			}
			if r.Metadata != nil {
				b, err := json.Marshal(r.Metadata)
				if err != nil {
					return err
				}
				if err := t.emit(b); err != nil {
					return err
				}
			}
		}
		if err := t.cut(ctx); err != nil {
			return err
		}
		var nodes []wire.Node
		for _, r := range resolved {
			if r.Node != nil {
				nodes = append(nodes, *r.Node)
			}
		}
		committed, head, err := c.appendNodes(ctx, t.l, w, nodes)
		if err != nil {
			return err
		}
		rec := Recorded{Head: head, Refs: refsOf(committed), Nos: nosOf(committed), Nodes: nodes}
		t.tx.OnCommit(func() { out = rec })
		for _, r := range resolved {
			if err := c.effect(ctx, t, r); err != nil {
				return fmt.Errorf("exec %s: %w", r.Exec, err)
			}
			if r.Read != nil {
				err := c.s.Exec.RecordReadIn(ctx, c.s.Exec.Unit(t.tx), r.Read.Session, r.Exec, r.Read.Offset, r.Read.Exit)
				if err != nil {
					return fmt.Errorf("read of %s: %w", r.Read.Session, err)
				}
			}
			if r.Delivers == "" {
				continue
			}
			if err := c.s.Exec.ClaimDeliveryIn(ctx, c.s.Exec.Unit(t.tx), r.Delivers, execdomain.ToParent); err != nil {
				return fmt.Errorf("deliver %s: %w", r.Delivers, err)
			}
		}
		return nil
	})
	return out, err
}

func resultEvent(n wire.Node) ([]byte, error) {
	res, ok := n.Result()
	if !ok {
		return nil, nil
	}
	return json.Marshal(runevent.NewToolCallResult(string(n.ID), res.CallID, res.Content))
}

func allCancelled(rs []ResultWrite) bool {
	for _, r := range rs {
		if !r.Cancelled {
			return false
		}
	}
	return true
}

func (c *Writes) effect(ctx context.Context, t *roundTx, r ResultWrite) error {
	switch r.Effect {
	case EffectEnd:
		return c.end(ctx, t, r)
	case EffectBackground:
		return c.background(ctx, t, r)
	case EffectSettleCancelled:
		return c.closeQuestion(ctx, t, r)
	}
	return nil
}

// closeQuestion concludes the question of the call a stop closes as
// abandoned by the user's stop, unless it concluded first, and the close
// claims its result: the call settles once. A call whose ask never
// committed has no question to close.
func (c *Writes) closeQuestion(ctx context.Context, t *roundTx, r ResultWrite) error {
	q := r.question(t.w)
	if _, err := inboxapp.ConcludeIn(ctx, c.s.Exec, t.l, q, t.w.RootBranch,
		inboxdomain.Abandoned(inboxapp.ReasonUserStop)); err != nil {
		return err
	}
	err := c.s.Exec.ClaimDeliveryIn(ctx, c.s.Exec.Unit(t.tx), inboxapp.QuestionExec(q), execdomain.ToParent)
	if errors.Is(err, execapp.ErrNotFound) {
		return nil
	}
	return err
}

// question is the question r's call asks in w's run.
func (r ResultWrite) question(w Write) inboxdomain.QuestionID {
	return inboxdomain.QuestionIDFor(w.Ref.Run, domain.CallID(r.Key))
}

// toolAttempt is the tool exec's attempt AdoptExecs opened under lease.
func (c *Writes) toolAttempt(lease kernel.LeaseRef) (*execapp.Attempt, error) {
	a, ok := c.s.Exec.Live(lease)
	if !ok {
		return nil, fmt.Errorf("%w: exec lease %s/%d", ErrFenced, lease.Key, lease.Gen)
	}
	return a, nil
}

func (c *Writes) end(ctx context.Context, t *roundTx, r ResultWrite) error {
	a, err := c.toolAttempt(r.ExecLease)
	if err != nil && r.Cancelled {
		// Adopted under a stopping root, the execution ended as its attempt
		// opened; closing it as cancelled has nothing left to end.
		if e, gerr := c.s.Exec.GetIn(ctx, c.s.Exec.Unit(t.tx), r.Exec); gerr == nil && e.IsEnded() {
			return nil
		}
	}
	if err != nil {
		return err
	}
	o := r.End
	var result string
	if r.Node != nil {
		result = resultText(*r.Node)
	}
	switch {
	case r.Cancelled:
		o = execdomain.Outcome{Status: execdomain.Cancelled}
	case o.Status != "":
	case r.Node != nil && isError(*r.Node):
		o = execdomain.Outcome{Status: execdomain.Failed}
	default:
		o = execdomain.Outcome{Status: execdomain.Completed}
	}
	return c.s.Exec.EndIn(ctx, c.s.Exec.Unit(t.tx), a, o, execdomain.ResultRef{Inline: []byte(result)})
}

// background enqueues the item that continues the call before it turns
// the exec background, so the delivery binds the item and hands the exec
// key over. A call running in this process's memory has its item claimed
// here in the same Tx, under the next gen of the exec key: no other
// process can claim it while this one lives. A process that can claim
// nothing (it drains) yields the attempt, and the call is redispatched.
func (c *Writes) background(ctx context.Context, t *roundTx, r ResultWrite) error {
	if r.Deferred == nil {
		return ErrNoDeferred
	}
	a, err := c.toolAttempt(r.ExecLease)
	if err != nil {
		return err
	}
	p, err := toolsapp.EncodeAwait(toolsapp.AwaitPayload{
		Deferred:    *r.Deferred,
		Scope:       toolrt.AwaitScope{Owner: t.w.Owner, Run: t.w.Ref.Run, RunExec: t.w.Exec, Exec: r.Exec},
		Tree:        kernel.TreeID(obs.CorrelationOf(ctx).TreeID),
		TraceParent: obs.TraceParentOf(ctx),
	})
	if err != nil {
		return err
	}
	kind := workdomain.KindName(toolsapp.AwaitKind(*r.Deferred))
	item, _, err := c.s.Work.EnqueueTx(ctx, t.tx, workapp.EnqueueReq{Kind: kind,
		Key: workdomain.DedupeKey(r.Exec), Payload: p})
	if err != nil {
		return err
	}
	err = c.s.Exec.SetDeliveryIn(ctx, c.s.Exec.Unit(t.tx), execapp.SetDeliveryCmd{ID: r.Exec,
		D: execdomain.Background, Item: item, Attempt: a, Handle: r.Deferred.Handle})
	if err != nil {
		return err
	}
	if kind == toolsapp.KindAwaitLocal {
		err = c.s.Claim.In(t.tx, workapp.LocalClaim{Kind: kind, ItemID: item, FenceKey: kernel.ExecFenceKey(r.Exec)})
		if errors.Is(err, workapp.ErrNoLocalSlot) {
			return fmt.Errorf("%w: %w", ErrYield, err)
		}
		if err != nil {
			return err
		}
	} else if c.s.WorldHolds != nil {
		if err := c.acquireBgExecHoldIn(t.tx, r.Exec, r.Deferred.Handle); err != nil {
			return err
		}
	}
	t.l.Add(actdomain.TaskChanged{Branch: t.w.Branch})
	return nil
}

// acquireBgExecHoldIn atomically takes a durable bg_exec hold on the sandbox
// world carrying a backgrounded exec_command inside the handoff Tx so the
// world cannot hibernate while the background process runs.
func (c *Writes) acquireBgExecHoldIn(tx store.Tx, exec kernel.ExecID, handle []byte) error {
	h, err := toolsdomain.DecodeHandle(handle)
	if err != nil || h.Local || h.Machine != "" {
		return nil
	}
	holds := c.s.WorldHolds(tx)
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
	_, err = holds.AcquireHoldIn(worldID, envdomain.Hold{
		WorldID:       worldID,
		HoldKey:       "bg_exec:" + string(exec),
		Kind:          envdomain.HoldBgExec,
		PreventsSleep: true,
		Holder:        "",
		AttemptID:     string(exec),
	})
	if errors.Is(err, store.ErrNotFound) || errors.Is(err, envdomain.ErrWorldReclaimed) {
		return nil
	}
	return err
}

// ask asks the call's question in the round commit (inbox's AskIn) and
// writes its pending ask_user_question event to the root attempt's stream
// when inbox shows it; a mount approval builds its Deferred from the
// approval subject.
func (c *Writes) ask(ctx context.Context, t *roundTx, r ResultWrite) error {
	var d tool.Deferred
	if r.Deferred != nil {
		d = *r.Deferred
	} else {
		var err error
		if d, err = inboxapp.ApprovalDeferred(r.Exec, r.Key.Pos(), r.Approval); err != nil {
			return err
		}
	}
	now := c.s.Clock.Now()
	w, shown, err := c.s.Questions.AskIn(ctx, t.l, now, inboxapp.AskRef{
		Owner: t.w.Owner, Branch: t.w.Branch, RootBranch: t.w.RootBranch, Run: t.w.Ref.Run,
		RootRun: t.w.RootRun, Exec: t.w.Exec, ToolCallID: domain.CallID(r.Key), WireCall: r.WireID, Policy: c.s.Away}, d)
	if err != nil || !shown {
		return err
	}
	ev := inboxapp.QuestionStatusEvent(w.Question, r.WireID, w.Presence, now)
	ev.QuestionID = string(w.Question.ID())
	b, err := inboxapp.StreamEvent(runevent.AskUserQuestionName, ev)
	if err != nil {
		return err
	}
	return t.emit(b)
}

// resultText is the text of a tool result node: its result's, or else
// the text parts after it joined.
func resultText(n wire.Node) string {
	r, _ := n.Result()
	if r.Content != "" || len(n.Parts) < 2 {
		return r.Content
	}
	var b strings.Builder
	for _, p := range n.Parts[1:] {
		if t, ok := p.(wire.Text); ok {
			b.WriteString(t.Text)
		}
	}
	return b.String()
}

// isError: the tool node settles its call with anything but success.
func isError(n wire.Node) bool {
	r, _ := n.Result()
	return r.Status != wire.ToolOK
}
