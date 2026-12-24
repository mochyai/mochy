package loop

import (
	"testing"

	envapp "github.com/mochyai/mochy/internal/environment/app"
	envdomain "github.com/mochyai/mochy/internal/environment/domain"
	"github.com/mochyai/mochy/internal/msg/wire"
	toolsdomain "github.com/mochyai/mochy/internal/tools/domain"
)

func TestExecEnvStateUsesRealWorldMetadata(t *testing.T) {
	t.Parallel()
	persistent := envapp.EnvironmentRef{ID: "w_pers", Kind: envdomain.LifecyclePersistentWorkspace, Name: "My Persistent WS"}
	ephemeral := envapp.EnvironmentRef{ID: "w_ephem", Kind: envdomain.LifecycleEphemeralSandbox, Name: "Scratch Box", Image: "debian:12", WorkDir: "/project"}
	got := execEnvStateOf(envapp.ExecutionContext{
		Target: ephemeral, Approved: []envapp.EnvironmentRef{persistent, ephemeral}, NoSandbox: true,
	}, true)
	if got == nil {
		t.Fatal("execEnvStateOf returned nil")
	}
	if !got.NoSandbox {
		t.Fatalf("NoSandbox = false, want true: %+v", got)
	}
	if got.FocusKind != envdomain.LifecycleEphemeralSandbox || got.FocusID != "w_ephem" || got.FocusName != "Scratch Box" {
		t.Fatalf("focus = (%q, %q, %q), want (ephemeral_sandbox, w_ephem, Scratch Box)", got.FocusKind, got.FocusID, got.FocusName)
	}
	if got.Image != "debian:12" || got.WorkDir != "/project" {
		t.Fatalf("missing execution details: %+v", got)
	}
	if len(got.Mounted) != 2 {
		t.Fatalf("mounted len = %d, want 2: %+v", len(got.Mounted), got.Mounted)
	}
	if got.Mounted[0].Kind != envdomain.LifecyclePersistentWorkspace || got.Mounted[0].Name != "My Persistent WS" {
		t.Fatalf("mounted[0] = %+v, want persistent_workspace My Persistent WS", got.Mounted[0])
	}
	if got.Mounted[1].Kind != envdomain.LifecycleEphemeralSandbox || got.Mounted[1].Name != "Scratch Box" {
		t.Fatalf("mounted[1] = %+v, want ephemeral_sandbox Scratch Box", got.Mounted[1])
	}
}

func TestHasExecEnvSurface(t *testing.T) {
	t.Parallel()
	snaps := func(names ...string) []wire.ToolSnapshot {
		out := make([]wire.ToolSnapshot, len(names))
		for i, n := range names {
			out[i] = wire.ToolSnapshot{Name: n}
		}
		return out
	}
	for _, tc := range []struct {
		name          string
		tools         []string
		allowNativeFS bool
		want          bool
	}{
		{"chat", nil, false, false},
		{"web only", []string{toolsdomain.ToolWebSearch, "WebFetch", toolsdomain.ToolRead, toolsdomain.ToolGrep, toolsdomain.ToolWriteStdin, toolsdomain.ToolTaskStop}, false, false},
		{"s3 only", []string{toolsdomain.ToolRead, toolsdomain.ToolWrite, toolsdomain.ToolFileInfo, toolsdomain.ToolWriteStdin}, false, false},
		{"native fs only", []string{toolsdomain.ToolRead, toolsdomain.ToolWrite, toolsdomain.ToolTree}, true, true},
		{"shell only", []string{toolsdomain.ToolExecCommand}, false, true},
		{"preview tool", []string{toolsdomain.ToolPreview}, false, true},
		{"monitor tool", []string{toolsdomain.ToolMonitor}, false, true},
	} {
		if got := hasExecEnvSurface(snaps(tc.tools...), tc.allowNativeFS); got != tc.want {
			t.Errorf("%s: hasExecEnvSurface = %v, want %v", tc.name, got, tc.want)
		}
	}
}
