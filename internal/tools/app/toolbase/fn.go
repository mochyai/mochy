package toolbase

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/mochyai/mochy/internal/llm"
	"github.com/mochyai/mochy/internal/tool"
	"github.com/mochyai/mochy/internal/toolrt"
	"github.com/mochyai/mochy/internal/tools/domain"
)

// Groups of the general and built-in tools.
const (
	GroupFS    = domain.GroupFS
	GroupShell = "shell"
	GroupTodo  = "todo"
	GroupWeb   = domain.GroupWeb
	GroupImage = domain.GroupImage

	ToolWebSearch = domain.ToolWebSearch
	ToolWebFetch  = "WebFetch"
)

// ErrNoScope is returned when a tool is invoked directly without a toolrt.Scope.
var ErrNoScope = errors.New("tools: called outside the agent loop")

// fn is a plain tool: run gets the Scope and the raw arguments.
type fn struct {
	info   *llm.ToolInfo
	traits tool.Traits
	run    func(ctx context.Context, sc toolrt.Scope, args string) (string, error)
}

// NewFn builds a plain text-returning toolrt.Tool with private state.
func NewFn(ti *llm.ToolInfo, traits tool.Traits, run func(ctx context.Context, sc toolrt.Scope, args string) (string, error)) toolrt.Tool {
	return fn{info: ti, traits: traits, run: run}
}

func (f fn) Info(context.Context) (*llm.ToolInfo, error) { return f.info, nil }

func (f fn) Traits() tool.Traits { return f.traits }

// InvokableRun runs only with a Scope; without one it does nothing.
func (f fn) InvokableRun(ctx context.Context, args string, opts ...llm.ToolOption) (string, error) {
	sc, ok := toolrt.ScopeOf(opts...)
	if !ok {
		return "", ErrNoScope
	}
	return f.run(ctx, sc, args)
}

var _ llm.InvokableTool = fn{}

// outcomeTool is a tool whose run returns the full toolrt.Outcome.
type outcomeTool struct {
	info   *llm.ToolInfo
	traits tool.Traits
	run    func(ctx context.Context, sc toolrt.Scope, args string) (toolrt.Outcome, error)
}

// NewOutcomeTool builds a toolrt.OutcomeRunner tool with private state.
func NewOutcomeTool(ti *llm.ToolInfo, traits tool.Traits, run func(ctx context.Context, sc toolrt.Scope, args string) (toolrt.Outcome, error)) toolrt.Tool {
	return outcomeTool{info: ti, traits: traits, run: run}
}

func (t outcomeTool) Info(context.Context) (*llm.ToolInfo, error) { return t.info, nil }
func (t outcomeTool) Traits() tool.Traits                         { return t.traits }
func (t outcomeTool) Run(ctx context.Context, sc toolrt.Scope, args string) (toolrt.Outcome, error) {
	return t.run(ctx, sc, args)
}

func (t outcomeTool) InvokableRun(context.Context, string, ...llm.ToolOption) (string, error) {
	return "", errors.New("tools: this tool runs only through the agent loop")
}

var _ toolrt.OutcomeRunner = outcomeTool{}

// Decode parses a call's JSON arguments into v.
func Decode(args string, v any) error {
	if err := json.Unmarshal([]byte(args), v); err != nil {
		return fmt.Errorf("invalid arguments: %w", err)
	}
	return nil
}

// Info builds a tool description; required names the required params.
func Info(name, desc string, params map[string]*llm.ParameterInfo, required ...string) *llm.ToolInfo {
	for _, r := range required {
		params[r].Required = true
	}
	return &llm.ToolInfo{Name: name, Desc: desc, ParamsOneOf: toolrt.Params(params)}
}

// Str returns a string parameter schema.
func Str(desc string) *llm.ParameterInfo {
	return &llm.ParameterInfo{Type: llm.String, Desc: desc}
}

// Strs returns a string-array parameter schema.
func Strs(desc string) *llm.ParameterInfo {
	return &llm.ParameterInfo{Type: llm.Array, ElemInfo: &llm.ParameterInfo{Type: llm.String}, Desc: desc}
}

// Integer returns an integer parameter schema.
func Integer(desc string) *llm.ParameterInfo {
	return &llm.ParameterInfo{Type: llm.Integer, Desc: desc}
}

// Boolean returns a boolean parameter schema.
func Boolean(desc string) *llm.ParameterInfo {
	return &llm.ParameterInfo{Type: llm.Boolean, Desc: desc}
}

// Pure are the traits of a tool that may be rerun on takeover; callers must
// declare ConcurrentSafe explicitly so write tools cannot accidentally opt in.
func Pure(group string, concurrent tool.Tri, needs tool.Needs) tool.Traits {
	return tool.Traits{Idempotent: tool.Yes, Yieldable: tool.No, ConcurrentSafe: concurrent, Group: group, Needs: needs}
}

// DisplayOutcome turns a (text, display, err) tool result into a toolrt.Outcome
// while preserving Catalog.run's exact settle and cancellation semantics.
func DisplayOutcome(ctx context.Context, text, key string, disp any, err error) (toolrt.Outcome, error) {
	if err != nil {
		return Settle(ctx, err)
	}
	if cerr := context.Cause(ctx); cerr != nil && !Stopped(ctx) {
		return toolrt.Outcome{}, cerr
	}
	o := TextOutcome(text)
	if disp != nil && key != "" {
		o.Display = tool.EncodeDisplay(key, disp, tool.MaxDisplayBytes)
	}
	return o, nil
}
