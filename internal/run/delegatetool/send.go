package delegatetool

import (
	"context"
	"encoding/json"
	"strings"

	einotool "github.com/cloudwego/eino/components/tool"
	"github.com/cloudwego/eino/schema"
	runapp "github.com/mochyai/mochy/internal/run/app"
	"github.com/mochyai/mochy/internal/tool"
	"github.com/mochyai/mochy/internal/toolrt"
)

type SendMessage struct{}

func (SendMessage) Info(context.Context) (*schema.ToolInfo, error) {
	return &schema.ToolInfo{Name: runapp.SendMessageTool, Desc: "Send a message to another session. An active session receives it at its next model boundary. An idle session wakes. Success acknowledges storage. To reply, send to the incoming from_session_id.", ParamsOneOf: toolrt.Params(map[string]*schema.ParameterInfo{
		"to":      {Type: schema.String, Required: true, Desc: "Target session ID."},
		"message": {Type: schema.String, Required: true, Desc: "Message text."},
		"summary": {Type: schema.String, Desc: "A 5-10 word label for your own transcript row (not transmitted — the recipient previews the first line of `message`)."},
	})}, nil
}

func (SendMessage) Traits() tool.Traits {
	return tool.Traits{Idempotent: tool.Yes, Yieldable: tool.No, ConcurrentSafe: tool.Yes, Group: tool.GroupDelegation, Defers: tool.DeferSessionMessage}
}

func (SendMessage) InvokableRun(context.Context, string, ...einotool.Option) (string, error) {
	return "", ErrIntentOnly
}

func (SendMessage) Intent(_ context.Context, sc toolrt.Scope, raw string) (tool.Deferred, error) {
	var in runapp.MessageIntent
	if err := json.Unmarshal([]byte(raw), &in); err != nil {
		return tool.Deferred{}, err
	}
	in.To = kernelBranch(strings.TrimSpace(string(in.To)))
	in.Call = sc.Call
	if err := in.Check(sc.Branch); err != nil {
		return tool.Deferred{}, err
	}
	b, err := json.Marshal(in)
	return tool.Deferred{Kind: tool.DeferSessionMessage, Exec: sc.Exec, Pos: sc.Pos, Intent: b}, err
}
