package loop

import (
	"context"
	"fmt"

	"github.com/cloudwego/eino/adk"
	einomodel "github.com/cloudwego/eino/components/model"
	einotool "github.com/cloudwego/eino/components/tool"
	"github.com/cloudwego/eino/schema"

	modelapp "github.com/mochyai/mochy/internal/model/app"
	modeldomain "github.com/mochyai/mochy/internal/model/domain"
	domain "github.com/mochyai/mochy/internal/run/domain/loop"
	"github.com/mochyai/mochy/internal/toolrt"
)

// loop is the attempt's only eino handler (D-int-65). eino orchestrates;
// the hooks keep the barrier, the parking and every commit.
type loop struct {
	*adk.BaseChatModelAgentMiddleware
	a              *attempt
	initial        *domain.CompiledPlan
	toolsHash      [32]byte
	declared       map[string]bool
	takeSalvage    func() *modelapp.Salvage
	takeRouteClear func() *modeldomain.RouteState
	// linksImages is the bound model's LinksImages.
	linksImages bool
}

// BeforeModelRewriteState consumes the already-compiled initial plan on the
// first iteration of an agent run (avoiding a second boundary pass), and runs
// boundary() on subsequent iterations, returning errToolsChanged when the
// compiled tool declarations changed.
func (l *loop) BeforeModelRewriteState(ctx context.Context, st *adk.ChatModelAgentState, _ *adk.ModelContext) (context.Context, *adk.ChatModelAgentState, error) {
	a := l.a
	a.endBatch()
	var plan *domain.CompiledPlan
	if l.initial != nil {
		plan, l.initial = l.initial, nil
	} else {
		s, nextPlan, err := a.boundary(ctx)
		if err != nil {
			return ctx, st, err
		}
		switch s.Kind {
		case domain.StepPark:
			return ctx, st, ErrPark
		case domain.StepFinish:
			return ctx, st, errFinished
		case domain.StepCompact:
			return ctx, st, errCompactNeeded
		}
		if nextPlan.ToolsHash != l.toolsHash {
			a.mu.Lock()
			a.nextPlan = nextPlan
			a.mu.Unlock()
			return ctx, st, errToolsChanged
		}
		plan = nextPlan
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	msgs, oversized, projected, err := a.materializeProjected(plan, l.linksImages, false)
	if err != nil {
		return ctx, st, err
	}
	if !a.isPureImage() {
		a.checkPrefix(ctx, plan, projected)
	}
	a.openRound()
	a.oversized = oversized
	st.Messages = msgs
	return ctx, st, nil
}

// AfterModelRewriteState is the round barrier: the response is committed,
// and its executions taken, before eino may dispatch a call of it. A round
// cut short ends the agent with errFinished, its calls undispatched.
func (l *loop) AfterModelRewriteState(ctx context.Context, st *adk.ChatModelAgentState, _ *adk.ModelContext) (context.Context, *adk.ChatModelAgentState, error) {
	a := l.a
	out, fb, err := a.commitRound(ctx, st.Messages[len(st.Messages)-1], l.takeSalvage, l.takeRouteClear)
	if fb != nil {
		a.Switched(*fb)
	}
	if err != nil {
		return ctx, st, err
	}
	st.Messages[len(st.Messages)-1] = out
	var policy *toolrt.PathPolicy
	if len(out.ToolCalls) > 0 {
		if policy, err = a.resolvePathPolicy(ctx); err != nil {
			return ctx, st, fmt.Errorf("resolve path policy: %w", err)
		}
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if len(out.ToolCalls) > 0 {
		// The batch opens before its executions are taken, so a send-now
		// moves a call still starting too.
		a.sendNow = a.d.batches.begin(a.spec.Exec, a.spec.Lease.Gen)
	}
	keys := make([]domain.CallKey, len(out.ToolCalls))
	for i := range out.ToolCalls {
		keys[i] = domain.CallKey{Node: a.view.LastNode, Ordinal: i}
	}
	return ctx, st, a.prepare(ctx, keys, l.declared, policy)
}

func (l *loop) WrapModel(_ context.Context, m einomodel.BaseChatModel, _ *adk.ModelContext) (einomodel.BaseChatModel, error) {
	return &teeModel{inner: m, a: l.a}, nil
}

func (l *loop) invoke(ctx context.Context, t *adk.ToolContext) (string, error) {
	l.a.mu.Lock()
	k, ok := l.a.byWire[t.CallID]
	l.a.mu.Unlock()
	if !ok {
		return "", fmt.Errorf("%w: %q", domain.ErrUnknownToolCall, t.CallID)
	}
	return l.a.runCall(ctx, k)
}

func (l *loop) WrapInvokableToolCall(_ context.Context, _ adk.InvokableToolCallEndpoint, t *adk.ToolContext) (adk.InvokableToolCallEndpoint, error) {
	return func(ctx context.Context, _ string, _ ...einotool.Option) (string, error) {
		return l.invoke(ctx, t)
	}, nil
}

func (l *loop) WrapStreamableToolCall(_ context.Context, _ adk.StreamableToolCallEndpoint, t *adk.ToolContext) (adk.StreamableToolCallEndpoint, error) {
	return func(ctx context.Context, _ string, _ ...einotool.Option) (*schema.StreamReader[string], error) {
		s, err := l.invoke(ctx, t)
		if err != nil {
			return nil, err
		}
		return schema.StreamReaderFromArray([]string{s}), nil
	}, nil
}

func (l *loop) WrapEnhancedInvokableToolCall(_ context.Context, _ adk.EnhancedInvokableToolCallEndpoint, t *adk.ToolContext) (adk.EnhancedInvokableToolCallEndpoint, error) {
	return func(ctx context.Context, _ *schema.ToolArgument, _ ...einotool.Option) (*schema.ToolResult, error) {
		s, err := l.invoke(ctx, t)
		return textResult(s), err
	}, nil
}

func (l *loop) WrapEnhancedStreamableToolCall(_ context.Context, _ adk.EnhancedStreamableToolCallEndpoint, t *adk.ToolContext) (adk.EnhancedStreamableToolCallEndpoint, error) {
	return func(ctx context.Context, _ *schema.ToolArgument, _ ...einotool.Option) (*schema.StreamReader[*schema.ToolResult], error) {
		s, err := l.invoke(ctx, t)
		if err != nil {
			return nil, err
		}
		return schema.StreamReaderFromArray([]*schema.ToolResult{textResult(s)}), nil
	}, nil
}

func textResult(s string) *schema.ToolResult {
	return &schema.ToolResult{Parts: []schema.ToolOutputPart{{Type: schema.ToolPartTypeText, Text: s}}}
}
