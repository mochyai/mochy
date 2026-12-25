package app

import (
	"context"
	"slices"

	"github.com/cloudwego/eino/schema"

	"github.com/mochyai/mochy/internal/inject"
	"github.com/mochyai/mochy/internal/msg/wire"
	"github.com/mochyai/mochy/internal/tool"
	"github.com/mochyai/mochy/internal/toolrt"
	"github.com/mochyai/mochy/internal/tools/domain"
)

// updatePlan records full-list or incremental updates to the branch's task list.
// Its committed call and result are the list's only durable record: the loop
// and TodoReminder fold them back from history.
func updatePlan() toolrt.Tool {
	item := &schema.ParameterInfo{Type: schema.Object, SubParams: map[string]*schema.ParameterInfo{
		"content": {Type: schema.String, Required: true,
			Desc: "Short step description (at most ~7 words, no leading numbering)"},
		"status": {Type: schema.String, Required: true, Desc: "Current step state",
			Enum: []string{"pending", "in_progress", "completed"}},
	}}
	return outcomeTool{
		info: info(domain.ToolUpdatePlan, todoPrompt, map[string]*schema.ParameterInfo{
			"todos": {Type: schema.Array, ElemInfo: item,
				Desc: "Full task list to initialize, replace, or clear (pass [] to clear). Mutually exclusive with advance, done, and start."},
			"advance": boolean("Complete the current in_progress step and start the next pending step. Mutually exclusive with todos, done, and start."),
			"done": {Type: schema.Array, ElemInfo: &schema.ParameterInfo{Type: schema.Integer},
				Desc: "1-based step numbers to mark completed. Mutually exclusive with todos and advance."},
			"start": integer("1-based step number to mark in_progress, suspending any other active step. Mutually exclusive with todos and advance."),
		}),
		traits: tool.Traits{
			Idempotent:     tool.Yes,
			Yieldable:      tool.No,
			ConcurrentSafe: tool.No,
			Group:          GroupTodo,
			NoSpill:        true,
		},
		run: func(ctx context.Context, sc toolrt.Scope, args string) (toolrt.Outcome, error) {
			var a domain.TodoArgs
			if err := decode(args, &a); err != nil {
				return settle(ctx, err)
			}
			tr, err := domain.ApplyTodo(sc.Todos, a)
			if err != nil {
				return settle(ctx, err)
			}
			o := textOutcome(domain.FormatTodoResult(tr))
			o.Display = withDisplay(nil, domain.TodoDisplayKey, tr.Display())
			return o, nil
		},
	}
}

// TodoReminder is the inject.Contributor that appends a reminder at a run's
// first call boundary for a todo list the model has neither written nor been
// reminded of for domain.TodoReminderTurnTrigger assistant turns, on runs
// whose active tools include update_plan.
type TodoReminder struct{}

// NewTodoReminder returns the contributor.
func NewTodoReminder() *TodoReminder { return &TodoReminder{} }

// Contribute returns one reminder node at the start of a run when one is
// due, or none.
func (r *TodoReminder) Contribute(ctx context.Context, req inject.Req) ([]wire.Node, error) {
	if !req.FirstOfRun {
		return nil, nil
	}
	if !slices.Contains(req.Tools, domain.ToolUpdatePlan) {
		return nil, nil
	}
	s := r.state(req)
	if !domain.TodoReminderDue(s) {
		return nil, nil
	}
	var text string
	if s.RemindedSinceWrite {
		text = domain.FormatTodoReminderShort()
	} else {
		text = domain.FormatTodoReminder(s.Items)
	}
	return []wire.Node{{Role: wire.RoleInjection,
		Parts: wire.Parts{wire.Text{Text: text}}}}, nil
}

// state folds the run's history, the path the attempt already read.
func (r *TodoReminder) state(req inject.Req) domain.TodoState {
	return domain.FoldTodoEntries(req.Entries, req.SegmentUpTo)
}

var _ inject.Contributor = (*TodoReminder)(nil)
