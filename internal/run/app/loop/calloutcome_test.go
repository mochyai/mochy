package loop_test

import (
	"context"
	"slices"
	"testing"

	"github.com/cloudwego/eino/schema"

	execapp "github.com/mochyai/mochy/internal/execution/app"
	execdomain "github.com/mochyai/mochy/internal/execution/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/tool"
	"github.com/mochyai/mochy/internal/toolrt"
)

// A foreground call's execution ends as the call did: a stopped call
// cancelled, a command that exited non-zero failed though its result is
// not an error, an error result failed (old TestCallOutcomeStatus and
// DetachedResult.status; code:execution#12).
func TestForegroundCallOutcomeStatus(t *testing.T) {
	t.Parallel()
	harnesses(t, func(t *testing.T, newHarness harnessFactory) {
		for _, c := range []struct {
			name string
			run  func(ctx context.Context, stop context.CancelCauseFunc) (toolrt.Outcome, error)
			want execdomain.Status
		}{
			{"completed", func(context.Context, context.CancelCauseFunc) (toolrt.Outcome, error) {
				return callOut("ok", false), nil
			}, execdomain.Completed},
			{"error result", func(context.Context, context.CancelCauseFunc) (toolrt.Outcome, error) {
				return callOut("boom", true), nil
			}, execdomain.Failed},
			{"non-zero exit", func(context.Context, context.CancelCauseFunc) (toolrt.Outcome, error) {
				o := callOut("no\n[exit code 2]", false)
				o.Failed = true
				return o, nil
			}, execdomain.Failed},
			{"timed out", func(context.Context, context.CancelCauseFunc) (toolrt.Outcome, error) {
				return toolrt.ErrorOutcome(context.DeadlineExceeded), nil
			}, execdomain.TimedOut},
			{"cancelled", func(context.Context, context.CancelCauseFunc) (toolrt.Outcome, error) {
				return toolrt.ErrorOutcome(context.Canceled), nil
			}, execdomain.Cancelled},
			{"panicked", func(context.Context, context.CancelCauseFunc) (toolrt.Outcome, error) {
				panic("boom")
			}, execdomain.Failed},
			{"stopped", func(ctx context.Context, stop context.CancelCauseFunc) (toolrt.Outcome, error) {
				stop(execdomain.ErrStopped)
				<-ctx.Done()
				return toolrt.Outcome{}, ctx.Err()
			}, execdomain.Cancelled},
		} {
			t.Run(c.name, func(t *testing.T) {
				t.Parallel()
				ctx, stop := context.WithCancelCause(context.Background())
				defer stop(nil)
				h := newHarness(t, turn{calls: []schema.ToolCall{call("c", "probe", "{}")}, stop: "tool_calls"},
					turn{text: "done", stop: "stop"})
				var exec kernel.ExecID
				h.tool("probe", unsafe, func(ctx context.Context, inv toolrt.Invocation) (toolrt.Outcome, error) {
					exec = inv.Exec
					return c.run(ctx, stop)
				})
				if _, err := h.drive(ctx, false); err != nil {
					t.Fatalf("drive: %v", err)
				}
				e := execution(t, h.mem.d, exec)
				if e == nil || !e.IsEnded() || e.Outcome().Status != c.want {
					t.Fatalf("call execution %+v, want ended %s", e, c.want)
				}
			})
		}
	})
}

func callOut(s string, isError bool) toolrt.Outcome {
	return toolrt.Outcome{Result: &schema.ToolResult{Parts: []schema.ToolOutputPart{{Type: schema.ToolPartTypeText, Text: s}}}, IsError: isError}
}

// A background-deferred call whose handover fails to commit (for example
// because the run was stopped before RecordResults) immediately aborts the
// local detached call; a committed handover leaves it running.
func TestUncommittedBackgroundHandoverAbortsDetached(t *testing.T) {
	t.Parallel()
	harnesses(t, func(t *testing.T, newHarness harnessFactory) {
		yieldable := tool.Traits{Idempotent: tool.No, Yieldable: tool.Yes, ConcurrentSafe: tool.No}
		for _, stopBeforeCommit := range []bool{false, true} {
			t.Run(map[bool]string{false: "committed", true: "stopped_before_commit"}[stopBeforeCommit], func(t *testing.T) {
				t.Parallel()
				h := newHarness(t, turn{calls: []schema.ToolCall{call("c", "fetch", "{}")}, stop: "tool_calls"},
					turn{text: "done", stop: "stop"})
				var exec kernel.ExecID
				h.tool("fetch", yieldable, func(ctx context.Context, inv toolrt.Invocation) (toolrt.Outcome, error) {
					exec = inv.Exec
					if stopBeforeCommit {
						if _, err := h.mem.d.Exec.Cancel(ctx, execapp.CancelCmd{
							Owner: inv.Owner, ID: inv.RunExec, Reason: execdomain.UserStop,
						}); err != nil {
							t.Fatal(err)
						}
					}
					return toolrt.Outcome{
						Result:   callOut("running in background", false).Result,
						Deferred: &tool.Deferred{Kind: tool.DeferBackground, Exec: inv.Exec, Pos: inv.Pos, Handle: []byte("local")},
					}, nil
				})
				_, err := h.drive(context.Background(), false)
				if err != nil {
					t.Fatalf("drive: %v", err)
				}
				var want []kernel.ExecID
				if stopBeforeCommit {
					want = []kernel.ExecID{exec}
				}
				if got := h.abortedExecs(); !slices.Equal(got, want) {
					t.Fatalf("aborted = %v, want %v", got, want)
				}
			})
		}
	})
}
