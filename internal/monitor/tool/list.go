package tool

import (
	"context"

	"github.com/mochyai/mochy/internal/llm"
	"github.com/mochyai/mochy/internal/monitor/app"
	"github.com/mochyai/mochy/internal/monitor/domain"
	"github.com/mochyai/mochy/internal/tool"
	"github.com/mochyai/mochy/internal/toolrt"
	toolsapp "github.com/mochyai/mochy/internal/tools/app"
	toolsdomain "github.com/mochyai/mochy/internal/tools/domain"
)

const listDescription = `Lists this conversation's active monitors and those ended in the last 24 hours (task_id for TaskStop, schedule, status, fire count, next/expiry times, and last error).`

// listTool is MonitorList: every run has it, so the monitors can be found
// and stopped whatever the run's tool groups.
type listTool struct{ svc *app.Service }

// listBody is MonitorList's result; monitors is never null.
type listBody struct {
	Monitors []domain.Entry `json:"monitors"`
}

func (listTool) Traits() tool.Traits {
	return tool.Traits{Idempotent: tool.Yes, Yieldable: tool.No, ConcurrentSafe: tool.Yes,
		Group: toolsapp.GroupShell, NoSpill: true, EveryRun: true}
}

func (listTool) Info(context.Context) (*llm.ToolInfo, error) {
	return &llm.ToolInfo{Name: toolsdomain.ToolMonitorList, Desc: listDescription,
		ParamsOneOf: toolrt.Params(map[string]*llm.ParameterInfo{})}, nil
}

func (t listTool) InvokableRun(ctx context.Context, _ string, opts ...llm.ToolOption) (string, error) {
	sc, ok := toolrt.ScopeOf(opts...)
	if !ok {
		return "", errNoScope
	}
	ms, err := t.svc.List(ctx, domain.Reach{Owner: sc.Owner, Tree: sc.Tree})
	if err != nil {
		return "", err
	}
	body := listBody{Monitors: make([]domain.Entry, 0, len(ms))}
	for _, m := range ms {
		body.Monitors = append(body.Monitors, m.Entry())
	}
	return jsonText(body)
}
