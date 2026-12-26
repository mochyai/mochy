package toolbase

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/cloudwego/eino/schema"

	envapp "github.com/mochyai/mochy/internal/environment/app"
	envdomain "github.com/mochyai/mochy/internal/environment/domain"
	"github.com/mochyai/mochy/internal/execenv"
	execdomain "github.com/mochyai/mochy/internal/execution/domain"
	"github.com/mochyai/mochy/internal/toolrt"
	"github.com/mochyai/mochy/internal/tools/domain"
)

// TextResult wraps s into a single-part text ToolResult.
func TextResult(s string) *schema.ToolResult {
	return &schema.ToolResult{Parts: []schema.ToolOutputPart{{Type: schema.ToolPartTypeText, Text: s}}}
}

// ResultText joins the text parts of r.
func ResultText(r *schema.ToolResult) string {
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

// TextOutcome wraps s into a non-error text toolrt.Outcome.
func TextOutcome(s string) toolrt.Outcome { return toolrt.Outcome{Result: TextResult(s)} }

// ErrorOutcome turns err into an error result; an environment error reads as
// what the model can do about it.
func ErrorOutcome(err error) toolrt.Outcome {
	if ae := (*AgentError)(nil); !errors.As(err, &ae) {
		if msg := EnvErrorText(err); msg != "" {
			err = &AgentError{msg: msg, err: err}
		}
	}
	out := toolrt.ErrorOutcome(err)
	if errors.Is(err, envapp.ErrSandboxLocked) {
		out.Display = json.RawMessage(`{"sandbox_locked":true}`)
	}
	return out
}

// AgentError is the model-facing text msg for err; the error chain stays intact.
type AgentError struct {
	msg string
	err error
}

// NewAgentError constructs an AgentError with model-facing text msg wrapping err.
func NewAgentError(msg string, err error) error {
	return &AgentError{msg: msg, err: err}
}

func (e *AgentError) Error() string { return e.msg }

func (e *AgentError) Unwrap() error { return e.err }

// EnvErrorText is the model-facing text of an environment error, empty for
// any other error. The wording lives here, at the model boundary.
func EnvErrorText(err error) string {
	var (
		offline   *envapp.ErrMachineOffline
		unmounted *envdomain.ErrMachineUnmounted
	)
	switch {
	case errors.As(err, &offline) && offline.Local:
		return fmt.Sprintf("user machine %q (%s), the computer this server runs on, is not connected: ask the user to restart the desktop app",
			offline.Name, offline.Machine)
	case errors.As(err, &offline):
		return fmt.Sprintf("user machine %q (%s) is offline: ask the user to reconnect the machine client on it",
			offline.Name, offline.Machine)
	case errors.As(err, &unmounted):
		return fmt.Sprintf("user machine %q was unmounted from this conversation by the user; switch to another environment with Environment",
			unmounted.Machine)
	case errors.Is(err, envapp.ErrSandboxLocked):
		return "cloud container sandbox is not enabled for this account; ask the user to enable cloud sandbox access or mount one of their own computers"
	case errors.Is(err, envapp.ErrIsolationUnavailable):
		return "The server cannot provide an isolated environment. Only the server administrator can resolve this. Do not retry or run the task in another environment."
	case errors.Is(err, envapp.ErrUnknownEnvironment):
		return "environment not found: call Environment with action=list"
	case errors.Is(err, envapp.ErrMountRefused):
		return "the user did not allow this conversation to use that computer; stay where you are or ask the user"
	case errors.Is(err, envdomain.ErrIsolatedBoundaryRefused):
		return "this isolated conversation cannot access the user's personal computer or environments outside its isolation boundary"
	case errors.Is(err, envdomain.ErrIsolationRequiresSandbox):
		return "isolated conversations require a sandbox deployment and cannot run without a sandbox provider"
	case errors.Is(err, envdomain.ErrLegacyNoVolumeUpgrade):
		return "this legacy container has no persistent volume and cannot be upgraded in place; create a new container instead"
	case errors.Is(err, envapp.ErrPolicyDenied):
		return "the requested sandbox profile or capability tier is not allowed by server policy"
	case errors.Is(err, envdomain.ErrWorldBusy):
		return "the environment is currently busy with other active work and cannot be rebuilt right now"
	case errors.Is(err, domain.ErrWorldOffline) && errors.Is(err, execenv.ErrOffline):
		return "the active environment is offline: ask the user to reconnect it, or switch to another environment with Environment"
	case errors.Is(err, domain.ErrWorldOffline):
		return "the active environment is temporarily unreachable; retry shortly or ask the user to check its connection"
	}
	return ""
}

// Stopped reports whether ctx ended because the call was stopped by user
// request (execdomain.ErrStopped): a Resumable call is then killed, where
// any other ending ctx only detaches from its process.
func Stopped(ctx context.Context) bool { return errors.Is(context.Cause(ctx), execdomain.ErrStopped) }

// Settle classifies a tool's error. A done ctx is not a result: the call
// did not end, and on a user stop the tool's error is returned so the loop
// closes the call as cancelled instead of storing "context canceled". An
// offline world is retryable, so it is returned too; a gone world and every
// other error are results for the model.
func Settle(ctx context.Context, err error) (toolrt.Outcome, error) {
	switch {
	case Stopped(ctx):
		return toolrt.Outcome{}, err
	case ctx.Err() != nil:
		return toolrt.Outcome{}, context.Cause(ctx)
	case errors.Is(err, execenv.ErrUnavailable):
		return toolrt.Outcome{}, fmt.Errorf("%w: %w", domain.ErrWorldOffline, err)
	case errors.Is(err, execenv.ErrNotFound):
		return ErrorOutcome(domain.ErrWorldGone), nil
	}
	return ErrorOutcome(err), nil
}

// Spill writes text into path inside world w.
func Spill(ctx context.Context, w execenv.World, path, text string) error {
	t, err := w.FS().Resolve(ctx, path)
	if err != nil {
		return err
	}
	_, err = w.FS().Write(ctx, t, []byte(text), execenv.Any())
	return err
}

// WithDisplay is display with key set to v. A display that is not a JSON
// object (including JSON null) is replaced: every tool writes an object.
// Any tool_display payload that still exceeds MaxToolDisplayBytes after
// per-tool trimming is omitted cleanly so rows and SSE streams stay bounded.
func WithDisplay(display json.RawMessage, key string, v any) json.RawMessage {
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
