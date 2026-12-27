package loop_test

import (
	"context"
	"errors"
	"testing"

	"github.com/cloudwego/eino/schema"

	"github.com/mochyai/mochy/internal/run/app/loop"
	"github.com/mochyai/mochy/internal/tool"
	"github.com/mochyai/mochy/internal/toolrt"
	toolsdomain "github.com/mochyai/mochy/internal/tools/domain"
)

// TestEnvLockPathPolicyAppliesIndependentOfHidden verifies that EnvLockPathPolicy
// keeps space:/ readable while denying space:/ writes for BOTH visible and
// hidden runs when the branch is locked/isolated, leaving workspace paths allowed
// (and intersecting with any RunScopeContributor policy).
func TestEnvLockPathPolicyAppliesIndependentOfHidden(t *testing.T) {
	t.Parallel()
	for _, hidden := range []bool{false, true} {
		name := "visible"
		if hidden {
			name = "hidden"
		}
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			h := newMemHarness(t,
				turn{calls: []schema.ToolCall{call("c1", "Read", "{}")}, stop: "tool_calls"},
				turn{text: "done", stop: "stop"},
			)
			h.spec = func(sp *loop.AttemptSpec) {
				sp.Isolated = true
				sp.Hidden = hidden
				sp.Config.Selection = tool.Selection{Mode: "agent", Groups: []string{toolsdomain.GroupFS}}
			}
			if hidden {
				h.runScopeContrib = []loop.RunScopeContributor{
					staticScopeContrib(loop.RunScope{
						TrustedHidden: true,
						PathPolicy: &toolrt.PathPolicy{
							AllowOnly: []toolrt.PathRule{{Space: toolrt.PathSpaceCloud, Prefix: "Documents"}},
						},
						AllowedTools: []tool.ToolName{"Read"},
					}),
				}
			}

			var gotPolicy *toolrt.PathPolicy
			var gotHidden bool
			h.tool("Read", tool.Traits{Idempotent: tool.Yes, ConcurrentSafe: tool.Yes, Group: toolsdomain.GroupFS}, func(_ context.Context, inv toolrt.Invocation) (toolrt.Outcome, error) {
				gotPolicy = inv.PathPolicy
				gotHidden = inv.Hidden
				return toolrt.Outcome{
					Result: &schema.ToolResult{Parts: []schema.ToolOutputPart{{Type: schema.ToolPartTypeText, Text: "ok"}}},
				}, nil
			})

			res, err := h.drive(t.Context(), false)
			if err != nil || res.Kind != loop.Ended {
				t.Fatalf("drive = %+v, %v", res, err)
			}
			if gotHidden != hidden {
				t.Fatalf("Scope.Hidden = %v, want %v", gotHidden, hidden)
			}
			if gotPolicy == nil {
				t.Fatal("expected non-nil EnvLockPathPolicy")
			}
			if !hidden {
				if err := gotPolicy.Check(toolrt.PathSpaceWorld, toolrt.PathWrite, "/tmp/work"); err != nil {
					t.Fatalf("workspace write denied: %v", err)
				}
			}
			if err := gotPolicy.Check(toolrt.PathSpaceCloud, toolrt.PathRead, "Documents/report.md"); err != nil {
				t.Fatalf("locked space:/ read should succeed: %v", err)
			}
			if err := gotPolicy.Check(toolrt.PathSpaceCloud, toolrt.PathWrite, "Documents/report.md"); !errors.Is(err, toolrt.ErrPathDenied) {
				t.Fatalf("locked space:/ write = %v, want ErrPathDenied", err)
			}
		})
	}
}
