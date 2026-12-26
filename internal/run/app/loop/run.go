package loop

import (
	"context"
	"errors"
	"fmt"
	"io"

	einomodel "github.com/cloudwego/eino/components/model"
	"github.com/cloudwego/eino/schema"

	modelapp "github.com/mochyai/mochy/internal/model/app"
	modeldomain "github.com/mochyai/mochy/internal/model/domain"
	domain "github.com/mochyai/mochy/internal/run/domain/loop"
	"github.com/mochyai/mochy/internal/runevent"
	toolsdomain "github.com/mochyai/mochy/internal/tools/domain"
)

// roundSession holds a bound model route across consecutive rounds of an
// attempt while the compiled tool set remains unchanged.
type roundSession struct {
	bound     modelapp.Bound
	cur       einomodel.BaseChatModel
	toolsHash [32]byte
}

func (s *roundSession) close() *roundSession {
	if s != nil && s.bound.Release != nil {
		s.bound.Release()
	}
	return nil
}

type streamErrKind int

const (
	streamErrNone streamErrKind = iota
	streamErrModel
	streamErrLocal
)

// runRound executes one model round and its tool batch directly on sess
// without any external agent/runner wrapper: materialize once, stream with
// failover, commit the round barrier, then dispatch committed tool calls
// under the segmented barrier. It returns rebind=true when the caller must
// release sess before issuing the next model call (salvage NextRoute or cut
// round).
func (a *attempt) runRound(ctx context.Context, sess *roundSession, plan *domain.CompiledPlan) (rebind bool, err error) {
	defer a.endBatch()
	declared := make(map[string]bool, len(plan.Tools))
	for _, snap := range plan.Tools {
		declared[snap.Name] = true
	}

	a.mu.Lock()
	msgs, oversized, projected, err := a.materializeProjected(plan, sess.bound.LinksImages, false)
	if err == nil {
		if !a.isPureImage() {
			a.checkPrefix(ctx, plan, projected)
		}
		a.openRound()
		a.oversized = oversized
	}
	a.mu.Unlock()
	if err != nil {
		return false, err
	}

	reply, nextCur, errKind, serr := a.callModelStream(ctx, sess.bound, sess.cur, msgs, true)
	sess.cur = nextCur
	if serr != nil {
		// Only upstream model failures may commit a salvaged stream prefix;
		// local persistence/cancel/concat errors must never be masked.
		if errKind == streamErrModel && ctx.Err() == nil && sess.bound.TakeSalvage != nil {
			if sv := sess.bound.TakeSalvage(); sv != nil {
				fb, cerr := a.commitSalvaged(ctx, sv, nil)
				if fb != nil {
					a.Switched(*fb)
				}
				return true, cerr
			}
		}
		return false, serr
	}
	if ctx.Err() != nil {
		return false, context.Cause(ctx)
	}

	committed, err := a.commitRound(ctx, reply, sess.bound.TakeSalvage, sess.bound.TakeRouteClear)
	if committed.fb != nil {
		a.Switched(*committed.fb)
	}
	if err != nil {
		return committed.kind == commitSalvagedRebind, err
	}
	if committed.kind == commitCut {
		return true, nil
	}
	rebind = committed.kind == commitSalvagedRebind
	out := committed.out
	if out == nil || len(out.ToolCalls) == 0 {
		return rebind, nil
	}

	policy, err := a.resolvePathPolicy(ctx)
	if err != nil {
		return rebind, fmt.Errorf("resolve path policy: %w", err)
	}
	a.mu.Lock()
	// The batch opens before its executions are taken, so a send-now
	// moves a call still starting too.
	a.sendNow = a.d.batches.begin(a.spec.Exec, a.spec.Lease.Gen)
	keys := make([]domain.CallKey, len(out.ToolCalls))
	for i := range out.ToolCalls {
		keys[i] = domain.CallKey{Node: a.view.LastNode, Ordinal: i}
	}
	err = a.prepare(ctx, keys, declared, policy)
	a.mu.Unlock()
	if err != nil {
		return rebind, err
	}
	return rebind, a.runAll(ctx, keys)
}

// callModelStream streams one model call on cur (which already has tools bound
// via WithTools), driving b.Failover on model errors while keeping local
// persistence/cancel errors strictly separate from retry/salvage decisions.
func (a *attempt) callModelStream(
	ctx context.Context,
	b modelapp.Bound,
	cur einomodel.BaseChatModel,
	msgs []*schema.Message,
	show bool,
) (*schema.Message, einomodel.BaseChatModel, streamErrKind, error) {
	curMsgs := msgs
	var failovers uint
	for {
		out, partial, kind, err := a.streamOnce(ctx, cur, curMsgs, show)
		if err == nil {
			return out, cur, streamErrNone, nil
		}
		if kind != streamErrModel || ctx.Err() != nil {
			return nil, cur, kind, err
		}
		f := b.Failover
		if f == nil || f.ShouldFailover == nil || f.GetFailoverModel == nil || f.MaxRetries == 0 || failovers >= f.MaxRetries {
			return nil, cur, streamErrModel, err
		}
		if !f.ShouldFailover(ctx, partial, err) {
			return nil, cur, streamErrModel, err
		}
		failovers++
		fc := &modelapp.FailoverContext{
			FailoverAttempt:   failovers,
			InputMessages:     msgs,
			LastOutputMessage: partial,
			LastErr:           err,
		}
		next, nextMsgs, ferr := f.GetFailoverModel(ctx, fc)
		if ferr != nil {
			return nil, cur, streamErrLocal, ferr
		}
		if next == nil {
			return nil, cur, streamErrLocal, fmt.Errorf("loop: failover returned nil model at attempt %d", failovers)
		}
		cur = next
		if nextMsgs != nil {
			curMsgs = nextMsgs
		}
	}
}

// streamOnce reads one streaming attempt to EOF without extra stream copies.
// Errors from cur.Stream or sr.Recv are classified as streamErrModel; errors
// from local restartRound persistence or message concatenation are
// streamErrLocal so they never trigger failover or salvage.
func (a *attempt) streamOnce(
	ctx context.Context,
	cur einomodel.BaseChatModel,
	msgs []*schema.Message,
	show bool,
) (*schema.Message, *schema.Message, streamErrKind, error) {
	if show {
		a.holdThought()
	}
	sr, err := cur.Stream(ctx, msgs)
	if err != nil {
		return nil, nil, streamErrModel, err
	}
	defer sr.Close()
	if show {
		if err := a.restartRound(ctx); err != nil {
			return nil, nil, streamErrLocal, err
		}
	}
	var chunks []*schema.Message
	for {
		c, err := sr.Recv()
		if err == io.EOF {
			break
		}
		if err != nil {
			var partial *schema.Message
			if len(chunks) > 0 {
				p, cerr := schema.ConcatMessages(chunks)
				if cerr != nil {
					return nil, nil, streamErrLocal, cerr
				}
				partial = p
			}
			return nil, partial, streamErrModel, err
		}
		if c == nil {
			continue
		}
		if show {
			c = a.chunk(c)
		}
		chunks = append(chunks, c)
	}
	if len(chunks) == 0 {
		return &schema.Message{}, nil, streamErrNone, nil
	}
	out, err := schema.ConcatMessages(chunks)
	if err != nil {
		return nil, nil, streamErrLocal, err
	}
	return out, nil, streamErrNone, nil
}

// callSpec is a model call of the attempt for purpose: the run's model,
// lineage and lease, its retries and switches announced on the stream.
func (a *attempt) callSpec(purpose string) modelapp.CallSpec {
	pullHint := ""
	if purpose != PurposeCompaction && !a.isPureImage() && a.hasCloudPull() {
		pullHint = fmt.Sprintf("use %s with the attachment:/ URI above to inspect or crop the lossless original", toolsdomain.ToolCopy)
	}
	return modelapp.CallSpec{Owner: a.spec.Owner, Tree: a.spec.Tree, Branch: a.spec.Branch,
		Run: a.spec.Run, Root: a.spec.RootRun, Parent: a.spec.ParentRun, RunExec: a.spec.Exec, Lease: a.spec.Lease,
		Admit: a.spec.AdmitKey, Purpose: purpose, Model: modeldomain.ModelID(a.spec.Config.Model),
		Thinking: a.spec.Config.Thinking, AllowSalvage: purpose == PurposeRun, ImageParams: a.spec.Config.ImageParams,
		AttachmentPullHint: pullHint, SuppressImageNotes: purpose == PurposeCompaction, Notices: a}
}

// isModelFailure reports a model error the model context gave up on.
func isModelFailure(err error) (ModelFailure, bool) {
	var mf ModelFailure
	if errors.As(err, &mf) {
		return mf, true
	}
	return nil, false
}

// Retried sends run_retry for model's retry of a request on its channel;
// the model calls it outside mu.
func (a *attempt) Retried(r modelapp.Retry) {
	a.notice(RunRetryName, RetryNotice{Reason: r.Reason, Phase: r.Phase, Attempt: r.Attempt, MaxRetries: r.MaxRetries,
		Switchable: r.Switchable, Channel: r.Channel.Name, ProviderID: r.Channel.Key, Error: errorText(r.Err),
		DelayMs: r.Delay.Milliseconds()})
}

// Switched sends provider_fallback for model's move to another channel;
// the model calls it outside mu.
func (a *attempt) Switched(f modelapp.Fallback) {
	a.notice(ProviderFallbackName, FallbackNotice{FromProviderID: f.From.Key, FromProviderName: f.From.Name,
		FromModel: f.From.Upstream, ToProviderID: f.To.Key, ToProviderName: f.To.Name, ToModel: f.To.Upstream,
		Reason: string(f.Reason), Attempt: f.Attempt, Error: errorText(f.Err)})
}

func (a *attempt) notice(name string, v any) {
	ev, err := runevent.NewCustom(name, v)
	if err != nil {
		a.d.log.Warn("notice not encodable; not sent", "name", name, "run", a.spec.Run, "err", err)
		return
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	a.emit(ev)
}

// errorText is a model failure's text as the run would end with it, so a
// retry, a switch, the stop and the run's error read alike; "" for none.
func errorText(err error) string {
	if err == nil {
		return ""
	}
	if mf, ok := isModelFailure(err); ok {
		return domain.FailureText(mf.FailureKind(), "", causeText(err))
	}
	return causeText(err)
}
