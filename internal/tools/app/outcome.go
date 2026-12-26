package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/cloudwego/eino/schema"

	envapp "github.com/mochyai/mochy/internal/environment/app"
	"github.com/mochyai/mochy/internal/execenv"
	execdomain "github.com/mochyai/mochy/internal/execution/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/msg"
	"github.com/mochyai/mochy/internal/msg/wire"
	"github.com/mochyai/mochy/internal/tool"
	"github.com/mochyai/mochy/internal/toolrt"
	"github.com/mochyai/mochy/internal/tools/domain"
)

func textResult(s string) *schema.ToolResult {
	return &schema.ToolResult{Parts: []schema.ToolOutputPart{{Type: schema.ToolPartTypeText, Text: s}}}
}

func textOutcome(s string) toolrt.Outcome { return toolrt.Outcome{Result: textResult(s)} }

// errorOutcome is err as an error result; an environment error reads as
// what the model can do about it.
func errorOutcome(err error) toolrt.Outcome {
	if ae := (*agentError)(nil); !errors.As(err, &ae) {
		if msg := envErrorText(err); msg != "" {
			err = &agentError{msg: msg, err: err}
		}
	}
	out := toolrt.ErrorOutcome(err)
	if errors.Is(err, envapp.ErrSandboxLocked) {
		out.Display = json.RawMessage(`{"sandbox_locked":true}`)
	}
	return out
}

// agentError is the model-facing text msg for err; the chain stays intact
// (old tools.agentError).
type agentError struct {
	msg string
	err error
}

func (e *agentError) Error() string { return e.msg }

func (e *agentError) Unwrap() error { return e.err }

// CallOutcome is how the execution of a call that ended with o ends, in
// the foreground and the background alike: an error the tool returned
// for a cancelled or expired context is cancelled or timed out, any other
// error result failed, and so is a result whose work failed (old
// DetachedResult.status). A stop the run recorded is the caller's to
// apply first.
func CallOutcome(o toolrt.Outcome) execdomain.Outcome {
	switch {
	case o.IsError && errors.Is(o.Err, context.Canceled):
		return execdomain.Outcome{Status: execdomain.Cancelled}
	case o.IsError && errors.Is(o.Err, context.DeadlineExceeded):
		return execdomain.TimedOutOutcome("")
	case o.IsError || o.Failed:
		return execdomain.Outcome{Status: execdomain.Failed}
	}
	return execdomain.Outcome{Status: execdomain.Completed}
}

// resultText joins the text parts of r.
func resultText(r *schema.ToolResult) string {
	if r == nil {
		return ""
	}
	var b strings.Builder
	for _, p := range r.Parts {
		if p.Type == schema.ToolPartTypeText {
			b.WriteString(p.Text)
		}
	}
	return b.String()
}

// stopped reports whether ctx ended because the call was stopped, the one
// stop cause execdomain.ErrStopped (D-r4-2): a Resumable call is then killed,
// where any other ending ctx only detaches from its process.
func stopped(ctx context.Context) bool { return errors.Is(context.Cause(ctx), execdomain.ErrStopped) }

// settle classifies a tool's error. A done ctx is not a result: the call
// did not end, and on a user stop the tool's error is returned so the loop
// closes the call as cancelled instead of storing "context canceled"
// (code:chat#75). An offline world is retryable, so it is returned too; a
// gone world and every other error are results for the model.
func settle(ctx context.Context, err error) (toolrt.Outcome, error) {
	switch {
	case stopped(ctx):
		return toolrt.Outcome{}, err
	case ctx.Err() != nil:
		return toolrt.Outcome{}, context.Cause(ctx)
	case errors.Is(err, execenv.ErrUnavailable):
		return toolrt.Outcome{}, fmt.Errorf("%w: %w", domain.ErrWorldOffline, err)
	case errors.Is(err, execenv.ErrNotFound):
		return errorOutcome(domain.ErrWorldGone), nil
	}
	return errorOutcome(err), nil
}

// shape fits the text of a final result of tool name for the model. A
// long result is saved to blob attachment storage (never waking or writing
// into a machine) and previewed with an attachment:/ reference; when storage
// is unavailable or fails, the preview says it was not saved.
func shape(ctx context.Context, name tool.ToolName, images ImageStore, owner kernel.OwnerID, exec kernel.ExecID, o toolrt.Outcome) toolrt.Outcome {
	if o.Deferred != nil || o.Result == nil {
		return o
	}
	text := resultText(o.Result)
	if len(text) <= domain.ResultLimit {
		return o
	}
	var (
		out      string
		card     domain.Output
		filePart *schema.ToolOutputPart
	)
	switch {
	case images == nil:
		out, card = domain.UnsavedText(name, text, domain.UnsavedNoStore), domain.UnsavedOutput(name, text, domain.UnsavedNoStore)
	default:
		attachIdx := 0
		for _, p := range o.Result.Parts {
			if p.Type == schema.ToolPartTypeImage || p.Type == schema.ToolPartTypeFile {
				attachIdx++
			}
		}
		s := domain.ShapeText(name, text, wire.PendingAttachmentRef(attachIdx))
		const mime = "text/plain; charset=utf-8"
		key, err := images.PutImage(ctx, owner, mime, strings.NewReader(s.Saved))
		if err != nil {
			out, card = domain.UnsavedText(name, text, domain.UnsavedFailed), domain.UnsavedOutput(name, text, domain.UnsavedFailed)
		} else {
			out, o.Spill, card = s.Text, s.Spill, s.Output
			fp := msg.ToolFilePart(key, string(exec)+".txt", mime, int64(len(s.Saved)))
			filePart = &fp
		}
	}
	o.Display = withDisplay(o.Display, domain.OutputKey, card)
	parts := []schema.ToolOutputPart{{Type: schema.ToolPartTypeText, Text: out}}
	for _, p := range o.Result.Parts {
		if p.Type != schema.ToolPartTypeText {
			parts = append(parts, p)
		}
	}
	if filePart != nil {
		parts = append(parts, *filePart)
	}
	o.Result = &schema.ToolResult{Parts: parts}
	return o
}

func spill(ctx context.Context, w execenv.World, path, text string) error {
	t, err := w.FS().Resolve(ctx, path)
	if err != nil {
		return err
	}
	_, err = w.FS().Write(ctx, t, []byte(text), execenv.Any())
	return err
}

// withDisplay is display with key set to v. A display that is not a JSON
// object (including JSON null) is replaced: every tool writes an object.
// Any tool_display payload that still exceeds MaxToolDisplayBytes after
// per-tool trimming is omitted cleanly so rows and SSE streams stay bounded.
func withDisplay(display json.RawMessage, key string, v any) json.RawMessage {
	b, err := json.Marshal(v)
	if err != nil {
		return display
	}
	if key == domain.ToolDisplayKey && len(b) > domain.MaxToolDisplayBytes {
		return display
	}
	m := map[string]json.RawMessage{}
	if len(display) > 0 {
		if json.Unmarshal(display, &m) != nil || m == nil {
			m = map[string]json.RawMessage{}
		}
	}
	m[key] = b
	out, err := json.Marshal(m)
	if err != nil {
		return display
	}
	return out
}
