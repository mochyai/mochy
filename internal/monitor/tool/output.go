package tool

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"unicode/utf8"

	envapp "github.com/mochyai/mochy/internal/environment/app"
	envdomain "github.com/mochyai/mochy/internal/environment/domain"
	"github.com/mochyai/mochy/internal/execenv"
	"github.com/mochyai/mochy/internal/llm"
	"github.com/mochyai/mochy/internal/monitor/app"
	"github.com/mochyai/mochy/internal/monitor/domain"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/tool"
	"github.com/mochyai/mochy/internal/toolrt"
	toolsapp "github.com/mochyai/mochy/internal/tools/app"
	toolsdomain "github.com/mochyai/mochy/internal/tools/domain"
)

// outputTool is MonitorOutput: it reads a stream's output and changes
// nothing, so it is safe to run again and runs beside anything. It lives
// in the shell group alongside Monitor, since only shell runs can create
// a stream monitor.
type outputTool struct{ svc *app.Service }

// outputArgs are MonitorOutput's arguments; a nil pointer is not given.
type outputArgs struct {
	TaskID   string `json:"task_id"`
	From     *int64 `json:"from"`
	MaxBytes *int   `json:"max_bytes"`
}

// outputBody is MonitorOutput's result. RotatedBytes is set when the read
// started later than asked, because that output was dropped.
type outputBody struct {
	From         int64  `json:"from"`
	To           int64  `json:"to"`
	Text         string `json:"text"`
	RotatedBytes int64  `json:"rotated_bytes,omitempty"`
}

func (outputTool) Traits() tool.Traits {
	return tool.Traits{Idempotent: tool.Yes, Yieldable: tool.No, ConcurrentSafe: tool.Yes,
		Group: toolsapp.GroupShell, NoSpill: true}
}

func (outputTool) Info(context.Context) (*llm.ToolInfo, error) {
	return &llm.ToolInfo{Name: toolsdomain.ToolMonitorOutput, Desc: outputDescription,
		ParamsOneOf: toolrt.Params(map[string]*llm.ParameterInfo{
			"task_id": {Type: llm.String, Required: true, Desc: "Stream monitor task_id."},
			"from": {Type: llm.Integer, Required: true,
				Desc: "Start byte offset (0, an offset from a notice, or the previous read's to)."},
			"max_bytes": {Type: llm.Integer,
				Desc: fmt.Sprintf("Max bytes to read (default %d, max %d).", domain.DefaultOutputRead, domain.MaxOutputRead)},
		})}, nil
}

func (t outputTool) InvokableRun(ctx context.Context, raw string, opts ...llm.ToolOption) (string, error) {
	sc, ok := toolrt.ScopeOf(opts...)
	if !ok {
		return "", errNoScope
	}
	var a outputArgs
	if err := json.Unmarshal([]byte(toolsdomain.CallArgs(raw)), &a); err != nil {
		return "", fmt.Errorf("invalid %s arguments: %w", toolsdomain.ToolMonitorOutput, err)
	}
	max := domain.DefaultOutputRead
	switch {
	case a.TaskID == "":
		return "", errors.New("task_id is required")
	case a.From == nil || *a.From < 0:
		return "", errors.New("from is required: a byte offset of 0 or more, as a notice gives it")
	case a.MaxBytes != nil && *a.MaxBytes <= 0:
		return "", fmt.Errorf("max_bytes is %d; it must be positive", *a.MaxBytes)
	case a.MaxBytes != nil:
		max = min(*a.MaxBytes, domain.MaxOutputRead)
	}
	r, err := t.svc.Output(ctx, sc.Owner, sc.Branch, domain.ID(a.TaskID), *a.From, max)
	if err != nil {
		return "", outputError(a.TaskID, *a.From, max, err)
	}
	return jsonText(outputBody{From: r.From, To: r.To, Text: r.Text, RotatedBytes: r.Rotated})
}

// outputError is err, of a read of max bytes from from, as the model
// reads it.
func outputError(id string, from int64, max int, err error) error {
	switch {
	case errors.Is(err, store.ErrNotFound):
		return fmt.Errorf("%w: %s", toolrt.ErrTaskNotFound, id)
	case errors.Is(err, envdomain.ErrIsolatedBoundaryRefused):
		return fmt.Errorf("monitor %s belongs to a different isolation boundary and cannot be read from this conversation", id)
	case errors.Is(err, app.ErrNotStream):
		return fmt.Errorf("monitor %s is not a stream: MonitorOutput reads the output of a monitor created with a command and none of interval_ms, at and cron", id)
	case errors.Is(err, app.ErrReleased):
		return fmt.Errorf("the output of monitor %s was released: it is let go after the monitor ends, and is gone now", id)
	case errors.Is(err, app.ErrReadTooSmall):
		return fmt.Errorf("max_bytes %d cannot hold the character at byte %d: read at least %d bytes", max, from, utf8.UTFMax)
	case errors.Is(err, execenv.ErrOffline):
		return fmt.Errorf("the machine monitor %s runs on is offline; its output is still there, try again later", id)
	case errors.Is(err, envapp.ErrTargetGone):
		return fmt.Errorf("the environment monitor %s ran in is no longer available, and its output with it", id)
	}
	return err
}
