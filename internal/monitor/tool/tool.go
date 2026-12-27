// Package tool is the monitor's agent tools: Monitor creates one,
// MonitorList lists the conversation's, MonitorOutput reads a stream's
// output, and Stopper is TaskStop's way to stop one. The monitor use cases' results are turned into tool results
// here.
package tool

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/mochyai/mochy/internal/llm"
	"github.com/mochyai/mochy/internal/monitor/app"
	"github.com/mochyai/mochy/internal/monitor/domain"
	"github.com/mochyai/mochy/internal/tool"
	"github.com/mochyai/mochy/internal/toolrt"
	toolsapp "github.com/mochyai/mochy/internal/tools/app"
	toolsdomain "github.com/mochyai/mochy/internal/tools/domain"
)

var (
	errNoScope = errors.New("monitor tool called without a scope")
	errNoLease = errors.New("monitor tool called without the run's lease; nothing was created")
)

// Tools are Monitor, MonitorList and MonitorOutput on svc.
func Tools(svc *app.Service) []toolrt.Tool {
	return []toolrt.Tool{monitorTool{svc: svc}, listTool{svc: svc}, outputTool{svc: svc}}
}

// monitorTool creates a monitor. It needs no environment by its traits: a
// monitor without a command runs nowhere, so only one with a command asks
// for the call's world, which the create resolves and pins. Its
// CompatVersion moved to 2 when a command alone became a stream, to 3 when
// cron came, and to 4 when recurring became schedule-only.
type monitorTool struct{ svc *app.Service }

func (monitorTool) Traits() tool.Traits {
	return tool.Traits{Idempotent: tool.Yes, Yieldable: tool.No, ConcurrentSafe: tool.Yes,
		Group: toolsapp.GroupShell, NoSpill: true, CompatVersion: 4}
}

func (monitorTool) Info(context.Context) (*llm.ToolInfo, error) {
	return &llm.ToolInfo{Name: toolsdomain.ToolMonitor, Desc: monitorDescription,
		ParamsOneOf: toolrt.Params(map[string]*llm.ParameterInfo{
			"description": {Type: llm.String, Required: true,
				Desc: "Short label shown on notices and in the session panel (at most 80 characters)."},
			"prompt": {Type: llm.String, Required: true,
				Desc: "Self-contained task for when the monitor fires (may arrive days later after compaction). Keep brief: reference active skills by name instead of copying full instructions."},
			"interval_ms": {Type: llm.Integer,
				Desc: "Interval in ms: at least 60000 (600000 if recurring without command)."},
			"at": {Type: llm.String,
				Desc: "One-time future RFC 3339 time with UTC offset, e.g. 2026-12-04T15:30:00+08:00."},
			"cron": {Type: llm.String,
				Desc: "5-field wall-clock cron (minute hour day-of-month month day-of-week, e.g. \"0 9 * * 1-5\"; no seconds or @daily)."},
			"timezone": {Type: llm.String,
				Desc: "IANA time zone for cron only (e.g. Asia/Shanghai). Omit unless the user names another zone; defaults to the user's zone, else UTC."},
			"command": {Type: llm.String,
				Desc: "Shell command in the current environment: with interval_ms, at, or cron, runs once per tick as a check; alone, starts once as a stream and wakes you on each line until exit."},
			"recurring": {Type: llm.Boolean,
				Desc: "For interval_ms and cron only (default true). false stops after the first delivered notice (with a check command, keeps checking until one delivers). Omit for at and streams (command alone), which already run once."},
			"expires_in_ms": {Type: llm.Integer,
				Desc: "Lifetime in ms (max 2592000000 = 30d). Default 604800000 (7d) for scheduled monitors (pass larger if first fire is >7d out), none for streams. Ends quietly on expiry."},
		})}, nil
}

func (t monitorTool) InvokableRun(ctx context.Context, raw string, opts ...llm.ToolOption) (string, error) {
	sc, ok := toolrt.ScopeOf(opts...)
	if !ok {
		return "", errNoScope
	}
	if sc.Lease == nil {
		return "", errNoLease
	}
	var req domain.Request
	if err := json.Unmarshal([]byte(toolsdomain.CallArgs(raw)), &req); err != nil {
		return "", fmt.Errorf("invalid %s arguments: %w", toolsdomain.ToolMonitor, err)
	}
	m, err := t.svc.Create(ctx, app.CreateInput{Owner: sc.Owner, Branch: sc.Branch, Tree: sc.Tree, Exec: sc.Exec,
		Lease: *sc.Lease, World: sc.World, Request: req})
	if err != nil {
		return "", err
	}
	return jsonText(m.Receipt())
}

// jsonText is v as a tool result.
func jsonText(v any) (string, error) {
	b, err := json.Marshal(v)
	if err != nil {
		return "", err
	}
	return string(b), nil
}
