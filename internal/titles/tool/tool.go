// Package tool provides the SetSessionTitle built-in agent tool.
package tool

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/mochyai/mochy/internal/llm"
	"github.com/mochyai/mochy/internal/titles/app"
	"github.com/mochyai/mochy/internal/tool"
	"github.com/mochyai/mochy/internal/toolrt"
	toolsdomain "github.com/mochyai/mochy/internal/tools/domain"
)

// Name is SetSessionTitle's model-facing tool name.
const Name = "SetSessionTitle"

const description = `Update the current conversation's title shown in the session list.

When to use it:
- The user explicitly asks to rename this conversation.
- The conversation has clearly shifted to a new primary subject that the current title no longer represents.

Do not call it routinely on every turn or for brief side questions. Keep the title a short noun phrase (2-5 words in English or ~4-14 characters in CJK) in the user's predominant language, without trailing punctuation or quotes. User-assigned titles are preserved and will not be overwritten.`

var errNoScope = errors.New("SetSessionTitle called without a scope")

// Tool implements SetSessionTitle over svc.
type Tool struct{ svc *app.Service }

// New returns SetSessionTitle wired to svc.
func New(svc *app.Service) Tool { return Tool{svc: svc} }

func (Tool) Traits() tool.Traits {
	return tool.Traits{
		Idempotent:      tool.Yes,
		Yieldable:       tool.No,
		ConcurrentSafe:  tool.Yes,
		Group:           "interaction",
		NoSpill:         true,
		EveryRun:        true,
		MainSessionOnly: true,
	}
}

func (Tool) Info(context.Context) (*llm.ToolInfo, error) {
	return &llm.ToolInfo{
		Name: Name,
		Desc: description,
		ParamsOneOf: toolrt.Params(map[string]*llm.ParameterInfo{
			"title": {
				Type:     llm.String,
				Required: true,
				Desc:     "Short noun-phrase title for this conversation in the user's predominant language (no trailing period or quotes).",
			},
		}),
	}, nil
}

func (t Tool) InvokableRun(ctx context.Context, raw string, opts ...llm.ToolOption) (string, error) {
	sc, ok := toolrt.ScopeOf(opts...)
	if !ok || sc.Owner == "" || sc.Branch == "" {
		return "", errNoScope
	}
	var args struct {
		Title string `json:"title"`
	}
	if err := json.Unmarshal([]byte(toolsdomain.CallArgs(raw)), &args); err != nil {
		return "", fmt.Errorf("invalid %s arguments: %w", Name, err)
	}
	res, err := t.svc.SetByTool(ctx, sc.Owner, sc.Branch, args.Title)
	if err != nil {
		return "", err
	}
	b, err := json.Marshal(res)
	if err != nil {
		return "", err
	}
	return string(b), nil
}
