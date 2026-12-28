package wire

import (
	"context"
	"errors"
	"reflect"
	"slices"
	"testing"

	envapp "github.com/mochyai/mochy/internal/environment/app"
	"github.com/mochyai/mochy/internal/execenv"
	"github.com/mochyai/mochy/internal/host/app"
	hostdomain "github.com/mochyai/mochy/internal/host/domain"
	inboxtool "github.com/mochyai/mochy/internal/inbox/tool"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/storetest/matrix"
	toolsapp "github.com/mochyai/mochy/internal/tools/app"
)

// sandbox is a sandbox provider that only records which ref Open got.
type sandbox struct{ opened *execenv.Ref }

func (sandbox) Ensure(context.Context, execenv.WorldKey, execenv.Spec) (execenv.Ref, error) {
	return execenv.Ref{}, execenv.ErrNotFound
}
func (sandbox) Inspect(context.Context, execenv.Ref) (execenv.Status, error) {
	return execenv.Status{}, execenv.ErrNotFound
}
func (sandbox) List(context.Context, execenv.Label) ([]execenv.Ref, error) { return nil, nil }
func (sandbox) Destroy(context.Context, execenv.Ref) error                 { return nil }
func (s sandbox) Open(_ context.Context, ref execenv.Ref) (execenv.World, error) {
	*s.opened = ref
	return nil, nil
}
func (sandbox) AttachTerminal(context.Context, execenv.Ref, execenv.TermSpec) (execenv.Terminal, error) {
	return nil, execenv.ErrNotFound
}

func catalogWith(exec map[hostdomain.SandboxProviderID]func(hostdomain.DeploymentPlan) (execenv.Driver, error)) app.ProviderCatalog {
	return app.ProviderCatalog{Exec: exec, Blob: testBlobKinds}
}

func testKeys(t *testing.T) Keys {
	t.Helper()
	k, err := DeriveKeys(kernel.NewSecret("stack-test-root"))
	if err != nil {
		t.Fatal(err)
	}
	return k
}

func TestBuildStack(t *testing.T) {
	t.Parallel()
	var opened execenv.Ref
	cat := catalogWith(map[hostdomain.SandboxProviderID]func(hostdomain.DeploymentPlan) (execenv.Driver, error){
		hostdomain.SandboxDocker: func(hostdomain.DeploymentPlan) (execenv.Driver, error) {
			return execenv.Driver{Provisioner: sandbox{opened: &opened}}, nil
		},
	})
	matrix.One(t, Migrations(), func(t *testing.T, db store.DB) {
		ctx := context.Background()
		plan := testPlan(t, hostdomain.BinaryServer, hostdomain.FormSingle, "")
		plan.Sandbox = hostdomain.SandboxDocker
		opt := memoryOn()
		opt.Machines = &Machines{}                                                                // machine.sweep is a job only with user machines
		opt.ClientExecutor = &ClientExecutor{AllowedOrigins: []string{"https://app.example.com"}} // clientexec.sweep is a job only when browser executor is enabled
		s, err := buildStack(ctx, db, testKeys(t), plan, cat, opt, "", nil, nil)
		if err != nil {
			t.Fatalf("buildStack: %v", err)
		}
		jobs := reflect.ValueOf(s.Jobs)
		for i := range jobs.NumField() {
			if jobs.Field(i).IsNil() {
				t.Errorf("Jobs.%s is nil", jobs.Type().Field(i).Name)
			}
		}
		if err := RegisterKinds(s.Kinds, s.Jobs, nil); err != nil {
			t.Fatalf("RegisterKinds: %v", err)
		}
		if got := len(s.Kinds.Names()); got != len(s.Jobs.kinds(s.Kinds)) {
			t.Errorf("registered %d kinds, want %d", got, len(s.Jobs.kinds(s.Kinds)))
		}
		checkWorlds(t, s.Worlds, &opened)
		checkTools(t, s.Tools.ListTools())
		if _, err := s.Model.Keyring.Run(ctx); err != nil {
			t.Errorf("keyring check on an empty store: %v", err)
		}
	})
}

func checkWorlds(t *testing.T, w execenv.Registry, opened *execenv.Ref) {
	t.Helper()
	if _, ok := w[envapp.MachineProvider]; !ok {
		t.Errorf("Worlds has no %q provider", envapp.MachineProvider)
	}
	ref := execenv.Ref{Provider: string(hostdomain.SandboxDocker), Handle: "h1"}
	if _, err := w.Open(context.Background(), ref); err != nil || *opened != ref {
		t.Errorf("Open(docker) = %v, provider got %v", err, *opened)
	}
}

func checkTools(t *testing.T, tools []toolsapp.ToolEntry) {
	t.Helper()
	names := map[string]bool{}
	for _, e := range tools {
		names[e.Name] = true
	}
	// WebSearch is registered with no search backend: who searches is
	// resolved per call.
	for _, n := range []string{inboxtool.Name, toolsapp.ToolWebFetch, toolsapp.ToolWebSearch} {
		if !names[n] {
			t.Errorf("tool %q not registered", n)
		}
	}
}

var errFactory = errors.New("factory failed")

// TestNewExecRegistry: the registry holds machine and the plan's sandbox
// only, whatever else the catalog links.
func TestNewExecRegistry(t *testing.T) {
	t.Parallel()
	type factory = func(hostdomain.DeploymentPlan) (execenv.Driver, error)
	ok := func(hostdomain.DeploymentPlan) (execenv.Driver, error) {
		return execenv.Driver{Provisioner: sandbox{opened: new(execenv.Ref)}}, nil
	}
	tests := []struct {
		name    string
		exec    map[hostdomain.SandboxProviderID]factory
		sandbox hostdomain.SandboxProviderID
		wantErr error
		wantN   int
	}{
		{"machine only", nil, "", nil, 1},
		{"sandbox not planned", map[hostdomain.SandboxProviderID]factory{"vm": ok}, "", nil, 1},
		{"planned sandbox", map[hostdomain.SandboxProviderID]factory{"vm": ok, "other": ok}, "vm", nil, 2},
		{"factory error", map[hostdomain.SandboxProviderID]factory{
			"vm": func(hostdomain.DeploymentPlan) (execenv.Driver, error) { return execenv.Driver{}, errFactory }}, "vm", errFactory, 0},
		{"nil provisioner", map[hostdomain.SandboxProviderID]factory{
			"vm": func(hostdomain.DeploymentPlan) (execenv.Driver, error) { return execenv.Driver{}, nil }}, "vm", nil, 0},
		{"machine collides", map[hostdomain.SandboxProviderID]factory{envapp.MachineProvider: ok}, envapp.MachineProvider, nil, 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r, err := newExecRegistry(execenv.Driver{Provisioner: sandbox{opened: new(execenv.Ref)}}, catalogWith(tt.exec), hostdomain.DeploymentPlan{Sandbox: tt.sandbox})
			if tt.name == "machine collides" || tt.name == "nil provisioner" {
				if err == nil {
					t.Fatalf("%s was accepted", tt.name)
				}
				return
			}
			if !errors.Is(err, tt.wantErr) {
				t.Fatalf("err = %v, want %v", err, tt.wantErr)
			}
			if len(r) != tt.wantN {
				t.Errorf("len = %d, want %d", len(r), tt.wantN)
			}
		})
	}
}

func TestStartDrainIsIdempotent(t *testing.T) {
	t.Parallel()
	s := &stack{drain: make(chan struct{})}
	s.StartDrain()
	s.StartDrain()
	select {
	case <-s.drain:
	default:
		t.Fatal("drain not closed")
	}
}

// The terminal's origins are the site and base addresses', path and
// trailing slash dropped; an empty or unparsable address adds none.
func TestTerminalOrigins(t *testing.T) {
	t.Parallel()
	got := terminalOrigins("https://app.example/chat/", "", "http://localhost:52538", "not a url", "//nohost")
	if want := []string{"https://app.example", "http://localhost:52538"}; !slices.Equal(got, want) {
		t.Fatalf("terminalOrigins = %q, want %q", got, want)
	}
}
