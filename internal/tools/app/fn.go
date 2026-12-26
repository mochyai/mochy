package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	einotool "github.com/cloudwego/eino/components/tool"
	"github.com/cloudwego/eino/schema"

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
)

var errNoScope = errors.New("tools: called outside the agent loop")

// fn is a plain tool: run gets the Scope and the raw arguments.
type fn struct {
	info   *schema.ToolInfo
	traits tool.Traits
	run    func(ctx context.Context, sc toolrt.Scope, args string) (string, error)
}

func (f fn) Info(context.Context) (*schema.ToolInfo, error) { return f.info, nil }

func (f fn) Traits() tool.Traits { return f.traits }

// InvokableRun runs only with a Scope; without one it does nothing.
func (f fn) InvokableRun(ctx context.Context, args string, opts ...einotool.Option) (string, error) {
	sc, ok := toolrt.ScopeOf(opts...)
	if !ok {
		return "", errNoScope
	}
	return f.run(ctx, sc, args)
}

// decode parses a call's arguments into v.
func decode(args string, v any) error {
	if err := json.Unmarshal([]byte(args), v); err != nil {
		return fmt.Errorf("invalid arguments: %w", err)
	}
	return nil
}

// info builds a tool description; required names the required params.
func info(name, desc string, params map[string]*schema.ParameterInfo, required ...string) *schema.ToolInfo {
	for _, r := range required {
		params[r].Required = true
	}
	return &schema.ToolInfo{Name: name, Desc: desc, ParamsOneOf: toolrt.Params(params)}
}

func str(desc string) *schema.ParameterInfo {
	return &schema.ParameterInfo{Type: schema.String, Desc: desc}
}

// strs is a parameter holding a list of strings.
func strs(desc string) *schema.ParameterInfo {
	return &schema.ParameterInfo{Type: schema.Array, ElemInfo: &schema.ParameterInfo{Type: schema.String}, Desc: desc}
}

func integer(desc string) *schema.ParameterInfo {
	return &schema.ParameterInfo{Type: schema.Integer, Desc: desc}
}

func boolean(desc string) *schema.ParameterInfo {
	return &schema.ParameterInfo{Type: schema.Boolean, Desc: desc}
}

// pure are the traits of a tool that may be rerun on takeover; callers must
// declare ConcurrentSafe explicitly so write tools cannot accidentally opt in.
func pure(group string, concurrent tool.Tri, needs tool.Needs) tool.Traits {
	return tool.Traits{Idempotent: tool.Yes, Yieldable: tool.No, ConcurrentSafe: concurrent, Group: group, Needs: needs}
}

// displayOutcome turns a (text, display, err) tool result into a toolrt.Outcome
// while preserving Catalog.run's exact settle and cancellation semantics.
func displayOutcome(ctx context.Context, text string, disp any, err error) (toolrt.Outcome, error) {
	if err != nil {
		return settle(ctx, err)
	}
	if cerr := context.Cause(ctx); cerr != nil && !stopped(ctx) {
		return toolrt.Outcome{}, cerr
	}
	o := textOutcome(text)
	if disp != nil {
		o.Display = withDisplay(nil, domain.ToolDisplayKey, disp)
	}
	return o, nil
}

var _ einotool.InvokableTool = fn{}
