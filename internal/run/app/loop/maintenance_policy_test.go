package loop_test

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/cloudwego/eino/schema"

	agentdomain "github.com/mochyai/mochy/internal/agent/domain"
	"github.com/mochyai/mochy/internal/execenv"
	modeldomain "github.com/mochyai/mochy/internal/model/domain"
	app "github.com/mochyai/mochy/internal/run/app/loop"
	rundomain "github.com/mochyai/mochy/internal/run/domain"
	domain "github.com/mochyai/mochy/internal/run/domain/loop"
	"github.com/mochyai/mochy/internal/runevent"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/tool"
	"github.com/mochyai/mochy/internal/toolrt"
	toolsdomain "github.com/mochyai/mochy/internal/tools/domain"
)

type sourceAwareEpochContrib struct {
	seen  []app.EpochScopeReq
	calls int
}

func (c *sourceAwareEpochContrib) EpochEnabled(_ context.Context, _ store.Snapshot, req app.EpochScopeReq) (app.EpochScopeState, error) {
	c.seen = append(c.seen, req)
	if req.SourceKind == string(agentdomain.RefBuiltin) && req.SourceID == rundomain.MaintenancePresetID {
		return app.EpochScopeState{}, nil
	}
	return app.EpochScopeState{Enabled: true}, nil
}

func (c *sourceAwareEpochContrib) ContributeEpoch(_ context.Context, _ app.EpochReq) ([]string, error) {
	c.calls++
	return []string{"foreground memory summary"}, nil
}

func registerMaintenanceToolUniverse(h *harness, onDisallowed func(name string), onMemoryRead func(toolrt.Invocation)) {
	memReadTrait := tool.Traits{Idempotent: tool.Yes, ConcurrentSafe: tool.Yes, Group: tool.GroupMemory, Modes: []string{"agent"}, NoSpill: true}
	memWriteTrait := tool.Traits{Idempotent: tool.No, ConcurrentSafe: tool.No, Group: tool.GroupMemory, Modes: []string{"agent"}, NoSpill: true}
	sessTrait := tool.Traits{Idempotent: tool.Yes, ConcurrentSafe: tool.Yes, Group: tool.GroupSessions, Modes: []string{"agent"}}

	h.tool("MemoryList", memReadTrait, reply(`{"cards":[]}`))
	h.tool("MemorySearch", memReadTrait, reply(`{"hits":[]}`))
	h.tool("MemoryRead", memReadTrait, func(_ context.Context, inv toolrt.Invocation) (toolrt.Outcome, error) {
		if onMemoryRead != nil {
			onMemoryRead(inv)
		}
		return toolrt.Outcome{Result: &schema.ToolResult{Parts: []schema.ToolOutputPart{{Type: schema.ToolPartTypeText, Text: "ok"}}}}, nil
	})
	h.tool("MemoryWrite", memWriteTrait, reply(`{"ok":true}`))
	h.tool("MemoryDelete", memWriteTrait, reply(`{"deleted":true}`))
	h.tool("ListSessions", sessTrait, reply(`[]`))
	h.tool("ReadSession", sessTrait, reply(`{}`))

	// Negative controls: ordinary non-EveryRun extra tool inside GroupMemory,
	// implicit attachment reader (Read in GroupFS), EveryRun tool, and World tool.
	h.tool("MemoryDebugDump", memReadTrait, func(_ context.Context, _ toolrt.Invocation) (toolrt.Outcome, error) {
		onDisallowed("MemoryDebugDump")
		return reply("leak")(context.Background(), toolrt.Invocation{})
	})
	h.tool("Read", tool.Traits{Idempotent: tool.Yes, ConcurrentSafe: tool.Yes, Group: toolsdomain.GroupFS}, func(_ context.Context, _ toolrt.Invocation) (toolrt.Outcome, error) {
		onDisallowed("Read")
		return reply("leak")(context.Background(), toolrt.Invocation{})
	})
	h.tool("AskUserQuestion", tool.Traits{Idempotent: tool.No, Yieldable: tool.No, ConcurrentSafe: tool.No, EveryRun: true, Group: tool.GroupMemory}, func(_ context.Context, _ toolrt.Invocation) (toolrt.Outcome, error) {
		onDisallowed("AskUserQuestion")
		return reply("leak")(context.Background(), toolrt.Invocation{})
	})
	h.tool("Bash", tool.Traits{Idempotent: tool.No, Yieldable: tool.No, ConcurrentSafe: tool.No, Group: tool.GroupMemory, Needs: tool.Needs{World: true}}, func(_ context.Context, _ toolrt.Invocation) (toolrt.Outcome, error) {
		onDisallowed("Bash")
		return reply("leak")(context.Background(), toolrt.Invocation{})
	})
}

// Hidden maintenance runs enforce a hardcoded exact-tool-name allowlist AFTER
// Select (5 exact tools for Gardener, 7 exact tools for Librarian) even with an
// image-capable model and even when an ordinary non-EveryRun extra tool is
// registered in GroupMemory; direct invocation of any disallowed tool is
// refused without executing its handler, and the branch world is never resolved.
func TestLoopHiddenMaintenanceEnforcesExactToolAllowlist(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name   string
		groups []string
		want   []string
	}{
		{
			name:   "gardener_exact_5",
			groups: []string{tool.GroupMemory},
			want:   []string{"MemoryDelete", "MemoryList", "MemoryRead", "MemorySearch", "MemoryWrite"},
		},
		{
			name:   "librarian_exact_7",
			groups: []string{tool.GroupMemory, tool.GroupSessions},
			want:   []string{"ListSessions", "MemoryDelete", "MemoryList", "MemoryRead", "MemorySearch", "MemoryWrite", "ReadSession"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			h := newMemHarness(t,
				turn{calls: []schema.ToolCall{
					call("c1", "MemoryRead", "{}"),
					call("c2", "MemoryDebugDump", "{}"),
					call("c3", "Read", "{}"),
				}, stop: "tool_calls"},
				turn{text: "updated", stop: "stop"},
			)
			ec := &sourceAwareEpochContrib{}
			h.epochContrib = []app.EpochContributor{ec}
			h.worldErr = errors.New("branch world resolver must not be called")
			h.spec = func(sp *app.AttemptSpec) {
				sp.Hidden = true
				sp.SourceKind = string(agentdomain.RefBuiltin)
				sp.SourceID = rundomain.MaintenancePresetID
				sp.Config.Caps.Modalities.In = []modeldomain.Modality{modeldomain.ModalityText, modeldomain.ModalityImage}
				sp.Config.Selection = tool.Selection{
					Mode:   "agent",
					Groups: tc.groups,
				}
			}

			var (
				gotWorld   execenv.World
				gotHidden  bool
				disallowed []string
			)
			registerMaintenanceToolUniverse(h,
				func(name string) { disallowed = append(disallowed, name) },
				func(inv toolrt.Invocation) { gotWorld, gotHidden = inv.World, inv.Hidden },
			)

			res, err := h.drive(t.Context(), false)
			if err != nil || res.Kind != app.Ended {
				t.Fatalf("drive = (%+v, %v), want Ended", res, err)
			}
			if len(ec.seen) == 0 || ec.seen[0].SourceID != rundomain.MaintenancePresetID || ec.calls != 0 {
				t.Fatalf("EpochContributor seen=%+v calls=%d, want source propagated and self-skipped", ec.seen, ec.calls)
			}
			if h.worldResolves() != 0 {
				t.Fatalf("Ports.Worlds.Do called %d times on hidden run, want 0", h.worldResolves())
			}
			if gotWorld != nil {
				t.Fatalf("hidden run tool received non-nil World %T", gotWorld)
			}
			if !gotHidden {
				t.Fatal("hidden run tool received Scope.Hidden=false")
			}
			if len(disallowed) > 0 {
				t.Fatalf("disallowed tools executed: %v", disallowed)
			}
			var declared []string
			for _, info := range h.model.toolsAt(0) {
				declared = append(declared, info.Name)
			}
			slices.Sort(declared)
			if !slices.Equal(declared, tc.want) {
				t.Fatalf("declared tools = %v, want %v", declared, tc.want)
			}
		})
	}
}

// Pre-upgrade persisted hidden maintenance runs carrying legacy GroupFS OR
// lacking GroupMemory fail closed on resume without calling the model or
// resolving any branch world.
func TestLoopHiddenMaintenanceRejectsInvalidToolGroupsOnResume(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name   string
		groups []string
	}{
		{"legacy_group_fs", []string{toolsdomain.GroupFS, tool.GroupSessions}},
		{"both_memory_and_group_fs", []string{tool.GroupMemory, toolsdomain.GroupFS}},
		{"missing_group_memory", []string{tool.GroupSessions}},
		{"empty_groups", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			h := newMemHarness(t, turn{text: "must not run", stop: "stop"})
			h.worldErr = errors.New("branch world resolver must not be called")
			h.tool("Read", tool.Traits{Idempotent: tool.Yes, ConcurrentSafe: tool.Yes, Group: toolsdomain.GroupFS}, reply("boom"))
			h.tool("ListSessions", tool.Traits{Idempotent: tool.Yes, ConcurrentSafe: tool.Yes, Group: tool.GroupSessions}, reply("[]"))
			h.spec = func(sp *app.AttemptSpec) {
				sp.Hidden = true
				sp.SourceKind = string(agentdomain.RefBuiltin)
				sp.SourceID = rundomain.MaintenancePresetID
				sp.Config.Selection = tool.Selection{
					Mode:   "agent",
					Groups: tc.groups,
				}
			}

			res, err := h.drive(t.Context(), false)
			if err != nil {
				t.Fatalf("drive returned err = %v, want terminal OutcomeFailed", err)
			}
			if res.Kind != app.Ended || res.Outcome.Kind != domain.OutcomeFailed || res.Outcome.Failure != runevent.FailureUnavailable {
				t.Fatalf("drive = %+v, want Ended/OutcomeFailed/FailureUnavailable", res)
			}
			if h.model.calls() != 0 {
				t.Fatalf("model calls = %d, want 0 on rejected maintenance run", h.model.calls())
			}
			if h.worldResolves() != 0 {
				t.Fatalf("world resolves = %d, want 0 on rejected maintenance run", h.worldResolves())
			}
		})
	}
}
