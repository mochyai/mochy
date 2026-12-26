package app

import (
	"context"
	"slices"

	"github.com/cloudwego/eino/schema"

	"github.com/mochyai/mochy/internal/msg/wire"
	"github.com/mochyai/mochy/internal/tool"
	"github.com/mochyai/mochy/internal/toolrt"
	"github.com/mochyai/mochy/internal/tools/app/toolbase"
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
	return toolbase.NewOutcomeTool(
		toolbase.Info(domain.ToolUpdatePlan, todoPrompt, map[string]*schema.ParameterInfo{
			"todos": {Type: schema.Array, ElemInfo: item,
				Desc: "Full task list to initialize, replace, or clear (pass [] to clear). Mutually exclusive with advance, done, and start."},
			"advance": toolbase.Boolean("Complete the current in_progress step and start the next pending step. Mutually exclusive with todos, done, and start."),
			"done": {Type: schema.Array, ElemInfo: &schema.ParameterInfo{Type: schema.Integer},
				Desc: "1-based step numbers to mark completed. Mutually exclusive with todos and advance."},
			"start": toolbase.Integer("1-based step number to mark in_progress, suspending any other active step. Mutually exclusive with todos and advance."),
		}),
		tool.Traits{
			Idempotent:     tool.Yes,
			Yieldable:      tool.No,
			ConcurrentSafe: tool.No,
			Group:          GroupTodo,
			NoSpill:        true,
		},
		func(ctx context.Context, sc toolrt.Scope, args string) (toolrt.Outcome, error) {
			var a domain.TodoArgs
			if err := toolbase.Decode(args, &a); err != nil {
				return toolbase.Settle(ctx, err)
			}
			tr, err := domain.ApplyTodo(sc.Todos, a)
			if err != nil {
				return toolbase.Settle(ctx, err)
			}
			o := toolbase.TextOutcome(domain.FormatTodoResult(tr))
			o.Display = toolbase.WithDisplay(nil, domain.TodoDisplayKey, tr.Display())
			return o, nil
		},
	)
}

// TodoReminder returns one reminder node at a run's first call boundary when
// the branch has an open todo list that the model has neither written nor been
// reminded of for domain.TodoReminderTurnTrigger assistant turns, on runs
// whose active tools include update_plan.
func TodoReminder(firstOfRun bool, tools []string, entries []wire.PathEntry, segmentUpTo wire.NodeRef) []wire.Node {
	if !firstOfRun {
		return nil
	}
	if !slices.Contains(tools, domain.ToolUpdatePlan) {
		return nil
	}
	s := domain.FoldTodoEntries(entries, segmentUpTo)
	if !domain.TodoReminderDue(s) {
		return nil
	}
	var text string
	if s.RemindedSinceWrite {
		text = domain.FormatTodoReminderShort()
	} else {
		text = domain.FormatTodoReminder(s.Items)
	}
	return []wire.Node{{Role: wire.RoleInjection,
		Parts: wire.Parts{wire.Text{Text: text}}}}
}
