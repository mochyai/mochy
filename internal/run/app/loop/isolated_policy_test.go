package loop_test

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"

	"github.com/cloudwego/eino/schema"

	agentapp "github.com/mochyai/mochy/internal/agent/app"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/msg/wire"
	"github.com/mochyai/mochy/internal/run/app/loop"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/toolrt"
)

// TestMergePathPoliciesPreservesMemoryDenyWriteAndReadOnlySkills verifies that
// merging memory's PathPolicyResolver result with isolated cloud-space
// confinement NEVER drops memory's DenyWrite or Commit check, keeps workspace
// "/" and ".agents/memories" allowed, keeps preset skills strictly read-only,
// and denies all other personal cloud paths.
func TestMergePathPoliciesPreservesMemoryDenyWriteAndReadOnlySkills(t *testing.T) {
	t.Parallel()
	commitCalled := false
	memPolicy := &toolrt.PathPolicy{
		DenyWrite: []toolrt.PathRule{
			{Space: toolrt.PathSpaceCloud, Prefix: ".agents/memories"},
		},
		Commit: func(_ context.Context, _ store.Tx, _ toolrt.WriteCommit, publish func() error) error {
			commitCalled = true
			if publish != nil {
				return publish()
			}
			return nil
		},
	}

	isoPolicy := &toolrt.PathPolicy{
		AllowOnly: []toolrt.PathRule{
			{Space: toolrt.PathSpaceWorld, Prefix: "/"},
			{Space: toolrt.PathSpaceCloud, Prefix: ".agents/memories"},
			{Space: toolrt.PathSpaceCloud, Prefix: ".agents/skills/pdf"},
		},
		DenyWrite: []toolrt.PathRule{
			{Space: toolrt.PathSpaceCloud, Prefix: ".agents/skills"},
			{Space: toolrt.PathSpaceCloud, Prefix: "skills"},
		},
	}
	merged := loop.MergePathPolicies(memPolicy, isoPolicy)

	if err := merged.Check(toolrt.PathSpaceWorld, toolrt.PathRead, "/workspace/app.go"); err != nil {
		t.Fatalf("world read denied: %v", err)
	}
	if err := merged.Check(toolrt.PathSpaceWorld, toolrt.PathWrite, "/workspace/app.go"); err != nil {
		t.Fatalf("world write denied: %v", err)
	}
	if err := merged.Check(toolrt.PathSpaceCloud, toolrt.PathRead, ".agents/skills/pdf/SKILL.md"); err != nil {
		t.Fatalf("preset skill read denied: %v", err)
	}
	if err := merged.Check(toolrt.PathSpaceCloud, toolrt.PathWrite, ".agents/skills/pdf/SKILL.md"); !errors.Is(err, toolrt.ErrPathDenied) {
		t.Fatalf("preset skill write = %v, want ErrPathDenied", err)
	}
	for _, p := range []string{".agents/skills/other/SKILL.md", "secrets/token.txt", "notes.md"} {
		if err := merged.Check(toolrt.PathSpaceCloud, toolrt.PathRead, p); !errors.Is(err, toolrt.ErrPathDenied) {
			t.Fatalf("read %q = %v, want ErrPathDenied", p, err)
		}
	}
	if err := merged.Check(toolrt.PathSpaceCloud, toolrt.PathRead, ".agents/memories/work/fact.md"); err != nil {
		t.Fatalf("memory read denied: %v", err)
	}
	if err := merged.Check(toolrt.PathSpaceCloud, toolrt.PathWrite, ".agents/memories/work/fact.md"); !errors.Is(err, toolrt.ErrPathDenied) {
		t.Fatalf("memory write under tainted policy = %v, want ErrPathDenied", err)
	}
	if err := merged.CommitAround(t.Context(), toolrt.WriteCommit{}, func() error { return nil }); err != nil || !commitCalled {
		t.Fatalf("CommitAround err=%v called=%v, want preserved commit hook", err, commitCalled)
	}
}

func TestDriverIsolatedMergesPathPolicyResolver(t *testing.T) {
	t.Parallel()
	h := newMemHarness(t,
		// Round 1: fetch taints the branch with external source.
		turn{calls: []schema.ToolCall{call("c1", "fetch", "{}")}, stop: "tool_calls"},
		// Round 2: inspect merged PathPolicy (memory taint DenyWrite + isolated skill/cloud jail).
		turn{calls: []schema.ToolCall{call("c2", "check", "{}")}, stop: "tool_calls"},
		turn{text: "done", stop: "stop"},
	)
	resolver := &dynamicDenyWriteResolver{prefix: ".agents/memories"}
	h.pathPolicy = resolver
	h.catalog = stubLiveCatalog{
		skills: []agentapp.LoadedSkill{
			{Name: "pdf", BasePath: "space:/.agents/skills/pdf"},
		},
	}
	h.spec = func(sp *loop.AttemptSpec) {
		sp.Isolated = true
		sp.Config.Selection.Skills = []string{"pdf"}
	}

	var firstPolicy, secondPolicy *toolrt.PathPolicy
	h.tool("fetch", idem, func(_ context.Context, inv toolrt.Invocation) (toolrt.Outcome, error) {
		firstPolicy = inv.PathPolicy
		resolver.deny.Store(true)
		return toolrt.Outcome{
			Result:  &schema.ToolResult{Parts: []schema.ToolOutputPart{{Type: schema.ToolPartTypeText, Text: "ext"}}},
			Sources: []wire.SourceID{"web:https://example.com"},
		}, nil
	})
	h.tool("check", idem, func(_ context.Context, inv toolrt.Invocation) (toolrt.Outcome, error) {
		secondPolicy = inv.PathPolicy
		return toolrt.Outcome{
			Result: &schema.ToolResult{Parts: []schema.ToolOutputPart{{Type: schema.ToolPartTypeText, Text: "ok"}}},
		}, nil
	})

	res, err := h.drive(t.Context(), false)
	if err != nil || res.Kind != loop.Ended {
		t.Fatalf("drive = %+v, %v", res, err)
	}
	if firstPolicy == nil || secondPolicy == nil {
		t.Fatalf("policies = (%v, %v), want both non-nil", firstPolicy, secondPolicy)
	}
	// Round 1 (before taint): locked run allows ALL space:/ reads and denies ALL space:/ writes,
	// while keeping workspace reads/writes allowed.
	if err := firstPolicy.Check(toolrt.PathSpaceWorld, toolrt.PathWrite, "/tmp/work"); err != nil {
		t.Fatalf("round 1 workspace write denied: %v", err)
	}
	if err := firstPolicy.Check(toolrt.PathSpaceCloud, toolrt.PathRead, "personal/secret.txt"); err != nil {
		t.Fatalf("round 1 space:/ read denied: %v", err)
	}
	if err := firstPolicy.Check(toolrt.PathSpaceCloud, toolrt.PathWrite, ".agents/memories/fact.md"); !errors.Is(err, toolrt.ErrPathDenied) {
		t.Fatalf("round 1 memory write under locked env = %v, want ErrPathDenied", err)
	}
	if err := firstPolicy.Check(toolrt.PathSpaceCloud, toolrt.PathWrite, ".agents/skills/pdf/SKILL.md"); !errors.Is(err, toolrt.ErrPathDenied) {
		t.Fatalf("round 1 skill write = %v, want ErrPathDenied", err)
	}
	// Round 2 (after taint): memory DenyWrite preserved AND locked read-only space:/ intact!
	if err := secondPolicy.Check(toolrt.PathSpaceWorld, toolrt.PathWrite, "/tmp/work"); err != nil {
		t.Fatalf("round 2 workspace write denied: %v", err)
	}
	if err := secondPolicy.Check(toolrt.PathSpaceCloud, toolrt.PathRead, ".agents/skills/pdf/SKILL.md"); err != nil {
		t.Fatalf("round 2 preset skill read denied: %v", err)
	}
	if err := secondPolicy.Check(toolrt.PathSpaceCloud, toolrt.PathWrite, ".agents/skills/pdf/SKILL.md"); !errors.Is(err, toolrt.ErrPathDenied) {
		t.Fatalf("round 2 preset skill write = %v, want ErrPathDenied", err)
	}
	if err := secondPolicy.Check(toolrt.PathSpaceCloud, toolrt.PathWrite, ".agents/memories/fact.md"); !errors.Is(err, toolrt.ErrPathDenied) {
		t.Fatalf("round 2 memory DenyWrite was overwritten: %v", err)
	}
	if err := secondPolicy.Check(toolrt.PathSpaceCloud, toolrt.PathRead, "personal/secret.txt"); err != nil {
		t.Fatalf("round 2 space:/ read denied: %v", err)
	}
	if err := secondPolicy.Check(toolrt.PathSpaceCloud, toolrt.PathWrite, "personal/secret.txt"); !errors.Is(err, toolrt.ErrPathDenied) {
		t.Fatalf("round 2 space:/ write = %v, want ErrPathDenied", err)
	}
}

type dynamicDenyWriteResolver struct {
	prefix string
	deny   atomic.Bool
}

func (r *dynamicDenyWriteResolver) ResolvePathPolicy(_ context.Context, _ toolrt.PathPolicyReq) (*toolrt.PathPolicy, error) {
	if !r.deny.Load() {
		return nil, nil
	}
	return &toolrt.PathPolicy{
		DenyWrite: []toolrt.PathRule{{Space: toolrt.PathSpaceCloud, Prefix: r.prefix}},
	}, nil
}

type stubLiveCatalog struct {
	skills []agentapp.LoadedSkill
}

func (s stubLiveCatalog) ListPresetsAt(store.Snapshot, kernel.OwnerID) ([]wire.PresetSummary, error) {
	return nil, nil
}
func (s stubLiveCatalog) ListSkills(context.Context, kernel.OwnerID, []string) ([]wire.SkillSummary, []string, error) {
	return nil, nil, nil
}
func (s stubLiveCatalog) LoadSkills(context.Context, kernel.OwnerID, []string, []string) ([]agentapp.LoadedSkill, error) {
	return s.skills, nil
}

func TestDriverIsolatedResolvesNonDefaultSkillBasePath(t *testing.T) {
	t.Parallel()
	h := newMemHarness(t,
		turn{calls: []schema.ToolCall{call("c1", "check", "{}")}, stop: "tool_calls"},
		turn{text: "done", stop: "stop"},
	)
	h.catalog = stubLiveCatalog{
		skills: []agentapp.LoadedSkill{
			{Name: "custom-pdf", BasePath: "space:/custom/skills/custom-pdf"},
		},
	}
	h.spec = func(sp *loop.AttemptSpec) {
		sp.Isolated = true
		sp.Config.Selection.Skills = []string{"custom-pdf"}
	}

	var gotPolicy *toolrt.PathPolicy
	h.tool("check", idem, func(_ context.Context, inv toolrt.Invocation) (toolrt.Outcome, error) {
		gotPolicy = inv.PathPolicy
		return toolrt.Outcome{
			Result: &schema.ToolResult{Parts: []schema.ToolOutputPart{{Type: schema.ToolPartTypeText, Text: "ok"}}},
		}, nil
	})

	res, err := h.drive(t.Context(), false)
	if err != nil || res.Kind != loop.Ended {
		t.Fatalf("drive = %+v, %v", res, err)
	}
	if gotPolicy == nil {
		t.Fatal("expected non-nil PathPolicy")
	}
	if err := gotPolicy.Check(toolrt.PathSpaceCloud, toolrt.PathRead, "custom/skills/custom-pdf/SKILL.md"); err != nil {
		t.Fatalf("resolved non-default skill read denied: %v", err)
	}
	if err := gotPolicy.Check(toolrt.PathSpaceCloud, toolrt.PathWrite, "custom/skills/custom-pdf/SKILL.md"); !errors.Is(err, toolrt.ErrPathDenied) {
		t.Fatalf("resolved non-default skill write = %v, want ErrPathDenied", err)
	}
	if err := gotPolicy.Check(toolrt.PathSpaceCloud, toolrt.PathRead, "Documents/report.md"); err != nil {
		t.Fatalf("locked space:/ read should succeed: %v", err)
	}
	if err := gotPolicy.Check(toolrt.PathSpaceCloud, toolrt.PathWrite, "Documents/report.md"); !errors.Is(err, toolrt.ErrPathDenied) {
		t.Fatalf("locked space:/ write = %v, want ErrPathDenied", err)
	}
}

// TestMergePathPoliciesChainsAllHooks verifies ValidateWrite, Commit (both
// in-Tx and around-publish, with overlay running before base in-Tx so Step 2
// branch locks precede Step 3 files locks), and OnRead are chained from both
// base and overlay without dropping either.
func TestMergePathPoliciesChainsAllHooks(t *testing.T) {
	t.Parallel()
	var order []string
	base := &toolrt.PathPolicy{
		ValidateWrite: func(_ context.Context, _ toolrt.WriteValidation) (string, error) {
			order = append(order, "val:base")
			return "base-warn", nil
		},
		Commit: func(_ context.Context, _ store.Tx, _ toolrt.WriteCommit, publish func() error) error {
			order = append(order, "commit:base")
			if publish != nil {
				return publish()
			}
			return nil
		},
		OnRead: func(_ context.Context, _ toolrt.ReadEvent) {
			order = append(order, "read:base")
		},
	}
	overlay := &toolrt.PathPolicy{
		ValidateWrite: func(_ context.Context, _ toolrt.WriteValidation) (string, error) {
			order = append(order, "val:overlay")
			return "overlay-warn", nil
		},
		Commit: func(_ context.Context, _ store.Tx, _ toolrt.WriteCommit, publish func() error) error {
			order = append(order, "commit:overlay")
			if publish != nil {
				return publish()
			}
			return nil
		},
		OnRead: func(_ context.Context, _ toolrt.ReadEvent) {
			order = append(order, "read:overlay")
		},
	}
	merged := loop.MergePathPolicies(base, overlay)

	warn, err := merged.CheckWriteContent(t.Context(), toolrt.WriteValidation{Space: toolrt.PathSpaceCloud, Target: "a.md"})
	if err != nil || warn != "overlay-warn\nbase-warn" {
		t.Fatalf("CheckWriteContent = (%q, %v), want (%q, nil)", warn, err, "overlay-warn\nbase-warn")
	}
	if err := merged.CheckCommitFunc(toolrt.WriteCommit{Space: toolrt.PathSpaceCloud, Target: "a.md"})(t.Context(), nil); err != nil {
		t.Fatalf("CheckCommitFunc = %v", err)
	}
	published := false
	if err := merged.CommitAround(t.Context(), toolrt.WriteCommit{Space: toolrt.PathSpaceWorld, Target: "/x"}, func() error {
		order = append(order, "publish")
		published = true
		return nil
	}); err != nil || !published {
		t.Fatalf("CommitAround = %v, published=%v", err, published)
	}
	merged.NotifyRead(t.Context(), toolrt.ReadEvent{Space: toolrt.PathSpaceCloud, Target: "a.md"})

	want := []string{
		"val:overlay", "val:base",
		"commit:overlay", "commit:base",
		"commit:overlay", "commit:base", "publish",
		"read:base", "read:overlay",
	}
	if len(order) != len(want) {
		t.Fatalf("hook order = %v, want %v", order, want)
	}
	for i := range want {
		if order[i] != want[i] {
			t.Fatalf("hook order[%d] = %q, want %q (full: %v)", i, order[i], want[i], order)
		}
	}
}
