package delegatetool

import (
	"context"
	"encoding/json"
	"errors"

	einotool "github.com/cloudwego/eino/components/tool"
	"github.com/cloudwego/eino/schema"
	runapp "github.com/mochyai/mochy/internal/run/app"
	"github.com/mochyai/mochy/internal/tool"
	"github.com/mochyai/mochy/internal/toolrt"
)

type ListSessions struct{ Reads runapp.SessionReads }
type ReadSession struct{ Reads runapp.SessionReads }

func (ListSessions) Info(context.Context) (*schema.ToolInfo, error) {
	return &schema.ToolInfo{Name: "ListSessions", Desc: "List session summaries. Recent mode returns all pinned sessions and prioritizes active sessions among the remaining recent sessions. Use history mode and its cursor for older sessions. Use ReadSession for messages and progress. Quote session titles as written.", ParamsOneOf: toolrt.Params(map[string]*schema.ParameterInfo{
		"mode":   {Type: schema.String, Enum: []string{"recent", "history"}, Desc: "Defaults to recent."},
		"limit":  {Type: schema.Integer, Desc: "Number of sessions (1–50, default 10)."},
		"cursor": {Type: schema.String, Desc: "Pagination cursor from history mode."},
	})}, nil
}

func (ReadSession) Info(context.Context) (*schema.ToolInfo, error) {
	return &schema.ToolInfo{Name: "ReadSession", Desc: "Read a session’s latest state and recent turns without opening it, or read a chronological physical sequence range with from_seq (and optional to_seq / includeContext). Use the returned pagination cursor (or nextFromSeq) to continue.", ParamsOneOf: toolrt.Params(map[string]*schema.ParameterInfo{
		"session_id":            {Type: schema.String, Required: true, Desc: "Session ID to read."},
		"cursor":                {Type: schema.String, Desc: "Opaque pagination cursor returned by a previous ReadSession call (turn mode or sequence-range mode)."},
		"turnLimit":             {Type: schema.Integer, Desc: "Number of turns (1–10, default 1, turn mode)."},
		"from_seq":              {Type: schema.Integer, Desc: "Starting physical sequence number (>= 1) for chronological range reading (redacted). Mutually exclusive with cursor and turnLimit."},
		"to_seq":                {Type: schema.Integer, Desc: "Optional inclusive ending physical sequence number for range reading (0 or omitted reads to session head)."},
		"includeOutputs":        {Type: schema.Boolean, Desc: "Include tool and command output bodies (default false)."},
		"includeContext":        {Type: schema.Boolean, Desc: "Include folded source context (system instructions and leading context, excluding memory fragments) and in-range context_change items (sequence-range mode, default false)."},
		"maxOutputCharsPerItem": {Type: schema.Integer, Desc: "Maximum characters of each output or argument preview (0–20000, default 2000)."},
	})}, nil
}

func (ListSessions) Traits() tool.Traits {
	return tool.Traits{Idempotent: tool.Yes, Yieldable: tool.No, ConcurrentSafe: tool.Yes, Group: tool.GroupSessions}
}

func (ReadSession) Traits() tool.Traits { return ListSessions{}.Traits() }
func (t ListSessions) InvokableRun(ctx context.Context, raw string, opts ...einotool.Option) (string, error) {
	var a runapp.ListSessionOptions
	if err := json.Unmarshal([]byte(raw), &a); err != nil {
		return "", err
	}
	sc, ok := toolrt.ScopeOf(opts...)
	if !ok || sc.Owner == "" {
		return "", errors.New("missing session scope")
	}
	a.Caller = sc.Branch
	return sessionJSON(t.Reads.List(ctx, sc.Owner, a))
}

func (t ReadSession) InvokableRun(ctx context.Context, raw string, opts ...einotool.Option) (string, error) {
	var a runapp.ReadSessionOptions
	if err := json.Unmarshal([]byte(raw), &a); err != nil {
		return "", err
	}
	sc, ok := toolrt.ScopeOf(opts...)
	if !ok || sc.Owner == "" {
		return "", errors.New("missing session scope")
	}
	a.Caller = sc.Branch
	return sessionJSON(t.Reads.Read(ctx, sc.Owner, a))
}

func sessionJSON(v map[string]any, err error) (string, error) {
	if err != nil {
		return "", err
	}
	b, err := json.Marshal(v)
	return string(b), err
}
