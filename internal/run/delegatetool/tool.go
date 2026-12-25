// Package delegatetool is run's tool entry: the Agent tool, which only
// encodes a delegation for the parked run to admit.
package delegatetool

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	einotool "github.com/cloudwego/eino/components/tool"
	"github.com/cloudwego/eino/schema"
	"github.com/mochyai/mochy/internal/kernel"
	runapp "github.com/mochyai/mochy/internal/run/app"
	ldomain "github.com/mochyai/mochy/internal/run/domain/loop"
	"github.com/mochyai/mochy/internal/tool"
	"github.com/mochyai/mochy/internal/toolrt"
)

// Name is the tool's model-facing name.
const Name = runapp.AgentTool

// titleRunes bounds a sub-agent's title.
const titleRunes = 80

// ErrIntentOnly is returned when the tool is run as a plain eino tool.
var ErrIntentOnly = errors.New("delegatetool: Agent only encodes an intent")

// description is the old tool's text, then the old background guidance.
const description = `Delegate a self-contained task to a sub-agent. A sub-agent is a full agent running in its own conversation, with your tools. Each run returns its last message when it stops. Use SendMessage to continue an existing session.

When to use it:
- A task with a clear boundary that can be done and checked on its own: exploring or researching part of a codebase, an independent implementation step, reviewing or verifying finished work with fresh eyes.
- Several independent tasks: call Agent several times in one response and they run in parallel.
- Keeping your context small: large searches and file dumps stay in the sub-agent's conversation and you receive only its conclusion.
Do not delegate steps you can finish in one or two tool calls, or work that needs constant back-and-forth with you.

Writing the prompt: unless fork is true, the sub-agent sees nothing of this conversation. State the goal, the background and paths it needs, the constraints, and what its final message must contain.

Options:
- agent_id: run as one of the user's saved agents listed in the conversation context. Omit it to run with your own configuration.
- fork: true continues this conversation on a new branch, up to the turn that delegates, with your configuration (cannot be combined with agent_id). Use it when the task needs context that is costly to restate.
- run_in_background: true returns at once with a task id and lets you keep working; the sub-agent's result arrives as a notification when it finishes. Without it, a sub-agent still running after 2 minutes moves to the background the same way.

The result reports the sub-agent's status (completed, max_iterations, cancelled or error), its session_id, its environment_id, and, once both it and you work in an environment, whether they are the same one (same_environment). Sub-agents nest at most 3 levels deep.

Foreground waits only for this call's first run: its result is returned once through the tool. Later runs, including automatic wakes and user continuations, report to the original parent session when they stop. Starting a later run updates task status without sending a notification. Use session_id to recognize the same sub-agent across runs; run_id identifies one run. Status describes that run only. When background_work_pending is true, the result may be interim and later reports will follow. Background work continues after a run stops.

A task receipt means running, not success. Continue independent work, or end your turn when nothing else can be done; completion notifications will resume the conversation. Prefer those notifications over polling. Use TaskStop to cancel.`

// Tool is Agent. Its schema is static; the user's saved agents are listed in
// the conversation context rather than baked into the tool description.
type Tool struct {
	check *runapp.Delegations
}

var _ toolrt.Intent = Tool{}

// New is Agent checking calls with d.
func New(d *runapp.Delegations) Tool { return Tool{check: d} }

func (Tool) Traits() tool.Traits {
	return tool.Traits{Idempotent: tool.Yes, Yieldable: tool.No, ConcurrentSafe: tool.Yes, Group: tool.GroupDelegation, Defers: tool.DeferDelegation}
}

func (Tool) Info(context.Context) (*schema.ToolInfo, error) {
	return &schema.ToolInfo{
		Name: Name,
		Desc: description,
		ParamsOneOf: toolrt.Params(map[string]*schema.ParameterInfo{
			"description":       {Type: schema.String, Required: true, Desc: "A short (3-6 word) title for the task, shown as the sub-agent conversation's title. Required for a new sub-agent."},
			"prompt":            {Type: schema.String, Required: true, Desc: "The complete task for the sub-agent, including any background it needs."},
			"agent_id":          {Type: schema.String, Desc: "ID of a saved agent to run as. Omit to use your own configuration."},
			"fork":              {Type: schema.Boolean, Desc: "Continue this conversation on a new branch instead of starting an empty one."},
			"run_in_background": {Type: schema.Boolean, Desc: "Start in the background immediately."},
		}),
	}, nil
}

// InvokableRun refuses: tools/app calls Intent for an Intent tool.
func (Tool) InvokableRun(context.Context, string, ...einotool.Option) (string, error) {
	return "", ErrIntentOnly
}

// args is the model-facing argument shape, the old one.
type args struct {
	Description string `json:"description"`
	Prompt      string `json:"prompt"`
	AgentID     string `json:"agent_id"`
	Fork        bool   `json:"fork"`
	SessionID   string `json:"session_id"`
	Background  bool   `json:"run_in_background"`
}

// Intent checks the call against the spawn tree and encodes it; it writes
// nothing. The run's park admits the sub-agent.
func (t Tool) Intent(ctx context.Context, sc toolrt.Scope, raw string) (tool.Deferred, error) {
	var a args
	if err := json.Unmarshal([]byte(raw), &a); err != nil {
		return tool.Deferred{}, fmt.Errorf("invalid arguments: %w", err)
	}
	in := runapp.DelegationIntent{Task: strings.TrimSpace(a.Prompt),
		Title: ldomain.TruncateRunes(strings.TrimSpace(a.Description), titleRunes), Fork: a.Fork,
		Session: kernelBranch(a.SessionID), Background: a.Background, Call: sc.Call}
	if id := strings.TrimSpace(a.AgentID); id != "" {
		in.Agent = &runapp.AgentSelection{PresetID: id}
	}
	if err := t.check.Check(ctx, sc.Owner, sc.Run, in); err != nil {
		return tool.Deferred{}, err
	}
	b, err := runapp.EncodeIntent(in)
	if err != nil {
		return tool.Deferred{}, err
	}
	return tool.Deferred{Kind: tool.DeferDelegation, Exec: sc.Exec, Pos: sc.Pos, Intent: b}, nil
}

func kernelBranch(s string) kernel.BranchID { return kernel.BranchID(strings.TrimSpace(s)) }
