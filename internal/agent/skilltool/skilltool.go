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

var errNoScope = errors.New("skilltool: called without a scope")

// Tool is activate_skill. Its ToolInfo is completely static so the tools[]
// prefix stays byte-stable across skill catalog updates.
type Tool struct {
	activate *app.ActivateSkill
}

var _ toolrt.Tool = Tool{}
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

// InvokableRun activates the named skill for the Scope's owner. Every
// failure is an error, which the dispatch layer turns into an error result.
func (t Tool) InvokableRun(ctx context.Context, args string, opts ...einotool.Option) (string, error) {
	sc, ok := toolrt.ScopeOf(opts...)
	if !ok {
		return "", errNoScope
	}
	var in struct {
		Name string `json:"name"`
	}
	if err := json.Unmarshal([]byte(args), &in); err != nil {
		return "", fmt.Errorf("invalid arguments: %w", err)
	}
	if in.Name == "" {
		return "", errors.New("name is required")
	}
	a, err := t.activate.Load(ctx, sc.Owner, sc.Selection, domain.SkillName(in.Name))
	switch {
	case errors.Is(err, domain.ErrUnknownSkill):
		return "", fmt.Errorf("skill %q not found: %w", in.Name, err)
	case err != nil:
		return "", err
	}
	return Content(a), nil
}

// Content wraps an activated skill for the model.
func Content(a app.Activation) string {
	return app.FormatSkillContent(a)
}
