package loop_test

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/execenv"
	"github.com/mochyai/mochy/internal/kernel/wallclock"
	"github.com/mochyai/mochy/internal/llm"
	modelapp "github.com/mochyai/mochy/internal/model/app"

	app "github.com/mochyai/mochy/internal/run/app/loop"
	domain "github.com/mochyai/mochy/internal/run/domain/loop"
	"github.com/mochyai/mochy/internal/runevent"
	"github.com/mochyai/mochy/internal/tool"
	"github.com/mochyai/mochy/internal/toolrt"
	toolsapp "github.com/mochyai/mochy/internal/tools/app"
)

// nodeRunError stands in for eino's compose node error: its text carries a
// prefix and the node path, Unwrap gives the cause.
type nodeRunError struct{ err error }

func (e nodeRunError) Error() string {
	return "[NodeRunError] " + e.err.Error() + "\n------------------------\nnode path: [node_1]"
}
func (e nodeRunError) Unwrap() error { return e.err }

// callError is shaped like model/app CallError: a model failure whose
// text adds the model context's own prefix to Err.
type callError struct {
	kind runevent.FailureKind
	err  error
}

func (e callError) Error() string {
	return "model call failed (" + string(e.kind) + ", status 503): " + e.err.Error()
}
func (e callError) Unwrap() error                     { return e.err }
func (e callError) FailureKind() runevent.FailureKind { return e.kind }
func (e callError) Retryable() bool                   { return false }

// Ports of the old run_error_text_test cases (03-business-tests-chat rows
// 8, 45, 62): the run's failure text is the cause without the layers the
// run put around it, or the kind's fixed text.
func TestFailureReason(t *testing.T) {
	t.Parallel()
	harnesses(t, func(t *testing.T, newHarness harnessFactory) {
		overloaded := callError{runevent.FailureUnavailable, nodeRunError{errors.New("503 overloaded")}}
		tests := []struct {
			name string
			err  error
			kind runevent.FailureKind
			want string
		}{
			{"node error in a call error", overloaded, runevent.FailureUnavailable, "503 overloaded"},
			{"call error in a node error", nodeRunError{callError{runevent.FailureRateLimited, errors.New("429 slow down")}},
				runevent.FailureRateLimited, "429 slow down"},
			{"fixed kind behind a plain wrap", fmt.Errorf("model request: %w: private upstream details",
				modelFailure{kind: runevent.FailureMachineDisconnected}), runevent.FailureMachineDisconnected, "电脑连接中断"},
			{"internal", callError{runevent.FailureInternal, errors.New("dial tcp 10.0.0.1:5432: connection refused")},
				runevent.FailureInternal, "服务端内部错误：dial tcp 10.0.0.1:5432: connection refused"},
		}
		for _, tt := range tests {
			t.Run(tt.name, func(t *testing.T) {
				t.Parallel()
				h := newHarness(t, turn{err: tt.err})
				o := h.mustDrive(app.Ended).Outcome
				if o.Kind != domain.OutcomeFailed || o.Failure != tt.kind || o.Reason != tt.want {
					t.Fatalf("outcome = %+v, want %s %q", o, tt.kind, tt.want)
				}
				for _, leak := range []string{"[NodeRunError]", "node path", "model call failed", "private"} {
					if strings.Contains(o.Reason, leak) {
						t.Fatalf("reason %q shows %q", o.Reason, leak)
					}
				}
			})
		}
	})
}

// A model that cannot be bound ends the run with the bind error's kind and
// text, as a failed call would.
func TestBindFailureReason(t *testing.T) {
	t.Parallel()
	harnesses(t, func(t *testing.T, newHarness harnessFactory) {
		for _, wrapped := range []bool{false, true} {
			t.Run(fmt.Sprintf("wrapped=%t", wrapped), func(t *testing.T) {
				t.Parallel()
				h := newHarness(t)
				h.ports = func(p *app.Ports) {
					p.Models = bindFunc(func() error {
						var err error = callError{runevent.FailureNoModelChannel, errors.New("model: model has no bound channel")}
						if wrapped {
							err = fmt.Errorf("bind model: %w", err)
						}
						return err
					})
				}
				o := h.mustDrive(app.Ended).Outcome
				if o.Failure != runevent.FailureNoModelChannel || o.Reason != domain.TextNoModelChannel {
					t.Fatalf("outcome = %+v", o)
				}
			})
		}
	})
}

// A round cut short by its finish reason fails the run with the reason's
// text and keeps the finish reason.
func TestCutRoundReason(t *testing.T) {
	t.Parallel()
	harnesses(t, func(t *testing.T, newHarness harnessFactory) {
		for _, tt := range []struct{ stop, want string }{
			{"length", "输出达到上限被截断"},
			{"model_context_window_exceeded", "上下文窗口已满，输出被截断"},
			{"content_filter", "输出被提前终止（content_filter）"},
		} {
			h := newHarness(t, turn{text: "partial", stop: tt.stop})
			o := h.mustDrive(app.Ended).Outcome
			if o.Kind != domain.OutcomeFailed || o.Finish != tt.stop || o.Reason != tt.want {
				t.Fatalf("%s: outcome = %+v", tt.stop, o)
			}
		}
	})
}

type bindFunc func() error

func (f bindFunc) Bind(context.Context, modelapp.CallSpec) (modelapp.Bound, error) {
	return modelapp.Bound{}, f()
}

type unreachableWorld struct {
	err error
}

func (unreachableWorld) Capabilities() execenv.Capabilities {
	return execenv.Capabilities{FS: true, Process: true}
}
func (unreachableWorld) Ref() execenv.Ref                                   { return execenv.Ref{Provider: "machine", Handle: "m1"} }
func (unreachableWorld) FS() execenv.FS                                     { return nil }
func (w unreachableWorld) Process() execenv.Process                         { return unreachableProcess{err: w.err} }
func (w unreachableWorld) Browser(context.Context) (execenv.Browser, error) { return nil, w.err }

type unreachableProcess struct {
	execenv.Process
	err error
}

func (p unreachableProcess) Start(context.Context, execenv.StartKey, execenv.Cmd) error {
	return p.err
}
func (unreachableProcess) Kill(context.Context, execenv.StartKey, time.Duration) error {
	return fmt.Errorf("%w: %w", execenv.ErrDeferred, execenv.ErrUnavailable)
}

// TestForegroundToolOfflineContinuesRun verifies that when a foreground tool
// hits an unreachable or offline environment, Catalog.Execute returns an
// IsError tool result and the agent loop carries it into the next model round
// instead of aborting the run with FailureInternal.
func TestForegroundToolOfflineContinuesRun(t *testing.T) {
	t.Parallel()
	cat, err := toolsapp.RegisterTools(t.Context(), toolsapp.Deps{Clock: wallclock.Clock{}},
		toolsapp.GeneralTools(toolsapp.GeneralDeps{Clock: wallclock.Clock{}}))
	if err != nil {
		t.Fatal(err)
	}
	tr, ok := cat.Traits(toolsapp.ToolExecCommand)
	if !ok {
		t.Fatal("exec_command missing from catalog")
	}

	h := newMemHarness(t,
		turn{calls: []llm.ToolCall{call("c1", toolsapp.ToolExecCommand, `{"cmd":"echo hi"}`)}, stop: "tool_calls"},
		turn{text: "environment is unreachable, please check it", stop: "stop"},
	)
	h.spec = func(s *app.AttemptSpec) {
		s.Config.Selection = tool.Selection{Groups: []string{toolsapp.GroupShell}}
	}
	h.tool(toolsapp.ToolExecCommand, tr, func(ctx context.Context, inv toolrt.Invocation) (toolrt.Outcome, error) {
		inv.World = unreachableWorld{err: execenv.ErrUnavailable}
		return cat.Execute(ctx, inv)
	})

	o := h.mustDrive(app.Ended).Outcome
	if o.Kind != domain.OutcomeDone {
		t.Fatalf("outcome = %+v, want OutcomeDone (not FailureInternal)", o)
	}
	results := h.results()
	if len(results) != 1 || !strings.Contains(results[0], "did not respond in time") {
		t.Fatalf("tool results = %q, want error result handed to model", results)
	}
}
