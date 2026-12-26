package loop_test

import (
	"context"
	"testing"

	"github.com/cloudwego/eino/schema"

	modelapp "github.com/mochyai/mochy/internal/model/app"
	app "github.com/mochyai/mochy/internal/run/app/loop"
	"github.com/mochyai/mochy/internal/tool"
	"github.com/mochyai/mochy/internal/toolrt"
)

// bindSpy records the CallSpec the attempt binds its model with.
type bindSpy struct {
	*harness
	got *modelapp.CallSpec
}

func (b bindSpy) Bind(ctx context.Context, s modelapp.CallSpec) (modelapp.Bound, error) {
	*b.got = s
	return b.harness.Bind(ctx, s)
}

// The model is bound with the run's tree, branch and lineage from the
// attempt spec run pushed down.
func TestModelBoundWithPushedLineage(t *testing.T) {
	t.Parallel()
	harnesses(t, func(t *testing.T, newHarness harnessFactory) {
		h := newHarness(t, turn{text: "done", stop: "stop"})
		var got modelapp.CallSpec
		h.ports = func(p *app.Ports) { p.Models = bindSpy{harness: h, got: &got} }
		h.mem.useRun("rx2", "r2", "r0")
		lease := h.mem.TakeLease()
		spec := app.AttemptSpec{Run: "r2", Exec: "rx2", Owner: "o1", Tree: "t1", Branch: "b1", RootRun: "r0",
			ParentRun: "r1", AdmitKey: "k2", Lease: lease}
		spec.Config.Model, spec.Config.Thinking = "m1", "high"
		if _, err := h.driver().Drive(context.Background(), app.DriveInput{Spec: spec}); err != nil {
			t.Fatal(err)
		}
		got.Notices = nil
		want := modelapp.CallSpec{Owner: "o1", Tree: "t1", Branch: "b1", Run: "r2", Root: "r0", Parent: "r1",
			RunExec: "rx2", Lease: lease, Admit: "k2", Purpose: app.PurposeRun, Model: "m1", Thinking: "high", AllowSalvage: true}
		if got != want {
			t.Fatalf("call spec = %+v\nwant %+v", got, want)
		}
	})
}

// A tool call's scope carries the run's root run, so a tool bounds what it
// sees to the root lineage without reading the run.
func TestToolScopeCarriesRootRun(t *testing.T) {
	t.Parallel()
	harnesses(t, func(t *testing.T, newHarness harnessFactory) {
		h := newHarness(t,
			turn{calls: []schema.ToolCall{{ID: "c1", Function: schema.FunctionCall{Name: "probe", Arguments: "{}"}}}, stop: "tool_calls"},
			turn{text: "done", stop: "stop"})
		var got toolrt.Scope
		h.tool("probe", tool.Traits{ConcurrentSafe: tool.Yes}, func(_ context.Context, inv toolrt.Invocation) (toolrt.Outcome, error) {
			got = inv.Scope
			return reply("ok")(context.Background(), inv)
		})
		h.mem.useRun("rx2", "r2", "r0")
		spec := app.AttemptSpec{Run: "r2", Exec: "rx2", Owner: "o1", Tree: "t1", Branch: "b1", RootRun: "r0",
			ParentRun: "r1", Lease: h.mem.TakeLease()}
		if _, err := h.driver().Drive(context.Background(), app.DriveInput{Spec: spec}); err != nil {
			t.Fatal(err)
		}
		if got.Run != "r2" || got.RootRun != "r0" {
			t.Fatalf("tool scope run %q root %q, want r2 under r0", got.Run, got.RootRun)
		}
	})
}
