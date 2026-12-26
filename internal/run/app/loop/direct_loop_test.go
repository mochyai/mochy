package loop_test

import (
	"context"
	"errors"
	"fmt"
	"go/parser"
	"go/token"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/cloudwego/eino/adk"
	einomodel "github.com/cloudwego/eino/components/model"
	"github.com/cloudwego/eino/schema"

	"github.com/mochyai/mochy/internal/kernel"
	modelapp "github.com/mochyai/mochy/internal/model/app"
	modeldomain "github.com/mochyai/mochy/internal/model/domain"
	"github.com/mochyai/mochy/internal/msg/wire"
	app "github.com/mochyai/mochy/internal/run/app/loop"
	domain "github.com/mochyai/mochy/internal/run/domain/loop"
	"github.com/mochyai/mochy/internal/runevent"
	"github.com/mochyai/mochy/internal/tool"
	"github.com/mochyai/mochy/internal/toolrt"
)

// No production file in internal/run/app/loop may import cloudwego/eino/adk
// after removing the ADK runner shell.
func TestLoopHasNoProductionADKImports(t *testing.T) {
	t.Parallel()
	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatal(err)
	}
	fset := token.NewFileSet()
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".go") || strings.HasSuffix(e.Name(), "_test.go") {
			continue
		}
		f, err := parser.ParseFile(fset, filepath.Join(".", e.Name()), nil, parser.ImportsOnly)
		if err != nil {
			t.Fatalf("parse %s: %v", e.Name(), err)
		}
		for _, imp := range f.Imports {
			if strings.Contains(imp.Path.Value, "cloudwego/eino/adk") {
				t.Fatalf("production file %s still imports %s", e.Name(), imp.Path.Value)
			}
		}
	}
}

// Length-truncation salvage with NextRoute (even when Fallback is nil) must
// release the current Bound and re-Bind on the persisted NextRoute before the
// next model call.
func TestLengthSalvageRebindsWithoutFallback(t *testing.T) {
	t.Parallel()
	harnesses(t, func(t *testing.T, newHarness harnessFactory) {
		repo := newMemRouteRepo()
		var binds, releases atomic.Int32
		sal := &modelapp.Salvage{
			Split: &modelapp.StreamSplit{
				Keep: schema.AssistantMessage("ok", []schema.ToolCall{
					{Index: ptr(0), ID: "c0", Type: "function", Function: schema.FunctionCall{Name: "Read", Arguments: `{}`}},
				}),
				Remnant: schema.AssistantMessage("", []schema.ToolCall{
					{Index: ptr(1), ID: "c1", Type: "function", Function: schema.FunctionCall{Name: "Read", Arguments: `{"cut":`}},
				}),
			},
			NextRoute: &modeldomain.RouteState{
				Run:     "r1",
				Channel: modeldomain.ChannelRef{ID: "ch-retry", Name: "Retry"},
				Calls:   1,
			},
			// Fallback intentionally nil: Retry stays on same channel with updated Calls.
		}
		h := newHarness(t,
			turn{
				raw: []*schema.Message{
					schema.AssistantMessage("ok", nil),
					callChunk(0, "c0", "Read", `{}`),
					callChunk(1, "c1", "Read", `{"cut":`),
					{Role: schema.Assistant, ResponseMeta: &schema.ResponseMeta{FinishReason: "length"}},
				},
				salvage: sal,
			},
			turn{text: "finished", stop: "stop"},
		)
		h.models = newTestModelRouter(repo)
		h.tool("Read", safeRead, reply("v"))
		h.bindFn = func(ctx context.Context, spec modelapp.CallSpec) (modelapp.Bound, error) {
			binds.Add(1)
			return modelapp.Bound{
				Model:          h.model,
				TakeSalvage:    h.model.takeSalvage,
				TakeRouteClear: h.model.takeRouteClear,
				Release:        func() { releases.Add(1) },
			}, nil
		}

		res := h.mustDrive(app.Ended)
		if res.Outcome.Kind != domain.OutcomeDone {
			t.Fatalf("outcome = %+v, want done", res.Outcome)
		}
		if binds.Load() != 2 || releases.Load() != 2 {
			t.Fatalf("binds=%d releases=%d, want 2/2 (must release and re-Bind after length salvage)", binds.Load(), releases.Load())
		}
	})
}

// When activeTraits holds a tool that was NOT declared in the round's frozen
// plan.Tools, the loop must NOT create an execution record or run the tool, and
// instead record an inactive tool result directly.
func TestUndeclaredToolInActiveTraitsNeverExecutes(t *testing.T) {
	t.Parallel()
	harnesses(t, func(t *testing.T, newHarness harnessFactory) {
		h := newHarness(t,
			turn{calls: []schema.ToolCall{call("c1", "SecretTool", `{}`)}, stop: "tool_calls"},
			turn{text: "done", stop: "stop"},
		)
		h.tool("VisibleTool", idem, reply("visible"))
		h.tool("SecretTool", idem, reply("secret-ran"))
		// Select returns only VisibleTool in snapshots, yet still exposes SecretTool in activeTraits.
		h.selectFn = func(owner kernel.OwnerID, sel tool.Selection) ([]wire.ToolSnapshot, map[string]tool.Traits) {
			vis, _ := h.Snapshot("VisibleTool")
			return []wire.ToolSnapshot{vis}, map[string]tool.Traits{
				"VisibleTool": idem,
				"SecretTool":  idem,
			}
		}

		res := h.mustDrive(app.Ended)
		if res.Outcome.Kind != domain.OutcomeDone {
			t.Fatalf("outcome = %+v, want done", res.Outcome)
		}
		if h.execCount("SecretTool") != 0 {
			t.Fatalf("undeclared tool SecretTool executed %d times, want 0", h.execCount("SecretTool"))
		}
		if h.worldResolves() != 0 {
			t.Fatalf("undeclared tool resolved world %d times, want 0", h.worldResolves())
		}
		gotRes := h.results()
		if len(gotRes) != 1 || !strings.Contains(gotRes[0], "no tool with this name") {
			t.Fatalf("results = %v, want inactive tool error", gotRes)
		}
	})
}

// When the tool set changes between rounds (ToolsHash drifts), Drive must
// release the old Bound and re-Bind with the updated tool declarations.
func TestToolsHashChangeRebindsBetweenRounds(t *testing.T) {
	t.Parallel()
	harnesses(t, func(t *testing.T, newHarness harnessFactory) {
		var binds, releases atomic.Int32
		h := newHarness(t,
			turn{calls: []schema.ToolCall{call("c1", "Flip", `{}`)}, stop: "tool_calls"},
			turn{text: "done", stop: "stop"},
		)
		h.tool("Flip", idem, func(context.Context, toolrt.Invocation) (toolrt.Outcome, error) {
			h.tool("SecondTool", idem, reply("two"))
			return reply("flipped")(context.Background(), toolrt.Invocation{})
		})
		h.bindFn = func(ctx context.Context, spec modelapp.CallSpec) (modelapp.Bound, error) {
			binds.Add(1)
			return modelapp.Bound{
				Model:   h.model,
				Release: func() { releases.Add(1) },
			}, nil
		}

		h.mustDrive(app.Ended)
		if binds.Load() != 2 || releases.Load() != 2 {
			t.Fatalf("binds=%d releases=%d, want 2/2 after ToolsHash changed", binds.Load(), releases.Load())
		}
		if len(h.model.toolsAt(0)) != 1 || len(h.model.toolsAt(1)) != 2 {
			t.Fatalf("bound tool counts = (%d, %d), want (1, 2)", len(h.model.toolsAt(0)), len(h.model.toolsAt(1)))
		}
	})
}

// A local error (such as restartRound returning ErrFenced when the lease is
// superseded mid-failover) must propagate immediately and NEVER consult
// TakeSalvage or trigger model failover.
func TestLocalRestartErrorNeverTriggersFailoverOrSalvage(t *testing.T) {
	t.Parallel()
	harnesses(t, func(t *testing.T, newHarness harnessFactory) {
		var salvageCalls, shouldFailoverCalls atomic.Int32
		h := newHarness(t,
			turn{
				raw:       []*schema.Message{schema.AssistantMessage("hi", nil)},
				streamErr: modelFailure{kind: runevent.FailureUnavailable},
			},
			turn{text: "second attempt cut by restartRound fence", stop: "stop"},
			turn{text: "third attempt must never run", stop: "stop"},
		)
		h.bindFn = func(ctx context.Context, spec modelapp.CallSpec) (modelapp.Bound, error) {
			return modelapp.Bound{
				Model: h.model,
				TakeSalvage: func() *modelapp.Salvage {
					salvageCalls.Add(1)
					return nil
				},
				Failover: &adk.ModelFailoverConfig[*schema.Message]{
					MaxRetries: 2,
					ShouldFailover: func(ctx context.Context, partial *schema.Message, err error) bool {
						shouldFailoverCalls.Add(1)
						// Supersede the branch lease right before restartRound runs so restartRound returns ErrFenced.
						h.mem.TakeLease()
						return true
					},
					GetFailoverModel: func(ctx context.Context, fc *adk.FailoverContext[*schema.Message]) (einomodel.BaseModel[*schema.Message], []*schema.Message, error) {
						return h.model, nil, nil
					},
				},
			}, nil
		}

		res, err := h.drive(t.Context(), false)
		if err != nil {
			t.Fatalf("Drive err = %v, want clean LeaseLost DriveResult", err)
		}
		if res.Kind != app.LeaseLost {
			t.Fatalf("Drive kind = %s, want LeaseLost", res.Kind)
		}
		if shouldFailoverCalls.Load() != 1 {
			t.Fatalf("ShouldFailover called %d times, want 1 (local ErrFenced must not trigger failover)", shouldFailoverCalls.Load())
		}
		if salvageCalls.Load() != 0 {
			t.Fatalf("TakeSalvage called %d times on local ErrFenced, want 0", salvageCalls.Load())
		}
	})
}

// An empty model stream (0 chunks before io.EOF) must complete cleanly as an
// empty assistant turn without crashing or hanging.
func TestEmptyModelStreamHandledAsEmptyTurn(t *testing.T) {
	t.Parallel()
	harnesses(t, func(t *testing.T, newHarness harnessFactory) {
		h := newHarness(t, turn{raw: []*schema.Message{}})
		res := h.mustDrive(app.Ended)
		if res.Outcome.Kind != domain.OutcomeDone {
			t.Fatalf("empty stream outcome = %+v, want OutcomeDone", res.Outcome)
		}
		if h.model.calls() != 1 {
			t.Fatalf("model calls = %d, want 1", h.model.calls())
		}
	})
}

// Failover passes the partial concatenated message and a populated
// FailoverContext to ShouldFailover/GetFailoverModel and swaps to the failover
// model on the next try.
func TestDirectFailoverPassesPartialMessageAndSwapsModel(t *testing.T) {
	t.Parallel()
	harnesses(t, func(t *testing.T, newHarness harnessFactory) {
		var sawPartial string
		var sawFC *modelapp.FailoverContext
		backup := &fakeModel{turns: []turn{{text: "recovered", stop: "stop"}}}
		h := newHarness(t, turn{
			raw:       []*schema.Message{schema.AssistantMessage("partial-text", nil)},
			streamErr: errors.New("upstream reset"),
		})
		h.bindFn = func(ctx context.Context, spec modelapp.CallSpec) (modelapp.Bound, error) {
			return modelapp.Bound{
				Model: h.model,
				Failover: &adk.ModelFailoverConfig[*schema.Message]{
					MaxRetries: 1,
					ShouldFailover: func(ctx context.Context, partial *schema.Message, err error) bool {
						if partial != nil {
							sawPartial = partial.Content
						}
						return true
					},
					GetFailoverModel: func(ctx context.Context, fc *adk.FailoverContext[*schema.Message]) (einomodel.BaseModel[*schema.Message], []*schema.Message, error) {
						sawFC = fc
						return backup, nil, nil
					},
				},
			}, nil
		}

		res := h.mustDrive(app.Ended)
		if res.Outcome.Kind != domain.OutcomeDone {
			t.Fatalf("outcome = %+v, want done", res.Outcome)
		}
		if sawPartial != "partial-text" {
			t.Fatalf("ShouldFailover partial = %q, want %q", sawPartial, "partial-text")
		}
		if sawFC == nil || sawFC.FailoverAttempt != 1 || len(sawFC.InputMessages) == 0 ||
			sawFC.LastOutputMessage == nil || sawFC.LastOutputMessage.Content != "partial-text" || sawFC.LastErr == nil {
			t.Fatalf("unexpected FailoverContext = %+v", sawFC)
		}
		if backup.calls() != 1 {
			t.Fatalf("backup model calls = %d, want 1", backup.calls())
		}
	})
}

type spyToolsModel struct {
	inner          einomodel.ToolCallingChatModel
	withToolsCalls *atomic.Int32
	streamWithOpts *atomic.Int32
}

func (s *spyToolsModel) Generate(ctx context.Context, in []*schema.Message, opts ...einomodel.Option) (*schema.Message, error) {
	return s.inner.Generate(ctx, in, opts...)
}

func (s *spyToolsModel) Stream(ctx context.Context, in []*schema.Message, opts ...einomodel.Option) (*schema.StreamReader[*schema.Message], error) {
	if len(opts) > 0 {
		s.streamWithOpts.Add(1)
	}
	return s.inner.Stream(ctx, in, opts...)
}

func (s *spyToolsModel) WithTools(tools []*schema.ToolInfo) (einomodel.ToolCallingChatModel, error) {
	s.withToolsCalls.Add(1)
	bound, err := s.inner.WithTools(tools)
	if err != nil {
		return nil, err
	}
	return &spyToolsModel{inner: bound, withToolsCalls: s.withToolsCalls, streamWithOpts: s.streamWithOpts}, nil
}

// Tools must be bound via Bound.Model.WithTools(toolInfos) so candidate-level
// capability checks and failover tool state work, while Stream receives zero
// per-call WithTools options.
func TestWithToolsCalledOnBoundModelZeroStreamCallOptions(t *testing.T) {
	t.Parallel()
	harnesses(t, func(t *testing.T, newHarness harnessFactory) {
		var withToolsCalls, streamOpts atomic.Int32
		h := newHarness(t,
			turn{calls: []schema.ToolCall{call("c1", "Read", `{}`)}, stop: "tool_calls"},
			turn{text: "done", stop: "stop"},
		)
		h.tool("Read", safeRead, reply("ok"))
		h.bindFn = func(ctx context.Context, spec modelapp.CallSpec) (modelapp.Bound, error) {
			return modelapp.Bound{
				Model: &spyToolsModel{inner: h.model, withToolsCalls: &withToolsCalls, streamWithOpts: &streamOpts},
			}, nil
		}

		res := h.mustDrive(app.Ended)
		if res.Outcome.Kind != domain.OutcomeDone {
			t.Fatalf("outcome = %+v, want done", res.Outcome)
		}
		if withToolsCalls.Load() != 1 {
			t.Fatalf("WithTools calls = %d, want 1", withToolsCalls.Load())
		}
		if streamOpts.Load() != 0 {
			t.Fatalf("Stream called with options %d times, want 0", streamOpts.Load())
		}
		if len(h.model.toolsAt(0)) != 1 || len(h.model.toolsAt(1)) != 1 {
			t.Fatalf("model saw tool counts (%d, %d), want (1, 1)", len(h.model.toolsAt(0)), len(h.model.toolsAt(1)))
		}
	})
}

// A schema.ConcatMessages failure while assembling partial chunks on stream
// interruption is a local error: it must propagate immediately and NEVER enter
// failover or salvage.
func TestConcatErrorOnStreamInterruptionNeverTriggersFailoverOrSalvage(t *testing.T) {
	t.Parallel()
	harnesses(t, func(t *testing.T, newHarness harnessFactory) {
		var failoverCalls, salvageCalls atomic.Int32
		h := newHarness(t, turn{
			raw: []*schema.Message{
				{Role: schema.Assistant, Content: "a"},
				{Role: schema.User, Content: "conflicting role forces ConcatMessages error"},
			},
			streamErr: errors.New("upstream reset"),
		})
		h.bindFn = func(ctx context.Context, spec modelapp.CallSpec) (modelapp.Bound, error) {
			return modelapp.Bound{
				Model: h.model,
				TakeSalvage: func() *modelapp.Salvage {
					salvageCalls.Add(1)
					return nil
				},
				Failover: &adk.ModelFailoverConfig[*schema.Message]{
					MaxRetries: 1,
					ShouldFailover: func(ctx context.Context, partial *schema.Message, err error) bool {
						failoverCalls.Add(1)
						return true
					},
					GetFailoverModel: func(ctx context.Context, fc *adk.FailoverContext[*schema.Message]) (einomodel.BaseModel[*schema.Message], []*schema.Message, error) {
						return h.model, nil, nil
					},
				},
			}, nil
		}

		_, err := h.drive(t.Context(), false)
		if err == nil {
			t.Fatal("expected ConcatMessages error, got nil")
		}
		if failoverCalls.Load() != 0 || salvageCalls.Load() != 0 {
			t.Fatalf("failover=%d salvage=%d on ConcatMessages error, want 0/0", failoverCalls.Load(), salvageCalls.Load())
		}
	})
}

// Wrapped io.EOF from upstream is a stream error, NOT normal stream completion,
// so it must enter ShouldFailover rather than silently terminating the turn.
func TestWrappedEOFEntersStreamErrModel(t *testing.T) {
	t.Parallel()
	harnesses(t, func(t *testing.T, newHarness harnessFactory) {
		var failoverCalls atomic.Int32
		backup := &fakeModel{turns: []turn{{text: "recovered", stop: "stop"}}}
		h := newHarness(t, turn{
			raw:       []*schema.Message{schema.AssistantMessage("cut", nil)},
			streamErr: fmt.Errorf("upstream truncated body: %w", io.EOF),
		})
		h.bindFn = func(ctx context.Context, spec modelapp.CallSpec) (modelapp.Bound, error) {
			return modelapp.Bound{
				Model: h.model,
				Failover: &adk.ModelFailoverConfig[*schema.Message]{
					MaxRetries: 1,
					ShouldFailover: func(ctx context.Context, partial *schema.Message, err error) bool {
						failoverCalls.Add(1)
						return true
					},
					GetFailoverModel: func(ctx context.Context, fc *adk.FailoverContext[*schema.Message]) (einomodel.BaseModel[*schema.Message], []*schema.Message, error) {
						return backup, nil, nil
					},
				},
			}, nil
		}

		res := h.mustDrive(app.Ended)
		if res.Outcome.Kind != domain.OutcomeDone {
			t.Fatalf("outcome = %+v, want done", res.Outcome)
		}
		if failoverCalls.Load() != 1 || backup.calls() != 1 {
			t.Fatalf("failover=%d backup=%d, want 1/1 for wrapped io.EOF", failoverCalls.Load(), backup.calls())
		}
	})
}

// If ctx is canceled right as a length-terminated stream finishes at EOF,
// cancellation must propagate without consuming TakeSalvage.
func TestCanceledContextAtLengthEOFSkipsSalvage(t *testing.T) {
	t.Parallel()
	harnesses(t, func(t *testing.T, newHarness harnessFactory) {
		cancelCause := errors.New("attempt canceled at EOF")
		ctx, cancel := context.WithCancelCause(t.Context())
		defer cancel(nil)

		var salvageCalls atomic.Int32
		h := newHarness(t, turn{
			raw: []*schema.Message{
				schema.AssistantMessage("partial", nil),
				{Role: schema.Assistant, ResponseMeta: &schema.ResponseMeta{FinishReason: "length"}},
			},
			pace: func(i int) {
				if i == 1 {
					cancel(cancelCause)
				}
			},
		})
		h.bindFn = func(ctx context.Context, spec modelapp.CallSpec) (modelapp.Bound, error) {
			return modelapp.Bound{
				Model: h.model,
				TakeSalvage: func() *modelapp.Salvage {
					salvageCalls.Add(1)
					return &modelapp.Salvage{Split: &modelapp.StreamSplit{Keep: schema.AssistantMessage("partial", nil)}}
				},
			}, nil
		}

		_, err := h.drive(ctx, false)
		if !errors.Is(err, cancelCause) {
			t.Fatalf("Drive err = %v, want %v", err, cancelCause)
		}
		if salvageCalls.Load() != 0 {
			t.Fatalf("TakeSalvage called %d times on canceled length EOF, want 0", salvageCalls.Load())
		}
	})
}
