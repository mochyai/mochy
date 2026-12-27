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
	"github.com/mochyai/mochy/internal/msg/wire"
	app "github.com/mochyai/mochy/internal/run/app/loop"
	rundomain "github.com/mochyai/mochy/internal/run/domain"
	domain "github.com/mochyai/mochy/internal/run/domain/loop"
	"github.com/mochyai/mochy/internal/runevent"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/tool"
	"github.com/mochyai/mochy/internal/toolrt"
	toolsdomain "github.com/mochyai/mochy/internal/tools/domain"
)

type staticScopeContrib app.RunScope

func (s staticScopeContrib) ContributeRunScope(_ context.Context, _ app.RunScopeReq) (app.RunScope, bool, error) {
	return app.RunScope(s), true, nil
}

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

func (c *sourceAwareEpochContrib) AnchorEpochTx(context.Context, store.Tx, app.EpochAnchorReq) (bool, error) {
	return true, nil
}

func registerMaintenanceToolUniverse(h *harness, onDisallowed func(name string), onRead func(toolrt.Invocation)) {
	fsReadTrait := tool.Traits{Idempotent: tool.Yes, ConcurrentSafe: tool.Yes, Group: toolsdomain.GroupFS, Modes: []string{"agent"}, NoSpill: true}
	fsWriteTrait := tool.Traits{Idempotent: tool.No, ConcurrentSafe: tool.No, Group: toolsdomain.GroupFS, Modes: []string{"agent"}, NoSpill: true}
	sessTrait := tool.Traits{Idempotent: tool.Yes, ConcurrentSafe: tool.Yes, Group: tool.GroupSessions, Modes: []string{"agent"}}

	h.tool("Read", fsReadTrait, func(_ context.Context, inv toolrt.Invocation) (toolrt.Outcome, error) {
		if onRead != nil {
			onRead(inv)
		}
		return toolrt.Outcome{Result: &schema.ToolResult{Parts: []schema.ToolOutputPart{{Type: schema.ToolPartTypeText, Text: "ok"}}}}, nil
	})
	h.tool("Write", fsWriteTrait, reply(`{"ok":true}`))
	h.tool("Edit", fsWriteTrait, reply(`{"ok":true}`))
	h.tool("Delete", fsWriteTrait, reply(`{"deleted":true}`))
	h.tool("Glob", fsReadTrait, reply(`[]`))
	h.tool("ListSessions", sessTrait, reply(`[]`))
	h.tool("ReadSession", sessTrait, reply(`{}`))

	// Negative controls: non-allowlisted FS tool, EveryRun tool, and World tool.
	h.tool("Copy", fsWriteTrait, func(_ context.Context, _ toolrt.Invocation) (toolrt.Outcome, error) {
		onDisallowed("Copy")
		return reply("leak")(context.Background(), toolrt.Invocation{})
	})
	h.tool("AskUserQuestion", tool.Traits{Idempotent: tool.No, Yieldable: tool.No, ConcurrentSafe: tool.No, EveryRun: true, Group: toolsdomain.GroupFS}, func(_ context.Context, _ toolrt.Invocation) (toolrt.Outcome, error) {
		onDisallowed("AskUserQuestion")
		return reply("leak")(context.Background(), toolrt.Invocation{})
	})
	h.tool("Bash", tool.Traits{Idempotent: tool.No, Yieldable: tool.No, ConcurrentSafe: tool.No, Group: toolsdomain.GroupFS, Needs: tool.Needs{World: true}}, func(_ context.Context, _ toolrt.Invocation) (toolrt.Outcome, error) {
		onDisallowed("Bash")
		return reply("leak")(context.Background(), toolrt.Invocation{})
	})
}

// Hidden maintenance runs enforce RunScopeContributor's exact-tool-name
// allowlist AFTER Select (5 exact general FS tools for Gardener, 7 tools for
// Librarian) even with an image-capable model and extra tools in GroupFS.
func TestLoopHiddenMaintenanceEnforcesExactToolAllowlist(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name    string
		groups  []string
		allowed []tool.ToolName
		want    []string
	}{
		{
			name:    "gardener_exact_5",
			groups:  []string{toolsdomain.GroupFS},
			allowed: []tool.ToolName{"Read", "Write", "Edit", "Delete", "Glob"},
			want:    []string{"Delete", "Edit", "Glob", "Read", "Write"},
		},
		{
			name:    "librarian_exact_7",
			groups:  []string{toolsdomain.GroupFS, tool.GroupSessions},
			allowed: []tool.ToolName{"Read", "Write", "Edit", "Delete", "Glob", "ListSessions", "ReadSession"},
			want:    []string{"Delete", "Edit", "Glob", "ListSessions", "Read", "ReadSession", "Write"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			h := newMemHarness(t,
				turn{calls: []schema.ToolCall{
					call("c1", "Read", "{}"),
					call("c2", "Copy", "{}"),
					call("c3", "Bash", "{}"),
				}, stop: "tool_calls"},
				turn{text: "updated", stop: "stop"},
			)
			ec := &sourceAwareEpochContrib{}
			h.epochContrib = []app.EpochContributor{ec}
			h.runScopeContrib = []app.RunScopeContributor{
				staticScopeContrib(app.RunScope{
					TrustedHidden: true,
					PathPolicy:    &toolrt.PathPolicy{AllowOnly: []toolrt.PathRule{{Space: toolrt.PathSpaceCloud, Prefix: ".agents/memories"}}},
					AllowedTools:  tc.allowed,
				}),
			}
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

// Hidden runs without a trusted RunScopeContributor policy or whose legacy
// persisted groups collapse to empty (e.g. retired "memory" group) fail closed
// on resume without calling the model or resolving any branch world.
func TestLoopHiddenMaintenanceRejectsUntrustedOrEmptyGroups(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name    string
		groups  []string
		trusted bool
	}{
		{"untrusted_group_fs", []string{toolsdomain.GroupFS, tool.GroupSessions}, false},
		{"legacy_memory_group_empty_after_expand", []string{"memory", "memories"}, true},
		{"empty_groups", nil, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			h := newMemHarness(t, turn{text: "must not run", stop: "stop"})
			h.worldErr = errors.New("branch world resolver must not be called")
			h.tool("Read", tool.Traits{Idempotent: tool.Yes, ConcurrentSafe: tool.Yes, Group: toolsdomain.GroupFS}, reply("boom"))
			h.tool("ListSessions", tool.Traits{Idempotent: tool.Yes, ConcurrentSafe: tool.Yes, Group: tool.GroupSessions}, reply("[]"))
			if tc.trusted {
				h.runScopeContrib = []app.RunScopeContributor{
					staticScopeContrib(app.RunScope{
						TrustedHidden: true,
						PathPolicy:    &toolrt.PathPolicy{AllowOnly: []toolrt.PathRule{{Space: toolrt.PathSpaceCloud, Prefix: ".agents/memories"}}},
						AllowedTools:  []tool.ToolName{"Read", "Write", "Edit", "Delete", "Glob"},
					}),
				}
			}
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

type racingEpochContrib struct {
	anchored bool
}

func (c *racingEpochContrib) EpochEnabled(_ context.Context, _ store.Snapshot, _ app.EpochScopeReq) (app.EpochScopeState, error) {
	return app.EpochScopeState{Enabled: true, ExpectedResetEpoch: 1}, nil
}

func (c *racingEpochContrib) ContributeEpoch(_ context.Context, _ app.EpochReq) ([]string, error) {
	return []string{"PRE-RESET STALE SUMMARY"}, nil
}

func (c *racingEpochContrib) AnchorEpochTx(_ context.Context, _ store.Tx, _ app.EpochAnchorReq) (bool, error) {
	c.anchored = true
	// Simulate Reset committing between ContributeEpoch and CommitBoundary CutTx.
	return false, nil
}

// If a Reset completes after ContributeEpoch returns and before CommitBoundary
// appends ContextEpochEntry, AnchorEpochTx strips MemoryFragments and
// MemoryEnabled inside CutTx so stale text is neither persisted nor sent.
func TestLoopPrepareCallDegradesOnConcurrentResetBeforeEpochPersist(t *testing.T) {
	t.Parallel()
	h := newMemHarness(t, turn{text: "ok", stop: "stop"})
	rc := &racingEpochContrib{}
	h.epochContrib = []app.EpochContributor{rc}
	res := h.mustDrive(app.Ended)
	if res.Outcome.Kind != domain.OutcomeDone {
		t.Fatalf("outcome = %+v, want done", res.Outcome)
	}
	if !rc.anchored {
		t.Fatal("expected AnchorEpochTx to be called inside CommitBoundary CutTx")
	}
	for _, m := range h.model.input(0) {
		if m.Content == "PRE-RESET STALE SUMMARY" {
			t.Fatal("stale pre-reset memory fragment leaked into model request")
		}
	}
	hist, err := h.mem.d.Stores.Conversation.ReadMessages(t.Context(), "b1")
	if err != nil {
		t.Fatal(err)
	}
	for _, pe := range hist.View.Entries {
		if ep, ok := wire.ContextEpochOf(pe.Entry); ok {
			if ep.Env.MemoryEnabled || len(ep.MemoryFragments) != 0 {
				t.Fatalf("persisted epoch did not strip memory cleanly: %+v", ep)
			}
		}
	}
}
