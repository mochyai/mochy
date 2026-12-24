package loop_test

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"

	"github.com/cloudwego/eino/schema"

	agentdomain "github.com/mochyai/mochy/internal/agent/domain"
	"github.com/mochyai/mochy/internal/execenv"
	"github.com/mochyai/mochy/internal/inject"
	"github.com/mochyai/mochy/internal/msg/wire"
	app "github.com/mochyai/mochy/internal/run/app/loop"
	rundomain "github.com/mochyai/mochy/internal/run/domain"
	domain "github.com/mochyai/mochy/internal/run/domain/loop"
	"github.com/mochyai/mochy/internal/runevent"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/tool"
	"github.com/mochyai/mochy/internal/toolrt"
	"github.com/mochyai/mochy/internal/toolrt/pathpolicytest"
)

type testPolicyResolver struct {
	prefix  string
	world   execenv.World
	err     error
	observe func(toolrt.PathPolicyReq)
	enabled atomic.Bool
}

func (r *testPolicyResolver) ResolvePathPolicy(_ context.Context, req toolrt.PathPolicyReq) (*toolrt.PathPolicy, error) {
	if r.observe != nil {
		r.observe(req)
	}
	if r.err != nil {
		return nil, r.err
	}
	if (req.SourceKind == string(agentdomain.RefBuiltin) && req.SourceID == rundomain.MaintenancePresetID) || r.enabled.Load() {
		p := toolrt.AllowOnlyPaths(toolrt.PathRule{Space: toolrt.PathSpaceCloud, Prefix: r.prefix})
		p.World = r.world
		return p, nil
	}
	return nil, nil
}

func hiddenPolicyRequest() toolrt.PathPolicyReq {
	return toolrt.PathPolicyReq{
		Owner: "o1", Tree: "t1", Branch: "b1", Run: "r1",
		SourceKind: string(agentdomain.RefBuiltin), SourceID: rundomain.MaintenancePresetID, Hidden: true,
	}
}

func TestPathPolicyResolverContract(t *testing.T) {
	t.Parallel()
	r := &testPolicyResolver{prefix: ".agents/memories"}
	pathpolicytest.Run(t, r, hiddenPolicyRequest(), toolrt.PathRule{Space: toolrt.PathSpaceCloud, Prefix: r.prefix}, nil)
}

type sourceAwareEpochContrib struct {
	seen  []inject.EpochReq
	calls int
}

func (c *sourceAwareEpochContrib) EpochEnabled(context.Context, store.Snapshot, inject.EpochScopeReq) (bool, error) {
	return true, nil
}

func (c *sourceAwareEpochContrib) ContributeEpoch(_ context.Context, req inject.EpochReq) ([]string, error) {
	c.seen = append(c.seen, req)
	if req.SourceKind == string(agentdomain.RefBuiltin) && req.SourceID == rundomain.MaintenancePresetID {
		return nil, nil
	}
	c.calls++
	return []string{"foreground memory summary"}, nil
}

func TestLoopWiresPathPolicyFromResolverPerRound(t *testing.T) {
	t.Parallel()
	h := newMemHarness(t,
		// Round 1: resolver returns nil.
		turn{calls: []schema.ToolCall{call("c1", "fetch", "{}")}, stop: "tool_calls"},
		// Round 2: resolver returns an AllowOnly policy dynamically on re-query.
		turn{calls: []schema.ToolCall{call("c2", "write_mem", "{}")}, stop: "tool_calls"},
		turn{text: "done", stop: "stop"},
	)
	resolver := &testPolicyResolver{prefix: ".agents/memories"}
	h.pathPolicy = resolver

	var policies []*toolrt.PathPolicy
	h.tool("fetch", idem, func(_ context.Context, inv toolrt.Invocation) (toolrt.Outcome, error) {
		policies = append(policies, inv.PathPolicy)
		// Enable jail before round 2 so dynamic re-resolution picks it up.
		resolver.enabled.Store(true)
		return toolrt.Outcome{
			Result:  &schema.ToolResult{Parts: []schema.ToolOutputPart{{Type: schema.ToolPartTypeText, Text: "external"}}},
			Sources: []wire.SourceID{"web:https://example.com"},
		}, nil
	})
	h.tool("write_mem", idem, func(_ context.Context, inv toolrt.Invocation) (toolrt.Outcome, error) {
		policies = append(policies, inv.PathPolicy)
		if err := inv.PathPolicy.Check(toolrt.PathSpaceCloud, toolrt.PathWrite, "outside/file.md"); !errors.Is(err, toolrt.ErrPathDenied) {
			t.Errorf("round 2 write_mem Check = %v, want ErrPathDenied", err)
		}
		if err := inv.PathPolicy.Check(toolrt.PathSpaceCloud, toolrt.PathWrite, ".agents/memories/global/summary.md"); err != nil {
			t.Errorf("round 2 write_mem Check inside jail = %v, want nil", err)
		}
		return toolrt.Outcome{
			Result: &schema.ToolResult{Parts: []schema.ToolOutputPart{{Type: schema.ToolPartTypeText, Text: "ok"}}},
		}, nil
	})

	res, err := h.drive(t.Context(), false)
	if err != nil || res.Kind != app.Ended {
		t.Fatalf("drive = (%+v, %v), want Ended", res, err)
	}
	if len(policies) != 2 {
		t.Fatalf("observed %d tool calls, want 2", len(policies))
	}
	if policies[0] != nil {
		t.Fatalf("round 1 policy = %+v, want nil", policies[0])
	}
	if policies[1] == nil {
		t.Fatal("round 2 policy = nil, want AllowOnly policy")
	}
}

func TestLoopPathPolicyResolverFailsClosed(t *testing.T) {
	t.Parallel()
	h := newMemHarness(t,
		turn{calls: []schema.ToolCall{call("c1", "write_mem", "{}")}, stop: "tool_calls"},
		turn{text: "unreachable", stop: "stop"},
	)
	wantErr := errors.New("policy store unavailable")
	h.pathPolicy = &testPolicyResolver{err: wantErr}

	called := false
	h.tool("write_mem", idem, func(context.Context, toolrt.Invocation) (toolrt.Outcome, error) {
		called = true
		return toolrt.Outcome{}, nil
	})

	if _, err := h.drive(t.Context(), false); !errors.Is(err, wantErr) {
		t.Fatalf("drive err = %v, want %v", err, wantErr)
	}
	if h.model.calls() != 0 || h.worldResolves() != 0 {
		t.Fatalf("resolver error reached model %d times, world %d times", h.model.calls(), h.worldResolves())
	}
	if called {
		t.Fatal("tool ran despite PathPolicyResolver error")
	}
}

func TestLoopHiddenRunUsesPolicyWorldAndFiltersEveryRunAndWorldTools(t *testing.T) {
	t.Parallel()
	h := newMemHarness(t,
		turn{calls: []schema.ToolCall{call("c1", "read_mem", "{}")}, stop: "tool_calls"},
		turn{text: "updated", stop: "stop"},
	)
	rootDir := t.TempDir()
	rw, err := execenv.NewRootWorld(rootDir)
	if err != nil {
		t.Fatal(err)
	}
	ec := &sourceAwareEpochContrib{}
	h.epochContrib = []inject.EpochContributor{ec}
	h.pathPolicy = &testPolicyResolver{prefix: ".agents/memories", world: rw, observe: func(req toolrt.PathPolicyReq) {
		if want := hiddenPolicyRequest(); req != want {
			t.Errorf("PathPolicyReq = %+v, want %+v", req, want)
		}
	}}
	h.spec = func(sp *app.AttemptSpec) {
		sp.Hidden = true
		sp.SourceKind = string(agentdomain.RefBuiltin)
		sp.SourceID = rundomain.MaintenancePresetID
	}

	var gotWorld execenv.World
	var gotPolicy *toolrt.PathPolicy
	h.tool("read_mem", idem, func(_ context.Context, inv toolrt.Invocation) (toolrt.Outcome, error) {
		gotWorld = inv.World
		gotPolicy = inv.PathPolicy
		return toolrt.Outcome{
			Result: &schema.ToolResult{Parts: []schema.ToolOutputPart{{Type: schema.ToolPartTypeText, Text: "ok"}}},
		}, nil
	})
	h.tool("ask_user", tool.Traits{Idempotent: tool.No, Yieldable: tool.No, ConcurrentSafe: tool.No, EveryRun: true}, func(context.Context, toolrt.Invocation) (toolrt.Outcome, error) {
		return toolrt.Outcome{}, nil
	})
	h.tool("run_shell", tool.Traits{Idempotent: tool.No, Yieldable: tool.No, ConcurrentSafe: tool.No, Needs: tool.Needs{World: true}}, func(context.Context, toolrt.Invocation) (toolrt.Outcome, error) {
		return toolrt.Outcome{}, nil
	})

	res, err := h.drive(t.Context(), false)
	if err != nil || res.Kind != app.Ended {
		t.Fatalf("drive = (%+v, %v), want Ended", res, err)
	}
	if len(ec.seen) == 0 || ec.seen[0].SourceID != rundomain.MaintenancePresetID || ec.calls != 0 {
		t.Fatalf("EpochContributor seen=%+v calls=%d, want source propagated and self-skipped", ec.seen, ec.calls)
	}
	if h.worldResolves() != 0 {
		t.Fatalf("Ports.Worlds.Do called %d times on policy-world run, want 0", h.worldResolves())
	}
	if gotWorld != rw {
		t.Fatalf("tool World = %v, want Policy.World", gotWorld)
	}
	if gotPolicy == nil {
		t.Fatal("tool received nil PathPolicy")
	}
	if err := gotPolicy.Check(toolrt.PathSpaceCloud, toolrt.PathRead, "outside/file.md"); !errors.Is(err, toolrt.ErrPathDenied) {
		t.Fatalf("jail check outside = %v, want ErrPathDenied", err)
	}
	// Verify EveryRun and Needs.World tools were filtered out of the declared
	// tool list sent to the model (RootWorld has Process=false).
	var sawRead bool
	for _, info := range h.model.toolsAt(0) {
		if info.Name == "read_mem" {
			sawRead = true
		}
		if info.Name == "ask_user" || info.Name == "run_shell" {
			t.Fatalf("hidden/non-process run exposed forbidden tool %q in model declarations", info.Name)
		}
	}
	if !sawRead {
		t.Fatal("hidden run omitted read_mem from model declarations")
	}
}

func TestLoopCloudOnlyPolicyNeverResolvesBranchWorld(t *testing.T) {
	t.Parallel()
	h := newMemHarness(t,
		turn{calls: []schema.ToolCall{call("c1", "read_mem", "{}")}, stop: "tool_calls"},
		turn{text: "updated", stop: "stop"},
	)
	h.worldErr = errors.New("branch world resolver must not be called")
	h.pathPolicy = &testPolicyResolver{prefix: ".agents/memories"}
	h.spec = func(sp *app.AttemptSpec) {
		sp.Hidden = true
		sp.SourceKind = string(agentdomain.RefBuiltin)
		sp.SourceID = rundomain.MaintenancePresetID
	}

	var gotWorld execenv.World
	h.tool("read_mem", idem, func(_ context.Context, inv toolrt.Invocation) (toolrt.Outcome, error) {
		gotWorld = inv.World
		return toolrt.Outcome{
			Result: &schema.ToolResult{Parts: []schema.ToolOutputPart{{Type: schema.ToolPartTypeText, Text: "ok"}}},
		}, nil
	})

	res, err := h.drive(t.Context(), false)
	if err != nil || res.Kind != app.Ended {
		t.Fatalf("drive = (%+v, %v), want Ended", res, err)
	}
	if h.worldResolves() != 0 {
		t.Fatalf("Ports.Worlds.Do called %d times on cloud-only policy run, want 0", h.worldResolves())
	}
	if gotWorld != nil {
		t.Fatalf("cloud-only policy tool received non-nil World %T, want nil", gotWorld)
	}
}

// A built-in hidden run whose PathPolicy resolves to nil (for example when the
// subsystem that owns its policy is disabled across a server restart) MUST fail
// closed before making any model call or resolving any branch world.
func TestLoopHiddenRunFailsClosedWhenPathPolicyNil(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name     string
		resolver toolrt.PathPolicyResolver
	}{
		{"nil resolver", nil},
		{"resolver returns nil policy", &testPolicyResolver{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			h := newMemHarness(t, turn{text: "must not run", stop: "stop"})
			h.worldErr = errors.New("branch world resolver must not be called")
			h.pathPolicy = tc.resolver
			h.tool("run_shell", tool.Traits{Idempotent: tool.No, Yieldable: tool.No, ConcurrentSafe: tool.No, Needs: tool.Needs{World: true}}, reply("boom"))
			h.spec = func(sp *app.AttemptSpec) {
				sp.Hidden = true
				sp.SourceKind = string(agentdomain.RefBuiltin)
				sp.SourceID = "builtin:unknown_disabled"
			}

			res, err := h.drive(t.Context(), false)
			if err != nil {
				t.Fatalf("drive returned err = %v, want terminal OutcomeFailed", err)
			}
			if res.Kind != app.Ended || res.Outcome.Kind != domain.OutcomeFailed || res.Outcome.Failure != runevent.FailureUnavailable {
				t.Fatalf("drive = %+v, want Ended/OutcomeFailed/FailureUnavailable", res)
			}
			if h.model.calls() != 0 {
				t.Fatalf("model calls = %d, want 0 on fail-closed hidden run", h.model.calls())
			}
			if h.worldResolves() != 0 {
				t.Fatalf("world resolves = %d, want 0 on fail-closed hidden run", h.worldResolves())
			}
		})
	}
}
