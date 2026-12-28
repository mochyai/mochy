// Package skilltool is the activate_skill tool: it loads the live full
// instructions of a skill selected in the run's Selection.Skills allowlist.
package skilltool

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/mochyai/mochy/internal/agent/app"
	"github.com/mochyai/mochy/internal/agent/domain"
	"github.com/mochyai/mochy/internal/llm"
	"github.com/mochyai/mochy/internal/tool"
	"github.com/mochyai/mochy/internal/toolrt"
)

// Name is the tool's model-facing name.
const Name = "activate_skill"

var errNoScope = errors.New("skilltool: called without a scope")

type skillDisplay struct {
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
var _ llm.InvokableTool = Tool{}

func New(a *app.ActivateSkill) Tool { return Tool{activate: a} }

func (Tool) Traits() tool.Traits {
	return tool.Traits{Idempotent: tool.Yes, Yieldable: tool.No, ConcurrentSafe: tool.Yes, Group: tool.GroupSkills}
}

func (Tool) Info(context.Context) (*llm.ToolInfo, error) {
	return &llm.ToolInfo{
		Name: Name,
		Desc: "Load the full instructions for a skill by name. See the available skills listed in the conversation context.",
		ParamsOneOf: toolrt.Params(map[string]*llm.ParameterInfo{
			"name": {Type: llm.String, Desc: "The name of the skill to activate", Required: true},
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

// Run activates the named skill and attaches structured "skill" display
// metadata without importing internal/tools/domain.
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
		Result:  &llm.ToolResult{Parts: []llm.ToolOutputPart{{Type: llm.ToolPartTypeText, Text: Content(a)}}},
		Display: encodeSkillDisplay(a),
	}, nil
}

// InvokableRun activates the named skill for the Scope's owner. Every
// failure is an error, which the dispatch layer turns into an error result.
func (t Tool) InvokableRun(ctx context.Context, args string, opts ...llm.ToolOption) (string, error) {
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
		Target:    string(a.Name),
		Directory: a.BasePath,
		HasBundle: a.BasePath != "" || len(a.Resources) > 0,
		Resources: a.Resources,
	}
	if len(a.Resources) > 0 {
		n := tool.FitDisplayPrefix(len(a.Resources), tool.MaxDisplayBytes, func(n int) any {
			cp := d
			cp.Resources = a.Resources[:n]
			cp.Truncated = n < len(a.Resources)
			return cp
		})
		d.Resources = a.Resources[:n]
		d.Truncated = n < len(a.Resources)
	}
	return tool.EncodeDisplay("skill", d, tool.MaxDisplayBytes)
}

// Content wraps an activated skill for the model.
func Content(a app.Activation) string {
	return app.FormatSkillContent(a)
}
