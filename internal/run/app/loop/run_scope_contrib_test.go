package loop

import (
	"context"
	"testing"

	"github.com/mochyai/mochy/internal/msg/wire"
	domain "github.com/mochyai/mochy/internal/run/domain/loop"
	"github.com/mochyai/mochy/internal/tool"
	"github.com/mochyai/mochy/internal/toolrt"
)

type fakeRunScopeContributor struct {
	scope RunScope
	ok    bool
	err   error
	seen  RunScopeReq
}

var _ RunScopeContributor = (*fakeRunScopeContributor)(nil)

func (f *fakeRunScopeContributor) ContributeRunScope(_ context.Context, req RunScopeReq) (RunScope, bool, error) {
	f.seen = req
	return f.scope, f.ok, f.err
}

func TestResolveRunScopeAndHiddenAllowlist(t *testing.T) {
	t.Parallel()
	fc := &fakeRunScopeContributor{
		ok: true,
		scope: RunScope{
			TrustedHidden: true,
			PathPolicy: &toolrt.PathPolicy{
				AllowOnly: []toolrt.PathRule{{Space: toolrt.PathSpaceCloud, Prefix: ".agents/memories"}},
			},
			AllowedTools: []tool.ToolName{"Read", "Write", "Edit", "Delete", "Glob"},
		},
	}
	d := &Driver{runScopeContrib: []RunScopeContributor{fc}}
	a := &attempt{d: d, spec: AttemptSpec{Hidden: true, SourceKind: "maint", SourceID: "lib"}}
	if err := a.resolveRunScope(t.Context()); err != nil {
		t.Fatalf("resolveRunScope: %v", err)
	}
	if !a.runScope.TrustedHidden || !a.allowedSet["Write"] || a.allowedSet["exec_command"] {
		t.Fatalf("unexpected resolved runScope=%+v allowedSet=%v", a.runScope, a.allowedSet)
	}
	if a.runScope.PathPolicy == nil || a.runScope.PathPolicy.AllowsSpace(toolrt.PathSpaceWorld) {
		t.Fatalf("expected cloud-only AllowOnly policy, got %+v", a.runScope.PathPolicy)
	}
	// shouldHideMemory hides fragments immediately while resetBusy, staleEpoch,
	// HostScope drift, or cloud SpaceID drift holds even if memory scope matches.
	want := domain.NewMemoryScope(true, []string{"work"}, false)
	if !a.shouldHideMemory(domain.FoldedState{Memory: want}, want, wire.CloudSpaceState{}, true, false, nil) {
		t.Fatal("expected shouldHideMemory=true when resetBusy=true")
	}
	if !a.shouldHideMemory(domain.FoldedState{Memory: want}, want, wire.CloudSpaceState{}, false, true, nil) {
		t.Fatal("expected shouldHideMemory=true when staleEpoch=true")
	}
	if !a.shouldHideMemory(domain.FoldedState{Memory: want, CloudSpace: wire.CloudSpaceState{HostScope: "/dirA"}}, want, wire.CloudSpaceState{HostScope: "/dirB"}, false, false, nil) {
		t.Fatal("expected shouldHideMemory=true when HostScope drifted")
	}
	if !a.shouldHideMemory(domain.FoldedState{Memory: want, CloudSpace: wire.CloudSpaceState{SpaceID: "sp-1"}}, want, wire.CloudSpaceState{Available: true, SpaceID: "sp-2"}, false, false, nil) {
		t.Fatal("expected shouldHideMemory=true when cloud SpaceID drifted")
	}
	if a.shouldHideMemory(domain.FoldedState{Memory: want, CloudSpace: wire.CloudSpaceState{HostScope: "/dirA"}}, want, wire.CloudSpaceState{HostScope: "/dirA"}, false, false, nil) {
		t.Fatal("expected shouldHideMemory=false when scope matches and reset is idle")
	}
}
