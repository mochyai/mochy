package app

import (
	"encoding/json"
	"strings"

	"github.com/cloudwego/eino/schema"

	envapp "github.com/mochyai/mochy/internal/environment/app"
	"github.com/mochyai/mochy/internal/execenv"
	"github.com/mochyai/mochy/internal/tool"
	"github.com/mochyai/mochy/internal/toolrt"
	"github.com/mochyai/mochy/internal/tools/domain"
)

// createdWorld is a call's world that knows whether its first operation
// made it (environment's CallWorld).
type createdWorld interface {
	Created() *envapp.Created
}

// noteCreated adds the old "Environment auto-created" note to o when the
// call's first operation made its sandbox world: above exec_command's
// result, after a file tool's. Other tools, error results and deferred
// calls are left as they are, as the old tools noted only their own
// successful output.
func noteCreated(name tool.ToolName, w execenv.World, o toolrt.Outcome) toolrt.Outcome {
	cw, ok := w.(createdWorld)
	if !ok || o.Result == nil || o.IsError || o.Deferred != nil {
		return o
	}
	c := cw.Created()
	if c == nil {
		return o
	}
	env := domain.CreatedEnv{ID: c.ID, WorkDir: c.WorkDir, Image: c.Image}
	var before, after string
	switch name {
	case ToolExecCommand:
		before = domain.CreatedExecNote(env)
	case ToolGlob, ToolTree, ToolGrep, ToolReadFile, ToolWriteFile, ToolDeleteFile, ToolEditFile:
		after = domain.CreatedNote(env)
	default:
		return o
	}
	parts := make([]schema.ToolOutputPart, 0, len(o.Result.Parts))
	noted := false
	for _, p := range o.Result.Parts {
		if p.Type == schema.ToolPartTypeText && !noted {
			p.Text, noted = before+p.Text+after, true
		}
		parts = append(parts, p)
	}
	if !noted {
		parts = append([]schema.ToolOutputPart{{Type: schema.ToolPartTypeText, Text: before + after}}, parts...)
	}
	r := *o.Result
	r.Parts = parts
	o.Result = &r
	if before != "" && len(o.Display) > 0 {
		o.Display = prependCommandCreatedNote(o.Display, before)
	}
	return o
}

// prependCommandCreatedNote updates display.tool_display when noteCreated
// prepends lines before exec_command's poll header, keeping Notes and
// HeaderLines synchronized only for kind=="command".
func prependCommandCreatedNote(display json.RawMessage, before string) json.RawMessage {
	var env map[string]json.RawMessage
	if json.Unmarshal(display, &env) != nil || env == nil {
		return display
	}
	raw, ok := env[domain.ToolDisplayKey]
	if !ok || len(raw) == 0 {
		return display
	}
	var cmd domain.CommandDisplay
	if json.Unmarshal(raw, &cmd) != nil || cmd.Kind != domain.DisplayKindCommand {
		return display
	}
	var added []string
	for _, line := range strings.Split(before, "\n") {
		if t := strings.TrimSpace(line); t != "" {
			added = append(added, t)
		}
	}
	cmd.Notes = append(added, cmd.Notes...)
	cmd.HeaderLines += strings.Count(before, "\n")
	return withDisplay(display, domain.ToolDisplayKey, domain.CapCommandDisplay(cmd))
}
