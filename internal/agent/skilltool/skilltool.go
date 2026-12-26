// Package skilltool is the activate_skill tool: it loads the live full
// instructions of a skill selected in the run's Selection.Skills allowlist.
package skilltool

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	einotool "github.com/cloudwego/eino/components/tool"
	"github.com/cloudwego/eino/schema"

	"github.com/mochyai/mochy/internal/agent/app"
	"github.com/mochyai/mochy/internal/agent/domain"
	"github.com/mochyai/mochy/internal/tool"
	"github.com/mochyai/mochy/internal/toolrt"
)

// Name is the tool's model-facing name.
const Name = "activate_skill"

const maxSkillDisplayBytes = 32 << 10

var errNoScope = errors.New("skilltool: called without a scope")

type skillDisplay struct {
	Kind      string   `json:"kind"`
	Target    string   `json:"target"`
	Directory string   `json:"directory,omitempty"`
	HasBundle bool     `json:"has_bundle,omitempty"`
	Resources []string `json:"resources,omitempty"`
	Truncated bool     `json:"truncated,omitempty"`
}

// Tool is activate_skill. Its ToolInfo is completely static so the tools[]
// prefix stays byte-stable across skill catalog updates.
type Tool struct {
	activate *app.ActivateSkill
}

var _ toolrt.Tool = Tool{}
var _ toolrt.OutcomeRunner = Tool{}
var _ einotool.InvokableTool = Tool{}

func New(a *app.ActivateSkill) Tool { return Tool{activate: a} }

func (Tool) Traits() tool.Traits {
	return tool.Traits{Idempotent: tool.Yes, Yieldable: tool.No, ConcurrentSafe: tool.Yes, Group: tool.GroupSkills}
}

func (Tool) Info(context.Context) (*schema.ToolInfo, error) {
	return &schema.ToolInfo{
		Name: Name,
		Desc: "Load the full instructions for a skill by name. See the available skills listed in the conversation context.",
		ParamsOneOf: toolrt.Params(map[string]*schema.ParameterInfo{
			"name": {Type: schema.String, Desc: "The name of the skill to activate", Required: true},
		}),
	}, nil
}

func (t Tool) load(ctx context.Context, sc toolrt.Scope, args string) (app.Activation, error) {
	var in struct {
		Name string `json:"name"`
	}
	if err := json.Unmarshal([]byte(args), &in); err != nil {
		return app.Activation{}, fmt.Errorf("invalid arguments: %w", err)
	}
	if in.Name == "" {
		return app.Activation{}, errors.New("name is required")
	}
	a, err := t.activate.Load(ctx, sc.Owner, sc.Selection, domain.SkillName(in.Name))
	switch {
	case errors.Is(err, domain.ErrUnknownSkill):
		return app.Activation{}, fmt.Errorf("skill %q not found: %w", in.Name, err)
	case err != nil:
		return app.Activation{}, err
	}
	return a, nil
}

// Run activates the named skill and attaches structured tool_display metadata
// without importing internal/tools/domain.
func (t Tool) Run(ctx context.Context, sc toolrt.Scope, args string) (toolrt.Outcome, error) {
	if ctx.Err() != nil {
		return toolrt.Outcome{}, context.Cause(ctx)
	}
	a, err := t.load(ctx, sc, args)
	if cause := context.Cause(ctx); cause != nil && ctx.Err() != nil {
		return toolrt.Outcome{}, cause
	}
	if err != nil {
		return toolrt.ErrorOutcome(err), nil
	}
	return toolrt.Outcome{
		Result:  &schema.ToolResult{Parts: []schema.ToolOutputPart{{Type: schema.ToolPartTypeText, Text: Content(a)}}},
		Display: encodeSkillDisplay(a),
	}, nil
}

// InvokableRun activates the named skill for the Scope's owner. Every
// failure is an error, which the dispatch layer turns into an error result.
func (t Tool) InvokableRun(ctx context.Context, args string, opts ...einotool.Option) (string, error) {
	sc, ok := toolrt.ScopeOf(opts...)
	if !ok {
		return "", errNoScope
	}
	a, err := t.load(ctx, sc, args)
	if err != nil {
		return "", err
	}
	return Content(a), nil
}

func encodeSkillDisplay(a app.Activation) json.RawMessage {
	d := skillDisplay{
		Kind:      "skill",
		Target:    string(a.Name),
		Directory: a.BasePath,
		HasBundle: a.BasePath != "" || len(a.Resources) > 0,
		Resources: a.Resources,
	}
	b, err := json.Marshal(d)
	if err != nil {
		return nil
	}
	if len(b) > maxSkillDisplayBytes && len(a.Resources) > 0 {
		lo, hi := 0, len(a.Resources)
		for lo < hi {
			mid := lo + (hi-lo+1)/2
			cp := d
			cp.Resources = a.Resources[:mid]
			cp.Truncated = mid < len(a.Resources)
			cb, cerr := json.Marshal(cp)
			if cerr == nil && len(cb) <= maxSkillDisplayBytes {
				lo = mid
			} else {
				hi = mid - 1
			}
		}
		d.Resources = a.Resources[:lo]
		d.Truncated = lo < len(a.Resources)
	}
	final, err := json.Marshal(d)
	if err != nil || len(final) > maxSkillDisplayBytes {
		return nil
	}
	out, err := json.Marshal(map[string]json.RawMessage{"tool_display": final})
	if err != nil {
		return nil
	}
	return out
}

// Content wraps an activated skill for the model.
func Content(a app.Activation) string {
	return app.FormatSkillContent(a)
}
