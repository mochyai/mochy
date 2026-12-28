package app

import (
	"context"
	"errors"
	"fmt"

	"github.com/mochyai/mochy/internal/llm"
)

// InternalMaxIterations bounds an internal agent run's model rounds so
// background maintenance cannot loop forever.
const InternalMaxIterations = 200

// ErrExceedMaxIterations is returned when a non-direct internal run reaches
// InternalMaxIterations without completing. Its message matches the session
// loop's budget cause check.
var ErrExceedMaxIterations = errors.New("exceeds max iterations")

// InternalRun is a model run outside any conversation: the system's own
// work on an owner's behalf, with exactly the instruction, tools and
// request parameters it is given. It inherits no preset, persona, memory,
// skills, question tool, delegation or background tools. Spec.Purpose
// names it in usage; Spec.Lease fences its usage rows.
type InternalRun struct {
	Spec        CallSpec
	Instruction string
	Tools       []llm.BaseTool
	// Direct makes one model call instead of an agent loop; it takes no
	// tools.
	Direct bool
}

// ErrDirectWithTools is a direct internal call given tools.
var ErrDirectWithTools = errors.New("model: a direct internal call takes no tools")

// RunInternal runs r on the owner's model route, with the candidate order,
// retries, failover and usage of a run's call, and returns the reply
// messages. When it returns, no tool of the run is still executing.
func (rt *Router) RunInternal(ctx context.Context, messages []*llm.Message, r InternalRun) ([]*llm.Message, error) {
	if r.Direct && len(r.Tools) > 0 {
		return nil, ErrDirectWithTools
	}
	b, err := rt.Bind(ctx, r.Spec)
	if err != nil {
		return nil, fmt.Errorf("bind model: %w", err)
	}
	if b.Release != nil {
		defer b.Release()
	}

	// Never mutate the caller's slice.
	conv := make([]*llm.Message, 0, len(messages)+1)
	if r.Instruction != "" {
		conv = append(conv, llm.SystemMessage(r.Instruction))
	}
	conv = append(conv, messages...)

	var cur llm.BaseChatModel = b.Model
	var byName map[string]llm.InvokableTool
	if !r.Direct && len(r.Tools) > 0 {
		infos := make([]*llm.ToolInfo, 0, len(r.Tools))
		byName = make(map[string]llm.InvokableTool, len(r.Tools))
		for _, t := range r.Tools {
			if t == nil {
				return nil, errors.New("model: internal run received nil tool")
			}
			info, err := t.Info(ctx)
			if err != nil {
				return nil, fmt.Errorf("tool info: %w", err)
			}
			if info == nil || info.Name == "" {
				return nil, errors.New("model: internal run tool has no name")
			}
			if _, dup := byName[info.Name]; dup {
				return nil, fmt.Errorf("model: duplicate internal tool %q", info.Name)
			}
			inv, ok := t.(llm.InvokableTool)
			if !ok {
				return nil, fmt.Errorf("model: internal tool %q is not invokable", info.Name)
			}
			infos = append(infos, info)
			byName[info.Name] = inv
		}
		bound, err := b.Model.WithTools(infos)
		if err != nil {
			return nil, fmt.Errorf("bind internal tools: %w", err)
		}
		cur = bound
	}

	limit := InternalMaxIterations
	if r.Direct {
		limit = 1
	}
	var out []*llm.Message
	for iter := 0; ; iter++ {
		if iter >= limit {
			return nil, ErrExceedMaxIterations
		}
		msg, nextCur, err := generateWithFailover(ctx, cur, b.Failover, conv)
		if err != nil {
			return nil, err
		}
		cur = nextCur
		if msg == nil {
			return nil, errors.New("model: internal run returned no reply")
		}
		out = append(out, msg)
		if r.Direct || len(msg.ToolCalls) == 0 {
			return out, nil
		}
		// Stop before executing dead-end tools whose output no model round will see.
		if iter+1 >= limit {
			return nil, ErrExceedMaxIterations
		}
		conv = append(conv, msg)
		for _, tc := range msg.ToolCalls {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			tool, ok := byName[tc.Function.Name]
			if !ok {
				return nil, fmt.Errorf("model: unknown internal tool %q", tc.Function.Name)
			}
			res, err := invokeInternalTool(ctx, tc.Function.Name, tool, tc.Function.Arguments)
			if err != nil {
				return nil, err
			}
			tm := llm.ToolMessage(res, tc.ID, llm.WithToolName(tc.Function.Name))
			conv = append(conv, tm)
			out = append(out, tm)
		}
	}
}

func generateWithFailover(ctx context.Context, cur llm.BaseChatModel, f *ModelFailover, msgs []*llm.Message) (*llm.Message, llm.BaseChatModel, error) {
	var failovers uint
	for {
		msg, err := generateSafe(ctx, cur, msgs)
		if err == nil {
			return msg, cur, nil
		}
		if ctx.Err() != nil {
			return nil, cur, err
		}
		if f == nil || f.ShouldFailover == nil || f.Next == nil || !f.ShouldFailover(ctx, msg, err) {
			return nil, cur, err
		}
		failovers++
		next, ferr := f.Next(ctx, failovers, err)
		if ferr != nil {
			return nil, cur, ferr
		}
		if next == nil {
			return nil, cur, fmt.Errorf("model: failover returned nil model at attempt %d", failovers)
		}
		cur = next
	}
}

func generateSafe(ctx context.Context, cur llm.BaseChatModel, msgs []*llm.Message) (msg *llm.Message, err error) {
	defer func() {
		if p := recover(); p != nil {
			err = fmt.Errorf("model: adapter panicked: %v", p)
		}
	}()
	return cur.Generate(ctx, msgs)
}

func invokeInternalTool(ctx context.Context, name string, t llm.InvokableTool, args string) (res string, err error) {
	defer func() {
		if p := recover(); p != nil {
			err = fmt.Errorf("model: internal tool %q panicked: %v", name, p)
		}
	}()
	return t.InvokableRun(ctx, args)
}
