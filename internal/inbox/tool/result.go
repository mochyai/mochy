package tool

import (
	"github.com/mochyai/mochy/internal/inbox/app"
	"github.com/mochyai/mochy/internal/inbox/domain"
	"github.com/mochyai/mochy/internal/llm"
	"github.com/mochyai/mochy/internal/toolrt"
)

// Result renders q concluded with o as the tool call's result; ok is false
// while it is Pending (o is zero). An approval that did not grant, and a
// question that got no answer because its run ended, are error results:
// the guarded call did not happen.
func Result(q domain.Question, o domain.Outcome) (toolrt.Outcome, bool) {
	if o.Pending() {
		return toolrt.Outcome{}, false
	}
	text, isErr := app.Text(q, o)
	return toolrt.Outcome{
		Result:  &llm.ToolResult{Parts: []llm.ToolOutputPart{{Type: llm.ToolPartTypeText, Text: text}}},
		IsError: isErr,
	}, true
}

// The question's renderings live in inbox/app, where run's transactions
// call them; the tool reads them from there.
var (
	Text             = app.Text
	Duration         = app.Duration
	Card             = app.Card
	Display          = app.Display
	ApprovalDeferred = app.ApprovalDeferred
)

// CardKey is the tool display key of the question card.
const CardKey = app.CardKey
