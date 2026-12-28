// Package tool is the inbox's tool entry: the ask_user_question tool, which
// only encodes an intent, and the render functions the round commit calls
// (Result).
package tool

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/mochyai/mochy/internal/inbox/app"
	"github.com/mochyai/mochy/internal/inbox/domain"
	"github.com/mochyai/mochy/internal/llm"
	"github.com/mochyai/mochy/internal/tool"
	"github.com/mochyai/mochy/internal/toolrt"
)

// Name is the registered name of the question tool.
const Name = "AskUserQuestion"

// Group is the question tool's group. The tool is in every run's set
// (EveryRun), so selecting the group adds nothing; saved configs naming
// it stay valid.
const Group = "interaction"

var (
	// ErrIntentOnly is returned when AskUserQuestion is run as a plain tool;
	// it only encodes an intent.
	ErrIntentOnly = errors.New("inbox: AskUserQuestion only encodes an intent")
	// ErrInvalidIntent is a Deferred that does not carry an inbox question.
	ErrInvalidIntent = app.ErrInvalidIntent
)

// description is the old tool's text; the two windows are filled in.
const description = `Use this tool when you need to ask the user questions during execution. This allows you to:
1. Gather user preferences or requirements
2. Clarify ambiguous instructions
3. Get decisions on implementation choices as you work
4. Offer choices to the user about what direction to take.

Usage notes:
- Users will always be able to select "Other" to provide custom text input
- Use multiSelect: true to allow multiple answers to be selected for a question
- If you recommend a specific option, make that the first option in the list and add "(Recommended)" at the end of the label
- The question waits as long as the user is looking at it. If they are away for %s before starting to answer (or %s after starting), it closes with no answer and you continue on your own judgment`

// AskUser is AskUserQuestion; Policy is the away policy questions are
// asked with, whose windows the description states. Register it once, with the tools
// registry.
type AskUser struct{ Policy domain.AwayPolicy }

var _ toolrt.Intent = AskUser{}

func (AskUser) Traits() tool.Traits {
	return tool.Traits{Idempotent: tool.Yes, Yieldable: tool.No, ConcurrentSafe: tool.No, Group: Group, Defers: tool.DeferQuestion, EveryRun: true}
}

func (t AskUser) Info(context.Context) (*llm.ToolInfo, error) {
	away := t.Policy.AwayTimeout
	if away <= 0 {
		away = domain.DefaultAwayTimeout
	}
	option := &llm.ParameterInfo{Type: llm.Object, SubParams: map[string]*llm.ParameterInfo{
		"label": {Type: llm.String, Required: true, Desc: "The display text for this option that the user will see and select. " +
			"Should be concise (1-5 words) and clearly describe the choice."},
		"description": {Type: llm.String, Required: true, Desc: "Explanation of what this option means or what will happen if chosen. " +
			"Useful for providing context about trade-offs or implications."},
		"preview": {Type: llm.String, Desc: "Optional preview content rendered when this option is focused. " +
			"Use for mockups or code snippets the user needs to compare."},
	}}
	question := &llm.ParameterInfo{Type: llm.Object, SubParams: map[string]*llm.ParameterInfo{
		"question": {Type: llm.String, Required: true, Desc: "The complete question to ask the user. " +
			"Should be clear and specific and end with a question mark."},
		"header": {Type: llm.String, Required: true, Desc: `Very short label displayed as a chip/tag (max 12 chars). ` +
			`Examples: "Auth method", "Library", "Approach".`},
		"options": {Type: llm.Array, ElemInfo: option, Required: true, Desc: "The available choices for this question. " +
			"Must have 2-4 options. Each option should be a distinct and mutually exclusive choice (unless multiSelect is enabled). " +
			"There should be no 'Other' option, that will be provided automatically."},
		"multiSelect": {Type: llm.Boolean, Required: true,
			Desc: "Set to true to allow the user to select multiple options instead of just one."},
	}}
	params := toolrt.Schema(map[string]*llm.ParameterInfo{
		"questions": {Type: llm.Array, ElemInfo: question, Required: true, Desc: "Questions to ask the user (1-4 questions)"},
	})
	// The old schema's counts, which ParameterInfo cannot express; the
	// prompts' validation enforces the same ones.
	questions := params.Properties.Value("questions")
	questions.MinItems, questions.MaxItems = count(1), count(4)
	options := questions.Items.Properties.Value("options")
	options.MinItems, options.MaxItems = count(2), count(4)
	return &llm.ToolInfo{
		Name:        Name,
		Desc:        fmt.Sprintf(description, Duration(away), Duration(max(t.Policy.Engaged(), away))),
		ParamsOneOf: llm.NewParamsOneOfByJSONSchema(params),
	}, nil
}

func count(n uint64) *uint64 { return &n }

// InvokableRun refuses: tools/app calls Intent for an Intent tool.
func (AskUser) InvokableRun(context.Context, string, ...llm.ToolOption) (string, error) {
	return "", ErrIntentOnly
}

// args is the model-facing argument shape; its field names are the tool
// schema above, the old tool's.
type args struct {
	Questions []struct {
		Question    string `json:"question"`
		Header      string `json:"header"`
		MultiSelect bool   `json:"multiSelect"`
		Options     []struct {
			Label       string `json:"label"`
			Description string `json:"description"`
			Preview     string `json:"preview"`
		} `json:"options"`
	} `json:"questions"`
}

func (a args) prompts() []domain.Prompt {
	out := make([]domain.Prompt, len(a.Questions))
	for i, q := range a.Questions {
		p := domain.Prompt{Text: q.Question, Header: q.Header, MultiSelect: q.MultiSelect}
		for _, o := range q.Options {
			p.Options = append(p.Options, domain.Option{Label: o.Label, Description: o.Description, Preview: o.Preview})
		}
		out[i] = p
	}
	return out
}

// Intent validates the prompts and encodes them; it writes nothing. The
// question is asked by inbox/app's AskIn in the round commit.
func (AskUser) Intent(_ context.Context, sc toolrt.Scope, raw string) (tool.Deferred, error) {
	var a args
	if err := json.Unmarshal([]byte(raw), &a); err != nil {
		return tool.Deferred{}, fmt.Errorf("%w: %w", domain.ErrInvalidPrompts, err)
	}
	in := domain.AskIntent{Kind: domain.KindQuestion, Prompts: a.prompts()}
	if err := app.ValidateIntent(in); err != nil {
		return tool.Deferred{}, err
	}
	return app.QuestionDeferred(sc.Exec, sc.Pos, in)
}
